package importer

import (
	"context"
	"image/color"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"iphoto/internal/store"
	"iphoto/internal/thumbs"
)

func TestScanAlbumDirectoriesRejectsWrongShape(t *testing.T) {
	root := t.TempDir()
	writePNG(t, filepath.Join(root, "good", "a.png"), color.RGBA{R: 1, A: 255})
	writePNG(t, filepath.Join(root, "deep", "next", "b.png"), color.RGBA{R: 2, A: 255})
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(root, "loose.png"), color.RGBA{R: 3, A: 255})

	scan, err := ScanAlbumDirectories(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Issues) < 3 {
		t.Fatalf("issues = %v, want 至少三个结构问题", scan.Issues)
	}
	joined := strings.Join(scan.Issues, "\n")
	for _, want := range []string{"更深层次", "没有可导入的图片", "根目录存在直属文件"} {
		if !strings.Contains(joined, want) {
			t.Errorf("issues 缺少 %q: %s", want, joined)
		}
	}
	foundGood := false
	for _, group := range scan.Groups {
		if group.Name == "good" && group.FileCount == 1 {
			foundGood = true
		}
	}
	if !foundGood {
		t.Fatalf("没有识别出合格子目录: %+v", scan.Groups)
	}
}

func TestManagerAlbumImportCreatesAndMergesAlbums(t *testing.T) {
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
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := thumbs.New(paths, logger, 1)
	qctx, cancelQueue := context.WithCancel(context.Background())
	t.Cleanup(cancelQueue)
	q.Start(qctx)
	m := NewManager(st, paths, q, logger)
	m.Workers = 1

	ctx := context.Background()
	existing, err := st.CreateAlbum(ctx, "Trip", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "albums")
	red := color.RGBA{R: 220, A: 255}
	writePNG(t, filepath.Join(root, "Trip", "a.png"), red)
	writePNG(t, filepath.Join(root, "Trip", "b.png"), color.RGBA{G: 220, A: 255})
	// 与 Trip/a.png 内容相同：不应重复存一份，但仍应加入 Work 相册。
	writePNG(t, filepath.Join(root, "Work", "a.png"), red)

	batchID, err := m.StartAlbums(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	snap := waitDone(t, m, batchID)
	if snap.Status != "done" {
		t.Fatalf("status = %s", snap.Status)
	}
	if snap.Total != 3 || snap.Processed != 3 || snap.Imported != 2 ||
		snap.DuplicateSkipped != 1 || snap.Failed != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Groups) != 2 {
		t.Fatalf("groups = %+v", snap.Groups)
	}
	for _, group := range snap.Groups {
		if group.Status != "done" || group.AlbumID == nil {
			t.Errorf("group 未归集成功: %+v", group)
		}
	}

	albums, err := st.ListAlbums(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(albums) != 2 {
		t.Fatalf("albums = %+v，应合并 Trip 而不是建重复相册", albums)
	}
	byName := map[string]store.Album{}
	for _, album := range albums {
		byName[album.Name] = album
	}
	if byName["Trip"].ID != existing.ID || byName["Trip"].Count != 2 ||
		byName["Work"].Count != 1 {
		t.Fatalf("albums after import = %+v", albums)
	}
	page, err := st.ListAssets(ctx, store.AssetFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 {
		t.Fatalf("asset total = %d, want 2（内容去重）", page.Total)
	}
}
