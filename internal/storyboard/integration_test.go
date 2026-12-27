package storyboard

import (
	"image/jpeg"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"iphoto/internal/config"
	"iphoto/internal/media"
	"iphoto/internal/store"
)

func TestGenerateOneSecondStoryboardFromSampleVideo(t *testing.T) {
	if !media.FFmpegAvailable() || !media.FFprobeAvailable() {
		t.Skip("ffmpeg/ffprobe unavailable")
	}
	base := t.TempDir()
	paths, _ := config.LoadFromBase(base)
	paths.Storyboards = filepath.Join(paths.Runtime, "storyboards")
	if err := os.MkdirAll(paths.Library, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	src, err := os.ReadFile(filepath.Join("..", "media", "testdata", "sample.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	rel := "aa/aa/sample.mp4"
	if err := os.MkdirAll(filepath.Dir(paths.BlobPath(rel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.BlobPath(rel), src, 0o644); err != nil {
		t.Fatal(err)
	}
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewManager(st, paths, logger)
	// 直接生成，避免测试依赖异步轮询；Ensure 的异步和缓存行为由真实 API 验收。
	m.generate(hash, rel)
	path, ok := m.File(hash)
	if !ok {
		t.Fatal("one-second storyboard was not generated")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.DecodeConfig(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if img.Width != 960 || img.Height != 720 {
		t.Fatalf("one-frame 4:3 storyboard = %dx%d, want 960x720", img.Width, img.Height)
	}
}
