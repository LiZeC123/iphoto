package metadata

import "errors"

var (
	// ErrTruncated 表示文件在结构上不完整：签名/长度字段被截断、声明的块长度
	// 超出文件剩余字节、缺少 IEND/EOI 等。容器级错误会直接返回它（可用
	// errors.Is 判断）。
	ErrTruncated = errors.New("metadata: truncated data")

	// ErrUnsupportedFormat 表示文件既不是 PNG 也不是 JPEG。
	ErrUnsupportedFormat = errors.New("metadata: unsupported format")

	// ErrInvalidSignature 表示格式已识别，但签名/魔数不符合规范。
	ErrInvalidSignature = errors.New("metadata: invalid signature")

	// ErrDecompressLimit 表示 zlib 解压输出超过 WithDecompressLimit 设置的上限。
	// 该错误只影响当前块：块仍出现在结构枚举中，并标记解析失败。
	ErrDecompressLimit = errors.New("metadata: decompressed data exceeds limit")
)
