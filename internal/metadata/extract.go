package metadata

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
)

// ExtractAll 完成结构枚举 + 已知元数据解析，返回统一报告。
//
// 容器级致命错误返回 error（Report 为 nil）；单个块的解析/解压失败不中断，
// 记入 Report.Errors 并在该块上写 error 字段。ctx 取消时返回 ctx.Err()。
func ExtractAll(ctx context.Context, r io.ReaderAt, opts ...Option) (*Report, error) {
	if r == nil {
		return nil, errors.New("metadata: nil reader")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := newConfig(opts)
	size, err := readerSize(r)
	if err != nil {
		return nil, err
	}
	format, err := Detect(r)
	if err != nil {
		return nil, err
	}
	if format == FormatUnknown {
		return nil, fmt.Errorf("%w: neither PNG nor JPEG", ErrUnsupportedFormat)
	}

	rep := &Report{
		Format:   string(format),
		FileSize: size,
		Chunks:   []ReportChunk{},
		Errors:   []ReportError{},
	}
	e := &extractor{cfg: cfg, format: format, rep: rep}
	if err := walkChunks(ctx, r, size, format, cfg, e.consume); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		return nil, err
	}
	e.finalizeICC()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rep, nil
}

// ExtractFile 是 ExtractAll 的文件入口。
func ExtractFile(ctx context.Context, path string, opts ...Option) (*Report, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ExtractAll(ctx, f, opts...)
}

type extractor struct {
	cfg      *config
	format   Format
	rep      *Report
	iccParts []iccPart
	sawEOI   bool
}

func (e *extractor) consume(c Chunk) error {
	idx := len(e.rep.Chunks)
	rc := ReportChunk{Type: c.Type, Offset: c.Offset, Length: c.Length}
	if e.format == FormatPNG {
		rc.CRCOK = c.CRCOK
		rc.Critical = c.Critical
	}
	e.rep.Chunks = append(e.rep.Chunks, rc)

	if c.Type == "EOI" {
		e.sawEOI = true
	}

	name, data, err := e.dispatch(c, idx)
	if name != "" {
		e.rep.Chunks[idx].RecognizedAs = strPtr(name)
	}
	if data != nil && !isNilAny(data) {
		e.rep.Chunks[idx].Data = data
	}
	if err != nil {
		e.setChunkError(idx, name, err)
	}

	if name == "" {
		if c.Raw != nil {
			if hexStr, truncated := hexPrefix(c.Raw, defaultRawHexLimit); hexStr != "" {
				e.rep.Chunks[idx].RawHex = hexStr
				e.rep.Chunks[idx].RawTruncated = truncated
			}
			if e.cfg.printable {
				e.rep.Chunks[idx].Printable = extractPrintable(c.Raw, defaultPrintableLimit)
			}
		}
		if e.format == FormatJPEG && c.Type == "TRAILING" && !e.sawEOI {
			e.addError(c.Offset, "", errors.New("jpeg: entropy-coded data ended without EOI marker"))
		}
	}
	return nil
}

func (e *extractor) dispatch(c Chunk, idx int) (string, any, error) {
	if h, ok := e.cfg.handlers[c.Type]; ok {
		v, err := h(c)
		if err != nil {
			return "custom", nil, err
		}
		return "custom", v, nil
	}
	switch e.format {
	case FormatPNG:
		return e.dispatchPNG(c)
	case FormatJPEG:
		return e.dispatchJPEG(c, idx)
	}
	return "", nil, nil
}

func (e *extractor) dispatchPNG(c Chunk) (string, any, error) {
	if c.Raw == nil {
		return "", nil, nil
	}
	switch c.Type {
	case "eXIf":
		data, err := parseExif(c.Raw, c.Offset)
		return "exif", data, err
	case "tEXt", "zTXt", "iTXt":
		txt, err := parsePNGTextChunk(c.Type, c.Raw, e.cfg.decompressLimit)
		if err != nil {
			return "pngtext", nil, err
		}
		if !txt.KeywordValid {
			e.addError(c.Offset, "pngtext", fmt.Errorf("invalid keyword length %d (want 1..79)", txt.KeywordLen))
		}
		if c.Type == "iTXt" && txt.Keyword == xmpPNGKeyword {
			data, err := parseXMP([]byte(txt.Text))
			return "xmp", data, err
		}
		return "pngtext", txt.data(), nil
	case "rMSt":
		content, encoding := decodeText(c.Raw)
		txt := &pngText{
			Keyword:           "Msg",
			Text:              content,
			LanguageTag:       encoding,
			TranslatedKeyword: "内嵌消息",
			KeywordValid:      true,
			KeywordLen:        3,
		}
		return "pngtext", txt.data(), nil
	case "iCCP":
		_, profile, err := parseICCPChunk(c.Raw, e.cfg.decompressLimit)
		if err != nil {
			return "icc", nil, err
		}
		data, err := parseICC(profile)
		return "icc", data, err
	}
	return "", nil, nil
}

func (e *extractor) dispatchJPEG(c Chunk, idx int) (string, any, error) {
	if c.Raw == nil {
		return "", nil, nil
	}
	switch c.Type {
	case "APP1":
		if bytes.HasPrefix(c.Raw, []byte(exifPrefix)) {
			data, err := parseExif(c.Raw[len(exifPrefix):], c.Offset+int64(len(exifPrefix)))
			return "exif", data, err
		}
		if bytes.HasPrefix(c.Raw, []byte(xmpPrefix)) {
			data, err := parseXMP(c.Raw[len(xmpPrefix):])
			return "xmp", data, err
		}
	case "APP2":
		if bytes.HasPrefix(c.Raw, []byte(iccPrefix)) {
			if len(c.Raw) < len(iccPrefix)+2 {
				return "icc", nil, errors.New("icc: segment shorter than ICC_PROFILE header")
			}
			seq := int(c.Raw[len(iccPrefix)])
			total := int(c.Raw[len(iccPrefix)+1])
			if seq < 1 || total < 1 || seq > total {
				return "icc", nil, fmt.Errorf("icc: invalid segment %d/%d", seq, total)
			}
			e.iccParts = append(e.iccParts, iccPart{
				ReportIdx: idx,
				Seq:       seq,
				Total:     total,
				Payload:   c.Raw[len(iccPrefix)+2:],
			})
			return "icc", nil, nil
		}
	case "APP13":
		if bytes.HasPrefix(c.Raw, []byte(photoshopPrefix)) {
			data, err := iptcFromIRB(c.Raw[len(photoshopPrefix):])
			return "iptc", data, err
		}
	case "COM":
		text, encoding := decodeText(c.Raw)
		return "com", &COMData{Text: text, Encoding: encoding}, nil
	}
	return "", nil, nil
}

func (e *extractor) finalizeICC() {
	if len(e.iccParts) == 0 {
		return
	}
	parts := e.iccParts
	e.iccParts = nil

	profile, total, err := joinICCParts(parts)
	if err != nil {
		e.setChunkError(parts[0].ReportIdx, "icc", err)
		return
	}
	data, err := parseICC(profile)
	if err != nil {
		e.setChunkError(parts[0].ReportIdx, "icc", err)
		return
	}
	data.Segments = total

	first := parts[0]
	bestSeq := int(^uint(0) >> 1)
	for _, p := range parts {
		if p.Seq < bestSeq {
			bestSeq = p.Seq
			first = p
		}
	}
	e.rep.Chunks[first.ReportIdx].Data = data
}

func (e *extractor) setChunkError(idx int, stage string, err error) {
	if err == nil {
		return
	}
	e.rep.Chunks[idx].Error = err.Error()
	e.rep.Errors = append(e.rep.Errors, ReportError{
		ChunkOffset: e.rep.Chunks[idx].Offset,
		Stage:       stage,
		Message:     err.Error(),
	})
}

func (e *extractor) addError(offset int64, stage string, err error) {
	if err == nil {
		return
	}
	e.rep.Errors = append(e.rep.Errors, ReportError{
		ChunkOffset: offset,
		Stage:       stage,
		Message:     err.Error(),
	})
}

// isNilAny 判断 any 中是否持有 nil 指针/切片等（接口本身非 nil 但值无效）。
func isNilAny(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Interface, reflect.Func:
		return rv.IsNil()
	}
	return false
}
