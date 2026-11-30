package httpapi

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"iphoto/internal/importer"
	"iphoto/internal/store"
)

// listHidden 分页返回隐藏资产；查询参数与 /api/assets 一致。
// 该接口不做启动模式校验：隐藏功能的目的是避免直接看到，不是权限控制（见 HIDDEN.md）。
func (h *handler) listHidden(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, err := intParam(q.Get("page"), 1, 1, 1<<30)
	if err != nil {
		h.fail(w, http.StatusBadRequest, "page 非法")
		return
	}
	pageSize, err := intParam(q.Get("page_size"), 100, 1, 500)
	if err != nil {
		h.fail(w, http.StatusBadRequest, "page_size 需为 1–500")
		return
	}

	data, err := h.opts.Store.ListHiddenAssets(r.Context(), store.AssetFilter{
		Q:        q.Get("q"),
		Tag:      q.Get("tag"),
		Untagged: isTrue(q.Get("untagged")),
		From:     q.Get("from"),
		To:       q.Get("to"),
		Sort:     q.Get("sort"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		if errors.Is(err, store.ErrSearchSyntax) {
			h.fail(w, http.StatusBadRequest, err.Error())
			return
		}
		h.fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.ok(w, data)
}

// hiddenMonths 返回隐藏资产的年月计数，供隐藏页导航使用。
func (h *handler) hiddenMonths(w http.ResponseWriter, r *http.Request) {
	months, err := h.opts.Store.HiddenTimelineMonths(r.Context())
	if err != nil {
		h.fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.ok(w, map[string]any{"months": months})
}

// hideAssets 批量隐藏：ready → hidden；已隐藏视为成功（幂等）。
func (h *handler) hideAssets(w http.ResponseWriter, r *http.Request) {
	hashes, ok := decodeHashes(w, r)
	if !ok {
		return
	}

	results := make([]assetOpResult, 0, len(hashes))
	hidden := 0
	for _, hash := range hashes {
		if !importer.ValidateHash(hash) {
			results = append(results, assetOpResult{Hash: hash, Error: "哈希格式非法"})
			continue
		}
		a, err := h.opts.Store.GetAsset(r.Context(), hash)
		if err != nil {
			results = append(results, assetOpResult{Hash: hash, Error: assetOpMessage(err)})
			continue
		}
		switch a.Status {
		case "hidden":
			results = append(results, assetOpResult{Hash: hash, OK: true})
		case "ready":
			if err := h.opts.Store.HideAsset(r.Context(), hash); err != nil {
				results = append(results, assetOpResult{Hash: hash, Error: err.Error()})
				continue
			}
			hidden++
			results = append(results, assetOpResult{Hash: hash, OK: true})
		default:
			results = append(results, assetOpResult{Hash: hash,
				Error: fmt.Sprintf("当前状态为 %s，只有正常图片可以隐藏", a.Status)})
		}
	}
	h.ok(w, map[string]any{"hidden": hidden, "results": results})
}

// unhideAssets 批量解除隐藏：hidden → ready；已恢复正常视为成功（幂等）。
func (h *handler) unhideAssets(w http.ResponseWriter, r *http.Request) {
	hashes, ok := decodeHashes(w, r)
	if !ok {
		return
	}

	results := make([]assetOpResult, 0, len(hashes))
	unhidden := 0
	for _, hash := range hashes {
		if !importer.ValidateHash(hash) {
			results = append(results, assetOpResult{Hash: hash, Error: "哈希格式非法"})
			continue
		}
		a, err := h.opts.Store.GetAsset(r.Context(), hash)
		if err != nil {
			results = append(results, assetOpResult{Hash: hash, Error: assetOpMessage(err)})
			continue
		}
		switch a.Status {
		case "ready":
			results = append(results, assetOpResult{Hash: hash, OK: true})
		case "hidden":
			if err := h.opts.Store.UnhideAsset(r.Context(), hash); err != nil {
				results = append(results, assetOpResult{Hash: hash, Error: err.Error()})
				continue
			}
			unhidden++
			results = append(results, assetOpResult{Hash: hash, OK: true})
		default:
			results = append(results, assetOpResult{Hash: hash,
				Error: fmt.Sprintf("当前状态为 %s，无法解除隐藏", a.Status)})
		}
	}
	h.ok(w, map[string]any{"unhidden": unhidden, "results": results})
}

// decodeHashes 解析批量接口共用的 {hashes} 请求体。
func decodeHashes(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var body struct {
		Hashes []string `json:"hashes"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		_ = jsonError(w, http.StatusBadRequest, "请求体非法: "+err.Error())
		return nil, false
	}
	if len(body.Hashes) == 0 || len(body.Hashes) > 500 {
		_ = jsonError(w, http.StatusBadRequest, "hashes 数量需为 1–500")
		return nil, false
	}
	return body.Hashes, true
}

func assetOpMessage(err error) string {
	if errors.Is(err, sql.ErrNoRows) {
		return "库内不存在"
	}
	return err.Error()
}
