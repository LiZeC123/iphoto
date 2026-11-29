package metadata

// Report 是 ExtractAll 的统一输出模型，可直接 encoding/json 序列化。
type Report struct {
	Format   string        `json:"format"`
	FileSize int64         `json:"file_size"`
	Chunks   []ReportChunk `json:"chunks"`
	Errors   []ReportError `json:"errors"`
}

// ReportChunk 是报告中的一个块条目。每个块都会出现，无论是否被识别。
//
// recognized_as 为 nil 表示未知块，此时可能出现 raw_hex / printable；
// 识别成功的块出现在 data 中；解析失败时带 error 字段（Raw 仍保留在 Chunk 中）。
type ReportChunk struct {
	Type         string  `json:"type"`
	Offset       int64   `json:"offset"`
	Length       uint32  `json:"length"`
	RecognizedAs *string `json:"recognized_as"`
	Data         any     `json:"data,omitempty"`
	RawHex       string  `json:"raw_hex,omitempty"`
	RawTruncated bool    `json:"raw_truncated,omitempty"`
	Printable    string  `json:"printable,omitempty"`
	Error        string  `json:"error,omitempty"`

	// 仅 PNG 填充。
	CRCOK    *bool `json:"crc_ok,omitempty"`
	Critical *bool `json:"critical,omitempty"`
}

// ReportError 是非致命错误：单个块的解析/解压失败、结构性提示等。
// 顺序与块顺序一致。
type ReportError struct {
	ChunkOffset int64  `json:"chunk_offset"`
	Stage       string `json:"stage"`
	Message     string `json:"message"`
}

// ExifData 是 EXIF（TIFF 结构）的解析结果。未找到的子 IFD 为 null。
type ExifData struct {
	ByteOrder  string         `json:"byte_order"`
	IFD0       map[string]any `json:"ifd0"`
	ExifIFD    map[string]any `json:"exif_ifd"`
	GPSIFD     map[string]any `json:"gps_ifd"`
	InteropIFD map[string]any `json:"interop_ifd"`
	IFD1       map[string]any `json:"ifd1,omitempty"`
	MakerNote  *MakerNoteData `json:"makernote,omitempty"`
	Thumbnail  *ThumbnailData `json:"thumbnail,omitempty"`
}

// MakerNoteData 保留 MakerNote 的原始字节（十六进制，最多 4096 字节）。
type MakerNoteData struct {
	Length       int    `json:"length"`
	RawHex       string `json:"raw_hex"`
	RawTruncated bool   `json:"raw_truncated,omitempty"`
}

// ThumbnailData 是 IFD1 中缩略图的位置。偏移是文件内的绝对偏移。
type ThumbnailData struct {
	Offset int64 `json:"offset"`
	Length int   `json:"length"`
}

// XMPData 是 XMP packet 的定位结果：只保留原始 XML，不做 RDF 解析。
type XMPData struct {
	Encoding     string `json:"encoding"`
	PacketLength int    `json:"packet_length"`
	XML          string `json:"xml"`
}

// ICCData 是 ICC profile 的 header + tag table。
type ICCData struct {
	Header   ICCHeader `json:"header"`
	Tags     []ICCTag  `json:"tags"`
	Segments int       `json:"segments,omitempty"`
}

// ICCHeader 是 ICC profile 128 字节 header 中的可读字段。
type ICCHeader struct {
	ProfileSize     uint32 `json:"profile_size"`
	CMM             string `json:"cmm"`
	Version         string `json:"version"`
	DeviceClass     string `json:"device_class"`
	ColorSpace      string `json:"color_space"`
	PCS             string `json:"pcs"`
	RenderingIntent uint32 `json:"rendering_intent"`
	Creator         string `json:"creator"`
}

// ICCTag 是 tag table 中的一项，内容不解码。
type ICCTag struct {
	Signature string `json:"signature"`
	Offset    uint32 `json:"offset"`
	Size      uint32 `json:"size"`
}

// IPTCData 是 IPTC IIM 数据集列表。
type IPTCData struct {
	Datasets []IPTCDataset `json:"datasets"`
}

// IPTCDataset 是一个 IIM dataset。文本用 value，二进制用 value_hex。
type IPTCDataset struct {
	Record   int    `json:"record"`
	Dataset  int    `json:"dataset"`
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Length   int    `json:"length"`
	Value    string `json:"value,omitempty"`
	ValueHex string `json:"value_hex,omitempty"`
}

// PNGTextData 是 tEXt / zTXt / iTXt 的统一结果。
type PNGTextData struct {
	Keyword           string `json:"keyword"`
	Text              string `json:"text"`
	Compressed        bool   `json:"compressed"`
	LanguageTag       string `json:"language_tag,omitempty"`
	TranslatedKeyword string `json:"translated_keyword,omitempty"`
}

// COMData 是 JPEG COM 段的文本注释。
type COMData struct {
	Text     string `json:"text"`
	Encoding string `json:"encoding"`
}

func strPtr(s string) *string { return &s }
