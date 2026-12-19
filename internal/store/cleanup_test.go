package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestImportHistoryCleanupPlanAndApply(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// 资产与相册不是导入历史的子数据，清理后必须保留。
	assetHash := hashOf('m')
	addReady(t, s, assetHash, "keep.jpg", "", "2024-01-01T00:00:00", "ready")
	album, err := s.CreateAlbum(ctx, "目录导入创建的相册", "manual", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAlbumItems(ctx, album.ID, []string{assetHash}); err != nil {
		t.Fatal(err)
	}

	done, err := s.CreateBatch(ctx, "/photos/old", "2023-01-01T00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddImportItem(ctx, done.ID, "/photos/old/a.jpg", assetHash, "imported", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddImportItem(ctx, done.ID, "/photos/old/b.jpg", "", "unsupported", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`
		INSERT INTO import_album_groups
			(batch_id, name, source_path, status, album_id, created_at, finished_at)
		VALUES (?, '相册分组', '/photos/old/相册分组', 'done', ?, '2023-01-01T00:00:00', '2023-01-01T00:01:00')`,
		done.ID, album.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishBatch(ctx, done.ID, "done", "2023-01-01T00:01:00", "{}"); err != nil {
		t.Fatal(err)
	}

	failed, err := s.CreateBatch(ctx, "/photos/failed", "2024-02-01T00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishBatch(ctx, failed.ID, "failed", "2024-02-01T00:01:00", "{}"); err != nil {
		t.Fatal(err)
	}

	running, err := s.CreateBatch(ctx, "/photos/running", "2024-03-01T00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddImportItem(ctx, running.ID, "/photos/running/a.jpg", "", "pending", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := s.DB().Exec(`
		INSERT INTO phone_devices
			(device_key, name, model, manufacturer, android_version, last_addr, token,
			 created_at, last_seen_at, last_checkpoint, last_status, last_batch_id)
		VALUES ('phone|test', '测试手机', 'test', 'phone', '14', 'http://192.0.2.1:8765', '1234',
		        '2023-01-01T00:00:00', '2024-01-01T00:00:00', 42, 'done', ?)`, done.ID); err != nil {
		t.Fatal(err)
	}

	plan, err := s.PlanImportHistoryCleanup(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Batches) != 2 || plan.ImportItems != 2 || plan.AlbumGroups != 1 ||
		plan.PhoneLastBatchRef != 1 || plan.RunningBatches != 1 {
		t.Fatalf("unexpected cleanup plan: %+v", plan)
	}
	oldPlan, err := s.PlanImportHistoryCleanup(ctx, "2024-01-01T00:00:00")
	if err != nil {
		t.Fatal(err)
	}
	if len(oldPlan.Batches) != 1 || oldPlan.Batches[0].ID != done.ID {
		t.Fatalf("older-than plan = %+v, want only done batch %d", oldPlan, done.ID)
	}

	ids := make([]int64, 0, len(plan.Batches))
	for _, batch := range plan.Batches {
		ids = append(ids, batch.ID)
	}
	result, err := s.ApplyImportHistoryCleanup(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	if result.Batches != 2 || result.ImportItems != 2 || result.AlbumGroups != 1 ||
		result.PhoneLastBatchRef != 1 {
		t.Fatalf("unexpected cleanup result: %+v", result)
	}
	if _, err := s.GetBatch(ctx, done.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("done batch err = %v, want sql.ErrNoRows", err)
	}
	if _, err := s.GetBatch(ctx, failed.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("failed batch err = %v, want sql.ErrNoRows", err)
	}
	if _, err := s.GetBatch(ctx, running.ID); err != nil {
		t.Fatalf("running batch should remain: %v", err)
	}
	if _, err := s.GetAlbum(ctx, album.ID); err != nil {
		t.Fatalf("imported album should remain: %v", err)
	}
	if got, err := s.GetAsset(ctx, assetHash); err != nil || got.Hash != assetHash {
		t.Fatalf("asset should remain: %+v, %v", got, err)
	}
	var checkpoint int64
	var lastBatch sql.NullInt64
	if err := s.DB().QueryRowContext(ctx,
		`SELECT last_checkpoint, last_batch_id FROM phone_devices WHERE device_key = 'phone|test'`,
	).Scan(&checkpoint, &lastBatch); err != nil {
		t.Fatal(err)
	}
	if checkpoint != 42 || lastBatch.Valid {
		t.Fatalf("phone checkpoint=%d last_batch_valid=%v, want 42/false", checkpoint, lastBatch.Valid)
	}
	var remainingItems int
	if err := s.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM import_items WHERE batch_id = ?`, running.ID).Scan(&remainingItems); err != nil {
		t.Fatal(err)
	}
	if remainingItems != 1 {
		t.Fatalf("running batch items = %d, want 1", remainingItems)
	}

	again, err := s.PlanImportHistoryCleanup(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Batches) != 0 {
		t.Fatalf("second plan should have no terminal batches: %+v", again)
	}
}
