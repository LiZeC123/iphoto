package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// AlbumDeleteImpact 只描述正常模式下可见的图片。
// 隐藏图片不属于普通模式的可见状态，不能出现在任何删除影响或结果中。
type AlbumDeleteImpact struct {
	WillTrash int `json:"will_trash"`
	Shared    int `json:"shared"`
}

// VisibleAlbumHashes 返回相册中正常模式可见的图片（普通相册按成员表）。
// smart 相册没有可删除的固定成员，返回空集。
func (s *Store) VisibleAlbumHashes(ctx context.Context, albumID int64) ([]string, error) {
	var typ string
	if err := s.db.QueryRowContext(ctx, `SELECT type FROM albums WHERE id = ?`, albumID).Scan(&typ); err != nil {
		return nil, err
	}
	if typ == "smart" {
		return []string{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT ai.hash FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
		WHERE ai.album_id = ? AND a.status = 'ready'
		ORDER BY ai.position ASC, ai.added_at ASC, ai.hash`, albumID)
	if err != nil {
		return nil, fmt.Errorf("查询相册可见成员: %w", err)
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		out = append(out, hash)
	}
	return out, rows.Err()
}

// AlbumDeleteImpact 计算删除普通相册会回收多少独占图片，以及有多少可见图片
// 仍被其他相册引用。其他相册包括动态匹配的智能相册。
func (s *Store) AlbumDeleteImpact(ctx context.Context, albumID int64) (AlbumDeleteImpact, error) {
	var impact AlbumDeleteImpact
	hashes, err := s.VisibleAlbumHashes(ctx, albumID)
	if err != nil {
		return impact, err
	}
	if len(hashes) == 0 {
		return impact, nil
	}
	clauses, err := s.smartMembershipClauses(ctx)
	if err != nil {
		return impact, err
	}
	for _, hash := range hashes {
		shared, err := s.isSharedWithOtherAlbums(ctx, albumID, hash, clauses)
		if err != nil {
			return impact, err
		}
		if shared {
			impact.Shared++
		}
	}
	impact.WillTrash = len(hashes) - impact.Shared
	return impact, nil
}

// ExclusiveAlbumHashes 返回删除相册时应当回收的可见图片。
func (s *Store) ExclusiveAlbumHashes(ctx context.Context, albumID int64) ([]string, error) {
	hashes, err := s.VisibleAlbumHashes(ctx, albumID)
	if err != nil {
		return nil, err
	}
	if len(hashes) == 0 {
		return hashes, nil
	}
	clauses, err := s.smartMembershipClauses(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		ok, err := s.isSharedWithOtherAlbums(ctx, albumID, hash, clauses)
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, hash)
		}
	}
	return out, nil
}

type smartMembershipClause struct {
	where string
	args  []any
}

func (s *Store) smartMembershipClauses(ctx context.Context) ([]smartMembershipClause, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT rule_json FROM albums WHERE type = 'smart' AND rule_json IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("查询智能相册规则: %w", err)
	}
	defer rows.Close()
	clauses := make([]smartMembershipClause, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		root, err := parseSmartRule(raw)
		if err != nil {
			continue
		}
		where, args, err := buildSmartWhere(root)
		if err != nil {
			continue
		}
		clauses = append(clauses, smartMembershipClause{where: where, args: args})
	}
	return clauses, rows.Err()
}

// isSharedWithOtherAlbums 判断一张可见图片是否仍被另一个普通相册引用，
// 或仍匹配另一个智能相册。clauses 可由调用方预先解析并复用。
func (s *Store) isSharedWithOtherAlbums(
	ctx context.Context,
	albumID int64,
	hash string,
	clauses []smartMembershipClause,
) (bool, error) {
	var exists int
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM album_items ai JOIN assets a ON a.hash = ai.hash
			WHERE ai.hash = ? AND ai.album_id <> ? AND a.status = 'ready'
		)`, hash, albumID).Scan(&exists); err != nil {
		return false, fmt.Errorf("查询其他相册引用: %w", err)
	}
	if exists != 0 {
		return true, nil
	}

	for _, clause := range clauses {
		args := append([]any{hash}, clause.args...)
		if err := s.db.QueryRowContext(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM assets a
				WHERE a.hash = ? AND a.status = 'ready' AND `+clause.where+`
			)`, args...).Scan(&exists); err != nil {
			return false, fmt.Errorf("查询智能相册引用: %w", err)
		}
		if exists != 0 {
			return true, nil
		}
	}
	return false, nil
}

// SetAlbumFavorite 幂等设置收藏状态。
func (s *Store) SetAlbumFavorite(ctx context.Context, albumID int64, favorite bool) (Album, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE albums SET favorite = ? WHERE id = ?`, boolInt(favorite), albumID)
	if err != nil {
		return Album{}, fmt.Errorf("更新相册收藏: %w", err)
	}
	if err := requireAffected(res, 1); err != nil {
		return Album{}, err
	}
	return s.GetAlbum(ctx, albumID)
}

// VisitAlbum 记录一次“明确打开”。计数与最近访问时间在同一条 UPDATE 中完成。
func (s *Store) VisitAlbum(ctx context.Context, albumID int64, at string) (Album, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE albums SET visit_count = visit_count + 1, last_visited_at = ?
		WHERE id = ?`, at, albumID)
	if err != nil {
		return Album{}, fmt.Errorf("记录相册访问: %w", err)
	}
	if err := requireAffected(res, 1); err != nil {
		return Album{}, err
	}
	return s.GetAlbum(ctx, albumID)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// ErrAlbumNameAmbiguous 表示同名相册无法唯一确定合并目标。
var ErrAlbumNameAmbiguous = errors.New("同名相册无法唯一确定目标")

// ValidateAlbumImportNames 在文件写入前检查所有分组能否确定同名普通相册目标。
// 已存在一个同名普通相册可以合并；同名智能相册或多个同名普通相册则必须先解决。
func (s *Store) ValidateAlbumImportNames(ctx context.Context, names []string) error {
	seen := make(map[string]bool, len(names))
	for _, rawName := range names {
		name := strings.TrimSpace(rawName)
		if seen[name] {
			continue
		}
		seen[name] = true
		rows, err := s.db.QueryContext(ctx, `SELECT type FROM albums WHERE trim(name) = ?`, name)
		if err != nil {
			return fmt.Errorf("检查同名相册失败: %w", err)
		}
		manual := 0
		for rows.Next() {
			var typ string
			if err := rows.Scan(&typ); err != nil {
				rows.Close()
				return err
			}
			if typ == "smart" {
				rows.Close()
				return fmt.Errorf("%w：存在同名智能相册 %q", ErrAlbumNameAmbiguous, name)
			}
			manual++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if manual > 1 {
			return fmt.Errorf("%w：存在多个同名普通相册 %q", ErrAlbumNameAmbiguous, name)
		}
	}
	return nil
}

// AlbumImportGroup 对应 import_album_groups。
type AlbumImportGroup struct {
	ID         int64   `json:"id"`
	BatchID    int64   `json:"batch_id"`
	Name       string  `json:"name"`
	SourcePath string  `json:"source_path"`
	Status     string  `json:"status"`
	AlbumID    *int64  `json:"album_id,omitempty"`
	Error      string  `json:"error,omitempty"`
	CreatedAt  string  `json:"created_at"`
	FinishedAt *string `json:"finished_at"`
}

// CreateAlbumImportBatch 创建目录相册批次及全部子目录分组。
func (s *Store) CreateAlbumImportBatch(
	ctx context.Context, sourcePath, startedAt string, groups []AlbumImportGroup,
) (Batch, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Batch{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO import_batches (source_path, started_at, status, source, mode)
		VALUES (?, ?, 'running', 'local', 'albums')`, sourcePath, startedAt)
	if err != nil {
		return Batch{}, fmt.Errorf("创建相册导入批次: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Batch{}, err
	}
	for _, group := range groups {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO import_album_groups (batch_id, name, source_path, status, created_at)
			VALUES (?, ?, ?, 'pending', ?)`, id, group.Name, group.SourcePath, startedAt); err != nil {
			return Batch{}, fmt.Errorf("创建相册导入分组: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Batch{}, err
	}
	return Batch{ID: id, SourcePath: sourcePath, StartedAt: startedAt, Status: "running", Source: "local", Mode: "albums"}, nil
}

func scanAlbumImportGroup(scanner interface{ Scan(...any) error }) (AlbumImportGroup, error) {
	var (
		group    AlbumImportGroup
		albumID  sql.NullInt64
		errText  sql.NullString
		finished sql.NullString
	)
	if err := scanner.Scan(&group.ID, &group.BatchID, &group.Name, &group.SourcePath, &group.Status,
		&albumID, &errText, &group.CreatedAt, &finished); err != nil {
		return group, err
	}
	if albumID.Valid {
		v := albumID.Int64
		group.AlbumID = &v
	}
	group.Error = errText.String
	group.FinishedAt = nullStringPtr(finished)
	return group, nil
}

// ListAlbumImportGroups 返回某批次的子目录分组，顺序即实际处理顺序。
func (s *Store) ListAlbumImportGroups(ctx context.Context, batchID int64) ([]AlbumImportGroup, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, batch_id, name, source_path, status, album_id, error, created_at, finished_at
		FROM import_album_groups WHERE batch_id = ? ORDER BY id`, batchID)
	if err != nil {
		return nil, fmt.Errorf("查询相册导入分组: %w", err)
	}
	defer rows.Close()
	out := make([]AlbumImportGroup, 0)
	for rows.Next() {
		group, err := scanAlbumImportGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, group)
	}
	return out, rows.Err()
}

// MarkAlbumGroupRunning 记录分组开始处理。
func (s *Store) MarkAlbumGroupRunning(ctx context.Context, groupID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE import_album_groups SET status = 'running' WHERE id = ? AND status = 'pending'`, groupID)
	if err != nil {
		return fmt.Errorf("开始相册导入分组: %w", err)
	}
	return nil
}

// FailAlbumGroup 记录未完成的分组。
func (s *Store) FailAlbumGroup(ctx context.Context, groupID int64, status, message, finishedAt string) error {
	if status != "failed" && status != "cancelled" && status != "interrupted" {
		status = "failed"
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE import_album_groups SET status = ?, error = ?, finished_at = ?
		WHERE id = ?`, status, message, finishedAt, groupID)
	if err != nil {
		return fmt.Errorf("记录相册导入分组失败: %w", err)
	}
	return nil
}

// CancelPendingAlbumGroups 将尚未开始的目录分组标为取消。
func (s *Store) CancelPendingAlbumGroups(ctx context.Context, batchID int64, at string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE import_album_groups SET status = 'cancelled', finished_at = ?
		WHERE batch_id = ? AND status = 'pending'`, at, batchID)
	if err != nil {
		return fmt.Errorf("取消待处理相册导入分组: %w", err)
	}
	return nil
}

// FinalizeAlbumImportGroup 在单个事务里完成“创建或合并同名普通相册、写入成员、
// 记录分组结果”。重复调用不会重复创建相册或成员（分组状态已不是 running）。
func (s *Store) FinalizeAlbumImportGroup(
	ctx context.Context, batchID, groupID int64, hashes []string, finishedAt string,
) (AlbumImportGroup, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AlbumImportGroup{}, 0, err
	}
	defer tx.Rollback()

	var group AlbumImportGroup
	var albumID sql.NullInt64
	errText := sql.NullString{}
	var finished sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id, batch_id, name, source_path, status, album_id, error, created_at, finished_at
		FROM import_album_groups WHERE id = ? AND batch_id = ?`, groupID, batchID).
		Scan(&group.ID, &group.BatchID, &group.Name, &group.SourcePath, &group.Status,
			&albumID, &errText, &group.CreatedAt, &finished)
	if err != nil {
		return AlbumImportGroup{}, 0, err
	}
	if group.Status != "running" {
		return AlbumImportGroup{}, 0, fmt.Errorf("相册导入分组状态为 %s，无法归集", group.Status)
	}
	if len(hashes) == 0 {
		return AlbumImportGroup{}, 0, errors.New("没有可归集到相册的图片")
	}

	rows, err := tx.QueryContext(ctx, `SELECT id, type FROM albums WHERE trim(name) = ? ORDER BY id`, group.Name)
	if err != nil {
		return AlbumImportGroup{}, 0, fmt.Errorf("查询同名相册: %w", err)
	}
	type candidate struct {
		id  int64
		typ string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.typ); err != nil {
			rows.Close()
			return AlbumImportGroup{}, 0, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return AlbumImportGroup{}, 0, err
	}
	rows.Close()
	var manualIDs []int64
	for _, c := range candidates {
		if c.typ == "smart" {
			return AlbumImportGroup{}, 0,
				fmt.Errorf("%w：已存在同名智能相册 %q", ErrAlbumNameAmbiguous, group.Name)
		}
		manualIDs = append(manualIDs, c.id)
	}
	if len(manualIDs) > 1 {
		return AlbumImportGroup{}, 0,
			fmt.Errorf("%w：存在 %d 个同名普通相册 %q", ErrAlbumNameAmbiguous, len(manualIDs), group.Name)
	}
	var targetID int64
	if len(manualIDs) == 1 {
		targetID = manualIDs[0]
	} else {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO albums (name, type, created_at) VALUES (?, 'manual', ?)`,
			group.Name, finishedAt)
		if err != nil {
			return AlbumImportGroup{}, 0, fmt.Errorf("创建导入相册: %w", err)
		}
		targetID, err = res.LastInsertId()
		if err != nil {
			return AlbumImportGroup{}, 0, err
		}
	}

	added := 0
	for _, hash := range hashes {
		res, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO album_items (album_id, hash, position, added_at)
			VALUES (?, ?, 0, ?)`, targetID, hash, finishedAt)
		if err != nil {
			return AlbumImportGroup{}, 0, fmt.Errorf("归集导入图片: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			added++
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE import_album_groups SET status = 'done', album_id = ?, error = NULL, finished_at = ?
		WHERE id = ?`, targetID, finishedAt, groupID); err != nil {
		return AlbumImportGroup{}, 0, fmt.Errorf("记录相册导入完成: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return AlbumImportGroup{}, 0, err
	}
	group.Status = "done"
	group.AlbumID = &targetID
	group.Error = ""
	group.FinishedAt = &finishedAt
	return group, added, nil
}
