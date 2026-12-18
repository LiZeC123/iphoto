-- 浏览优先：相册收藏、访问计数与按子目录导入相册。
ALTER TABLE albums ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0 CHECK (favorite IN (0, 1));
ALTER TABLE albums ADD COLUMN visit_count INTEGER NOT NULL DEFAULT 0 CHECK (visit_count >= 0);
ALTER TABLE albums ADD COLUMN last_visited_at TEXT;

CREATE INDEX IF NOT EXISTS idx_albums_created_id ON albums(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_albums_favorite ON albums(favorite) WHERE favorite = 1;

-- files：现有本地目录导入（递归扫描）；albums：根目录下每个直属子目录导入成一个相册。
ALTER TABLE import_batches ADD COLUMN mode TEXT NOT NULL DEFAULT 'files';

-- 目录相册导入的持久化分组。相册归集与组状态在同一事务中完成，
-- 所以中断后不会出现“已建相册但批次仍显示未完成”的模糊状态。
CREATE TABLE IF NOT EXISTS import_album_groups (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  batch_id    INTEGER NOT NULL REFERENCES import_batches(id) ON DELETE CASCADE,
  name        TEXT NOT NULL,
  source_path TEXT NOT NULL,
  status      TEXT NOT NULL DEFAULT 'pending'
              CHECK (status IN ('pending', 'running', 'done', 'failed', 'cancelled', 'interrupted')),
  album_id    INTEGER REFERENCES albums(id) ON DELETE SET NULL,
  error       TEXT,
  created_at  TEXT NOT NULL,
  finished_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_import_album_groups_batch ON import_album_groups(batch_id, id);
