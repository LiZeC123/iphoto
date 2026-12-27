package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"

	"iphoto/internal/importer"
	"iphoto/internal/sysinfo"
	"iphoto/internal/transcode"
)

func (h *handler) systemInfo(w http.ResponseWriter, r *http.Request) {
	h.ok(w, sysinfo.Snapshot(h.opts.Paths.Library, h.opts.Paths.Runtime))
}

func (h *handler) transcodeCapabilities(w http.ResponseWriter, r *http.Request) {
	h.ok(w, transcode.DetectCapabilities(r.Context()))
}

type transcodeRequest struct {
	Hashes        []string `json:"hashes"`
	Codec         string   `json:"codec"`
	Tier          string   `json:"tier"`
	TargetBitRate int64    `json:"target_bit_rate"`
}

func (h *handler) previewTranscode(w http.ResponseWriter, r *http.Request) {
	if h.opts.Transcode == nil {
		h.fail(w, http.StatusServiceUnavailable, "转码服务未初始化")
		return
	}
	var body transcodeRequest
	if err := decodeJSON(w, r, &body); err != nil {
		h.fail(w, http.StatusBadRequest, "请求体非法: "+err.Error())
		return
	}
	if len(body.Hashes) == 0 || len(body.Hashes) > 500 {
		h.fail(w, http.StatusBadRequest, "hashes 数量需为 1–500")
		return
	}
	q, err := h.opts.Transcode.Preview(r.Context(), body.Hashes, body.Codec, body.Tier, body.TargetBitRate)
	if err != nil {
		h.fail(w, http.StatusBadRequest, err.Error())
		return
	}
	h.ok(w, q)
}

func (h *handler) createTranscodeJobs(w http.ResponseWriter, r *http.Request) {
	if h.opts.Transcode == nil {
		h.fail(w, http.StatusServiceUnavailable, "转码服务未初始化")
		return
	}
	var body transcodeRequest
	if err := decodeJSON(w, r, &body); err != nil {
		h.fail(w, http.StatusBadRequest, "请求体非法: "+err.Error())
		return
	}
	batch, err := h.opts.Transcode.CreateBatch(r.Context(), body.Hashes, body.Codec, body.Tier, body.TargetBitRate)
	if err != nil {
		h.fail(w, http.StatusBadRequest, err.Error())
		return
	}
	h.ok(w, batch)
}

func (h *handler) listTranscodeJobs(w http.ResponseWriter, r *http.Request) {
	if h.opts.Transcode == nil {
		h.fail(w, http.StatusServiceUnavailable, "转码服务未初始化")
		return
	}
	hash := strings.TrimSpace(r.URL.Query().Get("asset_hash"))
	if hash == "" {
		h.fail(w, http.StatusBadRequest, "需要 asset_hash")
		return
	}
	if !importer.ValidateHash(hash) {
		h.fail(w, http.StatusBadRequest, "哈希格式非法")
		return
	}
	batch, ok, err := h.opts.Transcode.ListJobs(r.Context(), hash)
	if err != nil {
		h.fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		h.ok(w, map[string]any{"batch": nil})
		return
	}
	h.ok(w, map[string]any{"batch": batch})
}

func (h *handler) getTranscodeBatch(w http.ResponseWriter, r *http.Request) {
	if h.opts.Transcode == nil {
		h.fail(w, http.StatusServiceUnavailable, "转码服务未初始化")
		return
	}
	batch, err := h.opts.Transcode.GetBatch(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			h.fail(w, http.StatusNotFound, "转码批次不存在")
			return
		}
		h.fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.ok(w, batch)
}

func (h *handler) cancelTranscodeJob(w http.ResponseWriter, r *http.Request) {
	if h.opts.Transcode == nil {
		h.fail(w, http.StatusServiceUnavailable, "转码服务未初始化")
		return
	}
	if err := h.opts.Transcode.Cancel(r.Context(), r.PathValue("id")); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			h.fail(w, http.StatusNotFound, "转码任务不存在")
			return
		}
		h.fail(w, http.StatusBadRequest, err.Error())
		return
	}
	h.ok(w, map[string]any{"cancelled": true})
}

func (h *handler) getStoryboard(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !validHashParam(w, h, hash) {
		return
	}
	if h.opts.Storyboard == nil {
		h.fail(w, http.StatusServiceUnavailable, "故事板服务未初始化")
		return
	}
	a, err := h.opts.Store.GetAsset(r.Context(), hash)
	if err != nil {
		h.assetError(w, err)
		return
	}
	if !strings.HasPrefix(a.Mime, "video/") {
		h.fail(w, http.StatusBadRequest, "只有视频可以生成故事板")
		return
	}
	h.ok(w, h.opts.Storyboard.Ensure(a.Hash, a.RelPath))
}

func (h *handler) storyboardImage(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !validHashParam(w, h, hash) {
		return
	}
	if h.opts.Storyboard == nil {
		h.fail(w, http.StatusServiceUnavailable, "故事板服务未初始化")
		return
	}
	path, ok := h.opts.Storyboard.File(hash)
	if !ok {
		h.fail(w, http.StatusNotFound, "故事板尚未生成")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		h.fail(w, http.StatusNotFound, "故事板不可读")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		h.fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, "storyboard.jpg", info.ModTime(), f)
}
