<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import brandLogoUrl from '../../logo.png'
import { tagsApi } from '@/api/tags'
import type { Tag } from '@/api/types'
import { ensureHealth, health, healthError, hiddenMode } from '@/state/session'
import { sortTagsByRecent } from '@/utils/tagRecency'

const route = useRoute()
const router = useRouter()
const navOpen = ref(false)

const baseNav = [
  { to: '/browse', label: '浏览' },
  { to: '/', label: '图库' },
  { to: '/timeline', label: '时间线' },
  { to: '/similar', label: '相似图片' },
  { to: '/albums', label: '相册' },
  { to: '/tags', label: '标签' },
  { to: '/import', label: '导入' },
  { to: '/trash', label: '回收站' },
  { to: '/settings', label: '设置' },
]

// 隐藏图片入口位于「导入」与「回收站」之间，且只在 vault 启动模式下出现。
const nav = computed(() => {
  const items = [...baseNav]
  if (!hiddenMode.value) return items
  const trashIndex = items.findIndex((item) => item.to === '/trash')
  items.splice(trashIndex < 0 ? items.length : trashIndex, 0, {
    to: '/hidden',
    label: '隐藏图片',
  })
  return items
})

const tags = ref<Tag[]>([])
const sidebarTags = computed(() => sortTagsByRecent(tags.value).slice(0, 15))

async function loadTags(): Promise<void> {
  try {
    tags.value = (await tagsApi.list()).items
  } catch {
    // 标签加载失败不影响主导航
  }
}

watch(
  () => route.fullPath,
  () => {
    navOpen.value = false
    void loadTags()
  },
)

watch(navOpen, (open) => {
  document.body.classList.toggle('nav-open', open)
})

onMounted(async () => {
  // 手机首次打开默认进入浏览优先页；带筛选参数的链接保持原目标。
  if (
    window.matchMedia('(max-width: 767px)').matches &&
    route.path === '/' &&
    !route.hash &&
    Object.keys(route.query).length === 0
  ) {
    void router.replace({ name: 'browse' })
  }
  void loadTags()
  await ensureHealth()
})

function closeNav(): void {
  navOpen.value = false
}
</script>

<template>
  <div class="app-shell">
    <header class="mobile-topbar">
      <button
        class="mobile-menu-btn"
        type="button"
        aria-label="打开导航"
        :aria-expanded="navOpen"
        aria-controls="main-sidebar"
        @click="navOpen = true"
      >
        ☰
      </button>
      <RouterLink to="/browse" class="mobile-brand" @click="closeNav">
        <img class="brand-mark" :src="brandLogoUrl" alt="" aria-hidden="true" />
        <strong>iPhoto</strong>
      </RouterLink>
      <span class="mobile-brand-spacer" aria-hidden="true" />
    </header>
    <div v-if="navOpen" class="sidebar-scrim" aria-hidden="true" @click="closeNav" />
    <aside id="main-sidebar" class="sidebar" :class="{ open: navOpen }">
      <div class="sidebar-mobile-head">
        <span>导航</span>
        <button class="btn btn-sm" type="button" @click="closeNav">关闭</button>
      </div>
      <div class="brand">
        <img class="brand-mark" :src="brandLogoUrl" alt="" aria-hidden="true" />
        <div>
          <strong>iPhoto</strong>
          <small>本地图片库</small>
        </div>
      </div>

      <nav class="nav">
        <RouterLink
          v-for="item in nav"
          :key="item.to"
          :to="item.to"
          class="nav-link"
          @click="closeNav"
        >
          {{ item.label }}
        </RouterLink>
      </nav>

      <div v-if="tags.length" class="sidebar-tags">
        <p class="sidebar-title">标签</p>
        <RouterLink
          v-for="tag in sidebarTags"
          :key="tag.id"
          :to="{ path: '/', query: { tag: tag.name } }"
          class="tag-link"
          @click="closeNav"
        >
          <span class="tag-name">{{ tag.name }}</span>
          <span class="tag-badge">{{ tag.count }}</span>
        </RouterLink>
      </div>

      <footer class="sidebar-footer">
        <span v-if="health" class="dot ok" />
        <span v-else-if="healthError" class="dot bad" />
        <span v-else class="dot idle" />
        <span class="status-text">
          {{ health ? `后端 v${health.version}` : healthError ? '后端未连接' : '连接中…' }}
        </span>
      </footer>
    </aside>

    <main class="main">
      <RouterView />
    </main>
  </div>
</template>
