<div align="center">
  <img src="logo.png" alt="项目 Logo" width="150">
  <h1>iphoto</h1>
  <p>本地运行的图片管理系统</p>
    <p>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/LiZeC123/iphoto" alt="License"></a>
    <img src="https://img.shields.io/github/v/release/LiZeC123/iphoto" alt="Release">
    <img src="https://img.shields.io/github/issues/LiZeC123/iphoto" alert="Issus">
    <img src="https://img.shields.io/github/commit-activity/m/LiZeC123/iphoto" alert="Activity">
    <img src="https://img.shields.io/github/last-commit/LiZeC123/iphoto" alert="Last Commit">
  </p>
</div>



本地单用户、离线运行的图片管理系统。图片按 SHA-256 内容寻址存储（CAS），元数据存本地 SQLite，`library/` 整体备份即可迁移。

- 想直接使用：从「快速开始」开始，再看「日常使用」。
- 想从源码构建：直接看「从源码构建」。
- 想发布新版本：看「发布 Release」。

## 快速开始

### 1. 获取发布包

前往 [Releases](https://github.com/LiZeC123/iphoto/releases) 下载对应平台的压缩包：

| 平台                   | 文件                       |
| ---------------------- | -------------------------- |
| macOS（Apple Silicon） | `iphoto-darwin-arm64.tar.gz` |
| Windows（x64）         | `iphoto-windows-amd64.zip`   |
| Linux（x64）           | `iphoto-linux-amd64.tar.gz`  |

每个发布包都包含项目主程序`iphoto`、辅助工具`imeta`和`iphtool`、以及其他必要的文档文件。前端已经内嵌在`iphoto`里，运行时不需要安装 Go、Node 或 npm等任何依赖。

> 当前构建未做代码签名/公证。macOS 首次打开若被系统拦截，可右键选择「打开」，或执行
> `xattr -d com.apple.quarantine ./iphoto`；Windows 若出现 SmartScreen 提示，
> 选择「更多信息 → 仍要运行」。

### 2. 启动

解压发布包，把解压后的iphoto文件放到一个**固定的、可写的目录**再运行。程序会在 iphoto
可执行文件旁边创建：

- `library/`：数据库与原图，**唯一需要备份的目录**；
- `runtime/`：缩略图、预览、回收站、日志、导出，删掉也能重建。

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

启动后会自动打开浏览器访问 `http://127.0.0.1:18765`。端口固定；非 Windows 平台若端口已被占用会直接启动失败，Windows 则会打开已有地址并退出；不想要自动开浏览器时加 `-no-browser`。

关闭服务可以按 `Ctrl+C`，或在页面「设置」里点「关闭服务」。数据都在 `library/`，下次启动继续使用。

### 3. 导入第一批照片

打开「导入」页 → 填入本地照片目录的**绝对路径** → 扫描 → 开始导入。

- 支持 `jpg`、`jpeg`、`png`、`gif`、`webp`、`bmp`、`tif`、`tiff`、`avif`、`heic`、`heif` 与 `mp4`。
- 递归扫描子目录，跳过隐藏文件与符号链接；源文件只读。
- 支持按子目录导入相册：每个直属子目录创建同名普通相册；同名普通相册可合并，目录结构会在导入前预检。
- 按 SHA-256 去重：内容相同只保留一份，重复项可选择跳过或替换。
- 不支持的文件会被显式报告（总数、按后缀计数、最多 100 个明细，CSV 同步）。
- 支持 3 个 worker 并发导入、批次串行、取消，以及启动时修复中断的导入。

### 4. 备份

只需要备份 `library/`；`runtime/` 可随时删除（缩略图会按需重建）。备份时建议先关闭服务，或至少确保没有导入/同步任务在运行。

## 日常使用

### 图库与搜索

- 图库网格按行虚拟滚动，滚动到底部自动加载。
- 可按文件名、描述、标签搜索，支持布尔表达式；可按年月范围筛选、排序、按标签筛选。
- 侧边栏会显示最近使用的标签，点击即可筛选。

搜索语法：

| 写法                                       | 含义                       |
| ------------------------------------------ | -------------------------- |
| `旅行 海边` / `旅行 AND 海边`              | 同时满足（空白即隐式 AND） |
| `旅行 OR 海边`                             | 任一满足                   |
| `NOT 截图` / `-截图`                       | 取反                       |
| `(tag:旅行 OR tag:出差) AND NOT name:截图` | 括号分组                   |
| `tag:"长途 旅行"`                          | 字段 + 引号短语            |

字段前缀：`name:`（同 `file:`）、`note:`、`tag:`；不写时匹配三者。关键字大小写不敏感；若要把 `AND`/`OR`/`NOT` 当普通词搜索，请加引号。表达式无法解析时接口返回 400，页面直接显示原因。

### 查看图片

- 点击缩略图进入 PhotoSwipe 查看器，上一张/下一张、滚轮/双击缩放。
- 右上角工具栏提供 `−` / `+` / `1:1`。
- 快捷键：`A` 上一张、`D` 下一张、`W` 放大、`S` 缩小、`Q` 退出、`E` 元数据、`G` 删除。
- 左侧详情栏支持备注、拍摄时间覆盖、重命名（同步数据库与文件）、标签编辑、在系统文件浏览器中显示。
- 删除会移入回收站；删除后自动切到下一张，最后一张删除后退出查看器。
- TIFF 与 HEIC/HEIF 由服务端转成 JPEG 预览后显示；AVIF 由浏览器原生显示。

### 缩略图

- 384px 后台队列，按需触发重建，按哈希命名，可长期缓存。
- 动图 GIF、静态 WebP、BMP、TIFF、AVIF、HEIC 均可生成缩略图（动图 WebP 暂不生成）；MP4 由 ffmpeg 抽一帧，未安装 ffmpeg 时显示「▶ 视频」占位。

### 时间线

按年/月两行聚合导航，点击年份或年月筛选；页面也支持多选后批量操作。

### 标签

- 侧边栏快捷入口、标签搜索、重命名/删除。
- 标签页首项固定「未标记任何标签」，方便排查漏标。
- 批量给选中图片打标签、移除标签；查看器内可直接编辑单张图片的标签。

### 相册

- 普通相册：手动增删成员，封面自动取首图。
- 智能相册：按 `and` + `tag` + `time_range` 规则动态查询。
- 相册列表支持搜索，卡片上可直接收藏、取消收藏或删除相册。
- 从相册列表进入详情再返回时保留筛选、列表数据与滚动位置，不重新请求整页列表。

### 浏览与移动端

- 「浏览」页提供「我的收藏」「猜你喜欢」「随便看看」「最新相册」四种模式，默认进入「猜你喜欢」。
- 「我的收藏」只列出收藏相册，从未访问的相册优先，其后按最近访问时间从早到晚排列。
- 手机宽度下自动使用浏览优先布局：导航和编辑/筛选面板默认收起，可随时展开；桌面布局保持不变。

### 相似图片检测

侧边栏「相似图片」页按时间顺序只比较相邻图片的 dHash，用来找连拍/连续相似的图片：

- 可选起始时间（只检测此时间之后的图片，留空 = 全部），阈值默认 8（0–64，越小越严格）。
- 指纹按 `(内容哈希, 算法)` 缓存在 `library/library.sqlite` 的 `asset_signatures`，重复检测不再解码图片。
- 连续相似的图片归为一组；组数达到 100 时提前停止并返回。
- 结果按组展示缩略图、拍摄时间与相邻距离；点击缩略图查看原图；勾选后可「删除所选」移入回收站。

### 回收站与导出

- **回收站**：软删除、缩略图网格（文件名、删除时间、大小）、批量恢复（文件移回原 `rel_path`）、清空（二次确认）。
- **导出**：批量或按相册导出到 `runtime/exports/<名称>/`；只允许在导出目录下建子目录；文件名冲突自动加 `__hash8`；复制后校验大小。

### 从手机导入（PhoneDock）

手机端安装并打开 [PhoneDock](https://github.com/LiZeC123/PhoneDock)，点「启动服务」，按屏幕上的地址与 4 位 Token 在导入页填写即可。

1. 导入页 →「从手机导入」→ 填地址（如 `192.168.1.215:8765`，可省略 `http://`）与 Token。
2. 点「检查连接」：显示设备名、Android 版本、图片/视频总数与本次待同步数量；新设备会提示将从头读取，已知设备显示上次同步时间。
3. 选可选的导入标签 →「开始同步」。进度、取消、CSV 报告与本地导入共用同一块批次面板。

行为说明：

- **设备识别**：按「厂商 + 型号」识别，手机换 IP 只更新地址，增量进度继续；同型号的第二台手机会命中同一条记录，检查结果会提示「地址与上次不同」，可勾选「全量重扫」或先「忘记」该设备。
- **增量**：每轮开始取一次 `/v1/album/version` 作为水位，图片与视频都翻完后才把水位记成下一轮的 checkpoint；取消、鉴权失败、网络中断都不会推进进度。
- **同步账本**（`phone_media`）：记录每个媒体已同步的哈希与 generation，取消后重扫、全量重扫都不会重复下载已入库内容；上一轮失败的会在一轮开头自动重试（最多 500 条）。
- **去重**：仍以 SHA-256 内容寻址；手机上的图片若与库内已有内容相同（含不同文件名）自动跳过并计入「库内已有」。
- **删除以 PC 为准**：同步过一次的图片，之后在 iphoto 里删除（含清空回收站）不会被手机同步重新导入；要重新导入只能「忘记设备」这个显式重置入口。
- **时间**：EXIF → 文件名规则 → 手机的 `dateAdded` → 导入时间（手机拍照有 EXIF 时以 EXIF 为准）。
- **格式**：与本地导入同一白名单（含 AVIF/HEIC）；MOV/RAW 等其余格式会显式报告为「类型不支持」，不下载。
- **只读**：手机侧只读；手机删除图片不会从 iphoto 删除（保持库内不变）。下载串行，首次全量就是按体积顺序走一遍。

相关接口：

| 方法   | 路径                      | 说明                                                           |
| ------ | ------------------------- | -------------------------------------------------------------- |
| GET    | `/api/phone/devices`      | 已登记设备（不含 Token）+ 同步账本统计                         |
| POST   | `/api/phone/probe`        | 检查连接与待同步数量，不写库                                   |
| POST   | `/api/phone/sync`         | `{address,token,mode:"incremental"\|"full",tags}` → `batch_id` |
| DELETE | `/api/phone/devices/{id}` | 忘记设备（删同步记录，不动图片）                               |

Token 以明文保存在 `library/library.sqlite` 的 `phone_devices.token`（局域网单用户场景，换取的是一键增量同步的便利）；`library/` 备份会一并带走。

### 视频与特殊格式

**视频（MVP）**：`mp4` 原文件入库（哈希/校验/导出/回收站与图片一致），查看器内用原生 `<video>` 播放（支持 Range 拖动）；网格缩略图由 ffmpeg 抽帧（可选依赖，未安装时显示 ▶ 占位）；视频不参与相似图片检测，MKV 等容器仍按「不支持」报告。

> 视频缩略图需要 `PATH` 中能找到 `ffmpeg`（macOS 可 `brew install ffmpeg`，Windows 可下载官方 build 并加入 PATH）；未安装时 MP4 仍可导入和播放，设置页「运行信息」会显示 ffmpeg 状态。

**AVIF / HEIC**：

- 支持 `.avif`、`.heic`、`.heif`：原文件入库（CAS 不转码），网格 384px 缩略图照常生成。
- 查看器：TIFF 与 HEIC/HEIF 由服务端转成 2560px JPEG 预览（首次打开时生成、按哈希缓存）；AVIF 由浏览器直接显示。
- 解码用两个纯 Go 库（`gen2brain/gav1d`、`gen2brain/h265`），无 CGO，`make release` 仍可交叉编译；二进制约 +3MB。
- 方向与尺寸：缩略图、预览与详情尺寸都会应用容器旋转（iPhone 竖拍照片正常竖显），旧版本导入的 AVIF/HEIC 会在启动时自动修复一次；仅在 EXIF 里写方向、容器无 transform 的非标准 HEIC 可能不自动转正。
- 其它限制：HEIC 图像序列按主图处理；解码器不支持的 HEVC 特性会拒绝解码，该文件记为导入失败。
- HEIC 涉及 HEVC 专利、AVIF 涉及 AV1 专利：许可与声明见 [THIRD-PARTY-NOTICES.md](./THIRD-PARTY-NOTICES.md)。

### 设置与运维

- 设置页提供运行信息与备份说明、时间解析规则增删改/启停/正则测试、完整性校验（缺失/大小/哈希/孤儿文件）、导入历史清理、手动关闭服务（优雅退出，跨平台）。
- `/api/health` 可查看版本、数据库 schema 版本、活动导入批次、ffmpeg 状态。
- 日志位于 `runtime/logs/app.log`，按 10MB 滚动。

## 发布 Release

推送 `v*` tag 会自动触发 [`.github/workflows/release.yml`](./.github/workflows/release.yml)，在 GitHub Actions 中构建三平台发布包并创建 Release：

```bash
git tag v0.1.0
git push origin v0.1.0
```

发布产物：

| 平台                   | 文件                       |
| ---------------------- | -------------------------- |
| macOS（Apple Silicon） | `iphoto-darwin-arm64.tar.gz` |
| Windows（x64）         | `iphoto-windows-amd64.zip`   |
| Linux（x64）           | `iphoto-linux-amd64.tar.gz`  |

归档的顶层目录与归档同名（不带扩展名），目录内并排放置：

- iphoto、`imeta`、`iphtool`（Windows 均带 `.exe`）；
- `README.md`、`LICENSE`、`THIRD-PARTY-NOTICES.md`、`logo.png`。

说明：

- 版本号取 tag 去掉 `v` 前缀（`v1.2.3` → `1.2.3`），运行时在 `/api/health` 与日志中可见。
- 重跑同一个 tag 的 workflow 会覆盖同名归档，并移除迁移前按旧格式发布的裸二进制资产。
- 使用仓库自带的 `GITHUB_TOKEN`（`contents: write`），不需要额外配置 PAT 或 Secret；若仓库的 Actions 默认权限被设为只读，需要到 Settings → Actions → General 调整为可写。
- workflow 文件必须先合并到默认分支；tag 必须指向包含该 workflow 的提交，否则不会触发。
- Release 正文由 GitHub 自动生成（`--generate-notes`）。

本地 `make release` 会生成同样结构的三个归档到 `dist/`。版本取当前提交最近的 `v*` tag（去掉
`v` 前缀）；没有 tag 时使用 `dev`。也可以显式覆盖：

```bash
make release VERSION=1.2.3
```

## 从源码构建

### 环境要求

- Go 1.26+
- Node.js 26（见 `.nvmrc`）
- npm
- 可选：ffmpeg（视频缩略图）
- 打包发布包时还需要 `tar`、`zip`（macOS/Linux 通常已自带）

```bash
source scripts/env.sh      # 把 Go/npm 缓存指向项目内 .cache/（本仓库开发脚本）
make deps                  # 下载 Go 模块
make web-install           # 安装前端依赖
make build                 # 前端构建 + 嵌入二进制 → bin/iphoto
make run                   # 以项目根为数据目录运行，自动开浏览器
```

`make build` / `make release` 都会把版本号写入二进制：优先使用当前提交最近的 `v*` tag（去掉 `v` 前缀），没有 tag 时为 `dev`；版本可在 `/api/health` 与启动日志中看到。

开发模式（两个终端）：

```bash
make dev-backend           # 127.0.0.1:18765
make dev-web               # http://127.0.0.1:5173（/api 代理到后端）
```

### 常用命令

| 命令                                                     | 说明                                                       |
| -------------------------------------------------------- | ---------------------------------------------------------- |
| `make build` / `make run`                                | 构建单二进制 / 构建并运行                                  |
| `make dev-backend` / `make dev-web`                      | 分离开发模式                                               |
| `make typecheck` / `make test` / `make vet` / `make fmt` | 质量检查                                                   |
| `make verify`                                            | 一键环境自检（构建 + 启动 + 健康检查）                     |
| `make imeta`                                             | 构建图片元数据查看工具 `bin/imeta`                         |
| `make iphtool`                                           | 构建本地维护工具 `bin/iphtool`                             |
| `make release`                                           | 构建并归档三平台发布包到 `dist/`                           |
| `make clean` / `make clean-cache`                        | 清理产物 / 清理工具链缓存                                  |

## 技术细节

### 技术栈

| 层                | 选型                                                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------------- |
| 后端              | Go 1.26+，标准库 `net/http`（Go 1.22+ 路由模式）                                                           |
| 数据库            | SQLite（`modernc.org/sqlite`，无 CGO），WAL + 外键，页缓存 50 MiB/连接                                      |
| 图像              | `disintegration/imaging` + `rwcarlsen/goexif`；AVIF/HEIC 由 `gen2brain/gav1d`、`gen2brain/h265` 纯 Go 解码 |
| 前端              | Vue 3.5 + Vite 8 + TypeScript 6                                                                            |
| 查看器 / 虚拟滚动 | PhotoSwipe 5、vue-virtual-scroller 3                                                                       |
| 打包              | Vite 产物 `go:embed` 进单二进制                                                                            |
| 发布              | GitHub Actions + `gh release`                                                                              |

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
└── scripts/{env,verify-env,package-release}.sh
```

运行期数据（均已 `.gitignore`）：`library/`（**唯一需要备份**）、`runtime/`（可删，含缩略图、预览图、回收站、日志、导出）、`.cache/`（工具链缓存）、`bin/`（产物）、`dist/`（发布产物）。

### 固定约定

- 监听 `127.0.0.1:18765`，不自动换端口；`-no-local` 可监听所有地址。Windows 遇到端口占用会打开已有页面并退出，其他平台直接启动失败。
- 不提供 `config.json`；少量状态存 `app_settings`。
- `library/` 是唯一需要备份的目录（含手机设备的 Token 与同步账本）；`runtime/` 可随时删除（含手机导入临时文件 `runtime/tmp/`）。
- 源图片只读，删除走回收站，CAS 文件不可变。
- 备份：关闭服务后复制 `library/` 即可；恢复时把 `library/` 放回可执行文件旁边再启动。

## 项目状态与后续

**M1（存储与导入）、M2（浏览与查看）、M3（标签与相册）、M4（回收站/导出/设置）已完成；M5 打磨进行中；另外新增了「从手机（PhoneDock）增量导入」。**

已覆盖的主要能力：

- **导入**：递归扫描、SHA-256 去重、CAS 两级目录、复制后大小校验、并发/批次/取消、CSV 报告、启动修复、不支持格式显式报告。
- **浏览**：图库网格、文件名/描述/标签搜索、年月筛选、排序、自动加载、时间线聚合。
- **查看**：PhotoSwipe、缩放、快捷键、详情侧栏、重命名、元数据、删除后切下一张。
- **组织**：标签、普通相册、智能相册、批量打标签/加入相册。
- **整理**：相似图片检测、回收站、批量/相册导出。
- **手机**：PhoneDock 增量同步、设备识别、同步账本、失败重试、删除以 PC 为准。
- **运维**：健康检查、滚动日志、固定端口/路径、源文件只读、三平台交叉编译。

下一步（M5）：错误态/空状态/加载态打磨、键盘快捷键、10k 张规模下的性能检查、跨平台构建与启动/备份/恢复文档整理；P1 项：标签合并、相册封面手动设置、导出任务进度。

## 附：图片元数据工具 imeta

`imeta` 是一个独立 CLI，直接复用 `internal/metadata`，读取 PNG/JPEG 的容器结构、EXIF、XMP、ICC、IPTC 与 PNG 文本块：

```bash
make imeta
./bin/imeta /path/to/photo.jpg          # 人类可读摘要
./bin/imeta -json /path/to/photo.jpg    # 完整 JSON 报告
./bin/imeta /path/to/photos             # 递归解析目录下所有 PNG/JPEG
```

发布包内 `imeta` 与 iphoto 位于同一目录，解压后可直接运行 `./imeta ...`（Windows 为
`imeta.exe`），不需要安装 Go 或执行 `make imeta`。

- 目录模式按魔数识别图片，不依赖扩展名；其它文件计入「跳过」，隐藏文件/目录与符号链接不参与。
- 支持 `-max-chunk-size`、`-decompress-limit`、`-no-crc`、`-no-printable`、`-timeout`。
- 退出码：`0` 全部成功；`1` 有文件解析失败；`2` 参数错误。
- 查看器内按 `E` 也可以在页面中打开同样的元数据报告；当前仅 PNG/JPEG 支持，其它格式会显示明确提示。

## 附：本地维护工具 iphtool

`iphtool` 读取与 iphoto 相同的 `library/` / `runtime/` 目录，提供低频执行的维护指令，不提供常驻服务。需要先停止 iphoto，再构建并运行：

```bash
make iphtool
./bin/iphtool --base-dir . clean-history     # 预览终态导入历史，输入大写 Y 确认后清理
./bin/iphtool --base-dir . clean-derived     # 预览失去资产记录的缩略图/预览图，输入大写 Y 确认后清理
```

发布包内 `iphtool` 与 iphoto 位于同一目录，解压后可直接运行 `./iphtool ...`（Windows 为
`iphtool.exe`），不需要安装 Go 或执行 `make iphtool`。

- 两个命令都会先列出预览；只有输入大写 `Y` 才执行，其它任意输入都会取消。
- 全局选项写在命令名之前：`--base-dir DIR` 可指定数据基准目录，`--json` 输出最终 JSON 报告；`clean-history --older-than 30d` 只清理更早的批次。
- `clean-history` 只清理 `done/failed/cancelled/interrupted` 批次及其明细、相册分组，跳过 `running`；资产、相册、手机同步账本不会被删除。
- `clean-derived` 以数据库 `assets` 的 hash 为准，只删除没有任何资产记录对应的缩略图/预览图；未知文件与符号链接不动。

## 许可

本项目以 [LICENSE](./LICENSE) 授权。第三方库与 AVIF/HEIC 专利相关声明见 [THIRD-PARTY-NOTICES.md](./THIRD-PARTY-NOTICES.md)。
