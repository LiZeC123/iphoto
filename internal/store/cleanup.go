package store

import (
	"context"
	"database/sql"
	"fmt"
)

// ImportHistoryCleanupBatch 是预览中列出的一个终态导入批次。
type ImportHistoryCleanupBatch struct {
	ID          int64   `json:"id"`
	Source      string  `json:"source"`
	Mode        string  `json:"mode"`
	Status      string  `json:"status"`
	StartedAt   string  `json:"started_at"`
	FinishedAt  *string `json:"finished_at,omitempty"`
	ImportItems int64   `json:"import_items"`
	AlbumGroups int64   `json:"album_groups"`
}

// ImportHistoryCleanupPlan 是清理导入历史前的只读预览。
type ImportHistoryCleanupPlan struct {
	Batches           []ImportHistoryCleanupBatch `json:"batches"`
	ImportItems       int64                       `json:"import_items"`
	AlbumGroups       int64                       `json:"album_groups"`
	PhoneLastBatchRef int64                       `json:"phone_last_batch_refs"`
	RunningBatches    int64                       `json:"skipped_running_batches"`
}

// ImportHistoryCleanupResult 是实际删除的数据库行数。
type ImportHistoryCleanupResult struct {
	Batches           int64 `json:"batches"`
	ImportItems       int64 `json:"import_items"`
	AlbumGroups       int64 `json:"album_groups"`
	PhoneLastBatchRef int64 `json:"phone_last_batch_refs_cleared"`
}

const terminalImportBatchStatuses = `('done', 'failed', 'cancelled', 'interrupted')`

// PlanImportHistoryCleanup 列出可清理的终态导入批次及其级联数据。
// before 为空表示全部终态批次；非空时只选择 started_at 早于该时间的批次。
// running 批次永远不列入清理范围。
func (s *Store) PlanImportHistoryCleanup(ctx context.Context, before string) (ImportHistoryCleanupPlan, error) {
	where := `b.status IN ` + terminalImportBatchStatuses
	args := make([]any, 0, 1)
	if before != "" {
		where += ` AND b.started_at < ?`
		args = append(args, before)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT b.id, b.source, b.mode, b.status, b.started_at, b.finished_at,
			(SELECT count(*) FROM import_items i WHERE i.batch_id = b.id),
			(SELECT count(*) FROM import_album_groups g WHERE g.batch_id = b.id)
		FROM import_batches b
		WHERE `+where+`
		ORDER BY b.id`, args...)
	if err != nil {
		return ImportHistoryCleanupPlan{}, fmt.Errorf("查询可清理的导入批次: %w", err)
	}
	plan := ImportHistoryCleanupPlan{Batches: make([]ImportHistoryCleanupBatch, 0)}
	for rows.Next() {
		var (
			b        ImportHistoryCleanupBatch
			finished sql.NullString
		)
		if err := rows.Scan(&b.ID, &b.Source, &b.Mode, &b.Status, &b.StartedAt, &finished,
			&b.ImportItems, &b.AlbumGroups); err != nil {
			rows.Close()
			return ImportHistoryCleanupPlan{}, err
		}
		b.FinishedAt = nullStringPtr(finished)
		plan.Batches = append(plan.Batches, b)
		plan.ImportItems += b.ImportItems
		plan.AlbumGroups += b.AlbumGroups
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return ImportHistoryCleanupPlan{}, err
	}

	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM phone_devices WHERE last_batch_id IN (
			SELECT b.id FROM import_batches b WHERE `+where+`)`, args...,
	).Scan(&plan.PhoneLastBatchRef); err != nil {
		return ImportHistoryCleanupPlan{}, fmt.Errorf("统计手机设备引用的导入批次: %w", err)
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM import_batches WHERE status = 'running'`,
	).Scan(&plan.RunningBatches); err != nil {
		return ImportHistoryCleanupPlan{}, fmt.Errorf("统计运行中的导入批次: %w", err)
	}
	return plan, nil
}

// ApplyImportHistoryCleanup 在一个事务内删除预览确认过的批次及其级联数据。
// 只清理明确传入的批次 ID，不动资产、相册、手机同步账本和设置。
func (s *Store) ApplyImportHistoryCleanup(ctx context.Context, ids []int64) (ImportHistoryCleanupResult, error) {
	var result ImportHistoryCleanupResult
	ids = uniqueIDs(ids)
	if len(ids) == 0 {
		return result, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("开始清理导入历史: %w", err)
	}
	defer tx.Rollback()

	for start := 0; start < len(ids); start += albumStatsChunkSize {
		end := start + albumStatsChunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		args := idArgs(chunk)
		marks := placeholders(len(chunk))

		res, err := tx.ExecContext(ctx,
			`UPDATE phone_devices SET last_batch_id = NULL WHERE last_batch_id IN (`+marks+`)`, args...)
		if err != nil {
			return result, fmt.Errorf("清理手机设备的历史批次引用: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return result, err
		} else {
			result.PhoneLastBatchRef += n
		}

		for _, target := range []struct {
			table string
			dest  *int64
		}{
			{"import_items", &result.ImportItems},
			{"import_album_groups", &result.AlbumGroups},
		} {
			res, err := tx.ExecContext(ctx,
				`DELETE FROM `+target.table+` WHERE batch_id IN (`+marks+`)`, args...)
			if err != nil {
				return result, fmt.Errorf("清理 %s: %w", target.table, err)
			}
			if n, err := res.RowsAffected(); err != nil {
				return result, err
			} else {
				*target.dest += n
			}
		}

		res, err = tx.ExecContext(ctx, `DELETE FROM import_batches WHERE id IN (`+marks+`)`, args...)
		if err != nil {
			return result, fmt.Errorf("清理 import_batches: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return result, err
		} else {
			result.Batches += n
		}
	}

	// 预览确认后若批次被并发删除，宁可整体回滚，也不把部分执行误报为成功。
	if result.Batches != int64(len(ids)) {
		return ImportHistoryCleanupResult{}, fmt.Errorf(
			"待清理批次已变化：确认 %d 个，实际删除 %d 个", len(ids), result.Batches)
	}
	if err := tx.Commit(); err != nil {
		return ImportHistoryCleanupResult{}, fmt.Errorf("提交导入历史清理: %w", err)
	}
	return result, nil
}

func uniqueIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func idArgs(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}
