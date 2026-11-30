package httpapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"iphoto/internal/config"
	"iphoto/internal/metadata"
	"iphoto/internal/store"
)

// newTestServer 构造一套完全位于临时目录的 store + handler，
// 不读取项目里的 library/，也不依赖任何真实图片。
func newTestServer(t *testing.T) (http.Handler, *store.Store, config.Paths) {
	return newTestServerWithOptions(t, Options{})
}

// newTestServerWithOptions 与 newTestServer 相同，但允许调用方补充 Options
// （例如 HiddenMode），Store/Paths/Logger 未提供时自动使用临时环境。
func newTestServerWithOptions(t *testing.T, opts Options) (http.Handler, *store.Store, config.Paths) {
	t.Helper()
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "library.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	paths := config.Paths{
		Blobs:    filepath.Join(root, "blobs"),
		Thumbs:   filepath.Join(root, "thumbs"),
		Previews: filepath.Join(root, "previews"),
		Trash:    filepath.Join(root, "trash"),
		Exports:  filepath.Join(root, "exports"),
	}
	for _, dir := range []string{paths.Blobs, paths.Thumbs, paths.Previews, paths.Trash, paths.Exports} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("创建临时目录 %s: %v", dir, err)
		}
	}
	if opts.Store == nil {
		opts.Store = st
	}
	if opts.Paths.Blobs == "" {
		opts.Paths = paths
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	h := New(opts)
	return h, st, paths
}

// seedAsset 把现场构造的图片写入临时 CAS 目录并登记到临时数据库。
func seedAsset(t *testing.T, st *store.Store, paths config.Paths, hash, name, mime string, data []byte) {
	t.Helper()
	ext := filepath.Ext(name)
	rel := filepath.ToSlash(filepath.Join(hash[:2], hash[2:4], hash+ext))
	blob := paths.BlobPath(rel)
	if err := os.MkdirAll(filepath.Dir(blob), 0o755); err != nil {
		t.Fatalf("创建 blob 目录: %v", err)
	}
	if err := os.WriteFile(blob, data, 0o644); err != nil {
		t.Fatalf("写入 blob: %v", err)
	}

	ctx := context.Background()
	if err := st.InsertImportingAsset(ctx, store.Asset{
		Hash:         hash,
		OriginalName: name,
		StorageName:  hash + ext,
		RelPath:      rel,
		Size:         int64(len(data)),
		Mime:         mime,
		AddedAt:      "2026-01-01T00:00:00",
	}); err != nil {
		t.Fatalf("InsertImportingAsset: %v", err)
	}
	if err := st.MarkAssetReady(ctx, hash, int64(len(data)), mime, nil, nil,
		"2026-01-01T00:00:00", "file_mtime"); err != nil {
		t.Fatalf("MarkAssetReady: %v", err)
	}
}

func doMetadataRequest(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAssetMetadataPNG(t *testing.T) {
	h, st, paths := newTestServer(t)
	hash := strings.Repeat("ab", 32)
	seedAsset(t, st, paths, hash, "photo.png", "image/png", buildHTTPTestPNG(t))

	rec := doMetadataRequest(h, "/api/assets/"+hash+"/metadata")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var rep metadata.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("解析报告 JSON: %v", err)
	}
	if rep.Format != "png" {
		t.Fatalf("format = %q, want png", rep.Format)
	}
	if rep.FileSize != int64(len(buildHTTPTestPNG(t))) {
		t.Fatalf("file_size = %d", rep.FileSize)
	}

	found := false
	for _, c := range rep.Chunks {
		if c.Type != "tEXt" || c.RecognizedAs == nil || *c.RecognizedAs != "pngtext" {
			continue
		}
		data, ok := c.Data.(map[string]any)
		if !ok {
			t.Fatalf("tEXt data 类型 = %T", c.Data)
		}
		if data["keyword"] != "Comment" || data["text"] != "hello meta" {
			t.Fatalf("tEXt 内容 = %+v", data)
		}
		found = true
	}
	if !found {
		t.Fatalf("报告中没有 pngtext 块: %+v", rep.Chunks)
	}
}

func TestAssetMetadataUnsupportedFormat(t *testing.T) {
	h, st, paths := newTestServer(t)
	hash := strings.Repeat("cd", 32)
	seedAsset(t, st, paths, hash, "clip.gif", "image/gif", []byte("GIF89a not a png or jpeg"))

	rec := doMetadataRequest(h, "/api/assets/"+hash+"/metadata")
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "仅支持 PNG/JPEG") {
		t.Fatalf("错误信息不够明确: %s", rec.Body.String())
	}
}

func TestAssetMetadataTruncated(t *testing.T) {
	h, st, paths := newTestServer(t)
	hash := strings.Repeat("ef", 32)
	// 只有 PNG 签名，容器层会返回 ErrTruncated。
	seedAsset(t, st, paths, hash, "broken.png", "image/png",
		[]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})

	rec := doMetadataRequest(h, "/api/assets/"+hash+"/metadata")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body = %s", rec.Code, rec.Body.String())
	}
}

func TestAssetMetadataNotFoundAndInvalidHash(t *testing.T) {
	h, _, _ := newTestServer(t)

	missing := strings.Repeat("01", 32)
	rec := doMetadataRequest(h, "/api/assets/"+missing+"/metadata")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在图片 status = %d, want 404", rec.Code)
	}

	rec = doMetadataRequest(h, "/api/assets/not-a-hash/metadata")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 hash status = %d, want 400", rec.Code)
	}
}

// buildHTTPTestPNG 现场构造最小的 PNG：签名 + IHDR + tEXt + IEND。
func buildHTTPTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})

	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 1)
	binary.BigEndian.PutUint32(ihdr[4:8], 1)
	ihdr[8] = 8
	ihdr[9] = 2

	writeHTTPTestChunk(&buf, "IHDR", ihdr)
	writeHTTPTestChunk(&buf, "tEXt", []byte("Comment\x00hello meta"))
	writeHTTPTestChunk(&buf, "IEND", nil)
	return buf.Bytes()
}

func writeHTTPTestChunk(w *bytes.Buffer, typ string, data []byte) {
	var header [8]byte
	binary.BigEndian.PutUint32(header[0:4], uint32(len(data)))
	copy(header[4:8], typ)
	w.Write(header[:])
	w.Write(data)
	crc := crc32.NewIEEE()
	crc.Write([]byte(typ))
	crc.Write(data)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc.Sum32())
	w.Write(sum[:])
}
