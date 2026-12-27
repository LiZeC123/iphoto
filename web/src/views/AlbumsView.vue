<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'

import { albumsApi } from '@/api/albums'
import { errorMessage } from '@/api/settings'
import type { Album } from '@/api/types'
import AlbumCardActions from '@/components/AlbumCardActions.vue'
import AlbumRenameDialog from '@/components/AlbumRenameDialog.vue'
import AssetThumb from '@/components/AssetThumb.vue'
import PageShell from '@/components/PageShell.vue'
import TagSelector from '@/components/TagSelector.vue'
import { useCompactLayout } from '@/composables/useCompactLayout'
import {
  saveAlbumListForDetail,
  takeAlbumListRestore,
  type AlbumListSnapshot,
} from '@/state/albumList'
import { albumNameError, normalizeAlbumName } from '@/utils/albumName'
import { buildRule } from '@/utils/smartRule'

const router = useRouter()

const albums = ref<Album[]>([])
const q = ref('')
const type = ref('')
const total = ref(0)
const nextCursor = ref('')
const hasMore = ref(false)
const loading = ref(false)
const loadingMore = ref(false)
const loadMoreFailed = ref(false)
const loadMoreError = ref('')
const loadMoreSentinel = ref<HTMLElement | null>(null)
const creating = ref(false)
const error = ref('')
const notice = ref('')
const compact = useCompactLayout()
const createOpen = ref(false)
const menuAlbumId = ref<number | null>(null)
const favoriteBusyId = ref<number | null>(null)
const deleteBusyId = ref<number | null>(null)
const renameTarget = ref<Album | null>(null)
let viewActive = true
let loadGeneration = 0
let sentinelObserver: IntersectionObserver | undefined

const PAGE_SIZE = 40

const form = ref({
  name: '',
  type: 'manual' as 'manual' | 'smart',
  description: '',
  tags: [] as string[],
  from: '',
  to: '',
})

async function load(): Promise<void> {
  await loadPage(true)
}

async function loadPage(reset: boolean): Promise<void> {
  if (
    !reset &&
    (loading.value || loadingMore.value || !hasMore.value || loadMoreFailed.value)
  ) {
    return
  }
  const generation = ++loadGeneration
  if (reset) {
    loading.value = true
    loadingMore.value = false
    loadMoreFailed.value = false
    loadMoreError.value = ''
    error.value = ''
    nextCursor.value = ''
    hasMore.value = false
  } else {
    loadingMore.value = true
  }
  try {
    const page = await albumsApi.page(
      q.value,
      type.value,
      reset ? '' : nextCursor.value,
      PAGE_SIZE,
    )
    if (generation !== loadGeneration) return
    if (reset) albums.value = []
    const known = new Set(albums.value.map((album) => album.id))
    albums.value = [...albums.value, ...page.items.filter((album) => !known.has(album.id))]
    total.value = page.total
    nextCursor.value = page.next_cursor ?? ''
    hasMore.value = Boolean(nextCursor.value)
    loadMoreFailed.value = false
  } catch (err) {
    if (generation !== loadGeneration) return
    if (reset) error.value = errorMessage(err)
    else {
      loadMoreFailed.value = true
      loadMoreError.value = errorMessage(err)
    }
  } finally {
    if (generation === loadGeneration) {
      loading.value = false
      loadingMore.value = false
    }
  }
}

function loadMore(): void {
  if (loading.value || loadingMore.value || !hasMore.value || loadMoreFailed.value) return
  void loadPage(false)
}

function retryLoadMore(): void {
  if (loading.value || loadingMore.value || !hasMore.value) return
  loadMoreFailed.value = false
  void loadPage(false)
}

function disconnectSentinelObserver(): void {
  sentinelObserver?.disconnect()
  sentinelObserver = undefined
}

function observeSentinel(): void {
  disconnectSentinelObserver()
  const el = loadMoreSentinel.value
  if (
    !el ||
    !hasMore.value ||
    loading.value ||
    loadingMore.value ||
    loadMoreFailed.value ||
    typeof IntersectionObserver === 'undefined'
  ) {
    return
  }
  sentinelObserver = new IntersectionObserver(
    (entries) => {
      if (entries.some((entry) => entry.isIntersecting)) loadMore()
    },
    { rootMargin: '400px 0px' },
  )
  sentinelObserver.observe(el)
}

async function create(): Promise<void> {
  error.value = ''
  notice.value = ''
  const nameIssue = albumNameError(form.value.name)
  if (nameIssue) {
    error.value = nameIssue
    return
  }
  let rule: unknown
  if (form.value.type === 'smart') {
    const built = buildRule(form.value.tags[0] ?? '', form.value.from, form.value.to)
    if (!built) {
      error.value = '智能相册至少需要一个标签或时间范围条件'
      return
    }
    rule = built
  }
  creating.value = true
  try {
    const album = await albumsApi.create({
      name: normalizeAlbumName(form.value.name),
      type: form.value.type,
      description: form.value.description.trim() || undefined,
      rule_json: rule,
    })
    notice.value = `已创建${album.type === 'smart' ? '智能' : ''}相册「${album.name}」`
    form.value = { name: '', type: 'manual', description: '', tags: [], from: '', to: '' }
    await load()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    creating.value = false
  }
}

function open(album: Album): void {
  menuAlbumId.value = null
  const main = document.querySelector<HTMLElement>('.main')
  saveAlbumListForDetail({
    q: q.value,
    type: type.value,
    albums: albums.value,
    total: total.value,
    nextCursor: nextCursor.value,
    hasMore: hasMore.value,
    mainScrollTop: main?.scrollTop ?? 0,
    windowScrollY: window.scrollY,
  })
  void router.push(`/albums/${album.id}`)
}

function replaceAlbum(updated: Album): void {
  const index = albums.value.findIndex((album) => album.id === updated.id)
  if (index < 0) return
  albums.value[index] = updated
  albums.value = [...albums.value]
}

function openRename(album: Album): void {
  menuAlbumId.value = null
  renameTarget.value = album
}

function onRenamed(updated: Album): void {
  // 只就地替换这一张卡片，不重拉列表，保留已加载的页、筛选和滚动位置。
  replaceAlbum(updated)
  renameTarget.value = null
  notice.value = `已重命名为「${updated.name}」`
  error.value = ''
}

async function toggleFavorite(album: Album): Promise<void> {
  if (favoriteBusyId.value !== null || deleteBusyId.value !== null) return
  menuAlbumId.value = null
  favoriteBusyId.value = album.id
  error.value = ''
  notice.value = ''
  try {
    const updated = await albumsApi.favorite(album.id, !album.favorite)
    replaceAlbum(updated)
    notice.value = updated.favorite ? '已收藏该相册' : '已取消收藏'
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    if (favoriteBusyId.value === album.id) favoriteBusyId.value = null
  }
}

async function deleteAlbum(album: Album): Promise<void> {
  if (deleteBusyId.value !== null || favoriteBusyId.value !== null) return
  menuAlbumId.value = null
  deleteBusyId.value = album.id
  error.value = ''
  notice.value = ''
  try {
    if (!window.confirm(`删除相册「${album.name}」？图片不会被删除。`)) return
    await albumsApi.remove(album.id)
    albums.value = albums.value.filter((item) => item.id !== album.id)
    total.value = Math.max(0, total.value - 1)
    notice.value = '已删除相册'
    if (hasMore.value) void loadPage(false)
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    if (deleteBusyId.value === album.id) deleteBusyId.value = null
  }
}

function closeAlbumMenu(): void {
  menuAlbumId.value = null
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') closeAlbumMenu()
}

function nextFrame(): Promise<void> {
  return new Promise((resolve) => requestAnimationFrame(() => resolve()))
}

async function restoreScroll(snapshot: AlbumListSnapshot): Promise<void> {
  await nextTick()
  await nextFrame()
  if (!viewActive) return
  const main = document.querySelector<HTMLElement>('.main')
  if (main) main.scrollTop = snapshot.mainScrollTop
  window.scrollTo({ left: window.scrollX, top: snapshot.windowScrollY, behavior: 'auto' })
  // 浏览器可能在本帧尚未完成原生历史滚动恢复；再校正一帧，保证落在原位置。
  await nextFrame()
  if (!viewActive) return
  const settledMain = document.querySelector<HTMLElement>('.main')
  if (settledMain) settledMain.scrollTop = snapshot.mainScrollTop
  window.scrollTo({ left: window.scrollX, top: snapshot.windowScrollY, behavior: 'auto' })
}

async function initialize(): Promise<void> {
  const snapshot = takeAlbumListRestore()
  if (!snapshot) {
    await load()
    return
  }
  q.value = snapshot.q
  type.value = snapshot.type
  albums.value = snapshot.albums
  total.value = snapshot.total
  nextCursor.value = snapshot.nextCursor
  hasMore.value = snapshot.hasMore
  loading.value = false
  error.value = ''
  notice.value = ''
  await restoreScroll(snapshot)
}

onMounted(() => {
  viewActive = true
  document.addEventListener('click', closeAlbumMenu)
  document.addEventListener('keydown', onKeydown)
  void initialize()
})

onBeforeUnmount(() => {
  viewActive = false
  disconnectSentinelObserver()
  document.removeEventListener('click', closeAlbumMenu)
  document.removeEventListener('keydown', onKeydown)
})

watch(
  [loadMoreSentinel, hasMore, loading, loadingMore, loadMoreFailed],
  observeSentinel,
  { flush: 'post' },
)
</script>

<template>
  <PageShell title="相册" :subtitle="`共 ${total} 个相册`">
    <div class="mobile-panel-toggle">
      <button class="btn" type="button" :aria-expanded="createOpen" @click="createOpen = !createOpen">
        {{ createOpen ? '收起新建相册' : '新建相册' }}
      </button>
    </div>
    <section v-show="!compact || createOpen" class="panel">
      <div class="panel-head"><h2>新建相册</h2></div>
      <div class="create-grid">
        <label class="field">
          <span>名称</span>
          <input v-model="form.name" class="input" placeholder="相册名" />
        </label>
        <label class="field">
          <span>类型</span>
          <select v-model="form.type" class="select">
            <option value="manual">普通相册</option>
            <option value="smart">智能相册</option>
          </select>
        </label>
        <label class="field grow-field">
          <span>描述</span>
          <input v-model="form.description" class="input" placeholder="可选" />
        </label>
        <template v-if="form.type === 'smart'">
          <label class="field tag-field">
            <span>标签条件</span>
            <TagSelector v-model="form.tags" single placeholder="选择或输入标签" />
          </label>
          <label class="field">
            <span>从</span>
            <input v-model="form.from" class="input" type="month" />
          </label>
          <label class="field">
            <span>到</span>
            <input v-model="form.to" class="input" type="month" />
          </label>
        </template>
        <button class="btn btn-primary create-btn" :disabled="creating" @click="create">
          {{ creating ? '创建中…' : '创建' }}
        </button>
      </div>
      <p class="hint dim">
        普通相册手动加图；智能相册按「标签 + 时间范围」规则动态查询，成员随图库变化。
      </p>
    </section>

    <div class="toolbar filter-bar">
      <input
        v-model="q"
        class="input grow"
        type="search"
        placeholder="搜索相册名或描述"
        @keyup.enter="load"
      />
      <select v-model="type" class="select" @change="load">
        <option value="">全部类型</option>
        <option value="manual">普通</option>
        <option value="smart">智能</option>
      </select>
      <button class="btn" :disabled="loading" @click="load">刷新</button>
    </div>

    <p v-if="error" class="banner error">{{ error }}</p>
    <p v-if="notice" class="banner">{{ notice }}</p>

    <div v-if="albums.length" class="album-grid">
      <article
        v-for="album in albums"
        :key="album.id"
        class="album-card"
      >
        <button
          type="button"
          class="album-card-open"
          :disabled="deleteBusyId === album.id"
          :aria-label="`打开相册 ${album.name}`"
          @click="open(album)"
        >
          <span class="album-cover">
            <AssetThumb v-if="album.cover_hash" :hash="album.cover_hash" :alt="album.name" />
            <span v-else class="album-cover-empty">
              {{ album.type === 'smart' ? '智能' : '空相册' }}
            </span>
            <span class="album-type">{{ album.type === 'smart' ? '智能' : '普通' }}</span>
          </span>
          <span class="album-info">
            <strong>{{ album.name }}</strong>
            <span class="dim">{{ album.count }} 张</span>
            <span v-if="album.description" class="album-desc dim">{{ album.description }}</span>
          </span>
        </button>
        <AlbumCardActions
          :album="album"
          :favorite-busy="favoriteBusyId === album.id"
          :delete-busy="deleteBusyId === album.id"
          :menu-open="menuAlbumId === album.id"
          @favorite="toggleFavorite(album)"
          @toggle-menu="menuAlbumId = menuAlbumId === album.id ? null : album.id"
          @rename="openRename(album)"
          @delete="deleteAlbum(album)"
        />
      </article>
    </div>

    <div v-else-if="loading" class="empty">
      <div>加载中…</div>
    </div>
    <div v-else class="empty">
      <strong>还没有相册</strong>
      <p>在上面创建一个普通相册或智能相册。</p>
    </div>

    <div v-if="albums.length" class="album-page-footer">
      <span v-if="loadingMore" class="dim">正在加载更多…</span>
      <span v-else-if="!hasMore" class="dim">已经到底了</span>
    </div>
    <p v-if="loadMoreFailed" class="banner error album-more-error">
      {{ loadMoreError }}
      <button class="btn" type="button" @click="retryLoadMore">重试</button>
    </p>
    <div
      v-if="hasMore"
      ref="loadMoreSentinel"
      class="album-load-sentinel"
      aria-hidden="true"
    />

    <AlbumRenameDialog
      v-if="renameTarget"
      :album="renameTarget"
      @close="renameTarget = null"
      @renamed="onRenamed"
    />
  </PageShell>
</template>

<style scoped>
.create-grid {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 10px;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 140px;
  color: var(--text-dim);
  font-size: 12px;
}

.grow-field {
  flex: 1;
  min-width: 200px;
}

.create-btn {
  margin-left: auto;
}

.tag-field {
  min-width: 220px;
}

.album-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 14px;
}

.album-card {
  position: relative;
  min-width: 0;
}

.album-card-open {
  display: flex;
  width: 100%;
  flex-direction: column;
  overflow: hidden;
  padding: 0;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--bg-elevated);
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.album-card:hover .album-card-open {
  border-color: #3a4450;
}

.album-card-open:disabled {
  cursor: progress;
  opacity: 0.6;
}

.album-cover {
  position: relative;
  display: block;
  overflow: hidden;
  aspect-ratio: 16 / 10;
  background: #0f1115;
}

.album-cover :deep(.thumb-img),
.album-cover :deep(.thumb-placeholder) {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  aspect-ratio: auto;
  object-fit: cover;
}

.album-cover-empty {
  display: grid;
  place-items: center;
  height: 100%;
  position: absolute;
  inset: 0;
  color: var(--text-dim);
  font-size: 12px;
}

.album-type {
  position: absolute;
  top: 8px;
  /* 给卡片右上角的操作菜单按钮留出位置。 */
  right: 52px;
  padding: 2px 8px;
  border-radius: 999px;
  background: rgba(20, 22, 26, 0.75);
  color: var(--accent);
  font-size: 11px;
}

.album-info {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 10px 12px 12px;
  font-size: 12px;
}

.album-info strong {
  color: var(--text);
  font-size: 14px;
  font-weight: 500;
}

.album-desc {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.album-page-footer {
  display: flex;
  justify-content: center;
  margin-top: 14px;
}

.album-more-error {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
}

.album-load-sentinel {
  width: 100%;
  height: 1px;
}

:deep(.thumb-img),
:deep(.thumb-placeholder) {
  height: 100%;
  aspect-ratio: auto;
}
</style>
