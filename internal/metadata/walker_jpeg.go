package metadata

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// JPEG 中无数据区的 marker（SOI/EOI/RSTn/TEM）。
func isStandaloneMarker(m byte) bool {
	return m == 0x01 || m == 0xD8 || m == 0xD9 || (m >= 0xD0 && m <= 0xD7)
}

// walkJPEG 遍历 JPEG 的 marker 序列。SOI/EOI 以零长度块输出；SOS 之后扫描熵编码
// 数据直到下一个合法 marker；EOI 之后若还有字节则合成 TRAILING 块。
func walkJPEG(ctx context.Context, r io.ReaderAt, size int64, cfg *config, fn func(Chunk) error) error {
	var soi [2]byte
	if err := readFullAt(r, soi[:], 0); err != nil || soi != [2]byte{0xFF, 0xD8} {
		return fmt.Errorf("%w: bad JPEG SOI", ErrInvalidSignature)
	}
	if err := fn(Chunk{Type: "SOI", Offset: 2, Length: 0, Raw: []byte{}}); err != nil {
		return err
	}

	pos := int64(2)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		markerPos, code, after, err := nextMarker(r, size, pos)
		if err != nil {
			return err
		}

		if code == 0xD9 { // EOI
			if err := fn(Chunk{Type: "EOI", Offset: after, Length: 0, Raw: []byte{}}); err != nil {
				return err
			}
			if after < size {
				return emitTrailingJPEG(r, size, after, cfg, fn)
			}
			return nil
		}
		if isStandaloneMarker(code) {
			// RSTn/TEM 出现在熵编码数据之外时没有语义，直接跳过。
			pos = after
			continue
		}

		if size-after < 2 {
			return fmt.Errorf("%w: JPEG segment length at offset %d", ErrTruncated, after)
		}
		var lenBuf [2]byte
		if err := readFullAt(r, lenBuf[:], after); err != nil {
			return fmt.Errorf("%w: JPEG segment length at offset %d", ErrTruncated, after)
		}
		segLen := binary.BigEndian.Uint16(lenBuf[:])
		if segLen < 2 {
			return fmt.Errorf("%w: JPEG segment %s has invalid length %d at offset %d", ErrInvalidSignature, markerName(code), segLen, markerPos)
		}
		dataOff := after + 2
		dataLen := int64(segLen) - 2
		if dataLen > size-dataOff {
			return fmt.Errorf("%w: JPEG segment %s declares %d bytes at offset %d", ErrTruncated, markerName(code), dataLen, dataOff)
		}

		var raw []byte
		if dataLen <= cfg.maxChunkSize {
			var err error
			raw, err = readChunkData(r, dataOff, uint32(dataLen), cfg.maxChunkSize)
			if err != nil {
				return err
			}
		}
		if err := fn(Chunk{
			Type:   markerName(code),
			Offset: dataOff,
			Length: uint32(dataLen),
			Raw:    raw,
		}); err != nil {
			return err
		}

		pos = dataOff + dataLen
		if code == 0xDA { // SOS：扫描熵编码数据，找到下一个 marker
			entropyStart := pos
			markerPos, ok, err := scanEntropy(ctx, r, entropyStart, size)
			if err != nil {
				return err
			}
			if !ok {
				// 到文件尾仍未找到 EOI/下一个 marker：把剩余数据作为 TRAILING 产出。
				return emitTrailingJPEG(r, size, entropyStart, cfg, fn)
			}
			pos = markerPos
		}
	}
}

func emitTrailingJPEG(r io.ReaderAt, size, pos int64, cfg *config, fn func(Chunk) error) error {
	remain := size - pos
	length := remain
	if length > math.MaxUint32 {
		length = math.MaxUint32
	}
	raw, err := readChunkData(r, pos, uint32(length), cfg.maxChunkSize)
	if err != nil {
		return err
	}
	return fn(Chunk{Type: "TRAILING", Offset: pos, Length: uint32(length), Raw: raw})
}

// nextMarker 从 pos 开始解析一个 marker，返回 marker 前缀位置、marker 码与
// marker 之后的位置。marker 之间允许出现 0xFF 填充字节。
func nextMarker(r io.ReaderAt, size, pos int64) (markerPos int64, code byte, after int64, err error) {
	if pos >= size {
		return 0, 0, 0, fmt.Errorf("%w: JPEG marker at offset %d", ErrTruncated, pos)
	}
	var b [1]byte
	if err := readFullAt(r, b[:], pos); err != nil {
		return 0, 0, 0, fmt.Errorf("%w: JPEG marker at offset %d", ErrTruncated, pos)
	}
	if b[0] != 0xFF {
		return 0, 0, 0, fmt.Errorf("%w: expected JPEG marker at offset %d, got 0x%02X", ErrInvalidSignature, pos, b[0])
	}
	for {
		pos++
		if pos >= size {
			return 0, 0, 0, fmt.Errorf("%w: JPEG marker at offset %d", ErrTruncated, pos)
		}
		if err := readFullAt(r, b[:], pos); err != nil {
			return 0, 0, 0, fmt.Errorf("%w: JPEG marker at offset %d", ErrTruncated, pos)
		}
		if b[0] == 0xFF { // 填充
			continue
		}
		if b[0] == 0x00 {
			return 0, 0, 0, fmt.Errorf("%w: unexpected 0x00 after 0xFF at offset %d", ErrInvalidSignature, pos-1)
		}
		return pos - 1, b[0], pos + 1, nil
	}
}

// scanEntropy 扫描 SOS 之后的熵编码数据，返回下一个 marker 的前缀位置。
// 处理 FF00 字节填充与 RSTn；遇到其他 FFxx 即认为是下一个 marker。
func scanEntropy(ctx context.Context, r io.ReaderAt, start, size int64) (int64, bool, error) {
	if start >= size {
		return 0, false, nil
	}
	br := bufio.NewReaderSize(io.NewSectionReader(r, start, size-start), 64*1024)
	abs := start
	prefix := int64(-1)
	var read int64
	for {
		b, err := br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, false, nil
			}
			return 0, false, err
		}
		read++
		if read&0xFFFFF == 0 {
			if err := ctx.Err(); err != nil {
				return 0, false, err
			}
		}
		if prefix < 0 {
			if b != 0xFF {
				abs++
				continue
			}
			prefix = abs
			abs++
			continue
		}
		switch {
		case b == 0xFF:
			prefix = abs
			abs++
		case b == 0x00: // 字节填充
			prefix = -1
			abs++
		case b >= 0xD0 && b <= 0xD7: // 重启标记
			prefix = -1
			abs++
		default:
			return prefix, true, nil
		}
	}
}

// markerName 把 JPEG marker 码转换为规范缩写；未知 marker 用 "FF%02X"。
func markerName(m byte) string {
	switch {
	case m >= 0xE0 && m <= 0xEF:
		return fmt.Sprintf("APP%d", m-0xE0)
	case m >= 0xD0 && m <= 0xD7:
		return fmt.Sprintf("RST%d", m-0xD0)
	case m >= 0xF0 && m <= 0xFD:
		return fmt.Sprintf("JPG%d", m-0xF0)
	case m >= 0xC0 && m <= 0xCF:
		switch m {
		case 0xC4:
			return "DHT"
		case 0xC8:
			return "JPG"
		case 0xCC:
			return "DAC"
		default:
			return fmt.Sprintf("SOF%d", m-0xC0)
		}
	}
	switch m {
	case 0x01:
		return "TEM"
	case 0xD8:
		return "SOI"
	case 0xD9:
		return "EOI"
	case 0xDA:
		return "SOS"
	case 0xDB:
		return "DQT"
	case 0xDC:
		return "DNL"
	case 0xDD:
		return "DRI"
	case 0xDE:
		return "DHP"
	case 0xDF:
		return "EXP"
	case 0xFE:
		return "COM"
	}
	return fmt.Sprintf("FF%02X", m)
}
