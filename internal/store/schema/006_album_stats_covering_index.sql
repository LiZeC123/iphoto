-- 批量补齐相册卡片：计数和自动封面都从 hash 精确查找资产并只接受 ready，
-- 用覆盖索引避免每个相册成员都回表读取 assets。
CREATE INDEX IF NOT EXISTS idx_assets_hash_status
	ON assets(hash, status);

-- 自动封面还需要按 original_name 排序；把它一并放进索引，避免排序前回表。
CREATE INDEX IF NOT EXISTS idx_assets_hash_status_name
	ON assets(hash, status, original_name COLLATE NOCASE);
