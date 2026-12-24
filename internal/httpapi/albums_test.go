package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestListAlbumsPaginationAndLegacyMode(t *testing.T) {
	h, st, _ := newTestServer(t)
	ctx := context.Background()
	ids := make([]int64, 0, 3)
	for _, name := range []string{"一", "二", "三"} {
		album, err := st.CreateAlbum(ctx, name, "manual", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, album.ID)
	}
	if _, err := st.DB().Exec(`UPDATE albums SET created_at = '2025-01-01T00:00:00'`); err != nil {
		t.Fatal(err)
	}

	rec := doJSONRequest(t, h, http.MethodGet, "/api/albums?limit=2", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("first page status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var first browseAlbumPage
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.Total != 3 || len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	if first.Items[0].ID != ids[2] || first.Items[1].ID != ids[1] {
		t.Fatalf("first page IDs = %d,%d; want %d,%d", first.Items[0].ID, first.Items[1].ID, ids[2], ids[1])
	}
	for _, album := range first.Items {
		if album.Count != 0 || album.CoverHash != nil {
			t.Fatalf("unexpected stats in page: %+v", album)
		}
	}

	rec = doJSONRequest(t, h, http.MethodGet, "/api/albums?limit=2&cursor="+first.NextCursor, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("second page status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var second browseAlbumPage
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.Total != 3 || len(second.Items) != 1 || second.NextCursor != "" {
		t.Fatalf("second page = %+v", second)
	}
	if second.Items[0].ID != ids[0] {
		t.Fatalf("second page ID = %d, want %d", second.Items[0].ID, ids[0])
	}

	// 未传分页参数的旧调用方仍应得到完整结果，且没有误导性的下一页游标。
	rec = doJSONRequest(t, h, http.MethodGet, "/api/albums", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy list status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var legacy browseAlbumPage
	if err := json.Unmarshal(rec.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Total != 3 || len(legacy.Items) != 3 || legacy.NextCursor != "" {
		t.Fatalf("legacy list = %+v", legacy)
	}

	for _, target := range []string{
		"/api/albums?limit=0",
		"/api/albums?limit=101",
		"/api/albums?limit=2&cursor=not-a-cursor",
	} {
		rec = doJSONRequest(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400; body = %s", target, rec.Code, rec.Body.String())
		}
	}
}
