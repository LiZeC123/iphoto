package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestBrowseListDoesNotCountVisit(t *testing.T) {
	h, st, paths := newTestServer(t)
	ctx := context.Background()
	hash := strings.Repeat("a1", 32)
	seedAsset(t, st, paths, hash, "a.jpg", "image/jpeg", []byte("a"))
	album, err := st.CreateAlbum(ctx, "相册", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddAlbumItems(ctx, album.ID, []string{hash}); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		rec := doJSONRequest(t, h, http.MethodGet, "/api/browse/albums?mode=random", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list status = %d, body = %s", rec.Code, rec.Body.String())
		}
	}
	got, err := st.GetAlbum(ctx, album.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.VisitCount != 0 {
		t.Fatalf("列表接口不应增加访问次数，got %d", got.VisitCount)
	}

	rec := doJSONRequest(t, h, http.MethodPost,
		"/api/browse/albums/"+strconv.FormatInt(album.ID, 10)+"/visit", map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("visit status = %d, body = %s", rec.Code, rec.Body.String())
	}
	got, _ = st.GetAlbum(ctx, album.ID)
	if got.VisitCount != 1 || got.LastVisitedAt == nil {
		t.Fatalf("visit state = %+v", got)
	}
}

func TestBrowseDeleteHidesHiddenImagesFromImpactAndKeepsThem(t *testing.T) {
	h, st, paths := newTestServer(t)
	ctx := context.Background()
	exclusive := strings.Repeat("b1", 32)
	shared := strings.Repeat("b2", 32)
	hidden := strings.Repeat("b3", 32)
	seedAsset(t, st, paths, exclusive, "exclusive.jpg", "image/jpeg", []byte("e"))
	seedAsset(t, st, paths, shared, "shared.jpg", "image/jpeg", []byte("s"))
	seedAsset(t, st, paths, hidden, "secret.jpg", "image/jpeg", []byte("h"))
	if err := st.SetAssetStatus(ctx, hidden, "hidden", nil); err != nil {
		t.Fatal(err)
	}
	album, _ := st.CreateAlbum(ctx, "待删除", "manual", nil, nil)
	other, _ := st.CreateAlbum(ctx, "其他相册", "manual", nil, nil)
	if _, err := st.AddAlbumItems(ctx, album.ID, []string{exclusive, shared, hidden}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddAlbumItems(ctx, other.ID, []string{shared}); err != nil {
		t.Fatal(err)
	}
	base := "/api/browse/albums/" + strconv.FormatInt(album.ID, 10)

	rec := doJSONRequest(t, h, http.MethodGet, base+"/delete-impact", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("impact status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), "hidden") {
		t.Fatalf("impact 不得暴露隐藏字段: %s", rec.Body.String())
	}
	var impact struct {
		WillTrash int `json:"will_trash"`
		Shared    int `json:"shared"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &impact); err != nil {
		t.Fatal(err)
	}
	if impact.WillTrash != 1 || impact.Shared != 1 {
		t.Fatalf("impact = %+v", impact)
	}

	rec = doJSONRequest(t, h, http.MethodDelete, base, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), "hidden") {
		t.Fatalf("delete 响应不得透露隐藏图片: %s", rec.Body.String())
	}
	if _, err := st.GetAlbum(ctx, album.ID); err == nil {
		t.Fatal("相册应已删除")
	}
	assertStatus := func(hash, want string) {
		t.Helper()
		asset, err := st.GetAsset(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		if asset.Status != want {
			t.Fatalf("asset %s status = %s, want %s", hash, asset.Status, want)
		}
	}
	assertStatus(exclusive, "trashed")
	assertStatus(shared, "ready")
	// 隐藏图片沿用现有保护规则静默保留在原状态。
	assertStatus(hidden, "hidden")
}
