<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'

import { errorMessage } from '@/api/settings'
import {
  storedTargetBitRate,
  storeTargetBitRate,
  transcodeApi,
  type TranscodeBatch,
  type TranscodeCodec,
  type TranscodeJob,
  type TranscodeQuote,
  type TranscodeTier,
} from '@/api/transcode'
import { formatBytes } from '@/utils/format'
import SystemResources from '@/components/SystemResources.vue'

const props = defineProps<{ open: boolean; hashes: string[] }>()
const emit = defineEmits<{ close: []; completed: [batch: TranscodeBatch]; started: [batch: TranscodeBatch] }>()

const codec = ref<TranscodeCodec | ''>('')
const tier = ref<TranscodeTier | ''>('')
const quote = ref<TranscodeQuote | null>(null)
const loading = ref(false)
const starting = ref(false)
const error = ref('')
const targetInput = ref('')
const customTarget = ref<number | null>(storedTargetBitRate())
const batch = ref<TranscodeBatch | null>(null)
const busyJob = ref('')
let previewSeq = 0
let pollTimer: number | undefined
let completedEmitted = false

const supportedItems = computed(() => quote.value?.items.filter((item) => item.supported) ?? [])
const skippedItems = computed(() => quote.value?.items.filter((item) => !item.supported) ?? [])
const allSettled = computed(() => {
  const jobs = batch.value?.jobs ?? []
  return jobs.length > 0 && jobs.every((job) => isTerminal(job.status))
})

function isTerminal(status: TranscodeJob['status']): boolean {
  return ['done', 'failed', 'cancelled', 'interrupted', 'blocked'].includes(status)
}

function formatRate(bps: number): string {
  if (!bps || bps <= 0) return '未知'
  if (bps >= 1_000_000) return `${(bps / 1_000_000).toFixed(2)} Mbps`
  return `${Math.round(bps / 1000)} kbps`
}

function setRecommendedInput(): void {
  if (customTarget.value !== null) {
    targetInput.value = String(customTarget.value)
  } else if (props.hashes.length === 1 && supportedItems.value.length === 1) {
    targetInput.value = String(Math.round(supportedItems.value[0].recommended_bit_rate / 1000))
  } else {
    targetInput.value = ''
  }
}

async function loadPreview(useDefaults = false): Promise<void> {
  const seq = ++previewSeq
  loading.value = true
  error.value = ''
  try {
    const result = await transcodeApi.preview({
      hashes: props.hashes,
      codec: useDefaults ? '' : codec.value,
      tier: useDefaults ? '' : tier.value,
      // 界面输入的单位是 kbps，服务端任务快照使用 bit/s。
      target_bit_rate: (customTarget.value ?? 0) * 1000,
    })
    if (seq !== previewSeq) return
    quote.value = result
    if (useDefaults || !codec.value) codec.value = result.codec
    if (useDefaults || !tier.value) tier.value = result.tier
    setRecommendedInput()
  } catch (err) {
    if (seq === previewSeq) error.value = errorMessage(err)
  } finally {
    if (seq === previewSeq) loading.value = false
  }
}

async function onFormatChange(): Promise<void> {
  await loadPreview(false)
}

function onTargetInput(): void {
  const raw = targetInput.value.trim()
  if (!raw) {
    customTarget.value = null
    storeTargetBitRate(null)
    return
  }
  const value = Number(raw)
  if (!Number.isInteger(value) || value <= 0) return
  customTarget.value = value
  storeTargetBitRate(value)
}

function resetTarget(): void {
  customTarget.value = null
  storeTargetBitRate(null)
  targetInput.value = ''
  void loadPreview(false)
}

function stopPolling(): void {
  if (pollTimer) window.clearTimeout(pollTimer)
  pollTimer = undefined
}

async function onTargetChange(): Promise<void> {
  const value = Number(targetInput.value)
  if (targetInput.value.trim() && (!Number.isInteger(value) || value <= 0)) {
    error.value = '目标码率需为正整数 kbps'
    return
  }
  await loadPreview(false)
}

async function pollBatch(): Promise<void> {
  stopPolling()
  if (!batch.value) return
  try {
    const next = await transcodeApi.batch(batch.value.id)
    batch.value = next
  } catch (err) {
    error.value = errorMessage(err)
  }
  if (!allSettled.value) {
    pollTimer = window.setTimeout(() => void pollBatch(), 900)
    return
  }
  if (!completedEmitted && batch.value.jobs.every((job) => job.status === 'done')) {
    completedEmitted = true
    emit('completed', batch.value)
  }
}

async function start(): Promise<void> {
  if (!quote.value || !supportedItems.value.length) return
  const raw = targetInput.value.trim()
  if (raw) {
    const value = Number(raw)
    if (!Number.isInteger(value) || value <= 0) {
      error.value = '目标码率需为正整数 kbps'
      return
    }
  }
  starting.value = true
  error.value = ''
  completedEmitted = false
  try {
    batch.value = await transcodeApi.create({
      hashes: supportedItems.value.map((item) => item.hash),
      codec: codec.value,
      tier: tier.value,
      target_bit_rate: (customTarget.value ?? 0) * 1000,
    })
    emit('started', batch.value)
    void pollBatch()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    starting.value = false
  }
}

async function cancel(job: TranscodeJob): Promise<void> {
  busyJob.value = job.id
  try {
    await transcodeApi.cancel(job.id)
    await pollBatch()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    busyJob.value = ''
  }
}

function close(): void {
  stopPolling()
  emit('close')
}

async function initialize(): Promise<void> {
  customTarget.value = storedTargetBitRate()
  if (props.hashes.length === 1) {
    try {
      const existing = await transcodeApi.forAsset(props.hashes[0])
      if (
        props.open &&
        existing.batch?.jobs.some((job) =>
          ['queued', 'running', 'verifying', 'committing'].includes(job.status),
        )
      ) {
        batch.value = existing.batch
        completedEmitted = false
        void pollBatch()
        return
      }
    } catch {
      // 查询旧任务失败不妨碍开始一次新的转码。
    }
  }
  if (props.open) await loadPreview(true)
}

function newBatch(): void {
  stopPolling()
  batch.value = null
  completedEmitted = false
  void loadPreview(true)
}

function statusName(status: TranscodeJob['status']): string {
  switch (status) {
    case 'queued': return '排队中'
    case 'running': return '转码中'
    case 'verifying': return '校验产物'
    case 'committing': return '提交结果'
    case 'done': return '已完成'
    case 'failed': return '失败'
    case 'cancelled': return '已取消'
    case 'interrupted': return '已中断'
    case 'blocked': return '未开始'
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) {
      previewSeq++
      stopPolling()
      return
    }
    quote.value = null
    batch.value = null
    error.value = ''
    codec.value = ''
    tier.value = ''
    completedEmitted = false
    void initialize()
  },
  { immediate: true },
)

watch(() => props.hashes.join(','), () => {
  if (props.open && !batch.value) void loadPreview(true)
})

onBeforeUnmount(stopPolling)
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="transcode-backdrop" @click.self="close">
      <section class="transcode-dialog" role="dialog" aria-modal="true" aria-label="视频转码">
        <header>
          <div>
            <h2>视频转码</h2>
            <p class="dim">保持原分辨率和帧率，输出 MP4；原视频会进入回收站。</p>
          </div>
          <button class="btn btn-sm" type="button" @click="close">关闭</button>
        </header>

        <p v-if="error" class="banner error">{{ error }}</p>
        <SystemResources v-if="open" compact />

        <template v-if="!batch">
          <div v-if="quote && !quote.capabilities.available" class="banner error">
            {{ quote.capabilities.reason || '当前无法使用 ffmpeg 转码。' }}
          </div>

          <div v-if="!loading && quote?.capabilities.available" class="transcode-controls">
            <label class="field">
              <span>编码格式</span>
              <select v-model="codec" class="select" @change="onFormatChange">
                <option value="av1" :disabled="!quote.capabilities.encoders.some((e) => e.codec === 'av1')">AV1</option>
                <option value="h264" :disabled="!quote.capabilities.encoders.some((e) => e.codec === 'h264')">H.264</option>
              </select>
            </label>
            <label class="field">
              <span>码率档位</span>
              <select v-model="tier" class="select" @change="onFormatChange">
                <option value="high">高码率（默认）</option>
                <option value="low">低码率</option>
              </select>
            </label>
            <label class="field target-field">
              <span>本次目标码率（kbps）</span>
              <input
                v-model="targetInput"
                class="input"
                inputmode="numeric"
                :placeholder="hashes.length === 1 ? '使用推荐值' : '留空则每项使用自己的推荐值'"
                @input="onTargetInput"
                @change="onTargetChange"
              />
              <small class="dim">填写后成为此浏览器全局默认；清空或恢复后按各项推荐值。</small>
            </label>
            <button class="btn btn-sm" type="button" @click="resetTarget">恢复推荐值</button>
          </div>

          <p v-if="loading" class="dim">正在探测视频与计算推荐码率…</p>
          <p v-else-if="quote" class="dim">
            编码器：{{ quote.capabilities.encoders.find((e) => e.codec === quote?.codec)?.name || '—' }}
          </p>

          <div v-if="quote?.items.length" class="transcode-list">
            <div v-for="item in quote.items" :key="item.hash" class="transcode-item">
              <div class="item-head">
                <strong>{{ item.original_name || item.hash.slice(0, 12) }}</strong>
                <span v-if="item.duration_ms" class="dim">{{ (item.duration_ms / 1000).toFixed(1) }} 秒</span>
              </div>
              <p v-if="!item.supported" class="banner error">{{ item.reason || '这个文件不能转码' }}</p>
              <template v-else>
                <div class="rate-line">
                  <span>实际 <b>{{ formatRate(item.actual_bit_rate) }}</b></span>
                  <span>推荐 <b>{{ formatRate(item.recommended_bit_rate) }}</b></span>
                  <span v-if="customTarget !== null">本次 <b>{{ customTarget }} kbps</b></span>
                  <span v-else-if="hashes.length === 1" class="dim">
                    本次 <b>{{ Math.round(item.recommended_bit_rate / 1000) }} kbps（推荐）</b>
                  </span>
                </div>
                <p class="dim item-meta">
                  {{ item.width }}×{{ item.height }} · {{ item.fps.toFixed(2) }} fps
                  · 预计 {{ formatBytes(item.estimated_bytes) }}
                  <template v-if="customTarget !== null">· 建议预留 {{ formatBytes(item.required_bytes) }}</template>
                </p>
              </template>
            </div>
          </div>

          <p v-if="skippedItems.length" class="hint dim">
            跳过 {{ skippedItems.length }} 个不能转码的选中项；尚未运行的任务不会创建。
          </p>

          <footer>
            <span class="dim" v-if="supportedItems.length">将创建 {{ supportedItems.length }} 个独立任务，依次执行</span>
            <button
              class="btn btn-primary"
              type="button"
              :disabled="loading || starting || !quote?.capabilities.available || !supportedItems.length"
              @click="start"
            >
              {{ starting ? '创建中…' : '开始转码' }}
            </button>
          </footer>
        </template>

        <template v-else>
          <h3>批次进度</h3>
          <div v-for="job in batch.jobs" :key="job.id" class="job-row">
            <div class="job-top">
              <span>{{ batch.jobs.indexOf(job) + 1 }}. {{ job.asset_hash.slice(0, 12) }} · {{ job.codec.toUpperCase() }} {{ job.tier === 'high' ? '高' : '低' }}档</span>
              <b>{{ statusName(job.status) }}</b>
            </div>
            <div class="progress"><i :style="{ width: `${job.progress}%` }" /></div>
            <p v-if="job.error" class="banner error">{{ job.error }}</p>
            <p v-if="job.result_hash" class="dim">新资产：{{ job.result_hash.slice(0, 16) }}…</p>
            <button
              v-if="['queued', 'running', 'verifying', 'blocked'].includes(job.status)"
              class="btn btn-sm"
              :disabled="busyJob === job.id"
              @click="cancel(job)"
            >
              {{ busyJob === job.id ? '处理中…' : '取消' }}
            </button>
          </div>
          <p v-if="!allSettled" class="dim">可以关闭窗口；任务会在后台继续，重新进入详情可看到最新状态。</p>
          <footer v-else>
            <span class="dim">本批次任务均已结束。</span>
            <button class="btn btn-sm" type="button" @click="newBatch">再次转码</button>
          </footer>
        </template>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.transcode-backdrop {
  position: fixed; inset: 0; z-index: 100020; display: grid; place-items: center;
  padding: 18px; background: rgb(0 0 0 / 0.58);
}
.transcode-dialog {
  width: min(760px, 100%); max-height: min(90vh, 900px); overflow: auto; padding: 20px;
  border: 1px solid var(--border); border-radius: 14px;
  background: var(--bg-elevated); color: var(--text);
  color-scheme: dark;
  box-shadow: 0 20px 70px rgb(0 0 0 / 0.55);
}
.transcode-dialog header, .transcode-dialog footer, .job-top { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.transcode-dialog h2 { margin: 0 0 4px; }
.transcode-dialog p { margin: 6px 0; }
.transcode-dialog .field { display: flex; flex-direction: column; gap: 6px; margin: 0; }
.transcode-dialog .field > span { color: var(--text-dim); font-size: 12px; }
.transcode-dialog .input,
.transcode-dialog .select { background: var(--bg); color: var(--text); border-color: var(--border); }
.transcode-dialog .select option { background: var(--bg-elevated); color: var(--text); }
.transcode-dialog .hint { color: var(--text-dim); }
.transcode-controls { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; align-items: end; margin: 16px 0; }
.target-field { grid-column: span 2; }
.transcode-list { margin: 14px 0; }
.transcode-item { padding: 12px; margin: 8px 0; border: 1px solid var(--border); border-radius: 10px; }
.item-head { display: flex; gap: 10px; align-items: baseline; }
.rate-line { display: flex; flex-wrap: wrap; gap: 18px; margin-top: 8px; }
.item-meta { font-size: 12px; }
.transcode-dialog footer { margin-top: 16px; }
.job-row { padding: 12px 0; border-top: 1px solid var(--border); }
.progress { height: 8px; border-radius: 8px; overflow: hidden; background: var(--border); margin: 8px 0; }
.progress i { display: block; height: 100%; background: var(--accent); }
@media (max-width: 640px) {
  .transcode-controls { grid-template-columns: 1fr; }
  .target-field { grid-column: auto; }
}
</style>
