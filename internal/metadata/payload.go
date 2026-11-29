package metadata

import (
	"bytes"
	"errors"
)

// payloadsForChunks 把匹配到的块转换为“已自动处理”的 payload 列表，保持块顺序。
// Raw 为 nil 的块（IDAT、超大块）被跳过。
func payloadsForChunks(chunks []Chunk, format Format, cfg *config) ([][]byte, error) {
	if format == FormatJPEG && len(chunks) > 0 && chunks[0].Type == "APP2" {
		iccPayload, ok, err := joinedICCPayload(chunks)
		if err != nil {
			return nil, err
		}
		if ok {
			return iccPayload, nil
		}
	}
	out := make([][]byte, 0, len(chunks))
	for _, c := range chunks {
		if c.Raw == nil {
			continue
		}
		p, err := chunkPayload(c, format, cfg)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// joinedICCPayload 在所有匹配块都是 ICC 段时返回拼接后的完整 profile。
// 不完整/不一致时返回 ok=false，由调用方退回逐段 payload。
func joinedICCPayload(chunks []Chunk) ([][]byte, bool, error) {
	var parts []iccPart
	for _, c := range chunks {
		if c.Raw == nil || !bytes.HasPrefix(c.Raw, []byte(iccPrefix)) || len(c.Raw) < len(iccPrefix)+2 {
			return nil, false, nil
		}
		parts = append(parts, iccPart{
			Seq:     int(c.Raw[len(iccPrefix)]),
			Total:   int(c.Raw[len(iccPrefix)+1]),
			Payload: c.Raw[len(iccPrefix)+2:],
		})
	}
	if len(parts) == 0 {
		return nil, false, nil
	}
	profile, _, err := joinICCParts(parts)
	if err != nil {
		return nil, false, nil
	}
	return [][]byte{profile}, true, nil
}

func chunkPayload(c Chunk, format Format, cfg *config) ([]byte, error) {
	switch format {
	case FormatPNG:
		switch c.Type {
		case "tEXt", "zTXt", "iTXt":
			txt, err := parsePNGTextChunk(c.Type, c.Raw, cfg.decompressLimit)
			if err != nil {
				return nil, err
			}
			return []byte(txt.Text), nil
		case "iCCP":
			_, profile, err := parseICCPChunk(c.Raw, cfg.decompressLimit)
			return profile, err
		}
	case FormatJPEG:
		switch c.Type {
		case "APP1":
			if bytes.HasPrefix(c.Raw, []byte(exifPrefix)) {
				return c.Raw[len(exifPrefix):], nil
			}
			if bytes.HasPrefix(c.Raw, []byte(xmpPrefix)) {
				return c.Raw[len(xmpPrefix):], nil
			}
		case "APP2":
			if bytes.HasPrefix(c.Raw, []byte(iccPrefix)) && len(c.Raw) >= len(iccPrefix)+2 {
				return c.Raw[len(iccPrefix)+2:], nil
			}
		case "APP13":
			if bytes.HasPrefix(c.Raw, []byte(photoshopPrefix)) {
				blocks, err := parsePhotoshopIRB(c.Raw[len(photoshopPrefix):])
				if err != nil && len(blocks) == 0 {
					return nil, err
				}
				for _, b := range blocks {
					if b.ID == 0x0404 {
						return b.Data, nil
					}
				}
				return nil, errors.New("irb: no IPTC IIM resource (0x0404)")
			}
		case "COM":
			text, _ := decodeText(c.Raw)
			return []byte(text), nil
		}
	}
	return c.Raw, nil
}
