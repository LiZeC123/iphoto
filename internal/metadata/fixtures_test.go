package metadata

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
)

var le = binary.LittleEndian

var testXMP = `<?xpacket begin="` + "\uFEFF" + `" id="W5M0MpCehiHzreSzNTczkc9d"?>` +
	`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"/></x:xmpmeta>` +
	`<?xpacket end="w"?>`

// ---------------------------------------------------------------------------
// PNG
// ---------------------------------------------------------------------------

type pngBuilder struct{ data []byte }

func newPNGBuilder() *pngBuilder {
	return &pngBuilder{data: append([]byte(nil), pngSignature...)}
}

// add 追加一个 chunk，返回其数据区在文件中的绝对偏移。
func (b *pngBuilder) add(typ string, data []byte) int64 {
	start := len(b.data)
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(len(data)))
	copy(hdr[4:], typ)
	b.data = append(b.data, hdr[:]...)
	b.data = append(b.data, data...)
	h := crc32.NewIEEE()
	h.Write(hdr[4:])
	h.Write(data)
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], h.Sum32())
	b.data = append(b.data, crc[:]...)
	return int64(start + 8)
}

func (b *pngBuilder) raw(p ...byte) { b.data = append(b.data, p...) }

func (b *pngBuilder) bytes() []byte { return b.data }

func buildTestPNG() []byte {
	pb := newPNGBuilder()
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 1)
	binary.BigEndian.PutUint32(ihdr[4:], 1)
	ihdr[8] = 8
	ihdr[9] = 2
	pb.add("IHDR", ihdr)
	pb.add("tEXt", []byte("Author\x00caf\xE9"))
	pb.add("zTXt", append([]byte("Comment\x00\x00"), zlibCompress([]byte("compressed comment"))...))
	pb.add("iTXt", append([]byte("XML:com.adobe.xmp\x00\x00\x00\x00\x00"), []byte(testXMP)...))
	pb.add("iTXt", []byte("Description\x00\x00\x00en\x00Beschreibung\x00hello"))
	pb.add("iCCP", append([]byte("sRGB\x00\x00"), zlibCompress(buildTestICC())...))
	pb.add("eXIf", buildTestTIFF())
	pb.add("abCd", []byte("hello world"))
	pb.add("IDAT", []byte{1, 2, 3, 4, 5, 6, 7, 8})
	pb.add("IEND", nil)
	pb.raw('X', 'Y', 'Z')
	return pb.bytes()
}

// ---------------------------------------------------------------------------
// JPEG
// ---------------------------------------------------------------------------

type jpegBuilder struct{ data []byte }

func newJPEGBuilder() *jpegBuilder {
	return &jpegBuilder{data: []byte{0xFF, 0xD8}}
}

// addSegment 追加一个带长度字段的段，返回数据区偏移。
func (b *jpegBuilder) addSegment(marker byte, payload []byte) int64 {
	b.data = append(b.data, 0xFF, marker)
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(payload)+2))
	b.data = append(b.data, l[:]...)
	off := int64(len(b.data))
	b.data = append(b.data, payload...)
	return off
}

func (b *jpegBuilder) raw(p ...byte) { b.data = append(b.data, p...) }

func (b *jpegBuilder) bytes() []byte { return b.data }

func buildTestJPEG() []byte {
	tiff := buildTestTIFF()
	icc := buildTestICC()
	mid := len(icc) / 2
	irb := buildIRB(0x0404, buildTestIIM())

	jb := newJPEGBuilder()
	jb.addSegment(0xE0, []byte("JFIF\x00\x01\x02\x00\x00\x01\x00\x01\x00\x00"))
	jb.addSegment(0xE1, append([]byte(exifPrefix), tiff...))
	jb.addSegment(0xE1, append([]byte(xmpPrefix), []byte(testXMP)...))
	jb.addSegment(0xE2, append([]byte(iccPrefix+"\x01\x02"), icc[:mid]...))
	jb.addSegment(0xE2, append([]byte(iccPrefix+"\x02\x02"), icc[mid:]...))
	jb.addSegment(0xED, append([]byte(photoshopPrefix), irb...))
	jb.addSegment(0xFE, []byte("hello comment"))
	jb.addSegment(0xDB, []byte{0x00})
	jb.addSegment(0xDA, []byte{1, 1, 0, 0, 63, 0})
	jb.raw(0x12, 0x34, 0xFF, 0x00, 0x56, 0xFF, 0xD0, 0x78, 0xFF, 0x00, 0x9A)
	jb.raw(0xFF, 0xD9)
	jb.raw('T', 'R', 'A', 'I', 'L')
	return jb.bytes()
}

// buildJPEGWithoutEOI 构造 SOS 之后直接到文件尾的 JPEG。
func buildJPEGWithoutEOI() []byte {
	jb := newJPEGBuilder()
	jb.addSegment(0xDA, []byte{1, 1, 0, 0, 63, 0})
	jb.raw(0x12, 0x34, 0xFF, 0x00, 0x56)
	return jb.bytes()
}

// ---------------------------------------------------------------------------
// 元数据夹具
// ---------------------------------------------------------------------------

// buildTestTIFF 构造一个小端 TIFF：IFD0(Make/Orientation/ExifIFD/GPS)、
// ExifIFD(DateTimeOriginal/MakerNote)、GPSIFD、IFD1(缩略图)。
func buildTestTIFF() []byte {
	const (
		ifd0Off    = 8
		ifd0Count  = 4
		ifd1Count  = 2
		exifCount  = 2
		gpsCount   = 2
		makeOff    = ifd0Off + 2 + 12*ifd0Count + 4 // 62
		exifOff    = makeOff + 6                    // 68
		dateOff    = exifOff + 2 + 12*exifCount + 4 // 98
		makerOff   = dateOff + 20                   // 118
		gpsOff     = makerOff + 8                   // 126
		latOff     = gpsOff + 2 + 12*gpsCount + 4   // 156
		ifd1Off    = latOff + 24                    // 180
		thumbOff   = ifd1Off + 2 + 12*ifd1Count + 4 // 210
		thumbBytes = 4
	)
	makeStr := []byte("Canon\x00")
	dateStr := []byte("2024:01:01 12:00:00\x00")
	maker := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	thumb := []byte{0xFF, 0xD8, 0xFF, 0xD9}

	b := make([]byte, thumbOff+thumbBytes)
	copy(b, []byte{'I', 'I', 42, 0, 8, 0, 0, 0})

	entry := func(off int, tag, typ uint16, count, value uint32) {
		le.PutUint16(b[off:], tag)
		le.PutUint16(b[off+2:], typ)
		le.PutUint32(b[off+4:], count)
		le.PutUint32(b[off+8:], value)
	}

	// IFD0
	le.PutUint16(b[ifd0Off:], ifd0Count)
	e := ifd0Off + 2
	entry(e, 0x010F, 2, uint32(len(makeStr)), uint32(makeOff))
	entry(e+12, 0x0112, 3, 1, 1)
	entry(e+24, 0x8769, 4, 1, uint32(exifOff))
	entry(e+36, 0x8825, 4, 1, uint32(gpsOff))
	le.PutUint32(b[ifd0Off+2+12*ifd0Count:], uint32(ifd1Off))
	copy(b[makeOff:], makeStr)

	// ExifIFD
	le.PutUint16(b[exifOff:], exifCount)
	e = exifOff + 2
	entry(e, 0x9003, 2, 20, uint32(dateOff))
	entry(e+12, 0x927C, 7, uint32(len(maker)), uint32(makerOff))
	le.PutUint32(b[exifOff+2+12*exifCount:], 0)
	copy(b[dateOff:], dateStr)
	copy(b[makerOff:], maker)

	// GPSIFD：LatitudeRef 内联 "N\0"，Latitude 3 个 RATIONAL。
	le.PutUint16(b[gpsOff:], gpsCount)
	e = gpsOff + 2
	entry(e, 0x0001, 2, 2, uint32('N'))
	entry(e+12, 0x0002, 5, 3, uint32(latOff))
	le.PutUint32(b[gpsOff+2+12*gpsCount:], 0)
	for i, v := range []uint32{22, 30, 15} {
		le.PutUint32(b[latOff+i*8:], v)
		le.PutUint32(b[latOff+i*8+4:], 1)
	}

	// IFD1：缩略图位置。
	le.PutUint16(b[ifd1Off:], ifd1Count)
	e = ifd1Off + 2
	entry(e, 0x0201, 4, 1, uint32(thumbOff))
	entry(e+12, 0x0202, 4, 1, uint32(len(thumb)))
	le.PutUint32(b[ifd1Off+2+12*ifd1Count:], 0)
	copy(b[thumbOff:], thumb)

	return b
}

func buildTestICC() []byte {
	b := make([]byte, 152)
	binary.BigEndian.PutUint32(b[0:], uint32(len(b)))
	copy(b[4:], "TEST")
	binary.BigEndian.PutUint32(b[8:], 0x04300000)
	copy(b[12:], "mntr")
	copy(b[16:], "RGB ")
	copy(b[20:], "XYZ ")
	binary.BigEndian.PutUint32(b[64:], 0)
	copy(b[36:], "acsp")
	copy(b[80:], "TEST")
	binary.BigEndian.PutUint32(b[128:], 1)
	copy(b[132:], "desc")
	binary.BigEndian.PutUint32(b[136:], 144)
	binary.BigEndian.PutUint32(b[140:], 8)
	return b
}

func buildTestIIM() []byte {
	var b []byte
	add := func(record, dataset byte, value string) {
		b = append(b, 0x1C, record, dataset, byte(len(value)>>8), byte(len(value)))
		b = append(b, value...)
		if len(value)%2 == 1 {
			b = append(b, 0)
		}
	}
	add(2, 5, "Sunset")
	add(2, 80, "Alice")
	add(2, 116, "© 2024 Alice")
	// 二进制 dataset（RasterizedCaption），用于验证 value_hex。
	b = append(b, 0x1C, 2, 125, 0, 3, 0x00, 0x01, 0xFF)
	b = append(b, 0)
	return b
}

func buildIRB(id uint16, data []byte) []byte {
	b := append([]byte("8BIM"), byte(id>>8), byte(id))
	b = append(b, 0, 0) // 空 Pascal 名字，补齐为偶数字节
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(len(data)))
	b = append(b, sz[:]...)
	b = append(b, data...)
	if len(data)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

func zlibCompress(data []byte) []byte {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	_, _ = zw.Write(data)
	_ = zw.Close()
	return buf.Bytes()
}
