-- 我的收藏按“从未访问优先、其余最近访问时间从早到晚”分页。
-- last_visited_at 为 NULL 的相册在 ASC 排序下位于最前，id 用作稳定次序。
CREATE INDEX IF NOT EXISTS idx_albums_favorite_visited
	ON albums(last_visited_at, id) WHERE favorite = 1;
