package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/rand"
	"net/http"
	"time"

	"iphoto/internal/browse"
	"iphoto/internal/store"
)

type browseCursor struct {
	CreatedAt string `json:"created_at"`
	ID        int64  `json:"id"`
}

type favoriteBrowseCursor struct {
	LastVisitedAt *string `json:"last_visited_at"`
	ID            int64   `json:"id"`
}

type browseAlbumPage struct {
	Items      []store.Album `json:"items"`
	Total      int           `json:"total"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// browseImages 返回随机抽取的至多 40 张普通浏览可见图片。
// 这是只读查询：不更新访问、收藏或导入数据。
func (h *handler) browseImages(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r.URL.Query().Get("limit"), 40, 1, 40)
	if err != nil {
		h.fail(w, http.StatusBadRequest, "limit 需为 1–40")
		return
	}
	items, err := h.opts.Store.ListRandomReadyImages(r.Context(), limit)
	if err != nil {
		h.fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []store.Asset{}
	}
	h.ok(w, map[string]any{"items": items})
}

func encodeBrowseCursor(album store.Album) string {
	raw, _ := json.Marshal(browseCursor{CreatedAt: album.CreatedAt, ID: album.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeBrowseCursor(raw string) (browseCursor, error) {
	var cursor browseCursor
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return cursor, err
	}
	if err := json.Unmarshal(data, &cursor); err != nil {
		return cursor, err
	}
	if cursor.CreatedAt == "" || cursor.ID <= 0 {
		return cursor, errors.New("游标为空")
	}
	return cursor, nil
}

func encodeFavoriteBrowseCursor(album store.Album) string {
	var visited *string
	if album.LastVisitedAt != nil {
		v := *album.LastVisitedAt
		visited = &v
	}
	raw, _ := json.Marshal(favoriteBrowseCursor{LastVisitedAt: visited, ID: album.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeFavoriteBrowseCursor(raw string) (favoriteBrowseCursor, error) {
	var cursor favoriteBrowseCursor
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return cursor, err
	}
	if err := json.Unmarshal(data, &cursor); err != nil {
		return cursor, err
	}
	if cursor.ID <= 0 {
		return cursor, errors.New("游标为空")
	}
	if cursor.LastVisitedAt != nil && *cursor.LastVisitedAt == "" {
		return cursor, errors.New("游标访问时间非法")
	}
	return cursor, nil
}

// browseAlbums 返回已收藏、随机、推荐或按创建时间逆序的相册队列。
// 这是只读查询：不更新访问次数，也不会因为“返回在列表中”而算访问。
func (h *handler) browseAlbums(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mode := q.Get("mode")
	if mode == "" {
		mode = "recommended"
	}
	limit, err := intParam(q.Get("limit"), 20, 1, 40)
	if err != nil {
		h.fail(w, http.StatusBadRequest, "limit 非法")
		return
	}

	switch mode {
	case "random", "recommended":
		// 抽样算法需要全部候选和访问权重，但不依赖图片数量与封面。
		albums, err := h.opts.Store.ListAlbumHeaders(r.Context(), "", "")
		if err != nil {
			h.fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		rng := rand.New(rand.NewSource(time.Now().UnixNano()))
		k := limit
		if k > len(albums) {
			k = len(albums)
		}
		var picked []store.Album
		if mode == "random" {
			picked = browse.RandomAlbums(albums, k, rng)
		} else {
			picked = browse.RecommendedAlbums(albums, k, time.Now(), rng)
		}
		if picked == nil {
			picked = []store.Album{}
		}
		// 只为实际返回的相册补齐卡片字段，不为未选中的候选做统计。
		if err := h.opts.Store.FillAlbumStats(r.Context(), picked); err != nil {
			h.fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		h.ok(w, browseAlbumPage{Items: picked, Total: len(picked)})
	case "recent":
		var cursor *favoriteBrowseCursor
		if raw := q.Get("cursor"); raw != "" {
			decoded, err := decodeFavoriteBrowseCursor(raw)
			if err != nil {
				h.fail(w, http.StatusBadRequest, "cursor 非法")
				return
			}
			cursor = &decoded
		}
		var after *store.FavoriteAlbumCursor
		if cursor != nil {
			after = &store.FavoriteAlbumCursor{LastVisitedAt: cursor.LastVisitedAt, ID: cursor.ID}
		}
		// 多取一条仅用于判断是否还有下一页；只统计并组装当前返回的一页。
		rows, total, err := h.opts.Store.ListLeastVisitedAlbumHeaders(r.Context(), after, limit+1)
		if err != nil {
			h.fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		page := browseAlbumPage{Total: total}
		if len(rows) > limit {
			page.Items = rows[:limit]
			page.NextCursor = encodeFavoriteBrowseCursor(page.Items[len(page.Items)-1])
		} else {
			page.Items = rows
		}
		if err := h.opts.Store.FillAlbumStats(r.Context(), page.Items); err != nil {
			h.fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		h.ok(w, page)
	case "favorites":
		var cursor *favoriteBrowseCursor
		if raw := q.Get("cursor"); raw != "" {
			decoded, err := decodeFavoriteBrowseCursor(raw)
			if err != nil {
				h.fail(w, http.StatusBadRequest, "cursor 非法")
				return
			}
			cursor = &decoded
		}
		var after *store.FavoriteAlbumCursor
		if cursor != nil {
			after = &store.FavoriteAlbumCursor{LastVisitedAt: cursor.LastVisitedAt, ID: cursor.ID}
		}
		rows, total, err := h.opts.Store.ListFavoriteAlbumHeaders(r.Context(), after, limit+1)
		if err != nil {
			h.fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		page := browseAlbumPage{Total: total}
		if len(rows) > limit {
			page.Items = rows[:limit]
			page.NextCursor = encodeFavoriteBrowseCursor(page.Items[len(page.Items)-1])
		} else {
			page.Items = rows
		}
		if err := h.opts.Store.FillAlbumStats(r.Context(), page.Items); err != nil {
			h.fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		h.ok(w, page)
	default:
		h.fail(w, http.StatusBadRequest, "mode 只支持 favorites、recommended、random 或 recent")
	}
}

func (h *handler) visitAlbum(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	album, err := h.opts.Store.VisitAlbum(r.Context(), id, time.Now().Format(store.TimeLayout))
	if err != nil {
		h.albumError(w, err)
		return
	}
	h.ok(w, album)
}

func (h *handler) favoriteAlbum(w http.ResponseWriter, r *http.Request) {
	h.setAlbumFavorite(w, r, true)
}

func (h *handler) unfavoriteAlbum(w http.ResponseWriter, r *http.Request) {
	h.setAlbumFavorite(w, r, false)
}

func (h *handler) setAlbumFavorite(w http.ResponseWriter, r *http.Request, favorite bool) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	album, err := h.opts.Store.SetAlbumFavorite(r.Context(), id, favorite)
	if err != nil {
		h.albumError(w, err)
		return
	}
	h.ok(w, album)
}

// albumDeleteImpact 只返回普通模式可见图片的影响。
// 不返回隐藏图片数量、隐藏相册关系或“剩余未处理”等可推断隐藏内容的字段。
func (h *handler) albumDeleteImpact(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.opts.Store.GetAlbum(r.Context(), id); err != nil {
		h.albumError(w, err)
		return
	}
	impact, err := h.opts.Store.AlbumDeleteImpact(r.Context(), id)
	if err != nil {
		h.albumError(w, err)
		return
	}
	h.ok(w, impact)
}

// deleteBrowseAlbum 是浏览页专用删除语义。
// 旧 DELETE /api/albums/{id} 仍然只删除相册，避免改变旧页面行为。
func (h *handler) deleteBrowseAlbum(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	album, err := h.opts.Store.GetAlbum(r.Context(), id)
	if err != nil {
		h.albumError(w, err)
		return
	}
	if album.Type == "smart" {
		if err := h.opts.Store.DeleteAlbum(r.Context(), id); err != nil {
			h.albumError(w, err)
			return
		}
		h.ok(w, map[string]any{"deleted": id, "trashed": 0})
		return
	}

	hashes, err := h.opts.Store.ExclusiveAlbumHashes(r.Context(), id)
	if err != nil {
		h.albumError(w, err)
		return
	}
	trashed := 0
	for _, hash := range hashes {
		asset, err := h.opts.Store.GetAsset(r.Context(), hash)
		if err != nil {
			h.fail(w, http.StatusInternalServerError, "读取待回收图片失败，请重试")
			return
		}
		// VisibleAlbumHashes 已排除隐藏和回收站状态。这里再次检查，
		// 防止并发状态变化把隐藏图片带入删除流程。
		if asset.Status != "ready" {
			continue
		}
		if err := h.trashAsset(r.Context(), asset); err != nil {
			h.fail(w, http.StatusInternalServerError, "移入回收站失败，请重试")
			return
		}
		trashed++
	}
	if err := h.opts.Store.DeleteAlbum(r.Context(), id); err != nil {
		h.albumError(w, err)
		return
	}
	h.ok(w, map[string]any{"deleted": id, "trashed": trashed})
}
