# 图片元数据提取库 技术方案（v1）

## 1. 背景与目标

构建一个 Go 库，从 **PNG** 和 **JPEG** 文件中提取元数据与容器结构信息，供其他 Go 程序直接集成调用。

**核心目标**

- 按已知规范提取元数据：EXIF、XMP、ICC Profile、IPTC IIM、PNG 文本块。
- 结构枚举：列出容器内**所有**块/段的类型、偏移、长度，包括未知条目。
- 按类型码提取任意块的原始字节，作为自定义模式的入口。
- 对未知块提供可打印字符串呈现，辅助人工判断。
- 只读，不修改输入。

**明确不做**

- 不支持 PNG/JPEG 以外的格式，且远期不计划扩展。
- 不做 XMP 的 RDF/XML 语义解析、ICC tag 的内容解码、EXIF MakerNote 的厂商语义解析。
- 不做写入/编辑。
- 不追求对抗恶意样本的完备性，只做防崩溃、防无限循环的有限校验。

---

## 2. 总体架构

```
┌─────────────────────────────────────────────┐
│  公开 API (pkg/metadata)                     │
│  Detect / Walk / Extract / ExtractAll       │
└──────────────────┬──────────────────────────┘
                   │
┌──────────────────▼──────────────────────────┐
│  容器层 (walker)                             │
│  线性块序列遍历：png.Walker / jpeg.Walker     │
│  统一输出 Chunk{Type, Offset, Length, Raw}   │
└──────────────────┬──────────────────────────┘
                   │
┌──────────────────▼──────────────────────────┐
│  解码层 (decode)                             │
│  自动处理：zlib 解压、Latin-1→UTF-8、         │
│  多段 ICC 拼接、Photoshop IRB 解包            │
└──────────────────┬──────────────────────────┘
                   │
┌──────────────────▼──────────────────────────┐
│  语义层 (meta)                               │
│  exif/ xmp/ icc/ iptc/ pngtext               │
│  各自输入原始字节，输出结构化字段             │
└──────────────────┬──────────────────────────┘
                   │
┌──────────────────▼──────────────────────────┐
│  报告层 (report)                             │
│  统一 JSON 模型                              │
└─────────────────────────────────────────────┘
```

关键设计：**容器层只负责"切块"，不负责"理解块"**。PNG 和 JPEG 的 Walker 输出完全同构的 `Chunk`，语义层对来源格式无感知。

---

## 3. 容器层

### 3.1 统一抽象

```go
// Chunk 是容器层切出的一个条目，PNG 的 chunk 与 JPEG 的 segment 统一为此结构。
type Chunk struct {
    Type   string // PNG: "IHDR"/"tEXt"/"abCd"；JPEG: "APP1"/"COM"/"SOS" 等
    Offset int64  // 数据区在文件中的绝对偏移
    Length uint32 // 数据区长度（不含类型码/长度字段本身/CRC）
    Raw    []byte // 数据区原始字节（v1 直接读入内存，见 3.4）
    // 以下为可选元信息，零值表示不适用
    CRCOK  *bool  // 仅 PNG 有意义；nil 表示未校验或格式无此概念
    Critical *bool // 仅 PNG 有意义（类型码首字母大小写）
}

type Walker interface {
    Walk(ctx context.Context, fn func(Chunk) error) error
}
```

`fn` 返回非 nil 错误时立即终止遍历并向上传递。遍历过程中周期性检查 `ctx.Err()`。

### 3.2 PNG Walker

解析流程：

1. 校验 8 字节签名 `89 50 4E 47 0D 0A 1A 0A`。
2. 循环：读 `Length(4, BE) + Type(4) + Data(Length) + CRC(4)`。
3. 用 `io.ReaderAt` 按 `offset/length` 读取 Data，不 seek 跳过。
4. `CRCOK` 按需计算（默认开启，可用选项关闭）。
5. 遇到 `IEND` 后检查 trailing data：若 `IEND` 之后仍有字节，产出一个 `Type: "TRAILING"` 的合成 Chunk，`Offset` 指向 IEND 结束位置。
6. 长度字段上界检查：`Length > 文件剩余字节数` 时报错终止，不 panic。

PNG 块类型码的 `Critical` 按首字母大小写填充；`TRAILING` 合成块 `Critical = nil`。

### 3.3 JPEG Walker

JPEG 没有长度前缀的顶层容器，遍历需要处理 marker 语义：

1. 校验 SOI：`FF D8`。
2. 循环读取 marker：
   - 跳过 marker 之间的填充 `FF` 字节。
   - 读 marker 字节，按 JPEG 规范分类：
     - **无长度段**：`SOI`、`EOI`、`RST0`–`RST7`、`TEM`，不产出 Chunk（或产出零长度 Chunk，视实现简洁性而定）。
     - **有长度段**：其余全部，读 `Length(2, BE)`，数据区长度 = `Length - 2`。
   - **`SOS` 特殊处理**：读到 `SOS` 后，其后是熵编码图像数据，没有长度字段，需要**扫描到下一个合法 marker** 才能继续遍历。扫描时处理：
     - `FF 00` 是字节填充，跳过；
     - `FF D0`–`FF D7` 是 RST marker，跳过；
     - 其余 `FF xx` 视为下一个 marker 的开始。
   - **`EOI` 终止遍历**；`EOI` 之后若有字节，产出 `Type: "TRAILING"` 合成 Chunk。
3. 段类型码命名：`APP0`–`APP15`（`FF E0`–`FF EF`）、`COM`（`FF FE`）、`DQT`/`DHT`/`SOF0`/`SOS` 等按规范缩写。未知 marker 用 `"FF%02X"` 格式。

**已知元数据段的多路复用**：`APP1` 同时承载 EXIF 和 XMP，`APP13` 承载 Photoshop IRB（内含 IPTC），`APP2` 承载 ICC。Walker 本身不区分，只在 Chunk 里保留 `APPn` 类型码；由语义层按段首标识符分派（见 5.4）。

**多段 ICC**：`APP2` 可能被分割为多个段，每段数据区格式为 `"ICC_PROFILE\0" + seq(1) + total(1) + 数据`。语义层负责按 `seq` 排序并拼接，Walker 不做处理。

### 3.4 内存策略

简单优先：每个 Chunk 的 `Raw` 直接读入内存。理由：

- 元数据段通常很小（几十字节到几百 KB）。
- 唯一可能很大的是 JPEG 的 `SOS` 之前的 `DHT`/`DQT` 和 `SOS` 之后的熵编码数据——但 `SOS` 之后的熵编码数据**不产出 Chunk**（只扫描 marker），`DHT`/`DQT` 通常在几十 KB 量级。
- 图片像素数据在 PNG 的 `IDAT` 中可能很大。对 `IDAT` 做特殊处理：**不读取数据区，只产出 `Chunk{Type:"IDAT", Offset, Length, Raw:nil}`**，并在文档中标注 `Raw` 为 nil 表示"按需跳过"。同理，JPEG 中长度超过阈值（如 4MB）的段也置 `Raw:nil`，避免结构枚举时把整张图读进内存。

提供一个选项 `WithMaxChunkSize(n int64)`，超过阈值的块 `Raw` 为 nil；默认阈值 4MB。

---

## 4. 自动处理规则

解码层对特定块自动做"已知格式的处理"，结果以**处理后的字节**交给语义层。规则清单极短：

| 来源块      | 处理                         | 说明                                                            |
| ----------- | ---------------------------- | --------------------------------------------------------------- |
| PNG `zTXt`  | zlib 解压                    | 数据区首字节为压缩方法（仅 0），其后为 zlib 流                  |
| PNG `iTXt`  | 按压缩标志决定是否 zlib 解压 | 结构：keyword\0 compFlag compMethod langTag\0 translated\0 text |
| PNG `iCCP`  | zlib 解压                    | 结构：profileName\0 compMethod + zlib 流                        |
| PNG `tEXt`  | Latin-1 → UTF-8 转码         | 文本本身不压缩                                                  |
| JPEG 所有段 | 无自动解压                   | JPEG 元数据段均为原始字节                                       |
| ICC Profile | 不解压内部 tag               | v1 只解 header + tag table                                      |

**解压保护**：zlib 解压设输出上限（默认 64MB，可配置），超限报错终止该块处理，不影响其他块。

**处理失败降级**：自动处理失败时不丢弃该块，`Chunk` 照常出现在结构枚举中，`recognized_as` 标记为失败原因，`Raw` 保留原始（未解压）字节。

---

## 5. 语义层

### 5.1 分派规则

语义层遍历 Walker 产出的 Chunk，按 `(格式, Type, 段首标识符)` 分派：

**PNG**

| Type          | 条件                           | 处理器                                               |
| ------------- | ------------------------------ | ---------------------------------------------------- |
| `eXIf`        | —                              | exif（数据区为 TIFF 结构，**不含** `Exif\0\0` 前缀） |
| `iTXt`        | keyword == `XML:com.adobe.xmp` | xmp（取 text 部分原始 XML）                          |
| `tEXt`/`iTXt` | 其他                           | pngtext（keyword + text 键值对）                     |
| `iCCP`        | —                              | icc                                                  |
| 其他          | —                              | 不处理，保留在结构枚举中                             |

**JPEG**

| Type    | 段首标识符                         | 处理器                                    |
| ------- | ---------------------------------- | ----------------------------------------- |
| `APP1`  | `"Exif\0\0"`                       | exif（跳过 6 字节前缀，其后为 TIFF 结构） |
| `APP1`  | `"http://ns.adobe.com/xap/1.0/\0"` | xmp（跳过前缀，取原始 XML）               |
| `APP2`  | `"ICC_PROFILE\0"`                  | icc（先按 3.3 的多段规则拼接）            |
| `APP13` | `"Photoshop 3.0\0"`                | iptc（先解 Photoshop IRB，再取 IPTC IIM） |
| `COM`   | —                                  | 作为文本注释输出                          |

XMP 的定位**严格按规范标识符匹配，不做内容嗅探**。若 XMP packet 出现在非规范位置（如 PNG 的 `tEXt`），它仍会出现在结构枚举中，用户可通过 `ExtractByType` 取原始字节自行处理。这是"库层面保留自定义自由度"的具体体现。

### 5.2 EXIF

输入是 TIFF 结构字节。处理范围：

- 字节序标识 `II`/`MM`，魔数 `42`，IFD0 偏移。
- 遍历 IFD0 的标签；识别 `ExifIFD`（`0x8769`）、`GPSIFD`（`0x8825`）、`InteropIFD`（`0xA005`）指针并递归解析（**这是唯一的递归点，深度上限 4**）。
- 标签值按 TIFF 类型（BYTE/ASCII/SHORT/LONG/RATIONAL/SBYTE/UNDEFINED/SSHORT/SLONG/SRATIONAL/FLOAT/DOUBLE）解码。
- 常见标签映射到语义名（`Make`、`Model`、`DateTimeOriginal`、`GPSLatitude` 等），未知标签输出 `Tag_0xXXXX`。
- **MakerNote**（`0x927C`）：不解析，输出 `{raw_hex, length}`。
- **缩略图**：IFD1 若存在，提取其 JPEG 数据为 `{offset, length, raw_bytes}`，不进一步解析。
- 偏移越界、类型非法、count 导致溢出时，该 IFD 标记为解析失败，不 panic。

### 5.3 XMP

只做两件事：

1. 定位 packet，返回**原始 XML 字符串**（含 `<?xpacket ...?>` 包裹）。
2. 记录 `encoding`（UTF-8/UTF-16 由 BOM 判断）和 `packet_length`。

不做 RDF 解析、不做命名空间展开、不做字段抽取。调用方拿到 XML 字符串后自行用 `encoding/xml` 或第三方 RDF 库处理。

### 5.4 ICC

- 解析 128 字节 header：`profile_size`、`cmm`、`version`、`device_class`、`color_space`、`pcs`、`rendering_intent`、`creator`。
- 解析 tag table：tag 数量、每个 tag 的 signature / offset / size。
- tag 内容**不解码**，输出 `{signature, offset, size}` 列表。
- 对 `desc`、`cprt` 这类文本类 tag 可选择性输出可打印前缀，作为可选增强，v1 不做。

### 5.5 IPTC IIM

- 先解 Photoshop IRB：`"8BIM" + resource_id(2) + pascal_string(变长, 偶数对齐) + size(4) + data(偶数对齐)`。
- 取 `resource_id == 0x0404` 的 IRB 数据，即 IPTC IIM。
- IIM 是 `0x1C + record(1) + dataset(1) + length(2, BE) + data` 的序列。按 record/dataset 输出键值，常见 dataset（`2:05` ObjectName、`2:80` Byline、`2:116` Copyright）映射语义名。

### 5.6 PNG 文本块

`tEXt`/`zTXt`/`iTXt` 统一输出 `{keyword, text, compressed bool}`。`iTXt` 额外输出 `language_tag` 和 `translated_keyword`。keyword 按规范限制为 1–79 字节 Latin-1，超限或含 `\0` 视为异常但照常输出。

---

## 6. 自定义逻辑自由度

库层面提供三层自由度，不引入配置系统或脚本引擎：

**第一层：结构枚举回调**

```go
err := metadata.Walk(ctx, r, func(c metadata.Chunk) error {
    if c.Type == "abCd" {
        // 用户自行处理 c.Raw
    }
    return nil
})
```

**第二层：按类型提取**

```go
// 返回所有匹配类型码的数据区（已做自动处理）
datas, err := metadata.ExtractByType(ctx, r, "zTXt")
```

**第三层：接管某个类型的处理**

```go
// 用户提供处理器，优先于内建语义层
err := metadata.ExtractAll(ctx, r, metadata.WithHandler("APP1", myHandler))
```

`WithHandler` 的 `myHandler` 签名为 `func(Chunk) (any, error)`，返回值原样放进 JSON 输出的 `data` 字段。内建处理器只是默认注册的一组 `Handler`，用户可覆盖。

---

## 7. 公开 API

```go
package metadata

// 格式检测（魔数），返回 FormatPNG / FormatJPEG / FormatUnknown
func Detect(r io.ReaderAt) (Format, error)

// 结构枚举：遍历所有块，包括未知块
func Walk(ctx context.Context, r io.ReaderAt, fn func(Chunk) error) error

// 按类型码提取，返回所有匹配块的数据区（已自动处理）
func ExtractByType(ctx context.Context, r io.ReaderAt, typeCode string) ([][]byte, error)

// 完整提取：结构枚举 + 已知元数据解析，返回报告
func ExtractAll(ctx context.Context, r io.ReaderAt, opts ...Option) (*Report, error)

// 便捷入口：从文件路径
func ExtractFile(ctx context.Context, path string, opts ...Option) (*Report, error)
```

**Option**

- `WithMaxChunkSize(n int64)`：超过此大小的块 `Raw` 置 nil，默认 4MB。
- `WithDecompressLimit(n int64)`：zlib 解压输出上限，默认 64MB。
- `WithCRCVerify(bool)`：是否校验 PNG CRC，默认 true。
- `WithPrintableExtraction(bool)`：是否为未知块提取可打印字符串，默认 true。
- `WithHandler(typeCode string, h Handler)`：覆盖指定类型的处理器。

**错误模型**

- 容器级致命错误（签名错误、长度越界导致无法继续）：返回 error，`Report` 为 nil。
- 单个块/单个元数据解析失败：不中断，记入 `Report.Errors[]`，该条目 `recognized_as` 标记失败原因。
- `ctx` 取消：返回 `ctx.Err()`。

---

## 8. 输出模型

```json
{
  "format": "jpeg",
  "file_size": 123456,
  "chunks": [
    {
      "type": "APP1",
      "offset": 2,
      "length": 4096,
      "recognized_as": "exif",
      "data": {
        "byte_order": "II",
        "ifd0": { "Make": "Canon", "Model": "EOS R5" },
        "exif_ifd": { "DateTimeOriginal": "2024:01:01 12:00:00" },
        "gps_ifd": null,
        "makernote": { "length": 1024, "raw_hex": "..." },
        "thumbnail": { "offset": 8192, "length": 2048 }
      }
    },
    {
      "type": "APP1",
      "offset": 4100,
      "length": 512,
      "recognized_as": "xmp",
      "data": {
        "encoding": "utf-8",
        "xml": "<?xpacket begin=...?>..."
      }
    },
    {
      "type": "APP2",
      "offset": 4614,
      "length": 300,
      "recognized_as": "icc",
      "data": {
        "header": { "version": "4.3.0", "color_space": "RGB ", "pcs": "XYZ " },
        "tags": [ { "signature": "desc", "offset": 128, "size": 64 } ]
      }
    },
    {
      "type": "AB12",
      "offset": 5000,
      "length": 64,
      "recognized_as": null,
      "raw_hex": "00010203...",
      "printable": "some text..."
    }
  ],
  "errors": [
    { "chunk_offset": 6000, "stage": "exif", "message": "IFD offset out of bounds" }
  ]
}
```

约定：

- 每个块都出现在 `chunks` 中，无论是否识别。
- `recognized_as` 为 null 表示未知块；`data` 与 `raw_hex`/`printable` 互斥出现。
- `printable` 为从原始字节中提取的连续可打印 ASCII 片段，用 `\n` 连接；无片段时省略该字段。
- PNG 的块额外有 `crc_ok` 和 `critical` 字段；JPEG 无。
- `errors` 收集非致命错误，顺序与块顺序一致。

---

## 9. 校验与错误处理

**做**

- 所有长度/偏移字段做上界检查，与文件实际大小比对，越界即报错。
- EXIF IFD 递归深度上限 4，已访问偏移集合防循环。
- zlib 解压输出上限。
- 文件截断时返回明确的 `ErrTruncated`，不 panic。
- JPEG `SOS` 后扫描 marker 时，若到文件尾仍未找到 `EOI`，产出 `TRAILING` 块并记入 `errors`。

**不做**

- 不校验 JPEG 熵编码数据的完整性。
- 不对 EXIF 标签值做语义合法性校验（如日期格式）。
- 不做对抗恶意构造的完备性测试。

---

## 10. 目录结构

```
metadata/
  detect.go             魔数检测
  chunk.go              Chunk 定义
  walk.go               公开 Walk / ExtractByType
  extract.go            ExtractAll / ExtractFile
  option.go
  report.go             Report 与 JSON 模型
  internal/
    walker/
      png/walker.go
      jpeg/walker.go
    decode/
      zlib.go           解压封装 + 上限
      latin1.go
      irb.go            Photoshop IRB 解包
      iccjoin.go        多段 ICC 拼接
    meta/
      exif/ifd.go       标签解码
      exif/tags.go      常见标签映射
      xmp/packet.go
      icc/header.go
      icc/tags.go
      iptc/iim.go
      pngtext/text.go
    printable/
      extract.go        可打印字符串提取
```

---

## 11. 测试策略

- **黄金文件测试**：对每种已知元数据构造最小 JPEG/PNG 样本（可用手工十六进制构造 + 真实相机/软件产物各一份），断言 `ExtractAll` 的 JSON 输出。
- **交叉验证**：对真实图片，与 `exiftool -json -n` 的输出做字段级比对（仅比对已实现字段）。
- **结构枚举测试**：对包含未知块、trailing data、截断文件、零长度块、超大长度声明的样本，断言不 panic 且错误可区分。
- **JPEG marker 扫描测试**：构造 `SOS` 后含 `FF00` 填充、`RST` marker、非标准 marker 的样本，验证遍历不跑偏。
- **解压保护测试**：构造 zlib 炸弹样本（小输入大输出），断言触发上限并降级。
- **fuzz**：对 `Walk` 和 `ExtractAll` 做 Go fuzz，目标是**不 panic**，不追求语义正确。

---

## 12. 实施分期

| 阶段   | 内容                                                                                           | 交付                         |
| ------ | ---------------------------------------------------------------------------------------------- | ---------------------------- |
| **P1** | `Chunk`/`Walker` 抽象、PNG Walker、JPEG Walker（含 SOS 扫描）、`Detect`、`Walk`、结构枚举 JSON | 可列出任意 PNG/JPEG 的所有块 |
| **P2** | 解码层（zlib、Latin-1、IRB、ICC 拼接）、`ExtractByType`                                        | 自定义模式可用               |
| **P3** | EXIF IFD 解析（含子 IFD、缩略图、MakerNote 原始输出）                                          | 最大单块工作量               |
| **P4** | XMP packet 提取、ICC header/tag list、IPTC IIM、PNG 文本块                                     | 已知元数据完整               |
| **P5** | `WithHandler`、可打印字符串、校验开关、fuzz 与黄金测试补齐                                     | v1 完成                      |

P1 和 P2 之间无依赖，可并行；P3 是唯一需要认真排期的部分。

---

## 13. 关键取舍记录

| 决策       | 选择                             | 理由                                    |
| ---------- | -------------------------------- | --------------------------------------- |
| 容器抽象   | 单一 `Chunk` + 两个 Walker       | 两种格式都是线性序列，无需树/递归抽象   |
| 自定义模式 | 回调 + 按类型提取 + Handler 覆盖 | 库形态只服务 Go 调用方，不需要配置/脚本 |
| XMP        | 只返回原始 XML                   | 语义解析是调用方的事，库不替用户做 RDF  |
| ICC tag    | 只列 offset/size                 | 语义解码收益低、成本高                  |
| MakerNote  | 原始字节                         | 厂商碎片化，v1 不做                     |
| 大块       | 超阈值 `Raw=nil`                 | 结构枚举不应把整图读进内存              |
| 校验       | 长度上界 + 深度/解压上限         | 防意外崩溃，不对抗恶意样本              |

