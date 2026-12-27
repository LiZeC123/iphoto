package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrAssetExists 表示要写入的资产哈希已经有一条记录。
var ErrAssetExists = errors.New("资产哈希已存在")

// VideoMetadata 是可由媒体文件重新得到的视频技术信息。
type VideoMetadata struct {
	DurationMS   int64  `json:"duration_ms"`
	VideoCodec   string `json:"video_codec"`
	VideoBitRate int64  `json:"video_bit_rate"`
	AudioBitRate int64  `json:"audio_bit_rate"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	ProbedAt     string `json:"-"`
}

// PutVideoMetadata 保存视频探测结果。
func (s *Store) PutVideoMetadata(ctx context.Context, hash string, m VideoMetadata) error {
	if m.ProbedAt == "" {
		m.ProbedAt = time.Now().Format(TimeLayout)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO asset_video_metadata(hash, duration_ms, video_codec, video_bit_rate,
			audio_bit_rate, width, height, probed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(hash) DO UPDATE SET
			duration_ms=excluded.duration_ms, video_codec=excluded.video_codec,
			video_bit_rate=excluded.video_bit_rate, audio_bit_rate=excluded.audio_bit_rate,
			width=excluded.width, height=excluded.height, probed_at=excluded.probed_at`,
		hash, m.DurationMS, m.VideoCodec, m.VideoBitRate, m.AudioBitRate, m.Width, m.Height, m.ProbedAt)
	if err != nil {
		return fmt.Errorf("保存视频信息: %w", err)
	}
	return nil
}

// GetVideoMetadata 读取视频探测结果，不存在时返回 sql.ErrNoRows。
func (s *Store) GetVideoMetadata(ctx context.Context, hash string) (VideoMetadata, error) {
	var m VideoMetadata
	err := s.db.QueryRowContext(ctx, `
		SELECT duration_ms, video_codec, video_bit_rate, audio_bit_rate, width, height, probed_at
		FROM asset_video_metadata WHERE hash = ?`, hash).
		Scan(&m.DurationMS, &m.VideoCodec, &m.VideoBitRate, &m.AudioBitRate, &m.Width, &m.Height, &m.ProbedAt)
	if err != nil {
		return VideoMetadata{}, err
	}
	return m, nil
}

// UpdateAssetTechnical 只更新从文件事实得到的技术字段。
func (s *Store) UpdateAssetTechnical(ctx context.Context, hash string, size int64, mime string, width, height *int) error {
	if width != nil && *width <= 0 {
		width = nil
	}
	if height != nil && *height <= 0 {
		height = nil
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE assets SET size=?, mime=?, width=?, height=? WHERE hash=?`,
		size, mime, width, height, hash)
	if err != nil {
		return fmt.Errorf("更新技术字段: %w", err)
	}
	return requireAffected(res, 1)
}

// DeleteAssetRecordAndCover 删除缺失资产记录并清除相册中已经悬空的封面引用。
func (s *Store) DeleteAssetRecordAndCover(ctx context.Context, hash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE albums SET cover_hash=NULL WHERE cover_hash=?`, hash); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM assets WHERE hash=?`, hash); err != nil {
		return err
	}
	return tx.Commit()
}

// ReplaceAssetContent 建立新哈希资产并继承旧资产的用户关联。
// trashOld=true 用于转码：旧资产仍可恢复。trashOld=false 用于文件内容已经变成
// 另一个哈希的完整性修复：旧内容已经不在，旧记录需要删除。
func (s *Store) ReplaceAssetContent(
	ctx context.Context, oldHash, newHash, newStorageName, newRelPath string,
	newSize int64, newMime string, width, height *int, trashOld bool, deletedAt *string,
	video *VideoMetadata,
) (Asset, error) {
	if oldHash == newHash {
		return Asset{}, errors.New("新旧哈希不能相同")
	}
	if width != nil && *width <= 0 {
		width = nil
	}
	if height != nil && *height <= 0 {
		height = nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Asset{}, err
	}
	defer tx.Rollback()

	var old Asset
	row := tx.QueryRowContext(ctx, `SELECT `+assetColumns+` FROM assets a WHERE a.hash=?`, oldHash)
	old, err = scanAsset(row)
	if err != nil {
		return Asset{}, err
	}
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM assets WHERE hash=?`, newHash).Scan(&exists)
	if err == nil {
		return Asset{}, ErrAssetExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Asset{}, err
	}
	if old.Status != "ready" && old.Status != "hidden" {
		return Asset{}, fmt.Errorf("原资产状态为 %s，不能替换内容", old.Status)
	}
	newStatus := old.Status
	if old.Status == "ready" {
		newStatus = "ready"
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO assets(hash, original_name, storage_name, rel_path, size, mime,
			width, height, taken_at, taken_at_source, taken_at_override, note,
			added_at, status, deleted_at)
		SELECT ?, original_name, ?, ?, ?, ?, ?, ?, taken_at, taken_at_source,
			taken_at_override, note, added_at, ?, NULL
		FROM assets WHERE hash=?`,
		newHash, newStorageName, newRelPath, newSize, newMime, width, height, newStatus, oldHash)
	if err != nil {
		return Asset{}, fmt.Errorf("建立转换后的资产: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO asset_tags(hash, tag_id)
		SELECT ?, tag_id FROM asset_tags WHERE hash=?`, newHash, oldHash); err != nil {
		return Asset{}, fmt.Errorf("继承标签: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO album_items(album_id, hash, position, added_at)
		SELECT album_id, ?, position, added_at FROM album_items WHERE hash=?`, newHash, oldHash); err != nil {
		return Asset{}, fmt.Errorf("继承相册成员关系: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE albums SET cover_hash=? WHERE cover_hash=?`, newHash, oldHash); err != nil {
		return Asset{}, fmt.Errorf("调整相册封面: %w", err)
	}
	if video != nil {
		probedAt := video.ProbedAt
		if probedAt == "" {
			probedAt = time.Now().Format(TimeLayout)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO asset_video_metadata(hash, duration_ms, video_codec, video_bit_rate,
				audio_bit_rate, width, height, probed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			newHash, video.DurationMS, video.VideoCodec, video.VideoBitRate, video.AudioBitRate,
			video.Width, video.Height, probedAt); err != nil {
			return Asset{}, fmt.Errorf("保存新视频信息: %w", err)
		}
	}
	if trashOld {
		if deletedAt == nil {
			now := time.Now().Format(TimeLayout)
			deletedAt = &now
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE assets SET status='trashed', deleted_at=? WHERE hash=?`, deletedAt, oldHash); err != nil {
			return Asset{}, fmt.Errorf("把旧资产移入回收站: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM assets WHERE hash=?`, oldHash); err != nil {
			return Asset{}, fmt.Errorf("删除被替换的旧记录: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, err
	}
	return s.GetAsset(ctx, newHash)
}

// PhoneMediaHasHash 判断手机同步账本是否曾见过该哈希。
func (s *Store) PhoneMediaHasHash(ctx context.Context, hash string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM phone_media WHERE hash=?`, hash).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// TranscodeBatch 是一次批量转码操作的展示分组。
type TranscodeBatch struct {
	ID        string         `json:"id"`
	CreatedAt string         `json:"created_at"`
	Jobs      []TranscodeJob `json:"jobs,omitempty"`
}

// TranscodeJob 是单个视频转码任务。TargetBitRate 是提交时确认的快照。
type TranscodeJob struct {
	ID             string  `json:"id"`
	BatchID        string  `json:"batch_id"`
	AssetHash      string  `json:"asset_hash"`
	Codec          string  `json:"codec"`
	Encoder        string  `json:"encoder"`
	Tier           string  `json:"tier"`
	TargetBitRate  int64   `json:"target_bit_rate"`
	EstimatedBytes int64   `json:"estimated_bytes"`
	Status         string  `json:"status"`
	Progress       int     `json:"progress"`
	Error          string  `json:"error,omitempty"`
	ResultHash     string  `json:"result_hash,omitempty"`
	TempPath       string  `json:"-"`
	CreatedAt      string  `json:"created_at"`
	StartedAt      *string `json:"started_at,omitempty"`
	FinishedAt     *string `json:"finished_at,omitempty"`
}

const transcodeJobColumns = `id, batch_id, asset_hash, codec, encoder, tier,
	target_bit_rate, estimated_bytes, status, progress, error, result_hash,
	temp_path, created_at, started_at, finished_at`

type transcodeScanner interface{ Scan(dest ...any) error }

func scanTranscodeJob(row transcodeScanner) (TranscodeJob, error) {
	var j TranscodeJob
	var started, finished sql.NullString
	err := row.Scan(&j.ID, &j.BatchID, &j.AssetHash, &j.Codec, &j.Encoder, &j.Tier,
		&j.TargetBitRate, &j.EstimatedBytes, &j.Status, &j.Progress, &j.Error, &j.ResultHash,
		&j.TempPath, &j.CreatedAt, &started, &finished)
	if err != nil {
		return j, err
	}
	j.StartedAt = nullStringPtr(started)
	j.FinishedAt = nullStringPtr(finished)
	return j, nil
}

// CreateTranscodeBatch 在一个事务中写入批次和所有任务。
func (s *Store) CreateTranscodeBatch(ctx context.Context, batch TranscodeBatch) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO transcode_batches(id, created_at) VALUES(?,?)`,
		batch.ID, batch.CreatedAt); err != nil {
		return fmt.Errorf("创建转码批次: %w", err)
	}
	for _, j := range batch.Jobs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO transcode_jobs(id,batch_id,asset_hash,codec,encoder,tier,target_bit_rate,
				estimated_bytes,status,progress,error,result_hash,temp_path,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,0,'','','',?)`,
			j.ID, batch.ID, j.AssetHash, j.Codec, j.Encoder, j.Tier, j.TargetBitRate,
			j.EstimatedBytes, j.Status, j.CreatedAt); err != nil {
			return fmt.Errorf("创建转码任务: %w", err)
		}
	}
	return tx.Commit()
}

// GetTranscodeJob 读取一个任务。
func (s *Store) GetTranscodeJob(ctx context.Context, id string) (TranscodeJob, error) {
	return scanTranscodeJob(s.db.QueryRowContext(ctx,
		`SELECT `+transcodeJobColumns+` FROM transcode_jobs WHERE id=?`, id))
}

// ListTranscodeJobs 按创建时间读取批次任务；batchID 为空时读取所有任务。
func (s *Store) ListTranscodeJobs(ctx context.Context, batchID string) ([]TranscodeJob, error) {
	query := `SELECT ` + transcodeJobColumns + ` FROM transcode_jobs`
	args := []any{}
	if batchID != "" {
		query += ` WHERE batch_id=?`
		args = append(args, batchID)
	}
	query += ` ORDER BY created_at, id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TranscodeJob, 0)
	for rows.Next() {
		j, err := scanTranscodeJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// UpdateTranscodeJob 更新任务的可变状态字段。
func (s *Store) UpdateTranscodeJob(ctx context.Context, j TranscodeJob) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE transcode_jobs SET status=?, progress=?, error=?, result_hash=?, temp_path=?,
			started_at=?, finished_at=? WHERE id=?`,
		j.Status, j.Progress, j.Error, j.ResultHash, j.TempPath, j.StartedAt, j.FinishedAt, j.ID)
	if err != nil {
		return fmt.Errorf("更新转码任务: %w", err)
	}
	return requireAffected(res, 1)
}

// ClaimNextTranscodeJob 领取最早的一条排队任务并标记为 running。
func (s *Store) ClaimNextTranscodeJob(ctx context.Context) (TranscodeJob, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TranscodeJob{}, false, err
	}
	defer tx.Rollback()
	j, err := scanTranscodeJob(tx.QueryRowContext(ctx,
		`SELECT `+transcodeJobColumns+` FROM transcode_jobs WHERE status='queued'
		 ORDER BY created_at, id LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return TranscodeJob{}, false, nil
	}
	if err != nil {
		return TranscodeJob{}, false, err
	}
	now := time.Now().Format(TimeLayout)
	res, err := tx.ExecContext(ctx, `UPDATE transcode_jobs SET status='running', started_at=?, progress=0
		WHERE id=? AND status='queued'`, now, j.ID)
	if err != nil {
		return TranscodeJob{}, false, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return TranscodeJob{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return TranscodeJob{}, false, err
	}
	j.Status = "running"
	j.StartedAt = &now
	return j, true, nil
}

// ActiveTranscodeJobForAsset 判断一个资产是否已有排队或执行中的任务。
func (s *Store) ActiveTranscodeJobForAsset(ctx context.Context, hash string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM transcode_jobs
		WHERE asset_hash=? AND status IN ('queued','running','verifying','committing')`, hash).Scan(&n)
	return n > 0, err
}

// InterruptTranscodeJobs 把上次进程留下的运行中任务标记为中断。排队任务保留，
// 由启动后的 worker 重新领取；真正运行过的临时产物不能当作资产。
func (s *Store) InterruptTranscodeJobs(ctx context.Context) error {
	now := time.Now().Format(TimeLayout)
	_, err := s.db.ExecContext(ctx, `
		UPDATE transcode_jobs SET status='interrupted', error='服务关闭或进程中断，任务未提交',
			finished_at=? WHERE status IN ('running','verifying')`, now)
	return err
}

// FileOperation 是文件已开始改动但数据库步骤未完成的恢复依据。
type FileOperation struct {
	ID         string
	Kind       string
	State      string
	Hash       string
	SourcePath string
	TargetPath string
	Payload    string
	CreatedAt  string
	UpdatedAt  string
}

func (s *Store) PutFileOperation(ctx context.Context, op FileOperation) error {
	now := time.Now().Format(TimeLayout)
	if op.CreatedAt == "" {
		op.CreatedAt = now
	}
	if op.UpdatedAt == "" {
		op.UpdatedAt = now
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO file_operations(id,kind,state,hash,source_path,target_path,payload,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET state=excluded.state, hash=excluded.hash,
			source_path=excluded.source_path, target_path=excluded.target_path,
			payload=excluded.payload, updated_at=excluded.updated_at`,
		op.ID, op.Kind, op.State, op.Hash, op.SourcePath, op.TargetPath, op.Payload, op.CreatedAt, op.UpdatedAt)
	return err
}

func (s *Store) DeleteFileOperation(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM file_operations WHERE id=?`, id)
	return err
}

func (s *Store) ListFileOperations(ctx context.Context) ([]FileOperation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,state,hash,source_path,target_path,payload,created_at,updated_at
		FROM file_operations ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileOperation
	for rows.Next() {
		var op FileOperation
		if err := rows.Scan(&op.ID, &op.Kind, &op.State, &op.Hash, &op.SourcePath, &op.TargetPath,
			&op.Payload, &op.CreatedAt, &op.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *Store) PutFileOperationPayload(op FileOperation, payload any) (FileOperation, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return op, err
	}
	op.Payload = string(data)
	return op, nil
}
