package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSlideshowSettingsValidation(t *testing.T) {
	h, _, _ := newTestServer(t)

	put := func(body map[string]string) int {
		rec := doJSONRequest(t, h, http.MethodPut, "/api/settings", body)
		return rec.Code
	}
	get := func() map[string]string {
		rec := doJSONRequest(t, h, http.MethodGet, "/api/settings", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if code := put(map[string]string{
		slideshowFastSetting: "500",
		slideshowSlowSetting: "1500",
	}); code != http.StatusOK {
		t.Fatalf("合法设置 status = %d", code)
	}
	if got := get(); got[slideshowFastSetting] != "500" || got[slideshowSlowSetting] != "1500" {
		t.Fatalf("设置未保存: %+v", got)
	}

	for _, body := range []map[string]string{
		{slideshowFastSetting: "150", slideshowSlowSetting: "1500"},
		{slideshowFastSetting: "50", slideshowSlowSetting: "1500"},
		{slideshowFastSetting: "500", slideshowSlowSetting: "60100"},
		{slideshowFastSetting: "1500", slideshowSlowSetting: "1500"},
		{slideshowFastSetting: "2000", slideshowSlowSetting: "1500"},
		{slideshowFastSetting: "abc"},
		{slideshowFastSetting: "3000"}, // 当前慢速档为 1500，不能快慢反转。
	} {
		if code := put(body); code != http.StatusBadRequest {
			t.Fatalf("非法设置 %+v status = %d, want 400", body, code)
		}
	}
	if got := get(); got[slideshowFastSetting] != "500" || got[slideshowSlowSetting] != "1500" {
		t.Fatalf("非法请求不应部分写入: %+v", got)
	}

	if code := put(map[string]string{slideshowSlowSetting: "2500"}); code != http.StatusOK {
		t.Fatalf("单档合法更新 status = %d", code)
	}
	if code := put(map[string]string{slideshowFastSetting: "2000"}); code != http.StatusOK {
		t.Fatalf("单档合法更新 status = %d", code)
	}
	if code := put(map[string]string{"last_import_path": "/tmp/photos"}); code != http.StatusOK {
		t.Fatalf("其它设置键仍应允许保存, status = %d", code)
	}
}
