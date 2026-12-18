# 隐藏图片（vault 启动模式）

> 本文件只记录「隐藏图片」这一功能。`README.md` 与 `docs/01-requirements.md` 不包含该功能说明。
>
> 定位：让部分照片不出现在日常浏览界面里，**不是加密，也不是权限系统**。普通模式通过 UI 无法感知隐藏功能，但接口层不做鉴权（见第 7 节）。
>
> **UI 验证约定（强制）**：禁止使用无头浏览器、CDP、Playwright/Puppeteer 等任何浏览器自动化手段直接验证本项目界面。所有 UI 行为必须由**人工在真实浏览器中手动验证**；自动化只允许覆盖 Go 测试、`go vet`、前端类型检查与构建。详见第 8 节。

## 1. 启动方式

```bash
# 普通模式（无参数）
./bin/iphoto

# 隐藏图片模式
./bin/iphoto --profile=vault
```

- `-h` 中只显示 `-profile string 启动模式（默认为普通模式，仅接受预设值）`，不枚举 `vault`。
- 未知 profile 直接报错退出（退出码 2），错误信息也不列出合法值。
- `-no-browser`、`-no-local` 与 profile 正交，可组合使用。
- 模式只属于本次进程，不写配置文件、不写 `app_settings`。重启为普通模式后，隐藏集合仍保存在库里，只是 UI 不再提供入口。
- 端口仍固定为 `127.0.0.1:18765`：普通实例运行时无法再启动 vault 实例，需要先关闭普通实例。

## 2. 数据模型

不新增表、不新增迁移，`schema_version` 仍为 3。

| 字段 | 取值 | 说明 |
|---|---|---|
| `assets.status` | `'hidden'` | 隐藏状态 |
| `assets.deleted_at` | `NULL` | 隐藏不是删除，不写删除时间 |

已有 `idx_assets_status` 索引覆盖状态过滤。

隐藏只改状态，**不搬文件、不改 `rel_path`、不动标签/相册/备注/拍摄时间**：

- 原图仍在 `library/blobs/...`，仍占用空间；
- 标签关联、相册成员关系保留；
- `library/` 备份会原样带走隐藏状态；`runtime/` 可删（缩略图会按需重建）。

状态迁移：

```
importing ──► ready ──hide──► hidden
                ▲               │
                └──unhide───────┘

ready ──delete──► trashed ──restore──► ready
hidden ──delete──► 拒绝（HTTP 409）
trashed ──hide──► 拒绝
```

- hide 只接受 `ready`；对已 `hidden` 的资产幂等成功；`trashed/missing/importing` 逐项报错。
- unhide 只接受 `hidden`；对已 `ready` 的资产幂等成功；其它状态逐项报错。
- 隐藏图片只能先解除隐藏，再按普通流程删除（移入回收站）。

## 3. 启动模式下发

`GET /api/health` 增加字段：

```json
{ "status": "ok", "hidden_mode": true }
```

- 普通模式为 `false`，vault 模式为 `true`。
- 前端只根据该字段决定是否渲染隐藏入口；普通模式下侧边栏、图库批量栏都不会出现隐藏相关文案与按钮。
- 前端 health 请求收敛在 `web/src/state/session.ts`，App、路由守卫共用一次请求。

## 4. 接口

### 4.1 新增

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| GET | `/api/hidden` | `q`/`tag`/`untagged`/`from`/`to`/`sort`/`page`/`page_size` | 与 `/api/assets` 相同的 `AssetPage`，只含 `hidden` |
| GET | `/api/hidden/months` | — | `{"months":[{"month":"YYYY-MM","count":N}]}` |
| POST | `/api/hidden/hide` | `{"hashes":[...]}`（1–500） | `{"hidden":N,"results":[{"hash","ok","error?"}]}` |
| POST | `/api/hidden/unhide` | `{"hashes":[...]}`（1–500） | `{"unhidden":N,"results":[...]}` |

说明：

- `/api/hidden` 的搜索、标签、年月、排序、分页直接复用图库的 `store.ListAssets`，标签等表结构完全复用。
- 批量接口逐项处理：单张失败不影响其它张，前端会显示失败数量与第一条错误。
- 这些接口**不校验启动模式**：普通模式 `curl` 也能调用。这是有意为之（见第 7 节）。
- `GET /api/assets?status=hidden` 仍然返回 400，`allowedStatuses` 未加入 `hidden`；隐藏查询统一走 `/api/hidden`。

### 4.2 现有接口调整

| 接口 | 调整 |
|---|---|
| `GET /api/assets/{hash}/file` | 放行 `hidden`（隐藏页查看器需要） |
| `GET /api/assets/{hash}/preview` | 放行 `hidden` |
| `GET /api/assets/{hash}/metadata` | 放行 `hidden` |
| `GET /api/assets/{hash}/thumb` | 缩略图缺失时，`hidden` 也会入队生成 |
| `POST /api/assets/{hash}/rename` | 允许 `hidden`，方便隐藏期间整理文件名 |
| `DELETE /api/assets/{hash}` | `hidden` 返回 `409 {"error":"隐藏图片不可删除，请先解除隐藏"}` |
| `POST /api/assets/batch/delete` | 命中 `hidden` 的项返回 `ok:false`，整体仍 200 |
| `POST /api/assets/batch/export` | 不变：只有 `ready` 可导出，隐藏图片即使传 hash 也会失败 |

`PATCH /api/assets/{hash}`（备注/时间覆盖）、标签批量接口、`reveal` 等原本就不限制状态，隐藏期间可继续使用。

## 5. 前端

### 5.1 普通模式（无感知）

- 侧边栏仍是原来的 8 项，没有「隐藏图片」。
- 图库底部批量栏没有「隐藏图片」按钮。
- 直接访问 `/hidden` 会被路由守卫重定向回 `/`。
- 图库、时间线、标签计数、相册、相似检测、回收站、导出、完整性校验都不包含隐藏资产。
- 再次导入已隐藏的同一内容时，导入报告只显示「库中已有相同内容，已跳过」，不显示隐藏资产的原文件名。

### 5.2 vault 模式

- 侧边栏在「导入」与「回收站」之间新增「隐藏图片」。
- 图库进入选择后，底部批量栏新增「隐藏图片」按钮；点击直接隐藏，无二次确认。
- 隐藏页 `/hidden`：
  - 布局与时间线一致：顶部年/月两行 chips + 网格 + 滚动加载 + 查看器；
  - 「选择」按钮与年份 chips 同一行并靠右；年份很多时 chips 在自己的区域内换行，不会覆盖按钮；
  - 只列出隐藏资产，年月计数来自 `/api/hidden/months`；
  - 支持「选择」多选，底部批量条提供「解除隐藏」；
  - 空状态提示回图库选择图片后点「隐藏图片」；
  - 页面不提供刷新按钮，也不显示额外说明文字。
- 隐藏页查看器：
  - 删除按钮替换为「解除隐藏（G）」；
  - `G` 快捷键在隐藏模式下执行解除隐藏（与普通模式下 `G` 删除的位置保持一致）；
  - 重命名、备注、标签、时间覆盖、元数据、在文件浏览器中显示仍可用。
- 时间线页同时支持多选：与图库共用 `useAssetSelection` + `AssetSelectionBar`，批量操作（标签、相册、导出、移入回收站，以及 vault 模式下的隐藏）行为一致；「选择/全选/退出选择」与年份 chips 同一行并靠右。

### 5.3 复用组件

| 文件 | 作用 |
|---|---|
| `web/src/composables/useAssetSelection.ts` | 图库/时间线/隐藏页共用的多选状态、Shift 连选、全选、清空 |
| `web/src/components/AssetSelectionBar.vue` | 共用底部批量条：图库/时间线用 library 模式，隐藏页用 hidden 模式 |
| `web/src/state/session.ts` | health 缓存与 `hiddenMode` 计算属性 |
| `web/src/api/hidden.ts` | 隐藏接口封装 |

## 6. 可见性矩阵

| 功能/查询 | 过滤条件 | hidden 资产 |
|---|---|---|
| 图库 `GET /api/assets` | 默认 `status='ready'` | 不出现 |
| 时间线年月/列表 | `status='ready'` | 不出现、不计数 |
| 标签列表、未标记数 | `a.status='ready'` | 不计入 |
| 普通相册成员/计数/封面/月份 | `a.status='ready'` | 不出现、不计入 |
| 智能相册 | `a.status='ready'` | 不出现 |
| 相似检测候选 | `a.status='ready'` | 不参与 |
| 回收站 | `status='trashed'` | 不出现 |
| 导出 | 仅 `ready` 可导出 | 不可导出 |
| 完整性校验 | 只检查 `ready` | 不检查、不报告 |
| 孤儿文件扫描 | 引用所有状态的 `rel_path` | 不误判为孤儿 |
| 重复导入 / 手机同步 | 新增 hidden 分支 | 通用跳过，不显示原名 |
| 待处理重复项列表 | 关联资产为 `hidden` 时不返回 | 普通模式看不到隐藏文件名 |
| 隐藏页列表/年月 | `status='hidden'` | 唯一可见入口 |

## 7. 已知限制与边界

1. **不是保密功能**：知道 hash 可以直接调用 `GET /api/assets/{hash}`、`/file`、`/preview`、`/metadata`；`/api/hidden` 在普通模式也可调用。API 层没有鉴权。
2. **前端产物包含隐藏页代码**：`HiddenView` 是懒加载 chunk，普通模式不会加载，但 `web/dist` 中仍有对应文件。若需要“连代码都看不到”，需要单独的构建产物或服务端门禁，本功能不做到这一步。
3. **完整性校验不覆盖隐藏资产**：隐藏原图若被外部删除/损坏，隐藏页会显示缩略图或原图 404，不会自动标记 `missing`。这是为了不让普通模式的校验报告出现隐藏文件名。
4. **隐藏会暂时改变相册/标签计数**：隐藏期间不计入，解除隐藏后恢复；成员关系与标签本身不删除。
5. **显式相册封面**：当前没有接口可以写入 `albums.cover_hash`，因此不会出现“封面引用隐藏图”；将来若开放封面设置，需要在封面查询里补 `status='ready'` 校验。
6. **视频同样适用**：隐藏视频后，隐藏页会显示视频缩略图/播放器，解除隐藏逻辑与图片一致。
7. **备份/恢复**：`library/library.sqlite` 中的 `status='hidden'` 会随备份迁移；恢复后再次以 `--profile=vault` 启动即可看到。
8. **单实例**：固定端口，vault 与普通实例不能同时运行。

## 8. 验证

> **强制约定：禁止使用浏览器自动化验证 UI。**
>
> 不得使用无头 Chrome、Chrome DevTools Protocol、Playwright、Puppeteer、Selenium 或任何同类工具直接打开本项目页面做自动化断言/截图/点击。界面行为必须由**人工在真实浏览器中手动操作并确认**。自动化只允许覆盖：Go 测试、`go vet`、前端 `typecheck`、前端构建。浏览器自动化得到的“通过”结论不作为验收依据。

自动化（不含 UI）：

```bash
make test        # 含 store/httpapi/importer 的隐藏用例
make vet
make typecheck
make build
```

手工验收：

1. 无参数启动：侧边栏 8 项、无隐藏入口；`/hidden` 重定向；`curl /api/health` 的 `hidden_mode=false`。
2. `--profile=vault` 启动：侧边栏「导入」与「回收站」之间出现「隐藏图片」。
3. 图库选择两张 → 底部「隐藏图片」→ 图库、时间线、标签计数、相册中消失；隐藏页出现两张。
4. 隐藏页年月 chips 计数正确；点击图片打开查看器，按钮为「解除隐藏」，按 `G` 同样解除。
5. `curl -X DELETE /api/assets/<隐藏hash>` 返回 409。
6. 隐藏页多选「解除隐藏」→ 图片回到图库/时间线，标签计数恢复。
7. 普通模式重启：隐藏集合仍在，UI 无任何入口；再次 vault 启动仍可见。
8. 再次导入已隐藏文件：导入报告显示「库中已有相同内容，已跳过」，不含原名。

## 9. 代码位置

| 层 | 文件 |
|---|---|
| 状态迁移 | `internal/store/hidden.go` |
| 隐藏页年月 | `internal/store/timeline.go`（`HiddenTimelineMonths`） |
| HTTP 接口 | `internal/httpapi/hidden.go`、`internal/httpapi/server.go` |
| 删除门禁 | `internal/httpapi/assets.go`（`errHiddenAsset` / `trashAsset`） |
| 可见状态 | `internal/httpapi/assets.go`（`assetViewable`），preview/metadata 复用 |
| 导入去重 | `internal/importer/importer.go`；重命名放行在 `internal/importer/rename.go`；待处理重复项过滤在 `internal/store/imports.go` |
| 启动参数 | `cmd/app/main.go`（`resolveProfile`） |
| 前端页面 | `web/src/views/HiddenView.vue`、`web/src/views/GalleryView.vue`、`web/src/views/TimelineView.vue` |
| 前端复用 | `web/src/composables/useAssetSelection.ts`、`web/src/components/AssetSelectionBar.vue`、`web/src/state/session.ts` |
