package metadata

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"math"
)

// walkPNG 遍历 PNG 的 chunk 序列。Chunk.Offset 指向数据区首字节，Length 只含
// 数据区。IEND 之后的字节合成一个 TRAILING 块。
func walkPNG(ctx context.Context, r io.ReaderAt, size int64, cfg *config, fn func(Chunk) error) error {
	var sig [8]byte
	if err := readFullAt(r, sig[:], 0); err != nil {
		return fmt.Errorf("%w: PNG signature", ErrTruncated)
	}
	if !bytes.Equal(sig[:], pngSignature) {
		return fmt.Errorf("%w: bad PNG signature", ErrInvalidSignature)
	}

	pos := int64(8)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if size-pos < 8 {
			return fmt.Errorf("%w: PNG chunk header at offset %d", ErrTruncated, pos)
		}
		var hdr [8]byte
		if err := readFullAt(r, hdr[:], pos); err != nil {
			return fmt.Errorf("%w: PNG chunk header at offset %d", ErrTruncated, pos)
		}
		length := binary.BigEndian.Uint32(hdr[:4])
		typ := string(hdr[4:8])
		dataOff := pos + 8
		if int64(length) > size-dataOff {
			return fmt.Errorf("%w: PNG chunk %q declares %d bytes at offset %d", ErrTruncated, typ, length, dataOff)
		}
		end := dataOff + int64(length)
		if end+4 > size {
			return fmt.Errorf("%w: PNG chunk %q missing CRC at offset %d", ErrTruncated, typ, end)
		}

		var raw []byte
		if typ != "IDAT" && int64(length) <= cfg.maxChunkSize {
			var err error
			raw, err = readChunkData(r, dataOff, length, cfg.maxChunkSize)
			if err != nil {
				return err
			}
		}

		var crcOK *bool
		if cfg.crcVerify {
			h := crc32.NewIEEE()
			h.Write(hdr[4:8])
			if _, err := io.Copy(h, io.NewSectionReader(r, dataOff, int64(length))); err != nil {
				return fmt.Errorf("%w: PNG chunk %q CRC: %v", ErrTruncated, typ, err)
			}
			var crcBuf [4]byte
			if err := readFullAt(r, crcBuf[:], end); err != nil {
				return fmt.Errorf("%w: PNG chunk %q CRC", ErrTruncated, typ)
			}
			ok := h.Sum32() == binary.BigEndian.Uint32(crcBuf[:])
			crcOK = &ok
		}

		critical := typ[0] >= 'A' && typ[0] <= 'Z'
		if err := fn(Chunk{
			Type:     typ,
			Offset:   dataOff,
			Length:   length,
			Raw:      raw,
			CRCOK:    crcOK,
			Critical: &critical,
		}); err != nil {
			return err
		}

		pos = end + 4
		if typ == "IEND" {
			if pos < size {
				return emitTrailingPNG(r, size, pos, cfg, fn)
			}
			return nil
		}
	}
}

func emitTrailingPNG(r io.ReaderAt, size, pos int64, cfg *config, fn func(Chunk) error) error {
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
