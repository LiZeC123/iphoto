<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'

import { assetsApi } from '@/api/assets'
import { errorMessage } from '@/api/settings'
import type {
  Asset,
  MetadataChunk,
  MetadataCOM,
  MetadataExif,
  MetadataICC,
  MetadataIPTC,
  MetadataPNGText,
  MetadataReport,
  MetadataXMP,
} from '@/api/types'
import { formatBytes } from '@/utils/format'
import { isVideoAsset } from '@/utils/media'

const props = defineProps<{ open: boolean; asset: Asset | null }>()
const emit = defineEmits<{ close: [] }>()

const loading = ref(false)
const report = ref<MetadataReport | null>(null)
const error = ref('')
const copied = ref('')
let requestSeq = 0
let copyTimer: number | undefined

async function load(): Promise<void> {
  const asset = props.asset
  const seq = ++requestSeq
  report.value = null
  error.value = ''
  copied.value = ''
  if (!props.open || !asset) {
    loading.value = false
    return
  }
  if (isVideoAsset(asset)) {
    loading.value = false
    error.value = '视频不参与元数据解析：当前仅支持 PNG/JPEG。'
    return
  }

  loading.value = true
  try {
    const data = await assetsApi.metadata(asset.hash)
    if (seq === requestSeq && props.open && props.asset?.hash === asset.hash) {
      report.value = data
    }
  } catch (err) {
    if (seq === requestSeq) error.value = errorMessage(err)
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

watch(() => [props.open, props.asset?.hash] as const, () => void load(), { immediate: true })

// 覆盖层打开时用捕获阶段拦截按键：E/Esc 关闭，其它按键不再传给
// PhotoSwipe（否则 A/D/方向键会在背后切换图片）。
function interceptKey(event: KeyboardEvent): void {
  if (!props.open) return
  if (event.metaKey || event.ctrlKey || event.altKey) return
  if (event.key === 'Tab') return
  event.stopPropagation()
  event.stopImmediatePropagation()
  if (event.key === 'Escape' || event.key.toLowerCase() === 'e') {
    event.preventDefault()
    emit('close')
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) window.addEventListener('keydown', interceptKey, true)
    else window.removeEventListener('keydown', interceptKey, true)
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  window.removeEventListener('keydown', interceptKey, true)
  if (copyTimer) window.clearTimeout(copyTimer)
})

const headerSummary = computed(() => {
  const value = report.value
  if (!value) return ''
  return `· ${value.format.toUpperCase()} · ${formatBytes(value.file_size)} · ${value.chunks.length} 个块`
})

const chunks = computed<MetadataChunk[]>(() => report.value?.chunks ?? [])
const exifItems = computed(() =>
  chunks.value
    .filter((chunk) => chunk.recognized_as === 'exif' && chunk.data)
    .map((chunk) => ({ chunk, exif: chunk.data as MetadataExif })),
)
const xmpItems = computed(() =>
  chunks.value
    .filter((chunk) => chunk.recognized_as === 'xmp' && chunk.data)
    .map((chunk) => ({ chunk, xmp: chunk.data as MetadataXMP })),
)
const iccItems = computed(() =>
  chunks.value
    .filter((chunk) => chunk.recognized_as === 'icc' && chunk.data)
    .map((chunk) => ({ chunk, icc: chunk.data as MetadataICC })),
)
const iptcItems = computed(() =>
  chunks.value
    .filter((chunk) => chunk.recognized_as === 'iptc' && chunk.data)
    .map((chunk) => ({ chunk, iptc: chunk.data as MetadataIPTC })),
)
const pngTextItems = computed(() =>
  chunks.value
    .filter((chunk) => chunk.recognized_as === 'pngtext' && chunk.data)
    .map((chunk) => ({ chunk, text: chunk.data as MetadataPNGText })),
)
const comItems = computed(() =>
  chunks.value
    .filter((chunk) => chunk.recognized_as === 'com' && chunk.data)
    .map((chunk) => ({ chunk, com: chunk.data as MetadataCOM })),
)
const unknownItems = computed(() =>
  chunks.value.filter(
    (chunk) =>
      !chunk.recognized_as &&
      chunk.type !== 'IDAT' &&
      (chunk.raw_hex !== undefined || chunk.printable !== undefined),
  ),
)
const rawJSON = computed(() => (report.value ? JSON.stringify(report.value, null, 2) : ''))

interface IFDGroup {
  title: string
  tags: [string, unknown][]
}

function entries(map: Record<string, unknown> | null | undefined): [string, unknown][] {
  return map ? Object.entries(map) : []
}

function ifdGroups(exif: MetadataExif): IFDGroup[] {
  return [
    { title: 'IFD0', tags: entries(exif.ifd0) },
    { title: 'Exif IFD', tags: entries(exif.exif_ifd) },
    { title: 'GPS IFD', tags: entries(exif.gps_ifd) },
    { title: 'Interop IFD', tags: entries(exif.interop_ifd) },
    { title: 'IFD1', tags: entries(exif.ifd1) },
  ].filter((group) => group.tags.length > 0)
}

function iccHeaderEntries(icc: MetadataICC): [string, unknown][] {
  const header = icc.header
  return [
    ['版本', header.version],
    ['设备类别', header.device_class],
    ['颜色空间', header.color_space],
    ['PCS', header.pcs],
    ['CMM', header.cmm],
    ['创建者', header.creator],
    ['渲染意图', header.rendering_intent],
    ['Profile 大小', header.profile_size],
    ['分段数', icc.segments ?? 1],
  ]
}

function displayValue(value: unknown): string {
  if (value === null || value === undefined) return '—'
  if (typeof value === 'string') return value
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  if (Array.isArray(value)) return value.map((item) => displayValue(item)).join(', ')
  if (typeof value === 'object') {
    const object = value as Record<string, unknown>
    // EXIF 的 RATIONAL 被序列化为 {num, den}。
    if (typeof object.num === 'number' && typeof object.den === 'number') {
      return `${object.num}/${object.den}`
    }
    try {
      return JSON.stringify(value)
    } catch {
      return String(value)
    }
  }
  return String(value)
}

async function copy(text: string, label: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = label
    if (copyTimer) window.clearTimeout(copyTimer)
    copyTimer = window.setTimeout(() => {
      copied.value = ''
    }, 1600)
  } catch {
    copied.value = '复制失败'
  }
}

function close(): void {
  emit('close')
}
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="meta-overlay" @click.self="close" @wheel.stop>
      <section class="meta-dialog" role="dialog" aria-modal="true" aria-label="图片元数据">
        <header class="meta-head">
          <div class="meta-title">
            <h2>图片元数据</h2>
            <p class="meta-sub">
              {{ asset?.original_name ?? '—' }}
              <template v-if="headerSummary">{{ headerSummary }}</template>
            </p>
          </div>
          <div class="meta-head-actions">
            <span v-if="copied" class="copied">{{ copied }}</span>
            <button class="btn btn-sm" type="button" @click="close">关闭（E / Esc）</button>
          </div>
        </header>

        <div class="meta-body">
          <p v-if="loading" class="meta-state">正在解析元数据…</p>
          <p v-else-if="error" class="banner error">{{ error }}</p>

          <template v-else-if="report">
            <p v-if="!report.chunks.length" class="meta-state">这个文件没有可展示的块。</p>

            <section v-if="exifItems.length" class="meta-section">
              <h3>EXIF</h3>
              <article
                v-for="item in exifItems"
                :key="'exif-' + item.chunk.offset"
                class="meta-card"
              >
                <header class="meta-card-head">
                  <span>{{ item.chunk.type }} @ {{ item.chunk.offset }} · 字节序 {{ item.exif.byte_order }}</span>
                </header>
                <div v-for="group in ifdGroups(item.exif)" :key="group.title" class="meta-ifd">
                  <h4>{{ group.title }}</h4>
                  <dl class="meta-kv">
                    <template v-for="[key, value] in group.tags" :key="key">
                      <dt>{{ key }}</dt>
                      <dd>{{ displayValue(value) }}</dd>
                    </template>
                  </dl>
                </div>
                <div v-if="item.exif.makernote" class="meta-ifd">
                  <h4>MakerNote</h4>
                  <p class="dim">
                    原始字节 {{ item.exif.makernote.length }} 字节（未做厂商语义解析）
                  </p>
                </div>
                <div v-if="item.exif.thumbnail" class="meta-ifd">
                  <h4>缩略图</h4>
                  <p class="dim">
                    offset {{ item.exif.thumbnail.offset }} · {{ item.exif.thumbnail.length }} 字节
                  </p>
                </div>
              </article>
            </section>

            <section v-if="xmpItems.length" class="meta-section">
              <h3>XMP</h3>
              <article
                v-for="item in xmpItems"
                :key="'xmp-' + item.chunk.offset"
                class="meta-card"
              >
                <header class="meta-card-head">
                  <span>
                    {{ item.chunk.type }} · {{ item.xmp.encoding }} ·
                    {{ item.xmp.packet_length }} 字节
                  </span>
                  <button
                    class="btn btn-sm"
                    type="button"
                    @click="copy(item.xmp.xml, '已复制 XMP')"
                  >
                    复制 XML
                  </button>
                </header>
                <pre class="meta-pre">{{ item.xmp.xml }}</pre>
              </article>
            </section>

            <section v-if="iccItems.length" class="meta-section">
              <h3>ICC Profile</h3>
              <article
                v-for="item in iccItems"
                :key="'icc-' + item.chunk.offset"
                class="meta-card"
              >
                <dl class="meta-kv">
                  <template v-for="[key, value] in iccHeaderEntries(item.icc)" :key="key">
                    <dt>{{ key }}</dt>
                    <dd>{{ displayValue(value) }}</dd>
                  </template>
                </dl>
                <div class="meta-ifd">
                  <h4>Tag 表（{{ item.icc.tags.length }}）</h4>
                  <div class="meta-table-wrap">
                    <table class="meta-table">
                      <thead>
                        <tr>
                          <th>Signature</th>
                          <th>Offset</th>
                          <th>Size</th>
                        </tr>
                      </thead>
                      <tbody>
                        <tr v-for="tag in item.icc.tags" :key="tag.signature + tag.offset">
                          <td class="mono">{{ tag.signature }}</td>
                          <td class="mono">{{ tag.offset }}</td>
                          <td class="mono">{{ tag.size }}</td>
                        </tr>
                      </tbody>
                    </table>
                  </div>
                </div>
              </article>
            </section>

            <section v-if="iptcItems.length" class="meta-section">
              <h3>IPTC</h3>
              <article
                v-for="item in iptcItems"
                :key="'iptc-' + item.chunk.offset"
                class="meta-card"
              >
                <div class="meta-table-wrap">
                  <table class="meta-table">
                    <thead>
                      <tr>
                        <th>Record</th>
                        <th>Dataset</th>
                        <th>ID</th>
                        <th>名称</th>
                        <th>值</th>
                      </tr>
                    </thead>
                    <tbody>
                      <tr
                        v-for="(dataset, index) in item.iptc.datasets"
                        :key="dataset.id + '-' + index"
                      >
                        <td class="mono">{{ dataset.record }}</td>
                        <td class="mono">{{ dataset.dataset }}</td>
                        <td class="mono">{{ dataset.id }}</td>
                        <td>{{ dataset.name ?? '—' }}</td>
                        <td class="mono wrap">
                          {{ dataset.value ?? dataset.value_hex ?? '' }}
                        </td>
                      </tr>
                    </tbody>
                  </table>
                </div>
              </article>
            </section>

            <section v-if="pngTextItems.length" class="meta-section">
              <h3>PNG 文本块</h3>
              <article
                v-for="item in pngTextItems"
                :key="'pngtext-' + item.chunk.offset"
                class="meta-card"
              >
                <header class="meta-card-head">
                  <span>
                    {{ item.chunk.type }} · {{ item.text.keyword }}
                    <template v-if="item.text.compressed"> · 已解压</template>
                  </span>
                </header>
                <pre class="meta-pre">{{ item.text.text }}</pre>
                <p v-if="item.text.language_tag || item.text.translated_keyword" class="dim meta-note">
                  <template v-if="item.text.language_tag">
                    语言：{{ item.text.language_tag }}
                  </template>
                  <template v-if="item.text.translated_keyword">
                    · 翻译关键字：{{ item.text.translated_keyword }}
                  </template>
                </p>
              </article>
            </section>

            <section v-if="comItems.length" class="meta-section">
              <h3>JPEG 注释</h3>
              <article
                v-for="item in comItems"
                :key="'com-' + item.chunk.offset"
                class="meta-card"
              >
                <header class="meta-card-head">
                  <span>COM · {{ item.com.encoding }}</span>
                </header>
                <pre class="meta-pre">{{ item.com.text }}</pre>
              </article>
            </section>

            <section v-if="unknownItems.length" class="meta-section">
              <h3>未识别块（{{ unknownItems.length }}）</h3>
              <details
                v-for="chunk in unknownItems"
                :key="'unknown-' + chunk.offset"
                class="meta-card"
              >
                <summary>{{ chunk.type }} @ {{ chunk.offset }} · {{ chunk.length }} 字节</summary>
                <p v-if="chunk.printable" class="meta-label">可打印字符串</p>
                <pre v-if="chunk.printable" class="meta-pre">{{ chunk.printable }}</pre>
                <p v-if="chunk.raw_hex" class="meta-label">
                  原始字节（hex）<span v-if="chunk.raw_truncated"> · 已截断</span>
                </p>
                <pre v-if="chunk.raw_hex" class="meta-pre mono">{{ chunk.raw_hex }}</pre>
              </details>
            </section>

            <details class="meta-section meta-details">
              <summary>块结构（{{ report.chunks.length }}）</summary>
              <div class="meta-table-wrap">
                <table class="meta-table">
                  <thead>
                    <tr>
                      <th>Type</th>
                      <th>Offset</th>
                      <th>Length</th>
                      <th>识别为</th>
                      <th>备注</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="chunk in report.chunks" :key="chunk.type + chunk.offset">
                      <td class="mono">{{ chunk.type }}</td>
                      <td class="mono">{{ chunk.offset }}</td>
                      <td class="mono">{{ chunk.length }}</td>
                      <td>{{ chunk.recognized_as ?? '—' }}</td>
                      <td class="mono">
                        <template v-if="chunk.crc_ok !== undefined">
                          CRC {{ chunk.crc_ok ? 'OK' : 'BAD' }}
                        </template>
                        <template v-if="chunk.critical !== undefined">
                          {{ chunk.critical ? 'critical' : 'ancillary' }}
                        </template>
                        <template v-if="chunk.error">{{ chunk.error }}</template>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </details>

            <section v-if="report.errors.length" class="meta-section">
              <h3>非致命错误（{{ report.errors.length }}）</h3>
              <ul class="meta-errors">
                <li v-for="(item, index) in report.errors" :key="index">
                  <span class="mono">{{ item.stage }}</span> @ {{ item.chunk_offset }}:
                  {{ item.message }}
                </li>
              </ul>
            </section>

            <details class="meta-section meta-details">
              <summary>原始 JSON</summary>
              <div class="meta-json-head">
                <button
                  class="btn btn-sm"
                  type="button"
                  @click="copy(rawJSON, '已复制 JSON')"
                >
                  复制 JSON
                </button>
              </div>
              <pre class="meta-pre mono">{{ rawJSON }}</pre>
            </details>
          </template>
        </div>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.meta-overlay {
  position: fixed;
  inset: 0;
  z-index: 100010;
  display: flex;
  justify-content: center;
  padding: 24px;
  overflow-y: auto;
  background: rgba(8, 10, 13, 0.92);
  backdrop-filter: blur(6px);
}

.meta-dialog {
  display: flex;
  flex-direction: column;
  width: min(1080px, 100%);
  max-height: calc(100dvh - 48px);
  min-height: 240px;
  border: 1px solid var(--border);
  border-radius: 14px;
  background: var(--bg-elevated);
  box-shadow: 0 24px 80px rgba(0, 0, 0, 0.55);
  overflow: hidden;
}

.meta-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 16px 20px;
  border-bottom: 1px solid var(--border);
  background: rgba(255, 255, 255, 0.02);
}

.meta-title {
  min-width: 0;
}

.meta-title h2 {
  margin: 0 0 4px;
  font-size: 16px;
  font-weight: 600;
}

.meta-sub {
  margin: 0;
  color: var(--text-dim);
  font-size: 12px;
  overflow-wrap: anywhere;
}

.meta-head-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 0 0 auto;
}

.copied {
  color: var(--ok);
  font-size: 12px;
}

.meta-body {
  padding: 16px 20px 28px;
  overflow-y: auto;
}

.meta-state {
  margin: 8px 0;
  color: var(--text-dim);
}

.meta-section {
  margin: 0 0 20px;
}

.meta-section h3 {
  margin: 0 0 10px;
  font-size: 14px;
  font-weight: 600;
}

.meta-card {
  margin-bottom: 10px;
  padding: 12px 14px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: rgba(255, 255, 255, 0.02);
}

.meta-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 8px;
  color: var(--text-dim);
  font-size: 12px;
}

.meta-ifd {
  margin-top: 10px;
}

.meta-ifd h4 {
  margin: 0 0 6px;
  color: var(--text-dim);
  font-size: 12px;
  font-weight: 600;
}

.meta-kv {
  display: grid;
  grid-template-columns: minmax(110px, 220px) 1fr;
  gap: 4px 12px;
  margin: 0;
  font-size: 12px;
}

.meta-kv dt {
  color: var(--text-dim);
}

.meta-kv dd {
  margin: 0;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}

.meta-pre {
  max-height: 320px;
  margin: 0;
  padding: 10px;
  overflow: auto;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--bg);
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.meta-note {
  margin: 8px 0 0;
  font-size: 12px;
}

.meta-label {
  margin: 10px 0 6px;
  color: var(--text-dim);
  font-size: 12px;
}

.meta-table-wrap {
  max-height: 360px;
  overflow: auto;
}

.meta-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 12px;
}

.meta-table th,
.meta-table td {
  padding: 6px 8px;
  border-bottom: 1px solid var(--border);
  text-align: left;
  vertical-align: top;
}

.meta-table th {
  position: sticky;
  top: 0;
  background: var(--bg-elevated);
  color: var(--text-dim);
  font-weight: 500;
}

.meta-table .wrap {
  overflow-wrap: anywhere;
  word-break: break-word;
}

.meta-details {
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: rgba(255, 255, 255, 0.02);
}

.meta-details > summary {
  cursor: pointer;
  font-size: 14px;
  font-weight: 600;
}

.meta-details[open] > summary {
  margin-bottom: 10px;
}

.meta-json-head {
  display: flex;
  justify-content: flex-end;
  margin-bottom: 8px;
}

.meta-errors {
  margin: 0;
  padding-left: 18px;
  font-size: 12px;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
}

.dim {
  color: var(--text-dim);
}
</style>
