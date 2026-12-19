<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { albumsApi } from '@/api/albums'
import { browseApi, type BrowseMode } from '@/api/browse'
import { errorMessage } from '@/api/settings'
import type { Album, Asset } from '@/api/types'
import AlbumCardActions from '@/components/AlbumCardActions.vue'
import AssetThumb from '@/components/AssetThumb.vue'
import PageShell from '@/components/PageShell.vue'
import PhotoViewer from '@/components/PhotoViewer.vue'
import { useViewerHistoryLayer } from '@/composables/useViewerHistoryLayer'
import { isVideoAsset } from '@/utils/media'

type SlideSpeed = 'fast' | 'slow'
type ViewerHandle = { nextSlide: () => boolean; prevSlide: () => boolean }

const MODES: { value: BrowseMode; label: string }[] = [
  { value: 'favorites', label: '我的收藏' },
  { value: 'recommended', label: '猜你喜欢' },
  { value: 'random', label: '随便看看' },
  { value: 'recent', label: '最新相册' },
]

const mode = ref<BrowseMode>('recommended')
const queue = ref<Album[]>([])
const cursor = ref('')
const hasMore = ref(false)
const listLoading = ref(false)
const listError = ref('')
const listLoadFailed = ref(false)
const actionError = ref('')
const notice = ref('')
const menuAlbumId = ref<number | null>(null)
const loadMoreSentinel = ref<HTMLElement | null>(null)

const selectedIndex = ref(-1)
const openingAlbumId = ref<number | null>(null)
const assets = ref<Asset[]>([])
const viewerOpen = ref(false)
const viewerIndex = ref(0)
const viewerLoadedIndex = ref(-1)
const viewerRef = ref<ViewerHandle | null>(null)
const slideshow = ref<SlideSpeed | null>(null)
const slideshowPanelOpen = ref(false)
const slideshowPanel = ref<HTMLElement | null>(null)
const slideshowPointerInside = ref(false)
const favoriteBusyId = ref<number | null>(null)
const deleteBusyId = ref<number | null>(null)

let listGeneration = 0
let viewerGeneration = 0
let slideTimer: ReturnType<typeof setTimeout> | undefined
let slideshowPanelTimer: ReturnType<typeof setTimeout> | undefined
let sentinelObserver: IntersectionObserver | undefined
let activeLoad: Promise<void> | null = null
const SLIDESHOW_PANEL_IDLE_MS = 3000

const currentAlbum = computed<Album | null>(() =>
  selectedIndex.value >= 0 ? (queue.value[selectedIndex.value] ?? null) : null,
)
const currentAsset = computed<Asset | null>(() => assets.value[viewerIndex.value] ?? null)
const hasPlayableImages = computed(() => assets.value.some((asset) => !isVideoAsset(asset)))
const isInfiniteMode = computed(() => mode.value === 'favorites' || mode.value === 'recent')
const canRefreshBatch = computed(() => mode.value === 'recommended' || mode.value === 'random')
const emptyText = computed(() =>
  mode.value === 'favorites' ? '还没有收藏的相册' : '还没有相册',
)

const viewerHistory = useViewerHistoryLayer(closeViewerFromSystemBack)

function clearSlideTimer(): void {
  if (slideTimer) {
    clearTimeout(slideTimer)
    slideTimer = undefined
  }
}

function stopSlideshow(): void {
  slideshow.value = null
  clearSlideTimer()
}

function clearSlideshowPanelTimer(): void {
  if (slideshowPanelTimer) {
    clearTimeout(slideshowPanelTimer)
    slideshowPanelTimer = undefined
  }
}

function closeSlideshowPanel(): void {
  slideshowPanelOpen.value = false
  slideshowPointerInside.value = false
  clearSlideshowPanelTimer()
}

function slideshowPanelHasFocus(): boolean {
  return Boolean(slideshowPanel.value?.contains(document.activeElement))
}

// 面板自动收起；鼠标仍在面板内或焦点在选项上时保持展开。
function scheduleSlideshowPanelCollapse(): void {
  clearSlideshowPanelTimer()
  if (
    !slideshowPanelOpen.value ||
    slideshowPointerInside.value ||
    slideshowPanelHasFocus()
  ) {
    return
  }
  slideshowPanelTimer = setTimeout(() => {
    slideshowPanelTimer = undefined
    if (!slideshowPanelOpen.value) return
    if (slideshowPointerInside.value || slideshowPanelHasFocus()) return
    slideshowPanelOpen.value = false
  }, SLIDESHOW_PANEL_IDLE_MS)
}

function toggleSlideshowPanel(): void {
  slideshowPanelOpen.value = !slideshowPanelOpen.value
  if (slideshowPanelOpen.value) scheduleSlideshowPanelCollapse()
  else clearSlideshowPanelTimer()
}

function onSlideshowPointerEnter(event: PointerEvent): void {
  if (event.pointerType !== 'mouse') return
  slideshowPointerInside.value = true
  clearSlideshowPanelTimer()
}

function onSlideshowPointerLeave(event: PointerEvent): void {
  if (event.pointerType !== 'mouse') return
  slideshowPointerInside.value = false
  scheduleSlideshowPanelCollapse()
}

function onSlideshowFocusChange(): void {
  // 让浏览器先更新 activeElement，再判断焦点是在面板内还是已经离开。
  window.setTimeout(scheduleSlideshowPanelCollapse, 0)
}

function closeViewerFromSystemBack(): void {
  viewerGeneration++
  openingAlbumId.value = null
  stopSlideshow()
  closeSlideshowPanel()
  viewerOpen.value = false
  viewerLoadedIndex.value = -1
}

/** 主动关闭查看器：同时消费 open() 压入的同 URL 历史层。 */
function dismissViewer(): void {
  viewerGeneration++
  openingAlbumId.value = null
  stopSlideshow()
  closeSlideshowPanel()
  viewerOpen.value = false
  viewerLoadedIndex.value = -1
  viewerHistory.close()
}

function replaceAlbumByID(id: number, updated: Album): void {
  const index = queue.value.findIndex((album) => album.id === id)
  if (index < 0) return
  queue.value[index] = updated
  queue.value = [...queue.value]
}

function appendUnique(items: Album[]): void {
  const seen = new Set(queue.value.map((album) => album.id))
  queue.value.push(...items.filter((album) => !seen.has(album.id)))
}

function removeAlbumFromQueue(albumID: number): number {
  const index = queue.value.findIndex((album) => album.id === albumID)
  if (index < 0) return -1
  const wasSelected = currentAlbum.value?.id === albumID
  queue.value.splice(index, 1)
  queue.value = [...queue.value]
  if (wasSelected) {
    selectedIndex.value = -1
    assets.value = []
  } else if (selectedIndex.value > index) {
    selectedIndex.value--
  }
  return index
}

function loadPage(reset: boolean): Promise<void> {
  if (listLoading.value && activeLoad) return activeLoad
  const generation = ++listGeneration
  listLoading.value = true
  listError.value = ''
  listLoadFailed.value = false
  const task = (async () => {
    try {
      const page = await browseApi.list(mode.value, reset ? '' : cursor.value)
      if (generation !== listGeneration) return
      if (reset) queue.value = []
      appendUnique(page.items)
      cursor.value = page.next_cursor ?? ''
      hasMore.value = Boolean(page.next_cursor)
    } catch (err) {
      if (generation !== listGeneration) return
      listError.value = errorMessage(err)
      listLoadFailed.value = true
    } finally {
      if (generation === listGeneration) {
        listLoading.value = false
        activeLoad = null
      }
    }
  })()
  activeLoad = task
  return task
}

async function switchMode(next: BrowseMode): Promise<void> {
  if (next === mode.value || deleteBusyId.value !== null) return
  dismissViewer()
  mode.value = next
  listGeneration++
  listLoading.value = false
  activeLoad = null
  listLoadFailed.value = false
  queue.value = []
  cursor.value = ''
  hasMore.value = false
  selectedIndex.value = -1
  assets.value = []
  menuAlbumId.value = null
  await loadPage(true)
}

async function loadAllAssets(albumID: number): Promise<Asset[]> {
  const all: Asset[] = []
  let page = 1
  while (true) {
    const result = await albumsApi.items(albumID, page, 500)
    all.push(...result.items)
    if (all.length >= result.total || result.items.length === 0) break
    page++
  }
  return all
}

/**
 * 打开一个相册。普通点击直接进入只读图片查看器（从第一张开始）；
 * keepSlideshow 用于幻灯片自动跨相册，不重复增加访问次数。
 */
async function openAlbum(
  index: number,
  options: { visit?: boolean; keepSlideshow?: boolean } = {},
): Promise<void> {
  const album = queue.value[index]
  const { visit = true, keepSlideshow = false } = options
  if (!album || deleteBusyId.value !== null) return
  const generation = ++viewerGeneration
  menuAlbumId.value = null
  clearSlideTimer()
  closeSlideshowPanel()
  if (!keepSlideshow) stopSlideshow()
  viewerOpen.value = false
  viewerLoadedIndex.value = -1
  if (visit) {
    actionError.value = ''
    notice.value = ''
  }
  selectedIndex.value = index
  assets.value = []
  viewerIndex.value = 0
  openingAlbumId.value = album.id

  const visitPromise = visit
    ? browseApi.visit(album.id).catch((err) => {
        actionError.value = errorMessage(err)
        return null
      })
    : Promise.resolve(null)

  try {
    const [items, updated] = await Promise.all([loadAllAssets(album.id), visitPromise])
    if (generation !== viewerGeneration) return
    assets.value = items
    if (updated) replaceAlbumByID(album.id, updated)
    if (items.length === 0) {
      notice.value = '这个相册没有图片'
      return
    }
    // 幻灯片只进入有静态图片的相册；空相册和只有视频的相册会被直接跳过。
    if (keepSlideshow && !items.some((asset) => !isVideoAsset(asset))) return
    viewerOpen.value = true
    viewerHistory.open()
  } catch (err) {
    if (generation === viewerGeneration) actionError.value = errorMessage(err)
  } finally {
    if (generation === viewerGeneration) openingAlbumId.value = null
  }
}

async function loadMore(): Promise<void> {
  if (
    deleteBusyId.value !== null ||
    listLoading.value ||
    !hasMore.value ||
    listLoadFailed.value ||
    !isInfiniteMode.value
  ) {
    return
  }
  await loadPage(false)
}

function retryLoadMore(): void {
  if (listLoading.value || !hasMore.value) return
  listLoadFailed.value = false
  void loadPage(false)
}

function scrollBrowseToTop(): void {
  // 桌面由 .main 滚动，手机由页面滚动；两处都复位，兼容布局切换。
  const main = document.querySelector<HTMLElement>('.main')
  if (main) main.scrollTop = 0
  window.scrollTo({ top: 0, left: 0, behavior: 'auto' })
}

async function refreshBatch(): Promise<void> {
  if (deleteBusyId.value !== null) return
  scrollBrowseToTop()
  dismissViewer()
  listGeneration++
  listLoading.value = false
  activeLoad = null
  listLoadFailed.value = false
  queue.value = []
  cursor.value = ''
  hasMore.value = false
  selectedIndex.value = -1
  assets.value = []
  menuAlbumId.value = null
  await loadPage(true)
}

async function toggleFavorite(album: Album): Promise<void> {
  if (favoriteBusyId.value !== null || deleteBusyId.value !== null) return
  menuAlbumId.value = null
  favoriteBusyId.value = album.id
  actionError.value = ''
  try {
    const updated = await albumsApi.favorite(album.id, !album.favorite)
    if (mode.value === 'favorites' && !updated.favorite) {
      const wasSelected = currentAlbum.value?.id === album.id
      if (wasSelected && viewerOpen.value) dismissViewer()
      removeAlbumFromQueue(album.id)
      if (queue.value.length === 0 && hasMore.value) await loadPage(false)
      notice.value = '已取消收藏'
    } else {
      replaceAlbumByID(album.id, updated)
    }
  } catch (err) {
    actionError.value = errorMessage(err)
  } finally {
    if (favoriteBusyId.value === album.id) favoriteBusyId.value = null
  }
}

async function deleteAlbum(album: Album): Promise<void> {
  if (deleteBusyId.value !== null || favoriteBusyId.value !== null) return
  menuAlbumId.value = null
  deleteBusyId.value = album.id
  actionError.value = ''
  notice.value = ''
  try {
    const impact = await browseApi.deleteImpact(album.id)
    if (impact.shared > 0) {
      const message =
        `这个相册有 ${impact.shared} 张图片仍属于其他相册。` +
        `删除相册后只会把 ${impact.will_trash} 张独占图片移入回收站，其余图片会保留。\n\n确定删除吗？`
      if (!window.confirm(message)) return
    }
    const wasSelected = currentAlbum.value?.id === album.id
    if (wasSelected && viewerOpen.value) dismissViewer()
    const result = await browseApi.remove(album.id)
    const removedIndex = queue.value.findIndex((item) => item.id === album.id)
    if (removedIndex < 0) return
    queue.value.splice(removedIndex, 1)
    queue.value = [...queue.value]
    if (wasSelected) {
      selectedIndex.value = -1
      assets.value = []
    } else if (selectedIndex.value > removedIndex) {
      selectedIndex.value--
    }
    if (queue.value.length === 0 && hasMore.value) await loadPage(false)
    notice.value =
      result.trashed > 0
        ? `已删除相册，${result.trashed} 张独占图片已移入回收站`
        : '已删除相册'
  } catch (err) {
    actionError.value = errorMessage(err)
  } finally {
    if (deleteBusyId.value === album.id) deleteBusyId.value = null
  }
}

function onViewerClose(): void {
  // 父页面主动隐藏查看器（例如幻灯片换相册重开）也会触发 PhotoViewer 的 close；
  // 此时 viewerOpen 已经是 false，不能重复关闭或误消费历史层。
  if (!viewerOpen.value) return
  dismissViewer()
}

function onViewerIndex(index: number): void {
  viewerIndex.value = index
  viewerLoadedIndex.value = -1
  clearSlideTimer()
  if (slideshow.value && isVideoAsset(assets.value[index])) {
    // 视频不进入幻灯片的显示时长，直接跳到下一张。
    slideTimer = setTimeout(() => void advanceSlideshow(), 10)
  }
}

function onSlideReady(index: number): void {
  if (index !== viewerIndex.value) return
  viewerLoadedIndex.value = index
  if (slideshow.value) scheduleSlide()
}

function scheduleSlide(): void {
  clearSlideTimer()
  if (!slideshow.value || !viewerOpen.value || viewerLoadedIndex.value !== viewerIndex.value) return
  if (isVideoAsset(currentAsset.value)) {
    slideTimer = setTimeout(() => void advanceSlideshow(), 10)
    return
  }
  slideTimer = setTimeout(() => void advanceSlideshow(), slideshow.value === 'fast' ? 1000 : 2000)
}

function startSlideshow(speed: SlideSpeed): void {
  if (!viewerOpen.value || !hasPlayableImages.value) return
  actionError.value = ''
  slideshow.value = speed
  clearSlideTimer()
  if (viewerLoadedIndex.value === viewerIndex.value) scheduleSlide()
}

function setSlideshowSpeed(speed: SlideSpeed): void {
  slideshow.value = speed
  if (viewerLoadedIndex.value === viewerIndex.value) scheduleSlide()
}

function startSlideshowFromPanel(speed: SlideSpeed): void {
  startSlideshow(speed)
  if (slideshow.value) closeSlideshowPanel()
}

function setSlideshowSpeedFromPanel(speed: SlideSpeed): void {
  setSlideshowSpeed(speed)
  closeSlideshowPanel()
}

function stopSlideshowFromPanel(): void {
  stopSlideshow()
  closeSlideshowPanel()
}

function onViewerUiVisibleChange(visible: boolean): void {
  if (!visible) closeSlideshowPanel()
}

async function advanceSlideshow(): Promise<void> {
  if (!slideshow.value || !viewerOpen.value) return
  clearSlideTimer()
  // 是否到末尾由页面自己的当前下标判断，不再依赖 PhotoSwipe next() 的即时返回值。
  if (viewerIndex.value < assets.value.length - 1) {
    viewerRef.value?.nextSlide()
    return
  }
  await advanceToNextAlbum()
}

async function advanceToNextAlbum(): Promise<void> {
  if (!slideshow.value) return
  clearSlideTimer()
  let nextIndex = selectedIndex.value + 1
  while (slideshow.value) {
    if (nextIndex >= queue.value.length) {
      if (!hasMore.value) break
      const before = queue.value.length
      await loadPage(false)
      if (queue.value.length === before) break
    }
    if (nextIndex >= queue.value.length) break
    await openAlbum(nextIndex, { visit: false, keepSlideshow: true })
    if (!slideshow.value) return
    if (viewerOpen.value) return
    nextIndex++
  }
  stopSlideshow()
}

function onVisibilityChange(): void {
  if (document.hidden) {
    clearSlideTimer()
  } else if (slideshow.value && viewerOpen.value && viewerLoadedIndex.value === viewerIndex.value) {
    scheduleSlide()
  }
}

function closeAlbumMenu(): void {
  menuAlbumId.value = null
}

function onDocumentClick(): void {
  closeAlbumMenu()
  if (slideshowPanelOpen.value) closeSlideshowPanel()
}

function disconnectSentinelObserver(): void {
  sentinelObserver?.disconnect()
  sentinelObserver = undefined
}

// 相册卡片是普通文档流网格：桌面滚动 .main，手机滚动页面。
// root 交给视口，由浏览器同时处理滚动容器裁剪和页面滚动。
function observeSentinel(): void {
  disconnectSentinelObserver()
  if (
    !isInfiniteMode.value ||
    !hasMore.value ||
    listLoading.value ||
    listLoadFailed.value ||
    deleteBusyId.value !== null
  ) {
    return
  }
  const el = loadMoreSentinel.value
  if (!el || typeof IntersectionObserver === 'undefined') return
  sentinelObserver = new IntersectionObserver(
    (entries) => {
      if (entries.some((entry) => entry.isIntersecting)) void loadMore()
    },
    { rootMargin: '400px 0px' },
  )
  sentinelObserver.observe(el)
}

// 每次分页结束后重新观察：若新内容仍没有填满视口，哨兵会再次触发，
// 直到出现滚动空间或没有下一页；错误态则不自动重试，等待明确按钮。
watch(
  [
    loadMoreSentinel,
    isInfiniteMode,
    hasMore,
    listLoading,
    listLoadFailed,
    deleteBusyId,
    () => queue.value.length,
  ],
  () => {
    void nextTick(observeSentinel)
  },
  { flush: 'post' },
)

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  document.addEventListener('click', onDocumentClick)
  void loadPage(true)
})

onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', onVisibilityChange)
  document.removeEventListener('click', onDocumentClick)
  clearSlideTimer()
  clearSlideshowPanelTimer()
  disconnectSentinelObserver()
  viewerGeneration++
  listGeneration++
  activeLoad = null
})
</script>

<template>
  <PageShell title="浏览">
    <div class="browse-top">
      <div class="browse-modes" role="tablist" aria-label="相册选择方式">
        <button
          v-for="item in MODES"
          :key="item.value"
          class="browse-mode"
          :class="{ active: mode === item.value }"
          type="button"
          role="tab"
          :aria-selected="mode === item.value"
          @click="switchMode(item.value)"
        >
          {{ item.label }}
        </button>
      </div>
      <button
        v-if="canRefreshBatch"
        class="btn browse-refresh-top"
        type="button"
        :disabled="listLoading"
        @click="refreshBatch"
      >
        换一批
      </button>
    </div>

    <div v-if="listError" class="banner error browse-list-error">
      <span>{{ listError }}</span>
      <button
        v-if="isInfiniteMode && hasMore && !listLoading"
        class="btn btn-sm"
        type="button"
        @click="retryLoadMore"
      >
        重试
      </button>
    </div>
    <p v-if="actionError" class="banner error">{{ actionError }}</p>
    <p v-if="notice" class="banner">{{ notice }}</p>

    <section class="browse-queue" aria-label="相册">
      <div v-if="queue.length" class="browse-grid">
        <article
          v-for="(album, index) in queue"
          :key="album.id"
          class="browse-card"
          :class="{ active: selectedIndex === index }"
        >
          <button
            type="button"
            class="browse-card-open"
            :disabled="openingAlbumId === album.id || deleteBusyId !== null"
            :aria-label="`打开相册 ${album.name}`"
            @click="openAlbum(index, { visit: true })"
          >
            <span class="browse-cover">
              <AssetThumb v-if="album.cover_hash" :hash="album.cover_hash" :alt="album.name" />
              <span v-else class="browse-cover-empty">暂无封面</span>
            </span>
            <span class="browse-card-body">
              <strong :title="album.name">{{ album.name }}</strong>
              <span class="browse-card-meta">{{ album.count }} 张</span>
            </span>
          </button>

          <AlbumCardActions
            :album="album"
            :favorite-busy="favoriteBusyId === album.id"
            :delete-busy="deleteBusyId === album.id"
            :menu-open="menuAlbumId === album.id"
            @favorite="toggleFavorite(album)"
            @toggle-menu="menuAlbumId = menuAlbumId === album.id ? null : album.id"
            @delete="deleteAlbum(album)"
          />
        </article>
      </div>

      <div v-else-if="listLoading" class="empty">
        <div>加载中…</div>
      </div>
      <div v-else class="empty">
        <div><strong>{{ emptyText }}</strong></div>
      </div>

      <div v-if="isInfiniteMode" class="browse-queue-footer">
        <span v-if="listLoading" class="dim">加载中…</span>
        <span v-else-if="!hasMore && queue.length" class="dim">已经到底了</span>
      </div>
      <div
        v-if="isInfiniteMode && hasMore"
        ref="loadMoreSentinel"
        class="browse-load-sentinel"
        aria-hidden="true"
      />
      <button
        v-if="canRefreshBatch"
        class="btn browse-refresh-bottom"
        type="button"
        :disabled="listLoading"
        @click="refreshBatch"
      >
        {{ listLoading ? '加载中…' : '换一批' }}
      </button>
    </section>

    <PhotoViewer
      ref="viewerRef"
      :assets="assets"
      :start-index="viewerIndex"
      :open="viewerOpen"
      :mobile-tap-navigation="true"
      read-only
      @close="onViewerClose"
      @index-change="onViewerIndex"
      @slide-ready="onSlideReady"
      @ui-visible-change="onViewerUiVisibleChange"
    >
      <template #viewer-controls="{ uiVisible }">
        <div
          v-if="hasPlayableImages && uiVisible"
          class="viewer-slideshow-controls"
          :class="{ playing: slideshow !== null }"
          role="group"
          aria-label="幻灯片"
          @click.stop
          @pointerdown.stop
          @pointerenter="onSlideshowPointerEnter"
          @pointerleave="onSlideshowPointerLeave"
          @focusin="onSlideshowFocusChange"
          @focusout="onSlideshowFocusChange"
          @keydown.esc.stop.prevent="closeSlideshowPanel"
        >
          <button
            type="button"
            class="viewer-slideshow-toggle"
            :class="{ active: slideshowPanelOpen }"
            :aria-expanded="slideshowPanelOpen"
            aria-haspopup="true"
            aria-controls="viewer-slideshow-panel"
            :aria-label="
              slideshowPanelOpen
                ? '收起幻灯片选项'
                : slideshow
                  ? '幻灯片播放中，展开控制'
                  : '展开幻灯片控制'
            "
            @click.stop="toggleSlideshowPanel"
          >
            <span aria-hidden="true">{{ slideshow ? '●' : '▶' }}</span>
          </button>
          <div
            v-if="slideshowPanelOpen"
            id="viewer-slideshow-panel"
            ref="slideshowPanel"
            class="viewer-slideshow-panel"
            role="group"
            aria-label="幻灯片选项"
          >
            <template v-if="slideshow">
              <button
                type="button"
                class="viewer-slideshow-option"
                :class="{ active: slideshow === 'fast' }"
                :aria-pressed="slideshow === 'fast'"
                aria-label="快速幻灯片，每张 1 秒"
                @click.stop="setSlideshowSpeedFromPanel('fast')"
              >
                快 1秒
              </button>
              <button
                type="button"
                class="viewer-slideshow-option"
                :class="{ active: slideshow === 'slow' }"
                :aria-pressed="slideshow === 'slow'"
                aria-label="慢速幻灯片，每张 2 秒"
                @click.stop="setSlideshowSpeedFromPanel('slow')"
              >
                慢 2秒
              </button>
              <button
                type="button"
                class="viewer-slideshow-option viewer-slideshow-stop"
                aria-label="停止幻灯片"
                @click.stop="stopSlideshowFromPanel"
              >
                停止
              </button>
            </template>
            <template v-else>
              <button
                type="button"
                class="viewer-slideshow-option"
                aria-label="快速幻灯片，每张 1 秒"
                @click.stop="startSlideshowFromPanel('fast')"
              >
                快 1秒
              </button>
              <button
                type="button"
                class="viewer-slideshow-option"
                aria-label="慢速幻灯片，每张 2 秒"
                @click.stop="startSlideshowFromPanel('slow')"
              >
                慢 2秒
              </button>
            </template>
          </div>
        </div>
      </template>
    </PhotoViewer>
  </PageShell>
</template>

<style scoped>
.browse-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.browse-modes {
  display: inline-flex;
  gap: 4px;
  padding: 4px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--bg-elevated);
}

.browse-mode {
  min-height: 36px;
  padding: 0 16px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: var(--text-dim);
  font: inherit;
  cursor: pointer;
}

.browse-mode.active {
  background: rgba(76, 141, 255, 0.18);
  color: var(--accent);
}

.browse-queue {
  margin-top: 16px;
}

.browse-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(184px, 1fr));
  gap: 14px;
}

.browse-card {
  position: relative;
  min-width: 0;
}

.browse-card-open {
  display: flex;
  width: 100%;
  flex-direction: column;
  padding: 0;
  overflow: hidden;
  border: 1px solid var(--border);
  border-radius: 11px;
  background: var(--bg-elevated);
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.browse-card.active .browse-card-open {
  border-color: var(--accent);
  box-shadow: 0 0 0 1px var(--accent);
}

.browse-card-open:disabled {
  cursor: progress;
  opacity: 0.6;
}

.browse-cover {
  display: block;
  width: 100%;
  aspect-ratio: 4 / 3;
  overflow: hidden;
  background: #0f1115;
}

.browse-cover :deep(.thumb-img),
.browse-cover :deep(.thumb-placeholder) {
  width: 100%;
  height: 100%;
  aspect-ratio: auto;
  object-fit: cover;
}

.browse-cover-empty {
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  color: var(--text-dim);
  font-size: 12px;
}

.browse-card-body {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 4px;
  padding: 9px 42px 11px 11px;
}

.browse-card-body strong {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.browse-card-meta {
  color: var(--text-dim);
  font-size: 12px;
}

.browse-queue-footer {
  display: flex;
  justify-content: center;
  margin-top: 14px;
}

.browse-list-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.browse-load-sentinel {
  width: 100%;
  height: 1px;
}

.browse-refresh-bottom {
  display: none;
}

.viewer-slideshow-controls {
  position: fixed;
  right: max(12px, env(safe-area-inset-right));
  bottom: max(12px, env(safe-area-inset-bottom));
  z-index: 100005;
  display: flex;
  flex-direction: column-reverse;
  align-items: flex-end;
  gap: 8px;
}

.viewer-slideshow-toggle {
  display: grid;
  width: 44px;
  height: 44px;
  place-items: center;
  padding: 0;
  border: 1px solid rgba(255, 255, 255, 0.22);
  border-radius: 50%;
  background: rgba(20, 22, 26, 0.66);
  color: rgba(255, 255, 255, 0.9);
  font: inherit;
  font-size: 17px;
  line-height: 1;
  cursor: pointer;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.35);
  backdrop-filter: blur(10px);
}

.viewer-slideshow-toggle.active,
.viewer-slideshow-toggle:hover {
  border-color: rgba(255, 255, 255, 0.38);
  background: rgba(20, 22, 26, 0.9);
}

.viewer-slideshow-controls.playing .viewer-slideshow-toggle {
  border-color: rgba(76, 141, 255, 0.75);
  color: #fff;
}

.viewer-slideshow-panel {
  display: flex;
  min-width: 128px;
  flex-direction: column;
  gap: 2px;
  padding: 5px;
  border: 1px solid var(--border);
  border-radius: 12px;
  background: rgba(20, 22, 26, 0.94);
  box-shadow: 0 14px 32px rgba(0, 0, 0, 0.45);
  backdrop-filter: blur(10px);
}

.viewer-slideshow-option {
  width: 100%;
  min-height: 44px;
  padding: 0 12px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: rgba(255, 255, 255, 0.82);
  font: inherit;
  font-size: 13px;
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
}

.viewer-slideshow-option:hover {
  background: rgba(255, 255, 255, 0.08);
}

.viewer-slideshow-option.active {
  background: rgba(76, 141, 255, 0.28);
  color: #fff;
}

.viewer-slideshow-stop {
  color: #ff9b9b;
}

@media (max-width: 767px) {
  .browse-top {
    align-items: stretch;
    flex-direction: column;
  }

  .browse-modes {
    display: grid;
    grid-template-columns: repeat(2, 1fr);
  }

  .browse-mode {
    padding: 0 8px;
  }

  .browse-refresh-top {
    display: none;
  }

  .browse-refresh-bottom {
    display: block;
    width: 100%;
    min-height: 44px;
    margin-top: 16px;
    margin-bottom: env(safe-area-inset-bottom);
  }

  .browse-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 10px;
  }

}
</style>
