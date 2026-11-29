package metadata

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

type ifdKind int

const (
	ifdKindMain ifdKind = iota
	ifdKindExif
	ifdKindGPS
	ifdKindInterop
)

type tiffReader struct {
	data []byte
	bo   binary.ByteOrder
	base int64 // 数据区在文件中的绝对偏移（用于把缩略图偏移换算成文件偏移）
}

type ifdResult struct {
	tags      map[string]any
	pointers  map[uint16]uint32
	next      uint32
	makerNote *MakerNoteData
}

type tiffRational struct {
	Num uint32 `json:"num"`
	Den uint32 `json:"den"`
}

type tiffSRational struct {
	Num int32 `json:"num"`
	Den int32 `json:"den"`
}

// parseExif 解析 TIFF 结构字节（不含 JPEG 的 "Exif\0\0" 前缀）。
// base 是 TIFF 数据区在文件中的绝对偏移。
func parseExif(data []byte, base int64) (*ExifData, error) {
	if len(data) < 8 {
		return nil, fmt.Errorf("%w: EXIF data too short (%d bytes)", ErrTruncated, len(data))
	}
	t := &tiffReader{data: data, base: base}
	switch string(data[:2]) {
	case "II":
		t.bo = binary.LittleEndian
	case "MM":
		t.bo = binary.BigEndian
	default:
		return nil, fmt.Errorf("%w: unsupported EXIF byte order %q", ErrInvalidSignature, data[:2])
	}
	if magic := t.bo.Uint16(data[2:4]); magic != 42 {
		return nil, fmt.Errorf("exif: invalid TIFF magic %d", magic)
	}

	out := &ExifData{ByteOrder: string(data[:2])}
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	visited := make(map[uint32]bool)

	var parse func(off uint32, kind ifdKind, depth int) *ifdResult
	parse = func(off uint32, kind ifdKind, depth int) *ifdResult {
		if off == 0 {
			return nil
		}
		if depth > 4 {
			note(fmt.Errorf("exif: IFD recursion depth exceeded at offset %d", off))
			return nil
		}
		if visited[off] {
			note(fmt.Errorf("exif: IFD offset %d already visited", off))
			return nil
		}
		visited[off] = true
		res, err := t.parseIFD(off, kind)
		if err != nil {
			note(err)
		}
		return res
	}

	ifd0Off := t.bo.Uint32(data[4:8])
	res0 := parse(ifd0Off, ifdKindMain, 0)
	if res0 != nil {
		out.IFD0 = res0.tags
		if res0.makerNote != nil {
			out.MakerNote = res0.makerNote
		}
		if p := res0.pointers[0x8769]; p != 0 {
			if re := parse(p, ifdKindExif, 1); re != nil {
				out.ExifIFD = re.tags
				if re.makerNote != nil {
					out.MakerNote = re.makerNote
				}
				if ip := re.pointers[0xA005]; ip != 0 {
					if ri := parse(ip, ifdKindInterop, 2); ri != nil {
						out.InteropIFD = ri.tags
					}
				}
			}
		}
		if p := res0.pointers[0x8825]; p != 0 {
			if rg := parse(p, ifdKindGPS, 1); rg != nil {
				out.GPSIFD = rg.tags
			}
		}
		if p := res0.pointers[0xA005]; p != 0 {
			if ri := parse(p, ifdKindInterop, 1); ri != nil {
				out.InteropIFD = ri.tags
			}
		}
		if res0.next != 0 {
			if r1 := parse(res0.next, ifdKindMain, 1); r1 != nil {
				out.IFD1 = r1.tags
				thumb, err := t.thumbnail(out.IFD1)
				if err != nil {
					note(err)
				} else {
					out.Thumbnail = thumb
				}
			}
		}
	}
	return out, firstErr
}

func (t *tiffReader) parseIFD(off uint32, kind ifdKind) (*ifdResult, error) {
	off64 := int64(off)
	if off64 < 0 || off64+2 > int64(len(t.data)) {
		return nil, fmt.Errorf("%w: exif: IFD offset %d out of bounds", ErrTruncated, off)
	}
	count := int(t.bo.Uint16(t.data[off64:]))
	if off64+2+int64(count)*12+4 > int64(len(t.data)) {
		return nil, fmt.Errorf("%w: exif: IFD at offset %d declares %d entries", ErrTruncated, off, count)
	}

	res := &ifdResult{
		tags:     make(map[string]any),
		pointers: make(map[uint16]uint32),
	}
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	for i := 0; i < count; i++ {
		entry := off64 + 2 + int64(i)*12
		tag := t.bo.Uint16(t.data[entry:])
		typ := t.bo.Uint16(t.data[entry+2:])
		countVal := t.bo.Uint32(t.data[entry+4:])
		size, ok := tiffTypeSize(typ)
		if !ok {
			note(fmt.Errorf("exif: tag 0x%04X has invalid type %d", tag, typ))
			continue
		}
		total := int64(countVal) * int64(size)
		if total < 0 || total > int64(len(t.data)) {
			note(fmt.Errorf("exif: tag 0x%04X count %d overflows", tag, countVal))
			continue
		}
		var valOff int64
		if total <= 4 {
			valOff = entry + 8
		} else {
			valOff = int64(t.bo.Uint32(t.data[entry+8:]))
		}
		if valOff < 0 || total > int64(len(t.data))-valOff {
			note(fmt.Errorf("exif: tag 0x%04X value out of bounds", tag))
			continue
		}
		raw := t.data[valOff : valOff+total]

		if isPointerTag(tag) && countVal == 1 {
			v, err := t.decodeValue(typ, countVal, raw)
			if err != nil {
				note(fmt.Errorf("exif: pointer tag 0x%04X: %v", tag, err))
				continue
			}
			ptr, ok := anyToUint32(v)
			if !ok {
				note(fmt.Errorf("exif: pointer tag 0x%04X has invalid value", tag))
				continue
			}
			res.pointers[tag] = ptr
			continue
		}
		if kind == ifdKindExif && tag == 0x927C {
			hexStr, truncated := hexPrefix(raw, defaultMakerNoteHexLimit)
			res.makerNote = &MakerNoteData{Length: int(total), RawHex: hexStr, RawTruncated: truncated}
			continue
		}

		value, err := t.decodeValue(typ, countVal, raw)
		if err != nil {
			note(fmt.Errorf("exif: tag 0x%04X: %v", tag, err))
			continue
		}
		res.tags[tagName(kind, tag)] = value
	}

	res.next = t.bo.Uint32(t.data[off64+2+int64(count)*12:])
	return res, firstErr
}

func (t *tiffReader) decodeValue(typ uint16, count uint32, raw []byte) (any, error) {
	if count == 0 {
		return nil, nil
	}
	switch typ {
	case 2: // ASCII
		b := raw
		for len(b) > 0 && b[len(b)-1] == 0 {
			b = b[:len(b)-1]
		}
		return string(b), nil
	case 1: // BYTE
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = int64(raw[i])
		}
		return scalarOrSlice(vals), nil
	case 3: // SHORT
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = int64(t.bo.Uint16(raw[i*2:]))
		}
		return scalarOrSlice(vals), nil
	case 4: // LONG
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = int64(t.bo.Uint32(raw[i*4:]))
		}
		return scalarOrSlice(vals), nil
	case 5: // RATIONAL
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			p := raw[i*8:]
			vals[i] = tiffRational{Num: t.bo.Uint32(p), Den: t.bo.Uint32(p[4:])}
		}
		return scalarOrSlice(vals), nil
	case 6: // SBYTE
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = int64(int8(raw[i]))
		}
		return scalarOrSlice(vals), nil
	case 7: // UNDEFINED
		if isPrintableASCII(raw) {
			return string(raw), nil
		}
		if len(raw) <= 32 {
			return hexString(raw), nil
		}
		hexStr, truncated := hexPrefix(raw, defaultRawHexLimit)
		m := map[string]any{"length": len(raw), "raw_hex": hexStr}
		if truncated {
			m["raw_truncated"] = true
		}
		return m, nil
	case 8: // SSHORT
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = int64(int16(t.bo.Uint16(raw[i*2:])))
		}
		return scalarOrSlice(vals), nil
	case 9: // SLONG
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = int64(int32(t.bo.Uint32(raw[i*4:])))
		}
		return scalarOrSlice(vals), nil
	case 10: // SRATIONAL
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			p := raw[i*8:]
			vals[i] = tiffSRational{Num: int32(t.bo.Uint32(p)), Den: int32(t.bo.Uint32(p[4:]))}
		}
		return scalarOrSlice(vals), nil
	case 11: // FLOAT
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = float64(math.Float32frombits(t.bo.Uint32(raw[i*4:])))
		}
		return scalarOrSlice(vals), nil
	case 12: // DOUBLE
		vals := make([]any, count)
		for i := uint32(0); i < count; i++ {
			vals[i] = math.Float64frombits(t.bo.Uint64(raw[i*8:]))
		}
		return scalarOrSlice(vals), nil
	default:
		return nil, fmt.Errorf("invalid TIFF type %d", typ)
	}
}

func (t *tiffReader) thumbnail(tags map[string]any) (*ThumbnailData, error) {
	offVal, ok := tags["JPEGInterchangeFormat"]
	if !ok {
		return nil, nil
	}
	lenVal, ok := tags["JPEGInterchangeFormatLength"]
	if !ok {
		return nil, nil
	}
	off, ok := anyToUint32(offVal)
	if !ok {
		return nil, errors.New("exif: invalid thumbnail offset")
	}
	length, ok := anyToUint32(lenVal)
	if !ok {
		return nil, errors.New("exif: invalid thumbnail length")
	}
	if int64(off)+int64(length) > int64(len(t.data)) {
		return nil, fmt.Errorf("exif: thumbnail offset %d length %d out of bounds", off, length)
	}
	return &ThumbnailData{Offset: t.base + int64(off), Length: int(length)}, nil
}

func tiffTypeSize(typ uint16) (int64, bool) {
	switch typ {
	case 1, 2, 6, 7:
		return 1, true
	case 3, 8:
		return 2, true
	case 4, 9, 11:
		return 4, true
	case 5, 10, 12:
		return 8, true
	}
	return 0, false
}

func isPointerTag(tag uint16) bool {
	return tag == 0x8769 || tag == 0x8825 || tag == 0xA005
}

func scalarOrSlice(vals []any) any {
	if len(vals) == 1 {
		return vals[0]
	}
	return vals
}

func anyToUint32(v any) (uint32, bool) {
	switch n := v.(type) {
	case int64:
		if n >= 0 && n <= math.MaxUint32 {
			return uint32(n), true
		}
	case uint32:
		return n, true
	case uint16:
		return uint32(n), true
	case int:
		if n >= 0 {
			return uint32(n), true
		}
	}
	return 0, false
}
