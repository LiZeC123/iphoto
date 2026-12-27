package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"iphoto/internal/backup"
	"iphoto/internal/config"
	"iphoto/internal/store"
)

func TestRunBackupJSONAndIncrementalSkip(t *testing.T) {
	base := t.TempDir()
	stopServiceForTest(t)
	paths, err := config.LoadFromBase(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	data := []byte("cli backup photo")
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], "photo.jpg"))
	blobPath := paths.BlobPath(rel)
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blobPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`
		INSERT INTO assets (hash, original_name, storage_name, rel_path, size, mime, added_at, status)
		VALUES (?, 'photo.jpg', 'photo.jpg', ?, ?, 'image/jpeg', '2025-01-01T00:00:00', 'ready')`,
		hash, rel, len(data)+10); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "remote-library")

	var stdout, stderr bytes.Buffer
	code := run([]string{"--base-dir", base, "--json", "backup", "--target", target}, nil, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	var first backup.Report
	if err := json.Unmarshal(stdout.Bytes(), &first); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout.String())
	}
	if first.FilesTotal != 1 || first.FilesCopied != 1 || first.FilesSkipped != 0 || !first.DatabaseCopied ||
		len(first.Warnings) != 1 || !strings.Contains(stderr.String(), "警告:") {
		t.Fatalf("first report = %+v", first)
	}
	if got, err := os.ReadFile(filepath.Join(target, "blobs", filepath.FromSlash(rel))); err != nil || string(got) != string(data) {
		t.Fatalf("target blob = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(target, "library.sqlite")); err != nil {
		t.Fatalf("target database missing: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"--base-dir", base, "--json", "backup", "--target", target}, nil, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("second exit = %d, stderr = %s", code, stderr.String())
	}
	var second backup.Report
	if err := json.Unmarshal(stdout.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.FilesCopied != 0 || second.FilesSkipped != 1 || second.DatabaseCopied {
		t.Fatalf("second report = %+v", second)
	}
}

func TestRunBackupRequiresStoppedServiceAndTarget(t *testing.T) {
	base := t.TempDir()
	stopServiceForTest(t)
	target := filepath.Join(t.TempDir(), "target")
	var stdout, stderr bytes.Buffer

	code := run([]string{"--base-dir", base, "backup"}, nil, &stdout, &stderr)
	if code != exitUsage || !strings.Contains(stderr.String(), "--target") {
		t.Fatalf("missing target: exit = %d, stderr = %s", code, stderr.String())
	}

	old := serviceRunning
	serviceRunning = func(context.Context) bool { return true }
	t.Cleanup(func() { serviceRunning = old })
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"--base-dir", base, "backup", "--target", target}, nil, &stdout, &stderr)
	if code != exitUsage || !strings.Contains(stderr.String(), "服务仍在运行") {
		t.Fatalf("running service: exit = %d, stderr = %s", code, stderr.String())
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("service guard must run before creating the target: %v", err)
	}
}
