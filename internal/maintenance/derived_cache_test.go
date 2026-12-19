package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"iphoto/internal/store"
)

func TestDerivedCleanupOnlyDeletesCachesWithoutAssetRows(t *testing.T) {
	base := t.TempDir()
	paths := testPaths(base)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()

	keepReady := strings.Repeat("a", 64)
	keepHidden := strings.Repeat("b", 64)
	keepTrashed := strings.Repeat("c", 64)
	keepMissing := strings.Repeat("d", 64)
	orphanThumb := strings.Repeat("e", 64)
	orphanPreview := strings.Repeat("f", 64)
	for _, status := range []struct {
		hash, status string
	}{
		{keepReady, "ready"},
		{keepHidden, "hidden"},
		{keepTrashed, "trashed"},
		{keepMissing, "missing"},
	} {
		insertCleanupAsset(t, st, status.hash, status.status)
	}

	writeCacheFile(t, paths.ThumbPath(keepReady), 10)
	writeCacheFile(t, paths.PreviewPath(keepReady), 11)
	writeCacheFile(t, paths.ThumbPath(keepHidden), 12)
	writeCacheFile(t, paths.PreviewPath(keepTrashed), 13)
	writeCacheFile(t, paths.ThumbPath(keepMissing), 14)
	writeCacheFile(t, paths.ThumbPath(orphanThumb), 15)
	writeCacheFile(t, paths.PreviewPath(orphanThumb), 16)
	writeCacheFile(t, paths.PreviewPath(orphanPreview), 17)
	writeCacheFile(t, filepath.Join(paths.Thumbs, "unknown.txt"), 18)
	writeCacheFile(t, filepath.Join(paths.Previews, "aa", "bb", "not-a-hash.jpg"), 19)

	plan, err := PlanDerivedCleanup(ctx, st, paths)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Thumbs.Scanned != 4 || plan.Thumbs.Kept != 3 ||
		plan.Thumbs.Orphans != 1 || plan.Thumbs.Ignored != 1 {
		t.Fatalf("thumb plan = %+v", plan.Thumbs)
	}
	if plan.Previews.Scanned != 4 || plan.Previews.Kept != 2 ||
		plan.Previews.Orphans != 2 || plan.Previews.Ignored != 1 {
		t.Fatalf("preview plan = %+v", plan.Previews)
	}
	if len(plan.Orphans) != 3 {
		t.Fatalf("orphans = %d, want 3", len(plan.Orphans))
	}
	for _, file := range plan.Orphans {
		if _, err := os.Stat(file.Path); err != nil {
			t.Fatalf("preview must not delete %s: %v", file.Path, err)
		}
	}

	result, err := ApplyDerivedCleanup(ctx, st, paths, plan)
	if err != nil {
		t.Fatal(err)
	}
	if result.Thumbs.Deleted != 1 || result.Previews.Deleted != 2 ||
		result.Thumbs.Failed != 0 || result.Previews.Failed != 0 {
		t.Fatalf("apply result = %+v", result)
	}
	for _, path := range []string{
		paths.ThumbPath(orphanThumb),
		paths.PreviewPath(orphanThumb),
		paths.PreviewPath(orphanPreview),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("orphan %s still exists: %v", path, err)
		}
	}
	for _, path := range []string{
		paths.ThumbPath(keepReady),
		paths.PreviewPath(keepReady),
		paths.ThumbPath(keepHidden),
		paths.PreviewPath(keepTrashed),
		paths.ThumbPath(keepMissing),
		filepath.Join(paths.Thumbs, "unknown.txt"),
		filepath.Join(paths.Previews, "aa", "bb", "not-a-hash.jpg"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("file should be kept %s: %v", path, err)
		}
	}
	// 空掉的 ab/cd 子目录被清理，但缓存根目录保留。
	if _, err := os.Stat(filepath.Dir(paths.ThumbPath(orphanThumb))); !os.IsNotExist(err) {
		t.Fatalf("empty orphan thumb directory should be removed: %v", err)
	}
	if _, err := os.Stat(paths.Thumbs); err != nil {
		t.Fatalf("thumb root should remain: %v", err)
	}

	again, err := PlanDerivedCleanup(ctx, st, paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Orphans) != 0 {
		t.Fatalf("second scan orphans = %+v", again.Orphans)
	}
}

func insertCleanupAsset(t *testing.T, st *store.Store, hash, status string) {
	t.Helper()
	_, err := st.DB().Exec(`
		INSERT INTO assets
			(hash, original_name, storage_name, rel_path, size, mime, added_at, status)
		VALUES (?, ?, ?, ?, 1, 'image/jpeg', '2024-01-01T00:00:00', ?)`,
		hash, hash+".jpg", hash+".jpg", hash[:2]+"/"+hash[2:4]+"/"+hash+".jpg", status)
	if err != nil {
		t.Fatalf("insert asset %s: %v", hash, err)
	}
}

func writeCacheFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}
