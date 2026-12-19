package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestOpenMigrates 验证 schema 迁移可重复执行，且内置时间规则已写入。
func TestOpenMigrates(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "library.sqlite")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })

	version, err := s.SchemaVersion()
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != 6 {
		t.Fatalf("user_version = %d, want 6", version)
	}

	var tables int
	if err := s.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN
		 ('assets','tags','asset_tags','albums','album_items','time_parse_rules',
		  'import_batches','import_items','app_settings','operations','asset_signatures',
		  'phone_devices','phone_media','import_album_groups')`,
	).Scan(&tables); err != nil {
		t.Fatalf("统计表数量: %v", err)
	}
	if tables != 14 {
		t.Fatalf("表数量 = %d, want 14", tables)
	}

	var rules int
	if err := s.DB().QueryRow(`SELECT count(*) FROM time_parse_rules WHERE builtin = 1`).Scan(&rules); err != nil {
		t.Fatalf("统计内置规则: %v", err)
	}
	if rules == 0 {
		t.Fatal("内置时间解析规则未写入")
	}

	var journalMode string
	if err := s.DB().QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("读取 journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var favoriteIndex int
	if err := s.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_albums_favorite_visited'`,
	).Scan(&favoriteIndex); err != nil {
		t.Fatalf("读取收藏索引: %v", err)
	}
	if favoriteIndex != 1 {
		t.Fatal("缺少 idx_albums_favorite_visited 索引")
	}
	var statsIndex int
	if err := s.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_assets_hash_status_name'`,
	).Scan(&statsIndex); err != nil {
		t.Fatalf("读取相册统计索引: %v", err)
	}
	if statsIndex != 1 {
		t.Fatal("缺少 idx_assets_hash_status_name 索引")
	}
	var compactStatsIndex int
	if err := s.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_assets_hash_status'`,
	).Scan(&compactStatsIndex); err != nil {
		t.Fatalf("读取相册计数索引: %v", err)
	}
	if compactStatsIndex != 1 {
		t.Fatal("缺少 idx_assets_hash_status 索引")
	}
}

// TestOpenConfiguresCacheSizeOnEveryConnection 验证 cache_size 通过 DSN 对池中每个连接生效。
func TestOpenConfiguresCacheSizeOnEveryConnection(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	conns := make([]*sql.Conn, 0, 4)
	defer func() {
		for _, conn := range conns {
			_ = conn.Close()
		}
	}()
	for i := 0; i < 4; i++ {
		conn, err := s.DB().Conn(ctx)
		if err != nil {
			t.Fatalf("获取连接 %d: %v", i, err)
		}
		conns = append(conns, conn)
		var cacheSize int
		if err := conn.QueryRowContext(ctx, `PRAGMA cache_size`).Scan(&cacheSize); err != nil {
			t.Fatalf("读取连接 %d 的 cache_size: %v", i, err)
		}
		if cacheSize != -51200 {
			t.Fatalf("连接 %d 的 cache_size = %d, want -51200（每连接 50 MiB）", i, cacheSize)
		}
	}
}

func TestOpenMaintenanceIsReadOnlyAndReportsLatestSchema(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "library.sqlite")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	readOnly, err := OpenMaintenance(dbPath, true)
	if err != nil {
		t.Fatalf("OpenMaintenance: %v", err)
	}
	defer readOnly.Close()
	version, err := readOnly.SchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	if version != LatestSchemaVersion() {
		t.Fatalf("schema version = %d, latest = %d", version, LatestSchemaVersion())
	}
	if _, err := readOnly.DB().Exec(`DELETE FROM app_settings`); err == nil {
		t.Fatal("read-only maintenance connection should reject writes")
	}
}

// TestOpenIsIdempotent 验证对已存在的库重复 Open 不会重复执行迁移。
func TestOpenIsIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "library.sqlite")

	first, err := Open(dbPath)
	if err != nil {
		t.Fatalf("首次 Open: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭: %v", err)
	}

	second, err := Open(dbPath)
	if err != nil {
		t.Fatalf("二次 Open: %v", err)
	}
	defer second.Close()

	var rules int
	if err := second.DB().QueryRow(`SELECT count(*) FROM time_parse_rules WHERE builtin = 1`).Scan(&rules); err != nil {
		t.Fatalf("统计内置规则: %v", err)
	}
	if rules != 2 {
		t.Fatalf("内置规则数量 = %d, want 2（迁移被重复执行？）", rules)
	}
}

// TestMigrateFromV1ToV2 验证已有 v1 库升级时会补上指纹表与表达式索引。
func TestMigrateFromV1ToV2(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "library.sqlite")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// 模拟 001 时代的库：删除 002、003 引入的对象并回退版本号。
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS idx_assets_effective_time`,
		`DROP INDEX IF EXISTS idx_assets_hash_status`,
		`DROP INDEX IF EXISTS idx_assets_hash_status_name`,
		`DROP INDEX IF EXISTS idx_asset_signatures_algorithm`,
		`DROP TABLE IF EXISTS asset_signatures`,
		`DROP TABLE IF EXISTS phone_media`,
		`DROP TABLE IF EXISTS phone_devices`,
		`DROP TABLE IF EXISTS import_album_groups`,
		`DROP INDEX IF EXISTS idx_albums_created_id`,
		`DROP INDEX IF EXISTS idx_albums_favorite`,
		`DROP INDEX IF EXISTS idx_albums_favorite_visited`,
		`ALTER TABLE albums DROP COLUMN favorite`,
		`ALTER TABLE albums DROP COLUMN visit_count`,
		`ALTER TABLE albums DROP COLUMN last_visited_at`,
		`ALTER TABLE import_batches DROP COLUMN mode`,
		`ALTER TABLE import_batches DROP COLUMN device_id`,
		`ALTER TABLE import_batches DROP COLUMN source`,
		`PRAGMA user_version = 1`,
	} {
		if _, err := s.DB().Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(dbPath)
	if err != nil {
		t.Fatalf("升级 Open: %v", err)
	}
	defer upgraded.Close()

	version, err := upgraded.SchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	if version != 6 {
		t.Fatalf("升级后 user_version = %d, want 6", version)
	}
	var table int
	if err := upgraded.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'asset_signatures'`).Scan(&table); err != nil {
		t.Fatal(err)
	}
	if table != 1 {
		t.Fatal("升级后缺少 asset_signatures 表")
	}
	var index int
	if err := upgraded.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_assets_effective_time'`).Scan(&index); err != nil {
		t.Fatal(err)
	}
	if index != 1 {
		t.Fatal("升级后缺少 idx_assets_effective_time 索引")
	}
}

// TestMigrateFromV2ToV3 验证 v2 库升级时会补上手机设备表与批次来源列，且旧批次为 local。
func TestMigrateFromV2ToV3(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "library.sqlite")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := s.DB().Exec(
		`INSERT INTO import_batches (source_path, started_at, status) VALUES ('/tmp/old', '2026-01-01T00:00:00+08:00', 'done')`,
	); err != nil {
		t.Fatalf("插入旧批次: %v", err)
	}
	for _, stmt := range []string{
		`DROP TABLE IF EXISTS phone_media`,
		`DROP TABLE IF EXISTS phone_devices`,
		`DROP TABLE IF EXISTS import_album_groups`,
		`DROP INDEX IF EXISTS idx_assets_hash_status`,
		`DROP INDEX IF EXISTS idx_assets_hash_status_name`,
		`DROP INDEX IF EXISTS idx_albums_created_id`,
		`DROP INDEX IF EXISTS idx_albums_favorite`,
		`DROP INDEX IF EXISTS idx_albums_favorite_visited`,
		`ALTER TABLE albums DROP COLUMN favorite`,
		`ALTER TABLE albums DROP COLUMN visit_count`,
		`ALTER TABLE albums DROP COLUMN last_visited_at`,
		`ALTER TABLE import_batches DROP COLUMN mode`,
		`ALTER TABLE import_batches DROP COLUMN device_id`,
		`ALTER TABLE import_batches DROP COLUMN source`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := s.DB().Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(dbPath)
	if err != nil {
		t.Fatalf("升级 Open: %v", err)
	}
	defer upgraded.Close()

	if v, err := upgraded.SchemaVersion(); err != nil || v != 6 {
		t.Fatalf("升级后 user_version = %d, %v", v, err)
	}
	var tables int
	if err := upgraded.DB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('phone_devices','phone_media')`,
	).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 2 {
		t.Fatalf("手机相关表数量 = %d, want 2", tables)
	}
	var source string
	if err := upgraded.DB().QueryRow(
		`SELECT source FROM import_batches WHERE source_path = '/tmp/old'`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != "local" {
		t.Fatalf("旧批次 source = %q, want local", source)
	}
}
