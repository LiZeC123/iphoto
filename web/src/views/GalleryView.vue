<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import { assetsApi } from '@/api/assets'
import { errorMessage } from '@/api/settings'
import type { Asset } from '@/api/types'
import AssetGrid from '@/components/AssetGrid.vue'
import AssetSelectionBar from '@/components/AssetSelectionBar.vue'
import PageShell from '@/components/PageShell.vue'
import PhotoViewer from '@/components/PhotoViewer.vue'
import { useAssetSelection } from '@/composables/useAssetSelection'
import { useCompactLayout } from '@/composables/useCompactLayout'
import { hiddenMode } from '@/state/session'

const PAGE_SIZE = 200

const route = useRoute()
const router = useRouter()

const q = ref('')
const sort = ref('taken_at_desc')
const fromMonth = ref('')
const toMonth = ref('')
const items = ref<Asset[]>([])
const total = ref(0)
const page = ref(1)
const loading = ref(false)
const error = ref('')
const notice = ref('')
const compact = useCompactLayout()
const filtersOpen = ref(false)

const viewerOpen = ref(false)
const viewerIndex = ref(0)

const {
  selectable,
  selected,
  enter: enterSelection,
  exit: exitSelection,
  onPick,
  selectAll,
  clear: clearSelection,
} = useAssetSelection(items)

const activeTag = computed(() => (typeof route.query.tag === 'string' ? route.query.tag : ''))
const untaggedOnly = computed(() => route.query.untagged === '1')
const loadedAll = computed(() => items.value.length >= total.value)
const subtitle = computed(() => {
  if (untaggedOnly.value) return `未标记标签 共 ${total.value} 个文件`
  if (activeTag.value) return `标签「${activeTag.value}」共 ${total.value} 个文件`
  return `共 ${total.value} 个文件`
})

async function load(reset: boolean): Promise<void> {
  if (loading.value) return
  if (fromMonth.value && toMonth.value && fromMonth.value > toMonth.value) {
    error.value = '起始年月不能晚于结束年月'
    return
  }
  loading.value = true
  error.value = ''
  try {
    const nextPage = reset ? 1 : page.value + 1
    const res = await assetsApi.list({
      q: q.value.trim(),
      tag: activeTag.value,
      untagged: untaggedOnly.value ? '1' : '',
      from: fromMonth.value,
      to: toMonth.value,
      sort: sort.value,
      page: nextPage,
      page_size: PAGE_SIZE,
    })
    items.value = reset ? res.items : [...items.value, ...res.items]
    total.value = res.total
    page.value = nextPage
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function search(): void {
  void load(true)
}

function clearFilters(): void {
  q.value = ''
  fromMonth.value = ''
  toMonth.value = ''
  if (activeTag.value || untaggedOnly.value) void router.push({ path: '/' })
  else void load(true)
}

function clearRouteFilter(): void {
  void router.push({ path: '/' })
}

function loadMore(): void {
  if (loading.value || loadedAll.value) return
  void load(false)
}

function openViewer(index: number): void {
  viewerIndex.value = index
  viewerOpen.value = true
}

function onUpdated(asset: Asset): void {
  const index = items.value.findIndex((item) => item.hash === asset.hash)
  if (index >= 0) items.value[index] = asset
}

function onDeleted(hash: string): void {
  items.value = items.value.filter((item) => item.hash !== hash)
  total.value = Math.max(0, total.value - 1)
}

function setNotice(message: string): void {
  notice.value = message
  error.value = ''
}

function setError(message: string): void {
  error.value = message
  notice.value = ''
}

// 移除的正好是当前筛选标签时，图片已不再匹配，退出选择并刷新列表。
function onTagRemoved(name: string): void {
  if (activeTag.value !== name) return
  exitSelection()
  void load(true)
}

watch([activeTag, untaggedOnly], () => {
  void load(true)
})

onMounted(() => {
  void load(true)
})
</script>

<template>
  <PageShell title="图库" :subtitle="subtitle">
    <div class="gallery-page">
      <div class="mobile-panel-toggle">
        <button
          class="btn"
          type="button"
          :aria-expanded="filtersOpen"
          @click="filtersOpen = !filtersOpen"
        >
          {{ filtersOpen ? '收起筛选与选择' : '筛选、排序与选择' }}
        </button>
        <span class="dim">{{ total }} 个文件</span>
      </div>
      <div v-show="!compact || filtersOpen" class="toolbar filter-bar">
        <input
          v-model="q"
          class="input grow"
          type="search"
          placeholder="搜索文件名 / 描述 / 标签，支持 AND、OR、NOT 与括号"
          title="支持 AND / OR / NOT、- 取反、括号分组、引号短语，以及 name: / note: / tag: 字段前缀"
          @keyup.enter="search"
        />
        <label class="inline-field">
          <span>从</span>
          <input v-model="fromMonth" class="input" type="month" @change="search" />
        </label>
        <label class="inline-field">
          <span>到</span>
          <input v-model="toMonth" class="input" type="month" @change="search" />
        </label>
        <select v-model="sort" class="select" @change="search">
          <option value="taken_at_desc">拍摄时间（新→旧）</option>
          <option value="taken_at_asc">拍摄时间（旧→新）</option>
          <option value="added_at_desc">导入时间（新→旧）</option>
          <option value="name_asc">文件名</option>
        </select>
        <button class="btn" :disabled="loading" @click="clearFilters">清除</button>
        <button v-if="!selectable" class="btn btn-primary" @click="enterSelection">选择</button>
        <template v-else>
          <button class="btn" :disabled="loading" @click="selectAll">全选</button>
          <button class="btn" @click="exitSelection">退出选择</button>
        </template>
      </div>

      <p v-show="!compact || filtersOpen" class="hint dim search-hint">
        支持 <code>AND</code> / <code>OR</code> / <code>NOT</code>（或 <code>-</code>）与括号组合，可用
        <code>name:</code> / <code>note:</code> / <code>tag:</code>，例如
        <code>tag:旅行 AND NOT name:截图</code>。
      </p>

      <div v-if="activeTag || untaggedOnly" class="active-filter">
        <template v-if="untaggedOnly">
          当前筛选：<strong>未标记标签</strong>
        </template>
        <template v-else>
          当前标签筛选：<strong>{{ activeTag }}</strong>
        </template>
        <button class="btn btn-sm" @click="clearRouteFilter">清除</button>
      </div>

      <p v-if="error" class="banner error">{{ error }}</p>
      <p v-if="notice" class="banner">{{ notice }}</p>

      <AssetGrid
        :items="items"
        :selectable="selectable"
        :selected="selected"
        @open="openViewer"
        @pick="onPick"
        @load-more="loadMore"
      >
        <template #empty>
          <div class="empty">
            <strong>没有符合条件的文件</strong>
            <p>换个筛选条件，或先到「导入」页导入照片。</p>
            <RouterLink to="/import" class="btn btn-primary">去导入</RouterLink>
          </div>
        </template>
      </AssetGrid>

      <div class="load-more">
        <span v-if="loading" class="dim">加载中…</span>
        <span v-else-if="items.length && !loadedAll" class="dim">
          继续向下滚动自动加载（已显示 {{ items.length }}/{{ total }}）
        </span>
        <span v-else-if="items.length" class="dim">已加载全部 {{ total }} 张</span>
      </div>

      <AssetSelectionBar
        v-if="selectable"
        :selected="selected"
        mode="library"
        :hidden-mode="hiddenMode"
        @reload="load(true)"
        @exit="exitSelection"
        @clear="clearSelection"
        @tag-removed="onTagRemoved"
        @notice="setNotice"
        @error="setError"
      />

      <PhotoViewer
        :assets="items"
        :start-index="viewerIndex"
        :open="viewerOpen"
        @close="viewerOpen = false"
        @updated="onUpdated"
        @deleted="onDeleted"
        @changed="load(true)"
      />
    </div>
  </PageShell>
</template>

<style scoped>
/* 搜索语法提示与筛选条占用纵向空间，相应收缩虚拟滚动区域。 */
.gallery-page :deep(.asset-grid) {
  height: calc(100dvh - 300px);
}
</style>
