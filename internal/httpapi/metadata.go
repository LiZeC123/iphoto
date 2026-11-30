package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"

	"iphoto/internal/importer"
	"iphoto/internal/metadata"
)

// assetMetadata 解析并返回图片的容器结构与元数据。
//
// 当前只支持 PNG/JPEG（internal/metadata 的能力边界）；其它格式返回 415，
// 前端据此显示「不支持」提示。报告按需生成，不落缓存。
func (h *handler) assetMetadata(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !importer.ValidateHash(hash) {
		h.fail(w, http.StatusBadRequest, "哈希格式非法")
		return
	}
	a, err := h.opts.Store.GetAsset(r.Context(), hash)
	if err != nil {
		h.assetError(w, err)
		return
	}
	if a.Status != "ready" && a.Status != "missing" {
		h.fail(w, http.StatusNotFound, "图片当前不可用（状态 "+a.Status+"）")
		return
	}

	rep, err := metadata.ExtractFile(r.Context(), h.opts.Paths.BlobPath(a.RelPath))
	if err != nil {
		switch {
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			h.fail(w, http.StatusRequestTimeout, "元数据解析已取消")
		case errors.Is(err, metadata.ErrUnsupportedFormat):
			h.fail(w, http.StatusUnsupportedMediaType, "当前仅支持 PNG/JPEG 元数据解析")
		case errors.Is(err, metadata.ErrTruncated), errors.Is(err, metadata.ErrInvalidSignature):
			h.fail(w, http.StatusUnprocessableEntity, "元数据解析失败: "+err.Error())
		case os.IsNotExist(err):
			h.fail(w, http.StatusNotFound, "原图文件缺失")
		default:
			h.fail(w, http.StatusInternalServerError, "元数据解析失败: "+err.Error())
		}
		return
	}
	h.ok(w, rep)
}
