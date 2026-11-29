package metadata

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// decompressZlib 解压 src，输出上限为 limit 字节；超过上限返回 ErrDecompressLimit。
func decompressZlib(src []byte, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = defaultDecompressLimit
	}
	zr, err := zlib.NewReader(bytes.NewReader(src))
	if err != nil {
		return nil, fmt.Errorf("zlib: %w", err)
	}
	out, err := io.ReadAll(io.LimitReader(zr, limit+1))
	if err != nil {
		_ = zr.Close()
		return nil, fmt.Errorf("zlib: %w", err)
	}
	if int64(len(out)) > limit {
		_ = zr.Close()
		return nil, fmt.Errorf("%w: output exceeds %d bytes", ErrDecompressLimit, limit)
	}
	if err := zr.Close(); err != nil {
		return nil, fmt.Errorf("zlib: %w", err)
	}
	return out, nil
}

// latin1ToUTF8 把 Latin-1（ISO-8859-1）字节转成 UTF-8 字符串。
func latin1ToUTF8(b []byte) string {
	ascii := true
	for _, c := range b {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return string(b)
	}
	var sb strings.Builder
	sb.Grow(len(b) + len(b)/2)
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return sb.String()
}

// decodeText 优先按 UTF-8 解码；不合法时降级为 Latin-1，并返回实际使用的编码名。
func decodeText(b []byte) (text, encoding string) {
	if utf8.Valid(b) {
		return string(b), "utf-8"
	}
	return latin1ToUTF8(b), "latin-1"
}

func hexString(b []byte) string { return hex.EncodeToString(b) }

// hexPrefix 返回 b 的十六进制前缀（最多 max 字节），并报告是否被截断。
func hexPrefix(b []byte, max int) (string, bool) {
	if max <= 0 {
		max = defaultRawHexLimit
	}
	if len(b) <= max {
		return hex.EncodeToString(b), false
	}
	return hex.EncodeToString(b[:max]), true
}

func isPrintableASCII(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			if c == '\t' || c == '\n' || c == '\r' {
				continue
			}
			return false
		}
	}
	return true
}
