package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"iphoto/internal/config"
	"iphoto/internal/importer"
	"iphoto/internal/media"
	"iphoto/internal/store"
	"iphoto/internal/timeparse"
)

const (
	RepairUpdateTechnical = "update_technical"
	RepairReplaceContent  = "replace_content"
	RepairDeleteMissing   = "delete_missing"
	RepairImportOrphan    = "import_orphan"
)

// RepairAction 是确认后才会执行的一项变更。Kind 决定 ApplyRepair 的重新核对和动作。
type RepairAction struct {
	Kind         string `json:"kind"`
	Hash         string `json:"hash"`
	NewHash      string `json:"new_hash,omitempty"`
	OriginalName string `json:"original_name,omitempty"`
	RelPath      string `json:"rel_path,omitempty"`
	Detail       string `json:"detail"`
}

type RepairPlan struct {
	Deep       bool           `json:"deep"`
	Checked    int            `json:"checked"`
	Hashed     int            `json:"hashed"`
	Actions    []RepairAction `json:"actions"`
	Conflicts  []string       `json:"conflicts"`
	DurationMS int64          `json:"duration_ms"`
}

type RepairResult struct {
	Applied int            `json:"applied"`
	Skipped []string       `json:"skipped,omitempty"`
	Failed  []string       `json:"failed,omitempty"`
	Actions []RepairAction `json:"applied_actions,omitempty"`
}

// PlanIntegrity 只读取文件和数据库，列出需要在确认后执行的修复。
func PlanIntegrity(ctx context.Context, st *store.Store, paths config.Paths, deep bool) (RepairPlan, error) {
	started := time.Now()
	plan := RepairPlan{Deep: deep, Actions: []RepairAction{}, Conflicts: []string{}}
	hashes, err := st.AllAssetHashes(ctx)
	if err != nil {
		return plan, err
	}
	knownPaths, err := st.AllAssetRelPaths(ctx)
	if err != nil {
		return plan, err
	}
	assets, err := st.ListAssetsByStatus(ctx, "ready")
	if err != nil {
		return plan, err
	}
	for _, a := range assets {
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		plan.Checked++
		abs := paths.BlobPath(a.RelPath)
		info, statErr := os.Stat(abs)
		if statErr != nil || !info.Mode().IsRegular() {
			plan.Actions = append(plan.Actions, RepairAction{
				Kind: RepairDeleteMissing, Hash: a.Hash, OriginalName: a.OriginalName,
				RelPath: a.RelPath, Detail: "原文件不存在，删除数据库记录（含关联，数据库快照在确认后保存）",
			})
			continue
		}
		actualHash := ""
		if info.Size() != a.Size || deep {
			sum, _, hashErr := importer.HashFile(abs)
			if hashErr != nil {
				plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s：重算哈希失败：%v", a.RelPath, hashErr))
				continue
			}
			plan.Hashed++
			actualHash = sum
		}
		if actualHash != "" && actualHash != a.Hash {
			if _, exists := hashes[actualHash]; exists {
				plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s：内容已变为 %s，但该哈希已在库中，未自动合并", a.RelPath, shortHash(actualHash)))
			} else if used, _ := st.PhoneMediaHasHash(ctx, actualHash); used {
				plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s：新内容哈希存在于手机同步账本，未自动恢复", a.RelPath))
			} else {
				plan.Actions = append(plan.Actions, RepairAction{
					Kind: RepairReplaceContent, Hash: a.Hash, NewHash: actualHash,
					OriginalName: a.OriginalName, RelPath: a.RelPath,
					Detail: fmt.Sprintf("文件内容已变化：%s → %s；建立新资产并继承标签、相册、备注等关联", shortHash(a.Hash), shortHash(actualHash)),
				})
			}
			continue
		}
		if info.Size() != a.Size || deep {
			fact, factErr := inspectFact(ctx, abs, a.OriginalName)
			if factErr != nil {
				plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s：探测实际媒体信息失败：%v", a.RelPath, factErr))
				continue
			}
			detail := technicalDifference(st, ctx, a, info.Size(), fact, deep)
			if detail != "" {
				plan.Actions = append(plan.Actions, RepairAction{
					Kind: RepairUpdateTechnical, Hash: a.Hash, OriginalName: a.OriginalName,
					RelPath: a.RelPath, Detail: detail,
				})
			}
		}
	}
	guardAllMissing(paths, &plan)

	err = filepath.WalkDir(paths.Blobs, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if p != paths.Blobs && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(paths.Blobs, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if _, ok := knownPaths[rel]; ok {
			return nil
		}
		if !media.IsSupported(d.Name()) {
			return nil
		}
		sum, size, err := importer.HashFile(p)
		if err != nil {
			plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s：无法读取孤儿文件：%v", rel, err))
			return nil
		}
		if _, exists := hashes[sum]; exists {
			plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s：文件内容对应库内已有记录，不能重复登记", rel))
			return nil
		}
		if used, _ := st.PhoneMediaHasHash(ctx, sum); used {
			plan.Conflicts = append(plan.Conflicts, fmt.Sprintf("%s：文件哈希存在于手机同步账本，未自动恢复为资产", rel))
			return nil
		}
		plan.Actions = append(plan.Actions, RepairAction{
			Kind: RepairImportOrphan, NewHash: sum, RelPath: rel,
			OriginalName: filepath.Base(filepath.FromSlash(rel)),
			Detail:       fmt.Sprintf("孤儿原文件 %d 字节，按内容哈希重新登记为资产（不复制、不移动）", size),
		})
		return nil
	})
	if err != nil {
		return plan, err
	}
	sort.SliceStable(plan.Actions, func(i, j int) bool {
		if plan.Actions[i].Kind != plan.Actions[j].Kind {
			return plan.Actions[i].Kind < plan.Actions[j].Kind
		}
		return plan.Actions[i].RelPath < plan.Actions[j].RelPath
	})
	plan.DurationMS = time.Since(started).Milliseconds()
	return plan, nil
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

type inspectedFact struct {
	size   int64
	mime   string
	width  int
	height int
	video  *store.VideoMetadata
}

func inspectFact(ctx context.Context, abs, name string) (inspectedFact, error) {
	info, err := os.Stat(abs)
	if err != nil {
		return inspectedFact{}, err
	}
	fact := inspectedFact{size: info.Size(), mime: media.MIMEOf(name)}
	if media.IsVideo(name) {
		p, err := media.ProbeVideo(ctx, abs)
		if err != nil {
			return fact, err
		}
		fact.mime = "video/mp4"
		fact.width, fact.height = p.Width, p.Height
		fact.video = &store.VideoMetadata{DurationMS: p.DurationMS, VideoCodec: p.VideoCodec,
			VideoBitRate: p.VideoBitRate, AudioBitRate: p.AudioBitRate, Width: p.Width, Height: p.Height}
		return fact, nil
	}
	mi, err := media.Inspect(abs)
	if err != nil {
		return fact, err
	}
	if mi.MIME != "" {
		fact.mime = mi.MIME
	}
	fact.width, fact.height = mi.Width, mi.Height
	return fact, nil
}

func technicalDifference(st *store.Store, ctx context.Context, a store.Asset, actualSize int64, fact inspectedFact, deep bool) string {
	diffs := make([]string, 0, 4)
	if actualSize != a.Size {
		diffs = append(diffs, fmt.Sprintf("大小 %d → %d", a.Size, actualSize))
	}
	if fact.mime != a.Mime {
		diffs = append(diffs, fmt.Sprintf("MIME %s → %s", a.Mime, fact.mime))
	}
	aw, ah := 0, 0
	if a.Width != nil {
		aw = *a.Width
	}
	if a.Height != nil {
		ah = *a.Height
	}
	if fact.width > 0 && fact.height > 0 && (fact.width != aw || fact.height != ah) {
		diffs = append(diffs, fmt.Sprintf("尺寸 %d×%d → %d×%d", aw, ah, fact.width, fact.height))
	}
	if fact.video != nil {
		if old, err := st.GetVideoMetadata(ctx, a.Hash); err == nil {
			if old.DurationMS != fact.video.DurationMS {
				diffs = append(diffs, fmt.Sprintf("时长 %dms → %dms", old.DurationMS, fact.video.DurationMS))
			}
			if old.VideoCodec != fact.video.VideoCodec || old.VideoBitRate != fact.video.VideoBitRate {
				diffs = append(diffs, fmt.Sprintf("编码/码率 %s %d → %s %d", old.VideoCodec, old.VideoBitRate, fact.video.VideoCodec, fact.video.VideoBitRate))
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			diffs = append(diffs, "补齐视频技术信息")
		}
	}
	if len(diffs) == 0 {
		return ""
	}
	return "文件事实与数据库不一致：" + strings.Join(diffs, "；")
}

// ApplyIntegrity 重新核对计划中的每项再执行；单项失败不妨碍无关项。
func ApplyIntegrity(ctx context.Context, st *store.Store, paths config.Paths, plan RepairPlan) RepairResult {
	result := RepairResult{Actions: []RepairAction{}}
	for _, action := range plan.Actions {
		if err := ctx.Err(); err != nil {
			result.Failed = append(result.Failed, "已取消："+err.Error())
			break
		}
		ok, msg := applyIntegrityAction(ctx, st, paths, plan.Deep, action)
		if ok {
			result.Applied++
			result.Actions = append(result.Actions, action)
		} else if msg == "对象已变化或不再适用，已跳过" {
			result.Skipped = append(result.Skipped, msg+": "+action.RelPath)
		} else {
			result.Failed = append(result.Failed, action.RelPath+": "+msg)
		}
	}
	return result
}

func applyIntegrityAction(ctx context.Context, st *store.Store, paths config.Paths, deep bool, action RepairAction) (bool, string) {
	switch action.Kind {
	case RepairDeleteMissing:
		if _, err := os.Stat(paths.BlobPath(action.RelPath)); err == nil {
			return false, "对象已变化或不再适用，已跳过"
		}
		if err := st.DeleteAssetRecordAndCover(ctx, action.Hash); err != nil {
			return false, err.Error()
		}
		return true, ""
	case RepairImportOrphan:
		abs := paths.BlobPath(action.RelPath)
		hash, size, err := importer.HashFile(abs)
		if err != nil || hash != action.NewHash {
			return false, "对象已变化或不再适用，已跳过"
		}
		if _, err := st.GetAsset(ctx, hash); err == nil {
			return false, "对象已变化或不再适用，已跳过"
		}
		return importOrphan(ctx, st, paths, action, size)
	case RepairUpdateTechnical:
		return updateTechnical(ctx, st, paths, deep, action)
	case RepairReplaceContent:
		return replaceContent(ctx, st, paths, action)
	default:
		return false, "未知修复类型"
	}
}

func updateTechnical(ctx context.Context, st *store.Store, paths config.Paths, deep bool, action RepairAction) (bool, string) {
	a, err := st.GetAsset(ctx, action.Hash)
	if err != nil || a.Status != "ready" {
		return false, "对象已变化或不再适用，已跳过"
	}
	abs := paths.BlobPath(a.RelPath)
	info, err := os.Stat(abs)
	if err != nil {
		return false, "原文件已经消失，需重新扫描"
	}
	if !deep && info.Size() == a.Size {
		return false, "对象已变化或不再适用，已跳过"
	}
	if deep {
		hash, _, err := importer.HashFile(abs)
		if err != nil || hash != a.Hash {
			return false, "内容哈希已经变化，需重新扫描"
		}
	}
	fact, err := inspectFact(ctx, abs, a.OriginalName)
	if err != nil {
		return false, err.Error()
	}
	width, height := fact.width, fact.height
	if err := st.UpdateAssetTechnical(ctx, a.Hash, fact.size, fact.mime, &width, &height); err != nil {
		return false, err.Error()
	}
	if fact.video != nil {
		if err := st.PutVideoMetadata(ctx, a.Hash, *fact.video); err != nil {
			return false, err.Error()
		}
	}
	return true, ""
}

func replaceContent(ctx context.Context, st *store.Store, paths config.Paths, action RepairAction) (bool, string) {
	a, err := st.GetAsset(ctx, action.Hash)
	if err != nil || a.Status != "ready" {
		return false, "对象已变化或不再适用，已跳过"
	}
	abs := paths.BlobPath(a.RelPath)
	hash, _, err := importer.HashFile(abs)
	if err != nil || hash != action.NewHash {
		return false, "内容哈希已经变化，需重新扫描"
	}
	if _, err := st.GetAsset(ctx, hash); err == nil {
		return false, "新哈希已经存在，未自动合并"
	}
	fact, err := inspectFact(ctx, abs, a.OriginalName)
	if err != nil {
		return false, err.Error()
	}
	relPath, storageName, err := importer.PlanTarget(paths.Blobs, a.OriginalName, hash)
	if err != nil {
		return false, err.Error()
	}
	newAbs := paths.BlobPath(relPath)
	if err := os.Rename(abs, newAbs); err != nil {
		return false, "移动新内容到哈希路径失败: " + err.Error()
	}
	width, height := fact.width, fact.height
	if _, err := st.ReplaceAssetContent(ctx, a.Hash, hash, storageName, relPath, fact.size, fact.mime,
		&width, &height, false, nil, fact.video); err != nil {
		_ = os.Rename(newAbs, abs)
		return false, err.Error()
	}
	return true, ""
}

func importOrphan(ctx context.Context, st *store.Store, paths config.Paths, action RepairAction, size int64) (bool, string) {
	abs := paths.BlobPath(action.RelPath)
	info, err := os.Stat(abs)
	if err != nil {
		return false, "对象已变化或不再适用，已跳过"
	}
	fact, err := inspectFact(ctx, abs, action.OriginalName)
	if err != nil {
		return false, "无法识别媒体信息: " + err.Error()
	}
	stInfo, err := media.Inspect(abs)
	if err != nil && !media.IsVideo(action.OriginalName) {
		return false, "无法识别媒体信息: " + err.Error()
	}
	if !media.IsVideo(action.OriginalName) && stInfo.MIME == "" {
		stInfo.MIME = fact.mime
	}
	rules, _ := st.EnabledTimeRules(ctx)
	tr := make([]timeparse.Rule, 0, len(rules))
	for _, r := range rules {
		tr = append(tr, timeparse.Rule{ID: r.ID, Pattern: r.Pattern})
	}
	taken := timeparse.Parse(filepath.Base(abs), stInfo.TakenAt, stInfo.TakenAtTag, info.ModTime(), time.Now(), tr)
	asset := store.Asset{Hash: action.NewHash, OriginalName: action.OriginalName,
		StorageName: filepath.Base(filepath.FromSlash(action.RelPath)), RelPath: action.RelPath,
		Size: size, Mime: fact.mime, AddedAt: time.Now().Format(store.TimeLayout), Status: "importing"}
	if err := st.InsertImportingAsset(ctx, asset); err != nil {
		return false, err.Error()
	}
	width, height := fact.width, fact.height
	if err := st.MarkAssetReady(ctx, action.NewHash, size, fact.mime, &width, &height,
		timeparse.Format(taken.At), taken.Source); err != nil {
		_ = st.DeleteAssetRow(ctx, action.NewHash)
		return false, err.Error()
	}
	if fact.video != nil {
		_ = st.PutVideoMetadata(ctx, action.NewHash, *fact.video)
	}
	return true, ""
}
