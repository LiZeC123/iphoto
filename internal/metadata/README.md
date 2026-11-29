# internal/metadata

只读的 PNG / JPEG 元数据与容器结构提取库。设计文档见 [DEV.md](./DEV.md)。

- 输入 `io.ReaderAt`（或文件路径），输出 `Report`（可直接 `encoding/json` 序列化）。
- 提取 EXIF、XMP、ICC Profile、IPTC IIM、PNG 文本块；枚举容器内**所有**块，包括未知块。
- 不修改输入、不写回、不做 XMP RDF 解析 / ICC tag 内容解码 / MakerNote 厂商语义解析。
- 只支持 PNG 与 JPEG；不依赖第三方库。

## 快速使用

```go
import "iphoto/internal/metadata"

rep, err := metadata.ExtractFile(ctx, "/path/to/photo.jpg")
if err != nil {
    // 容器级错误：签名错误、长度越界、格式不支持、ctx 取消
}
b, _ := json.MarshalIndent(rep, "", "  ")
fmt.Println(string(b))
```

结构枚举（含未知块）：

```go
err := metadata.Walk(ctx, r, func(c metadata.Chunk) error {
    fmt.Println(c.Type, c.Offset, c.Length, c.Skipped())
    return nil
}, metadata.WithCRCVerify(false))
```

按类型取“已自动处理”的数据：

```go
texts, err := metadata.ExtractByType(ctx, r, "zTXt")    // 解压后的文本
tiff, err := metadata.ExtractByType(ctx, r, "APP1")     // Exif→TIFF 字节，XMP→XML 字节
profile, err := metadata.ExtractByType(ctx, r, "APP2")  // 多段 ICC 已拼接
```

接管某个类型码：

```go
rep, err := metadata.ExtractAll(ctx, r,
    metadata.WithHandler("APP1", func(c metadata.Chunk) (any, error) {
        return map[string]any{"size": len(c.Raw), "prefix": string(c.Raw[:6])}, nil
    }),
)
```

`Handler` 拿到的是 Walker 产出的**原始 Chunk**（一个类型码可能承载多种子格式，例如 `APP1` 同时有 EXIF 与 XMP），返回值原样放进该块的 `data`，`recognized_as` 记为 `"custom"`。

## 报告模型

```json
{
  "format": "jpeg",
  "file_size": 51234,
  "chunks": [
    {
      "type": "APP1",
      "offset": 6,
      "length": 4096,
      "recognized_as": "exif",
      "data": {
        "byte_order": "II",
        "ifd0": { "Make": "Canon", "Model": "EOS R5" },
        "exif_ifd": { "DateTimeOriginal": "2024:01:01 12:00:00" },
        "gps_ifd": null,
        "interop_ifd": null,
        "makernote": { "length": 1024, "raw_hex": "..." },
        "thumbnail": { "offset": 8192, "length": 2048 }
      }
    },
    {
      "type": "APP2",
      "offset": 4200,
      "length": 300,
      "recognized_as": "icc",
      "data": {
        "header": { "version": "4.3.0", "color_space": "RGB ", "pcs": "XYZ " },
        "tags": [ { "signature": "desc", "offset": 128, "size": 64 } ],
        "segments": 2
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
  "errors": []
}
```

约定：

- 每个块都出现在 `chunks` 中，无论是否识别。
- `recognized_as` 为 `null` 表示未知块；未知块给 `raw_hex`（默认最多 4096 字节，超出时 `raw_truncated: true`）和/或 `printable`（连续可打印 ASCII，片段 ≥ 4 字节，`\n` 连接，最多 4096 字符）。
- 识别成功的块用 `data`；解析失败时保留 `recognized_as`，块上带 `error`，并写入 `errors[]`（`chunk_offset` / `stage` / `message`），原始字节仍在 `Chunk.Raw` 中。
- PNG 的块额外有 `crc_ok` 与 `critical`；JPEG 没有。`TRAILING` 两者都没有。
- `errors` 记录非致命错误，正常情况下与块顺序一致；跨块拼接的 ICC 错误在遍历结束后追加。

## Chunk 语义

| 字段 | 说明 |
|---|---|
| `Type` | PNG 为 4 字节类型码；JPEG 为 `APP0`–`APP15`、`SOF0`…、`SOS`、`COM` 等；未知 marker 为 `FF%02X`；尾部数据为合成的 `TRAILING` |
| `Offset` | **数据区**起始绝对偏移（不含类型码/长度字段/CRC）。JPEG 文件开头的 `APP1` 是 6 而不是 2；`SOI`/`EOI` 这类零数据段指向 marker 之后 |
| `Length` | 数据区长度（不含类型码/长度字段/CRC） |
| `Raw` | 数据区字节。`nil` 表示**有意跳过**：PNG 的 `IDAT`，或长度超过 `WithMaxChunkSize` 的块。零长度块是非 nil 空切片 |
| `CRCOK` | 仅 PNG：`true/false`；关闭 CRC 校验时为 `nil` |
| `Critical` | 仅 PNG：类型码首字母大写；`TRAILING` 为 `nil` |

- PNG 的 `IEND` 之后、JPEG 的 `EOI` 之后若还有字节，产出 `TRAILING`。
- JPEG 熵编码数据不产出块：读到 `SOS` 后扫描 `FF00` 填充与 `RSTn`，直到下一个合法 marker；扫描到文件尾仍无 `EOI` 时产出 `TRAILING` 并记入 `errors[]`。
- PNG 的 CRC 校验会顺序读取块数据（含 `IDAT`，不占内存）；`WithCRCVerify(false)` 可跳过。

## 自动处理与分派

| 来源 | 处理 | 交给 |
|---|---|---|
| PNG `tEXt` | Latin-1 → UTF-8 | pngtext |
| PNG `zTXt` | zlib 解压 → Latin-1 → UTF-8 | pngtext |
| PNG `iTXt` | 按压缩标志解压；keyword 为 `XML:com.adobe.xmp` 时按 XMP | xmp / pngtext |
| PNG `iCCP` | zlib 解压 | icc |
| PNG `eXIf` | 直接按 TIFF 解析（无 `Exif\0\0` 前缀） | exif |
| JPEG `APP1` `"Exif\0\0"` | 跳过 6 字节前缀 | exif |
| JPEG `APP1` `"http://ns.adobe.com/xap/1.0/\0"` | 跳过前缀 | xmp |
| JPEG `APP2` `"ICC_PROFILE\0"` | 按 `seq/total` 排序拼接 | icc（数据挂在 `seq=1` 的块上，其余段 `recognized_as="icc"` 且无 `data`） |
| JPEG `APP13` `"Photoshop 3.0\0"` | 解 IRB，取 resource `0x0404` | iptc |
| JPEG `COM` | 优先 UTF-8，失败降级 Latin-1 | com |

失败降级：单块解压/解析失败不影响其它块；块照常出现在结构枚举中，`Raw` 保留原始（未解压）字节，并记录 `error` 与 `errors[]`。zlib 输出超过 `WithDecompressLimit` 时同样按该块失败处理。

## 选项

| 选项 | 默认 | 说明 |
|---|---|---|
| `WithMaxChunkSize(n)` | 4 MiB | 超过阈值的块 `Raw=nil`（`IDAT` 始终为 nil） |
| `WithDecompressLimit(n)` | 64 MiB | zlib 解压输出上限，超限返回 `ErrDecompressLimit` |
| `WithCRCVerify(bool)` | true | PNG CRC 校验 |
| `WithPrintableExtraction(bool)` | true | 未识别块提取可打印字符串 |
| `WithHandler(typeCode, h)` | — | 覆盖指定类型码的处理器；`h=nil` 取消覆盖 |

`Walk` / `ExtractByType` / `ExtractAll` / `ExtractFile` 都接受 `...Option`。

## 错误模型

- 容器级致命错误：`Walk` / `ExtractAll` 返回 error，`ExtractAll` 的 `Report` 为 nil。
- `errors.Is` 可判断：`ErrTruncated`、`ErrUnsupportedFormat`、`ErrInvalidSignature`、`ErrDecompressLimit`。
- `ctx` 取消返回 `ctx.Err()`（`Report` 为 nil）。
- 注意：`Walk` 对“缺 EOI 的尾块”不返回 error，只产出 `TRAILING`；`ExtractAll` 会把它记入 `errors[]`。

## `ExtractByType` 返回什么

返回的是语义层实际消费的 payload，而不是原始数据区；`Raw` 被跳过的块不占位：

- `tEXt` / `zTXt` / `iTXt` → 文本（UTF-8；`zTXt`/压缩 `iTXt` 已解压；**不含 keyword**）
- `iCCP` → 解压后的 profile
- `eXIf` → TIFF 字节
- `APP1` → 去前缀后的 TIFF / XML；裸 `APP1` 返回原数据
- `APP2` → 所有段齐全时返回拼接后的单个 profile；否则逐段返回 profile 片段
- `APP13` → 解包后的 IPTC IIM
- `COM` → UTF-8 文本
- 其它 → 原始数据区；`IDAT` 等被跳过的块返回空列表

## 主要实现约定（与 DEV.md 的差异）

- `Offset` 严格按 DEV.md §3.1 的“数据区偏移”，§8 示例中的 `2`/`4100` 视为示意。
- EXIF 缩略图只输出 `{offset, length}`，不内嵌 `raw_bytes`（§5.2 与 §8 冲突，按 §8，避免 JSON 膨胀）；原始缩略图字节可用 `ExtractByType("APP1")` 或 `Walk` 取。
- `Handler` 收到原始 Chunk（见上），与 `ExtractByType` 的“处理后 payload”是两套入口。
- PNG 文本 keyword 长度不在 1–79 时仍照常输出，同时记一条 `pngtext` 阶段的非致命错误。
- `tEXt` 文本按规范一律按 Latin-1 解码（即使是其他程序写入的 UTF-8 文本），`iTXt` 按 UTF-8。
- XMP 只保留原始 XML：UTF-16 按 BOM 转 UTF-8，`encoding` 记录原始编码，`packet_length` 记录原始字节数。
- JPEG `SOI`/`EOI` 以零长度块输出，便于确认文件边界；单独的 `RSTn`/`TEM` 不输出。
- 一个文件里出现多组独立 ICC profile 时按单一组处理，属于已知限制。
- 不校验 JPEG 熵编码数据完整性，不对 EXIF 值做语义合法性校验。

## 测试

```bash
source scripts/env.sh
go test ./internal/metadata/       # 32 个测试函数
go test ./internal/metadata/ -cover
```

- 全部样本（PNG、JPEG、TIFF、ICC、IIM、Photoshop IRB、zlib 炸弹）由测试代码现场构造，仓库不提交二进制图片。
- 覆盖：结构枚举、CRC、截断/超长声明、SOS 熵扫描、未知块、TRAILING、EXIF 子 IFD/缩略图/MakerNote、XMP（含 UTF-16）、ICC 多段拼接、IPTC、PNG 文本、解压上限、Handler、各选项。
- 尚未加入：真实相机/软件图片的黄金文件、与 `exiftool -json -n` 的交叉验证、fuzz（后续按实际需要补）。
