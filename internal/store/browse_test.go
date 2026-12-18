package store

import (
	"context"
	"testing"
	"time"
)

func TestAlbumFavoriteVisitState(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	album, err := s.CreateAlbum(ctx, "状态测试", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.SetAlbumFavorite(ctx, album.ID, true)
	if err != nil || !updated.Favorite {
		t.Fatalf("收藏失败: %+v, %v", updated, err)
	}
	updated, err = s.SetAlbumFavorite(ctx, album.ID, true)
	if err != nil || !updated.Favorite {
		t.Fatalf("重复收藏应幂等: %+v, %v", updated, err)
	}
	at := time.Now().Format(TimeLayout)
	updated, err = s.VisitAlbum(ctx, album.ID, at)
	if err != nil || updated.VisitCount != 1 || updated.LastVisitedAt == nil {
		t.Fatalf("首次访问失败: %+v, %v", updated, err)
	}
	updated, err = s.VisitAlbum(ctx, album.ID, at)
	if err != nil || updated.VisitCount != 2 {
		t.Fatalf("访问次数累计失败: %+v, %v", updated, err)
	}
}

func TestAlbumDeleteImpactOnlyCountsVisibleImages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b, hidden, smartOnly := hashOf('a'), hashOf('b'), hashOf('c'), hashOf('d')
	addReady(t, s, a, "a.jpg", "", "2024-01-01T00:00:00", "ready")
	addReady(t, s, b, "b.jpg", "", "2024-01-01T00:00:00", "ready")
	addReady(t, s, hidden, "secret.jpg", "", "2024-01-01T00:00:00", "hidden")
	addReady(t, s, smartOnly, "tagged.jpg", "", "2024-01-01T00:00:00", "ready")
	if err := s.AddTagsToAssets(ctx, []string{smartOnly}, []string{"旅行"}); err != nil {
		t.Fatal(err)
	}
	album, _ := s.CreateAlbum(ctx, "主相册", "manual", nil, nil)
	other, _ := s.CreateAlbum(ctx, "另一个相册", "manual", nil, nil)
	rule := `{"op":"and","children":[{"type":"tag","value":"旅行"}]}`
	smart, err := s.CreateAlbum(ctx, "智能旅行", "smart", nil, &rule)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAlbumItems(ctx, album.ID, []string{a, b, hidden, smartOnly}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAlbumItems(ctx, other.ID, []string{b}); err != nil {
		t.Fatal(err)
	}

	impact, err := s.AlbumDeleteImpact(ctx, album.ID)
	if err != nil {
		t.Fatal(err)
	}
	// a 独占；b 被另一个普通相册引用；smartOnly 被智能相册动态引用；
	// hidden 不参与任何影响统计。
	if impact.WillTrash != 1 || impact.Shared != 2 {
		t.Fatalf("impact = %+v, want will_trash=1 shared=2", impact)
	}
	exclusive, err := s.ExclusiveAlbumHashes(ctx, album.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(exclusive) != 1 || exclusive[0] != a {
		t.Fatalf("exclusive = %v, want [%s]", exclusive, a)
	}
	// 删除智能相册的影响为零，且不拥有或删除任何图片。
	smartImpact, err := s.AlbumDeleteImpact(ctx, smart.ID)
	if err != nil || smartImpact.WillTrash != 0 || smartImpact.Shared != 0 {
		t.Fatalf("smart impact = %+v, %v", smartImpact, err)
	}
}

func TestAlbumImportGroupFinalizeCreatesOrMergesManualAlbum(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := hashOf('e'), hashOf('f')
	addReady(t, s, a, "a.jpg", "", "2024-01-01T00:00:00", "ready")
	addReady(t, s, b, "b.jpg", "", "2024-01-01T00:00:00", "ready")
	existing, err := s.CreateAlbum(ctx, "旅行", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := s.CreateAlbumImportBatch(ctx, "/tmp/root", time.Now().Format(TimeLayout), []AlbumImportGroup{
		{Name: "旅行", SourcePath: "/tmp/root/旅行"},
		{Name: "新相册", SourcePath: "/tmp/root/新相册"},
	})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := s.ListAlbumImportGroups(ctx, batch.ID)
	if err != nil || len(groups) != 2 {
		t.Fatalf("groups = %+v, %v", groups, err)
	}
	for i := range groups {
		if err := s.MarkAlbumGroupRunning(ctx, groups[i].ID); err != nil {
			t.Fatal(err)
		}
		finishedAt := time.Now().Add(time.Duration(i) * time.Second).Format(TimeLayout)
		hashes := []string{a}
		if i == 0 {
			hashes = []string{a, b}
		}
		group, added, err := s.FinalizeAlbumImportGroup(ctx, batch.ID, groups[i].ID, hashes, finishedAt)
		if err != nil {
			t.Fatal(err)
		}
		if group.AlbumID == nil || group.Status != "done" {
			t.Fatalf("group = %+v", group)
		}
		if i == 0 && (*group.AlbumID != existing.ID || added != 2) {
			t.Fatalf("应合并到已有相册，album=%v added=%d", group.AlbumID, added)
		}
	}
	albums, err := s.ListAlbums(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(albums) != 2 {
		t.Fatalf("albums = %+v, want existing + new only", albums)
	}
}
