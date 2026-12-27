package maintenance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"iphoto/internal/store"
)

func integrityPNG(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIntegrityPlanIsReadOnlyAndRepairsMissingReplaceAndOrphan(t *testing.T) {
	base := t.TempDir()
	paths := testPaths(base)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	register := func(name string, data []byte) (string, string) {
		t.Helper()
		hashBytes := integrityHash(data)
		hash := hashBytes
		rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], name))
		abs := paths.BlobPath(rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertImportingAsset(ctx, store.Asset{Hash: hash, OriginalName: name,
			StorageName: name, RelPath: rel, Size: int64(len(data)), Mime: "image/png",
			AddedAt: time.Now().Format(store.TimeLayout)}); err != nil {
			t.Fatal(err)
		}
		w, h := 16, 12
		if err := st.MarkAssetReady(ctx, hash, int64(len(data)), "image/png", &w, &h, "", "test"); err != nil {
			t.Fatal(err)
		}
		return hash, rel
	}

	// 缺失记录。
	missingHash, missingRel := register("missing.png", integrityPNG(t, color.RGBA{R: 1, A: 255}))
	if err := os.Remove(paths.BlobPath(missingRel)); err != nil {
		t.Fatal(err)
	}
	// 内容变化且有标签：旧记录应被替换，标签转移到新哈希。
	replaceHash, replaceRel := register("replace.png", integrityPNG(t, color.RGBA{G: 2, A: 255}))
	if err := st.AddTagsToAssets(ctx, []string{replaceHash}, []string{"重要"}); err != nil {
		t.Fatal(err)
	}
	newData := integrityPNG(t, color.RGBA{B: 3, A: 255})
	if err := os.WriteFile(paths.BlobPath(replaceRel), newData, 0o644); err != nil {
		t.Fatal(err)
	}
	// 有效孤儿图片。
	orphanData := integrityPNG(t, color.RGBA{R: 9, G: 8, B: 7, A: 255})
	orphanHash := integrityHash(orphanData)
	orphanRel := filepath.ToSlash(filepath.Join(orphanHash[:2], orphanHash[2:4], "orphan.png"))
	orphanAbs := paths.BlobPath(orphanRel)
	if err := os.MkdirAll(filepath.Dir(orphanAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanAbs, orphanData, 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanIntegrity(ctx, st, paths, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Actions) != 3 {
		t.Fatalf("actions = %#v", plan.Actions)
	}
	// 计划阶段不能修改数据库或文件。
	if _, err := st.GetAsset(ctx, missingHash); err != nil {
		t.Fatalf("plan changed missing record: %v", err)
	}
	if _, err := os.Stat(paths.BlobPath(replaceRel)); err != nil {
		t.Fatalf("plan changed source file: %v", err)
	}
	if _, err := st.GetAsset(ctx, orphanHash); err == nil {
		t.Fatal("plan registered orphan before confirmation")
	}

	result := ApplyIntegrity(ctx, st, paths, plan)
	if result.Applied != 3 || len(result.Failed) != 0 {
		t.Fatalf("apply result = %#v", result)
	}
	if _, err := st.GetAsset(ctx, missingHash); err == nil {
		t.Fatal("missing record should be deleted")
	}
	if _, err := st.GetAsset(ctx, replaceHash); err == nil {
		t.Fatal("old hash should no longer exist after content replacement")
	}
	newHash := integrityHash(newData)
	tags, err := st.TagsForAsset(ctx, newHash)
	if err != nil || len(tags) != 1 || tags[0].Name != "重要" {
		t.Fatalf("replacement tags = %#v, err=%v", tags, err)
	}
	if _, err := st.GetAsset(ctx, orphanHash); err != nil {
		t.Fatalf("orphan was not registered: %v", err)
	}
	// 再扫描应没有可执行项，证明计划可重复应用而不重复登记。
	again, err := PlanIntegrity(ctx, st, paths, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Actions) != 0 {
		t.Fatalf("second plan actions = %#v", again.Actions)
	}
}

func integrityHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
