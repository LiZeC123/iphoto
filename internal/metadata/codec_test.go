package metadata

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestEXIFIFDLoopStops(t *testing.T) {
	// IFD0 的 next 指回自己，必须被 visited 集合拦住而不是无限递归。
	data := make([]byte, 14)
	copy(data, []byte{'I', 'I', 42, 0, 8, 0, 0, 0})
	le.PutUint16(data[8:], 0)
	le.PutUint32(data[10:], 8)

	got, err := parseExif(data, 0)
	if err == nil || !strings.Contains(err.Error(), "already visited") {
		t.Fatalf("error = %v", err)
	}
	if got == nil || got.IFD0 == nil {
		t.Fatalf("partial result = %+v", got)
	}
}

func TestRawHexTruncation(t *testing.T) {
	payload := bytes.Repeat([]byte{0xAB}, 5000)
	pb := newPNGBuilder()
	pb.add("abCd", payload)
	pb.add("IEND", nil)

	rep, err := ExtractAll(context.Background(), bytes.NewReader(pb.bytes()))
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	rc := chunkByType(t, rep, "abCd", 0)
	if !rc.RawTruncated {
		t.Errorf("raw_truncated = false")
	}
	if want := defaultRawHexLimit * 2; len(rc.RawHex) != want {
		t.Errorf("raw_hex length = %d, want %d", len(rc.RawHex), want)
	}
}

func TestICCMalformed(t *testing.T) {
	if _, err := parseICC([]byte("short")); err == nil {
		t.Fatalf("short ICC should fail")
	}
	bad := buildTestICC()
	copy(bad[36:], "nope")
	if _, err := parseICC(bad); err == nil {
		t.Fatalf("ICC without acsp should fail")
	}
	bad = buildTestICC()
	bad = bad[:130] // 连 tag count 都不完整
	if _, err := parseICC(bad); err == nil {
		t.Fatalf("truncated ICC tag table should fail")
	}
}

func TestIIMExtendedLength(t *testing.T) {
	data := []byte{0x1C, 0x02, 0x05, 0x80, 0x01, 0x05, 'H', 'e', 'l', 'l', 'o'}
	got, err := parseIIM(data)
	if err != nil {
		t.Fatalf("parseIIM: %v", err)
	}
	if len(got) != 1 || string(got[0].Data) != "Hello" {
		t.Fatalf("datasets = %+v", got)
	}
}

func TestCompressedITXt(t *testing.T) {
	data := append([]byte("Key\x00\x01\x00\x00\x00"), zlibCompress([]byte("value"))...)
	txt, err := parsePNGTextChunk("iTXt", data, defaultDecompressLimit)
	if err != nil {
		t.Fatalf("parsePNGTextChunk: %v", err)
	}
	if !txt.Compressed || txt.Text != "value" || txt.Keyword != "Key" {
		t.Fatalf("iTXt = %+v", txt)
	}
}

func TestICCJoinValidation(t *testing.T) {
	full := buildTestICC()
	mid := len(full) / 2
	parts := []iccPart{
		{Seq: 1, Total: 2, Payload: full[:mid]},
		{Seq: 2, Total: 2, Payload: full[mid:]},
	}
	joined, total, err := joinICCParts(parts)
	if err != nil || total != 2 || !bytes.Equal(joined, full) {
		t.Fatalf("join = %d bytes, total %d, err %v", len(joined), total, err)
	}
	parts[1].Seq = 3
	if _, _, err := joinICCParts(parts); err == nil {
		t.Fatalf("out-of-range sequence should fail")
	}
}
