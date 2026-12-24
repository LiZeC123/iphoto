# 相册查询优化、浏览模式与相册主页交互

> 状态：已实现，等待在真实浏览器中手工验收 UI。前序方案见
> [02-browse-and-album-import-design.md](02-browse-and-album-import-design.md)。
>
> 2026-12-25 更新：「最新相册」后续改为按最久未访问排序，不再以导入时间排序；
> 新口径见 [07-album-pagination-and-incremental-backup.md](07-album-pagination-and-incremental-backup.md) 第 2.4 节。

## 1. 已确认口径

- `ListAlbums` 的 N+1 查询改为“轻量基本信息 + 按需批量统计”和 SQL 游标分页。
- 相册主页的收藏按钮沿用现有收藏接口；删除只删除相册记录，不动图片，并保留明确确认。
- 相册列表仅在“相册列表 → 详情 → 返回”的一次站内往返内恢复数据与滚动位置，不重新请求整页列表；整页刷新不保证。
- SQLite `cache_size` 为每连接 50 MiB。当前最多 4 个连接，主数据库页缓存理论上限约 200 MiB。
- 「我的收藏」和「最新相册」每页 40 条，其余浏览模式仍为 20 条。
- 浏览页四个模式依次为「我的收藏」「猜你喜欢」「随便看看」「最新相册」，默认选中「猜你喜欢」。
- 「我的收藏」只展示已收藏相册；从未访问的相册排最前，其余按 `last_visited_at` 从早到晚排序，访问时间相同时按 `id` 升序。
- 访问一个相册后不立即重排当前队列，下次进入「我的收藏」时使用新的访问时间排序。
- 不建立性能基准数据，也不采集或记录开发机耗时；优化效果由验证环境人工测试。
- 不进行浏览器自动化 UI 测试；界面交互由真实浏览器人工验收。

## 2. 相册查询拆分与批量统计

原来的 `ListAlbums` 先读取全部相册，再对每个相册分别查询数量和封面。智能相册的封面查询
还会调用完整的分页查询并再次 `COUNT(*)`。没有显式封面时，`M` 个普通相册、`S` 个智能相册
约产生 `1 + 2M + 3S` 次 SQL 往返。

现在把职责拆开：

| 用途 | 读取内容 |
| --- | --- |
| `ListAlbumHeaders` | 名称、类型、描述、规则、收藏、访问信息等基本字段，不算 `Count`/自动封面 |
| `ListRecentAlbumHeaders` | 按 `(created_at, id)` 游标读取一页基本字段，并额外返回游标后剩余总数 |
| `ListFavoriteAlbumHeaders` | 只读 `favorite = 1`，按未访问优先、访问时间从早到晚的游标读取一页 |
| `FillAlbumStats` | 只为本次要展示的相册补齐数量和缺失封面 |
| `ListAlbums` | 保留原签名和返回字段；内部在同一个读事务中读取基本信息并批量统计 |

调用方据此调整：

- 相册主页仍需要所有命中相册的完整卡片数据，因此过滤后再批量统计；搜索和类型过滤仍在 SQL 完成。
- 浏览页「猜你喜欢」「随便看看」必须读取全部候选，但只读取基本信息并运行原抽样/推荐算法；最终只给
  实际返回的至多 20 个相册补齐数量与封面。
- 「最新相册」「我的收藏」把游标和 `LIMIT` 放进 SQL，只读取并统计当前页，不再先加载全部相册。
- 现有返回字段、筛选条件、可见性规则（只统计 `ready`）和显式 `cover_hash` 优先规则不变。

普通相册的数量使用一次按相册分组的查询，自动封面通过每个相册的关联标量子查询取排序后的
第一张（保留 `LIMIT 1` 的 top-1 查询，不为全部成员统一计算窗口序号）；
用 `IN` 分批避免超出 SQLite 参数上限。智能相册的任意 AST 规则无法共用同一个 `GROUP BY`，
但仍只针对当前需要统计的相册，复用原有 `parseSmartRule`/`buildSmartWhere`，将规则合并成
分批的 `UNION ALL` 标量子查询；每条规则的数量与封面在同一次查询中完成，不再重复计数。
规则值仍全部走参数绑定。

本次不增加持久化数量/封面缓存，也不新增表或统计列。数量受图片状态、相册成员、资产增删和
智能规则影响，跨请求缓存需要覆盖这些写入路径的失效逻辑。

### 查询计划回归与修复

首版批量查询使用了普通 `JOIN`。SQLite 对带 `album_id IN (...)` 和 `a.status = 'ready'`
的批量查询选中了相反的计划：先按 `idx_assets_status` 扫描所有就绪资产，再用资产 hash 为
每个相册 ID 探测，随相册数量放大，实测从约 1.5 秒退化到 7–15 秒。

修复内容：

- 计数和封面查询都使用 `album_items ai CROSS JOIN assets a` 固定连接顺序：先通过
  `album_items(album_id, hash)` 主键定位成员，再按资产主键查 `ready` 状态。
- 封面从全量窗口函数改为 `albums al` 上每个相册的关联标量子查询，仍只返回一张。
- 迁移 `006_album_stats_covering_index.sql` 增加两个覆盖索引：
  `assets(hash, status)` 用于计数，`assets(hash, status, original_name COLLATE NOCASE)` 用于封面。
  查询从每个成员都回表读取 `assets`，变为只读较窄的覆盖索引。
- 新增查询计划测试 `TestAlbumStatsQueriesKeepCoveringIndexJoinOrder`，要求计划从
  `album_items` 的覆盖主键索引和对应资产的覆盖索引开始，禁止再次从 `assets` 状态索引或全表开始。
  该测试与合成临时数据库的排查一起防止同类退化复发；不落盘性能数据或文件样本。

### 相册详情成员分页的同类修复

`GET /api/albums/{id}/items` 曾经超过 1 秒。排查发现两个叠加问题：

- `AlbumPage` 与 `AlbumMonths` 只为读取相册类型和规则，却调用了完整的 `GetAlbum`，
  导致一次成员请求额外汇总数量、排序封面并重复扫描（智能相册还会重复执行规则计数）。
  新增 `albumQueryMeta` 只读 `type`/`rule_json`；成员分页和月份聚合直接使用它。
  `AddAlbumItems` 与 `UpdateAlbum` 也改用同一轻量读取，避免只判断类型时做完整卡片统计。
- 加入覆盖索引后，SQLite 又把单相册成员查询（成员分页、数量、自动封面、月份、删除影响）
  改成了先沿 `idx_assets_status` 扫描所有 `ready` 资产，再反查相册成员。
  这些查询现在同样使用 `album_items ai CROSS JOIN assets a`，固定从相册成员主键出发。

新增 `TestAlbumItemQueriesKeepMembershipIndexJoinOrder`，覆盖成员分页、计数、首封面、月份和
删除影响查询的查询计划，要求从 `album_items` 主键开始。

## 3. SQLite 页缓存

[`internal/store/store.go`](../internal/store/store.go) 在 SQLite DSN 中加入
`cache_size(-51200)`，即每个连接 50 MiB（负值表示 KiB）。通过 DSN 的 `_pragma` 设置，
保证连接池中后来新建的连接同样生效，而不是只修改首次执行 `PRAGMA` 的连接。

`cache_size` 是每连接上限，当前连接池最多 4 个连接，因此主数据库页缓存理论上限约 200 MiB；
按访问逐步占用，不会在启动时立即分配。它只缓存已经访问过的页面，不是数据库预读；首次访问
仍可能有磁盘 I/O，超过单连接预算后仍会淘汰页面。

测试会同时占用 4 个连接，逐个确认 `PRAGMA cache_size = -51200`。

## 4. 「我的收藏」与浏览模式

迁移 `005_favorite_album_visit_order.sql` 新增部分索引：

```sql
CREATE INDEX IF NOT EXISTS idx_albums_favorite_visited
    ON albums(last_visited_at, id) WHERE favorite = 1;
```

`last_visited_at ASC` 在 SQLite 中把 `NULL` 放在最前，正好表示从未访问的收藏相册最优先；
同一时间戳用 `id ASC` 稳定排序。游标保存最后一条的 `(last_visited_at 或 NULL, id)`，并用
`LIMIT + 1` 判断是否有下一页；返回结构仍是原 `items / total / next_cursor`。

前端模式文案与内部值如下：

| 显示文字 | 内部值 | 加载方式 |
| --- | --- | --- |
| 我的收藏 | `favorites` | 40 条/页，滚动触底自动加载 |
| 猜你喜欢 | `recommended` | 原推荐算法，20 条，换一批 |
| 随便看看 | `random` | 原随机算法，20 条，换一批 |
| 最新相册 | `recent` | 40 条/页，滚动触底自动加载 |

接口不传 `mode` 时默认 `recommended`，前端初始模式也是 `recommended`。在「我的收藏」中取消
收藏会立即从当前队列移除该卡片；删除、补页和幻灯片到队尾仍使用既有队列规则。访问回报会更新
`last_visited_at`，但当前队列顺序保持稳定，下一次进入该模式才按新顺序读取。

浏览页使用文档流网格，在列表尾部放置 `IntersectionObserver` 哨兵：桌面滚动 `.main`、手机滚动
页面时都按视口判断，提前约 400px 触发加载。每页结束后重新观察，以覆盖新内容仍不足一屏的情况；
加载中、失败、无下一页或非自动加载模式不会重复触发。失败时保留当前数据和游标，显示明确“重试”
按钮，不在错误上自动重试。滚动、删除后补页和幻灯片到队尾共用同一个按序加载入口。

## 5. 相册主页操作与列表返回恢复

浏览页和相册主页共用 `AlbumCardActions`：左下心形收藏、右上“⋯”菜单与删除按钮保持同一套样式
和无障碍属性。相册主页的卡片重构为“打开内容按钮 + 独立操作按钮”，避免按钮嵌套。删除只调用
相册删除接口并保留确认，不会触发浏览页的“独占图片移入回收站”语义。

[`web/src/state/albumList.ts`](../web/src/state/albumList.ts) 保存一次详情往返所需的内存快照：
搜索词、类型筛选、列表数据、`.main` 的 `scrollTop` 与 `window.scrollY`。路由离开相册主页进入
详情时保留快照；路由回到相册主页时取出并直接渲染，不调用列表接口，也不显示加载中状态；进入
其他页面则丢弃快照。从其他页面重新进入相册主页、整页刷新或从无快照的详情直接返回时，都按
原逻辑重新加载。

详情页的收藏、删除以及加载到的新数量/封面通过 `patchAlbumListSnapshot` /
`removeAlbumFromListSnapshot` 只更新快照中的对应相册。返回后先等 DOM 恢复，再按实际滚动容器
分两帧恢复位置。该机制不把列表写入 `localStorage` 或其它持久化存储。

## 6. 验证

- `go test ./...`：新增查询正确性（普通/智能相册数量与封面、隐藏图片排除、游标遍历）、
  收藏排序（未访问、访问时间、相同时间、非收藏排除）、分页、每连接页缓存、迁移 v5/v6 索引，
  以及批量统计查询的 SQLite `EXPLAIN QUERY PLAN` 回归测试。
- `go vet ./...`。
- `npm run typecheck`、`npm run build`。
- 真实浏览器人工验收：四模式文字与默认项、两种自动加载、取消收藏后的队列、相册主页操作、
  从详情返回后的滚动位置、整页刷新行为、页缓存或耗时观感。
