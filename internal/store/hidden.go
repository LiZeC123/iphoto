package store

import (
	"context"
	"fmt"
)

// 隐藏图片（status='hidden'）的仓储方法。
//
// 隐藏只是 assets 表上的一个状态值：不搬文件、不改 rel_path，标签/相册/备注
// 全部保留。图库、时间线、标签计数、相册等现有查询都只认 status='ready'，
// 因此隐藏资产天然不会出现在普通浏览路径里（见 HIDDEN.md）。

// ListHiddenAssets 分页返回隐藏资产；搜索、标签、时间范围、排序与图库完全一致。
func (s *Store) ListHiddenAssets(ctx context.Context, f AssetFilter) (AssetPage, error) {
	f.Status = "hidden"
	return s.ListAssets(ctx, f)
}

// HideAsset 把 ready 资产置为 hidden。
// 只允许 ready → hidden；调用方应先读取资产并给出更友好的状态提示。
func (s *Store) HideAsset(ctx context.Context, hash string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE assets SET status = 'hidden', deleted_at = NULL WHERE hash = ? AND status = 'ready'`, hash)
	if err != nil {
		return fmt.Errorf("隐藏图片: %w", err)
	}
	return requireAffected(res, 1)
}

// UnhideAsset 把 hidden 资产恢复为 ready。
func (s *Store) UnhideAsset(ctx context.Context, hash string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE assets SET status = 'ready', deleted_at = NULL WHERE hash = ? AND status = 'hidden'`, hash)
	if err != nil {
		return fmt.Errorf("解除隐藏: %w", err)
	}
	return requireAffected(res, 1)
}
