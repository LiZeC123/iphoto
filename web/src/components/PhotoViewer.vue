<script setup lang="ts">
import PhotoSwipe from 'photoswipe'
import 'photoswipe/style.css'
import type { SlideData } from 'photoswipe'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { assetsApi } from '@/api/assets'
import { hiddenApi } from '@/api/hidden'
import { errorMessage } from '@/api/settings'
import { tagsApi } from '@/api/tags'
import { transcodeApi } from '@/api/transcode'
import type { StoryboardStatus, TranscodeJob } from '@/api/transcode'
import type { Asset } from '@/api/types'
import MetadataOverlay from '@/components/MetadataOverlay.vue'
import TagSelector from '@/components/TagSelector.vue'
import TranscodeDialog from '@/components/TranscodeDialog.vue'
import { formatBytes, formatDate } from '@/utils/format'
import { isVideoAsset, needsDisplayProxy } from '@/utils/media'

const props = withDefaults(
  defineProps<{
    assets: Asset[]
    startIndex: number
    open: boolean
    /** hidden：隐藏页查看器，删除按钮与 G 快捷键改为「解除隐藏」。 */
    mode?: 'normal' | 'hidden'
    /** 浏览页：只保留查看、缩放和切换，不显示任何编辑入口。 */
    readOnly?: boolean
    /** 浏览页手机端：左右点击切图；单指横向滑动切图仍然保留。 */
    mobileTapNavigation?: boolean
  }>(),
  { mode: 'normal', readOnly: false, mobileTapNavigation: false },
)
const emit = defineEmits<{
  close: []
  updated: [asset: Asset]
  deleted: [hash: string]
  unhidden: [hash: string]
  'index-change': [index: number]
  /** PhotoSwipe 的当前图片已经可以显示；每次实际切换只发一次。 */
  'slide-ready': [index: number]
  /** PhotoSwipe 顶部工具栏/界面层的显示状态变化。 */
  'ui-visible-change': [visible: boolean]
  changed: []
}>()

const currentIndex = ref(0)
const uiVisible = ref(true)
const panelOpen = ref(!isCompactViewport())
const note = ref('')
const override = ref('')
const nameInput = ref('')
const saving = ref(false)
const renaming = ref(false)
const revealing = ref(false)
const deleting = ref(false)
const error = ref('')
const notice = ref('')
const assetTags = ref<string[]>([])
const tagsBusy = ref(false)
// 删除后等待父组件更新列表，再按目标下标重新打开查看器。
const pendingIndex = ref<number | null>(null)
// 元数据覆盖层：按 E 打开，独立于 PhotoSwipe 的图片显示层。
const metadataOpen = ref(false)
const transcodeOpen = ref(false)
const videoCodec = ref('')
const videoBitRate = ref(0)
const storyboards = ref<Record<string, StoryboardStatus>>({})
const storyboardInflight = new Set<string>()
const storyboardTimers = new Map<string, number>()
const currentTranscodeJob = ref<TranscodeJob | null>(null)
let transcodePollTimer: number | undefined
let posterObserver: MutationObserver | null = null
let videoDetailSeq = 0

let pswp: PhotoSwipe | null = null
// 程序内部重建查看器（如删除后切到下一张）时抑制 close 事件，避免父组件误关。
let suppressClose = false
// 当前 change 已经发生、但本轮就绪信号还没有发出的下标，以及 PhotoSwipe 的
// loadComplete 与 change 谁先到都不影响最终只发一次 slide-ready。
let shownSlideIndex = -1
let slideReadyAnnounced = false

const current = computed<Asset | null>(() => props.assets[currentIndex.value] ?? null)
const isCurrentVideo = computed(() => isVideoAsset(current.value))
const currentStoryboard = computed<StoryboardStatus | undefined>(() =>
  current.value ? storyboards.value[current.value.hash] : undefined,
)
const isHiddenMode = computed(() => props.mode === 'hidden')
const dimensions = computed(() => {
  const asset = current.value
  if (!asset || asset.width == null || asset.height == null) return '—'
  return `${asset.width}×${asset.height}`
})

function isCompactViewport(): boolean {
  return typeof window !== 'undefined' && window.matchMedia('(max-width: 767px)').matches
}

function isTouchNavigationMode(): boolean {
  return (
    props.mobileTapNavigation &&
    props.readOnly &&
    (isCompactViewport() || window.matchMedia('(pointer: coarse)').matches)
  )
}

// 只在切换图片（哈希变化）时重置表单；保存/重命名后父组件替换同一条记录不应清空提示。
watch(
  () => current.value?.hash ?? '',
  () => {
    metadataOpen.value = false
    const asset = current.value
    note.value = asset?.note ?? ''
    override.value = asset?.taken_at_override ? asset.taken_at_override.slice(0, 16) : ''
    nameInput.value = asset?.original_name ?? ''
    error.value = ''
    notice.value = ''
    assetTags.value = []
    videoCodec.value = ''
    videoBitRate.value = 0
    currentTranscodeJob.value = null
    clearTranscodePoll()
    videoDetailSeq++
    if (asset && !props.readOnly) {
      void loadTags(asset.hash)
    }
    if (asset && isVideoAsset(asset)) {
      if (!props.readOnly) void loadVideoDetails(asset.hash)
      if (props.open) {
        void loadStoryboard(asset.hash)
        if (!props.readOnly) void loadTranscodeStatus(asset.hash)
      }
    }
  },
  { immediate: true },
)

async function loadTags(hash: string): Promise<void> {
  try {
    const detail = await assetsApi.get(hash)
    if (current.value?.hash === hash) {
      assetTags.value = detail.tags
      if (detail.video) {
        videoCodec.value = detail.video.video_codec
        videoBitRate.value = detail.video.video_bit_rate
      }
    }
  } catch (err) {
    error.value = errorMessage(err)
  }
}

async function loadVideoDetails(hash: string): Promise<void> {
  const seq = ++videoDetailSeq
  try {
    const quote = await transcodeApi.preview({ hashes: [hash], codec: '', tier: '', target_bit_rate: 0 })
    if (seq !== videoDetailSeq || current.value?.hash !== hash) return
    const item = quote.items[0]
    if (item?.video_codec) videoCodec.value = item.video_codec
    if (item?.actual_bit_rate) videoBitRate.value = item.actual_bit_rate
  } catch {
    // 转码能力不可用时仍可播放；码率显示为未知。
  }
}

function applyStoryboardPosters(): void {
  const root = pswp?.element
  if (!root) return
  root.querySelectorAll<HTMLVideoElement>('video.iphoto-video[data-asset-hash]').forEach((video) => {
    const status = storyboards.value[video.dataset.assetHash ?? '']
    if (status?.state === 'ready' && status.image_url) {
      video.poster = status.image_url
    }
  })
}

async function loadStoryboard(hash: string): Promise<void> {
  if (storyboardInflight.has(hash) || storyboards.value[hash]?.state === 'ready') return
  storyboardInflight.add(hash)
  try {
    const result = await transcodeApi.storyboard(hash)
    storyboards.value = { ...storyboards.value, [hash]: result }
    if (result.state === 'ready') {
      applyStoryboardPosters()
    } else if (result.state === 'pending' && props.open) {
      const timer = window.setTimeout(() => {
        storyboardTimers.delete(hash)
        void loadStoryboard(hash)
      }, 1000)
      storyboardTimers.set(hash, timer)
    }
  } catch {
    storyboards.value = {
      ...storyboards.value,
      [hash]: { state: 'failed', message: '故事板状态读取失败，切换视频后可重试' },
    }
  } finally {
    storyboardInflight.delete(hash)
  }
}

function clearTranscodePoll(): void {
  if (transcodePollTimer) window.clearTimeout(transcodePollTimer)
  transcodePollTimer = undefined
}

async function loadTranscodeStatus(hash: string): Promise<void> {
  clearTranscodePoll()
  try {
    const result = await transcodeApi.forAsset(hash)
    if (current.value?.hash !== hash) return
    const jobs = (result.batch?.jobs ?? []).filter((job) => job.asset_hash === hash)
    currentTranscodeJob.value = jobs.length ? jobs[jobs.length - 1] : null
    const status = currentTranscodeJob.value?.status
    if (
      status &&
      ['queued', 'running', 'verifying', 'committing'].includes(status) &&
      props.open
    ) {
      transcodePollTimer = window.setTimeout(() => void loadTranscodeStatus(hash), 1200)
    }
  } catch {
    // 状态读取失败不影响视频播放；不把临时网络错误伪装成转码失败。
  }
}

function transcodeStatusText(job: TranscodeJob): string {
  switch (job.status) {
    case 'queued': return '排队中'
    case 'running': return `转码中 ${job.progress}%`
    case 'verifying': return '正在校验产物'
    case 'committing': return '正在提交结果'
    case 'done': return '已完成'
    case 'failed': return '失败'
    case 'cancelled': return '已取消'
    case 'interrupted': return '已中断'
    case 'blocked': return '未开始（空间不足）'
  }
}

function formatBitRate(bps: number): string {
  if (!bps) return '未知'
  if (bps >= 1_000_000) return `${(bps / 1_000_000).toFixed(2)} Mbps`
  return `${Math.round(bps / 1000)} kbps`
}

function onTranscodeCompleted(): void {
  transcodeOpen.value = false
  emit('changed')
  emit('close')
}

function onTranscodeStarted(): void {
  const hash = current.value?.hash
  if (hash) void loadTranscodeStatus(hash)
}

// 标签改动即时生效：只发送增删差异。
async function applyTags(next: string[]): Promise<void> {
  const asset = current.value
  if (!asset) return
  const added = next.filter((name) => !assetTags.value.includes(name))
  const removed = assetTags.value.filter((name) => !next.includes(name))
  if (!added.length && !removed.length) return
  tagsBusy.value = true
  error.value = ''
  try {
    await tagsApi.batch([asset.hash], added, removed)
    assetTags.value = next
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    tagsBusy.value = false
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) {
      openViewer()
      const asset = current.value
      if (asset && isVideoAsset(asset)) {
        void loadStoryboard(asset.hash)
        if (!props.readOnly) void loadTranscodeStatus(asset.hash)
      }
    } else {
      metadataOpen.value = false
      // 用户主动关闭时 PhotoSwipe 已经在 close 流程中，不能再 destroy 一次；
      // 父页面主动收起（幻灯片换相册、系统返回）则静默销毁，避免再发出 close。
      if (pswp && !pswp.isDestroying) destroy()
    }
  },
  { immediate: true },
)

function openViewer(index = props.startIndex): void {
  pauseAllVideos()
  destroy()
  if (!props.assets.length) return
  if (props.readOnly || isCompactViewport()) panelOpen.value = false
  shownSlideIndex = -1
  slideReadyAnnounced = false

  const dataSource: SlideData[] = props.assets.map((asset) => {
    if (isVideoAsset(asset)) {
      // MP4 直接交给原生 <video> 播放；/file 已支持 Range，可拖动进度。
      return {
        html: videoSlideHTML(asset),
        ...slideSize(asset),
        alt: asset.original_name,
      }
    }
    return {
      // TIFF/HEIC 浏览器无法直接显示，改读服务端生成的 JPEG 预览；其它格式仍读原图。
      src: needsDisplayProxy(asset) ? assetsApi.previewUrl(asset.hash) : assetsApi.fileUrl(asset.hash),
      msrc: assetsApi.thumbUrl(asset.hash),
      ...slideSize(asset),
      alt: asset.original_name,
    }
  })

  currentIndex.value = Math.min(Math.max(index, 0), props.assets.length - 1)
  uiVisible.value = true
  const instance = new PhotoSwipe({
    dataSource,
    index: currentIndex.value,
    showHideAnimationType: 'fade',
    bgOpacity: 0.94,
    arrowKeys: true,
    closeOnVerticalDrag: true,
    tapAction: (point: { x: number; y: number }) => handleTap(point),
    // 关闭焦点陷阱，否则面板里的输入框无法保持焦点。
    trapFocus: false,
    // 默认最大仅到「原图大小」，小尺寸图片仍会显得偏小；
    // 这里允许在适配尺寸基础上继续放大（约 8 倍适配尺寸，且至少 4 倍原图）。
    secondaryZoomLevel: (zoomLevel) => Math.min(Math.max(zoomLevel.fit * 3, 1), 4),
    maxZoomLevel: (zoomLevel) => Math.max(4, zoomLevel.fit * 8),
  })
  // 把缩放控件放到 PhotoSwipe 右上角的工具栏里（与自带的缩放、关闭按钮同排）。
  instance.on('uiRegister', () => {
    const ui = instance.ui
    if (!ui) return
    ui.registerElement({
      name: 'iphotoZoomOut',
      className: 'iphoto-zoom',
      title: '缩小（S）',
      ariaLabel: '缩小',
      order: 8,
      isButton: true,
      html: '<span aria-hidden="true">−</span>',
      onClick: () => zoomBy(1 / 1.5),
    })
    ui.registerElement({
      name: 'iphotoZoomIn',
      className: 'iphoto-zoom',
      title: '放大（W，也可滚轮 / 双击图片）',
      ariaLabel: '放大',
      order: 9,
      isButton: true,
      html: '<span aria-hidden="true">+</span>',
      onClick: () => zoomBy(1.5),
    })
    ui.registerElement({
      name: 'iphotoZoomActual',
      className: 'iphoto-zoom iphoto-zoom--actual',
      title: '缩放到原图实际大小（1:1）',
      ariaLabel: '实际大小',
      order: 9.5,
      isButton: true,
      html: '<span aria-hidden="true">1:1</span>',
      onClick: () => zoomActual(),
    })
  })

  pswp = instance
  // 旧实例的动画回调可能在重新打开之后才触发，所有回调都要校验实例身份。
  instance.on('change', () => {
    if (pswp !== instance) return
    pauseAllVideos()
    currentIndex.value = instance.currIndex
    shownSlideIndex = instance.currIndex
    slideReadyAnnounced = false
    syncVideoMode()
    emit('index-change', currentIndex.value)
    // 预加载的相邻图在成为当前图时不会再次触发 loadComplete；所以 change
    // 之后主动检查一次是否已经可显示，而不是只等加载事件。
    queueMicrotask(() => announceSlideReady(instance))
  })
  instance.on('loadComplete', (event) => {
    if (pswp !== instance || event.slide !== instance.currSlide) return
    applyStoryboardPosters()
    queueMicrotask(() => announceSlideReady(instance))
  })
  instance.on('close', () => {
    pauseAllVideos()
    if (!suppressClose) emit('close')
  })
  instance.on('destroy', () => {
    if (pswp === instance) pswp = null
  })
  instance.init()
  posterObserver?.disconnect()
  if (instance.element) {
    // PhotoSwipe 可能在异步动画/加载后才把 <video> 插入 DOM。节点一出现就
    // 重新应用已就绪的故事板封面，不能只依赖固定延时。
    posterObserver = new MutationObserver(() => applyStoryboardPosters())
    posterObserver.observe(instance.element, { childList: true, subtree: true })
  }
  syncVideoMode()
}

// 当前图片已可显示时发出一次 ready。PhotoSwipe 在 images 已缓存/已预加载时
// 会在 change 前或 change 后完成加载，因此必须以“当前内容不再 loading”为准。
function announceSlideReady(instance: PhotoSwipe): void {
  if (pswp !== instance || slideReadyAnnounced) return
  const slide = instance.currSlide
  if (!slide || slide.index !== shownSlideIndex) return
  // 不能只看 isLoading()：新内容尚未开始加载时状态是 idle，也会返回 false。
  // 只有真正 loaded（或失败，仍继续播放）才视为本张就绪。
  if (slide.content.state !== 'loaded' && slide.content.state !== 'error') return
  slideReadyAnnounced = true
  emit('slide-ready', slide.index)
}

function togglePhotoSwipeControls(instance: PhotoSwipe): void {
  if (!instance.element) return
  const visible = !instance.element.classList.contains('pswp--ui-visible')
  instance.element.classList.toggle('pswp--ui-visible', visible)
  uiVisible.value = visible
  emit('ui-visible-change', visible)
}

// 手机浏览查看器：未放大时点击左侧 1/3 上一张、右侧 1/3 下一张，中间切换控件。
// 放大后不切图，避免看细节时误跳；视频交给原生控件。
function handleTap(point: { x: number; y: number }): void {
  if (!pswp || pswp.isDestroying) return
  if (isTouchNavigationMode()) {
    const slide = pswp.currSlide
    const isStillImage = slide && !isVideoAsset(props.assets[slide.index])
    const atFit = slide && slide.currZoomLevel <= slide.zoomLevels.fit + 0.5
    if (isStillImage && atFit) {
      if (point.x <= pswp.viewportSize.x / 3) {
        if (pswp.currIndex > 0) pswp.prev()
        return
      }
      if (point.x >= (pswp.viewportSize.x * 2) / 3) {
        if (pswp.currIndex < props.assets.length - 1) pswp.next()
        return
      }
    }
  }
  togglePhotoSwipeControls(pswp)
}

// 预览图的后端长边上限（与 internal/media.PreviewLongEdge 保持一致）。
const PREVIEW_LONG_EDGE = 2560

// 视频的 slide 尺寸按视口计算，交给 <video> 的 object-fit: contain 适配横竖屏，
// 避免使用固定 16:9 盒子时竖屏视频被压得很小。
function slideSize(asset: Asset): { width: number; height: number } {
  if (isVideoAsset(asset)) {
    return {
      width: Math.max(320, Math.round(window.innerWidth)),
      height: Math.max(240, Math.round(window.innerHeight)),
    }
  }
  let width = asset.width ?? 1600
  let height = asset.height ?? 1200
  if (needsDisplayProxy(asset)) {
    const scale = Math.min(1, PREVIEW_LONG_EDGE / Math.max(width, height))
    if (scale < 1) {
      width = Math.max(1, Math.round(width * scale))
      height = Math.max(1, Math.round(height * scale))
    }
  }
  return { width, height }
}

// 视频 slide 的 HTML：hash 是十六进制，URL 由它拼成，无需转义。
function videoSlideHTML(asset: Asset): string {
  const src = assetsApi.fileUrl(asset.hash)
  const status = storyboards.value[asset.hash]
  const poster = status?.state === 'ready' && status.image_url
    ? status.image_url
    : assetsApi.thumbUrl(asset.hash)
  return (
    `<video class="iphoto-video" data-asset-hash="${asset.hash}" controls playsinline preload="metadata"` +
    ` src="${src}" poster="${poster}"></video>`
  )
}

// 当前正在播放的 video 元素；切换/关闭时显式暂停，避免移出 DOM 后继续出声。
let activeVideo: HTMLVideoElement | null = null

function pauseActiveVideo(): void {
  if (activeVideo) {
    activeVideo.pause()
    activeVideo = null
  }
}

function captureActiveVideo(): void {
  activeVideo = (pswp?.element?.querySelector('video.iphoto-video') as HTMLVideoElement | null) ?? null
}

// 关闭/切换时同时暂停已捕获和仍在 DOM 中的视频，避免残留播放。
function pauseAllVideos(): void {
  pauseActiveVideo()
  pswp?.element?.querySelectorAll('video').forEach((el) => {
    try {
      ;(el as HTMLVideoElement).pause()
    } catch {
      // 忽略已销毁的元素
    }
  })
}

// 视频 slide 下关闭垂直拖拽关闭与方向键翻页，避免和原生控件冲突；同时隐藏缩放按钮。
function syncVideoMode(): void {
  if (!pswp) return
  const video = isCurrentVideo.value
  pswp.element?.classList.toggle('iphoto-video-mode', video)
  pswp.options.closeOnVerticalDrag = !video
  pswp.options.arrowKeys = !video
  if (video) {
    captureActiveVideo()
    applyStoryboardPosters()
    // 首次打开时 content 可能还没挂到 DOM，稍后再捕获一次。
    window.setTimeout(() => {
      if (pswp && isCurrentVideo.value) {
        captureActiveVideo()
        applyStoryboardPosters()
      }
    }, 150)
  } else {
    pauseActiveVideo()
  }
}

function destroy(): void {
  metadataOpen.value = false
  pauseAllVideos()
  clearTranscodePoll()
  posterObserver?.disconnect()
  posterObserver = null
  storyboardTimers.forEach((timer) => window.clearTimeout(timer))
  storyboardTimers.clear()
  if (!pswp) return
  const instance = pswp
  pswp = null
  // PhotoSwipe.destroy() 内部会先 close()，这里屏蔽它触发的 close 事件。
  suppressClose = true
  try {
    instance.destroy()
  } finally {
    suppressClose = false
  }
}

// ---- 缩放 ----

function zoomBy(ratio: number): void {
  if (isCurrentVideo.value) return
  const slide = pswp?.currSlide
  if (!slide) return
  const levels = slide.zoomLevels
  const base = slide.currZoomLevel || levels.initial || 1
  const target = Math.min(levels.max, Math.max(levels.min, base * ratio))
  slide.zoomTo(target, undefined, 160)
}

function zoomActual(): void {
  if (isCurrentVideo.value) return
  const slide = pswp?.currSlide
  if (!slide) return
  const target = Math.min(1, slide.zoomLevels.max)
  slide.zoomTo(Math.max(slide.zoomLevels.fit, target), undefined, 160)
}

// 浏览页幻灯片控制器通过这两个方法推进当前相册内的图片。
// 到末张时 nextSlide 返回 false，由父页面负责切换到下一个相册。
function nextSlide(): boolean {
  if (!pswp || pswp.isDestroying) return false
  const before = pswp.currIndex
  pswp.next()
  return pswp.currIndex !== before
}

function prevSlide(): boolean {
  if (!pswp || pswp.isDestroying) return false
  const before = pswp.currIndex
  pswp.prev()
  return pswp.currIndex !== before
}

defineExpose({ nextSlide, prevSlide })

// ---- 保存 / 重命名 / 删除 / 打开目录 ----

async function save(): Promise<void> {
  const asset = current.value
  if (!asset) return
  saving.value = true
  error.value = ''
  notice.value = ''
  try {
    const updated = await assetsApi.patch(asset.hash, {
      note: note.value,
      taken_at_override: override.value,
    })
    emit('updated', updated)
    notice.value = '已保存'
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    saving.value = false
  }
}

async function rename(): Promise<void> {
  const asset = current.value
  if (!asset) return
  const name = nameInput.value.trim()
  if (!name || name === asset.original_name) return
  renaming.value = true
  error.value = ''
  notice.value = ''
  try {
    const updated = await assetsApi.rename(asset.hash, name)
    nameInput.value = updated.original_name
    notice.value = `已重命名为 ${updated.original_name}`
    emit('updated', updated)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    renaming.value = false
  }
}

async function reveal(): Promise<void> {
  const asset = current.value
  if (!asset) return
  revealing.value = true
  error.value = ''
  notice.value = ''
  try {
    await assetsApi.reveal(asset.hash)
    notice.value = '已在系统文件浏览器中打开所在目录'
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    revealing.value = false
  }
}

async function remove(): Promise<void> {
  const asset = current.value
  if (!asset || deleting.value || isHiddenMode.value) return
  deleting.value = true
  error.value = ''
  notice.value = ''
  try {
    await assetsApi.remove(asset.hash)
    // 删除后，原来的下一张会顶到当前下标；没有下一张时退出查看器。
    const hasNext = currentIndex.value < props.assets.length - 1
    if (hasNext) pendingIndex.value = currentIndex.value
    emit('deleted', asset.hash)
    if (!hasNext) pswp?.close()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

// 隐藏页：G 与按钮都执行解除隐藏，成功后按「删除后切下一张」的同一套逻辑回退。
async function unhide(): Promise<void> {
  const asset = current.value
  if (!asset || deleting.value) return
  deleting.value = true
  error.value = ''
  notice.value = ''
  try {
    const res = await hiddenApi.unhide([asset.hash])
    const failure = res.results.find((item) => !item.ok)
    if (failure) throw new Error(failure.error ?? '解除隐藏失败')
    const hasNext = currentIndex.value < props.assets.length - 1
    if (hasNext) pendingIndex.value = currentIndex.value
    emit('unhidden', asset.hash)
    if (!hasNext) pswp?.close()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    deleting.value = false
  }
}

// ---- 键盘快捷键：A 上一张 / D 下一张 / W 放大 / S 缩小 / Q 退出 / E 元数据 / G 删除或解除隐藏 ----

function isTypingTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el) return false
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable
}

function onKeydown(event: KeyboardEvent): void {
  if (!props.open || !pswp || pswp.isDestroying) return
  // 元数据覆盖层打开时由它自己的捕获阶段监听器处理按键。
  if (metadataOpen.value) return
  if (event.defaultPrevented || event.isComposing) return
  if (event.metaKey || event.ctrlKey || event.altKey) return
  if (isTypingTarget(event.target)) return
  // 视频控件获得焦点时把按键（空格、方向键等）交给原生控件。
  if ((event.target as HTMLElement | null)?.closest('video')) return
  switch (event.key.toLowerCase()) {
    case 'a':
      event.preventDefault()
      pswp.prev()
      break
    case 'd':
      event.preventDefault()
      pswp.next()
      break
    case 'w':
      event.preventDefault()
      zoomBy(1.5)
      break
    case 's':
      event.preventDefault()
      zoomBy(1 / 1.5)
      break
    case 'q':
      event.preventDefault()
      pswp.close()
      break
    case 'e':
      if (props.readOnly) return
      // 屏蔽长按产生的重复事件，避免关闭后又立即打开。
      if (event.repeat) return
      event.preventDefault()
      metadataOpen.value = true
      break
    case 'g':
      if (props.readOnly) return
      // 屏蔽长按产生的重复事件，避免连续删除/解除隐藏多张。
      if (event.repeat) return
      event.preventDefault()
      if (isHiddenMode.value) void unhide()
      else void remove()
      break
    default:
      break
  }
}

onMounted(() => {
  window.addEventListener('keydown', onKeydown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown)
})

// 父组件把被删除的图片从列表移除后，按目标下标重新打开；没有剩余图片则退出查看器。
watch(
  () => props.assets,
  (list) => {
    const target = pendingIndex.value
    if (target === null) return
    pendingIndex.value = null
    if (!props.open) return
    if (!list.length) {
      emit('close')
      return
    }
    openViewer(Math.min(target, list.length - 1))
  },
)

onBeforeUnmount(destroy)
</script>

<template>
  <Teleport to="body">
    <div v-if="open && !readOnly" class="viewer-panel" :class="{ collapsed: !panelOpen }">
      <button class="panel-toggle btn btn-sm" type="button" @click="panelOpen = !panelOpen">
        {{ panelOpen ? '收起信息' : '文件信息' }}
      </button>

      <div v-if="panelOpen && current" class="panel-body">
        <h3 :title="current.original_name">{{ current.original_name }}</h3>
        <p
          v-if="isCurrentVideo && currentStoryboard?.state === 'pending'"
          class="hint dim"
        >
          故事板生成中…
        </p>
        <p
          v-else-if="isCurrentVideo && (currentStoryboard?.state === 'failed' || currentStoryboard?.state === 'unavailable')"
          class="hint dim"
        >
          {{
            currentStoryboard.message ||
            (currentStoryboard.state === 'failed' ? '故事板生成失败' : '该视频暂不支持故事板')
          }}
        </p>
        <p v-if="isCurrentVideo && currentTranscodeJob" class="hint dim transcode-status">
          转码：{{ transcodeStatusText(currentTranscodeJob) }}
          <template v-if="currentTranscodeJob.error">— {{ currentTranscodeJob.error }}</template>
        </p>
        <dl class="kv">
          <dt>类型</dt>
          <dd>{{ isCurrentVideo ? '视频' : '图片' }}</dd>
          <dt>尺寸</dt>
          <dd>{{ dimensions }}</dd>
          <dt>大小</dt>
          <dd>{{ formatBytes(current.size) }}</dd>
          <dt>时间</dt>
          <dd>{{ formatDate(current.taken_at) }}</dd>
          <dt>时间来源</dt>
          <dd>{{ current.taken_at_source ?? '—' }}</dd>
          <dt>路径</dt>
          <dd class="mono break">{{ current.rel_path }}</dd>
          <template v-if="isCurrentVideo">
            <dt>编码格式</dt>
            <dd>{{ videoCodec || '未知' }}</dd>
            <dt>视频码率</dt>
            <dd>{{ formatBitRate(videoBitRate) }}</dd>
          </template>
        </dl>

        <label class="field">
          <span>重命名（扩展名保持不变）</span>
          <div class="rename-row">
            <input
              v-model="nameInput"
              class="input"
              spellcheck="false"
              @keydown.stop
              @keyup.enter.stop="rename"
            />
            <button
              class="btn btn-sm"
              type="button"
              :disabled="renaming || !nameInput.trim() || nameInput.trim() === current.original_name"
              @click="rename"
            >
              {{ renaming ? '保存中…' : '重命名' }}
            </button>
          </div>
        </label>

        <label class="field">
          <span>标签</span>
          <TagSelector
            :model-value="assetTags"
            placeholder="添加标签"
            @update:model-value="applyTags"
          />
        </label>

        <label class="field">
          <span>备注</span>
          <textarea
            v-model="note"
            rows="3"
            class="input"
            placeholder="为这个文件写点描述"
            @keydown.stop
          />
        </label>
        <label class="field">
          <span>拍摄时间（覆盖）</span>
          <input v-model="override" type="datetime-local" step="1" class="input" @keydown.stop />
        </label>
        <p class="hint dim">留空则使用自动解析时间。</p>
        <p v-if="isCurrentVideo" class="hint dim">
          视频直接在本页播放（可拖动进度）。若浏览器不支持该编码，可用「在文件浏览器中显示」交给系统播放器。
        </p>
        <p v-else-if="isHiddenMode" class="hint dim shortcuts">
          快捷键：<kbd>A</kbd> 上一张 · <kbd>D</kbd> 下一张 · <kbd>W</kbd> 放大 · <kbd>S</kbd> 缩小 ·
          <kbd>Q</kbd> 退出 · <kbd>E</kbd> 元数据 · <kbd>G</kbd> 解除隐藏
        </p>
        <p v-else class="hint dim shortcuts">
          快捷键：<kbd>A</kbd> 上一张 · <kbd>D</kbd> 下一张 · <kbd>W</kbd> 放大 · <kbd>S</kbd> 缩小 ·
          <kbd>Q</kbd> 退出 · <kbd>E</kbd> 元数据 · <kbd>G</kbd> 删除当前图片
        </p>

        <p v-if="error" class="banner error">{{ error }}</p>
        <p v-if="notice" class="banner notice">{{ notice }}</p>

        <div class="toolbar">
          <button class="btn btn-primary btn-sm" :disabled="saving" @click="save">
            {{ saving ? '保存中…' : '保存' }}
          </button>
          <button class="btn btn-sm" type="button" @click="metadataOpen = true">
            元数据（E）
          </button>
          <button
            v-if="isCurrentVideo && !isHiddenMode"
            class="btn btn-sm"
            type="button"
            @click="transcodeOpen = true"
          >
            转码
          </button>
          <button class="btn btn-sm" type="button" :disabled="revealing" @click="reveal">
            {{ revealing ? '打开中…' : '在文件浏览器中显示' }}
          </button>
          <button
            v-if="isHiddenMode"
            class="btn btn-primary btn-sm"
            :disabled="deleting"
            @click="unhide"
          >
            {{ deleting ? '处理中…' : '解除隐藏（G）' }}
          </button>
          <button v-else class="btn btn-danger btn-sm" :disabled="deleting" @click="remove">
            {{ deleting ? '处理中…' : '移入回收站' }}
          </button>
        </div>
      </div>
    </div>
    <!-- 只读浏览页把幻灯片控制放进查看器；不影响图库/隐藏页原有布局。 -->
    <slot v-if="open" name="viewer-controls" :ui-visible="uiVisible" />
  </Teleport>

  <MetadataOverlay v-if="!readOnly" :open="metadataOpen" :asset="current" @close="metadataOpen = false" />
  <TranscodeDialog
    v-if="!readOnly && !isHiddenMode"
    :open="transcodeOpen"
    :hashes="current ? [current.hash] : []"
    @close="transcodeOpen = false"
    @completed="onTranscodeCompleted"
    @started="onTranscodeStarted"
  />
</template>

<style scoped>
.viewer-panel {
  position: fixed;
  top: 16px;
  left: 16px;
  z-index: 100001;
  width: 318px;
  max-height: calc(100dvh - 32px);
  /* 不裁剪标签下拉菜单；面板内容本身在 .panel-body 内滚动。 */
  overflow: visible;
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: 12px;
  background: rgba(27, 31, 38, 0.96);
  box-shadow: 0 18px 40px rgba(0, 0, 0, 0.45);
  backdrop-filter: blur(10px);
}


.viewer-panel.collapsed {
  width: auto;
}

.panel-toggle {
  margin-bottom: 8px;
}

.panel-body {
  max-height: calc(100dvh - 90px);
  padding-right: 2px;
  overflow-y: auto;
}

.panel-body h3 {
  margin: 2px 0 10px;
  overflow: hidden;
  font-size: 14px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.kv {
  display: grid;
  grid-template-columns: 68px 1fr;
  gap: 5px 8px;
  margin: 0 0 12px;
  font-size: 12px;
}

.kv dt {
  color: var(--text-dim);
}

.kv dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.break {
  word-break: break-all;
}

.shortcuts {
  margin-top: 6px;
}

.shortcuts kbd {
  padding: 0 4px;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: rgba(255, 255, 255, 0.06);
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 11px;
}

.field {
  display: block;
  margin-bottom: 10px;
  font-size: 12px;
  color: var(--text-dim);
}

.field span {
  display: block;
  margin-bottom: 4px;
}

.field .input {
  width: 100%;
  height: auto;
  padding: 6px 8px;
  resize: vertical;
}

.rename-row {
  display: flex;
  gap: 6px;
}

.rename-row .input {
  flex: 1;
  min-width: 0;
}

.viewer-panel .toolbar {
  flex-wrap: wrap;
  margin-top: 4px;
}

.banner.notice {
  margin: 8px 0;
  padding: 6px 8px;
  border-color: rgba(63, 191, 127, 0.4);
  background: rgba(63, 191, 127, 0.12);
  font-size: 12px;
}

.banner.error {
  margin: 8px 0;
  padding: 6px 8px;
  font-size: 12px;
}

@media (max-width: 767px) {
  .viewer-panel {
    top: auto;
    right: 8px;
    bottom: calc(8px + env(safe-area-inset-bottom));
    left: 8px;
    width: auto;
    max-height: 62dvh;
    padding: 10px;
    border-radius: 14px;
  }

  .viewer-panel.collapsed {
    width: auto;
  }

  .panel-body {
    max-height: calc(62dvh - 58px);
  }

.viewer-panel .toolbar .btn {
    min-height: 40px;
  }
}
</style>
