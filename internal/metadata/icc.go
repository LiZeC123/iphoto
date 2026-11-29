package metadata

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
)

// iccPart 是一片 ICC_PROFILE 段（已去掉 14 字节前缀）。
type iccPart struct {
	ReportIdx int
	Seq       int
	Total     int
	Payload   []byte
}

// joinICCParts 按 seq 排序并拼接多段 ICC profile。
func joinICCParts(parts []iccPart) ([]byte, int, error) {
	if len(parts) == 0 {
		return nil, 0, errors.New("icc: no segments")
	}
	sorted := make([]iccPart, len(parts))
	copy(sorted, parts)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Seq < sorted[j].Seq })

	total := sorted[0].Total
	if total <= 0 {
		return nil, 0, fmt.Errorf("icc: invalid segment total %d", total)
	}
	if len(sorted) != total {
		return nil, 0, fmt.Errorf("icc: expected %d segments, got %d", total, len(sorted))
	}
	seen := make([]bool, total+1)
	var size int64
	for _, p := range sorted {
		if p.Total != total {
			return nil, 0, fmt.Errorf("icc: inconsistent segment totals (%d vs %d)", p.Total, total)
		}
		if p.Seq < 1 || p.Seq > total {
			return nil, 0, fmt.Errorf("icc: segment sequence %d out of range 1..%d", p.Seq, total)
		}
		if seen[p.Seq] {
			return nil, 0, fmt.Errorf("icc: duplicate segment %d", p.Seq)
		}
		seen[p.Seq] = true
		size += int64(len(p.Payload))
	}
	if size > 1<<30 {
		return nil, 0, fmt.Errorf("icc: joined profile too large (%d bytes)", size)
	}
	out := make([]byte, 0, int(size))
	for _, p := range sorted {
		out = append(out, p.Payload...)
	}
	return out, total, nil
}

// parseICC 解析 128 字节 header 与 tag table；tag 内容不解码。
func parseICC(data []byte) (*ICCData, error) {
	if len(data) < 132 {
		return nil, fmt.Errorf("%w: ICC profile too short (%d bytes)", ErrTruncated, len(data))
	}
	if string(data[36:40]) != "acsp" {
		return nil, errors.New("icc: missing acsp signature")
	}
	versionRaw := binary.BigEndian.Uint32(data[8:12])
	version := fmt.Sprintf("%d.%d.%d", versionRaw>>24, (versionRaw>>20)&0x0F, (versionRaw>>16)&0x0F)

	out := &ICCData{
		Header: ICCHeader{
			ProfileSize:     binary.BigEndian.Uint32(data[0:4]),
			CMM:             cstr(data[4:8]),
			Version:         version,
			DeviceClass:     cstr(data[12:16]),
			ColorSpace:      cstr(data[16:20]),
			PCS:             cstr(data[20:24]),
			RenderingIntent: binary.BigEndian.Uint32(data[64:68]),
			Creator:         cstr(data[80:84]),
		},
		Tags: []ICCTag{},
	}

	count := binary.BigEndian.Uint32(data[128:132])
	if int64(count)*12 > int64(len(data)-132) {
		return out, fmt.Errorf("%w: ICC tag count %d exceeds profile size", ErrTruncated, count)
	}
	for i := uint32(0); i < count; i++ {
		off := 132 + int(i)*12
		out.Tags = append(out.Tags, ICCTag{
			Signature: cstr(data[off : off+4]),
			Offset:    binary.BigEndian.Uint32(data[off+4 : off+8]),
			Size:      binary.BigEndian.Uint32(data[off+8 : off+12]),
		})
	}
	return out, nil
}

// cstr 返回 4 字节签名的可读形式（去掉尾部 NUL，保留空格）。
func cstr(b []byte) string {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return string(b)
}
