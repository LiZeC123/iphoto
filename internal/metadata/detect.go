package metadata

import (
	"bytes"
	"fmt"
	"io"
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}

// Detect 通过魔数识别容器格式，返回 FormatPNG / FormatJPEG / FormatUnknown。
// 只有读取本身失败时才返回 error（例如读到的字节不足且不是可识别的截断前缀）。
func Detect(r io.ReaderAt) (Format, error) {
	if r == nil {
		return FormatUnknown, fmt.Errorf("metadata: nil reader")
	}
	var buf [8]byte
	n, err := r.ReadAt(buf[:], 0)
	if n >= 2 && buf[0] == 0xFF && buf[1] == 0xD8 {
		return FormatJPEG, nil
	}
	if n >= 8 && bytes.Equal(buf[:8], pngSignature) {
		return FormatPNG, nil
	}
	if n >= 2 && buf[0] == pngSignature[0] && buf[1] == pngSignature[1] {
		return FormatUnknown, fmt.Errorf("%w: short PNG signature (%d bytes)", ErrTruncated, n)
	}
	if n == 0 {
		if err == nil || err == io.EOF {
			return FormatUnknown, nil
		}
		return FormatUnknown, fmt.Errorf("metadata: read magic: %w", err)
	}
	return FormatUnknown, nil
}
