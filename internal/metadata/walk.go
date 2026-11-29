package metadata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
)

// Walk 线性遍历文件中的所有块，包括未知块与尾部数据。回调返回非 nil 错误时立即
// 终止并向上传递；遍历中周期性检查 ctx。
//
// 容器级致命错误（签名错误、长度越界导致无法继续）返回 error，并可用
// errors.Is(err, ErrTruncated) / ErrUnsupportedFormat / ErrInvalidSignature 判断。
func Walk(ctx context.Context, r io.ReaderAt, fn func(Chunk) error, opts ...Option) error {
	if r == nil {
		return errors.New("metadata: nil reader")
	}
	if fn == nil {
		return errors.New("metadata: nil chunk callback")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := newConfig(opts)
	size, err := readerSize(r)
	if err != nil {
		return err
	}
	format, err := Detect(r)
	if err != nil {
		return err
	}
	if format == FormatUnknown {
		return fmt.Errorf("%w: neither PNG nor JPEG", ErrUnsupportedFormat)
	}
	return walkChunks(ctx, r, size, format, cfg, fn)
}

// ExtractByType 提取所有匹配类型码的块，返回“已自动处理”的 payload。
//
// payload 不是原始数据区，而是语义层实际消费的字节：
//   - PNG tEXt/zTXt/iTXt → 文本（UTF-8，zTXt/压缩 iTXt 已解压；不含 keyword）
//   - PNG iCCP → 解压后的 ICC profile
//   - PNG eXIf → TIFF 字节
//   - JPEG APP1(Exif) → 去掉 "Exif\0\0" 前缀的 TIFF 字节
//   - JPEG APP1(XMP) → 去掉命名空间前缀的 XML 字节
//   - JPEG APP2(ICC_PROFILE) → 拼接后的完整 profile（所有段齐全时）
//   - JPEG APP13(Photoshop) → 解包 IRB 后的 IPTC IIM 字节
//   - JPEG COM → 文本（UTF-8）
//   - 其它类型 → 原始数据区
//
// Raw 被跳过的块（IDAT、超大块）不占位。失败时返回 error。
func ExtractByType(ctx context.Context, r io.ReaderAt, typeCode string, opts ...Option) ([][]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := newConfig(opts)

	var chunks []Chunk
	if err := Walk(ctx, r, func(c Chunk) error {
		if c.Type == typeCode {
			chunks = append(chunks, c)
		}
		return nil
	}, opts...); err != nil {
		return nil, err
	}
	if len(chunks) == 0 {
		return nil, nil
	}
	format, err := Detect(r)
	if err != nil {
		return nil, err
	}
	return payloadsForChunks(chunks, format, cfg)
}

func walkChunks(ctx context.Context, r io.ReaderAt, size int64, format Format, cfg *config, fn func(Chunk) error) error {
	switch format {
	case FormatPNG:
		return walkPNG(ctx, r, size, cfg, fn)
	case FormatJPEG:
		return walkJPEG(ctx, r, size, cfg, fn)
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedFormat, format)
	}
}

// readerSize 获取 ReaderAt 的总长度。优先使用 Size()/Stat()，否则用指数探测 +
// 二分查找定位 EOF（不改变读取器状态）。
func readerSize(r io.ReaderAt) (int64, error) {
	if s, ok := r.(interface{ Size() int64 }); ok {
		if n := s.Size(); n >= 0 {
			return n, nil
		}
	}
	if st, ok := r.(interface {
		Stat() (fs.FileInfo, error)
	}); ok {
		if fi, err := st.Stat(); err == nil && fi != nil {
			return fi.Size(), nil
		}
	}
	size, err := probeSize(r)
	if err != nil {
		return 0, fmt.Errorf("metadata: determine size: %w", err)
	}
	return size, nil
}

func probeSize(r io.ReaderAt) (int64, error) {
	var one [1]byte
	readable := func(off int64) (bool, error) {
		n, err := r.ReadAt(one[:], off)
		if n == 1 {
			return true, nil
		}
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, err
	}

	ok, err := readable(0)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, nil
	}

	const maxProbe = int64(1) << 62
	last := int64(0)
	step := int64(1)
	var firstBad int64 = -1
	for firstBad < 0 {
		off := last + step
		if off < 0 || off >= maxProbe {
			return 0, errors.New("file too large")
		}
		ok, err := readable(off)
		if err != nil {
			return 0, err
		}
		if ok {
			last = off
			if step < maxProbe/2 {
				step *= 2
			}
			continue
		}
		firstBad = off
	}
	// 在 (last, firstBad] 中找第一个不可读偏移。
	lo, hi := last+1, firstBad
	for lo < hi {
		mid := lo + (hi-lo)/2
		ok, err := readable(mid)
		if err != nil {
			return 0, err
		}
		if ok {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, nil
}

// readFullAt 读取 len(p) 字节；不足时返回 io.ErrUnexpectedEOF。
func readFullAt(r io.ReaderAt, p []byte, off int64) error {
	if len(p) == 0 {
		return nil
	}
	n, err := r.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

func readChunkData(r io.ReaderAt, off int64, length uint32, max int64) ([]byte, error) {
	if int64(length) > max {
		return nil, nil
	}
	if length == 0 {
		return []byte{}, nil
	}
	buf := make([]byte, int(length))
	if err := readFullAt(r, buf, off); err != nil {
		return nil, fmt.Errorf("%w: chunk data at offset %d: %v", ErrTruncated, off, err)
	}
	return buf, nil
}
