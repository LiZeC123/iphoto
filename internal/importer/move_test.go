package importer

import (
	"context"
	"image/color"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"iphoto/internal/store"
	"iphoto/internal/thumbs"
)

func TestMoveImportMovesNewFileButLeavesDuplicateSource(t *testing.T) {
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
	qctx, qcancel := context.WithCancel(context.Background())
	t.Cleanup(qcancel)
	q.Start(qctx)
	m := NewManager(st, paths, q, logger)
	m.Workers = 1

	src := filepath.Join(base, "src")
	original := filepath.Join(src, "move.png")
	writePNG(t, original, color.RGBA{R: 91, G: 42, B: 17, A: 255})
	batch, err := m.StartWithTransfer(src, nil, TransferMove)
	if err != nil {
		t.Fatal(err)
	}
	snap := waitDone(t, m, batch)
	if snap.Status != "done" || snap.Imported != 1 || snap.Failed != 0 {
		t.Fatalf("move import snapshot = %#v", snap)
	}
	if _, err := os.Stat(original); !os.IsNotExist(err) {
		t.Fatalf("source should be gone after successful move, stat err=%v", err)
	}
	assets, err := st.ListAssetsByStatus(context.Background(), "ready")
	if err != nil || len(assets) != 1 {
		t.Fatalf("ready assets=%d err=%v", len(assets), err)
	}
	if _, err := os.Stat(paths.BlobPath(assets[0].RelPath)); err != nil {
		t.Fatalf("managed target missing: %v", err)
	}

	// 相同内容只换文件名：进入待处理重复项，不能消耗外部源文件。
	dupDir := filepath.Join(base, "duplicate")
	dupSource := filepath.Join(dupDir, "other-name.png")
	writePNG(t, dupSource, color.RGBA{R: 91, G: 42, B: 17, A: 255})
	batch2, err := m.StartWithTransfer(dupDir, nil, TransferMove)
	if err != nil {
		t.Fatal(err)
	}
	snap2 := waitDone(t, m, batch2)
	if snap2.Status != "done" || snap2.DuplicatePending != 1 || snap2.Imported != 0 {
		t.Fatalf("duplicate import snapshot = %#v", snap2)
	}
	if _, err := os.Stat(dupSource); err != nil {
		t.Fatalf("duplicate source must remain: %v", err)
	}
}
