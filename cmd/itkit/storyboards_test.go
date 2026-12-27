package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iphoto/internal/config"
	"iphoto/internal/importer"
	"iphoto/internal/media"
	"iphoto/internal/store"
)

func TestBuildStoryboardsOnlyGeneratesMissingCache(t *testing.T) {
	if !media.FFmpegAvailable() || !media.FFprobeAvailable() {
		t.Skip("ffmpeg/ffprobe unavailable")
	}
	stopServiceForTest(t)
	base := t.TempDir()
	paths, _ := config.LoadFromBase(base)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	src, err := filepath.Abs(filepath.Join("..", "..", "internal", "media", "testdata", "sample.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	hash, size, err := importer.HashFile(src)
	if err != nil {
		t.Fatal(err)
	}
	rel, storage, err := importer.PlanTarget(paths.Blobs, "sample.mp4", hash)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(src)
	if err := os.MkdirAll(filepath.Dir(paths.BlobPath(rel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.BlobPath(rel), data, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.InsertImportingAsset(ctx, store.Asset{Hash: hash, OriginalName: "sample.mp4",
		StorageName: storage, RelPath: rel, Size: size, Mime: "video/mp4",
		AddedAt: time.Now().Format(store.TimeLayout)}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkAssetReady(ctx, hash, size, "video/mp4", nil, nil, "", "test"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	runJSON := func() storyboardsOutput {
		var out, errOut bytes.Buffer
		code := run([]string{"--base-dir", base, "--json", "build-storyboards"}, strings.NewReader(""), &out, &errOut)
		if code != exitOK {
			t.Fatalf("exit=%d stderr=%s", code, errOut.String())
		}
		var result storyboardsOutput
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("json: %v\n%s", err, out.String())
		}
		return result
	}
	first := runJSON()
	if first.Total != 1 || first.Generated != 1 || first.Failed != 0 {
		t.Fatalf("first run = %+v", first)
	}
	if _, err := os.Stat(paths.StoryboardPath(hash)); err != nil {
		t.Fatalf("storyboard missing: %v", err)
	}
	second := runJSON()
	if second.Existing != 1 || second.Generated != 0 {
		t.Fatalf("second run = %+v", second)
	}
}
