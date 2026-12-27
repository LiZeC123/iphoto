package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"iphoto/internal/config"
	"iphoto/internal/maintenance"
	"iphoto/internal/store"
)

func TestVerifyJSONReportsWithoutModifying(t *testing.T) {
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
	hash := strings.Repeat("a", 64)
	if err := st.InsertImportingAsset(context.Background(), store.Asset{
		Hash: hash, OriginalName: "gone.png", StorageName: "gone.png", RelPath: "aa/aa/gone.png",
		Size: 10, Mime: "image/png", AddedAt: time.Now().Format(store.TimeLayout),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkAssetReady(context.Background(), hash, 10, "image/png", nil, nil, "", "test"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var stdout, stderr bytes.Buffer
	code := run([]string{"--base-dir", base, "--json", "verify"}, strings.NewReader("Y\n"), &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	var out verifyOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("JSON output: %v\n%s", err, stdout.String())
	}
	if out.Applied || len(out.Plan.Actions) != 1 || out.Plan.Actions[0].Kind != maintenance.RepairDeleteMissing {
		t.Fatalf("output = %#v", out)
	}
	// JSON 模式即使 stdin 有 Y 也不能写。
	check, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	if _, err := check.GetAsset(context.Background(), hash); err != nil {
		t.Fatalf("JSON verify modified record before confirmation: %v", err)
	}
}

func TestVerifyNonInteractivePrintsPlanOnly(t *testing.T) {
	base := t.TempDir()
	stopServiceForTest(t)
	paths, _ := config.LoadFromBase(base)
	_ = paths.Ensure()
	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("b", 64)
	_ = st.InsertImportingAsset(context.Background(), store.Asset{Hash: hash, OriginalName: "gone.png",
		StorageName: "gone.png", RelPath: "bb/bb/gone.png", Size: 1, Mime: "image/png",
		AddedAt: time.Now().Format(store.TimeLayout)})
	_ = st.MarkAssetReady(context.Background(), hash, 1, "image/png", nil, nil, "", "test")
	st.Close()
	var stdout, stderr bytes.Buffer
	code := run([]string{"--base-dir", base, "verify"}, strings.NewReader("Y\n"), &stdout, &stderr)
	if code != exitOK || !strings.Contains(stdout.String(), "只读预览") || !strings.Contains(stdout.String(), "原文件不存在") {
		t.Fatalf("code=%d out=%s err=%s", code, stdout.String(), stderr.String())
	}
	// 非终端输入不是确认通道，必须不修改。
	check, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	if _, err := check.GetAsset(context.Background(), hash); err != nil {
		t.Fatalf("non-interactive verify modified record: %v", err)
	}
}
