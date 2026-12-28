<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

import { importApi } from '@/api/import'
import { basename, errorMessage, settingsApi } from '@/api/settings'
import type {
  AlbumDirectoryScan,
  DuplicateItem,
  ImportBatch,
  ImportProgress,
  ImportScan,
  UnsupportedInfo,
} from '@/api/types'
import PageShell from '@/components/PageShell.vue'
import PhoneImportPanel from '@/components/PhoneImportPanel.vue'
import TagSelector from '@/components/TagSelector.vue'
import UnsupportedReport from '@/components/UnsupportedReport.vue'
import { useCompactLayout } from '@/composables/useCompactLayout'
import { formatBytes, formatDate, formatPercent } from '@/utils/format'

type ImportTab = 'files' | 'albums' | 'phone'

const activeTab = ref<ImportTab>('files')
const path = ref('')
// 本地两个 tab 共用同一份路径与标签输入；手机 tab 的表单状态留在 PhoneImportPanel 内。
const importMode = computed<'files' | 'albums'>(() =>
  activeTab.value === 'albums' ? 'albums' : 'files',
)
const importTags = ref<string[]>([])
const moveSource = ref(true)
const scan = ref<ImportScan | null>(null)
const albumScan = ref<AlbumDirectoryScan | null>(null)
const scanning = ref(false)
const starting = ref(false)
const progress = ref<ImportProgress | null>(null)
const duplicates = ref<DuplicateItem[]>([])
const error = ref('')
const notice = ref('')
const busy = ref(new Set<number>())
const batches = ref<ImportBatch[]>([])
const compact = useCompactLayout()
const optionsOpen = ref(false)

let timer: ReturnType<typeof setTimeout> | undefined

const batchId = computed(() => progress.value?.batch_id ?? 0)
const running = computed(() => progress.value?.status === 'running')
const isPhone = computed(() => progress.value?.source === 'phone')
const isAlbumImport = computed(() => (progress.value?.groups?.length ?? 0) > 0)
const canStartAlbumImport = computed(
  () => Boolean(albumScan.value && albumScan.value.issues.length === 0 && albumScan.value.total > 0),
)
const percent = computed(() =>
  formatPercent(progress.value?.processed ?? 0, progress.value?.total ?? 0),
)
const reportUrl = computed(() => (batchId.value ? importApi.reportUrl(batchId.value) : ''))
function emptyUnsupported(): UnsupportedInfo {
  return { total: 0, by_ext: [], files: [], truncated: false }
}

const STATUS_LABELS: Record<string, string> = {
  running: '进行中',
  done: '已完成',
  cancelled: '已取消',
  failed: '失败',
  interrupted: '已中断',
}
const GROUP_STATUS_LABELS: Record<string, string> = {
  pending: '等待处理',
  running: '导入中',
  done: '已归属相册',
  failed: '失败',
  cancelled: '已取消',
  interrupted: '已中断',
}
const statusText = computed(() => {
  const status = progress.value?.status ?? ''
  return STATUS_LABELS[status] ?? status
})

function clearTimer(): void {
  if (timer) {
    clearTimeout(timer)
    timer = undefined
  }
}

async function refresh(id: number): Promise<void> {
  try {
    const snapshot = await importApi.progress(id)
    progress.value = snapshot
    if (snapshot.status === 'running') {
      clearTimer()
      timer = setTimeout(() => void refresh(id), 500)
    } else {
      clearTimer()
      await loadDuplicates(id)
      void loadBatches()
    }
  } catch (err) {
    clearTimer()
    error.value = errorMessage(err)
  }
}

async function loadDuplicates(id: number): Promise<void> {
  if (!id) return
  try {
    duplicates.value = (await importApi.duplicates(id)).items
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function doScan(): Promise<void> {
  error.value = ''
  notice.value = ''
  scanning.value = true
  try {
    scan.value = null
    albumScan.value = null
    if (importMode.value === 'albums') {
      albumScan.value = await importApi.scanAlbums(path.value.trim())
    } else {
      scan.value = await importApi.scan(path.value.trim())
    }
  } catch (err) {
    scan.value = null
    albumScan.value = null
    error.value = errorMessage(err)
  } finally {
    scanning.value = false
  }
}

async function startImport(): Promise<void> {
  error.value = ''
  notice.value = ''
  starting.value = true
  try {
    const { batch_id } =
      importMode.value === 'albums'
        ? await importApi.startAlbums(path.value.trim(), importTags.value, moveSource.value ? 'move' : 'copy')
        : await importApi.start(path.value.trim(), importTags.value, moveSource.value ? 'move' : 'copy')
    scan.value = null
    albumScan.value = null
    duplicates.value = []
    progress.value = {
      batch_id,
      status: 'running',
      total: 0,
      processed: 0,
      imported: 0,
      duplicate_skipped: 0,
      duplicate_pending: 0,
      failed: 0,
      unsupported: emptyUnsupported(),
      started_at: '',
    }
    if (compact.value) optionsOpen.value = false
    clearTimer()
    timer = setTimeout(() => void refresh(batch_id), 300)
    void loadBatches()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    starting.value = false
  }
}

function chooseTab(next: ImportTab): void {
  activeTab.value = next
}

async function cancelImport(): Promise<void> {
  if (!batchId.value) return
  try {
    await importApi.cancel(batchId.value)
    notice.value = '已请求取消，正在停止…'
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function resolveOne(id: number, action: 'skip' | 'replace'): Promise<void> {
  busy.value.add(id)
  try {
    await importApi.resolve(batchId.value, [{ id, action }])
    duplicates.value = duplicates.value.filter((item) => item.id !== id)
    notice.value = action === 'replace' ? '已替换库内文件名' : '已跳过'
    await refresh(batchId.value)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    busy.value.delete(id)
  }
}

async function resolveAll(action: 'skip' | 'replace'): Promise<void> {
  if (!duplicates.value.length) return
  const items = duplicates.value.map((item) => ({ id: item.id, action }))
  try {
    await importApi.resolve(batchId.value, items)
    duplicates.value = []
    notice.value = action === 'replace' ? '已全部替换' : '已全部跳过'
    await refresh(batchId.value)
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function cleanup(): Promise<void> {
  if (!batchId.value) return
  if (!window.confirm('清理该批次的导入明细？报告 CSV 将不再可用（图片不受影响）。')) return
  try {
    const res = await importApi.cleanup(batchId.value)
    duplicates.value = []
    notice.value = `已清理 ${res.deleted} 条导入明细`
    void loadBatches()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function loadBatches(): Promise<void> {
  try {
    batches.value = (await settingsApi.batches()).items
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function cleanupBatch(batch: ImportBatch): Promise<void> {
  if (!window.confirm(`清理批次 #${batch.id} 的导入明细？CSV 报告将不可用（图片不受影响）。`)) return
  try {
    const res = await importApi.cleanup(batch.id)
    notice.value = `已清理 ${res.deleted} 条导入明细`
    await loadBatches()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

/** 手机面板启动同步后，立刻接管进度显示（沿用现有的轮询逻辑）。 */
function onPhoneStarted(batchId: number): void {
  scan.value = null
  duplicates.value = []
  progress.value = {
    batch_id: batchId,
    status: 'running',
    total: 0,
    processed: 0,
    imported: 0,
    duplicate_skipped: 0,
    duplicate_pending: 0,
    failed: 0,
    unsupported: emptyUnsupported(),
    started_at: '',
    source: 'phone',
  }
  clearTimer()
  timer = setTimeout(() => void refresh(batchId), 300)
  void loadBatches()
}

onMounted(async () => {
  void loadBatches()
  try {
    const settings = await settingsApi.all()
    path.value = settings.last_import_path ?? ''
    const active = await importApi.active()
    if (active.batch_id) {
      progress.value = {
        batch_id: active.batch_id,
        status: 'running',
        total: 0,
        processed: 0,
        imported: 0,
        duplicate_skipped: 0,
        duplicate_pending: 0,
        failed: 0,
        unsupported: emptyUnsupported(),
        started_at: '',
      }
      await refresh(active.batch_id)
    }
  } catch (err) {
    error.value = errorMessage(err)
  }
})

onBeforeUnmount(clearTimer)
</script>

<template>
  <PageShell title="导入" subtitle="从本地目录或手机（PhoneDock）导入到 library/。">
    <div class="import-tabs" role="tablist" aria-label="导入方式">
      <button
        id="import-tab-files"
        class="import-tab"
        :class="{ active: activeTab === 'files' }"
        type="button"
        role="tab"
        aria-controls="import-local-panel"
        :aria-selected="activeTab === 'files'"
        @click="chooseTab('files')"
      >
        递归导入目录
      </button>
      <button
        id="import-tab-albums"
        class="import-tab"
        :class="{ active: activeTab === 'albums' }"
        type="button"
        role="tab"
        aria-controls="import-local-panel"
        :aria-selected="activeTab === 'albums'"
        @click="chooseTab('albums')"
      >
        按子目录导入相册
      </button>
      <button
        id="import-tab-phone"
        class="import-tab"
        :class="{ active: activeTab === 'phone' }"
        type="button"
        role="tab"
        aria-controls="import-phone-panel"
        :aria-selected="activeTab === 'phone'"
        @click="chooseTab('phone')"
      >
        从手机导入
      </button>
    </div>

    <div
      v-show="activeTab !== 'phone'"
      id="import-local-panel"
      class="import-tab-panel"
      role="tabpanel"
      aria-label="本地导入"
    >
      <div class="mobile-panel-toggle">
        <button class="btn" type="button" :aria-expanded="optionsOpen" @click="optionsOpen = !optionsOpen">
          {{ optionsOpen ? '收起导入选项' : '展开导入选项' }}
        </button>
      </div>
    <div v-show="!compact || optionsOpen" class="import-options">
    <section class="panel">
      <div class="panel-head">
        <h2>{{ importMode === 'albums' ? '按子目录导入为相册' : '从本地目录导入' }}</h2>
      </div>
      <label class="field-label" for="src-path">源目录</label>
      <div class="toolbar">
        <input
          id="src-path"
          v-model="path"
          class="input grow"
          placeholder="/Users/you/Pictures/2023"
          spellcheck="false"
        />
        <button class="btn" :disabled="scanning || running || !path.trim()" @click="doScan">
          {{ scanning ? '扫描中…' : '扫描' }}
        </button>
        <button
          class="btn btn-primary"
          :disabled="
            starting ||
            running ||
            !path.trim() ||
            (importMode === 'albums' && !canStartAlbumImport)
          "
          @click="startImport"
        >
          {{ starting ? '启动中…' : '开始导入' }}
        </button>
      </div>
      <p v-if="importMode === 'files' && scan" class="hint">
        扫描到 <strong>{{ scan.total }}</strong> 个可导入文件<template v-if="scan.unreadable"
          >，{{ scan.unreadable }} 个路径不可读</template
        ><template v-if="scan.unsupported.total"
          >，<strong class="warn-text">{{ scan.unsupported.total }}</strong> 个文件类型不支持</template
        >。<span class="mono dim">{{ scan.path }}</span>
      </p>
      <template v-if="importMode === 'albums' && albumScan">
        <p class="hint">
          结构预检：<strong>{{ albumScan.groups.length }}</strong> 个子目录，
          <strong>{{ albumScan.total }}</strong> 个可导入文件。
          <span class="mono dim">{{ albumScan.path }}</span>
        </p>
        <div v-if="albumScan.issues.length" class="banner error album-scan-issues" role="alert">
          <strong>目录结构不符合要求，尚未导入任何文件：</strong>
          <ul>
            <li v-for="issue in albumScan.issues" :key="issue">{{ issue }}</li>
          </ul>
        </div>
        <div
          v-if="albumScan.warnings.length"
          class="banner album-scan-warnings"
          role="status"
        >
          <strong>以下子目录没有可导入的内容，将跳过且不创建相册：</strong>
          <ul>
            <li v-for="warning in albumScan.warnings" :key="warning">{{ warning }}</li>
          </ul>
        </div>
        <div v-if="albumScan.total === 0 && !albumScan.issues.length" class="banner">
          没有可导入的内容，无法开始导入。
        </div>
        <div v-if="albumScan.groups.length" class="album-preview-list">
          <div v-for="group in albumScan.groups" :key="group.source_path" class="album-preview-row">
            <div>
              <strong>{{ group.name }}</strong>
              <span class="dim">{{ group.source_path }}</span>
            </div>
            <span>
              {{ group.file_count }} 张<template v-if="group.file_count === 0"> · 将跳过</template>
            </span>
          </div>
        </div>
      </template>
      <UnsupportedReport v-if="importMode === 'files' && scan" :info="scan.unsupported" />
      <label class="move-option">
        <input v-model="moveSource" type="checkbox" />
        <span>
          移动原文件（默认）
          <small class="dim">仅限与图库位于同一文件系统；跨文件系统会拒绝并提示改用复制模式。成功后源路径会消失。</small>
        </span>
      </label>
      <label class="field-label import-tag-label" for="import-tags">导入标签（可选）</label>
      <TagSelector id="import-tags" v-model="importTags" placeholder="选择或输入标签，导入完成后统一添加" />

      <p v-if="importMode === 'albums'" class="hint dim">
        指定目录下只能有一层相册子目录：每个直属子目录导入为同名普通相册，子目录里直接放图片，不能再有下一级目录。
        同名普通相册会自动合并；同名智能相册、多个同名普通相册、根目录直属文件或更深层目录会在导入前报错，整批不写入。
        空目录或只有不支持文件的子目录只告警并跳过，不创建空相册；如果所有子目录都没有可导入内容，仍不能开始导入。
        图片仍按内容哈希去重，库内已有图片也会加入对应相册。标签只添加到本次新入库的文件。
      </p>
      <p v-else class="hint dim">
        支持 jpg/jpeg/png/gif/webp/bmp/tif/tiff/avif/heic/heif 与 mp4 视频，递归所有子目录；跳过隐藏文件与符号链接。未勾选“移动原文件”时源文件只读，不移动、不改名、不删除；勾选后成功导入的内容会从源目录移入库内。
        mp4 会原样入库并可在详情页播放；缩略图需要系统安装 ffmpeg（未安装时显示 ▶ 占位，不影响播放）。
        动图 WebP 可导入和查看，但暂时不会生成网格缩略图；HEIC/HEIF 在查看器中由服务端转成 JPEG 预览（AVIF 浏览器原生支持）；标签只会添加到本次新导入的文件。
      </p>
    </section>
    </div>
    </div>

    <div
      v-show="activeTab === 'phone'"
      id="import-phone-panel"
      class="import-tab-panel"
      role="tabpanel"
      aria-label="从手机导入"
    >
      <PhoneImportPanel :busy="running" @started="onPhoneStarted" />
    </div>

    <p v-if="error" class="banner error">{{ error }}</p>
    <p v-if="notice" class="banner">{{ notice }}</p>

    <section v-if="progress" class="panel">
      <div class="panel-head">
        <h2>
          批次 #{{ progress.batch_id }}
          <span class="tag">{{ statusText }}</span>
          <span v-if="isPhone" class="tag">{{ progress.device_name || '手机' }}</span>
        </h2>
        <button v-if="running" class="btn btn-danger" @click="cancelImport">
          {{ isPhone ? '取消同步' : '取消导入' }}
        </button>
      </div>

      <div class="progress-track">
        <div class="progress-bar" :style="{ width: percent + '%' }" />
      </div>
      <div class="stat-row">
        <span>{{ progress.processed }} / {{ progress.total }}（{{ percent }}%）</span>
        <span>新增 {{ progress.imported }}</span>
        <span v-if="isPhone">未变更 {{ progress.unchanged ?? 0 }}</span>
        <span v-if="!isPhone">跳过 {{ progress.duplicate_skipped }}</span>
        <span v-if="isPhone && progress.duplicate_skipped">库内已有 {{ progress.duplicate_skipped }}</span>
        <span v-if="!isPhone">待处理重复 {{ progress.duplicate_pending }}</span>
        <span>失败 {{ progress.failed }}</span>
        <span v-if="progress.unsupported.total" class="warn-text">
          类型不支持 {{ progress.unsupported.total }}
        </span>
        <span v-if="isPhone && progress.bytes_total" class="dim">
          下载 {{ formatBytes(progress.bytes_done ?? 0) }} / {{ formatBytes(progress.bytes_total) }}
        </span>
        <span v-if="progress.current" class="dim current">
          {{ basename(progress.current ?? '') }}
        </span>
        <span v-else-if="running && isPhone" class="dim">
          {{ progress.phase === 'listing' ? '读取手机媒体列表…' : '准备中…' }}
        </span>
      </div>

      <p v-if="isPhone && !running && !progress.total && progress.status === 'done'" class="hint">
        本次没有新增或变更的媒体，已把本轮手机媒体库水位记为
        <span class="mono">{{ progress.checkpoint }}</span>。
      </p>

      <UnsupportedReport :info="progress.unsupported" />

      <div v-if="progress.groups?.length" class="album-group-results">
        <h3>子目录相册</h3>
        <div
          v-for="group in progress.groups"
          :key="group.id"
          class="album-group-result"
          :class="`is-${group.status}`"
        >
          <div>
            <strong>{{ group.name }}</strong>
            <span class="tag">{{ GROUP_STATUS_LABELS[group.status] ?? group.status }}</span>
            <p v-if="group.error" class="hint warn-text">{{ group.error }}</p>
          </div>
          <RouterLink
            v-if="group.album_id"
            class="btn btn-sm"
            :to="`/albums/${group.album_id}`"
          >
            查看相册
          </RouterLink>
        </div>
      </div>

      <div v-if="!running" class="toolbar">
        <a v-if="batchId" class="btn" :href="reportUrl" download>导出 CSV 报告</a>
        <button v-if="!isPhone && !isAlbumImport" class="btn" @click="loadDuplicates(batchId)">
          刷新重复列表
        </button>
        <button class="btn" @click="cleanup">清理导入历史</button>
      </div>
    </section>

    <section v-if="duplicates.length" class="panel">
      <div class="panel-head">
        <h2>重复图片（内容相同、文件名不同）</h2>
        <div class="toolbar">
          <button class="btn btn-sm" @click="resolveAll('skip')">全部跳过</button>
          <button class="btn btn-sm btn-primary" @click="resolveAll('replace')">全部替换</button>
        </div>
      </div>
      <table class="data-table">
        <thead>
          <tr>
            <th>源文件</th>
            <th>库内文件</th>
            <th>大小（库内 / 源）</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in duplicates" :key="item.id">
            <td class="mono ellipsis" :title="item.source_path">{{ item.source_path }}</td>
            <td>{{ item.existing_name }}</td>
            <td class="dim">
              {{ formatBytes(item.existing_size) }} / {{ formatBytes(item.incoming_size) }}
            </td>
            <td class="actions">
              <button class="btn btn-sm" :disabled="busy.has(item.id)" @click="resolveOne(item.id, 'skip')">
                跳过
              </button>
              <button
                class="btn btn-sm btn-primary"
                :disabled="busy.has(item.id)"
                @click="resolveOne(item.id, 'replace')"
              >
                替换
              </button>
            </td>
          </tr>
        </tbody>
      </table>
      <p class="hint dim">替换只改库内文件名，不复制内容、不改动源文件。</p>
    </section>

    <section class="panel import-history">
      <div class="panel-head">
        <h2>导入历史</h2>
        <button class="btn btn-sm" type="button" @click="loadBatches">刷新</button>
      </div>
      <table v-if="batches.length" class="data-table">
        <thead>
          <tr>
            <th>批次</th>
            <th>源目录</th>
            <th>状态</th>
            <th>明细</th>
            <th>开始时间</th>
            <th class="actions-col">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="batch in batches" :key="batch.id">
            <td>
              #{{ batch.id }}
              <span v-if="batch.source === 'phone'" class="tag">手机</span>
            </td>
            <td class="mono ellipsis" :title="batch.source_path">{{ batch.source_path }}</td>
            <td class="dim">{{ batch.status }}</td>
            <td class="dim">{{ batch.item_count }}</td>
            <td class="dim">{{ formatDate(batch.started_at) }}</td>
            <td class="actions">
              <a
                v-if="batch.status !== 'running'"
                class="btn btn-sm"
                :href="importApi.reportUrl(batch.id)"
                download
              >
                CSV
              </a>
              <button
                class="btn btn-sm"
                type="button"
                :disabled="!batch.item_count"
                @click="cleanupBatch(batch)"
              >
                清理明细
              </button>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="dim">暂无导入记录。</p>
    </section>
  </PageShell>
</template>

<style scoped>
.import-tabs {
  display: inline-flex;
  gap: 4px;
  margin-bottom: 16px;
  padding: 4px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--bg-elevated);
}

.import-tab {
  min-height: 36px;
  padding: 0 16px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: var(--text-dim);
  font: inherit;
  white-space: nowrap;
  cursor: pointer;
}

.import-tab.active {
  background: rgba(76, 141, 255, 0.18);
  color: var(--accent);
}

.import-tag-label {
  margin-top: 14px;
}

.move-option {
  display: flex;
  gap: 8px;
  align-items: flex-start;
  margin: 14px 0 4px;
  font-size: 13px;
}

.move-option input {
  margin-top: 3px;
}

.move-option small {
  display: block;
  margin-top: 2px;
}

.import-history .actions-col {
  width: 150px;
}

.album-scan-warnings {
  border-color: rgba(233, 180, 76, 0.4);
  background: rgba(233, 180, 76, 0.12);
  color: #f4d595;
}

.album-scan-warnings ul,
.album-scan-issues ul {
  margin: 6px 0 0;
  padding-left: 20px;
}

@media (max-width: 767px) {
  .import-tabs {
    display: flex;
    width: 100%;
    margin-bottom: 12px;
    overflow-x: auto;
    -webkit-overflow-scrolling: touch;
  }

  .import-tab {
    flex: 1 0 auto;
    min-height: 44px;
    padding: 0 10px;
  }
}
</style>
