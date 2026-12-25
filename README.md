<div align="center">
  <img src="logo.png" alt="项目 Logo" width="150">
  <h1>iphoto</h1>
  <p>本地运行的图片管理系统</p>
  <p>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/LiZeC123/iphoto" alt="License"></a>
    <img src="https://img.shields.io/github/v/release/LiZeC123/iphoto" alt="Release">
    <img src="https://img.shields.io/github/issues/LiZeC123/iphoto" alt="Issues">
    <img src="https://img.shields.io/github/commit-activity/m/LiZeC123/iphoto" alt="Activity">
    <img src="https://img.shields.io/github/last-commit/LiZeC123/iphoto" alt="Last Commit">
  </p>
</div>

本地单用户、离线运行的图片管理系统。图片按 SHA-256 内容寻址存储，元数据保存在本地 SQLite；`library/` 整体备份即可迁移。

## 快速开始

### 1. 下载发布包

前往 [Releases](https://github.com/LiZeC123/iphoto/releases) 下载对应平台的压缩包：

| 平台                   | 文件                         |
| ---------------------- | ---------------------------- |
| macOS（Apple Silicon） | `iphoto-darwin-arm64.tar.gz` |
| Windows（x64）         | `iphoto-windows-amd64.zip`   |
| Linux（x64）           | `iphoto-linux-amd64.tar.gz`  |

发布包包含主程序 `iphoto`、辅助工具 `imeta` 和 `iphtool`，以及文档文件。前端已内嵌在 `iphoto` 中，运行时不需要安装 Go、Node 或 npm。

> 当前构建未做代码签名/公证。macOS 首次打开若被系统拦截，可右键选择「打开」，或执行 `xattr -d com.apple.quarantine ./iphoto`；Windows 若出现 SmartScreen 提示，选择「更多信息 → 仍要运行」。

### 2. 启动

解压发布包，把 `iphoto` 放到一个**固定的、可写目录**再运行。程序会在可执行文件旁边创建：

- `library/`：数据库与原图，**唯一需要备份的目录**；
- `runtime/`：缩略图、预览、回收站、日志、导出，删除后可重建。

```bash
# macOS（Apple Silicon）
tar -xzf iphoto-darwin-arm64.tar.gz
cd iphoto-darwin-arm64
./iphoto

# Linux（x64）
tar -xzf iphoto-linux-amd64.tar.gz
cd iphoto-linux-amd64
./iphoto
```

Windows 解压 `iphoto-windows-amd64.zip` 后，双击目录内的 `iphoto-windows-amd64.exe`。

启动后会自动打开浏览器访问 `http://127.0.0.1:18765`。端口固定；非 Windows 平台端口被占用会启动失败，Windows 会打开已有地址并退出。不需要自动打开浏览器时加 `-no-browser`。

关闭服务可按 `Ctrl+C`，或在页面「设置」中点击「关闭服务」。数据保存在 `library/`，下次启动继续使用。

### 3. 导入第一批照片

打开「导入」页 → 填入本地照片目录的**绝对路径** → 扫描 → 开始导入。

- 支持 `jpg`、`jpeg`、`png`、`gif`、`webp`、`bmp`、`tif`、`tiff`、`avif`、`heic`、`heif` 与 `mp4`。
- 递归扫描子目录，跳过隐藏文件与符号链接；源文件只读。
- 支持按子目录导入相册：每个直属子目录创建同名普通相册；同名普通相册可合并，导入前会预检目录结构。
- 按 SHA-256 去重：内容相同只保留一份，重复项可选择跳过或替换。
- 不支持的文件会显式报告：总数、按后缀计数、最多 100 个明细，并生成 CSV。
- 支持 3 个 worker 并发导入、批次串行、取消，以及启动时修复中断的导入。

### 4. 备份与迁移

只需备份 `library/`；`runtime/` 可随时删除。备份时建议先关闭服务，或确保没有导入/同步任务在运行。

也可以停止 iphoto 后使用 `iphtool backup` 增量复制：

```bash
./iphtool --base-dir . backup --target /mnt/backup/library
```

`--target` 指向目标机器上的 `library/` 目录本身。备份会复制目标旧数据库清单中没有的新增原图，最后替换目标 `library.sqlite`；目标保持普通 `library/` 结构，可直接放回 iphoto 旁边启动。源端文件缺失、不可读或与数据库记录不一致时会告警并继续，暂时缺失的文件会在后续备份中重试。`--json` 可输出机器可读统计。

## 日常使用

### 图库与搜索

- 图库网格按行虚拟滚动，滚动到底部自动加载。
- 可按文件名、描述、标签搜索，支持布尔表达式；可按年月范围筛选、排序、按标签筛选。
- 侧边栏显示最近使用的标签，点击即可筛选。

搜索语法：

| 写法                                       | 含义                       |
| ------------------------------------------ | -------------------------- |
| `旅行 海边` / `旅行 AND 海边`              | 同时满足（空白即隐式 AND） |
| `旅行 OR 海边`                             | 任一满足                   |
| `NOT 截图` / `-截图`                       | 取反                       |
| `(tag:旅行 OR tag:出差) AND NOT name:截图` | 括号分组                   |
| `tag:"长途 旅行"`                          | 字段 + 引号短语            |

字段前缀：`name:`（同 `file:`）、`note:`、`tag:`；不写时匹配三者。关键字大小写不敏感；若要把 `AND`/`OR`/`NOT` 当普通词搜索，请加引号。表达式无法解析时接口返回 400，页面会显示原因。

### 查看图片

- 点击缩略图进入 PhotoSwipe 查看器，支持上一张/下一张、滚轮/双击缩放。
- 右上角工具栏提供 `−` / `+` / `1:1`。
- 快捷键：`A` 上一张、`D` 下一张、`W` 放大、`S` 缩小、`Q` 退出、`E` 元数据、`G` 删除。
- 左侧详情栏支持备注、拍摄时间覆盖、重命名（同步数据库与文件）、标签编辑、在系统文件浏览器中显示。
- 删除会移入回收站；删除后自动切到下一张，最后一张删除后退出查看器。

### 缩略图、视频与特殊格式

- 384px 后台队列按需生成缩略图，按哈希命名并长期缓存。
- GIF、静态 WebP、BMP、TIFF、AVIF、HEIC 可生成缩略图；动图 WebP 暂不生成。
- MP4 由 ffmpeg 抽帧生成缩略图；未安装 ffmpeg 时显示「▶ 视频」占位。视频可在查看器内用原生 `<video>` 播放并支持 Range 拖动。
- TIFF 与 HEIC/HEIF 由服务端转成 2560px JPEG 预览；AVIF 由浏览器直接显示。
- 缩略图、预览与详情尺寸会应用容器旋转；HEIC 图像序列按主图处理；解码器不支持的 HEVC 特性会拒绝解码并记为导入失败。

### 时间线

按年/月两行聚合导航，点击年份或年月筛选；页面支持多选后批量操作。

### 标签

- 侧边栏提供快捷入口、标签搜索、重命名/删除。
- 标签页首项固定「未标记任何标签」，方便排查漏标。
- 可批量给选中图片打标签、移除标签；查看器内可直接编辑单张图片的标签。

### 相册

- 普通相册：手动增删成员，封面自动取首图。
- 智能相册：按 `and` + `tag` + `time_range` 规则动态查询。
- 相册列表支持搜索，卡片上可直接收藏、取消收藏或删除相册。
- 相册列表按创建时间倒序游标分页，每页 40 个，滚动到底部自动加载；从详情返回时保留已加载列表、筛选和滚动位置。

### 浏览与移动端

- 「浏览」页提供「我的收藏」「猜你喜欢」「随便看看」「最新相册」四种模式，默认进入「猜你喜欢」。
- 「我的收藏」只列出收藏相册，从未访问的相册优先，其后按最近访问时间从早到晚排列。
- 「最新相册」按最久未访问排序：从未访问的相册优先，其后按访问时间从早到晚排列。
- 手机宽度下自动使用浏览优先布局：导航和编辑/筛选面板默认收起，可随时展开；桌面布局保持不变。

### 相似图片检测

侧边栏「相似图片」页按时间顺序比较相邻图片的 dHash，用于查找连拍/连续相似的图片：

- 可选起始时间（只检测此时间之后的图片，留空 = 全部），阈值默认 8（0–64，越小越严格）。
- 指纹按 `(内容哈希, 算法)` 缓存在 `library/library.sqlite` 的 `asset_signatures`，重复检测不再解码图片。
- 连续相似的图片归为一组；组数达到 100 时提前停止并返回。
- 结果按组展示缩略图、拍摄时间与相邻距离；点击缩略图查看原图；勾选后可「删除所选」移入回收站。

### 回收站与导出

- **回收站**：软删除、缩略图网格（文件名、删除时间、大小）、批量恢复（文件移回原 `rel_path`）、清空（二次确认）。
- **导出**：批量或按相册导出到 `runtime/exports/<名称>/`；只允许在导出目录下建子目录；文件名冲突自动加 `__hash8`；复制后校验大小。

### 从手机导入（PhoneDock）

手机端安装并打开 [PhoneDock](https://github.com/LiZeC123/PhoneDock)，点击「启动服务」，按屏幕上的地址与 4 位 Token 在导入页填写。

1. 导入页 →「从手机导入」→ 填地址（如 `192.168.1.215:8765`，可省略 `http://`）与 Token。
2. 点击「检查连接」：显示设备名、Android 版本、图片/视频总数与本次待同步数量；新设备会提示将从头读取，已知设备显示上次同步时间。
3. 选择可选的导入标签 →「开始同步」。进度、取消、CSV 报告与本地导入共用同一块批次面板。

行为说明：

- **设备识别**：按「厂商 + 型号」识别，手机换 IP 只更新地址，增量进度继续；同型号的第二台手机会命中同一条记录，检查结果会提示「地址与上次不同」，可勾选「全量重扫」或先「忘记」该设备。
- **增量**：每轮开始取一次 `/v1/album/version` 作为水位，图片与视频都翻完后才把水位记成下一轮的 checkpoint；取消、鉴权失败、网络中断都不会推进进度。
- **同步账本**：`phone_media` 记录每个媒体已同步的哈希与 generation；取消后重扫、全量重扫都不会重复下载已入库内容；上一轮失败的会在一轮开头自动重试（最多 500 条）。
- **去重**：仍以 SHA-256 内容寻址；手机上的图片若与库内已有内容相同（含不同文件名）自动跳过并计入「库内已有」。
- **删除以 PC 为准**：同步过一次的图片，之后在 iphoto 里删除（含清空回收站）不会被手机同步重新导入；要重新导入需使用「忘记设备」。
- **时间**：EXIF → 文件名规则 → 手机的 `dateAdded` → 导入时间（手机拍照有 EXIF 时以 EXIF 为准）。
- **格式**：与本地导入同一白名单（含 AVIF/HEIC）；MOV/RAW 等其余格式会显式报告为「类型不支持」，不下载。
- **只读**：手机侧只读；手机删除图片不会从 iphoto 删除。下载串行，首次全量按体积顺序执行。

Token 以明文保存在 `library/library.sqlite` 的 `phone_devices.token`；`library/` 备份会一并带走。

相关接口：

| 方法   | 路径                      | 说明                                                           |
| ------ | ------------------------- | -------------------------------------------------------------- |
| GET    | `/api/phone/devices`      | 已登记设备（不含 Token）+ 同步账本统计                         |
| POST   | `/api/phone/probe`        | 检查连接与待同步数量，不写库                                   |
| POST   | `/api/phone/sync`         | `{address,token,mode:"incremental"\|"full",tags}` → `batch_id` |
| DELETE | `/api/phone/devices/{id}` | 忘记设备（删同步记录，不动图片）                               |

### 设置与运维

- 设置页提供运行信息与备份说明、时间解析规则增删改/启停/正则测试、完整性校验（缺失/大小/哈希/孤儿文件）、导入历史清理、手动关闭服务。
- `/api/health` 可查看版本、数据库 schema 版本、活动导入批次、ffmpeg 状态。
- 日志位于 `runtime/logs/app.log`，按 10MB 滚动。

## 10 万+ 图库实测

2026-12-25 在一台 Debian 12 NAS（Intel Celeron 1007U 双核、3.7 GiB 内存、ext4）上，对一份生产库快照（105,035 条资产记录，其中 102,094 个可用资产、合计 26.94 GiB；2,941 个在回收站）做了只读统计，并汇总了两段接口访问日志：

| 指标 | 结果 |
| --- | --- |
| 测试主机 | Debian 12，Intel Celeron 1007U（2 核），3.7 GiB 内存，ext4 |
| 元数据 | 单个 SQLite 文件 89.8 MiB，`PRAGMA integrity_check` 通过；平均 896 B/条资产记录 |
| 组织数据 | 1,465 个相册、103,329 条相册成员关系、101,857 个被相册引用的可用资产 |
| 图库列表 `/api/assets` | 4 次：p50 539 ms，p95 932 ms，最大 932 ms |
| 标签 `/api/tags` | 15 次：p50 217 ms，p95 535 ms |
| 时间线月份 `/api/timeline/months` | 825 ms（1 次） |
| 相册列表 / 浏览页相册 | 241 ms（1 次）/ 5 次 p50 82 ms，最大 167 ms |
| 扩展日志样本 | 711 条请求、0 个 5xx、最大 932 ms（其中 650 条为缩略图请求） |

扩展样本取自 2026-12-25 13:00:03–13:00:44（+08:00）的 711 条 API 日志；其中 577 条是缩略图未就绪时的 404（0 ms 级快速返回），整体 p50/p95 会被这类请求拉低，判断页面接口请看分路由数据。耗时来自日志字段 `dur_ms`（服务端处理耗时），此前另有一段 24 条日志的小样本。两段均为页面浏览采样，不是压测结论或 SLA。数据口径、完整分路由表、日志统计 / 数据库统计 / 主机信息采集脚本（`scripts/perf/`）和脱敏说明见 [docs/08-large-library-performance.md](./docs/08-large-library-performance.md)。

## 发布 Release

推送 `v*` tag 会自动触发 [`.github/workflows/release.yml`](./.github/workflows/release.yml)，在 GitHub Actions 中构建三平台发布包并创建 Release：

```bash
git tag v0.1.0
git push origin v0.1.0
```

发布产物与「快速开始」中的平台文件一致。归档顶层目录与归档同名（不带扩展名），目录内并排放置：

- `iphoto`、`imeta`、`iphtool`（Windows 均带 `.exe`）；
- `README.md`、`LICENSE`、`THIRD-PARTY-NOTICES.md`、`logo.png`。

说明：

- 版本号取 tag 去掉 `v` 前缀（`v1.2.3` → `1.2.3`），运行时在 `/api/health` 与日志中可见。
- 重跑同一个 tag 的 workflow 会覆盖同名归档。
- 使用仓库自带的 `GITHUB_TOKEN`（`contents: write`），不需要额外配置 PAT 或 Secret；若仓库 Actions 默认权限为只读，需到 Settings → Actions → General 调整为可写。
- workflow 文件需合并到默认分支；tag 必须指向包含该 workflow 的提交，否则不会触发。
- Release 正文由 GitHub 自动生成（`--generate-notes`）。

本地 `make release` 会生成同样结构的三个归档到 `dist/`。版本取当前提交最近的 `v*` tag（去掉 `v` 前缀）；没有 tag 时使用 `dev`。也可显式覆盖：

```bash
make release VERSION=1.2.3
```

## 从源码构建

### 环境要求

- Go 1.26+
- Node.js 26（见 `.nvmrc`）
- npm
- 可选：ffmpeg（视频缩略图）
- 打包发布包时需要 `tar`、`zip`

```bash
source scripts/env.sh      # 把 Go/npm 缓存指向项目内 .cache/
make deps                  # 下载 Go 模块
make web-install           # 安装前端依赖
make build                 # 前端构建 + 嵌入二进制 → bin/iphoto
make run                   # 以项目根为数据目录运行，自动开浏览器
```

开发模式（两个终端）：

```bash
make dev-backend           # 127.0.0.1:18765
make dev-web               # http://127.0.0.1:5173（/api 代理到后端）
```

### 常用命令

| 命令                                                     | 说明                                   |
| -------------------------------------------------------- | -------------------------------------- |
| `make build` / `make run`                                | 构建单二进制 / 构建并运行              |
| `make dev-backend` / `make dev-web`                      | 分离开发模式                           |
| `make typecheck` / `make test` / `make vet` / `make fmt` | 质量检查                               |
| `make verify`                                            | 一键环境自检（构建 + 启动 + 健康检查） |
| `make imeta`                                             | 构建图片元数据查看工具 `bin/imeta`     |
| `make iphtool`                                           | 构建本地维护工具 `bin/iphtool`         |
| `make release`                                           | 构建并归档三平台发布包到 `dist/`       |
| `make clean` / `make clean-cache`                        | 清理产物 / 清理工具链缓存              |



### 目录结构

```text
iphoto/
├── .github/workflows/release.yml  # 推 v* tag 自动构建并发布 Release
├── docs/01-requirements.md     # 原需求方案文档（需求基线）
├── docs/02-browse-and-album-import-design.md # 浏览优先/目录导入技术方案
├── docs/03-windows-startup-errors.md # Windows 启动错误弹窗说明
├── docs/04-hidden.md          # 隐藏图片（vault 模式）
├── docs/05-album-browse-performance-and-favorites.md # 相册查询优化、收藏模式与返回恢复
├── docs/06-browse-ux-and-maintenance-cli.md # 浏览交互优化与本地维护 CLI
├── docs/07-album-pagination-and-incremental-backup.md # 相册列表分页与增量备份
├── docs/08-large-library-performance.md # 10 万+ 图库性能数据、口径与脱敏
├── ENVIRONMENT.md             # 环境、权限与验证记录
├── Makefile                   # 构建/运行/自检/发布入口
├── logo.png                   # README、网页 favicon 与导航品牌图标的源文件
├── cmd/app/main.go            # 启动：目录 → 日志 → DB → 修复 → HTTP
├── cmd/imeta/main.go          # 独立元数据查看 CLI（构建产物 bin/imeta）
├── cmd/iphtool/main.go        # 本地维护 CLI（构建产物 bin/iphtool）
├── internal/
│   ├── config/                # 端口、目录常量与路径解析
│   ├── logging/               # slog + 按大小滚动
│   ├── store/                 # SQLite：assets/tags/albums/imports/phone 设备与账本
│   ├── importer/              # 扫描、哈希、CAS、导入管理器、重命名、手机同步
│   ├── browse/                # 浏览相册抽样与推荐权重策略
│   ├── phonedock/             # PhoneDock v1 HTTP 客户端（信封、错误码、分页、下载）
│   ├── search/                # 图库搜索表达式解析（AND/OR/NOT/括号/字段前缀）
│   ├── similar/               # 相似图片检测：dHash、指纹缓存、相邻比对
│   ├── timeparse/             # EXIF → 文件名规则 → mtime → 导入时间
│   ├── metadata/              # PNG/JPEG 容器结构与 EXIF/XMP/ICC/IPTC 提取
│   ├── thumbs/                # 缩略图后台队列
│   ├── maintenance/           # 启动时中断修复
│   └── httpapi/               # 全部 /api 路由 + SPA 托管
├── web/
│   ├── src/components/        # AssetGrid、PhotoViewer、MetadataOverlay、AssetThumb 等
│   ├── src/views/             # 图库/浏览/时间线/相似图片/相册/详情/标签/导入/回收站/设置
│   └── dist/.gitkeep          # 占位；make web-build 生成真实产物
└── scripts/
    ├── {env,verify-env,package-release}.sh
    └── perf/                  # 主机信息 / 数据库统计 / 接口日志耗时采集
```


## 附：图片元数据工具 imeta

`imeta` 是独立 CLI，复用 `internal/metadata`，读取 PNG/JPEG 的容器结构、EXIF、XMP、ICC、IPTC 与 PNG 文本块：

```bash
make imeta
./bin/imeta /path/to/photo.jpg          # 人类可读摘要
./bin/imeta -json /path/to/photo.jpg    # 完整 JSON 报告
./bin/imeta /path/to/photos             # 递归解析目录下所有 PNG/JPEG
```

发布包内 `imeta` 与 `iphoto` 位于同一目录，解压后可直接运行 `./imeta ...`（Windows 为 `imeta.exe`）。

- 目录模式按魔数识别图片，不依赖扩展名；其它文件计入「跳过」，隐藏文件/目录与符号链接不参与。
- 支持 `-max-chunk-size`、`-decompress-limit`、`-no-crc`、`-no-printable`、`-timeout`。
- 退出码：`0` 全部成功；`1` 有文件解析失败；`2` 参数错误。
- 查看器内按 `E` 也可打开同样的元数据报告；当前仅 PNG/JPEG 支持。

## 附：本地维护工具 iphtool

`iphtool` 读取与 iphoto 相同的 `library/` / `runtime/` 目录，提供低频维护指令，不提供常驻服务。需要先停止 iphoto，再构建并运行：

```bash
make iphtool
./bin/iphtool --base-dir . clean-history     # 预览终态导入历史，输入大写 Y 确认后清理
./bin/iphtool --base-dir . clean-derived     # 预览失去资产记录的缩略图/预览图，输入大写 Y 确认后清理
```

发布包内 `iphtool` 与 `iphoto` 位于同一目录，解压后可直接运行 `./iphtool ...`（Windows 为 `iphtool.exe`）。

- `clean-history` 与 `clean-derived` 都会先列出预览；只有输入大写 `Y` 才执行，其它输入取消。
- 全局选项写在命令名之前：`--base-dir DIR` 指定数据基准目录，`--json` 输出最终 JSON 报告；`clean-history --older-than 30d` 只清理更早的批次。
- `clean-history` 只清理 `done/failed/cancelled/interrupted` 批次及其明细、相册分组，跳过 `running`；资产、相册、手机同步账本不会被删除。
- `clean-derived` 以数据库 `assets` 的 hash 为准，只删除没有任何资产记录对应的缩略图/预览图；未知文件与符号链接不动。
- 增量备份命令见「备份与迁移」。

## 技术细节



## 许可

本项目以 [LICENSE](./LICENSE) 授权。第三方库与 AVIF/HEIC 专利相关声明见 [THIRD-PARTY-NOTICES.md](./THIRD-PARTY-NOTICES.md)。
