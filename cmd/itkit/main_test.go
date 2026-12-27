package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"iphoto/internal/config"
	"iphoto/internal/store"
)

func TestConfirmAcceptsOnlyUppercaseYLine(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{"Y\n", true},
		{"Y\r\n", true},
		{"Y", true},
		{"y\n", false},
		{"Y \n", false},
		{"Yes\n", false},
		{"n\n", false},
		{"\n", false},
		{"", false},
	} {
		var out bytes.Buffer
		if got := confirm(strings.NewReader(tc.input), &out); got != tc.want {
			t.Errorf("confirm(%q) = %v, want %v", tc.input, got, tc.want)
		}
		if !strings.Contains(out.String(), "大写 Y") {
			t.Errorf("prompt should explicitly ask for uppercase Y: %q", out.String())
		}
	}
}

func TestParseAgeSupportsDaysAndGoDurations(t *testing.T) {
	if got, err := parseAge("30d"); err != nil || got.Hours() != 720 {
		t.Fatalf("parseAge(30d) = %v, %v", got, err)
	}
	if got, err := parseAge("12h"); err != nil || got.Hours() != 12 {
		t.Fatalf("parseAge(12h) = %v, %v", got, err)
	}
	for _, invalid := range []string{"0d", "-1d", "0s", "bad"} {
		if _, err := parseAge(invalid); err == nil {
			t.Fatalf("parseAge(%q) should fail", invalid)
		}
	}
}

func TestRunCleanHistoryPreviewConfirmAndDelete(t *testing.T) {
	base := t.TempDir()
	stopServiceForTest(t)
	doneID, runningID := prepareHistory(t, base)

	var stdout, stderr bytes.Buffer
	code := run([]string{"--base-dir", base, "clean-history"}, strings.NewReader("Y\n"), &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "导入历史清理预览") ||
		!strings.Contains(stdout.String(), "清理完成") {
		t.Fatalf("unexpected output:\n%s", stdout.String())
	}

	st := openFixtureStore(t, base)
	defer st.Close()
	ctx := context.Background()
	if _, err := st.GetBatch(ctx, doneID); err == nil {
		t.Fatal("done batch should be deleted")
	}
	if _, err := st.GetBatch(ctx, runningID); err != nil {
		t.Fatalf("running batch should remain: %v", err)
	}
}

func TestRunCleanHistoryCancelsOnAnythingOtherThanUppercaseY(t *testing.T) {
	base := t.TempDir()
	stopServiceForTest(t)
	doneID, _ := prepareHistory(t, base)

	var stdout, stderr bytes.Buffer
	code := run([]string{"--base-dir", base, "clean-history"}, strings.NewReader("y\n"), &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "已取消") {
		t.Fatalf("unexpected output:\n%s", stdout.String())
	}
	st := openFixtureStore(t, base)
	defer st.Close()
	if _, err := st.GetBatch(context.Background(), doneID); err != nil {
		t.Fatalf("done batch should remain after cancel: %v", err)
	}
}

func TestRunCleanHistoryJSONAndServiceGuard(t *testing.T) {
	base := t.TempDir()
	prepareHistory(t, base)

	stopServiceForTest(t)
	var stdout, stderr bytes.Buffer
	code := run([]string{"--base-dir", base, "--json", "clean-history"}, strings.NewReader("Y\n"), &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("json exit = %d, stderr = %s", code, stderr.String())
	}
	var result historyOutput
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout.String())
	}
	if !result.Applied || result.Cancelled {
		t.Fatalf("json result = %+v", result)
	}

	// 服务运行检查发生在确认之后；本测试先重新创建一条历史，再模拟服务仍在运行。
	base2 := t.TempDir()
	guardID, _ := prepareHistory(t, base2)
	old := serviceRunning
	serviceRunning = func(context.Context) bool { return true }
	t.Cleanup(func() { serviceRunning = old })
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"--base-dir", base2, "clean-history"}, strings.NewReader("Y\n"), &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("service-running exit = %d, stderr = %s", code, stderr.String())
	}
	st := openFixtureStore(t, base2)
	defer st.Close()
	if _, err := st.GetBatch(context.Background(), guardID); err != nil {
		t.Fatalf("batch should remain when service is running: %v", err)
	}
}

func TestRunCleanDerivedPreviewConfirmOnlyDeletesOrphans(t *testing.T) {
	base := t.TempDir()
	stopServiceForTest(t)
	paths, err := config.LoadFromBase(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	keep := strings.Repeat("a", 64)
	orphan := strings.Repeat("b", 64)
	if _, err := st.DB().Exec(`
		INSERT INTO assets (hash, original_name, storage_name, rel_path, size, mime, added_at, status)
		VALUES (?, 'keep.jpg', 'keep.jpg', 'aa/aa/keep.jpg', 1, 'image/jpeg', '2024-01-01T00:00:00', 'ready')`,
		keep); err != nil {
		t.Fatal(err)
	}
	st.Close()
	keepThumb := paths.ThumbPath(keep)
	orphanThumb := paths.ThumbPath(orphan)
	orphanPreview := paths.PreviewPath(orphan)
	for _, path := range []string{keepThumb, orphanThumb, orphanPreview} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("cache"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"--base-dir", base, "clean-derived"}, strings.NewReader("Y\n"), &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "可清理 1 个") ||
		!strings.Contains(stdout.String(), "清理完成") {
		t.Fatalf("unexpected output:\n%s", stdout.String())
	}
	if _, err := os.Stat(keepThumb); err != nil {
		t.Fatalf("kept thumb missing: %v", err)
	}
	for _, path := range []string{orphanThumb, orphanPreview} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("orphan %s should be deleted: %v", path, err)
		}
	}
}

func stopServiceForTest(t *testing.T) {
	t.Helper()
	old := serviceRunning
	serviceRunning = func(context.Context) bool { return false }
	t.Cleanup(func() { serviceRunning = old })
}

func prepareHistory(t *testing.T, base string) (doneID, runningID int64) {
	t.Helper()
	paths, err := config.LoadFromBase(base)
	if err != nil {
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
	ctx := context.Background()
	done, err := st.CreateBatch(ctx, "/photos/old", "2023-01-01T00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddImportItem(ctx, done.ID, "/photos/old/a.jpg", "", "imported", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishBatch(ctx, done.ID, "done", "2023-01-01T00:01:00", "{}"); err != nil {
		t.Fatal(err)
	}
	running, err := st.CreateBatch(ctx, "/photos/running", "2023-01-02T00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	return done.ID, running.ID
}

func openFixtureStore(t *testing.T, base string) *store.Store {
	t.Helper()
	paths, err := config.LoadFromBase(base)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	return st
}
