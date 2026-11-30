package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"iphoto/internal/store"
)

func doJSONRequest(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("序列化请求体: %v", err)
		}
		reader = bytes.NewReader(payload)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthReportsHiddenMode(t *testing.T) {
	normal, _, _ := newTestServerWithOptions(t, Options{})
	rec := doJSONRequest(t, normal, http.MethodGet, "/api/health", nil)
	var normalHealth struct {
		HiddenMode bool `json:"hidden_mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &normalHealth); err != nil {
		t.Fatalf("解析 health: %v", err)
	}
	if normalHealth.HiddenMode {
		t.Fatal("普通模式 hidden_mode 应为 false")
	}

	vault, _, _ := newTestServerWithOptions(t, Options{HiddenMode: true})
	rec = doJSONRequest(t, vault, http.MethodGet, "/api/health", nil)
	var vaultHealth struct {
		HiddenMode bool `json:"hidden_mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &vaultHealth); err != nil {
		t.Fatalf("解析 health: %v", err)
	}
	if !vaultHealth.HiddenMode {
		t.Fatal("vault 模式 hidden_mode 应为 true")
	}
}

func TestHiddenLifecycleAndDeleteGuard(t *testing.T) {
	h, st, paths := newTestServerWithOptions(t, Options{HiddenMode: true})
	hash := strings.Repeat("ab", 32)
	seedAsset(t, st, paths, hash, "photo.png", "image/png", []byte("fake-image"))

	// 隐藏后从图库消失、只出现在隐藏列表。
	rec := doJSONRequest(t, h, http.MethodPost, "/api/hidden/hide", map[string]any{"hashes": []string{hash}})
	if rec.Code != http.StatusOK {
		t.Fatalf("hide status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var hideResp struct {
		Hidden  int             `json:"hidden"`
		Results []assetOpResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &hideResp); err != nil {
		t.Fatalf("解析 hide 响应: %v", err)
	}
	if hideResp.Hidden != 1 || len(hideResp.Results) != 1 || !hideResp.Results[0].OK {
		t.Fatalf("hide 响应 = %+v", hideResp)
	}

	var page store.AssetPage
	rec = doJSONRequest(t, h, http.MethodGet, "/api/assets", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("解析图库: %v", err)
	}
	if page.Total != 0 {
		t.Fatalf("图库应排除隐藏资产, total = %d", page.Total)
	}

	rec = doJSONRequest(t, h, http.MethodGet, "/api/hidden", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("解析隐藏列表: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Hash != hash {
		t.Fatalf("隐藏列表 = %+v", page)
	}

	rec = doJSONRequest(t, h, http.MethodGet, "/api/hidden/months", nil)
	var monthsResp struct {
		Months []store.MonthCount `json:"months"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &monthsResp); err != nil {
		t.Fatalf("解析隐藏月份: %v", err)
	}
	if len(monthsResp.Months) != 1 || monthsResp.Months[0].Month != "2026-01" {
		t.Fatalf("隐藏月份 = %+v", monthsResp.Months)
	}

	// 隐藏页的查看器依赖原图接口。
	rec = doJSONRequest(t, h, http.MethodGet, "/api/assets/"+hash+"/file", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "fake-image" {
		t.Fatalf("隐藏资产原图访问失败: status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 隐藏图片不允许删除：单个 409，批量逐项失败。
	rec = doJSONRequest(t, h, http.MethodDelete, "/api/assets/"+hash, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("删除隐藏图片 status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "隐藏图片不可删除") {
		t.Fatalf("错误信息 = %s", rec.Body.String())
	}
	rec = doJSONRequest(t, h, http.MethodPost, "/api/assets/batch/delete", map[string]any{"hashes": []string{hash}})
	if rec.Code != http.StatusOK {
		t.Fatalf("批量删除 status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var batch struct {
		Results []assetOpResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil {
		t.Fatalf("解析批量删除: %v", err)
	}
	if len(batch.Results) != 1 || batch.Results[0].OK {
		t.Fatalf("隐藏图片批量删除不应成功: %+v", batch.Results)
	}

	// 解除隐藏后恢复为 ready，可以正常删除。
	rec = doJSONRequest(t, h, http.MethodPost, "/api/hidden/unhide", map[string]any{"hashes": []string{hash}})
	if rec.Code != http.StatusOK {
		t.Fatalf("unhide status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var unhideResp struct {
		Unhidden int `json:"unhidden"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &unhideResp); err != nil {
		t.Fatalf("解析 unhide: %v", err)
	}
	if unhideResp.Unhidden != 1 {
		t.Fatalf("unhidden = %d, want 1", unhideResp.Unhidden)
	}
	rec = doJSONRequest(t, h, http.MethodDelete, "/api/assets/"+hash, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("解除隐藏后删除 status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestHideOnlyAcceptsReadyAssets(t *testing.T) {
	h, st, paths := newTestServerWithOptions(t, Options{HiddenMode: true})
	hash := strings.Repeat("cd", 32)
	seedAsset(t, st, paths, hash, "photo.png", "image/png", []byte("fake-image"))
	if err := st.SetAssetStatus(t.Context(), hash, "trashed", nil); err != nil {
		t.Fatal(err)
	}

	rec := doJSONRequest(t, h, http.MethodPost, "/api/hidden/hide", map[string]any{"hashes": []string{hash}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Hidden  int             `json:"hidden"`
		Results []assetOpResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.Hidden != 0 || len(resp.Results) != 1 || resp.Results[0].OK {
		t.Fatalf("回收站图片不应被隐藏: %+v", resp)
	}
	if !strings.Contains(resp.Results[0].Error, "只有正常图片可以隐藏") {
		t.Fatalf("错误信息 = %q", resp.Results[0].Error)
	}
}

func TestUnhideIsIdempotentForReadyAssets(t *testing.T) {
	h, st, paths := newTestServerWithOptions(t, Options{HiddenMode: true})
	hash := strings.Repeat("ef", 32)
	seedAsset(t, st, paths, hash, "photo.png", "image/png", []byte("fake-image"))

	rec := doJSONRequest(t, h, http.MethodPost, "/api/hidden/unhide", map[string]any{"hashes": []string{hash}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Unhidden int             `json:"unhidden"`
		Results  []assetOpResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if resp.Unhidden != 0 || len(resp.Results) != 1 || !resp.Results[0].OK {
		t.Fatalf("已恢复的资产解除隐藏应幂等成功: %+v", resp)
	}
}
