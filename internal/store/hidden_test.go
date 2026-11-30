package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestHiddenAssetLifecycle(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	addReady(t, s, hashOf('a'), "beach.jpg", "summer", "2023-05-01T10:00:00", "ready")
	addReady(t, s, hashOf('b'), "city.jpg", "", "2024-02-01T10:00:00", "ready")
	if err := s.AddTagsToAssets(ctx, []string{hashOf('a'), hashOf('b')}, []string{"trip"}); err != nil {
		t.Fatal(err)
	}

	if err := s.HideAsset(ctx, hashOf('a')); err != nil {
		t.Fatalf("HideAsset: %v", err)
	}
	a, err := s.GetAsset(ctx, hashOf('a'))
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != "hidden" || a.DeletedAt != nil {
		t.Fatalf("隐藏后状态 = %s, deleted_at = %v", a.Status, a.DeletedAt)
	}

	// 默认图库查询与时间线都不再包含隐藏资产。
	page, err := s.ListAssets(ctx, AssetFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Items[0].Hash != hashOf('b') {
		t.Fatalf("图库应只剩 b: %+v", page)
	}
	months, err := s.TimelineMonths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range months {
		if m.Month == "2023-05" {
			t.Fatalf("隐藏资产不应出现在普通时间线: %+v", months)
		}
	}

	// 隐藏页列表与年月聚合只包含 hidden。
	hiddenPage, err := s.ListHiddenAssets(ctx, AssetFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if hiddenPage.Total != 1 || hiddenPage.Items[0].Hash != hashOf('a') {
		t.Fatalf("隐藏列表 = %+v", hiddenPage)
	}
	hiddenMonths, err := s.HiddenTimelineMonths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(hiddenMonths) != 1 || hiddenMonths[0].Month != "2023-05" || hiddenMonths[0].Count != 1 {
		t.Fatalf("隐藏时间线 = %+v", hiddenMonths)
	}

	// 标签计数与未标记数只统计 ready。
	tags, err := s.ListTags(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 || tags[0].Count != 1 {
		t.Fatalf("标签计数应排除隐藏资产: %+v", tags)
	}

	// 状态迁移只允许 ready → hidden。
	if err := s.HideAsset(ctx, hashOf('a')); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("重复隐藏 err = %v, want sql.ErrNoRows", err)
	}
	if err := s.UnhideAsset(ctx, hashOf('a')); err != nil {
		t.Fatalf("UnhideAsset: %v", err)
	}
	a, err = s.GetAsset(ctx, hashOf('a'))
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != "ready" {
		t.Fatalf("解除隐藏后状态 = %s", a.Status)
	}
	if err := s.UnhideAsset(ctx, hashOf('a')); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("重复解除 err = %v, want sql.ErrNoRows", err)
	}
}

func TestHiddenAssetsExcludedFromAlbums(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	addReady(t, s, hashOf('a'), "a.jpg", "", "2024-01-01T10:00:00", "ready")
	addReady(t, s, hashOf('b'), "b.jpg", "", "2024-01-02T10:00:00", "ready")

	album, err := s.CreateAlbum(ctx, "测试相册", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAlbumItems(ctx, album.ID, []string{hashOf('a'), hashOf('b')}); err != nil {
		t.Fatal(err)
	}
	if err := s.HideAsset(ctx, hashOf('a')); err != nil {
		t.Fatal(err)
	}

	album, err = s.GetAlbum(ctx, album.ID)
	if err != nil {
		t.Fatal(err)
	}
	if album.Count != 1 {
		t.Fatalf("相册计数应排除隐藏资产: %d", album.Count)
	}
	items, err := s.ListAlbumItems(ctx, album.ID, "", "", 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	if items.Total != 1 || items.Items[0].Hash != hashOf('b') {
		t.Fatalf("相册成员 = %+v", items)
	}
	if album.CoverHash == nil || *album.CoverHash != hashOf('b') {
		t.Fatalf("相册封面不应取隐藏资产: %v", album.CoverHash)
	}

	if err := s.UnhideAsset(ctx, hashOf('a')); err != nil {
		t.Fatal(err)
	}
	album, err = s.GetAlbum(ctx, album.ID)
	if err != nil {
		t.Fatal(err)
	}
	if album.Count != 2 {
		t.Fatalf("解除隐藏后相册计数 = %d, want 2", album.Count)
	}
}

func TestListHiddenAssetsFilters(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	addReady(t, s, hashOf('a'), "beach.jpg", "summer 旅行", "2023-05-01T10:00:00", "hidden")
	addReady(t, s, hashOf('b'), "city.jpg", "", "2024-02-01T10:00:00", "hidden")
	addReady(t, s, hashOf('c'), "ready.jpg", "", "2024-03-01T10:00:00", "ready")
	if err := s.AddTagsToAssets(ctx, []string{hashOf('a')}, []string{"旅行"}); err != nil {
		t.Fatal(err)
	}

	page, err := s.ListHiddenAssets(ctx, AssetFilter{Q: "旅行"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Items[0].Hash != hashOf('a') {
		t.Fatalf("隐藏列表搜索失败: %+v", page)
	}

	page, err = s.ListHiddenAssets(ctx, AssetFilter{Tag: "旅行"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Items[0].Hash != hashOf('a') {
		t.Fatalf("隐藏列表标签筛选失败: %+v", page)
	}

	page, err = s.ListHiddenAssets(ctx, AssetFilter{From: "2024-01", To: "2024-12"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Items[0].Hash != hashOf('b') {
		t.Fatalf("隐藏列表时间筛选失败: %+v", page)
	}

	page, err = s.ListHiddenAssets(ctx, AssetFilter{Page: 2, PageSize: 1, Sort: "name_asc"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Items) != 1 || page.Items[0].Hash != hashOf('b') {
		t.Fatalf("隐藏列表分页失败: %+v", page)
	}
}

func TestHiddenAssetsExcludedFromDuplicateList(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	addReady(t, s, hashOf('a'), "dup.jpg", "", "2024-01-01T10:00:00", "ready")
	batch, err := s.CreateBatch(ctx, "/tmp/photos", "2024-01-01T00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddImportItem(ctx, batch.ID, "/tmp/photos/dup2.jpg", hashOf('a'), "duplicate_pending", ""); err != nil {
		t.Fatal(err)
	}
	if items, err := s.ListDuplicateItems(ctx, batch.ID); err != nil || len(items) != 1 {
		t.Fatalf("隐藏前重复项 = %+v, err = %v", items, err)
	}

	if err := s.HideAsset(ctx, hashOf('a')); err != nil {
		t.Fatal(err)
	}
	items, err := s.ListDuplicateItems(ctx, batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("隐藏资产的待处理重复项不应出现在普通模式: %+v", items)
	}

	if err := s.UnhideAsset(ctx, hashOf('a')); err != nil {
		t.Fatal(err)
	}
	if items, err := s.ListDuplicateItems(ctx, batch.ID); err != nil || len(items) != 1 {
		t.Fatalf("解除隐藏后重复项应恢复: %+v, err = %v", items, err)
	}
}
