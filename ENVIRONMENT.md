# 开发环境与验证记录

> 首次验证：2026-11-22；M1–M3 完成后复验：2026-11-22 晚。
> 结论：环境可用，构建/测试/端到端流程均通过；唯一特殊处理是「工作区外缓存不可写」，已用项目内缓存目录解决。
> 沙箱与权限的**通用**方案已提取到工作区根目录的 [SANDBOX.md](../SANDBOX.md)，新项目可直接参考；本文只保留 iphoto 特有的环境信息与验证记录。

## 1. 环境信息

| 项 | 值 |
|---|---|
| 操作系统 | macOS 26.4.1（Darwin 25.4.0），arm64 |
| 工作区 | `/Users/lucas/WorkSpace/DeepseekSpace`（DSH 策略 `workspace-write`） |
| Go | 1.27.3 darwin/arm64；`GOPROXY=https://proxy.golang.com.cn,direct` |
| Node | **v26.13.1**（nvm；项目 `.nvmrc` = `26`） |
| npm | 11.20.0 |
| pnpm | 未安装（统一使用 npm） |
| git | 2.50.1 |
| ffmpeg（可选） | 9.0.1（Homebrew，含 libx264/libdav1d/libx265）；仅用于 MP4 缩略图抽帧 |
| 端口 | 后端 `18765`、Vite 开发 `5173` |

关键依赖：Go `modernc.org/sqlite v1.62.0`、`disintegration/imaging v1.6.2`、`rwcarlsen/goexif`；`go.mod` 要求 Go 1.26.0。
前端 `vue 3.5.46`、`vue-router 5.5.1`、`vite 8.3.8`、`@vitejs/plugin-vue 6.0.11`、`typescript 6.0.3`、`vue-tsc 3.3.14`、`photoswipe 5.4.4`、`vue-virtual-scroller 3.0.5`。

## 2. 权限边界与缓存方案

`workspace-write` 沙箱的限制、缓存重定向的环境变量、可复制的 `scripts/env.sh` 模板、新项目接入清单与常见坑，统一维护在工作区根目录的 [SANDBOX.md](../SANDBOX.md)。新项目按那份文档接入即可，不必重复排查。

iphoto 的具体落地：

- 缓存全部落在项目内 `iphoto/.cache/`（由 `scripts/env.sh` 重定向，已 gitignore）；`make` 内部会自动 source。
- 实测被拒路径（`operation not permitted`）：`~/go/pkg/mod`、`~/go/pkg/sumdb`、`~/Library/Caches/go-build`、`~/.npm`；`/tmp` 可写。
- `GOSUMDB` 保持开启，`go.sum` 校验不降级；缓存体积约 1.0GB，可 `make clean-cache` 清理后重建。
- `ps` 被禁（退出码 126），查端口用 `lsof -nP -iTCP:18765 -sTCP:LISTEN`。
- 沙箱内无法启动 Chrome，按项目约定不做浏览器自动化；UI 由用户在真实浏览器验收。

## 3. 验证记录

### 3.1 构建与静态检查

```text
go build ./...        PASS
go vet ./...          PASS
gofmt -l cmd internal web   无输出
go test ./...         PASS（34 个测试函数）
npm run typecheck     PASS（vue-tsc）
npm run build         PASS（vite，按路由/组件分包）
make build            PASS → bin/iphoto（约 11MB，内嵌前端）
```

测试覆盖：扫描过滤/CAS 命名冲突、时间解析优先级与非法日期、资产筛选与覆盖时间、标签 CRUD 与批量关联、普通相册成员、智能相册规则、导入端到端（去重/替换/取消）、启动中断修复、时间线聚合。

### 3.2 端到端（API，真实图片）

| 场景 | 结果 |
|---|---|
| 递归导入（含隐藏文件、符号链接、非图片） | 仅导入 jpg/png；3 新增 + 1 待处理重复 |
| 文件名时间规则 | `IMG_20230501_120000.jpg` → `2023-05-01T12:00:00`；`Screenshot_...` 命中内置规则 |
| 缩略图 | 后台生成，`GET .../thumb` 200 |
| 原图 Range | `Range: bytes=0-9` → 206 + `Content-Range` |
| 重复项替换 | 只重命名库内文件，`original_name/storage_name/rel_path` 同步更新 |
| 删除 | 文件移入 `runtime/trash/<hash>.<ext>`，状态 `trashed` |
| 重启 | 数据、状态、schema 均正常；WAL checkpoint 后无残留 |
| 时间线 | `/timeline/months` 正确聚合；覆盖时间参与聚合与筛选 |
| 标签 | 创建、重复创建 409、批量打标、按标签筛选、详情返回标签、重命名/删除 |
| 普通相册 | 创建、批量加成员、成员分页、移除 |
| 智能相册 | `and` + `tag` + `time_range` 动态命中；未知节点报错；成员不可手动添加 |
| 回收站 | 删除→列表→恢复（文件移回 rel_path）→再次删除→清空（记录+文件删除） |
| 导出 | 默认/指定目录导出，重复导出自动生成 `name__hash8.ext`，复制后大小校验 |
| 时间规则 | 新建→测试正则→禁用→删除 |
| 完整性校验 | 缺失文件标记 `missing`、孤儿文件识别、可选重算 SHA-256 |
| 交叉编译 | `CGO_ENABLED=0 GOOS=windows` 构建通过 |
| 导出限制 | `subdir` 必填且禁止路径分隔符；只写入 `runtime/exports/<subdir>` |

### 3.3 M5 扩展功能复验（2026-11-23）

```text
gofmt -l cmd internal web   无输出
go vet ./...                PASS
go test ./...               PASS（新增 search 解析、搜索语法/untagged、扫描不支持文件、重命名等用例）
npm run typecheck           PASS
npm run build               PASS
make build                  PASS（内嵌前端）
```

API 端到端（临时 `IPHOTO_BASE_DIR=/tmp/iphoto-e2e`，脚本化验证）：

| 场景 | 结果 |
|---|---|
| 扫描混合目录（含 `.txt` / `.mp4` / `.heic` / 无后缀） | `unsupported.total=4`，按后缀计数正确，列出 4 个相对路径，`truncated=false` |
| 导入进度 / 重启后读取批次 | `unsupported` 统计存在且从 `stats_json` 恢复 |
| CSV 报告 | 追加 `unsupported` 行（绝对路径 + 后缀） |
| 搜索 `旅行` / `tag:旅行` / `NOT tag:旅行` / `-旅行` / `a OR b` / `(…) AND …` | 命中符合预期；默认搜索匹配标签名 |
| 非法表达式 `a AND` | HTTP 400 |
| `GET /api/assets?untagged=1`、`GET /api/tags` | 未标记筛选与 `untagged_count` 正确 |
| `POST /assets/{hash}/rename` | DB（original_name/storage_name/rel_path）与磁盘文件同步；改扩展名/非法字符返回 400 |
| `POST /assets/{hash}/reveal` | 通过 PATH shim 断言实际执行 `open -R <绝对路径>`；文件缺失返回 404 |
| `POST /api/shutdown` | 返回 `shutting_down` → 进程退出，日志含「收到页面关闭请求」「已退出」 |

UI（时间线两行导航、标签页搜索+固定首项、自动加载、查看器新控件）按项目约定仍由用户在真实浏览器验收。

2026-11-23 用户验收通过；随后按要求调整：缩放控件从左侧详情面板移到 PhotoSwipe 右上角工具栏（与自带缩放、关闭同排）。快捷键最终为 `A` 上一张 / `D` 下一张 / `W` 放大 / `S` 缩小 / `Q` 退出 / `G` 删除（Esc、方向键、`Z` 缩放等 PhotoSwipe 自带快捷键保留）。`npm run typecheck`、`npm run build` 复验通过，细节仍由用户浏览器验收。

相似图片检测（本轮新增模块）：

```text
gofmt -l cmd internal web   无输出
go vet ./...                PASS
go test ./...               PASS（新增 internal/similar：dHash、分组、缓存、上限、坏图、起始时间等 10 个用例，以及 v1→v2 迁移用例；共 55 个测试函数）
npm run typecheck           PASS
npm run build               PASS
```

临时库 API 端到端（7 张生成图片，mtime 决定拍摄时间；`IPHOTO_BASE_DIR=/tmp/...`）：

| 场景 | 结果 |
|---|---|
| 空结果 / 初始进度 | `GET /similar/result` → 404；`progress.status=idle` |
| 首次检测（阈值 8） | 7/7，组大小 `[3,2,2]`，组首图按时间排序，组内第一张无 `distance_from_prev` |
| 第二次检测 | `cached=7`、`computed=0`，分组一致 |
| 起始时间过滤 | 从 10:01 起 `total=6`，A 组只剩 a2/a3 |
| 起始时间持久化 | `app_settings.similar_from` 写入并可回读 |
| 参数校验 | 未知算法 / 阈值 65 均返回 400 |
| schema 与缓存 | `user_version=2`，`asset_signatures` 7 行 |
| 回收站联动 | 删除 a1 后再次检测 `total=6`，A 组剩 2 张 |

UI（相似图片页的进度、结果分组、勾选删除）由用户在真实浏览器验收。

### 3.4 新图片格式支持复验（2026-11-23，A 档）

新增 GIF/WebP（静态）/BMP/TIFF 支持；动图 WebP 按约定暂不生成缩略图（仅记录在案）。

```text
golang.org/x/image      0.0.0-2019... → v0.48.0（BMP/TIFF/WebP 解码 + 元数据标记修复）
gofmt -l cmd internal web   无输出
go vet ./...                PASS
go test ./...               PASS（新增 media 格式/缩略图/预览、扫描白名单、导入新格式等用例）
npm run typecheck           PASS
npm run build               PASS
```

API 端到端（临时 `IPHOTO_BASE_DIR=/tmp/iphoto-fmt-e2e`，脚本化验证：BMP/TIFF/静态 WebP/动图 GIF/动图 WebP + .txt）：

| 场景 | 结果 |
|---|---|
| 扫描 | `total=5`，`unsupported` 只剩 `.txt` 1 个 |
| 导入 | 5 个全部 `done`，MIME 分别为 image/bmp、image/tiff、image/webp、image/gif、image/webp，宽高均已写入 |
| 缩略图 | BMP/TIFF/静态 WebP/动图 GIF 均 200 + `image/jpeg`；动图 WebP 返回 404（预期，前端显示「无缩略图」） |
| 动图 WebP 原图 | `GET /file` 200 + `image/webp`（浏览器可播放） |
| TIFF 预览 | `GET /preview` 200 + `image/jpeg`，缓存到 `runtime/previews/ab/cd/<hash>.jpg`；二次请求复用缓存 |
| 非 TIFF 的 preview | 回落到原图（WebP 返回 `image/webp`） |
| 动图 GIF | 缩略图取首帧，查看器保留动画（浏览器原生） |
| 失败重试 | 缩略图生成失败后本进程内不再重复解码（`thumbs.Queue` 失败缓存） |

二进制（`-s -w -trimpath`）由 11,869,794 字节（11.3MB）增至 12,004,706 字节（11.4MB），约 +0.13MB（仅 x/image 解码器，无 wasm、无 CGO）；TIFF 预览首次生成 ~0.1s（320×240 样本），不阻塞导入。

UI（新格式网格缩略图、TIFF 查看器预览、动图 WebP「无缩略图」占位）由用户在真实浏览器验收。

### 3.5 视频（MP4）支持复验（2026-11-23）

```text
gofmt -l cmd internal web   无输出
go vet ./...                PASS
go test ./...               PASS（新增 MP4 Inspect/抽帧、视频导入、0×0 尺寸归一化、相似检测排除视频等用例；共 66 个测试函数）
npm run typecheck           PASS
npm run build               PASS
make build                  PASS（内嵌前端）
```

API 端到端（临时 `IPHOTO_BASE_DIR`，脚本化验证；样本含 2 张 JPG、1 个 H.264/AAC MP4、1 个 MKV）：

| 场景 | 结果 |
|---|---|
| 扫描 | `total=3`（2 图片 + mp4）；`.mkv` 仍计入 `unsupported`（1 个） |
| 导入 | 3 个全部 `done`、0 failed；mp4 的 MIME=`video/mp4`，`width/height=NULL` |
| 原视频 / Range | `GET /file` 200 + `video/mp4` + `Accept-Ranges: bytes`；`Range: bytes=0-99` → 206 + 100 字节 |
| 视频缩略图 | ffmpeg 可用时 200 + JPEG；`/preview` 对视频回落原文件 |
| 相似检测 | `total=2`、`failures=0`（视频被 `mime NOT LIKE 'video/%'` 排除） |
| 无 ffmpeg | 通过 `PATH=/usr/bin:/bin` 启动：`/api/health.ffmpeg=false`；导入/播放正常，缩略图 404（前端显示「▶ 视频」占位） |
| 端到端截图 | 略（UI 由用户在真实浏览器验收） |

二进制（`-s -w -trimpath`）由 12,004,706 字节增至 12,021,442 字节，约 **+0.016MB**（纯 Go 侧只加了视频分支与 ffmpeg 调用，无新依赖）。

UI（网格 ▶ 角标、视频 slide 原生播放、切换暂停、无 ffmpeg 占位、设置页 ffmpeg 状态）由用户在真实浏览器验收。

### 3.6 浏览器验收

2026-11-22 首轮 M1 UI（图库 + 导入页）由用户在浏览器验收通过。
此后新增的 M2/M3/M4 界面（查看器、时间线、标签页、相册页/详情、回收站、设置页、批量操作）以 `typecheck` + `vite build` + API 端到端为准，**等待用户浏览器验收**。

### 3.7 手机导入（PhoneDock）复验（2026-11-27）

真机：`Xiaomi 22101317C / Android 13`，PhoneDock v1 监听 `http://192.168.1.215:8765`，Token `2179`。相册实测 **109 张图片（285,169,796 B）+ 6 个视频（216,806,019 B）**，合计约 502 MB；扩展名全部在白名单内（jpg 94 / png 11 / jpeg 1 / webp 1 / gif 2 / mp4 6）。

```text
gofmt -l cmd internal web   无输出
go vet ./...                PASS
go test ./...               PASS（新增 phonedock 客户端、store 设备/账本与 v2→v3 迁移、
                             importer 手机同步等用例：首轮全量、增量免下载、账本命中、
                             自动跳过重复内容、类型不支持、3001/传输中断与失败重试、
                             取消不推进 checkpoint、probe 不写库、换地址续接同一设备、
                             删除后全量重扫不重导（删除以 PC 为准）、忘记设备作为重置入口会重新导入）
npm run typecheck           PASS
npm run build               PASS
```

真实设备小规模验收（临时 `IPHOTO_BASE_DIR=/tmp/iphoto-phone-test2`，
`IPHOTO_PHONE_ITEM_LIMIT=1` → 图片与视频**各**只拉 1 项，且不推进进度）：

| 场景 | 结果 |
|---|---|
| `POST /api/phone/probe` | 设备信息正确；`known=false`、`images{total:109,pending:109}`、`videos{total:6,pending:6}`、`version:442415`；未写库 |
| 首轮同步（1 图 + 1 视频） | `status=done`、`imported=2`、`bytes_total=bytes_done=43,353,265`；图片 `image/jpeg 4000×3000` + `exif:DateTimeOriginal`；视频 `video/mp4 37,940,488 B`、宽高用手机元数据兜底为 `1920×1080`、时间用 `dateAdded` |
| 缩略图 | 2 张（图片 384px + ffmpeg 抽帧的视频缩略图） |
| 账本 / 设备 | `counts.synced=2`；`last_checkpoint=0`（limit 生效不推进，符合预期） |
| 导入明细 / CSV | `source_path=phone://Xiaomi 22101317C/<kind>/<id>/<name>`，状态 `new` |
| 第二轮（空 Token） | 复用已存 Token；`unchanged=2`、`imported=0`，无任何下载 |
| 标签 | 同步后标签「手机」自动挂到 2 个新资产 |
| 临时文件 | 同步结束后 `runtime/tmp/` 为空 |
| Token 错误 | 502 +「Token 不正确：请核对手机 PhoneDock 上的 Token…」 |
| 地址不可达 | 502 +「无法连接手机 http://192.168.1.250:8765：请确认…」 |
| 地址带路径 | 400 +「手机地址只需填主机与端口，不要带路径」 |
| `DELETE /api/phone/devices/{id}` | 删除设备与账本成功，库内图片保留 |

完整 502 MB 全量同步（109 图 + 6 视频，验证 checkpoint 推进与大文件续传）待用户确认后再跑。

### 3.8 AVIF / HEIC 支持复验（2026-11-28）

新增纯 Go 解码依赖（无 CGo、无第三方传递依赖）：

```text
github.com/gen2brain/gav1d  v0.2.10   AVIF 解码（BSD-2 + AV1 专利许可）
github.com/gen2brain/h265   v0.2.7    HEIC 解码（MIT + HEVC 专利提示）
```

```text
gofmt -l cmd internal web   无输出
go vet ./...                PASS
go test ./...               PASS（新增 media 的 AVIF/HEIC 尺寸、容器 Exif 时间、
                             384 缩略图、2560 预览、10bit 用例；importer 的
                             .avif/.heic/.heif 全流程入库与不支持报告用例）
npm run typecheck           PASS
npm run build               PASS
make build                  PASS
make release                PASS（darwin arm64/amd64、linux amd64、windows amd64）
```

本机实测（darwin/arm64，4032×3024 样本，样本由两库自带编码器在测试/探针中生成）：

| 操作 | 耗时 |
|---|---|
| HEIC `DecodeConfig`（只读头，导入探测用） | 31µs |
| HEIC `Decode`（12MP） | 107ms |
| AVIF `Decode`（12MP） | 35ms |
| 384px 缩略图（解码后 fit + JPEG） | 18ms |

体积（`-s -w`，含前端）：

| 产物 | 大小 |
|---|---|
| `bin/iphoto`（darwin/arm64，改动前 12,614,818 B） | 14,584,578 B（**+1.9MB**） |
| `dist/iphoto-darwin-amd64` | 15,709,584 B |
| `dist/iphoto-linux-amd64` | 15,610,016 B |
| `dist/iphoto-windows-amd64.exe` | 15,775,744 B |

说明：测试夹具（HEIC 8/10bit、AVIF）由 `heic.Encode` / `avif.Encode` 在测试内现场生成，仓库不提交二进制图片；浏览器 UI（HEIC 查看器走 `/preview`、AVIF 走原图）由用户在重启服务后验收。

### 3.9 竖拍 HEIC 显示为横向的修复（2026-11-28）

现象：导入 `greyhounds-looking-for-a-table.heic`（iPhone 竖拍）后网格与查看器仍是横向。

根因：

- 文件的容器里有 `irot`（angle=1，90° 逆时针），EXIF Orientation=8，`ispe` 为 4032×3024；
- 两个解码库的 `Options.AutoRotate` 默认是 **false**，而 `image.RegisterFormat` 的包装器调用 `Decode` 时不带选项 —— 所以 `imaging.Open`（缩略图/预览入口）拿到的始终是未旋转的像素（4032×3024）；
- 因此旧缩略图 384×288、预览 2560×1920，`assets.width/height` 也停留在旋转前的 4032×3024。

修复：

- `media.loadForRender` 按 `image.DecodeConfig` 识别出的真实格式分派：AVIF/HEIC 显式 `Options{AutoRotate: true}`，其它格式继续走 imaging 的 EXIF 自动转正；缩略图与预览共用这条路径。
- `media.Inspect` 对 AVIF/HEIC 额外解码一次（`AutoRotate`）取转正后的显示尺寸，导入完成时 `assets.width/height` 就是对的。

验证（真实样本，arm64）：

```text
Inspect            3024x4032（修复前 4032x3024），taken_at=2023-09-28 09:44:03
GenerateThumbnail  显示尺寸 3024x4032，缩略图 288x384
GeneratePreview    预览 1920x2560（源 3024x4032）
go vet ./...  PASS
go test ./... PASS（新增 thumbs 尺寸回调、store 按 MIME 查询与尺寸回写、
                  maintenance 一次性修复用例，media 尺寸断言）
npm run typecheck / npm run build  PASS
```

注意：`/thumb` 与 `/preview` 以哈希命名并以 `Cache-Control: immutable` 长期缓存，浏览器不会因服务端文件重建而失效——解码/缩略图逻辑变更后需要清一次浏览器缓存（本次即为此情况，代码不再自动处理缓存失效）。

### 3.10 元数据提取子模块 `internal/metadata`（2026-11-29）

新增一个自包含、只读的 PNG/JPEG 元数据提取库（方案见 [internal/metadata/DEV.md](internal/metadata/DEV.md)，用法见 [internal/metadata/README.md](internal/metadata/README.md)）。本轮**未接入**其它包（`timeparse` 等仍用现有实现），也没有新增 Go 依赖。

```text
gofmt -l internal/metadata   无输出
go build ./...               PASS
go vet ./...                 PASS
go test ./...                PASS（新增 internal/metadata：32 个测试函数，语句覆盖 68.2%）
```

| 场景 | 结果 |
|---|---|
| PNG 结构枚举 | 11 个块（含未知 `abCd`、`IDAT`、`TRAILING`），`crc_ok`/`critical` 正确，`IDAT.Raw=nil` |
| JPEG 结构枚举 | `SOI`→`EOI` + `TRAILING`；`SOS` 后含 `FF00`/`RST` 的熵数据被正确跳过 |
| 截断/超长声明 | `errors.Is(err, ErrTruncated)`，不 panic；CRC 错误只标 `crc_ok=false` |
| EXIF | IFD0 / ExifIFD / GPS / IFD1 缩略图 / MakerNote 原始字节；自引用 IFD 被 visited 拦住 |
| XMP | 原始 XML + `encoding`/`packet_length`；UTF-16LE BOM 转 UTF-8 |
| ICC | 多段 `APP2` 按 `seq` 拼接，header/tag table；缺段降级为块内 `error` |
| IPTC | `0x0404` IRB → IIM dataset；二进制 dataset 输出 `value_hex` |
| PNG 文本 | `tEXt` Latin-1→UTF-8、`zTXt`/`iTXt` 解压、`XML:com.adobe.xmp` 分派 |
| 解压保护 | zlib 炸弹触发 `ErrDecompressLimit`，块内 `error` + `errors[]` |
| Handler / 选项 | `WithHandler` 覆盖后内建处理器不再执行；`MaxChunkSize`/`CRCVerify`/`Printable` 生效 |
| 无 EOI | `TRAILING` + `errors[]`；`EOI` 之后的尾部数据不算错误 |

样本策略：全部夹具（PNG/JPEG/TIFF/ICC/IIM/IRB/zlib 炸弹）由测试代码现场构造，仓库不提交二进制图片；本轮未做真实图片黄金测试、`exiftool` 交叉验证与 fuzz，按用户安排后续视需要补充。

### 3.11 相册列表分页与增量备份（2026-12-25）

本轮实现见 [docs/07-album-pagination-and-incremental-backup.md](docs/07-album-pagination-and-incremental-backup.md)。按约定不实现相册摘要缓存，也不使用 Chrome/无头浏览器验证界面。

```text
make fmt                 PASS（gofmt -l cmd internal web 无输出）
go test ./...            PASS（新增翻页存储/HTTP 测试；增量备份、恢复边界、失败中止、
                         服务守卫和命令行 JSON 测试）
go vet ./...             PASS
npm run typecheck        PASS
npm run build            PASS
make build               PASS（bin/iphoto，内嵌分页后的前端）
make iphtool             PASS（bin/iphtool，含 backup 命令）
go test -race ...        PASS（backup/store/httpapi/iphtool 受影响包）
GOOS=windows/linux       PASS（CGO_ENABLED=0 交叉构建 iphtool）
```

增量备份测试使用临时目录，不依赖真实局域网目标：首次全量、再次无变化零复制、只追加新文件、隐藏/回收站筛选、重命名新路径、源端删除仅留旧 blob、回收站恢复后重传、目标与源重叠拒绝，以及在去掉目标目录读权限后仍可完成新增备份（证明正常路径不依赖目标目录枚举）。相册分页覆盖倒序游标、过滤、总数、翻页期间新增相册不影响后续页、非法参数和旧版全量调用兼容。新文件 hash 异常当时会中止数据库切换，该行为已在 3.12 按用户要求改为源端告警并继续、目标写入失败仍中止。真实浏览器中的滚动、详情返回和手工备份验收仍由用户完成。

### 3.12 备份源数据异常告警与「最新相册」访问顺序（2026-12-25）

补充需求：

- 备份不再因为源数据库记录与源文件不一致而中断。源文件存在但大小/hash 不一致时，按磁盘实际内容复制，原样复制数据库并记录 warning；源文件缺失/不可读时跳过该文件同样告警，不能让后续数据库提交把该路径误当成已复制，因此目标根目录增加隐藏清单 `.iphoto-backup-incomplete`，下一轮从旧数据库清单排除并在源文件恢复后自动重试。目标端写入等操作错误仍中止。
- 浏览页「最新相册」改为按 `last_visited_at` 升序；从未访问（NULL）优先，同时间按 `id` 升序。排序使用游标分页，与「我的收藏」共用访问时间排序逻辑，不再按 `created_at` 导入顺序。

```text
go test ./...             PASS（新增源文件大小/hash 不一致继续、缺失文件告警与恢复重试、
                         目标写失败仍中止、仅大小字段变化不重传、最新相册访问时间游标/HTTP 顺序测试）
go vet ./...              PASS
npm run typecheck         PASS
npm run build             PASS
make build && make iphtool PASS
```

### 3.13 导入、完整性、转码与故事板（2026-12-27）

本轮按 [docs/09-import-maintenance-and-video-operations.md](docs/09-import-maintenance-and-video-operations.md) 实现，最终确认的两处调整是：手动目标码率作为浏览器全局默认值，不按资产分别记录；运行信息只展示 CPU 型号、逻辑核心和磁盘，不采集 CPU 利用率。

```text
gofmt -l cmd internal web   无输出
go test ./...               PASS（新增移动导入、完整性计划只读/内容替换关联继承/缺失/孤儿、
                          码率公式、转码任务、真实 ffmpeg 样例转码与关联继承、故事板规则和真实取帧、
                          数据目录锁互斥、增量备份字节进度、itkit verify JSON/非交互只读测试）
go vet ./...                PASS
npm run typecheck           PASS
npm run build               PASS
GOOS=windows/linux CGO_ENABLED=0 go build ./cmd/app ./cmd/itkit  PASS
go build -o bin/iphoto ./cmd/app && go build -o bin/itkit ./cmd/itkit  PASS
```

另用隔离数据目录和 `httptest` 做了 API 流程验证：本地移动导入使源文件消失；转码预览返回实际码率和推荐码率；创建 H.264 低档任务后旧记录变 `trashed`、新记录可读且码率/编码已保存；故事板客户端按规定张数生成 JPEG；`/api/system/info` 返回 CPU 型号与磁盘；删除的 `/api/settings/verify` 返回 404。真实 ffmpeg 样例转码使用本机 `h264_videotoolbox`，任务成功并保留标签。

未用浏览器做界面验收。以下项目需人工在真实浏览器确认：设置页右侧关闭按钮和完整性子面板移除；导入页三 tab 的状态保持与历史底部位置；相册卡片/详情改名；时间线筛选前后的升降序；视频详情的码率/编码、故事板清晰度；单条和批量转码面板的全局码率记忆与错误提示。

### 3.14 首次验收后的界面与故事板修订（2026-12-27）

- 转码面板改用应用的深色主题变量，并显式设置输入框、原生下拉项和边框的颜色。
- 故事板不再出现在左侧详细信息中，等待生成或失败的说明也不显示在那里；它只作为 `<video>` 播放前的 poster。前端改为按内容哈希缓存状态，异步完成后直接更新仍挂载的视频节点，覆盖“故事板先返回/视频节点后挂载”和快速切换两个竞争。
- 新增离线 `itkit build-storyboards`：停止服务后扫描 ready/hidden 视频，只为缺少 `runtime/storyboards` 缓存的条目生成；不足一秒和回收站视频跳过，支持 `--json`。
- 运行信息区只保留备份说明，删除 CPU/磁盘与关闭服务的重复解释。

```text
go test ./...      PASS（新增 itkit 离线生成缺失故事板、复用同步生成入口测试）
go vet ./...       PASS
npm run typecheck  PASS
npm run build      PASS
```

隔离 API 流程再次验证了转码完成、故事板生成和系统信息；故事板生成后的图片仍由同一接口提供。界面颜色、详情侧栏消失、视频 poster 首次显示及切换一致性、精简后的运行信息文字等待真实浏览器人工确认。

### 3.15 详情状态与手动码率单位修订（2026-12-27）

- 详情侧栏不显示故事板图片，但恢复生成中/不可用说明；同时显示最近一次转码任务的状态和错误，运行期间轮询更新。
- 视频节点出现时用 `MutationObserver` 再应用故事板 poster，解决直接点击进入时节点晚于状态响应挂载的问题；左右切换仍使用按哈希缓存。
- 界面目标码率单位为 kbps，调用后端的预览和创建任务接口时统一乘 1000 转成 bit/s。例如输入 3000 会发送 3,000,000。

```text
go test ./...      PASS
npm run typecheck  PASS
npm run build      PASS
```

直接点击进入、左右切换、侧栏状态文案和转码面板实际配色仍需真实浏览器人工确认；代理未做浏览器验收。

### 3.16 浏览发现、相册搜索、幻灯片速度与目录导入告警（2026-12-28）

按 [docs/10-browse-discovery-and-import-warnings.md](docs/10-browse-discovery-and-import-warnings.md) 实现，并按后续确认把查看器中的档位文案简化为“快速 / 慢速”（不显示秒数）：

- 目录相册预检把空子目录从 `issues` 拆到 `warnings`；有有效内容时可导入并跳过空目录、不建空相册，全部目录为空仍拒绝启动。
- 浏览页相册卡片菜单增加“查看详情”，返回时恢复当前标签、搜索词、已加载结果与滚动位置。
- 设置页新增快速 / 慢速幻灯片时间，范围 0.1–60.0 秒、0.1 秒步长；服务端保存为整数毫秒并校验两档关系。
- 浏览页新增“发现图片”（每次随机至多 40 张 ready 图片，不含视频）和“搜索相册”（初始为空，提交后按名称/描述分页搜索）两个标签。

```text
gofmt -l cmd internal web   无输出
go test ./...               PASS（新增空目录告警/跳过/全空拒绝测试、随机图片查询与 HTTP 边界测试、
                          幻灯片设置 0.1 步长/范围/快慢关系/部分更新测试）
go vet ./...                PASS
npm run typecheck           PASS
npm run build               PASS
```

真实浏览器中的标签布局、发现图片网格、搜索交互、查看详情返回、控制条文案和设置页输入等界面项尚未由代理验证，交由人工验收。

## 4. 操作步骤

```bash
cd /Users/lucas/WorkSpace/DeepseekSpace/iphoto
source scripts/env.sh          # 每个新 shell 都要执行；make 内部已 source
make deps                      # Go 模块
make web-install               # 前端依赖
make build && make run         # 构建并运行（自动开浏览器）
```

分离开发：

```bash
make dev-backend               # 终端 A
make dev-web                   # 终端 B → http://127.0.0.1:5173
```

一键自检：`make verify`（构建 + 启动 + `/api/health` + 目录检查 + API 边界）。

数据隔离测试（不污染项目 `library/`）：

```bash
IPHOTO_BASE_DIR=/tmp/iphoto-test ./bin/iphoto -no-browser
```

清理：`make clean`（产物）、`make clean-cache`（工具链缓存）、`rm -rf library runtime`（本地数据）。

## 5. 注意事项

1. **Node 版本**：nvm 默认别名仍是 `22`，项目通过 `.nvmrc` 固定 `26`。交互式终端请 `nvm use` 或执行一次 `nvm alias default 26`，否则 `make build` 会用 Node 22。
2. **不要用 Chrome/无头浏览器做验证**：原因与替代方案见 [SANDBOX.md](../SANDBOX.md) 第 1、6 节；UI 验收由用户在真实浏览器完成。
3. **`gofmt` 需限定目录**：`.cache/` 内的模块 testdata 会被误扫；使用 `make fmt`（已限定 `cmd internal web`），详见 [SANDBOX.md](../SANDBOX.md) 第 6 节。
4. **Vite 显式绑定 IPv4**：`web/vite.config.ts` 设置 `host: '127.0.0.1'`，否则部分环境只监听 `::1`。
5. **`web/dist` 不提交**：仓库只保留 `.gitkeep` 以保证 `go:embed` 可编译；未构建前端时页面返回「前端未构建」提示。
6. **端口固定 18765**：被占用时启动失败并给出明确错误，不自动换端口。
7. **`IPHOTO_BASE_DIR` 仅用于开发**：正式运行时 `library/`、`runtime/` 位于可执行文件目录旁（docs/01-requirements.md 2.1）。
8. **启动修复策略**：`status='importing'` 的记录若文件大小正确则补全为 `ready`，否则删除半成品文件与记录（`assets.status` 无 `failed` 取值）。
9. **后台进程要受管启动**：用 shell `&` 拉起的 iphoto 进程访问局域网会被拒（`dial tcp ...: connect: no route to host`），但同一 shell 里的 `curl` 正常。验收时请用受管后台任务启动服务，或在前台运行。
10. **手机导入的临时上限**：`IPHOTO_PHONE_ITEM_LIMIT=N` 让图片与视频各只处理前 N 项且**不推进 checkpoint**，仅用于开发/验收；正常使用不要设置。
