package metadata

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf16"
)

const (
	exifPrefix      = "Exif\x00\x00"
	xmpPrefix       = "http://ns.adobe.com/xap/1.0/\x00"
	iccPrefix       = "ICC_PROFILE\x00"
	photoshopPrefix = "Photoshop 3.0\x00"
	xmpPNGKeyword   = "XML:com.adobe.xmp"
)

// parseXMP 定位 packet 并返回原始 XML。UTF-16 按 BOM 转成 UTF-8，
// encoding 记录原始编码，packet_length 记录原始字节数。
func parseXMP(data []byte) (*XMPData, error) {
	if len(data) == 0 {
		return nil, errors.New("xmp: empty packet")
	}
	out := &XMPData{Encoding: "utf-8", PacketLength: len(data)}
	body := data

	switch {
	case len(body) >= 3 && body[0] == 0xEF && body[1] == 0xBB && body[2] == 0xBF:
		body = body[3:]
		out.Encoding = "utf-8"
	case len(body) >= 2 && body[0] == 0xFF && body[1] == 0xFE:
		out.Encoding = "utf-16le"
		decoded, err := decodeUTF16(body[2:], binary.LittleEndian)
		if err != nil {
			return nil, fmt.Errorf("xmp: %w", err)
		}
		body = decoded
	case len(body) >= 2 && body[0] == 0xFE && body[1] == 0xFF:
		out.Encoding = "utf-16be"
		decoded, err := decodeUTF16(body[2:], binary.BigEndian)
		if err != nil {
			return nil, fmt.Errorf("xmp: %w", err)
		}
		body = decoded
	}

	// 去掉尾部 NUL 填充（部分写入器会补齐固定长度）。
	for len(body) > 0 && body[len(body)-1] == 0 {
		body = body[:len(body)-1]
	}
	out.XML = string(body)
	return out, nil
}

func decodeUTF16(b []byte, bo binary.ByteOrder) ([]byte, error) {
	if len(b)%2 != 0 {
		return nil, fmt.Errorf("%w: UTF-16 packet has odd length %d", ErrTruncated, len(b))
	}
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = bo.Uint16(b[i*2:])
	}
	return []byte(string(utf16.Decode(units))), nil
}
