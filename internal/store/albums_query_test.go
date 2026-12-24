package store

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestListAlbumsBatchStatsMatchSingleAlbumQueries(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	alpha, zeta, hidden, travel := hashOf('a'), hashOf('z'), hashOf('h'), hashOf('t')
	sight := hashOf('s')
	addReady(t, s, alpha, "Alpha.jpg", "", "2024-01-01T00:00:00", "ready")
	addReady(t, s, zeta, "zeta.jpg", "", "2023-01-01T00:00:00", "ready")
	addReady(t, s, hidden, "hidden.jpg", "", "2024-02-01T00:00:00", "hidden")
	addReady(t, s, travel, "travel.jpg", "", "2024-03-01T00:00:00", "ready")
	addReady(t, s, sight, "sight.jpg", "", "2024-04-01T00:00:00", "ready")
	if err := s.AddTagsToAssets(ctx, []string{travel, sight}, []string{"旅行"}); err != nil {
		t.Fatal(err)
	}

	manual, err := s.CreateAlbum(ctx, "手动相册", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAlbumItems(ctx, manual.ID, []string{zeta, alpha, hidden}); err != nil {
		t.Fatal(err)
	}
	empty, err := s.CreateAlbum(ctx, "空相册", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rule := `{"op":"and","children":[{"type":"tag","value":"旅行"}]}`
	smart, err := s.CreateAlbum(ctx, "智能旅行", "smart", nil, &rule)
	if err != nil {
		t.Fatal(err)
	}
	timeRule := `{"op":"and","children":[{"type":"time_range","from":"2023-01","to":"2023-12"}]}`
	timed, err := s.CreateAlbum(ctx, "智能 2023", "smart", nil, &timeRule)
	if err != nil {
		t.Fatal(err)
	}

	albums, err := s.ListAlbums(ctx, "", "")
	if err != nil {
		t.Fatalf("ListAlbums: %v", err)
	}
	if len(albums) != 4 {
		t.Fatalf("albums = %d, want 4", len(albums))
	}
	byID := make(map[int64]Album, len(albums))
	for _, album := range albums {
		byID[album.ID] = album
	}
	for _, want := range []int64{manual.ID, empty.ID, smart.ID, timed.ID} {
		got := byID[want]
		expected, err := s.GetAlbum(ctx, want)
		if err != nil {
			t.Fatalf("GetAlbum(%d): %v", want, err)
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("album %d = %+v, want %+v", want, got, expected)
		}
	}

	if got := byID[manual.ID]; got.Count != 2 || got.CoverHash == nil || *got.CoverHash != alpha {
		t.Fatalf("manual stats = %+v, want count 2 and Alpha cover", got)
	}
	if got := byID[empty.ID]; got.Count != 0 || got.CoverHash != nil {
		t.Fatalf("empty stats = %+v", got)
	}
	if got := byID[smart.ID]; got.Count != 2 || got.CoverHash == nil || *got.CoverHash != sight {
		t.Fatalf("smart stats = %+v, want count 2 and sight cover", got)
	}
	if got := byID[timed.ID]; got.Count != 1 || got.CoverHash == nil || *got.CoverHash != zeta {
		t.Fatalf("timed smart stats = %+v, want count 1 and zeta cover", got)
	}

	manualOnly, err := s.ListAlbums(ctx, "", "manual")
	if err != nil || len(manualOnly) != 2 {
		t.Fatalf("manual filter = %d, %v", len(manualOnly), err)
	}
	search, err := s.ListAlbums(ctx, "智能旅行", "")
	if err != nil || len(search) != 1 || search[0].ID != smart.ID {
		t.Fatalf("search = %+v, %v", search, err)
	}
}

// TestAlbumStatsQueriesKeepCoveringIndexJoinOrder 防止再次被查询计划器改成
// 先扫描全部 assets、再探测相册成员的慢计划；该退化曾在 50k 资产合成库上把查询从毫秒拉到十几秒。
func TestAlbumStatsQueriesKeepCoveringIndexJoinOrder(t *testing.T) {
	s := newTestStore(t)
	for _, testCase := range []struct {
		name      string
		query     string
		wantAsset string
	}{
		{
			name:      "counts",
			query:     fmt.Sprintf(manualAlbumCountsSQL, placeholders(1)),
			wantAsset: "SEARCH a USING COVERING INDEX idx_assets_hash_status",
		},
		{
			name:      "covers",
			query:     fmt.Sprintf(manualAlbumCoversSQL, placeholders(1)),
			wantAsset: "SEARCH a USING COVERING INDEX idx_assets_hash_status_name",
		},
	} {
		rows, err := s.DB().Query(`EXPLAIN QUERY PLAN `+testCase.query, int64(1))
		if err != nil {
			t.Fatalf("%s plan: %v", testCase.name, err)
		}
		var lines []string
		for rows.Next() {
			var id, parent, notUsed int
			var detail string
			if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
				rows.Close()
				t.Fatalf("%s plan scan: %v", testCase.name, err)
			}
			lines = append(lines, detail)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			t.Fatalf("%s plan rows: %v", testCase.name, err)
		}
		plan := strings.Join(lines, "\n")
		for _, want := range []string{
			"SEARCH ai USING COVERING INDEX sqlite_autoindex_album_items_1",
			testCase.wantAsset,
		} {
			if !strings.Contains(plan, want) {
				t.Fatalf("%s query plan 缺少 %q:\n%s", testCase.name, want, plan)
			}
		}
		if strings.Contains(plan, "SCAN a") || strings.Contains(plan, "idx_assets_status") {
			t.Fatalf("%s query plan 重新从 assets 全表/状态索引开始:\n%s", testCase.name, plan)
		}
	}
}

// TestAlbumItemQueriesKeepMembershipIndexJoinOrder 防止相册详情的成员分页、
// 数量、封面、月份以及删除影响查询重新从 assets 状态索引开始全库扫描。
func TestAlbumItemQueriesKeepMembershipIndexJoinOrder(t *testing.T) {
	s := newTestStore(t)
	queries := map[string]string{
		"count": `SELECT count(*) FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = ? AND a.status = 'ready'`,
		"first cover": `SELECT ai.hash FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = ? AND a.status = 'ready'
			ORDER BY a.original_name COLLATE NOCASE ASC, a.hash ASC LIMIT 1`,
		"items": `SELECT a.hash, a.original_name FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = ? AND a.status = 'ready'
			ORDER BY a.original_name COLLATE NOCASE ASC, a.hash ASC LIMIT 200 OFFSET 0`,
		"months": `SELECT substr(COALESCE(a.taken_at_override, a.taken_at), 1, 7) AS month, count(*)
			FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = ? AND a.status = 'ready'
				AND COALESCE(a.taken_at_override, a.taken_at) IS NOT NULL
				AND length(COALESCE(a.taken_at_override, a.taken_at)) >= 7
			GROUP BY month ORDER BY month DESC`,
		"visible hashes": `SELECT ai.hash FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = ? AND a.status = 'ready'
			ORDER BY ai.position ASC, ai.added_at ASC, ai.hash`,
	}
	for name, query := range queries {
		rows, err := s.DB().Query(`EXPLAIN QUERY PLAN `+query, int64(1))
		if err != nil {
			t.Fatalf("%s plan: %v", name, err)
		}
		var lines []string
		for rows.Next() {
			var id, parent, notUsed int
			var detail string
			if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
				rows.Close()
				t.Fatalf("%s plan scan: %v", name, err)
			}
			lines = append(lines, detail)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			t.Fatalf("%s plan rows: %v", name, err)
		}
		plan := strings.Join(lines, "\n")
		if !strings.Contains(plan, "SEARCH ai USING") ||
			!strings.Contains(plan, "sqlite_autoindex_album_items_1") {
			t.Fatalf("%s query plan 没有从相册成员主键开始:\n%s", name, plan)
		}
		if strings.Contains(plan, "SCAN a") || strings.Contains(plan, "idx_assets_status") {
			t.Fatalf("%s query plan 重新从 assets 状态索引/全表开始:\n%s", name, plan)
		}
	}
}

func TestListLeastVisitedAlbumHeadersCursorAndTieOrder(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	newAlbum := func(name string) Album {
		t.Helper()
		album, err := s.CreateAlbum(ctx, name, "manual", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return album
	}
	neverA := newAlbum("从未 A")
	neverB := newAlbum("从未 B")
	oldest := newAlbum("最久未访问")
	middle := newAlbum("中间")
	tied := newAlbum("同一时刻")
	tiedLater := newAlbum("同一时刻较大 ID")
	for _, entry := range []struct {
		id int64
		at string
	}{
		{oldest.ID, "2024-01-01T00:00:00"},
		{middle.ID, "2024-01-02T00:00:00"},
		{tied.ID, "2024-01-03T00:00:00"},
		{tiedLater.ID, "2024-01-03T00:00:00"},
	} {
		if _, err := s.VisitAlbum(ctx, entry.id, entry.at); err != nil {
			t.Fatal(err)
		}
	}
	// 从未访问的按 id 升序排在最前；之后按 last_visited_at 升序、id 升序。
	// 这个顺序与创建时间倒序完全不同，确保“最新相册”已不再按导入顺序。
	want := []int64{neverA.ID, neverB.ID, oldest.ID, middle.ID, tied.ID, tiedLater.ID}

	var got []int64
	var after *FavoriteAlbumCursor
	for {
		rows, total, err := s.ListLeastVisitedAlbumHeaders(ctx, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		if total != len(want)-len(got) {
			t.Fatalf("total = %d, want remaining %d", total, len(want)-len(got))
		}
		for _, album := range rows {
			got = append(got, album.ID)
		}
		if len(rows) == 0 {
			break
		}
		last := rows[len(rows)-1]
		after = &FavoriteAlbumCursor{ID: last.ID}
		if last.LastVisitedAt != nil {
			v := *last.LastVisitedAt
			after.LastVisitedAt = &v
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("least-visited order = %v, want %v", got, want)
	}
}

func TestListFavoriteAlbumHeadersOldestAndNeverVisitedFirst(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	newAlbum := func(name string) Album {
		t.Helper()
		album, err := s.CreateAlbum(ctx, name, "manual", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetAlbumFavorite(ctx, album.ID, true); err != nil {
			t.Fatal(err)
		}
		return album
	}
	neverA := newAlbum("从未 A")
	neverB := newAlbum("从未 B")
	oldest := newAlbum("最旧")
	notFavorite, err := s.CreateAlbum(ctx, "未收藏", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	middle := newAlbum("中间")
	tied := newAlbum("同一时刻")
	tiedLaterID := newAlbum("同一时刻，较大 ID")
	for _, entry := range []struct {
		id int64
		at string
	}{
		{oldest.ID, "2024-01-01T00:00:00"},
		{middle.ID, "2024-01-02T00:00:00"},
		{tied.ID, "2024-01-03T00:00:00"},
		{tiedLaterID.ID, "2024-01-03T00:00:00"},
	} {
		if _, err := s.VisitAlbum(ctx, entry.id, entry.at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.VisitAlbum(ctx, notFavorite.ID, "2023-01-01T00:00:00"); err != nil {
		t.Fatal(err)
	}

	want := []int64{neverA.ID, neverB.ID, oldest.ID, middle.ID, tied.ID, tiedLaterID.ID}
	if got := favoriteIDs(t, s, 0, len(want)); !reflect.DeepEqual(got, want) {
		t.Fatalf("favorite order = %v, want %v", got, want)
	}

	got := favoriteIDs(t, s, 2, len(want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paged favorite order = %v, want %v", got, want)
	}
}

func favoriteIDs(t *testing.T, s *Store, pageSize, wantTotal int) []int64 {
	t.Helper()
	ctx := context.Background()
	var (
		out   []int64
		after *FavoriteAlbumCursor
	)
	for {
		rows, total, err := s.ListFavoriteAlbumHeaders(ctx, after, pageSize)
		if err != nil {
			t.Fatal(err)
		}
		if total != wantTotal-len(out) {
			t.Fatalf("favorite total = %d, want %d", total, wantTotal-len(out))
		}
		for _, album := range rows {
			out = append(out, album.ID)
		}
		if len(rows) == 0 {
			break
		}
		last := rows[len(rows)-1]
		after = &FavoriteAlbumCursor{ID: last.ID}
		if last.LastVisitedAt != nil {
			v := *last.LastVisitedAt
			after.LastVisitedAt = &v
		}
	}
	return out
}

func TestListAlbumsPageUsesKeysetAndKeepsFilteredTotal(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	ids := make([]int64, 0, 5)
	for i := 0; i < 5; i++ {
		typ := "manual"
		if i%2 == 1 {
			typ = "smart"
		}
		rule := `{"op":"and","children":[{"type":"tag","value":"旅行"}]}`
		var ruleJSON *string
		if typ == "smart" {
			ruleJSON = &rule
		}
		album, err := s.CreateAlbum(ctx, fmt.Sprintf("相册-%d", i), typ, nil, ruleJSON)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, album.ID)
	}
	// 前两个相册故意拥有相同时间，用 id 作为稳定的第二排序键。
	for i, id := range ids {
		created := "2025-01-05T00:00:00"
		if i < 2 {
			created = "2025-01-01T00:00:00"
		}
		if _, err := s.DB().Exec(`UPDATE albums SET created_at = ? WHERE id = ?`, created, id); err != nil {
			t.Fatal(err)
		}
	}

	first, total, hasMore, err := s.ListAlbumsPage(ctx, "", "", nil, 3)
	if err != nil {
		t.Fatalf("ListAlbumsPage first: %v", err)
	}
	if total != 5 || len(first) != 3 {
		t.Fatalf("first = %d, total = %d; want 3 and 5", len(first), total)
	}
	if !hasMore {
		t.Fatal("first page should report a next page")
	}
	if first[0].ID != ids[4] || first[1].ID != ids[3] || first[2].ID != ids[2] {
		t.Fatalf("first-page order = %v, want %v", []int64{first[0].ID, first[1].ID, first[2].ID},
			[]int64{ids[4], ids[3], ids[2]})
	}

	// 翻页过程中插入一个更新的相册，不应该让下一页偏移或重复。
	fresh, err := s.CreateAlbum(ctx, "翻页时新增", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := first[len(first)-1]
	second, total, hasMore, err := s.ListAlbumsPage(ctx, "", "", &AlbumListCursor{CreatedAt: last.CreatedAt, ID: last.ID}, 3)
	if err != nil {
		t.Fatalf("ListAlbumsPage second: %v", err)
	}
	if total != 6 {
		t.Fatalf("second total = %d, want current matching total 6", total)
	}
	if len(second) != 2 {
		t.Fatalf("second len = %d, want 2", len(second))
	}
	if hasMore {
		t.Fatal("second page should be the last page")
	}
	if second[0].ID != ids[1] || second[1].ID != ids[0] {
		t.Fatalf("second-page ids = %d,%d; want %d,%d", second[0].ID, second[1].ID, ids[1], ids[0])
	}
	if fresh.ID == second[0].ID || fresh.ID == second[1].ID {
		t.Fatal("new album inserted above the cursor must not appear in a later page")
	}

	smart, total, _, err := s.ListAlbumsPage(ctx, "", "smart", nil, 10)
	if err != nil {
		t.Fatalf("smart page: %v", err)
	}
	if total != 2 || len(smart) != 2 {
		t.Fatalf("smart filtered = %d, total = %d; want 2", len(smart), total)
	}
	for _, album := range smart {
		if album.Type != "smart" {
			t.Fatalf("non-smart album in filtered page: %+v", album)
		}
	}
	search, total, _, err := s.ListAlbumsPage(ctx, "相册-", "", nil, 10)
	if err != nil {
		t.Fatalf("search page: %v", err)
	}
	if total != 5 || len(search) != 5 {
		t.Fatalf("search filtered = %d, total = %d; want 5", len(search), total)
	}
}
