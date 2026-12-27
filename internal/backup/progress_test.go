package backup

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSyncProgressReportsCopiedBytes(t *testing.T) {
	source := newBackupFixture(t)
	target := filepath.Join(t.TempDir(), "target", "library")
	addSourceAsset(t, &source, "large.jpg", "ready", make([]byte, 700_000))
	var events []Progress
	report, err := SyncWithProgress(context.Background(), source.paths, target, func(p Progress) {
		events = append(events, p)
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.BytesCopied != 700_000 || len(events) == 0 {
		t.Fatalf("report bytes=%d events=%d", report.BytesCopied, len(events))
	}
	last := events[len(events)-1]
	if last.BytesTotal != 700_000 || last.BytesDone != 700_000 {
		t.Fatalf("final progress=%+v", last)
	}
	if last.Phase != "database" {
		t.Fatalf("final phase=%q", last.Phase)
	}
}
