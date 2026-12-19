package maintenance

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"iphoto/internal/config"
	"iphoto/internal/store"
)

// DerivedCleanupKindReport 是单类派生缓存的扫描/清理统计。
type DerivedCleanupKindReport struct {
	Scanned int `json:"scanned"`
	Kept    int `json:"kept"`
	Orphans int `json:"orphans"`
	Ignored int `json:"ignored"`
	Deleted int `json:"deleted"`
	Failed  int `json:"failed"`
}

// DerivedOrphanFile 是一个没有对应资产记录的缩略图或预览图。
type DerivedOrphanFile struct {
	Kind string `json:"kind"`
	Hash string `json:"hash"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// DerivedCleanupReport 是派生缓存扫描的预览；清理后 Deleted/Failed 会填充。
type DerivedCleanupReport struct {
	Thumbs   DerivedCleanupKindReport `json:"thumbs"`
	Previews DerivedCleanupKindReport `json:"previews"`
	Orphans  []DerivedOrphanFile      `json:"orphans"`
	Errors   []string                 `json:"errors,omitempty"`
}

// PlanDerivedCleanup 只扫描、不删除文件。
// 资产表仍存在的 hash（不限状态）保留其缩略图和预览图。
func PlanDerivedCleanup(
	ctx context.Context, st *store.Store, paths config.Paths,
) (DerivedCleanupReport, error) {
	kept, err := st.AllAssetHashes(ctx)
	if err != nil {
		return DerivedCleanupReport{}, err
	}
	return scanDerivedCleanup(ctx, paths, kept)
}

func scanDerivedCleanup(
	ctx context.Context, paths config.Paths, kept map[string]struct{},
) (DerivedCleanupReport, error) {
	report := DerivedCleanupReport{Orphans: make([]DerivedOrphanFile, 0)}
	for _, target := range []struct {
		kind string
		root string
		dest *DerivedCleanupKindReport
	}{
		{"thumb", paths.Thumbs, &report.Thumbs},
		{"preview", paths.Previews, &report.Previews},
	} {
		err := filepath.WalkDir(target.root, func(path string, entry fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				if path == target.root && errors.Is(walkErr, os.ErrNotExist) {
					return nil
				}
				return walkErr
			}
			if path == target.root || entry.IsDir() {
				return nil
			}
			if entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsRegular() {
				target.dest.Ignored++
				return nil
			}
			hash, ok := derivedCacheHash(target.root, path)
			if !ok {
				target.dest.Ignored++
				return nil
			}
			target.dest.Scanned++
			if _, exists := kept[hash]; exists {
				target.dest.Kept++
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			target.dest.Orphans++
			report.Orphans = append(report.Orphans, DerivedOrphanFile{
				Kind: target.kind,
				Hash: hash,
				Path: path,
				Size: info.Size(),
			})
			return nil
		})
		if err != nil {
			return report, fmt.Errorf("扫描 %s 缓存目录: %w", target.root, err)
		}
	}
	sort.Slice(report.Orphans, func(i, j int) bool {
		if report.Orphans[i].Kind != report.Orphans[j].Kind {
			return report.Orphans[i].Kind < report.Orphans[j].Kind
		}
		return report.Orphans[i].Path < report.Orphans[j].Path
	})
	return report, nil
}

// derivedCacheHash 只接受 runtime/{thumbs,previews}/ab/cd/<hash>.jpg。
// 不符合当前命名规范的旧文件/手工文件不会被删除。
func derivedCacheHash(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 3 {
		return "", false
	}
	hash := strings.TrimSuffix(parts[2], ".jpg")
	if len(hash) != 64 || hash == parts[2] {
		return "", false
	}
	if len(parts[0]) != 2 || len(parts[1]) != 2 ||
		parts[0] != hash[:2] || parts[1] != hash[2:4] {
		return "", false
	}
	if strings.ToLower(hash) != hash {
		return "", false
	}
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != 32 {
		return "", false
	}
	return hash, true
}

// ApplyDerivedCleanup 删除预览中确认过的孤儿缓存文件。
// 不信任调用方传入的路径：重新从 kind/hash 构造预期路径，并再次确认资产记录仍不存在。
func ApplyDerivedCleanup(
	ctx context.Context, st *store.Store, paths config.Paths, plan DerivedCleanupReport,
) (DerivedCleanupReport, error) {
	kept, err := st.AllAssetHashes(ctx)
	if err != nil {
		return plan, err
	}
	result := plan
	result.Errors = nil
	for _, candidate := range plan.Orphans {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if _, exists := kept[candidate.Hash]; exists {
			continue
		}
		root, expected, ok := derivedCachePath(paths, candidate.Kind, candidate.Hash)
		if !ok || filepath.Clean(candidate.Path) != filepath.Clean(expected) {
			result.addFailure(candidate.Kind,
				fmt.Sprintf("%s: 路径不符合 %s 缓存的哈希命名规范", candidate.Path, candidate.Kind))
			continue
		}
		info, err := os.Lstat(expected)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			result.addFailure(candidate.Kind, fmt.Sprintf("%s: %v", expected, err))
			continue
		}
		if !info.Mode().IsRegular() {
			result.addFailure(candidate.Kind,
				fmt.Sprintf("%s: 不是普通文件，已跳过", expected))
			continue
		}
		if err := os.Remove(expected); err != nil {
			result.addFailure(candidate.Kind, fmt.Sprintf("%s: %v", expected, err))
			continue
		}
		if candidate.Kind == "thumb" {
			result.Thumbs.Deleted++
		} else {
			result.Previews.Deleted++
		}
		pruneEmptyDerivedDirs(root, filepath.Dir(expected))
	}
	return result, nil
}

func derivedCachePath(paths config.Paths, kind, hash string) (root, path string, ok bool) {
	switch kind {
	case "thumb":
		root = paths.Thumbs
		path = paths.ThumbPath(hash)
	case "preview":
		root = paths.Previews
		path = paths.PreviewPath(hash)
	default:
		return "", "", false
	}
	if _, valid := derivedCacheHash(root, path); !valid {
		return "", "", false
	}
	return root, path, true
}

func (r *DerivedCleanupReport) addFailure(kind, message string) {
	if kind == "thumb" {
		r.Thumbs.Failed++
	} else {
		r.Previews.Failed++
	}
	r.Errors = append(r.Errors, message)
}

// pruneEmptyDerivedDirs 只清理缓存根内已经变空的子目录；根目录本身不删除。
func pruneEmptyDerivedDirs(root, dir string) {
	root = filepath.Clean(root)
	for current := filepath.Clean(dir); current != root; current = filepath.Dir(current) {
		if !strings.HasPrefix(current, root+string(os.PathSeparator)) {
			return
		}
		if err := os.Remove(current); err != nil {
			return
		}
	}
}
