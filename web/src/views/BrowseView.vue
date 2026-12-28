<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'

import { albumsApi } from '@/api/albums'
import { browseApi, type BrowseMode } from '@/api/browse'
import { errorMessage, settingsApi } from '@/api/settings'
import type { Album, Asset } from '@/api/types'
import AlbumCardActions from '@/components/AlbumCardActions.vue'
import AssetGrid from '@/components/AssetGrid.vue'
import AssetThumb from '@/components/AssetThumb.vue'
import PageShell from '@/components/PageShell.vue'
import PhotoViewer from '@/components/PhotoViewer.vue'
import { useViewerHistoryLayer } from '@/composables/useViewerHistoryLayer'
import {
  saveBrowseViewForDetail,
  takeBrowseViewRestore,
  type BrowseTab,
} from '@/state/browseView'
import { isVideoAsset } from '@/utils/media'
import {
  DEFAULT_SLIDESHOW_DELAYS,
  readSlideshowDelays,
  type SlideshowDelays,
} from '@/utils/slideshowSettings'

type SlideSpeed = 'fast' | 'slow'
type ViewerHandle = { nextSlide: () => boolean; prevSlide: () => boolean }
type ViewerContext = 'album' | 'discover'

const MODES: { value: BrowseMode; label: string }[] = [
  { value: 'favorites', label: '我的收藏' },
  { value: 'recommended', label: '猜你喜欢' },
  { value: 'random', label: '随便看看' },
  { value: 'recent', label: '最新相册' },
]
const TABS: { value: BrowseTab; label: string }[] = [
  ...MODES,
  { value: 'discover', label: '发现图片' },
  { value: 'search', label: '搜索相册' },
]

const router = useRouter()
const activeTab = ref<BrowseTab>('recommended')
const mode = ref<BrowseMode>('recommended')
const queue = ref<Album[]>([])
const cursor = ref('')
const hasMore = ref(false)
const listTotal = ref(0)
const listLoading = ref(false)
const listError = ref('')
const listLoadFailed = ref(false)
const searchInput = ref('')
const searchQuery = ref('')
const discoverAssets = ref<Asset[]>([])
const discoverLoading = ref(false)
const discoverError = ref('')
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
const viewerContext = ref<ViewerContext>('album')
const slideshow = ref<SlideSpeed | null>(null)
const slideshowDelays = ref<SlideshowDelays>({ ...DEFAULT_SLIDESHOW_DELAYS })
const slideshowPanelOpen = ref(false)
const slideshowPanel = ref<HTMLElement | null>(null)
const slideshowPointerInside = ref(false)
const favoriteBusyId = ref<number | null>(null)
const deleteBusyId = ref<number | null>(null)

let listGeneration = 0
let viewerGeneration = 0
let discoverGeneration = 0
let slideTimer: ReturnType<typeof setTimeout> | undefined
let slideshowPanelTimer: ReturnType<typeof setTimeout> | undefined
let sentinelObserver: IntersectionObserver | undefined
let activeLoad: Promise<void> | null = null
let viewActive = true
const SLIDESHOW_PANEL_IDLE_MS = 3000

const currentAlbum = computed<Album | null>(() =>
  selectedIndex.value >= 0 ? (queue.value[selectedIndex.value] ?? null) : null,
)
const currentAsset = computed<Asset | null>(() => assets.value[viewerIndex.value] ?? null)
const hasPlayableImages = computed(() => assets.value.some((asset) => !isVideoAsset(asset)))
const isSearchTab = computed(() => activeTab.value === 'search')
const isDiscoverTab = computed(() => activeTab.value === 'discover')
const isInfiniteMode = computed(
  () =>
    activeTab.value === 'favorites' ||
    activeTab.value === 'recent' ||
    activeTab.value === 'search',
)
const canRefreshBatch = computed(
  () =>
    activeTab.value === 'recommended' ||
    activeTab.value === 'random' ||
    activeTab.value === 'discover',
)
const refreshBusy = computed(() =>
  isDiscoverTab.value ? discoverLoading.value : listLoading.value,
)
const emptyText = computed(() => {
  if (activeTab.value === 'search') return '没有匹配的相册'
  return activeTab.value === 'favorites' ? '还没有收藏的相册' : '还没有相册'
})
const showSearchEmpty = computed(() => isSearchTab.value && searchQuery.value === '')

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
  if (isSearchTab.value && !searchQuery.value) return Promise.resolve()
  if (listLoading.value && activeLoad) return activeLoad
  const generation = ++listGeneration
  listLoading.value = true
  listError.value = ''
  listLoadFailed.value = false
  const task = (async () => {
    try {
      const page = isSearchTab.value
        ? await albumsApi.page(searchQuery.value, '', reset ? '' : cursor.value, 40)
        : await browseApi.list(mode.value, reset ? '' : cursor.value)
      if (generation !== listGeneration) return
      if (reset) queue.value = []
      appendUnique(page.items)
      cursor.value = page.next_cursor ?? ''
      hasMore.value = Boolean(page.next_cursor)
      listTotal.value = page.total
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

async function loadDiscover(): Promise<void> {
  const generation = ++discoverGeneration
  discoverLoading.value = true
  discoverError.value = ''
  try {
    const page = await browseApi.images(40)
    if (generation !== discoverGeneration) return
    discoverAssets.value = page.items
  } catch (err) {
    if (generation !== discoverGeneration) return
    discoverError.value = errorMessage(err)
  } finally {
    if (generation === discoverGeneration) discoverLoading.value = false
  }
}

async function loadSlideshowSettings(): Promise<void> {
  try {
    slideshowDelays.value = readSlideshowDelays(await settingsApi.all())
  } catch {
    // 设置读取失败不能影响浏览；使用默认速度。
    slideshowDelays.value = { ...DEFAULT_SLIDESHOW_DELAYS }
  }
}

function resetAlbumList(): void {
  listGeneration++
  listLoading.value = false
  activeLoad = null
  listLoadFailed.value = false
  listError.value = ''
  queue.value = []
  cursor.value = ''
  hasMore.value = false
  listTotal.value = 0
  selectedIndex.value = -1
  assets.value = []
  menuAlbumId.value = null
}

async function switchTab(next: BrowseTab): Promise<void> {
  if (next === activeTab.value || deleteBusyId.value !== null) return
  dismissViewer()
  resetAlbumList()
  searchInput.value = ''
  searchQuery.value = ''
  discoverGeneration++
  discoverAssets.value = []
  discoverLoading.value = false
  discoverError.value = ''
  activeTab.value = next
  if (next === 'discover') {
    await loadDiscover()
    return
  }
  if (next === 'search') return
  mode.value = next
  await loadPage(true)
}

function submitSearch(): void {
  const query = searchInput.value.trim()
  searchInput.value = query
  dismissViewer()
  resetAlbumList()
  searchQuery.value = query
  if (!query) return
  scrollBrowseToTop()
  void loadPage(true)
}

function clearSearch(): void {
  searchInput.value = ''
  if (!searchQuery.value) return
  dismissViewer()
  resetAlbumList()
  searchQuery.value = ''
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
  viewerContext.value = 'album'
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

/** 发现图片没有相册上下文：直接使用当前的 40 张作为查看器和幻灯片列表。 */
function openDiscoverImage(index: number): void {
  const item = discoverAssets.value[index]
  if (!item) return
  viewerGeneration++
  clearSlideTimer()
  closeSlideshowPanel()
  stopSlideshow()
  menuAlbumId.value = null
  actionError.value = ''
  notice.value = ''
  selectedIndex.value = -1
  viewerContext.value = 'discover'
  assets.value = [...discoverAssets.value]
  viewerIndex.value = index
  viewerLoadedIndex.value = -1
  viewerOpen.value = true
  viewerHistory.open()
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

function retryList(): void {
  if (listLoading.value) return
  listLoadFailed.value = false
  listError.value = ''
  void loadPage(queue.value.length === 0)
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
  if (activeTab.value === 'discover') {
    await loadDiscover()
    return
  }
  if (activeTab.value !== 'recommended' && activeTab.value !== 'random') return
  resetAlbumList()
  await loadPage(true)
}

async function toggleFavorite(album: Album): Promise<void> {
  if (favoriteBusyId.value !== null || deleteBusyId.value !== null) return
  menuAlbumId.value = null
  favoriteBusyId.value = album.id
  actionError.value = ''
  try {
    const updated = await albumsApi.favorite(album.id, !album.favorite)
    if (activeTab.value === 'favorites' && !updated.favorite) {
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

function viewAlbumDetail(album: Album): void {
  menuAlbumId.value = null
  if (viewerOpen.value) dismissViewer()
  const main = document.querySelector<HTMLElement>('.main')
  saveBrowseViewForDetail({
    activeTab: activeTab.value,
    mode: mode.value,
    queue: queue.value,
    cursor: cursor.value,
    hasMore: hasMore.value,
    listTotal: listTotal.value,
    searchInput: searchInput.value,
    searchQuery: searchQuery.value,
    discoverAssets: discoverAssets.value,
    selectedIndex: selectedIndex.value,
    mainScrollTop: main?.scrollTop ?? 0,
    windowScrollY: window.scrollY,
  })
  void router.push({ name: 'album-detail', params: { id: album.id } })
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
  slideTimer = setTimeout(
    () => void advanceSlideshow(),
    slideshow.value === 'fast' ? slideshowDelays.value.fastMs : slideshowDelays.value.slowMs,
  )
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
  if (viewerContext.value === 'discover') {
    stopSlideshow()
    return
  }
  await advanceToNextAlbum()
}

async function advanceToNextAlbum(): Promise<void> {
  if (!slideshow.value || viewerContext.value === 'discover') return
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

function nextFrame(): Promise<void> {
  return new Promise((resolve) => requestAnimationFrame(() => resolve()))
}

async function restoreScroll(snapshot: {
  mainScrollTop: number
  windowScrollY: number
}): Promise<void> {
  await nextTick()
  await nextFrame()
  if (!viewActive) return
  const main = document.querySelector<HTMLElement>('.main')
  if (main) main.scrollTop = snapshot.mainScrollTop
  window.scrollTo({ left: window.scrollX, top: snapshot.windowScrollY, behavior: 'auto' })
  await nextFrame()
  if (!viewActive) return
  const settledMain = document.querySelector<HTMLElement>('.main')
  if (settledMain) settledMain.scrollTop = snapshot.mainScrollTop
  window.scrollTo({ left: window.scrollX, top: snapshot.windowScrollY, behavior: 'auto' })
}

async function initialize(): Promise<void> {
  const snapshot = takeBrowseViewRestore()
  if (!snapshot) {
    await loadPage(true)
    return
  }
  activeTab.value = snapshot.activeTab
  mode.value = snapshot.mode
  queue.value = snapshot.queue
  cursor.value = snapshot.cursor
  hasMore.value = snapshot.hasMore
  listTotal.value = snapshot.listTotal
  searchInput.value = snapshot.searchInput
  searchQuery.value = snapshot.searchQuery
  discoverAssets.value = snapshot.discoverAssets
  selectedIndex.value = snapshot.selectedIndex
  listLoading.value = false
  listLoadFailed.value = false
  listError.value = ''
  discoverLoading.value = false
  discoverError.value = ''
  await restoreScroll(snapshot)
}

onMounted(() => {
  viewActive = true
  document.addEventListener('visibilitychange', onVisibilityChange)
  document.addEventListener('click', onDocumentClick)
  void loadSlideshowSettings()
  void initialize()
})

onBeforeUnmount(() => {
  viewActive = false
  document.removeEventListener('visibilitychange', onVisibilityChange)
  document.removeEventListener('click', onDocumentClick)
  clearSlideTimer()
  clearSlideshowPanelTimer()
  disconnectSentinelObserver()
  viewerGeneration++
  discoverGeneration++
  listGeneration++
  activeLoad = null
})
</script>

<template>
  <PageShell title="浏览">
    <div class="browse-top">
      <div class="browse-modes" role="tablist" aria-label="浏览方式">
        <button
          v-for="item in TABS"
          :key="item.value"
          class="browse-mode"
          :class="{ active: activeTab === item.value }"
          type="button"
          role="tab"
          :aria-selected="activeTab === item.value"
          @click="switchTab(item.value)"
        >
          {{ item.label }}
        </button>
      </div>
      <button
        v-if="canRefreshBatch"
        class="btn browse-refresh-top"
        type="button"
        :disabled="refreshBusy"
        @click="refreshBatch"
      >
        换一批
      </button>
    </div>

    <form
      v-if="isSearchTab"
      class="browse-search"
      role="search"
      @submit.prevent="submitSearch"
    >
      <input
        v-model="searchInput"
        class="input grow"
        type="search"
        aria-label="搜索相册"
        placeholder="搜索相册名或描述"
        spellcheck="false"
      />
      <button class="btn btn-primary" type="submit" :disabled="listLoading">搜索</button>
      <button
        v-if="searchInput || searchQuery"
        class="btn"
        type="button"
        @click="clearSearch"
      >
        清空
      </button>
    </form>
    <p
      v-if="isSearchTab && searchQuery && !listLoading && !listError"
      class="hint browse-search-total"
    >
      共 {{ listTotal }} 个匹配相册
    </p>

    <div v-if="!isDiscoverTab && listError" class="banner error browse-list-error">
      <span>{{ listError }}</span>
      <button
        v-if="listLoadFailed && !listLoading"
        class="btn btn-sm"
        type="button"
        @click="retryList"
      >
        重试
      </button>
    </div>
    <div v-if="isDiscoverTab && discoverError" class="banner error browse-list-error">
      <span>{{ discoverError }}</span>
      <button
        class="btn btn-sm"
        type="button"
        :disabled="discoverLoading"
        @click="loadDiscover"
      >
        重试
      </button>
    </div>
    <p v-if="actionError" class="banner error">{{ actionError }}</p>
    <p v-if="notice" class="banner">{{ notice }}</p>

    <section
      v-if="isDiscoverTab"
      class="browse-queue browse-discover"
      aria-label="发现图片"
    >
      <AssetGrid
        v-if="discoverAssets.length"
        :items="discoverAssets"
        @open="openDiscoverImage"
      />
      <div v-else-if="discoverLoading" class="empty">
        <div>加载中…</div>
      </div>
      <div v-else-if="!discoverError" class="empty">
        <div><strong>图库里还没有可发现的图片</strong></div>
      </div>
      <div v-if="discoverAssets.length && discoverLoading" class="browse-queue-footer">
        <span class="dim">加载中…</span>
      </div>
      <button
        v-if="canRefreshBatch"
        class="btn browse-refresh-bottom"
        type="button"
        :disabled="refreshBusy"
        @click="refreshBatch"
      >
        {{ refreshBusy ? '加载中…' : '换一批' }}
      </button>
    </section>

    <section
      v-else-if="isSearchTab && showSearchEmpty"
      class="empty browse-search-empty"
      aria-label="搜索相册"
    >
      <div><strong>输入关键词搜索相册</strong></div>
    </section>

    <section
      v-else
      class="browse-queue"
      :aria-label="isSearchTab ? '相册搜索结果' : '相册'"
    >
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
            show-detail
            @favorite="toggleFavorite(album)"
            @toggle-menu="menuAlbumId = menuAlbumId === album.id ? null : album.id"
            @view-detail="viewAlbumDetail(album)"
            @delete="deleteAlbum(album)"
          />
        </article>
      </div>

      <div v-else-if="listLoading" class="empty">
        <div>加载中…</div>
      </div>
      <div v-else-if="!listError" class="empty">
        <div><strong>{{ emptyText }}</strong></div>
      </div>

      <div v-if="isInfiniteMode" class="browse-queue-footer">
        <span v-if="listLoading" class="dim">加载中…</span>
        <span v-else-if="listLoadFailed && queue.length" class="dim">加载更多失败</span>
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
        :disabled="refreshBusy"
        @click="refreshBatch"
      >
        {{ refreshBusy ? '加载中…' : '换一批' }}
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
                aria-label="快速幻灯片"
                @click.stop="setSlideshowSpeedFromPanel('fast')"
              >
                快速
              </button>
              <button
                type="button"
                class="viewer-slideshow-option"
                :class="{ active: slideshow === 'slow' }"
                :aria-pressed="slideshow === 'slow'"
                aria-label="慢速幻灯片"
                @click.stop="setSlideshowSpeedFromPanel('slow')"
              >
                慢速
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
                aria-label="快速幻灯片"
                @click.stop="startSlideshowFromPanel('fast')"
              >
                快速
              </button>
              <button
                type="button"
                class="viewer-slideshow-option"
                aria-label="慢速幻灯片"
                @click.stop="startSlideshowFromPanel('slow')"
              >
                慢速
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
  flex-wrap: wrap;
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

.browse-search {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 14px;
}

.browse-search-total {
  margin: 8px 0 0;
}

.browse-search-empty {
  margin-top: 28px;
}

.browse-discover :deep(.asset-grid) {
  height: calc(100dvh - 260px);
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
