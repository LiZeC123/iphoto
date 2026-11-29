package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func chunkByType(t *testing.T, rep *Report, typ string, occur int) *ReportChunk {
	t.Helper()
	n := 0
	for i := range rep.Chunks {
		if rep.Chunks[i].Type == typ {
			if n == occur {
				return &rep.Chunks[i]
			}
			n++
		}
	}
	t.Fatalf("chunk %s #%d not found in %+v", typ, occur, rep.Chunks)
	return nil
}

func recog(rc *ReportChunk) string {
	if rc.RecognizedAs == nil {
		return ""
	}
	return *rc.RecognizedAs
}

func TestExtractAllJPEG(t *testing.T) {
	rep, err := ExtractAll(context.Background(), bytes.NewReader(buildTestJPEG()))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	if rep.Format != "jpeg" || rep.FileSize != int64(len(buildTestJPEG())) {
		t.Fatalf("format/file_size = %s/%d", rep.Format, rep.FileSize)
	}
	if len(rep.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", rep.Errors)
	}
	if got := recog(chunkByType(t, rep, "SOI", 0)); got != "" {
		t.Errorf("SOI recognized as %q", got)
	}

	exifRC := chunkByType(t, rep, "APP1", 0)
	if recog(exifRC) != "exif" {
		t.Fatalf("APP1[0] recognized as %q", recog(exifRC))
	}
	exif, ok := exifRC.Data.(*ExifData)
	if !ok {
		t.Fatalf("exif data type %T", exifRC.Data)
	}
	if exif.ByteOrder != "II" || exif.IFD0["Make"] != "Canon" {
		t.Errorf("IFD0 = %+v", exif.IFD0)
	}
	if got, _ := exif.IFD0["Orientation"].(int64); got != 1 {
		t.Errorf("Orientation = %v", exif.IFD0["Orientation"])
	}
	if exif.ExifIFD["DateTimeOriginal"] != "2024:01:01 12:00:00" {
		t.Errorf("DateTimeOriginal = %v", exif.ExifIFD["DateTimeOriginal"])
	}
	if exif.MakerNote == nil || exif.MakerNote.Length != 8 || exif.MakerNote.RawHex != "0102030405060708" {
		t.Errorf("MakerNote = %+v", exif.MakerNote)
	}
	if exif.Thumbnail == nil || exif.Thumbnail.Length != 4 {
		t.Fatalf("Thumbnail = %+v", exif.Thumbnail)
	}
	if want := exifRC.Offset + 6 + 210; exif.Thumbnail.Offset != want {
		t.Errorf("Thumbnail offset = %d, want %d", exif.Thumbnail.Offset, want)
	}
	lat, ok := exif.GPSIFD["GPSLatitude"].([]any)
	if !ok || len(lat) != 3 {
		t.Fatalf("GPSLatitude = %v", exif.GPSIFD["GPSLatitude"])
	}
	if r, ok := lat[0].(tiffRational); !ok || r.Num != 22 || r.Den != 1 {
		t.Errorf("GPSLatitude[0] = %v", lat[0])
	}

	xmpRC := chunkByType(t, rep, "APP1", 1)
	xmp, ok := xmpRC.Data.(*XMPData)
	if !ok || recog(xmpRC) != "xmp" {
		t.Fatalf("xmp = %T / %q", xmpRC.Data, recog(xmpRC))
	}
	if xmp.XML != testXMP || xmp.Encoding != "utf-8" {
		t.Errorf("XMP = %+v", xmp)
	}

	iccRC := chunkByType(t, rep, "APP2", 0)
	if recog(iccRC) != "icc" {
		t.Fatalf("APP2 recognized as %q", recog(iccRC))
	}
	iccData, ok := iccRC.Data.(*ICCData)
	if !ok {
		t.Fatalf("icc data type %T", iccRC.Data)
	}
	if iccData.Header.Version != "4.3.0" || iccData.Header.ColorSpace != "RGB " || iccData.Header.PCS != "XYZ " {
		t.Errorf("ICC header = %+v", iccData.Header)
	}
	if iccData.Header.ProfileSize != 152 || iccData.Header.Creator != "TEST" {
		t.Errorf("ICC header = %+v", iccData.Header)
	}
	if iccData.Segments != 2 || len(iccData.Tags) != 1 || iccData.Tags[0].Signature != "desc" {
		t.Errorf("ICC tags = %+v (segments %d)", iccData.Tags, iccData.Segments)
	}
	if second := chunkByType(t, rep, "APP2", 1); second.Data != nil {
		t.Errorf("second ICC segment should not carry data")
	}

	iptcRC := chunkByType(t, rep, "APP13", 0)
	iptc, ok := iptcRC.Data.(*IPTCData)
	if !ok || recog(iptcRC) != "iptc" {
		t.Fatalf("iptc = %T / %q", iptcRC.Data, recog(iptcRC))
	}
	if len(iptc.Datasets) != 4 {
		t.Fatalf("datasets = %+v", iptc.Datasets)
	}
	if d := iptc.Datasets[0]; d.ID != "2:05" || d.Name != "ObjectName" || d.Value != "Sunset" {
		t.Errorf("dataset[0] = %+v", d)
	}
	if d := iptc.Datasets[1]; d.ID != "2:80" || d.Name != "Byline" || d.Value != "Alice" {
		t.Errorf("dataset[1] = %+v", d)
	}
	if d := iptc.Datasets[2]; d.ID != "2:116" || d.Value != "© 2024 Alice" {
		t.Errorf("dataset[2] = %+v", d)
	}
	if d := iptc.Datasets[3]; d.Value != "" || d.ValueHex != "0001ff" {
		t.Errorf("dataset[3] = %+v", d)
	}

	comRC := chunkByType(t, rep, "COM", 0)
	com, ok := comRC.Data.(*COMData)
	if !ok || com.Text != "hello comment" || com.Encoding != "utf-8" {
		t.Fatalf("COM = %+v", comRC.Data)
	}
}

func TestExtractAllPNG(t *testing.T) {
	rep, err := ExtractAll(context.Background(), bytes.NewReader(buildTestPNG()))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	if rep.Format != "png" {
		t.Fatalf("format = %s", rep.Format)
	}
	if len(rep.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", rep.Errors)
	}

	textRC := chunkByType(t, rep, "tEXt", 0)
	text, ok := textRC.Data.(*PNGTextData)
	if !ok {
		t.Fatalf("tEXt data type %T", textRC.Data)
	}
	if text.Keyword != "Author" || text.Text != "café" || text.Compressed {
		t.Errorf("tEXt = %+v", text)
	}

	ztxtRC := chunkByType(t, rep, "zTXt", 0)
	ztxt, ok := ztxtRC.Data.(*PNGTextData)
	if !ok || ztxt.Text != "compressed comment" || !ztxt.Compressed {
		t.Fatalf("zTXt = %+v", ztxtRC.Data)
	}

	xmpRC := chunkByType(t, rep, "iTXt", 0)
	if recog(xmpRC) != "xmp" {
		t.Fatalf("iTXt[0] recognized as %q", recog(xmpRC))
	}
	xmp, ok := xmpRC.Data.(*XMPData)
	if !ok || xmp.XML != testXMP {
		t.Fatalf("PNG XMP = %T %+v", xmpRC.Data, xmpRC.Data)
	}

	itxtRC := chunkByType(t, rep, "iTXt", 1)
	itxt, ok := itxtRC.Data.(*PNGTextData)
	if !ok {
		t.Fatalf("iTXt[1] data type %T", itxtRC.Data)
	}
	if itxt.Keyword != "Description" || itxt.Text != "hello" || itxt.LanguageTag != "en" || itxt.TranslatedKeyword != "Beschreibung" {
		t.Errorf("iTXt = %+v", itxt)
	}

	iccRC := chunkByType(t, rep, "iCCP", 0)
	iccData, ok := iccRC.Data.(*ICCData)
	if !ok || iccData.Header.Version != "4.3.0" {
		t.Fatalf("iCCP = %T %+v", iccRC.Data, iccRC.Data)
	}

	exifRC := chunkByType(t, rep, "eXIf", 0)
	exif, ok := exifRC.Data.(*ExifData)
	if !ok || exif.IFD0["Make"] != "Canon" {
		t.Fatalf("eXIf = %T %+v", exifRC.Data, exifRC.Data)
	}
	if exif.Thumbnail == nil || exif.Thumbnail.Offset != exifRC.Offset+210 {
		t.Errorf("PNG thumbnail = %+v", exif.Thumbnail)
	}

	unknown := chunkByType(t, rep, "abCd", 0)
	if recog(unknown) != "" {
		t.Errorf("abCd recognized as %q", recog(unknown))
	}
	if unknown.RawHex != "68656c6c6f20776f726c64" || unknown.Printable != "hello world" {
		t.Errorf("abCd raw_hex/printable = %q/%q", unknown.RawHex, unknown.Printable)
	}

	idat := chunkByType(t, rep, "IDAT", 0)
	if idat.RawHex != "" || idat.Printable != "" {
		t.Errorf("IDAT should be skipped, got %+v", idat)
	}

	trailing := chunkByType(t, rep, "TRAILING", 0)
	if trailing.RawHex != "58595a" || trailing.Printable != "" {
		t.Errorf("TRAILING = %+v", trailing)
	}
	if trailing.CRCOK != nil || trailing.Critical != nil {
		t.Errorf("TRAILING should not have PNG-only fields")
	}

	for _, c := range rep.Chunks {
		if c.Type == "TRAILING" {
			continue
		}
		if c.CRCOK == nil || !*c.CRCOK {
			t.Errorf("chunk %s crc_ok = %v", c.Type, c.CRCOK)
		}
		if c.Critical == nil {
			t.Errorf("chunk %s critical is nil", c.Type)
		}
	}
}

func TestExtractByType(t *testing.T) {
	ctx := context.Background()
	png := buildTestPNG()

	got, err := ExtractByType(ctx, bytes.NewReader(png), "zTXt")
	if err != nil || len(got) != 1 || string(got[0]) != "compressed comment" {
		t.Fatalf("zTXt = %q, %v", got, err)
	}
	got, err = ExtractByType(ctx, bytes.NewReader(png), "tEXt")
	if err != nil || len(got) != 1 || string(got[0]) != "café" {
		t.Fatalf("tEXt = %q, %v", got, err)
	}
	got, err = ExtractByType(ctx, bytes.NewReader(png), "iTXt")
	if err != nil || len(got) != 2 || string(got[0]) != testXMP || string(got[1]) != "hello" {
		t.Fatalf("iTXt = %q, %v", got, err)
	}
	got, err = ExtractByType(ctx, bytes.NewReader(png), "eXIf")
	if err != nil || len(got) != 1 || !bytes.Equal(got[0], buildTestTIFF()) {
		t.Fatalf("eXIf payload mismatch (%d bytes, err=%v)", len(got), err)
	}
	if got, err := ExtractByType(ctx, bytes.NewReader(png), "IDAT"); err != nil || len(got) != 0 {
		t.Fatalf("IDAT = %q, %v", got, err)
	}

	jpeg := buildTestJPEG()
	got, err = ExtractByType(ctx, bytes.NewReader(jpeg), "APP1")
	if err != nil || len(got) != 2 {
		t.Fatalf("APP1 = %d payloads, %v", len(got), err)
	}
	if !bytes.Equal(got[0], buildTestTIFF()) || string(got[1]) != testXMP {
		t.Fatalf("APP1 payloads mismatch")
	}
	got, err = ExtractByType(ctx, bytes.NewReader(jpeg), "APP2")
	if err != nil || len(got) != 1 || !bytes.Equal(got[0], buildTestICC()) {
		t.Fatalf("APP2 payloads = %d, err=%v", len(got), err)
	}
	got, err = ExtractByType(ctx, bytes.NewReader(jpeg), "APP13")
	if err != nil || len(got) != 1 || !bytes.Equal(got[0], buildTestIIM()) {
		t.Fatalf("APP13 payload mismatch (%d), err=%v", len(got), err)
	}
	got, err = ExtractByType(ctx, bytes.NewReader(jpeg), "COM")
	if err != nil || len(got) != 1 || string(got[0]) != "hello comment" {
		t.Fatalf("COM = %q, %v", got, err)
	}
	if got, err := ExtractByType(ctx, bytes.NewReader(jpeg), "NOPE"); err != nil || got != nil {
		t.Fatalf("missing type = %q, %v", got, err)
	}
}

func TestDecompressLimit(t *testing.T) {
	pb := newPNGBuilder()
	pb.add("zTXt", append([]byte("Bomb\x00\x00"), zlibCompress(make([]byte, 100000))...))
	pb.add("IEND", nil)

	rep, err := ExtractAll(context.Background(), bytes.NewReader(pb.bytes()), WithDecompressLimit(1024))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	if len(rep.Errors) != 1 || rep.Errors[0].Stage != "pngtext" || !strings.Contains(rep.Errors[0].Message, "exceed") {
		t.Fatalf("errors = %+v", rep.Errors)
	}
	rc := chunkByType(t, rep, "zTXt", 0)
	if rc.Error == "" || recog(rc) != "pngtext" || rc.Data != nil {
		t.Fatalf("chunk = %+v", rc)
	}
}

func TestHandlerOverride(t *testing.T) {
	rep, err := ExtractAll(context.Background(), bytes.NewReader(buildTestJPEG()), WithHandler("APP1", func(c Chunk) (any, error) {
		return map[string]any{"size": len(c.Raw), "exif": bytes.HasPrefix(c.Raw, []byte(exifPrefix))}, nil
	}))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	for i := 0; i < 2; i++ {
		rc := chunkByType(t, rep, "APP1", i)
		if recog(rc) != "custom" {
			t.Fatalf("APP1 recognized as %q", recog(rc))
		}
		m, ok := rc.Data.(map[string]any)
		if !ok {
			t.Fatalf("handler data type %T", rc.Data)
		}
		if i == 0 && m["exif"] != true {
			t.Errorf("first APP1 should look like EXIF: %+v", m)
		}
	}
	for _, c := range rep.Chunks {
		if recog(&c) == "exif" || recog(&c) == "xmp" {
			t.Errorf("builtin handler still ran for %s", c.Type)
		}
	}
}

func TestOptionMaxChunkSize(t *testing.T) {
	rep, err := ExtractAll(context.Background(), bytes.NewReader(buildTestPNG()), WithMaxChunkSize(10))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	text := chunkByType(t, rep, "tEXt", 0)
	if text.Length <= 10 {
		t.Fatalf("fixture tEXt length = %d", text.Length)
	}
	if text.Data != nil || text.RawHex != "" || text.Printable != "" {
		t.Errorf("oversized chunk should have no data: %+v", text)
	}
	if got := chunkByType(t, rep, "IDAT", 0); got.Data != nil {
		t.Errorf("IDAT should stay skipped")
	}
}

func TestOptionCRCVerifyOffAndPrintableOff(t *testing.T) {
	rep, err := ExtractAll(context.Background(), bytes.NewReader(buildTestPNG()), WithCRCVerify(false), WithPrintableExtraction(false))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if bytes.Contains(raw, []byte(`"crc_ok"`)) {
		t.Errorf("crc_ok should be omitted when verification is off")
	}
	unknown := chunkByType(t, rep, "abCd", 0)
	if unknown.Printable != "" || unknown.RawHex == "" {
		t.Errorf("abCd = %+v", unknown)
	}
}

func TestJPEGMissingEOIReported(t *testing.T) {
	rep, err := ExtractAll(context.Background(), bytes.NewReader(buildJPEGWithoutEOI()))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	if len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0].Message, "EOI") {
		t.Fatalf("errors = %+v", rep.Errors)
	}
	if got := chunkByType(t, rep, "TRAILING", 0); got.Type != "TRAILING" {
		t.Fatalf("missing TRAILING chunk")
	}
}

func TestICCMissingSegment(t *testing.T) {
	jb := newJPEGBuilder()
	jb.addSegment(0xE2, append([]byte(iccPrefix+"\x01\x02"), buildTestICC()...))
	jb.raw(0xFF, 0xD9)

	rep, err := ExtractAll(context.Background(), bytes.NewReader(jb.bytes()))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	if len(rep.Errors) != 1 || rep.Errors[0].Stage != "icc" || !strings.Contains(rep.Errors[0].Message, "expected 2 segments") {
		t.Fatalf("errors = %+v", rep.Errors)
	}
	rc := chunkByType(t, rep, "APP2", 0)
	if rc.Error == "" || rc.Data != nil {
		t.Fatalf("APP2 chunk = %+v", rc)
	}
}

func TestMalformedEXIF(t *testing.T) {
	pb := newPNGBuilder()
	pb.add("eXIf", []byte{'I', 'I', 42, 0, 0xFF, 0xFF, 0xFF, 0xFF})
	pb.add("IEND", nil)

	rep, err := ExtractAll(context.Background(), bytes.NewReader(pb.bytes()))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	if len(rep.Errors) != 1 || rep.Errors[0].Stage != "exif" {
		t.Fatalf("errors = %+v", rep.Errors)
	}
	rc := chunkByType(t, rep, "eXIf", 0)
	if rc.Error == "" || recog(rc) != "exif" {
		t.Fatalf("chunk = %+v", rc)
	}
}

func TestXMPUTF16(t *testing.T) {
	want := `<?xpacket?><x:xmpmeta/>`
	units := utf16.Encode([]rune(want))
	data := []byte{0xFF, 0xFE}
	for _, u := range units {
		data = append(data, byte(u), byte(u>>8))
	}
	got, err := parseXMP(data)
	if err != nil {
		t.Fatalf("parseXMP: %v", err)
	}
	if got.Encoding != "utf-16le" || got.XML != want || got.PacketLength != len(data) {
		t.Fatalf("parseXMP = %+v", got)
	}
}

func TestPrintable(t *testing.T) {
	got := extractPrintable([]byte("abcd\x00xy\x01efgh"), 100)
	if got != "abcd\nefgh" {
		t.Fatalf("printable = %q", got)
	}
	if got := extractPrintable([]byte("abcdefgh"), 4); got != "abcd" {
		t.Fatalf("truncated printable = %q", got)
	}
	if got := extractPrintable([]byte{0x00, 0x01}, 100); got != "" {
		t.Fatalf("printable of binary = %q", got)
	}
}

func TestExtractFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.png")
	if err := os.WriteFile(path, buildTestPNG(), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	rep, err := ExtractFile(context.Background(), path)
	if err != nil {
		t.Fatalf("ExtractFile: %v", err)
	}
	if rep.Format != "png" || rep.FileSize != int64(len(buildTestPNG())) {
		t.Fatalf("report = %s/%d", rep.Format, rep.FileSize)
	}
}

func TestExtractAllUnsupported(t *testing.T) {
	_, err := ExtractAll(context.Background(), bytes.NewReader([]byte("GIF89a....")))
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("error = %v, want ErrUnsupportedFormat", err)
	}
}
