// Package metadata 从 PNG / JPEG 文件中提取容器结构与已知元数据（EXIF、XMP、ICC、
// IPTC IIM、PNG 文本块），并输出统一的可序列化报告。
//
// 库是只读的：不修改输入，不做写入/编辑。PNG 的 chunk 与 JPEG 的 segment 被统一为
// Chunk，语义层对来源格式无感知。
package metadata

// Format 是容器格式。
type Format string

const (
	// FormatPNG 表示 PNG 容器。
	FormatPNG Format = "png"
	// FormatJPEG 表示 JPEG 容器。
	FormatJPEG Format = "jpeg"
	// FormatUnknown 表示无法识别的格式。
	FormatUnknown Format = "unknown"
)

// Chunk 是容器层切出的一个条目：PNG 的 chunk 与 JPEG 的 segment 统一为此结构。
type Chunk struct {
	// Type 是条目类型：PNG 为 4 字节类型码，如 "IHDR"、"tEXt"；JPEG 为
	// "APP1"、"COM"、"SOS" 等规范缩写，未知 marker 形如 "FF9A"。
	// 两种格式都可能出现合成的 "TRAILING"。
	Type string

	// Offset 是数据区在文件中的绝对偏移（不含长度字段/类型码/CRC）。
	// 对于 SOI/EOI 这类没有数据区的段，Offset 指向 marker 之后的位置。
	Offset int64

	// Length 是数据区长度（不含类型码/长度字段本身/CRC）。
	Length uint32

	// Raw 是数据区原始字节。nil 表示该块被有意跳过（PNG 的 IDAT，或长度超过
	// WithMaxChunkSize 的块），此时 Length/Offset 仍然有效；零长度块返回非 nil
	// 的空切片以区别于"跳过"。
	Raw []byte

	// CRCOK 仅对 PNG 有意义：true/false 表示 CRC 校验结果，nil 表示未校验
	// （关闭了 WithCRCVerify）或格式无此概念（JPEG、TRAILING）。
	CRCOK *bool

	// Critical 仅对 PNG 有意义：按类型码首字母大小写判定。TRAILING 为 nil。
	Critical *bool
}

// Skipped 报告该块的数据区是否被有意跳过（Raw 为 nil）。
func (c Chunk) Skipped() bool { return c.Raw == nil }
