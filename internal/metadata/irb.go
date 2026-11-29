package metadata

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"
)

type irbBlock struct {
	ID   uint16
	Name string
	Data []byte
}

// parsePhotoshopIRB 解析 Photoshop Image Resource Block 序列：
// "8BIM" + resource_id(2) + pascal_string(变长, 偶数对齐) + size(4) + data(偶数对齐)。
func parsePhotoshopIRB(data []byte) ([]irbBlock, error) {
	var blocks []irbBlock
	pos := 0
	for pos < len(data) {
		if len(data)-pos < 8 {
			// 末尾不足一个 IRB 头，视为填充。
			break
		}
		if string(data[pos:pos+4]) != "8BIM" {
			return blocks, fmt.Errorf("irb: bad signature at offset %d", pos)
		}
		id := binary.BigEndian.Uint16(data[pos+4 : pos+6])
		pos += 6

		if pos >= len(data) {
			return blocks, fmt.Errorf("%w: irb: truncated name", ErrTruncated)
		}
		nameLen := int(data[pos])
		if pos+1+nameLen > len(data) {
			return blocks, fmt.Errorf("%w: irb: truncated name", ErrTruncated)
		}
		name := string(data[pos+1 : pos+1+nameLen])
		pos += 1 + nameLen
		if (1+nameLen)%2 == 1 {
			pos++
		}
		if pos+4 > len(data) {
			return blocks, fmt.Errorf("%w: irb: truncated size", ErrTruncated)
		}
		size := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		pos += 4
		if size < 0 || size > len(data)-pos {
			return blocks, fmt.Errorf("%w: irb: resource 0x%04X declares %d bytes", ErrTruncated, id, size)
		}
		blocks = append(blocks, irbBlock{ID: id, Name: name, Data: data[pos : pos+size]})
		pos += size
		if size%2 == 1 {
			pos++
		}
	}
	return blocks, nil
}

type iimDataset struct {
	Record  int
	Dataset int
	Data    []byte
}

// parseIIM 解析 IPTC IIM：0x1C + record(1) + dataset(1) + length(2, BE) + data。
// 兼容 IIM 的扩展长度形式（length 高位为 1 时，低 15 位表示后续长度字节数）。
func parseIIM(data []byte) ([]iimDataset, error) {
	var out []iimDataset
	pos := 0
	for pos < len(data) {
		if data[pos] == 0 { // 尾部 0 填充
			pos++
			continue
		}
		if data[pos] != 0x1C {
			return out, fmt.Errorf("iptc: expected 0x1C at offset %d, got 0x%02X", pos, data[pos])
		}
		if pos+5 > len(data) {
			return out, fmt.Errorf("%w: iptc: truncated dataset header", ErrTruncated)
		}
		record := int(data[pos+1])
		dataset := int(data[pos+2])
		length := int(binary.BigEndian.Uint16(data[pos+3 : pos+5]))
		pos += 5
		if length&0x8000 != 0 {
			n := length & 0x7FFF
			if n < 1 || n > 4 || pos+n > len(data) {
				return out, fmt.Errorf("%w: iptc: invalid extended length", ErrTruncated)
			}
			length = 0
			for i := 0; i < n; i++ {
				length = length<<8 | int(data[pos+i])
			}
			pos += n
		}
		if length < 0 || length > len(data)-pos {
			return out, fmt.Errorf("%w: iptc: dataset %d:%d declares %d bytes", ErrTruncated, record, dataset, length)
		}
		out = append(out, iimDataset{Record: record, Dataset: dataset, Data: data[pos : pos+length]})
		pos += length
		if length%2 == 1 && pos < len(data) && data[pos] == 0 {
			pos++
		}
	}
	return out, nil
}

// iptcFromIRB 从 Photoshop IRB 数据区中取出 IPTC IIM（resource 0x0404）并解析。
func iptcFromIRB(data []byte) (*IPTCData, error) {
	blocks, err := parsePhotoshopIRB(data)
	var iim []byte
	for _, b := range blocks {
		if b.ID == 0x0404 {
			iim = b.Data
			break
		}
	}
	if iim == nil {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("irb: no IPTC IIM resource (0x0404)")
	}
	datasets, iimErr := parseIIM(iim)
	out := &IPTCData{Datasets: make([]IPTCDataset, 0, len(datasets))}
	for _, ds := range datasets {
		entry := IPTCDataset{
			Record:  ds.Record,
			Dataset: ds.Dataset,
			ID:      fmt.Sprintf("%d:%02d", ds.Record, ds.Dataset),
			Name:    iptcDatasetName(ds.Record, ds.Dataset),
			Length:  len(ds.Data),
		}
		if isTextDataset(ds.Data) {
			entry.Value = string(ds.Data)
		} else {
			entry.ValueHex = hexString(ds.Data)
		}
		out.Datasets = append(out.Datasets, entry)
	}
	if iimErr != nil {
		return out, iimErr
	}
	return out, err
}

func isTextDataset(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range b {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

// iptcDatasetName 返回常见 IIM dataset 的语义名。
func iptcDatasetName(record, dataset int) string {
	switch record {
	case 1:
		switch dataset {
		case 0:
			return "ModelVersion"
		case 90:
			return "CodedCharacterSet"
		}
	case 2:
		switch dataset {
		case 0:
			return "RecordVersion"
		case 5:
			return "ObjectName"
		case 7:
			return "EditStatus"
		case 10:
			return "Urgency"
		case 15:
			return "Category"
		case 20:
			return "SupplementalCategories"
		case 22:
			return "FixtureIdentifier"
		case 25:
			return "Keywords"
		case 30:
			return "ReleaseDate"
		case 35:
			return "ReleaseTime"
		case 40:
			return "SpecialInstructions"
		case 45:
			return "ReferenceService"
		case 47:
			return "ReferenceDate"
		case 50:
			return "ReferenceNumber"
		case 55:
			return "DateCreated"
		case 60:
			return "TimeCreated"
		case 62:
			return "DigitalCreationDate"
		case 63:
			return "DigitalCreationTime"
		case 65:
			return "OriginatingProgram"
		case 70:
			return "ProgramVersion"
		case 75:
			return "ObjectCycle"
		case 80:
			return "Byline"
		case 85:
			return "BylineTitle"
		case 90:
			return "City"
		case 92:
			return "SubLocation"
		case 95:
			return "ProvinceState"
		case 100:
			return "CountryCode"
		case 101:
			return "CountryName"
		case 103:
			return "OriginalTransmissionReference"
		case 105:
			return "Headline"
		case 110:
			return "Credit"
		case 115:
			return "Source"
		case 116:
			return "CopyrightNotice"
		case 118:
			return "Contact"
		case 120:
			return "CaptionAbstract"
		case 122:
			return "WriterEditor"
		case 125:
			return "RasterizedCaption"
		case 130:
			return "ImageType"
		case 131:
			return "ImageOrientation"
		case 135:
			return "LanguageIdentifier"
		}
	}
	return ""
}
