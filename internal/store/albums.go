package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrAlbumType 表示相册类型非法。
var ErrAlbumType = errors.New("相册类型必须为 manual 或 smart")

// Album 对应 albums 表，Count 为可见成员数。
type Album struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	Type          string  `json:"type"`
	Description   *string `json:"description"`
	RuleJSON      *string `json:"rule_json"`
	CoverHash     *string `json:"cover_hash"`
	CreatedAt     string  `json:"created_at"`
	Count         int     `json:"count"`
	Favorite      bool    `json:"favorite"`
	VisitCount    int64   `json:"visit_count"`
	LastVisitedAt *string `json:"last_visited_at"`
}

const albumColumns = `a.id, a.name, a.type, a.description, a.rule_json, a.cover_hash, a.created_at,
	a.favorite, a.visit_count, a.last_visited_at`

func scanAlbum(row rowScanner) (Album, error) {
	var (
		album          Album
		desc           sql.NullString
		rule           sql.NullString
		cover, visited sql.NullString
	)
	var favorite int
	if err := row.Scan(&album.ID, &album.Name, &album.Type, &desc, &rule, &cover, &album.CreatedAt,
		&favorite, &album.VisitCount, &visited); err != nil {
		return Album{}, err
	}
	album.Description = nullStringPtr(desc)
	album.RuleJSON = nullStringPtr(rule)
	album.CoverHash = nullStringPtr(cover)
	album.Favorite = favorite != 0
	album.LastVisitedAt = nullStringPtr(visited)
	return album, nil
}

// albumQueryer 由 *sql.DB 和 *sql.Tx 共同实现，便于让一组相册查询共享同一读快照。
type albumQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func albumWhere(q, typ string) ([]string, []any, error) {
	where := []string{"1 = 1"}
	args := make([]any, 0, 3)
	if q = strings.TrimSpace(q); q != "" {
		like := likePattern(q)
		where = append(where, `(a.name LIKE ? ESCAPE '\' OR COALESCE(a.description, '') LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	if typ != "" {
		if typ != "manual" && typ != "smart" {
			return nil, nil, ErrAlbumType
		}
		where = append(where, "a.type = ?")
		args = append(args, typ)
	}
	return where, args, nil
}

func queryAlbumHeaders(ctx context.Context, q albumQueryer, where []string, args []any,
	order string, limit int,
) ([]Album, error) {
	query := `SELECT ` + albumColumns + ` FROM albums a WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY ` + order
	queryArgs := append([]any(nil), args...)
	if limit > 0 {
		query += ` LIMIT ?`
		queryArgs = append(queryArgs, limit)
	}
	rows, err := q.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("查询相册: %w", err)
	}
	defer rows.Close()

	out := make([]Album, 0, 16)
	for rows.Next() {
		album, err := scanAlbum(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, album)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListAlbumHeaders 返回列表所需的基本字段，但不计算 Count 和自动封面。
// 只需要抽样或分页的调用方应先使用它，再只为最终返回的相册调用 FillAlbumStats。
func (s *Store) ListAlbumHeaders(ctx context.Context, q, typ string) ([]Album, error) {
	where, args, err := albumWhere(q, typ)
	if err != nil {
		return nil, err
	}
	return queryAlbumHeaders(ctx, s.db, where, args, "a.created_at DESC, a.id DESC", 0)
}

// ListAlbums 支持名称/描述搜索与类型过滤，并计算每个相册的图片数与自动封面。
// 基本信息、数量和封面在同一个读事务中完成。
func (s *Store) ListAlbums(ctx context.Context, q, typ string) ([]Album, error) {
	where, args, err := albumWhere(q, typ)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开始相册查询: %w", err)
	}
	defer tx.Rollback()

	albums, err := queryAlbumHeaders(ctx, tx, where, args, "a.created_at DESC, a.id DESC", 0)
	if err != nil {
		return nil, err
	}
	if err := fillAlbumStats(ctx, tx, albums); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交相册查询: %w", err)
	}
	return albums, nil
}

// AlbumListCursor 是“全部相册”按创建时间倒序分页的单向游标。
type AlbumListCursor struct {
	CreatedAt string
	ID        int64
}

// ListAlbumsPage 在名称/描述搜索和类型过滤之后，按 (created_at, id) 倒序取一页。
// total 是过滤条件下的全部相册数，不随后续游标递减；hasMore 表示游标之后
// 是否还有下一页。查询多取一条只用于判断 hasMore，统计与封面只会为实际
// 返回的至多 limit 个相册计算。
func (s *Store) ListAlbumsPage(
	ctx context.Context, q, typ string, after *AlbumListCursor, limit int,
) ([]Album, int, bool, error) {
	where, baseArgs, err := albumWhere(q, typ)
	if err != nil {
		return nil, 0, false, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, false, fmt.Errorf("开始相册分页查询: %w", err)
	}
	defer tx.Rollback()

	var total int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM albums a WHERE `+strings.Join(where, " AND "), baseArgs...).Scan(&total); err != nil {
		return nil, 0, false, fmt.Errorf("统计相册列表: %w", err)
	}

	pageWhere := append([]string(nil), where...)
	pageArgs := append([]any(nil), baseArgs...)
	if after != nil {
		pageWhere = append(pageWhere,
			`(a.created_at < ? OR (a.created_at = ? AND a.id < ?))`)
		pageArgs = append(pageArgs, after.CreatedAt, after.CreatedAt, after.ID)
	}
	albums, err := queryAlbumHeaders(ctx, tx, pageWhere, pageArgs,
		"a.created_at DESC, a.id DESC", limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	hasMore := len(albums) > limit
	if hasMore {
		albums = albums[:limit]
	}
	if err := fillAlbumStats(ctx, tx, albums); err != nil {
		return nil, 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, false, fmt.Errorf("提交相册分页查询: %w", err)
	}
	return albums, total, hasMore, nil
}

// FillAlbumStats 为一批已读取的相册补齐 Count 和缺失的自动封面。
// 普通相册使用与相册数无关的批量查询；智能相册仍需按规则计算，但会合并到少量批量 SQL。
func (s *Store) FillAlbumStats(ctx context.Context, albums []Album) error {
	if len(albums) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始相册统计: %w", err)
	}
	defer tx.Rollback()
	if err := fillAlbumStats(ctx, tx, albums); err != nil {
		return err
	}
	return tx.Commit()
}

// FavoriteAlbumCursor 是按最后访问时间排序的单向游标，“我的收藏”和
// “最新相册”共用这一排序。LastVisitedAt 为 nil 表示该项从未访问。
type FavoriteAlbumCursor struct {
	LastVisitedAt *string
	ID            int64
}

// lastVisitedAscending 生成按上次访问时间从早到晚的游标条件：从未访问
// （NULL）最前，相同时刻按 id 升序。排序与条件必须使用相同口径。
func lastVisitedAscending(after *FavoriteAlbumCursor) (string, []any) {
	if after == nil {
		return "1 = 1", nil
	}
	if after.LastVisitedAt == nil {
		return `((a.last_visited_at IS NULL AND a.id > ?) OR a.last_visited_at IS NOT NULL)`,
			[]any{after.ID}
	}
	return `(a.last_visited_at IS NOT NULL AND (a.last_visited_at > ? OR (a.last_visited_at = ? AND a.id > ?)))`,
		[]any{*after.LastVisitedAt, *after.LastVisitedAt, after.ID}
}

// ListFavoriteAlbumHeaders 只返回已收藏相册，按最后访问时间从早到晚排序；
// 从未访问的最前。返回值中 total 是游标之后剩余（含本页）的收藏相册数，
// 不计算数量和封面。
func (s *Store) ListFavoriteAlbumHeaders(ctx context.Context, after *FavoriteAlbumCursor, limit int) ([]Album, int, error) {
	cursorWhere, cursorArgs := lastVisitedAscending(after)
	where := []string{"a.favorite = 1", cursorWhere}
	return s.listAlbumHeadersPage(ctx, where, cursorArgs, "a.last_visited_at ASC, a.id ASC", limit)
}

// ListLeastVisitedAlbumHeaders 返回“最新相册”模式的一页：按最后访问时间从
// 早到晚排序，最久没有访问过的在最前，从未访问的视为比任何已访问时间更早
// （SQLite ASC 将 NULL 放在最前），相同时刻按 id 升序。total 是游标之后剩余
// （含本页）的相册数；不计算数量和封面。
func (s *Store) ListLeastVisitedAlbumHeaders(ctx context.Context, after *FavoriteAlbumCursor, limit int) ([]Album, int, error) {
	cursorWhere, cursorArgs := lastVisitedAscending(after)
	return s.listAlbumHeadersPage(ctx, []string{cursorWhere}, cursorArgs,
		"a.last_visited_at ASC, a.id ASC", limit)
}

func (s *Store) listAlbumHeadersPage(
	ctx context.Context, where []string, args []any, order string, limit int,
) ([]Album, int, error) {
	clause := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM albums a WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计相册列表: %w", err)
	}
	albums, err := queryAlbumHeaders(ctx, s.db, where, args, order, limit)
	if err != nil {
		return nil, 0, err
	}
	return albums, total, nil
}

const albumStatsChunkSize = 400

const (
	manualAlbumCountsSQL = `
		SELECT ai.album_id, count(*)
		FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
		WHERE ai.album_id IN (%s) AND a.status = 'ready'
		GROUP BY ai.album_id`

	manualAlbumCoversSQL = `
		SELECT al.id AS album_id, (
			SELECT a.hash
			FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = al.id AND a.status = 'ready'
			ORDER BY a.original_name COLLATE NOCASE ASC, a.hash ASC
			LIMIT 1
		) AS cover_hash
		FROM albums al
		WHERE al.id IN (%s)`
)

// CROSS JOIN 固定从 album_items 的 (album_id, hash) 主键开始查找。
// 普通 JOIN 在这两个带 IN 的批量查询中可能被 SQLite 优化成先扫描 status='ready'
// 的全部 assets，再为每张图探测相册；数据量大时会让一次查询从毫秒退化到十几秒。
// 封面查询保留每相册 LIMIT 1，避免窗口函数为所有成员统一排序的额外开销。

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func fillAlbumStats(ctx context.Context, q albumQueryer, albums []Album) error {
	if len(albums) == 0 {
		return nil
	}
	indexByID := make(map[int64]int, len(albums))
	for i := range albums {
		indexByID[albums[i].ID] = i
	}

	manualIDs := make([]int64, 0, len(albums))
	manualCoverIDs := make([]int64, 0, len(albums))
	for _, album := range albums {
		if album.Type != "manual" {
			continue
		}
		manualIDs = append(manualIDs, album.ID)
		if album.CoverHash == nil {
			manualCoverIDs = append(manualCoverIDs, album.ID)
		}
	}
	if err := fillManualAlbumCounts(ctx, q, manualIDs, albums, indexByID); err != nil {
		return err
	}
	if err := fillManualAlbumCovers(ctx, q, manualCoverIDs, albums, indexByID); err != nil {
		return err
	}
	return fillSmartAlbumStats(ctx, q, albums, indexByID)
}

func fillManualAlbumCounts(
	ctx context.Context, q albumQueryer, ids []int64, albums []Album, indexByID map[int64]int,
) error {
	counts := make(map[int64]int, len(ids))
	for start := 0; start < len(ids); start += albumStatsChunkSize {
		end := start + albumStatsChunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := q.QueryContext(ctx,
			fmt.Sprintf(manualAlbumCountsSQL, placeholders(len(chunk))), args...)
		if err != nil {
			return fmt.Errorf("批量统计普通相册: %w", err)
		}
		for rows.Next() {
			var id int64
			var count int
			if err := rows.Scan(&id, &count); err != nil {
				rows.Close()
				return err
			}
			counts[id] = count
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	for _, id := range ids {
		albums[indexByID[id]].Count = counts[id]
	}
	return nil
}

func fillManualAlbumCovers(
	ctx context.Context, q albumQueryer, ids []int64, albums []Album, indexByID map[int64]int,
) error {
	for start := 0; start < len(ids); start += albumStatsChunkSize {
		end := start + albumStatsChunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := q.QueryContext(ctx,
			fmt.Sprintf(manualAlbumCoversSQL, placeholders(len(chunk))), args...)
		if err != nil {
			return fmt.Errorf("批量查询普通相册封面: %w", err)
		}
		for rows.Next() {
			var id int64
			var hash sql.NullString
			if err := rows.Scan(&id, &hash); err != nil {
				rows.Close()
				return err
			}
			idx, ok := indexByID[id]
			// 显式封面优先；只有自动封面缺失时才补齐。
			if ok && hash.Valid && albums[idx].CoverHash == nil {
				v := hash.String
				albums[idx].CoverHash = &v
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type smartAlbumStat struct {
	id        int64
	clause    string
	args      []any
	needCover bool
}

func fillSmartAlbumStats(ctx context.Context, q albumQueryer, albums []Album, indexByID map[int64]int) error {
	targets := make([]smartAlbumStat, 0)
	for i := range albums {
		if albums[i].Type != "smart" || albums[i].RuleJSON == nil {
			continue
		}
		root, err := parseSmartRule(*albums[i].RuleJSON)
		if err != nil {
			return err
		}
		clause, args, err := buildSmartWhere(root)
		if err != nil {
			return err
		}
		targets = append(targets, smartAlbumStat{
			id:        albums[i].ID,
			clause:    clause,
			args:      args,
			needCover: albums[i].CoverHash == nil,
		})
	}
	if len(targets) == 0 {
		return nil
	}

	const maxArgsPerQuery = 500
	var (
		sqlText  strings.Builder
		args     []any
		branches int
	)
	flush := func() error {
		if branches == 0 {
			return nil
		}
		rows, err := q.QueryContext(ctx, sqlText.String(), args...)
		if err != nil {
			return fmt.Errorf("批量统计智能相册: %w", err)
		}
		for rows.Next() {
			var id int64
			var count int
			var cover sql.NullString
			if err := rows.Scan(&id, &count, &cover); err != nil {
				rows.Close()
				return err
			}
			idx, ok := indexByID[id]
			if !ok {
				continue
			}
			albums[idx].Count = count
			if cover.Valid && albums[idx].CoverHash == nil {
				v := cover.String
				albums[idx].CoverHash = &v
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		sqlText.Reset()
		args = nil
		branches = 0
		return nil
	}

	for _, target := range targets {
		branch := `SELECT ? AS album_id, (SELECT count(*) FROM assets a
			WHERE a.status = 'ready' AND ` + target.clause + `) AS count`
		branchArgs := []any{target.id}
		branchArgs = append(branchArgs, target.args...)
		if target.needCover {
			branch += `, (SELECT a.hash FROM assets a
				WHERE a.status = 'ready' AND ` + target.clause + `
				ORDER BY ` + assetSorts["taken_at_desc"] + ` LIMIT 1) AS cover_hash`
			branchArgs = append(branchArgs, target.args...)
		} else {
			branch += `, NULL AS cover_hash`
		}
		if branches > 0 && len(args)+len(branchArgs) > maxArgsPerQuery {
			if err := flush(); err != nil {
				return err
			}
		}
		if branches > 0 {
			sqlText.WriteString(" UNION ALL ")
		}
		sqlText.WriteString(branch)
		args = append(args, branchArgs...)
		branches++
	}
	return flush()
}

// GetAlbum 读取单个相册并补齐计数。
func (s *Store) GetAlbum(ctx context.Context, id int64) (Album, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+albumColumns+` FROM albums a WHERE a.id = ?`, id)
	album, err := scanAlbum(row)
	if err != nil {
		return Album{}, err
	}
	album.Count, err = s.albumCount(ctx, album)
	if err != nil {
		return Album{}, err
	}
	if album.CoverHash == nil {
		cover, err := s.albumCover(ctx, album)
		if err != nil {
			return Album{}, err
		}
		album.CoverHash = cover
	}
	return album, nil
}

type albumQueryMeta struct {
	Type     string
	RuleJSON *string
}

// albumQueryMeta 只读取相册分页/月份聚合需要的类型和规则，
// 不计算数量和封面，避免列表请求先做一轮无用的完整卡片统计。
func (s *Store) albumQueryMeta(ctx context.Context, id int64) (albumQueryMeta, error) {
	var (
		meta albumQueryMeta
		rule sql.NullString
	)
	if err := s.db.QueryRowContext(ctx,
		`SELECT type, rule_json FROM albums WHERE id = ?`, id).Scan(&meta.Type, &rule); err != nil {
		return albumQueryMeta{}, err
	}
	meta.RuleJSON = nullStringPtr(rule)
	return meta, nil
}

// CreateAlbum 创建普通或智能相册；智能相册必须提供合法规则。
func (s *Store) CreateAlbum(ctx context.Context, name, typ string, description, ruleJSON *string) (Album, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Album{}, fmt.Errorf("相册名不能为空")
	}
	if utf8.RuneCountInString(name) > 100 {
		return Album{}, fmt.Errorf("相册名最多 100 个字符")
	}
	if typ != "manual" && typ != "smart" {
		return Album{}, ErrAlbumType
	}
	if typ == "smart" {
		if ruleJSON == nil || strings.TrimSpace(*ruleJSON) == "" {
			return Album{}, fmt.Errorf("智能相册需要 rule_json")
		}
		if err := ValidateSmartRule(*ruleJSON); err != nil {
			return Album{}, err
		}
	}
	now := nowString()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO albums (name, type, description, rule_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, typ, description, ruleJSON, now)
	if err != nil {
		return Album{}, fmt.Errorf("创建相册: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Album{}, err
	}
	return s.GetAlbum(ctx, id)
}

// UpdateAlbum 更新名称/描述/规则，nil 表示不修改。
func (s *Store) UpdateAlbum(ctx context.Context, id int64, name, description, ruleJSON *string) (Album, error) {
	meta, err := s.albumQueryMeta(ctx, id)
	if err != nil {
		return Album{}, err
	}
	sets := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed == "" {
			return Album{}, fmt.Errorf("相册名不能为空")
		}
		if utf8.RuneCountInString(trimmed) > 100 {
			return Album{}, fmt.Errorf("相册名最多 100 个字符")
		}
		sets = append(sets, "name = ?")
		args = append(args, trimmed)
	}
	if description != nil {
		sets = append(sets, "description = ?")
		args = append(args, emptyToNil(*description))
	}
	if ruleJSON != nil {
		if meta.Type != "smart" {
			return Album{}, fmt.Errorf("普通相册不支持 rule_json")
		}
		if err := ValidateSmartRule(*ruleJSON); err != nil {
			return Album{}, err
		}
		sets = append(sets, "rule_json = ?")
		args = append(args, *ruleJSON)
	}
	if len(sets) == 0 {
		return s.GetAlbum(ctx, id)
	}
	args = append(args, id)
	if _, err := s.db.ExecContext(ctx, `UPDATE albums SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
		return Album{}, fmt.Errorf("更新相册: %w", err)
	}
	return s.GetAlbum(ctx, id)
}

// DeleteAlbum 删除相册（成员关系级联删除）。
func (s *Store) DeleteAlbum(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM albums WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("删除相册: %w", err)
	}
	return requireAffected(res, 1)
}

// AddAlbumItems 向普通相册加入图片，已存在的自动忽略。
func (s *Store) AddAlbumItems(ctx context.Context, albumID int64, hashes []string) (int, error) {
	meta, err := s.albumQueryMeta(ctx, albumID)
	if err != nil {
		return 0, err
	}
	if meta.Type != "manual" {
		return 0, fmt.Errorf("智能相册成员由规则动态决定，不能手动添加")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := nowString()
	added := 0
	for _, hash := range hashes {
		res, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO album_items (album_id, hash, position, added_at) VALUES (?, ?, 0, ?)`,
			albumID, hash, now)
		if err != nil {
			return added, fmt.Errorf("加入相册: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			added++
		}
	}
	if err := tx.Commit(); err != nil {
		return added, err
	}
	return added, nil
}

// RemoveAlbumItems 从普通相册移除图片。
func (s *Store) RemoveAlbumItems(ctx context.Context, albumID int64, hashes []string) (int, error) {
	removed := 0
	for _, hash := range hashes {
		res, err := s.db.ExecContext(ctx,
			`DELETE FROM album_items WHERE album_id = ? AND hash = ?`, albumID, hash)
		if err != nil {
			return removed, fmt.Errorf("移出相册: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			removed++
		}
	}
	return removed, nil
}

// ListAlbumItems 分页返回普通相册成员，可按有效拍摄时间过滤。
func (s *Store) ListAlbumItems(ctx context.Context, albumID int64, from, to string, page, pageSize int) (AssetPage, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 100
	}
	if pageSize > 500 {
		pageSize = 500
	}

	where := []string{"ai.album_id = ?", "a.status = 'ready'"}
	args := []any{albumID}
	where, args = appendTimeRange(where, args, from, to)
	clause := strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
		WHERE `+clause, args...).Scan(&total); err != nil {
		return AssetPage{}, fmt.Errorf("统计相册成员: %w", err)
	}

	listArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.db.QueryContext(ctx, `SELECT `+assetColumns+`
		FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
		WHERE `+clause+`
		ORDER BY a.original_name COLLATE NOCASE ASC, a.hash ASC
		LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		return AssetPage{}, fmt.Errorf("查询相册成员: %w", err)
	}
	defer rows.Close()

	items := make([]Asset, 0, pageSize)
	for rows.Next() {
		asset, err := scanAsset(rows)
		if err != nil {
			return AssetPage{}, err
		}
		items = append(items, asset)
	}
	return AssetPage{Items: items, Total: total, Page: page, PageSize: pageSize}, rows.Err()
}

// AlbumMonths 聚合相册内图片的年月及计数，用于相册详情的时间筛选。
func (s *Store) AlbumMonths(ctx context.Context, albumID int64) ([]MonthCount, error) {
	meta, err := s.albumQueryMeta(ctx, albumID)
	if err != nil {
		return nil, err
	}

	monthExpr := `substr(COALESCE(a.taken_at_override, a.taken_at), 1, 7)`
	monthFilter := `COALESCE(a.taken_at_override, a.taken_at) IS NOT NULL
		AND length(COALESCE(a.taken_at_override, a.taken_at)) >= 7`

	var rows *sql.Rows
	if meta.Type == "smart" {
		if meta.RuleJSON == nil {
			return []MonthCount{}, nil
		}
		root, err := parseSmartRule(*meta.RuleJSON)
		if err != nil {
			return nil, err
		}
		clause, args, err := buildSmartWhere(root)
		if err != nil {
			return nil, err
		}
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+monthExpr+` AS month, count(*)
			FROM assets a
			WHERE a.status = 'ready' AND `+clause+` AND `+monthFilter+`
			GROUP BY month ORDER BY month DESC`, args...)
		if err != nil {
			return nil, fmt.Errorf("聚合相册月份: %w", err)
		}
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+monthExpr+` AS month, count(*)
			FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = ? AND a.status = 'ready' AND `+monthFilter+`
			GROUP BY month ORDER BY month DESC`, albumID)
		if err != nil {
			return nil, fmt.Errorf("聚合相册月份: %w", err)
		}
	}
	defer rows.Close()

	out := make([]MonthCount, 0, 24)
	for rows.Next() {
		var m MonthCount
		if err := rows.Scan(&m.Month, &m.Count); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// appendTimeRange 把 from/to 转成闭区间条件。
func appendTimeRange(where []string, args []any, from, to string) ([]string, []any) {
	if start, ok := rangeStart(from); ok {
		where = append(where, effectiveTimeExpr+" >= ?")
		args = append(args, start)
	}
	if end, ok := rangeEnd(to); ok {
		where = append(where, effectiveTimeExpr+" <= ?")
		args = append(args, end)
	}
	return where, args
}

// albumCover 返回相册封面：优先 cover_hash，否则取第一个可见成员。
func (s *Store) albumCover(ctx context.Context, album Album) (*string, error) {
	if album.CoverHash != nil {
		return album.CoverHash, nil
	}
	if album.Type == "manual" {
		var hash string
		err := s.db.QueryRowContext(ctx, `
			SELECT ai.hash FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
			WHERE ai.album_id = ? AND a.status = 'ready'
			ORDER BY a.original_name COLLATE NOCASE ASC, a.hash ASC LIMIT 1`, album.ID).Scan(&hash)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &hash, nil
	}
	if album.RuleJSON == nil {
		return nil, nil
	}
	page, err := s.SmartAlbumPage(ctx, *album.RuleJSON, "", "", 1, 1)
	if err != nil {
		return nil, err
	}
	if len(page.Items) == 0 {
		return nil, nil
	}
	hash := page.Items[0].Hash
	return &hash, nil
}

func (s *Store) albumCount(ctx context.Context, album Album) (int, error) {
	if album.Type == "smart" {
		if album.RuleJSON == nil {
			return 0, nil
		}
		return s.smartAlbumCount(ctx, *album.RuleJSON)
	}
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM album_items ai CROSS JOIN assets a ON a.hash = ai.hash
		WHERE ai.album_id = ? AND a.status = 'ready'`, album.ID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("统计相册: %w", err)
	}
	return count, nil
}

// AlbumPage 读取相册内容：普通相册读成员表，智能相册按规则动态查询。
// from/to 为可选的 YYYY 或 YYYY-MM 时间筛选。
func (s *Store) AlbumPage(ctx context.Context, albumID int64, from, to string, page, pageSize int) (AssetPage, error) {
	meta, err := s.albumQueryMeta(ctx, albumID)
	if err != nil {
		return AssetPage{}, err
	}
	if meta.Type == "smart" {
		if meta.RuleJSON == nil {
			return AssetPage{Items: []Asset{}, Total: 0, Page: page, PageSize: pageSize}, nil
		}
		return s.SmartAlbumPage(ctx, *meta.RuleJSON, from, to, page, pageSize)
	}
	return s.ListAlbumItems(ctx, albumID, from, to, page, pageSize)
}

func nowString() string {
	return time.Now().Format(TimeLayout)
}
