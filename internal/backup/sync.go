// Package backup 实现停服后的本地 library 到另一位置的增量备份。
//
// 目标保持为普通的 library：library.sqlite 与 blobs/ 的相对结构不变。
// 目标上一份成功提交的数据库就是上一份文件清单；本包不会枚举目标目录，
// 也不会重新读取或校验已经成功复制过的原图。
package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"iphoto/internal/config"
	"iphoto/internal/store"
)

const (
	// databaseName、blobsName 与 iphoto 的 library 布局保持一致。
	databaseName = "library.sqlite"
	blobsName    = "blobs"
	// lockName 只在备份期间存在，崩溃后留下的旧锁不会被自动忽略。
	lockName = ".iphoto-backup.lock"
	// incompleteName 记录上一轮中因源端缺失/不可读而未能复制的路径。
	// 它让目标旧数据库不能把这些条目误当成“文件已经在目标上”的证明。
	incompleteName = ".iphoto-backup-incomplete"
)

// Report 是一次备份的结果。BytesCopied 只统计原图内容，不包含数据库文件。
type Report struct {
	Target           string    `json:"target"`
	FilesTotal       int       `json:"files_total"`
	FilesCopied      int       `json:"files_copied"`
	FilesSkipped     int       `json:"files_skipped"`
	FilesUnavailable int       `json:"files_unavailable"`
	BytesCopied      int64     `json:"bytes_copied"`
	DatabaseCopied   bool      `json:"database_copied"`
	Warnings         []Warning `json:"warnings,omitempty"`
}

// Warning 记录源数据本身的不一致。备份继续执行；若源文件可以读取，会按磁盘
// 实际内容复制，不会为了修正数据库记录而改写任何元数据。
type Warning struct {
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

func (r *Report) addWarning(path, message string) {
	r.Warnings = append(r.Warnings, Warning{Path: path, Message: message})
}

type asset struct {
	hash    string
	relPath string
	size    int64
}

type copiedFile struct {
	bytes int64
	hash  string
}

// Progress 是增量复制阶段的机器无关进度。BytesDone/BytesTotal 指原图内容字节，
// 不把跳过的文件和数据库替换计入已复制字节。
type Progress struct {
	Phase      string
	FilesTotal int
	FilesDone  int
	BytesTotal int64
	BytesDone  int64
}

type ProgressFunc func(Progress)

// sourceFileError 表示问题在读取源文件这一侧（缺失、不是普通文件或读取失败）。
// 调用方将其记为警告；目标写入失败则是必须中止备份的操作错误。
type sourceFileError struct {
	err error
}

func (e *sourceFileError) Error() string { return e.err.Error() }
func (e *sourceFileError) Unwrap() error { return e.err }

// Sync 把 paths.Library 增量复制到 target。target 指向目标机器上的 library
// 目录本身。调用方必须已停止 iphoto，并保证目标只由备份写入。
func Sync(ctx context.Context, paths config.Paths, target string) (Report, error) {
	return SyncWithProgress(ctx, paths, target, nil)
}

// SyncWithProgress 与 Sync 相同，并在开始及每复制一批字节后报告进度。
func SyncWithProgress(ctx context.Context, paths config.Paths, target string, progress ProgressFunc) (Report, error) {
	report := Report{Target: target}
	targetPath, err := validateTargetPath(paths, target)
	if err != nil {
		return report, err
	}
	if err := os.MkdirAll(targetPath, 0o755); err != nil {
		return report, fmt.Errorf("创建备份目标目录: %w", err)
	}
	// 解析符号链接后再检查一次，避免目标通过链接落进源 library。
	if err := ensureTargetDoesNotOverlapSource(paths, targetPath); err != nil {
		return report, err
	}
	if err := os.MkdirAll(filepath.Join(targetPath, blobsName), 0o755); err != nil {
		return report, fmt.Errorf("创建目标 blobs 目录: %w", err)
	}
	report.Target = targetPath

	unlock, err := acquireTargetLock(targetPath)
	if err != nil {
		return report, err
	}
	defer unlock()

	incomplete, err := readIncompleteTarget(targetPath)
	if err != nil {
		return report, err
	}
	oldAssets, oldDBHash, oldDBExists, err := readTargetManifest(ctx, targetPath)
	if err != nil {
		return report, err
	}
	oldByPath := indexAssets(oldAssets)
	// 上一轮源端不可用的条目没有 blob，不能因为目标数据库里有对应记录就跳过。
	for rel := range incomplete {
		delete(oldByPath, rel)
	}
	nextIncomplete := make(map[string]struct{}, len(incomplete))
	for rel := range incomplete {
		nextIncomplete[rel] = struct{}{}
	}

	srcStore, err := store.OpenMaintenance(paths.DB, false)
	if err != nil {
		return report, fmt.Errorf("打开源数据库: %w", err)
	}
	schemaVersion, err := srcStore.SchemaVersion()
	if err != nil {
		srcStore.Close()
		return report, fmt.Errorf("读取源数据库 schema 版本: %w", err)
	}
	if latest := store.LatestSchemaVersion(); schemaVersion != latest {
		srcStore.Close()
		return report, fmt.Errorf("源数据库 schema 版本为 %d，当前工具需要 %d；请先启动当前版本 iphoto 完成迁移",
			schemaVersion, latest)
	}
	if err := srcStore.CheckpointWAL(ctx); err != nil {
		srcStore.Close()
		return report, fmt.Errorf("准备源数据库文件: %w", err)
	}
	sourceAssets, err := srcStore.ListBackupAssets(ctx)
	if err != nil {
		srcStore.Close()
		return report, err
	}
	if err := srcStore.Close(); err != nil {
		return report, fmt.Errorf("关闭源数据库: %w", err)
	}

	report.FilesTotal = len(sourceAssets)
	desired := make([]asset, 0, len(sourceAssets))
	for _, row := range sourceAssets {
		rel, err := validateRelPath(row.RelPath)
		if err != nil {
			report.FilesUnavailable++
			report.addWarning(row.RelPath, "资产路径非法，未复制: "+err.Error())
			continue
		}
		desired = append(desired, asset{hash: row.Hash, relPath: rel, size: row.Size})
	}

	// 源数据库文件与资产列表来自同一次停服状态。不导出、不改写数据库结构，
	// 只在全部新 blob 写完后把普通 SQLite 文件原子切换为目标数据库。
	sourceDBHash, err := hashFile(paths.DB)
	if err != nil {
		return report, fmt.Errorf("读取源数据库: %w", err)
	}

	bytesTotal := int64(0)
	for _, item := range desired {
		if old, ok := oldByPath[item.relPath]; !ok || old.hash != item.hash {
			if _, skipped := oldByPath[item.relPath]; !skipped {
				bytesTotal += item.size
			}
		}
	}
	bytesDone := int64(0)
	filesDone := 0
	if progress != nil {
		progress(Progress{Phase: "copy", FilesTotal: report.FilesTotal, BytesTotal: bytesTotal})
	}
	for _, item := range desired {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if old, ok := oldByPath[item.relPath]; ok {
			// 大小只是数据库中的附加字段，不能当作另一个内容身份。相同路径
			// 与相同 hash 已经足够；源库中大小记录的修正不应触发文件重传。
			if old.hash == item.hash {
				report.FilesSkipped++
				filesDone++
				continue
			}
			return report, fmt.Errorf("目标旧数据库在路径 %q 引用了另一份内容，不能在该数据库仍有效时覆盖它",
				item.relPath)
		}
		copied, err := installFileAtProgress(
			paths.BlobPath(item.relPath),
			filepath.Join(targetPath, blobsName, filepath.FromSlash(item.relPath)),
			item.hash, item.size, false,
			func(n int64) {
				bytesDone += n
				if progress != nil {
					progress(Progress{Phase: "copy", FilesTotal: report.FilesTotal, FilesDone: filesDone,
						BytesTotal: bytesTotal, BytesDone: bytesDone})
				}
			},
		)
		if err != nil {
			var sourceErr *sourceFileError
			if errors.As(err, &sourceErr) {
				report.FilesUnavailable++
				report.addWarning(item.relPath, "源原图未复制: "+sourceErr.Error())
				nextIncomplete[item.relPath] = struct{}{}
				filesDone++
				continue
			}
			return report, fmt.Errorf("复制原图 %s: %w", item.relPath, err)
		}
		report.FilesCopied++
		report.BytesCopied += copied.bytes
		filesDone++
		delete(nextIncomplete, item.relPath)
		if copied.bytes != item.size {
			report.addWarning(item.relPath, fmt.Sprintf(
				"源原图大小与数据库记录不一致：磁盘 %d，数据库 %d（已按磁盘内容复制）",
				copied.bytes, item.size))
		}
		if copied.hash != item.hash {
			report.addWarning(item.relPath,
				"源原图内容 hash 与数据库记录不一致（已按磁盘内容复制）")
		}
	}

	// 这份“源端不可用”清单必须先于新数据库提交；否则新数据库中的记录会让
	// 下一轮误以为那个尚未写入的文件已经存在。它也必须在恢复可用并复制成功后
	// 删除，使后续轮次能继续用目标数据库做清单。
	if err := writeIncompleteTarget(targetPath, nextIncomplete); err != nil {
		return report, fmt.Errorf("写入备份告警清单: %w", err)
	}
	if !oldDBExists || oldDBHash != sourceDBHash {
		if progress != nil {
			progress(Progress{Phase: "database", FilesTotal: report.FilesTotal, FilesDone: filesDone,
				BytesTotal: bytesTotal, BytesDone: bytesDone})
		}
		if err := installDatabase(targetPath, paths.DB, sourceDBHash); err != nil {
			return report, fmt.Errorf("写入目标数据库: %w", err)
		}
		report.DatabaseCopied = true
	}
	return report, nil
}

func validateTargetPath(paths config.Paths, target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", errors.New("必须用 --target 指定目标 library 目录")
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("解析目标路径: %w", err)
	}
	abs = filepath.Clean(abs)
	if err := ensureSourceDoesNotContainTarget(paths, abs); err != nil {
		return "", err
	}
	return abs, nil
}

func ensureSourceDoesNotContainTarget(paths config.Paths, target string) error {
	source, err := filepath.Abs(paths.Library)
	if err != nil {
		return fmt.Errorf("解析源 library 路径: %w", err)
	}
	if pathsOverlap(filepath.Clean(source), target) {
		return fmt.Errorf("备份目标不能与源 library 重叠：源 %q，目标 %q", source, target)
	}
	return nil
}

func ensureTargetDoesNotOverlapSource(paths config.Paths, target string) error {
	source, err := filepath.Abs(paths.Library)
	if err != nil {
		return fmt.Errorf("解析源 library 路径: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(source); err == nil {
		source = resolved
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	if pathsOverlap(filepath.Clean(source), filepath.Clean(target)) {
		return fmt.Errorf("备份目标不能与源 library 重叠：源 %q，目标 %q", source, target)
	}
	return nil
}

// pathsOverlap 判断两个绝对路径是否存在包含关系（相同也算）。
func pathsOverlap(a, b string) bool {
	return pathWithin(a, b) || pathWithin(b, a)
}

func pathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func acquireTargetLock(target string) (func(), error) {
	lockPath := filepath.Join(target, lockName)
	file, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("目标上已有备份锁 %s；请确认没有其他备份在运行，再手动删除旧锁后重试", lockPath)
		}
		return nil, fmt.Errorf("创建目标备份锁: %w", err)
	}
	_, writeErr := fmt.Fprintf(file, "pid=%d\nstarted=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(lockPath)
		if writeErr != nil {
			return nil, fmt.Errorf("写入目标备份锁: %w", writeErr)
		}
		return nil, fmt.Errorf("关闭目标备份锁: %w", closeErr)
	}
	return func() { _ = os.Remove(lockPath) }, nil
}

type incompleteTargetState struct {
	Version int      `json:"version"`
	Paths   []string `json:"paths"`
}

// readIncompleteTarget 读取上一轮源端不可用、因而没有复制到目标的路径。
// 该小文件只用于修正目标旧数据库作为文件清单时的例外，不进入目标 library
// 的业务数据，也不会被 iphoto 读取。
func readIncompleteTarget(target string) (map[string]struct{}, error) {
	raw, err := os.ReadFile(filepath.Join(target, incompleteName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]struct{}{}, nil
		}
		return nil, fmt.Errorf("读取目标备份告警清单: %w", err)
	}
	var state incompleteTargetState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("解析目标备份告警清单: %w", err)
	}
	if state.Version != 1 {
		return nil, fmt.Errorf("目标备份告警清单版本不受支持: %d", state.Version)
	}
	out := make(map[string]struct{}, len(state.Paths))
	for _, rel := range state.Paths {
		out[rel] = struct{}{}
	}
	return out, nil
}

// writeIncompleteTarget 原子替换告警清单；没有未复制路径时删除该文件。
// 调用位置必须在目标数据库切换之前，这样中断时旧数据库仍配着不会误判的清单。
func writeIncompleteTarget(target string, paths map[string]struct{}) error {
	finalPath := filepath.Join(target, incompleteName)
	if len(paths) == 0 {
		if err := os.Remove(finalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	list := make([]string, 0, len(paths))
	for rel := range paths {
		list = append(list, rel)
	}
	sort.Strings(list)
	raw, err := json.Marshal(incompleteTargetState{Version: 1, Paths: list})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(target, ".itkit-incomplete-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}
	committed = true
	return nil
}

// readTargetManifest 将目标上一份 library.sqlite 顺序复制到本地临时文件后
// 只读取它的资产表。目标数据库不会通过局域网直接被 SQLite 随机访问，
// 也不做任何目录枚举。不存在旧数据库时表示首次备份。
func readTargetManifest(ctx context.Context, target string) ([]store.BackupAsset, string, bool, error) {
	source, err := os.Open(filepath.Join(target, databaseName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", false, nil
		}
		return nil, "", false, fmt.Errorf("读取目标旧数据库: %w", err)
	}
	defer source.Close()

	temp, err := os.CreateTemp("", "iphoto-target-library-*.sqlite")
	if err != nil {
		return nil, "", false, fmt.Errorf("创建目标数据库本地临时文件: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(temp, hasher), source); err != nil {
		temp.Close()
		return nil, "", false, fmt.Errorf("复制目标旧数据库到本地: %w", err)
	}
	if err := temp.Close(); err != nil {
		return nil, "", false, fmt.Errorf("关闭目标数据库临时文件: %w", err)
	}

	oldStore, err := store.OpenMaintenance(tempPath, true)
	if err != nil {
		return nil, "", false, fmt.Errorf("打开目标旧数据库失败（不会改动目标）: %w", err)
	}
	assets, err := oldStore.ListBackupAssets(ctx)
	oldStore.Close()
	if err != nil {
		return nil, "", false, fmt.Errorf("读取目标旧数据库资产: %w", err)
	}
	return assets, hex.EncodeToString(hasher.Sum(nil)), true, nil
}

// indexAssets 读取目标旧数据库中的文件清单。这里不使用源数据校验：旧库中
// 的非法路径或畸形 hash 可能正是上一轮按警告复制过去的源数据。非法路径
// 不可能是当前有效资产的查找键，忽略即可；同一路径出现冲突记录时不再把
// 它当作可信基线，让当前有效路径走新增复制分支。
func indexAssets(rows []store.BackupAsset) map[string]asset {
	out := make(map[string]asset, len(rows))
	for _, row := range rows {
		rel, err := validateRelPath(row.RelPath)
		if err != nil {
			continue
		}
		if previous, exists := out[rel]; exists && (previous.hash != row.Hash || previous.size != row.Size) {
			delete(out, rel)
			continue
		}
		out[rel] = asset{hash: row.Hash, relPath: rel, size: row.Size}
	}
	return out
}

func validateRelPath(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("路径为空")
	}
	if strings.Contains(raw, `\`) || strings.HasPrefix(raw, "/") {
		return "", errors.New("必须是斜杠分隔的相对路径")
	}
	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("路径越出 blobs 目录")
	}
	if clean != raw {
		return "", errors.New("路径不是规范形式")
	}
	return clean, nil
}

// installFileAt 将一个新文件写到目标路径，写入期间计算 SHA-256，最后原子替换
// 目标路径。strict 为 true 时在提交前要求大小与 hash 完全吻合（用于数据库文件）；
// 原图使用非 strict 模式，由调用方把源端不一致记成警告并保留磁盘上的实际内容。
// 临时文件用随机名且只清理自己已知的路径，不枚举目录。
func installFileAt(
	srcPath, finalPath, expectedHash string, expectedSize int64, strict bool,
) (copiedFile, error) {
	return installFileAtProgress(srcPath, finalPath, expectedHash, expectedSize, strict, nil)
}

func installFileAtProgress(
	srcPath, finalPath, expectedHash string, expectedSize int64, strict bool, progress func(int64),
) (copiedFile, error) {
	var zero copiedFile
	src, err := os.Open(srcPath)
	if err != nil {
		return zero, &sourceFileError{err: fmt.Errorf("打开源文件: %w", err)}
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return zero, &sourceFileError{err: fmt.Errorf("读取源文件信息: %w", err)}
	}
	if !info.Mode().IsRegular() {
		return zero, &sourceFileError{err: errors.New("源路径不是普通文件")}
	}
	if expectedSize < 0 {
		expectedSize = info.Size()
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return zero, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(finalPath), ".itkit-part-*")
	if err != nil {
		return zero, err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		tmp.Close()
		return zero, err
	}
	hasher := sha256.New()
	var (
		n   int64
		buf = make([]byte, 256*1024)
	)
	for {
		read, readErr := src.Read(buf)
		if read > 0 {
			n += int64(read)
			_, _ = hasher.Write(buf[:read])
			if _, writeErr := tmp.Write(buf[:read]); writeErr != nil {
				tmp.Close()
				return zero, writeErr
			}
			if progress != nil {
				progress(int64(read))
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			tmp.Close()
			return zero, &sourceFileError{err: fmt.Errorf("读取源文件: %w", readErr)}
		}
	}
	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if strict {
		if n != expectedSize {
			tmp.Close()
			return zero, fmt.Errorf("写入字节数 %d，期望 %d", n, expectedSize)
		}
		if gotHash != expectedHash {
			tmp.Close()
			return zero, fmt.Errorf("检查内容 hash 不一致：得到 %s，期望 %s", gotHash, expectedHash)
		}
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return zero, err
	}
	if err := tmp.Close(); err != nil {
		return zero, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return zero, err
	}
	committed = true
	return copiedFile{bytes: n, hash: gotHash}, nil
}

func installDatabase(target, sourceDB, expectedHash string) error {
	if _, err := installFileAt(
		sourceDB, filepath.Join(target, databaseName), expectedHash, -1, true,
	); err != nil {
		return err
	}
	return nil
}

func hashFile(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}
