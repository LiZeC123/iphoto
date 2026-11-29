package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func collectChunks(t *testing.T, data []byte, opts ...Option) []Chunk {
	t.Helper()
	var out []Chunk
	if err := Walk(context.Background(), bytes.NewReader(data), func(c Chunk) error {
		out = append(out, c)
		return nil
	}, opts...); err != nil {
		t.Fatalf("Walk: %v", err)
	}
	return out
}

func TestDetect(t *testing.T) {
	if f, err := Detect(bytes.NewReader(buildTestPNG())); err != nil || f != FormatPNG {
		t.Fatalf("Detect PNG = %v, %v", f, err)
	}
	if f, err := Detect(bytes.NewReader(buildTestJPEG())); err != nil || f != FormatJPEG {
		t.Fatalf("Detect JPEG = %v, %v", f, err)
	}
	if f, err := Detect(bytes.NewReader([]byte("GIF89a..."))); err != nil || f != FormatUnknown {
		t.Fatalf("Detect unknown = %v, %v", f, err)
	}
	if f, err := Detect(bytes.NewReader(nil)); err != nil || f != FormatUnknown {
		t.Fatalf("Detect empty = %v, %v", f, err)
	}
	if _, err := Detect(bytes.NewReader([]byte{0x89, 'P'})); !errors.Is(err, ErrTruncated) {
		t.Fatalf("Detect short PNG prefix error = %v, want ErrTruncated", err)
	}
}

func TestWalkPNG(t *testing.T) {
	data := buildTestPNG()
	chunks := collectChunks(t, data)

	wantTypes := []string{"IHDR", "tEXt", "zTXt", "iTXt", "iTXt", "iCCP", "eXIf", "abCd", "IDAT", "IEND", "TRAILING"}
	if len(chunks) != len(wantTypes) {
		t.Fatalf("got %d chunks, want %d: %+v", len(chunks), len(wantTypes), chunks)
	}
	for i, want := range wantTypes {
		if chunks[i].Type != want {
			t.Errorf("chunk[%d].Type = %q, want %q", i, chunks[i].Type, want)
		}
	}

	byType := map[string]Chunk{}
	for _, c := range chunks {
		if _, exists := byType[c.Type]; !exists {
			byType[c.Type] = c
		}
	}
	if got := string(byType["tEXt"].Raw); got != "Author\x00caf\xE9" {
		t.Errorf("tEXt raw = %q", got)
	}
	if got := byType["IDAT"].Raw; got != nil {
		t.Errorf("IDAT Raw = %v, want nil", got)
	}
	if byType["IDAT"].Length != 8 {
		t.Errorf("IDAT Length = %d, want 8", byType["IDAT"].Length)
	}
	if got := byType["IEND"].Raw; got == nil || len(got) != 0 {
		t.Errorf("IEND Raw = %v, want empty non-nil", got)
	}
	if got := string(byType["TRAILING"].Raw); got != "XYZ" {
		t.Errorf("TRAILING Raw = %q, want XYZ", got)
	}
	if byType["TRAILING"].Critical != nil {
		t.Errorf("TRAILING Critical = %v, want nil", *byType["TRAILING"].Critical)
	}
	if !*byType["IHDR"].Critical {
		t.Errorf("IHDR should be critical")
	}
	if *byType["tEXt"].Critical {
		t.Errorf("tEXt should not be critical")
	}
	for _, c := range chunks {
		if c.Type == "TRAILING" {
			continue
		}
		if c.CRCOK == nil || !*c.CRCOK {
			t.Errorf("chunk %s CRCOK = %v, want true", c.Type, c.CRCOK)
		}
	}

	// 数据区偏移与长度必须能在原始文件里精确取到对应字节。
	for _, c := range chunks {
		if c.Type == "TRAILING" {
			continue
		}
		if c.Offset < 0 || c.Offset+int64(c.Length) > int64(len(data)) {
			t.Errorf("chunk %s offset/length out of range: %d+%d", c.Type, c.Offset, c.Length)
		}
	}
}

func TestWalkPNGCRCMismatch(t *testing.T) {
	data := buildTestPNG()
	// 第一个 chunk（IHDR）的 CRC 位于 8+8+13=29..32，翻转最后一字节。
	data[32] ^= 0xFF
	chunks := collectChunks(t, data)
	if chunks[0].Type != "IHDR" {
		t.Fatalf("first chunk = %s", chunks[0].Type)
	}
	if chunks[0].CRCOK == nil || *chunks[0].CRCOK {
		t.Fatalf("IHDR CRCOK = %v, want false", chunks[0].CRCOK)
	}
	if chunks[1].CRCOK == nil || !*chunks[1].CRCOK {
		t.Fatalf("tEXt CRCOK should still be true")
	}
}

func TestWalkCRCVerifyOff(t *testing.T) {
	chunks := collectChunks(t, buildTestPNG(), WithCRCVerify(false))
	for _, c := range chunks {
		if c.CRCOK != nil {
			t.Fatalf("chunk %s CRCOK = %v, want nil", c.Type, *c.CRCOK)
		}
	}
}

func TestWalkPNGTruncated(t *testing.T) {
	data := buildTestPNG()
	if err := Walk(context.Background(), bytes.NewReader(data[:len(data)-10]), func(Chunk) error { return nil }); !errors.Is(err, ErrTruncated) {
		t.Fatalf("truncated PNG error = %v, want ErrTruncated", err)
	}

	// 声明长度远大于文件剩余字节。
	fake := append([]byte(nil), pngSignature...)
	fake = append(fake, 0x7F, 0xFF, 0xFF, 0xFF, 'I', 'D', 'A', 'T')
	if err := Walk(context.Background(), bytes.NewReader(fake), func(Chunk) error { return nil }); !errors.Is(err, ErrTruncated) {
		t.Fatalf("oversized PNG chunk error = %v, want ErrTruncated", err)
	}
}

func TestWalkUnsupported(t *testing.T) {
	if err := Walk(context.Background(), bytes.NewReader([]byte("GIF89a...")), func(Chunk) error { return nil }); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("unsupported error = %v", err)
	}
}

func TestWalkContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Walk(ctx, bytes.NewReader(buildTestPNG()), func(Chunk) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled walk error = %v", err)
	}
}

func TestWalkCallbackError(t *testing.T) {
	sentinel := errors.New("stop")
	err := Walk(context.Background(), bytes.NewReader(buildTestPNG()), func(Chunk) error { return sentinel })
	if !errors.Is(err, sentinel) {
		t.Fatalf("callback error = %v", err)
	}
}

func TestWalkJPEG(t *testing.T) {
	data := buildTestJPEG()
	chunks := collectChunks(t, data)

	wantTypes := []string{"SOI", "APP0", "APP1", "APP1", "APP2", "APP2", "APP13", "COM", "DQT", "SOS", "EOI", "TRAILING"}
	if len(chunks) != len(wantTypes) {
		t.Fatalf("got %d chunks, want %d: %+v", len(chunks), len(wantTypes), chunks)
	}
	for i, want := range wantTypes {
		if chunks[i].Type != want {
			t.Errorf("chunk[%d].Type = %q, want %q", i, chunks[i].Type, want)
		}
	}

	if got := string(chunks[2].Raw[:6]); got != exifPrefix {
		t.Errorf("APP1[0] prefix = %q", got)
	}
	if got := string(chunks[3].Raw[:len(xmpPrefix)]); got != xmpPrefix {
		t.Errorf("APP1[1] prefix = %q", got)
	}
	if got := string(chunks[9].Raw); got != string([]byte{1, 1, 0, 0, 63, 0}) {
		t.Errorf("SOS payload = %v", chunks[9].Raw)
	}
	if chunks[10].Type != "EOI" || chunks[10].Length != 0 {
		t.Errorf("EOI chunk = %+v", chunks[10])
	}
	trailing := chunks[11]
	if got := string(trailing.Raw); got != "TRAIL" {
		t.Errorf("TRAILING Raw = %q", got)
	}
	if trailing.Offset != int64(len(data)-5) {
		t.Errorf("TRAILING offset = %d, want %d", trailing.Offset, len(data)-5)
	}
	for _, c := range chunks {
		if c.CRCOK != nil || c.Critical != nil {
			t.Errorf("JPEG chunk %s should not have PNG-only fields", c.Type)
		}
	}
}

func TestWalkJPEGFillBytes(t *testing.T) {
	jb := newJPEGBuilder()
	jb.raw(0xFF) // marker 之间的填充
	jb.addSegment(0xE0, []byte("JFIF\x00"))
	jb.raw(0xFF, 0xFF, 0xD9)
	chunks := collectChunks(t, jb.bytes())
	want := []string{"SOI", "APP0", "EOI"}
	if len(chunks) != len(want) {
		t.Fatalf("chunks = %+v", chunks)
	}
	for i := range want {
		if chunks[i].Type != want[i] {
			t.Fatalf("chunk[%d] = %s, want %s", i, chunks[i].Type, want[i])
		}
	}
}

func TestWalkJPEGMissingEOI(t *testing.T) {
	chunks := collectChunks(t, buildJPEGWithoutEOI())
	if chunks[len(chunks)-1].Type != "TRAILING" {
		t.Fatalf("last chunk = %s, want TRAILING", chunks[len(chunks)-1].Type)
	}
}

func TestReportJSONShape(t *testing.T) {
	rep, err := ExtractAll(context.Background(), bytes.NewReader(buildTestJPEG()))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["format"] != "jpeg" {
		t.Errorf("format = %v", doc["format"])
	}
	if doc["file_size"].(float64) != float64(len(buildTestJPEG())) {
		t.Errorf("file_size = %v", doc["file_size"])
	}
	chunks := doc["chunks"].([]any)
	first := chunks[0].(map[string]any)
	if first["recognized_as"] != nil {
		t.Errorf("SOI recognized_as = %v, want null", first["recognized_as"])
	}
	if _, ok := first["crc_ok"]; ok {
		t.Errorf("JPEG chunk should not have crc_ok")
	}
	if _, ok := first["critical"]; ok {
		t.Errorf("JPEG chunk should not have critical")
	}
	if errs, ok := doc["errors"].([]any); !ok || len(errs) != 0 {
		t.Errorf("errors = %v, want empty array", doc["errors"])
	}
}
