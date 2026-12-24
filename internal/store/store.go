// Package store 负责 SQLite 连接、PRAGMA 设置与 schema 迁移（docs/01-requirements.md 第 4 章）。
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动，无需 CGO
)

//go:embed schema/*.sql
var schemaFS embed.FS

// sqliteCacheSizeKiB 是每个 SQLite 连接的页缓存上限。
// cache_size 为每连接生效，DSN 中的 _pragma 保证连接池后来新建的连接也使用同一配置。
const sqliteCacheSizeKiB = 50 * 1024

// Store 包装 *sql.DB，后续仓储方法都挂在它上面。
type Store struct {
	db *sql.DB
}

// Open 打开数据库，设置 PRAGMA 并执行未应用的迁移。
func Open(path string) (*Store, error) {
	dsn := dsnFor(path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开 sqlite: %w", err)
	}
	// WAL 下允许少量并发读；写入由调用方串行化。
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接 sqlite: %w", err)
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// OpenMaintenance 打开一个已有数据库，但不自动执行迁移。
// 维护命令先检查 schema 版本，避免在用户不知情时改变数据库结构。
// readOnly=true 时使用 SQLite 只读连接，写操作会直接失败。
func OpenMaintenance(path string, readOnly bool) (*Store, error) {
	db, err := sql.Open("sqlite", dsnForMode(path, readOnly))
	if err != nil {
		return nil, fmt.Errorf("打开 sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接 sqlite: %w", err)
	}
	return &Store{db: db}, nil
}

// DB 暴露底层连接，供仓储层与测试使用。
func (s *Store) DB() *sql.DB { return s.db }

// Close 关闭数据库连接。
func (s *Store) Close() error { return s.db.Close() }

// CheckpointWAL 把 WAL 中的已提交内容合入主数据库文件，并截断 WAL。
// 备份在服务停止后直接复制 library.sqlite 前调用它，避免漏掉尚未 checkpoint
// 的事务；这不是数据库导出，主文件仍是普通的 SQLite 数据库。
func (s *Store) CheckpointWAL(ctx context.Context) error {
	var busy, logFrames, checkpointed int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).
		Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("检查点 WAL: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("检查点 WAL 未完成：数据库仍有其他连接在使用")
	}
	return nil
}

// SchemaVersion 返回当前 PRAGMA user_version。
func (s *Store) SchemaVersion() (int, error) {
	var v int
	err := s.db.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
}

func (s *Store) migrate() error {
	current, err := s.SchemaVersion()
	if err != nil {
		return fmt.Errorf("读取 schema 版本: %w", err)
	}

	names, err := fs.Glob(schemaFS, "schema/*.sql")
	if err != nil {
		return fmt.Errorf("读取内置 schema: %w", err)
	}
	sort.Strings(names)

	for _, name := range names {
		version, err := versionOf(name)
		if err != nil {
			return err
		}
		if version <= current {
			continue
		}
		body, err := schemaFS.ReadFile(name)
		if err != nil {
			return fmt.Errorf("读取 %s: %w", name, err)
		}
		tx, err := s.db.Begin()
		if err != nil {
			return fmt.Errorf("开始迁移 %s: %w", name, err)
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("执行迁移 %s: %w", name, err)
		}
		// PRAGMA 不支持占位符，version 来自文件名，已校验为整数。
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			tx.Rollback()
			return fmt.Errorf("设置 schema 版本 %d: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("提交迁移 %s: %w", name, err)
		}
	}
	return nil
}

// LatestSchemaVersion 返回当前二进制内置的最新 schema 版本。
func LatestSchemaVersion() int {
	names, err := fs.Glob(schemaFS, "schema/*.sql")
	if err != nil || len(names) == 0 {
		return 0
	}
	sort.Strings(names)
	version, err := versionOf(names[len(names)-1])
	if err != nil {
		return 0
	}
	return version
}

// versionOf 从 001_init.sql 这类文件名解析版本号。
func versionOf(name string) (int, error) {
	base := filepath.Base(name)
	idx := strings.IndexByte(base, '_')
	if idx <= 0 {
		return 0, fmt.Errorf("迁移文件名需形如 001_init.sql: %s", name)
	}
	v, err := strconv.Atoi(base[:idx])
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("迁移文件名版本号非法: %s", name)
	}
	return v, nil
}

func dsnFor(path string) string {
	return dsnForMode(path, false)
}

func dsnForMode(path string, readOnly bool) string {
	slashed := filepath.ToSlash(path)
	// Windows C:/xxx → 补前缀 / → /C:/xxx
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}

	u := url.URL{
		Scheme: "file",
		Path:   slashed,
	}

	q := u.Query()
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "cache_size(-"+strconv.Itoa(sqliteCacheSizeKiB)+")")
	if readOnly {
		q.Set("mode", "ro")
	}
	u.RawQuery = q.Encode()
	return u.String()
}
