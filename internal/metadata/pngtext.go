package metadata

import (
	"errors"
	"fmt"
)

type pngText struct {
	Keyword           string
	Text              string
	Compressed        bool
	LanguageTag       string
	TranslatedKeyword string
	KeywordValid      bool
	KeywordLen        int
}

func (t *pngText) data() *PNGTextData {
	return &PNGTextData{
		Keyword:           t.Keyword,
		Text:              t.Text,
		Compressed:        t.Compressed,
		LanguageTag:       t.LanguageTag,
		TranslatedKeyword: t.TranslatedKeyword,
	}
}

// parsePNGTextChunk 解析 tEXt / zTXt / iTXt 的数据区。
func parsePNGTextChunk(typ string, data []byte, limit int64) (*pngText, error) {
	keywordBytes, rest, ok := splitNUL(data)
	if !ok {
		return nil, errors.New("missing NUL separator after keyword")
	}
	out := &pngText{
		Keyword:      latin1ToUTF8(keywordBytes),
		KeywordValid: len(keywordBytes) >= 1 && len(keywordBytes) <= 79,
		KeywordLen:   len(keywordBytes),
	}
	switch typ {
	case "tEXt":
		out.Text = latin1ToUTF8(rest)
		return out, nil
	case "zTXt":
		if len(rest) < 1 {
			return nil, errors.New("zTXt: missing compression method")
		}
		if rest[0] != 0 {
			return nil, fmt.Errorf("zTXt: unsupported compression method %d", rest[0])
		}
		raw, err := decompressZlib(rest[1:], limit)
		if err != nil {
			return nil, err
		}
		out.Compressed = true
		out.Text = latin1ToUTF8(raw)
		return out, nil
	case "iTXt":
		if len(rest) < 2 {
			return nil, errors.New("iTXt: missing compression fields")
		}
		compressed := rest[0]
		method := rest[1]
		if compressed > 1 {
			return nil, fmt.Errorf("iTXt: invalid compression flag %d", compressed)
		}
		body := rest[2:]
		langTag, body, ok := splitNUL(body)
		if !ok {
			return nil, errors.New("iTXt: missing NUL after language tag")
		}
		translated, text, ok := splitNUL(body)
		if !ok {
			return nil, errors.New("iTXt: missing NUL after translated keyword")
		}
		out.Compressed = compressed == 1
		out.LanguageTag = string(langTag)
		out.TranslatedKeyword = string(translated)
		if out.Compressed {
			if method != 0 {
				return nil, fmt.Errorf("iTXt: unsupported compression method %d", method)
			}
			raw, err := decompressZlib(text, limit)
			if err != nil {
				return nil, err
			}
			out.Text = string(raw)
			return out, nil
		}
		out.Text = string(text)
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported PNG text chunk %q", typ)
	}
}

// parseICCPChunk 解析 iCCP 数据区：profileName \0 compMethod + zlib(profile)。
func parseICCPChunk(data []byte, limit int64) (name string, profile []byte, err error) {
	nameBytes, rest, ok := splitNUL(data)
	if !ok {
		return "", nil, errors.New("iCCP: missing NUL after profile name")
	}
	if len(rest) < 1 {
		return "", nil, errors.New("iCCP: missing compression method")
	}
	if rest[0] != 0 {
		return "", nil, fmt.Errorf("iCCP: unsupported compression method %d", rest[0])
	}
	profile, err = decompressZlib(rest[1:], limit)
	if err != nil {
		return "", nil, err
	}
	return latin1ToUTF8(nameBytes), profile, nil
}

func splitNUL(b []byte) (head, rest []byte, ok bool) {
	for i, c := range b {
		if c == 0 {
			return b[:i], b[i+1:], true
		}
	}
	return nil, nil, false
}
