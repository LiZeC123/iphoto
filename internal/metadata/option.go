package metadata

const (
	defaultMaxChunkSize      int64 = 4 << 20  // 4 MiB
	defaultDecompressLimit   int64 = 64 << 20 // 64 MiB
	defaultRawHexLimit             = 4096
	defaultPrintableLimit          = 4096
	defaultMakerNoteHexLimit       = 4096
)

// Handler 接管某个类型码的处理。返回值原样进入报告的 data 字段（任何可被
// encoding/json 序列化的值均可）；返回 error 时该块记为解析失败。
//
// 与内建处理器不同，Handler 收到的是 Walker 产出的原始 Chunk：一个类型码可能
// 承载多种子格式（例如 JPEG 的 APP1 同时承载 EXIF 与 XMP），因此解码工作由
// Handler 自行决定。Raw 为 nil 时表示该块被跳过（超大块），此时无法处理。
type Handler func(Chunk) (any, error)

// Option 配置 Walk / ExtractByType / ExtractAll / ExtractFile 的行为。
type Option func(*config)

type config struct {
	maxChunkSize    int64
	decompressLimit int64
	crcVerify       bool
	printable       bool
	handlers        map[string]Handler
}

func defaultConfig() *config {
	return &config{
		maxChunkSize:    defaultMaxChunkSize,
		decompressLimit: defaultDecompressLimit,
		crcVerify:       true,
		printable:       true,
	}
}

func newConfig(opts []Option) *config {
	cfg := defaultConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}
	return cfg
}

// WithMaxChunkSize 设置数据区读入内存的上限（字节）。超过阈值的块 Raw 为 nil，
// 但仍参与结构枚举。默认 4 MiB。n <= 0 时保持默认值。
func WithMaxChunkSize(n int64) Option {
	return func(c *config) {
		if n > 0 {
			c.maxChunkSize = n
		}
	}
}

// WithDecompressLimit 设置 zlib 解压输出上限（字节），默认 64 MiB。
// n <= 0 时保持默认值。
func WithDecompressLimit(n int64) Option {
	return func(c *config) {
		if n > 0 {
			c.decompressLimit = n
		}
	}
}

// WithCRCVerify 控制是否校验 PNG 块的 CRC，默认 true。校验需要读取块的数据区
// （包括 IDAT），关闭后 Chunk.CRCOK 为 nil。
func WithCRCVerify(v bool) Option {
	return func(c *config) { c.crcVerify = v }
}

// WithPrintableExtraction 控制是否为未识别的块提取可打印字符串，默认 true。
func WithPrintableExtraction(v bool) Option {
	return func(c *config) { c.printable = v }
}

// WithHandler 用 h 覆盖指定类型码的内建处理器。同一类型码多次注册时最后一次生效；
// h 为 nil 时取消已有的覆盖。
func WithHandler(typeCode string, h Handler) Option {
	return func(c *config) {
		if h == nil {
			delete(c.handlers, typeCode)
			return
		}
		if c.handlers == nil {
			c.handlers = make(map[string]Handler)
		}
		c.handlers[typeCode] = h
	}
}
