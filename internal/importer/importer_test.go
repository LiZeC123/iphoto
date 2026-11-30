package importer

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"iphoto/internal/config"
	"iphoto/internal/media"
	"iphoto/internal/store"
	"iphoto/internal/thumbs"
)

func TestManagerImportAndReplaceDuplicate(t *testing.T) {
	base := t.TempDir()
	paths := testPaths(base)
	if err := paths.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := thumbs.New(paths, logger, 1)
	qctx, cancelQueue := context.WithCancel(context.Background())
	t.Cleanup(cancelQueue)
	q.Start(qctx)

	m := NewManager(st, paths, q, logger)
	m.Workers = 1 // 顺序处理，保证去重结果可预期

	src := filepath.Join(base, "src")
	sameColor := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	writePNG(t, filepath.Join(src, "a.png"), sameColor)
	writePNG(t, filepath.Join(src, "b.png"), color.RGBA{R: 200, G: 100, B: 50, A: 255})
	writePNG(t, filepath.Join(src, "copy-of-a.png"), sameColor) // 内容同、名字不同 → pending
	writePNG(t, filepath.Join(src, "sub", "a.png"), sameColor)  // 内容与名字都同 → skip

	batchID, err := m.Start(src, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	snap := waitDone(t, m, batchID)
	if snap.Status != "done" {
		t.Fatalf("status = %s", snap.Status)
	}
	if snap.Total != 4 || snap.Processed != 4 {
		t.Fatalf("total/processed = %d/%d, want 4/4", snap.Total, snap.Processed)
	}
	if snap.Imported != 2 || snap.DuplicateSkipped != 1 || snap.DuplicatePending != 1 || snap.Failed != 0 {
		t.Fatalf("统计不符: %+v", snap)
	}

	ctx := context.Background()
	page, err := st.ListAssets(ctx, store.AssetFilter{})
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	if page.Total != 2 {
		t.Fatalf("assets total = %d, want 2", page.Total)
	}
	for _, a := range page.Items {
		if a.Status != "ready" {
			t.Errorf("asset %s status = %s", a.Hash, a.Status)
		}
		if a.Width == nil || *a.Width != 8 {
			t.Errorf("asset %s 宽度未写入", a.Hash)
		}
		if _, err := os.Stat(paths.BlobPath(a.RelPath)); err != nil {
			t.Errorf("blob 缺失: %v", err)
		}
	}
	for i := 0; i < 100; i++ {
		if thumbCount(paths, page) == len(page.Items) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := thumbCount(paths, page); got != len(page.Items) {
		t.Fatalf("缩略图数量 = %d, want %d", got, len(page.Items))
	}

	dups, err := st.ListDuplicateItems(ctx, batchID)
	if err != nil {
		t.Fatalf("ListDuplicateItems: %v", err)
	}
	if len(dups) != 1 {
		t.Fatalf("duplicates = %d, want 1", len(dups))
	}
	if dups[0].ExistingName != "a.png" {
		t.Fatalf("existing name = %q", dups[0].ExistingName)
	}

	res, err := m.ResolveDuplicates(ctx, batchID, []Resolution{{ID: dups[0].ID, Action: "replace"}})
	if err != nil {
		t.Fatalf("ResolveDuplicates: %v", err)
	}
	if res.Replaced != 1 || res.Updated != 1 {
		t.Fatalf("resolve result = %+v", res)
	}

	asset, err := st.GetAsset(ctx, dups[0].Hash)
	if err != nil {
		t.Fatal(err)
	}
	if asset.OriginalName != "copy-of-a.png" || asset.StorageName != "copy-of-a.png" {
		t.Fatalf("替换后名称 = %q / %q", asset.OriginalName, asset.StorageName)
	}
	if _, err := os.Stat(paths.BlobPath(asset.RelPath)); err != nil {
		t.Fatalf("替换后 blob 缺失: %v", err)
	}

	item, err := st.GetImportItem(ctx, batchID, dups[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != "duplicate_replace" {
		t.Fatalf("item status = %s", item.Status)
	}

	rows, err := st.ReportRows(ctx, batchID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("report rows = %d, want 4", len(rows))
	}
}

func TestManagerRejectsBusyAndInvalidPath(t *testing.T) {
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
	m := NewManager(st, paths, thumbs.New(paths, logger, 1), logger)

	if _, err := m.Start(filepath.Join(base, "missing"), nil); err == nil {
		t.Fatal("不存在的目录应报错")
	}

	src := filepath.Join(base, "src")
	writePNG(t, filepath.Join(src, "a.png"), color.RGBA{R: 1, A: 255})
	if _, err := m.Start(src, nil); err != nil {
		t.Fatalf("Start: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	// 批次可能已经极快完成；只有仍在运行时才要求 ErrBusy。
	if m.ActiveBatchID() != 0 {
		if _, err := m.Start(src, nil); err == nil {
			t.Fatal("并发导入应返回 ErrBusy")
		}
	}
}

func testPaths(base string) config.Paths {
	library := filepath.Join(base, "library")
	runtimeDir := filepath.Join(base, "runtime")
	return config.Paths{
		Base:     base,
		Library:  library,
		Runtime:  runtimeDir,
		Blobs:    filepath.Join(library, "blobs"),
		DB:       filepath.Join(library, "library.sqlite"),
		Thumbs:   filepath.Join(runtimeDir, "thumbs"),
		Previews: filepath.Join(runtimeDir, "previews"),
		Trash:    filepath.Join(runtimeDir, "trash"),
		Temp:     filepath.Join(runtimeDir, "tmp"),
		Logs:     filepath.Join(runtimeDir, "logs"),
		LogFile:  filepath.Join(runtimeDir, "logs", "app.log"),
		Exports:  filepath.Join(runtimeDir, "exports"),
	}
}

func writePNG(t *testing.T, path string, c color.Color) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, c)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建图片: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("编码 PNG: %v", err)
	}
}

func waitDone(t *testing.T, m *Manager, batchID int64) Snapshot {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := m.Progress(context.Background(), batchID)
		if err != nil {
			t.Fatalf("Progress: %v", err)
		}
		if snap.Status != "running" {
			return snap
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("导入超时")
	return Snapshot{}
}

func thumbCount(paths config.Paths, page store.AssetPage) int {
	n := 0
	for _, a := range page.Items {
		if _, err := os.Stat(paths.ThumbPath(a.Hash)); err == nil {
			n++
		}
	}
	return n
}

func TestManagerCancel(t *testing.T) {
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
	m := NewManager(st, paths, thumbs.New(paths, logger, 1), logger)

	src := filepath.Join(base, "src")
	for i := 0; i < 120; i++ {
		writePNG(t, filepath.Join(src, fmt.Sprintf("img-%03d.png", i)), color.RGBA{R: uint8(i), G: 50, B: 60, A: 255})
	}
	batchID, err := m.Start(src, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := m.Cancel(batchID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	snap := waitDone(t, m, batchID)
	if snap.Status != "cancelled" {
		t.Fatalf("status = %s, want cancelled（total=%d processed=%d）", snap.Status, snap.Total, snap.Processed)
	}
	left, err := st.ListAssetsByStatus(context.Background(), "importing")
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("取消后仍有 %d 条 importing 记录", len(left))
	}
}

func TestManagerImportAppliesTags(t *testing.T) {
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
	m := NewManager(st, paths, thumbs.New(paths, logger, 1), logger)

	src := filepath.Join(base, "src")
	writePNG(t, filepath.Join(src, "tagged.png"), color.RGBA{R: 9, G: 9, B: 9, A: 255})
	if _, err := m.Start(src, []string{"旅行", " 导入 "}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	snap := waitDone(t, m, 1)
	if snap.Status != "done" || snap.Imported != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}

	tags, err := st.ListTags(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 2 {
		t.Fatalf("tags = %+v", tags)
	}
	for _, tag := range tags {
		if tag.Count != 1 {
			t.Errorf("tag %q count = %d, want 1", tag.Name, tag.Count)
		}
	}
	page, err := st.ListAssets(context.Background(), store.AssetFilter{Tag: "旅行"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 {
		t.Fatalf("按标签筛选 total = %d", page.Total)
	}
}

func TestManagerRename(t *testing.T) {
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
	m := NewManager(st, paths, thumbs.New(paths, logger, 1), logger)

	src := filepath.Join(base, "src")
	writePNG(t, filepath.Join(src, "old.png"), color.RGBA{R: 7, G: 8, B: 9, A: 255})
	if _, err := m.Start(src, nil); err != nil {
		t.Fatalf("Start: %v", err)
	}
	snap := waitDone(t, m, 1)
	if snap.Status != "done" || snap.Imported != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}

	ctx := context.Background()
	page, err := st.ListAssets(ctx, store.AssetFilter{})
	if err != nil {
		t.Fatal(err)
	}
	asset := page.Items[0]
	oldAbs := paths.BlobPath(asset.RelPath)

	renamed, err := m.Rename(ctx, asset.Hash, "新名字")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if renamed.OriginalName != "新名字.png" || renamed.StorageName != "新名字.png" {
		t.Fatalf("重命名结果 = %q / %q", renamed.OriginalName, renamed.StorageName)
	}
	if renamed.RelPath == asset.RelPath {
		t.Fatalf("rel_path 未更新: %s", renamed.RelPath)
	}
	if _, err := os.Stat(oldAbs); !os.IsNotExist(err) {
		t.Fatalf("旧文件仍然存在: %v", err)
	}
	if _, err := os.Stat(paths.BlobPath(renamed.RelPath)); err != nil {
		t.Fatalf("新文件缺失: %v", err)
	}
	loaded, err := st.GetAsset(ctx, asset.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OriginalName != "新名字.png" || loaded.RelPath != renamed.RelPath {
		t.Fatalf("数据库未同步: %+v", loaded)
	}

	if _, err := m.Rename(ctx, asset.Hash, "bad.txt"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("修改扩展名的 err = %v, want ErrInvalidName", err)
	}
	if _, err := m.Rename(ctx, asset.Hash, "../escape.png"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("路径分隔符的 err = %v, want ErrInvalidName", err)
	}
	if _, err := m.Rename(ctx, asset.Hash, "a:b.png"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("Windows 非法字符的 err = %v, want ErrInvalidName", err)
	}
	// 同名重命名应为幂等操作。
	if _, err := m.Rename(ctx, asset.Hash, "新名字.png"); err != nil {
		t.Fatalf("同名重命名: %v", err)
	}
}

func TestManagerImportsNewImageFormats(t *testing.T) {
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

	src := filepath.Join(base, "src")
	writeTestGIF(t, filepath.Join(src, "anim.gif"))
	writeTestBMP(t, filepath.Join(src, "image.bmp"))
	writeTestTIFF(t, filepath.Join(src, "scan.tif"))
	webp, err := os.ReadFile(filepath.Join("..", "media", "testdata", "static.webp"))
	if err != nil {
		t.Fatalf("读取 WebP fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "saved.webp"), webp, 0o644); err != nil {
		t.Fatal(err)
	}

	batchID, err := m.Start(src, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	snap := waitDone(t, m, batchID)
	if snap.Status != "done" || snap.Imported != 4 || snap.Failed != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}

	ctx := context.Background()
	page, err := st.ListAssets(ctx, store.AssetFilter{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 4 {
		t.Fatalf("assets = %d, want 4", page.Total)
	}
	wantMIME := map[string]string{
		"anim.gif":   "image/gif",
		"image.bmp":  "image/bmp",
		"scan.tif":   "image/tiff",
		"saved.webp": "image/webp",
	}
	for _, a := range page.Items {
		want, ok := wantMIME[a.OriginalName]
		if !ok {
			t.Errorf("意外的文件: %s", a.OriginalName)
			continue
		}
		if a.Mime != want {
			t.Errorf("%s mime = %q, want %q", a.OriginalName, a.Mime, want)
		}
		if a.Width == nil || a.Height == nil {
			t.Errorf("%s 缺少宽高", a.OriginalName)
		}
		if _, err := os.Stat(paths.BlobPath(a.RelPath)); err != nil {
			t.Errorf("%s blob 缺失: %v", a.OriginalName, err)
		}
	}
	for i := 0; i < 100; i++ {
		if thumbCount(paths, page) == page.Total {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := thumbCount(paths, page); got != page.Total {
		t.Fatalf("缩略图数量 = %d, want %d", got, page.Total)
	}
}

func writeTestGIF(t *testing.T, path string) {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	frames := []*image.Paletted{
		image.NewPaletted(image.Rect(0, 0, 16, 12), palette),
		image.NewPaletted(image.Rect(0, 0, 16, 12), palette),
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录: %v", err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := gif.EncodeAll(f, &gif.GIF{Image: frames, Delay: []int{10, 10}}); err != nil {
		t.Fatalf("编码 GIF: %v", err)
	}
}

func writeTestBMP(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录: %v", err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := bmp.Encode(f, img); err != nil {
		t.Fatalf("编码 BMP: %v", err)
	}
}

func writeTestTIFF(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 20, 10))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录: %v", err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := tiff.Encode(f, img, &tiff.Options{Compression: tiff.Deflate}); err != nil {
		t.Fatalf("编码 TIFF: %v", err)
	}
}

func TestManagerImportsVideo(t *testing.T) {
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

	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "media", "testdata", "sample.mp4"))
	if err != nil {
		t.Fatalf("读取 MP4 fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "clip.mp4"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	batchID, err := m.Start(src, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	snap := waitDone(t, m, batchID)
	if snap.Status != "done" || snap.Imported != 1 || snap.Failed != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}

	page, err := st.ListAssets(context.Background(), store.AssetFilter{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 {
		t.Fatalf("assets = %d, want 1", page.Total)
	}
	asset := page.Items[0]
	if asset.Mime != "video/mp4" {
		t.Fatalf("mime = %q, want video/mp4", asset.Mime)
	}
	if asset.Width != nil || asset.Height != nil {
		t.Fatalf("视频宽高应存 NULL，got %v x %v", asset.Width, asset.Height)
	}
	if _, err := os.Stat(paths.BlobPath(asset.RelPath)); err != nil {
		t.Fatalf("视频 blob 缺失: %v", err)
	}

	if !media.FFmpegAvailable() {
		t.Log("未安装 ffmpeg，跳过视频缩略图断言")
		return
	}
	for i := 0; i < 150; i++ {
		if _, err := os.Stat(paths.ThumbPath(asset.Hash)); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("视频缩略图未生成")
}

func TestImportSkipsHiddenDuplicate(t *testing.T) {
	base := t.TempDir()
	paths := testPaths(base)
	if err := paths.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := thumbs.New(paths, logger, 1)
	qctx, cancelQueue := context.WithCancel(context.Background())
	t.Cleanup(cancelQueue)
	q.Start(qctx)

	m := NewManager(st, paths, q, logger)
	m.Workers = 1

	src := filepath.Join(base, "src")
	writePNG(t, filepath.Join(src, "hidden.png"), color.RGBA{R: 7, G: 8, B: 9, A: 255})

	batchID, err := m.Start(src, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if snap := waitDone(t, m, batchID); snap.Imported != 1 {
		t.Fatalf("首次导入 = %+v", snap)
	}

	ctx := context.Background()
	page, err := st.ListAssets(ctx, store.AssetFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 {
		t.Fatalf("assets = %d, want 1", page.Total)
	}
	hash := page.Items[0].Hash
	if err := st.HideAsset(ctx, hash); err != nil {
		t.Fatalf("HideAsset: %v", err)
	}

	if !m.WaitIdle(2 * time.Second) {
		t.Fatal("等待上一批次结束超时")
	}
	batch2, err := m.Start(src, nil)
	if err != nil {
		t.Fatalf("第二次 Start: %v", err)
	}
	snap := waitDone(t, m, batch2)
	if snap.Status != "done" || snap.Imported != 0 || snap.DuplicateSkipped != 1 || snap.DuplicatePending != 0 {
		t.Fatalf("隐藏资产重导入应通用跳过: %+v", snap)
	}
	asset, err := st.GetAsset(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if asset.Status != "hidden" {
		t.Fatalf("重导入不应解除隐藏, status = %s", asset.Status)
	}
}
