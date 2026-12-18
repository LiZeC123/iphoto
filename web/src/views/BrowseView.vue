<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

import { albumsApi } from '@/api/albums'
import { browseApi, type BrowseMode } from '@/api/browse'
import { errorMessage } from '@/api/settings'
import type { Album, Asset } from '@/api/types'
import AssetThumb from '@/components/AssetThumb.vue'
import PageShell from '@/components/PageShell.vue'
import PhotoViewer from '@/components/PhotoViewer.vue'
import { useViewerHistoryLayer } from '@/composables/useViewerHistoryLayer'
import { isVideoAsset } from '@/utils/media'

type SlideSpeed = 'fast' | 'slow'
type ViewerHandle = { nextSlide: () => boolean; prevSlide: () => boolean }

const MODES: { value: BrowseMode; label: string }[] = [
  { value: 'recommended', label: '推荐' },
  { value: 'random', label: '随机' },
  { value: 'recent', label: '最新相册' },
]

const mode = ref<BrowseMode>('recommended')
const queue = ref<Album[]>([])
const cursor = ref('')
const hasMore = ref(false)
const listLoading = ref(false)
const listError = ref('')
const actionError = ref('')
const notice = ref('')
const menuAlbumId = ref<number | null>(null)

const selectedIndex = ref(-1)
const openingAlbumId = ref<number | null>(null)
const assets = ref<Asset[]>([])
const viewerOpen = ref(false)
const viewerIndex = ref(0)
const viewerLoadedIndex = ref(-1)
const viewerRef = ref<ViewerHandle | null>(null)
const slideshow = ref<SlideSpeed | null>(null)
const favoriteBusyId = ref<number | null>(null)
const deleteBusyId = ref<number | null>(null)

let listGeneration = 0
let viewerGeneration = 0
let slideTimer: ReturnType<typeof setTimeout> | undefined

const currentAlbum = computed<Album | null>(() =>
  selectedIndex.value >= 0 ? (queue.value[selectedIndex.value] ?? null) : null,
)
const currentAsset = computed<Asset | null>(() => assets.value[viewerIndex.value] ?? null)
const hasPlayableImages = computed(() => assets.value.some((asset) => !isVideoAsset(asset)))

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

function closeViewerFromSystemBack(): void {
  viewerGeneration++
  openingAlbumId.value = null
  stopSlideshow()
  viewerOpen.value = false
  viewerLoadedIndex.value = -1
}

/** 主动关闭查看器：同时消费 open() 压入的同 URL 历史层。 */
function dismissViewer(): void {
  viewerGeneration++
  openingAlbumId.value = null
  stopSlideshow()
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

async function loadPage(reset: boolean): Promise<void> {
  if (listLoading.value) return
  const generation = ++listGeneration
  listLoading.value = true
  listError.value = ''
  try {
    const page = await browseApi.list(mode.value, reset ? '' : cursor.value)
    if (generation !== listGeneration) return
    if (reset) queue.value = []
    appendUnique(page.items)
    cursor.value = page.next_cursor ?? ''
    hasMore.value = Boolean(page.next_cursor)
  } catch (err) {
    if (generation === listGeneration) listError.value = errorMessage(err)
  } finally {
    if (generation === listGeneration) listLoading.value = false
  }
}

async function switchMode(next: BrowseMode): Promise<void> {
  if (next === mode.value || deleteBusyId.value !== null) return
  dismissViewer()
  mode.value = next
  listGeneration++
  listLoading.value = false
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
  if (deleteBusyId.value !== null || listLoading.value || !hasMore.value) return
  await loadPage(false)
}

async function refreshBatch(): Promise<void> {
  if (deleteBusyId.value !== null) return
  dismissViewer()
  listGeneration++
  listLoading.value = false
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
    replaceAlbumByID(album.id, updated)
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

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  document.addEventListener('click', closeAlbumMenu)
  void loadPage(true)
})

onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', onVisibilityChange)
  document.removeEventListener('click', closeAlbumMenu)
  clearSlideTimer()
  viewerGeneration++
  listGeneration++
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
        v-if="mode !== 'recent'"
        class="btn"
        type="button"
        :disabled="listLoading"
        @click="refreshBatch"
      >
        换一批
      </button>
    </div>

    <p v-if="listError" class="banner error">{{ listError }}</p>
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

          <button
            type="button"
            class="browse-heart"
            :class="{ on: album.favorite }"
            :disabled="favoriteBusyId === album.id || deleteBusyId !== null"
            :aria-label="album.favorite ? `取消收藏 ${album.name}` : `收藏 ${album.name}`"
            :aria-pressed="album.favorite"
            @click.stop="toggleFavorite(album)"
          >
            <span aria-hidden="true">{{ album.favorite ? '♥' : '♡' }}</span>
          </button>

          <button
            type="button"
            class="browse-card-menu-button"
            :disabled="deleteBusyId !== null"
            :aria-expanded="menuAlbumId === album.id"
            :aria-label="`${album.name} 的操作`"
            @click.stop="menuAlbumId = menuAlbumId === album.id ? null : album.id"
          >
            ⋯
          </button>
          <div v-if="menuAlbumId === album.id" class="browse-card-menu" role="menu" @click.stop>
            <button
              type="button"
              role="menuitem"
              :disabled="deleteBusyId !== null"
              @click.stop="deleteAlbum(album)"
            >
              删除相册
            </button>
          </div>
        </article>
      </div>

      <div v-else-if="listLoading" class="empty">
        <div>加载中…</div>
      </div>
      <div v-else class="empty">
        <div><strong>还没有相册</strong></div>
      </div>

      <div v-if="hasMore" class="browse-queue-footer">
        <button class="btn btn-sm" :disabled="listLoading" @click="loadMore">
          {{ listLoading ? '加载中…' : '加载更多' }}
        </button>
      </div>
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
    >
      <template #viewer-controls>
        <div
          v-if="hasPlayableImages"
          class="viewer-slideshow-controls"
          role="group"
          aria-label="幻灯片"
          @click.stop
          @pointerdown.stop
        >
          <template v-if="slideshow">
            <button
              type="button"
              class="viewer-control"
              :class="{ active: slideshow === 'fast' }"
              :aria-pressed="slideshow === 'fast'"
              aria-label="快速幻灯片，每张 1 秒"
              @click.stop="setSlideshowSpeed('fast')"
            >
              快 1秒
            </button>
            <button
              type="button"
              class="viewer-control"
              :class="{ active: slideshow === 'slow' }"
              :aria-pressed="slideshow === 'slow'"
              aria-label="慢速幻灯片，每张 2 秒"
              @click.stop="setSlideshowSpeed('slow')"
            >
              慢 2秒
            </button>
            <button
              type="button"
              class="viewer-control viewer-control-stop"
              aria-label="停止幻灯片"
              @click.stop="stopSlideshow"
            >
              停止
            </button>
          </template>
          <template v-else>
            <button
              type="button"
              class="viewer-control"
              aria-label="快速幻灯片，每张 1 秒"
              @click.stop="startSlideshow('fast')"
            >
              ▶ 快 1秒
            </button>
            <button
              type="button"
              class="viewer-control"
              aria-label="慢速幻灯片，每张 2 秒"
              @click.stop="startSlideshow('slow')"
            >
              ▶ 慢 2秒
            </button>
          </template>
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

.browse-heart,
.browse-card-menu-button {
  position: absolute;
  z-index: 2;
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: rgba(15, 17, 21, 0.72);
  color: rgba(255, 255, 255, 0.72);
  font-size: 23px;
  line-height: 1;
  cursor: pointer;
  backdrop-filter: blur(5px);
}

.browse-heart {
  top: 8px;
  left: 8px;
}

.browse-heart.on {
  color: #ff3d5f;
  text-shadow: 0 1px 5px rgba(0, 0, 0, 0.45);
}

.browse-card-menu-button {
  top: 8px;
  right: 8px;
  font-size: 21px;
}

.browse-heart:disabled,
.browse-card-menu-button:disabled {
  cursor: progress;
  opacity: 0.55;
}

.browse-card-menu {
  position: absolute;
  z-index: 4;
  top: 50px;
  right: 8px;
  min-width: 112px;
  padding: 5px;
  border: 1px solid var(--border);
  border-radius: 9px;
  background: var(--bg-elevated);
  box-shadow: 0 14px 32px rgba(0, 0, 0, 0.45);
}

.browse-card-menu button {
  width: 100%;
  min-height: 38px;
  padding: 0 11px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--bad);
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.browse-card-menu button:hover {
  background: rgba(224, 90, 90, 0.1);
}

.browse-queue-footer {
  display: flex;
  justify-content: center;
  margin-top: 14px;
}

.viewer-slideshow-controls {
  position: fixed;
  bottom: calc(18px + env(safe-area-inset-bottom));
  left: 50%;
  z-index: 100005;
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 5px;
  border: 1px solid rgba(255, 255, 255, 0.18);
  border-radius: 999px;
  background: rgba(20, 22, 26, 0.88);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.35);
  transform: translateX(-50%);
  backdrop-filter: blur(10px);
}

.viewer-control {
  min-height: 40px;
  padding: 0 14px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: rgba(255, 255, 255, 0.82);
  font: inherit;
  font-size: 13px;
  white-space: nowrap;
  cursor: pointer;
}

.viewer-control.active {
  background: rgba(76, 141, 255, 0.28);
  color: #fff;
}

.viewer-control-stop {
  color: #ff9b9b;
}

@media (max-width: 767px) {
  .browse-top {
    align-items: stretch;
    flex-direction: column;
  }

  .browse-modes {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
  }

  .browse-mode {
    padding: 0 8px;
  }

  .browse-top > .btn {
    align-self: flex-end;
  }

  .browse-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 10px;
  }

  .browse-heart,
  .browse-card-menu-button {
    width: 40px;
    height: 40px;
  }

  .viewer-control {
    min-height: 44px;
    padding: 0 13px;
  }
}
</style>
