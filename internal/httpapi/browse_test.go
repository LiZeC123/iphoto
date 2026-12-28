package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"iphoto/internal/store"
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

func TestBrowseFavoriteAlbumsOrderedByOldestVisitAndPaged(t *testing.T) {
	h, st, paths := newTestServer(t)
	ctx := context.Background()
	hash := strings.Repeat("f1", 32)
	seedAsset(t, st, paths, hash, "favorite-cover.jpg", "image/jpeg", []byte("f"))

	newFavorite := func(name string) store.Album {
		t.Helper()
		album, err := st.CreateAlbum(ctx, name, "manual", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetAlbumFavorite(ctx, album.ID, true); err != nil {
			t.Fatal(err)
		}
		return album
	}
	neverA := newFavorite("从未访问 A")
	neverB := newFavorite("从未访问 B")
	oldest := newFavorite("最旧访问")
	notFavorite, err := st.CreateAlbum(ctx, "未收藏", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	newest := newFavorite("最近访问")
	if _, err := st.AddAlbumItems(ctx, neverA.ID, []string{hash}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.VisitAlbum(ctx, oldest.ID, "2024-01-01T00:00:00"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.VisitAlbum(ctx, newest.ID, "2024-01-02T00:00:00"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.VisitAlbum(ctx, notFavorite.ID, "2023-01-01T00:00:00"); err != nil {
		t.Fatal(err)
	}

	type page struct {
		Items      []store.Album `json:"items"`
		Total      int           `json:"total"`
		NextCursor string        `json:"next_cursor"`
	}
	getPage := func(cursor string) page {
		t.Helper()
		path := "/api/browse/albums?mode=favorites&limit=2"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		rec := doJSONRequest(t, h, http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("favorites status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var got page
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	first := getPage("")
	if len(first.Items) != 2 || first.Items[0].ID != neverA.ID || first.Items[1].ID != neverB.ID {
		t.Fatalf("first favorites page = %+v, want never-visited A then B", first.Items)
	}
	if first.Total != 4 || first.NextCursor == "" {
		t.Fatalf("first page total=%d cursor=%q", first.Total, first.NextCursor)
	}
	if first.Items[0].Count != 1 || first.Items[0].CoverHash == nil || *first.Items[0].CoverHash != hash {
		t.Fatalf("first page should hydrate count and cover: %+v", first.Items[0])
	}
	second := getPage(first.NextCursor)
	if len(second.Items) != 2 || second.Items[0].ID != oldest.ID || second.Items[1].ID != newest.ID {
		t.Fatalf("second favorites page = %+v, want oldest then newest", second.Items)
	}
	if second.Total != 2 || second.NextCursor != "" {
		t.Fatalf("second page total=%d cursor=%q", second.Total, second.NextCursor)
	}
}

func TestBrowseRecentAlbumsOrderedByLeastRecentVisit(t *testing.T) {
	h, st, _ := newTestServer(t)
	ctx := context.Background()
	newAlbum := func(name string) store.Album {
		t.Helper()
		album, err := st.CreateAlbum(ctx, name, "manual", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return album
	}
	neverA := newAlbum("从未 A")
	neverB := newAlbum("从未 B")
	oldest := newAlbum("最久未访问")
	newest := newAlbum("最近访问")
	if _, err := st.VisitAlbum(ctx, oldest.ID, "2024-01-01T00:00:00"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.VisitAlbum(ctx, newest.ID, "2024-01-02T00:00:00"); err != nil {
		t.Fatal(err)
	}

	getPage := func(cursor string) browseAlbumPage {
		t.Helper()
		path := "/api/browse/albums?mode=recent&limit=2"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		rec := doJSONRequest(t, h, http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("recent status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var page browseAlbumPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}

	first := getPage("")
	if len(first.Items) != 2 || first.Items[0].ID != neverA.ID || first.Items[1].ID != neverB.ID {
		t.Fatalf("first recent page = %+v, want never-visited A then B", first.Items)
	}
	if first.Total != 4 || first.NextCursor == "" {
		t.Fatalf("first recent page total=%d cursor=%q", first.Total, first.NextCursor)
	}
	second := getPage(first.NextCursor)
	if len(second.Items) != 2 || second.Items[0].ID != oldest.ID || second.Items[1].ID != newest.ID {
		t.Fatalf("second recent page = %+v, want oldest visit then newest", second.Items)
	}
	if second.Total != 2 || second.NextCursor != "" {
		t.Fatalf("second recent page total=%d cursor=%q", second.Total, second.NextCursor)
	}
}

func TestBrowseImagesRandomLimitAndVisibility(t *testing.T) {
	h, st, paths := newTestServer(t)
	ctx := context.Background()
	for i := 1; i <= 45; i++ {
		hash := fmt.Sprintf("%064x", i)
		seedAsset(t, st, paths, hash, fmt.Sprintf("image-%d.jpg", i), "image/jpeg", []byte{byte(i)})
	}
	video := fmt.Sprintf("%064x", 100)
	seedAsset(t, st, paths, video, "video.mp4", "video/mp4", []byte("v"))
	hidden := fmt.Sprintf("%064x", 101)
	seedAsset(t, st, paths, hidden, "hidden.jpg", "image/jpeg", []byte("h"))
	if err := st.SetAssetStatus(ctx, hidden, "hidden", nil); err != nil {
		t.Fatal(err)
	}

	rec := doJSONRequest(t, h, http.MethodGet, "/api/browse/images", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items []store.Asset `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(page.Items) != 40 {
		t.Fatalf("默认应返回 40 张，得到 %d", len(page.Items))
	}
	seen := map[string]bool{}
	for _, item := range page.Items {
		if item.Status != "ready" || strings.HasPrefix(item.Mime, "video/") {
			t.Fatalf("返回了不可发现的资产: %+v", item)
		}
		if seen[item.Hash] {
			t.Fatalf("同一批出现重复图片: %s", item.Hash)
		}
		seen[item.Hash] = true
	}

	for _, suffix := range []string{"?limit=0", "?limit=41", "?limit=abc"} {
		rec = doJSONRequest(t, h, http.MethodGet, "/api/browse/images"+suffix, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", suffix, rec.Code)
		}
	}
}
