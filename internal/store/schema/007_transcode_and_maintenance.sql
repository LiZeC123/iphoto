-- 视频技术信息：用于详情展示、码率推荐和故事板时长判断。
CREATE TABLE IF NOT EXISTS asset_video_metadata (
  hash            TEXT PRIMARY KEY REFERENCES assets(hash) ON DELETE CASCADE,
  duration_ms     INTEGER NOT NULL DEFAULT 0,
  video_codec     TEXT NOT NULL DEFAULT '',
  video_bit_rate  INTEGER NOT NULL DEFAULT 0,
  audio_bit_rate  INTEGER NOT NULL DEFAULT 0,
  width           INTEGER NOT NULL DEFAULT 0,
  height          INTEGER NOT NULL DEFAULT 0,
  probed_at       TEXT NOT NULL
);

-- 一次批量转码的展示分组；单项仍独立成功或失败。
CREATE TABLE IF NOT EXISTS transcode_batches (
  id         TEXT PRIMARY KEY,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS transcode_jobs (
  id              TEXT PRIMARY KEY,
  batch_id        TEXT NOT NULL REFERENCES transcode_batches(id) ON DELETE CASCADE,
  asset_hash      TEXT NOT NULL,
  codec           TEXT NOT NULL,
  encoder         TEXT NOT NULL,
  tier            TEXT NOT NULL,
  target_bit_rate INTEGER NOT NULL,
  estimated_bytes INTEGER NOT NULL DEFAULT 0,
  status          TEXT NOT NULL DEFAULT 'queued',
  progress        INTEGER NOT NULL DEFAULT 0,
  error           TEXT NOT NULL DEFAULT '',
  result_hash     TEXT NOT NULL DEFAULT '',
  temp_path       TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL,
  started_at      TEXT,
  finished_at     TEXT
);
CREATE INDEX IF NOT EXISTS idx_transcode_jobs_batch ON transcode_jobs(batch_id, created_at, id);
CREATE INDEX IF NOT EXISTS idx_transcode_jobs_asset ON transcode_jobs(asset_hash, created_at);
CREATE INDEX IF NOT EXISTS idx_transcode_jobs_status ON transcode_jobs(status);

-- 文件已改动、数据库尚未完成时的恢复依据。路径用绝对路径或 base 相对路径，
-- 由操作类型解释；该表不是界面操作历史。
CREATE TABLE IF NOT EXISTS file_operations (
  id          TEXT PRIMARY KEY,
  kind        TEXT NOT NULL,
  state       TEXT NOT NULL,
  hash        TEXT NOT NULL DEFAULT '',
  source_path TEXT NOT NULL DEFAULT '',
  target_path TEXT NOT NULL DEFAULT '',
  payload     TEXT NOT NULL DEFAULT '{}',
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_file_operations_state ON file_operations(state, updated_at);
