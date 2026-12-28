package importer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"iphoto/internal/media"
	"iphoto/internal/store"
	"iphoto/internal/sysinfo"
	"iphoto/internal/timeparse"
)

// AlbumDirectory 是根目录下的一个直属子目录。Files 只供导入执行使用，不下发前端。
type AlbumDirectory struct {
	Name        string      `json:"name"`
	SourcePath  string      `json:"source_path"`
	FileCount   int         `json:"file_count"`
	Unsupported Unsupported `json:"unsupported"`
	Files       []string    `json:"-"`
}

// AlbumDirectoryScan 是目录相册导入的结构预检结果。
// Issues 非空时不允许开始导入；Warnings 只提示会被跳过的子目录，不阻止导入。
type AlbumDirectoryScan struct {
	Path     string           `json:"path"`
	Groups   []AlbumDirectory `json:"groups"`
	Total    int              `json:"total"`
	Issues   []string         `json:"issues"`
	Warnings []string         `json:"warnings"`
}

// ScanAlbumDirectories 只接受“根目录直属子目录，子目录内直接放图片”的一层结构。
// 隐藏项与符号链接沿用现有扫描规则跳过；不支持的格式只进入报告。
func ScanAlbumDirectories(root string) (AlbumDirectoryScan, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return AlbumDirectoryScan{}, err
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return AlbumDirectoryScan{}, ErrNotDirectory
	}
	if err := checkReadableDir(abs); err != nil {
		return AlbumDirectoryScan{}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return AlbumDirectoryScan{}, ErrNotDirectory
	}
	out := AlbumDirectoryScan{
		Path:     abs,
		Groups:   make([]AlbumDirectory, 0),
		Issues:   make([]string, 0),
		Warnings: make([]string, 0),
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		// 与普通扫描一样，符号链接本身不参与。
		if entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		if !entry.IsDir() {
			if entry.Type().IsRegular() {
				out.Issues = append(out.Issues, "根目录存在直属文件："+name)
			}
			continue
		}
		dirPath := filepath.Join(abs, name)
		albumName := strings.TrimSpace(name)
		if albumName == "" {
			out.Issues = append(out.Issues, "子目录名为空："+name)
			continue
		}
		group := AlbumDirectory{Name: albumName, SourcePath: dirPath, Files: make([]string, 0)}
		children, err := os.ReadDir(dirPath)
		if err != nil {
			out.Issues = append(out.Issues, "子目录不可读："+name)
			out.Groups = append(out.Groups, group)
			continue
		}
		unsupported := newUnsupportedTracker()
		nested := false
		for _, child := range children {
			childName := child.Name()
			if strings.HasPrefix(childName, ".") || child.Type()&fs.ModeSymlink != 0 {
				continue
			}
			if child.IsDir() {
				nested = true
				continue
			}
			if !child.Type().IsRegular() {
				continue
			}
			childPath := filepath.Join(dirPath, childName)
			if !media.IsSupported(childName) {
				unsupported.add(childName)
				continue
			}
			group.Files = append(group.Files, childPath)
		}
		group.FileCount = len(group.Files)
		group.Unsupported = unsupported.result()
		if nested {
			out.Issues = append(out.Issues, "存在更深层次目录："+name)
		}
		if group.FileCount == 0 {
			warning := "没有可导入的图片，将跳过：" + name
			if group.Unsupported.Total > 0 {
				warning += fmt.Sprintf("（%d 个文件类型不支持）", group.Unsupported.Total)
			}
			out.Warnings = append(out.Warnings, warning)
		}
		out.Total += group.FileCount
		out.Groups = append(out.Groups, group)
	}
	if len(out.Groups) == 0 {
		out.Issues = append(out.Issues, "根目录下没有可导入的子目录")
	}
	return out, nil
}

func checkReadableDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return ErrNotDirectory
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return ErrNotDirectory
	}
	return nil
}

// StartAlbums 以独立批次启动“每个直属子目录导入为同名普通相册”。
// 结构与数据库中的同名冲突都在开始前检查，避免先导入文件再发现目标无法归集。
func (m *Manager) StartAlbums(sourcePath string, tags []string) (int64, error) {
	return m.StartAlbumsWithTransfer(sourcePath, tags, TransferCopy)
}

// StartAlbumsWithTransfer 启动按子目录导入相册，transfer 语义与普通本地导入一致。
func (m *Manager) StartAlbumsWithTransfer(sourcePath string, tags []string, transfer string) (int64, error) {
	transfer, err := normalizeTransfer(transfer)
	if err != nil {
		return 0, err
	}
	abs, err := filepath.Abs(sourcePath)
	if err != nil {
		return 0, err
	}
	if transfer == TransferMove && !sysinfo.SameFilesystem(abs, m.paths.Blobs) {
		return 0, ErrCrossDevice
	}
	if transfer == TransferMove && (pathWithin(m.paths.Library, abs) || pathWithin(m.paths.Runtime, abs)) {
		return 0, errors.New("移动导入的源目录不能位于图库或 runtime 内")
	}
	scan, err := ScanAlbumDirectories(abs)
	if err != nil {
		return 0, err
	}
	if len(scan.Issues) > 0 {
		return 0, errors.New(strings.Join(scan.Issues, "；"))
	}
	if scan.Total == 0 {
		return 0, errors.New("没有可导入的内容")
	}
	names := make([]string, 0, len(scan.Groups))
	for _, group := range scan.Groups {
		if group.FileCount == 0 {
			continue
		}
		names = append(names, group.Name)
	}
	if err := m.store.ValidateAlbumImportNames(context.Background(), names); err != nil {
		return 0, err
	}

	m.mu.Lock()
	if m.active != nil {
		select {
		case <-m.active.done:
			m.active = nil
		default:
			m.mu.Unlock()
			return 0, ErrBusy
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{startedAt: time.Now(), ctx: ctx, cancel: cancel, done: make(chan struct{}),
		status: "running", source: "local", tags: cleanTags(tags), mode: "albums", transfer: transfer}
	groupRows := make([]store.AlbumImportGroup, 0, len(scan.Groups))
	for _, group := range scan.Groups {
		// 空目录只告警并跳过：不创建分组，也不创建空相册。
		if group.FileCount == 0 {
			continue
		}
		groupRows = append(groupRows, store.AlbumImportGroup{Name: group.Name, SourcePath: group.SourcePath})
	}
	batch, err := m.store.CreateAlbumImportBatch(ctx, abs, r.startedAt.Format(store.TimeLayout), groupRows)
	if err != nil {
		cancel()
		m.mu.Unlock()
		return 0, err
	}
	r.id = batch.ID
	m.active = r
	m.mu.Unlock()

	go m.executeAlbums(r, scan)
	return r.id, nil
}

func (m *Manager) executeAlbums(r *run, scan AlbumDirectoryScan) {
	status := "done"
	defer func() { m.finishBatch(r, status) }()
	r.setTotal(int64(scan.Total))
	unsupported := newUnsupported()
	for _, group := range scan.Groups {
		unsupported.Total += group.Unsupported.Total
		unsupported.Files = append(unsupported.Files, group.Unsupported.Files...)
		unsupported.ByExt = mergeExtCounts(unsupported.ByExt, group.Unsupported.ByExt)
	}
	if len(unsupported.Files) > UnsupportedFileListLimit {
		unsupported.Files = unsupported.Files[:UnsupportedFileListLimit]
	}
	sort.Slice(unsupported.ByExt, func(i, j int) bool {
		if unsupported.ByExt[i].Count == unsupported.ByExt[j].Count {
			return unsupported.ByExt[i].Ext < unsupported.ByExt[j].Ext
		}
		return unsupported.ByExt[i].Count > unsupported.ByExt[j].Count
	})
	unsupported.Truncated = unsupported.Total > len(unsupported.Files)
	r.setUnsupported(unsupported)
	rules := m.loadTimeRules(r.ctx)

	groups, err := m.store.ListAlbumImportGroups(context.Background(), r.id)
	if err != nil {
		m.log.Error("读取相册导入分组失败", "batch", r.id, "err", err)
		status = "failed"
		return
	}
	bySource := make(map[string]AlbumDirectory, len(scan.Groups))
	for _, group := range scan.Groups {
		bySource[group.SourcePath] = group
	}

	for _, groupRow := range groups {
		if r.ctx.Err() != nil {
			break
		}
		groupScan, ok := bySource[groupRow.SourcePath]
		if !ok {
			_ = m.store.FailAlbumGroup(context.Background(), groupRow.ID, "failed", "目录扫描结果已失效", time.Now().Format(store.TimeLayout))
			continue
		}
		if err := m.store.MarkAlbumGroupRunning(context.Background(), groupRow.ID); err != nil {
			m.log.Error("标记相册分组开始失败", "group", groupRow.ID, "err", err)
			continue
		}
		hashes := m.processAlbumGroup(r, groupScan.Files, rules)
		if r.ctx.Err() != nil {
			_ = m.store.FailAlbumGroup(context.Background(), groupRow.ID, "cancelled", "导入已取消", time.Now().Format(store.TimeLayout))
			break
		}
		if len(hashes) == 0 {
			_ = m.store.FailAlbumGroup(context.Background(), groupRow.ID, "failed", "没有可加入相册的图片", time.Now().Format(store.TimeLayout))
			continue
		}
		finishedAt := time.Now().Format(store.TimeLayout)
		if _, _, err := m.store.FinalizeAlbumImportGroup(context.Background(), r.id, groupRow.ID, hashes, finishedAt); err != nil {
			message := err.Error()
			_ = m.store.FailAlbumGroup(context.Background(), groupRow.ID, "failed", message, finishedAt)
			m.log.Error("相册导入归集失败", "batch", r.id, "group", groupRow.Name, "err", err)
		}
	}
	if r.ctx.Err() != nil {
		status = "cancelled"
		_ = m.store.CancelPendingAlbumGroups(context.Background(), r.id, time.Now().Format(store.TimeLayout))
	}
	if tags := r.tagList(); len(tags) > 0 {
		if hashes := r.importedHashes(); len(hashes) > 0 {
			if err := m.store.AddTagsToAssets(context.Background(), hashes, tags); err != nil {
				m.log.Error("导入后添加标签失败", "batch", r.id, "err", err)
			}
		}
	}
}

func (m *Manager) processAlbumGroup(r *run, files []string, rules []timeparse.Rule) []string {
	if len(files) == 0 {
		return nil
	}
	jobs := make(chan string)
	results := make(chan string, len(files))
	var wg sync.WaitGroup
	workers := m.Workers
	if workers <= 0 {
		workers = workerCount
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range jobs {
				if hash := m.processAlbumFile(r, path, rules); hash != "" {
					results <- hash
				}
			}
		}()
	}
	for _, path := range files {
		select {
		case <-r.ctx.Done():
			goto done
		case jobs <- path:
		}
	}
done:
	close(jobs)
	wg.Wait()
	close(results)
	out := make([]string, 0, len(results))
	for hash := range results {
		out = append(out, hash)
	}
	return out
}

func (m *Manager) processAlbumFile(r *run, source string, rules []timeparse.Rule) string {
	if r.ctx.Err() != nil {
		return ""
	}
	r.setCurrent(source)
	name := filepath.Base(source)
	hash, size, err := HashFile(source)
	if err != nil {
		m.record(r, source, "", "failed", err.Error())
		return ""
	}
	stat, err := os.Stat(source)
	if err != nil {
		m.record(r, source, hash, "failed", "读取源文件时间："+err.Error())
		return ""
	}
	res := m.ingest(r, source, name, hash, size, assetMeta{ModTime: stat.ModTime()}, dupAutoSkip,
		func(relPath string) (int64, error) {
			return m.commitLocal(r, source, relPath)
		}, rules)
	if res.Hash == "" {
		return ""
	}
	// 已有内容只有处于正常可见的 ready 状态才加入相册；隐藏与回收站内容静默跳过。
	asset, err := m.store.GetAsset(context.Background(), res.Hash)
	if err != nil || asset.Status != "ready" {
		return ""
	}
	return res.Hash
}

func mergeExtCounts(a, b []ExtCount) []ExtCount {
	index := make(map[string]int, len(a))
	out := append([]ExtCount(nil), a...)
	for i := range out {
		index[out[i].Ext] = i
	}
	for _, item := range b {
		if i, ok := index[item.Ext]; ok {
			out[i].Count += item.Count
		} else {
			index[item.Ext] = len(out)
			out = append(out, item)
		}
	}
	return out
}
