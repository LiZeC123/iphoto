package transcode

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"iphoto/internal/config"
	"iphoto/internal/importer"
	"iphoto/internal/store"
)

func TestRecommendBitRateFormulaAndSourceCap(t *testing.T) {
	got := RecommendBitRate(CodecAV1, TierHigh, 1920, 1080, 30, 0)
	if got < 4_000_000 || got > 4_100_000 {
		t.Fatalf("1080p30 AV1 high = %d, want about 4.04 Mbps", got)
	}
	if got60 := RecommendBitRate(CodecAV1, TierHigh, 1920, 1080, 60, 0); got60 < got*2-20_000 || got60 > got*2+20_000 {
		t.Fatalf("60fps = %d, want about 2x %d", got60, got)
	}
	if capped := RecommendBitRate(CodecAV1, TierHigh, 1920, 1080, 30, 1_500_000); capped > 1_500_000 {
		t.Fatalf("source cap not applied: %d", capped)
	}
	if low := RecommendBitRate(CodecH264, TierLow, 3840, 2160, 30, 0); low < 9_900_000 || low > 10_100_000 {
		t.Fatalf("4K30 H264 low = %d, want about 10 Mbps", low)
	}
}

func TestManualBitRateUsesBitsPerSecond(t *testing.T) {
	// 界面输入 3000 kbps，边界层转换成 3,000,000 bit/s 后应被接受。
	if err := validTargetBitRate(3000 * 1000); err != nil {
		t.Fatalf("3000 kbps rejected: %v", err)
	}
	if err := validTargetBitRate(3000); err == nil {
		t.Fatal("bare kbps value passed as bit/s should be rejected")
	}
}

func testPaths(base string) config.Paths {
	lib := filepath.Join(base, "library")
	run := filepath.Join(base, "runtime")
	return config.Paths{
		Base: base, Library: lib, Runtime: run, Blobs: filepath.Join(lib, "blobs"),
		DB: filepath.Join(lib, "library.sqlite"), Thumbs: filepath.Join(run, "thumbs"),
		Previews: filepath.Join(run, "previews"), Trash: filepath.Join(run, "trash"),
		Temp: filepath.Join(run, "tmp"), Storyboards: filepath.Join(run, "storyboards"),
		Logs: filepath.Join(run, "logs"), LogFile: filepath.Join(run, "logs", "app.log"),
		Exports: filepath.Join(run, "exports"),
	}
}

// TestTranscodeEndToEndUsesRealFFmpeg 在没有 ffmpeg 或编码器列表不可用时跳过。
func TestTranscodeEndToEndUsesRealFFmpeg(t *testing.T) {
	caps := DetectCapabilities(context.Background())
	if !caps.Available {
		t.Skip(caps.Reason)
	}
	base := t.TempDir()
	paths := testPaths(base)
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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := NewManager(st, paths, nil, logger)

	src := filepath.Join("..", "media", "testdata", "sample.mp4")
	hash, size, err := importer.HashFile(src)
	if err != nil {
		t.Fatal(err)
	}
	rel, storage, err := importer.PlanTarget(paths.Blobs, "sample.mp4", hash)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(src)
	if err := os.WriteFile(paths.BlobPath(rel), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertImportingAsset(ctx, store.Asset{Hash: hash, OriginalName: "sample.mp4",
		StorageName: storage, RelPath: rel, Size: size, Mime: "video/mp4",
		AddedAt: time.Now().Format(store.TimeLayout)}); err != nil {
		t.Fatal(err)
	}
	w, h := 160, 120
	if err := st.MarkAssetReady(ctx, hash, size, "video/mp4", &w, &h, "", "test"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddTagsToAssets(ctx, []string{hash}, []string{"保留标签"}); err != nil {
		t.Fatal(err)
	}
	mgr.Start(ctx)
	defer mgr.Stop()
	codec := CodecH264
	if _, ok := encoderFor(caps, codec); !ok {
		codec = CodecAV1
	}
	batch, err := mgr.CreateBatch(ctx, []string{hash}, codec, TierLow, 200_000)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(45 * time.Second)
	var job store.TranscodeJob
	for time.Now().Before(deadline) {
		job, err = st.GetTranscodeJob(ctx, batch.Jobs[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == "done" || job.Status == "failed" || job.Status == "cancelled" || job.Status == "blocked" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if job.Status != "done" {
		t.Fatalf("transcode status=%s error=%s", job.Status, job.Error)
	}
	old, err := st.GetAsset(ctx, hash)
	if err != nil || old.Status != "trashed" {
		t.Fatalf("old asset status = %v, err=%v", old.Status, err)
	}
	if _, err := st.GetAsset(ctx, job.ResultHash); err != nil {
		t.Fatalf("result asset missing: %v", err)
	}
	tags, err := st.TagsForAsset(ctx, job.ResultHash)
	if err != nil || len(tags) != 1 || tags[0].Name != "保留标签" {
		t.Fatalf("inherited tags = %#v, err=%v", tags, err)
	}
}
