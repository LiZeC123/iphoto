import { createRouter, createWebHistory } from 'vue-router'

import { handleAlbumRouteAfterEach } from '@/state/albumList'
import { handleBrowseRouteAfterEach } from '@/state/browseView'
import { ensureHealth } from '@/state/session'

// 页面级懒加载（docs/01-requirements.md 12.2）。
const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/browse', name: 'browse', component: () => import('@/views/BrowseView.vue') },
    { path: '/', name: 'gallery', component: () => import('@/views/GalleryView.vue') },
    { path: '/timeline', name: 'timeline', component: () => import('@/views/TimelineView.vue') },
    {
      // 仅 --profile=vault 可进入；普通模式手输 URL 也会被重定向回图库。
      path: '/hidden',
      name: 'hidden',
      component: () => import('@/views/HiddenView.vue'),
      beforeEnter: async () => ((await ensureHealth()) ? true : { path: '/' }),
    },
    { path: '/similar', name: 'similar', component: () => import('@/views/SimilarView.vue') },
    { path: '/albums', name: 'albums', component: () => import('@/views/AlbumsView.vue') },
    {
      path: '/albums/:id',
      name: 'album-detail',
      component: () => import('@/views/AlbumDetailView.vue'),
      props: true,
    },
    { path: '/tags', name: 'tags', component: () => import('@/views/TagsView.vue') },
    { path: '/import', name: 'import', component: () => import('@/views/ImportView.vue') },
    { path: '/trash', name: 'trash', component: () => import('@/views/TrashView.vue') },
    { path: '/settings', name: 'settings', component: () => import('@/views/SettingsView.vue') },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

router.afterEach((to) => {
  handleAlbumRouteAfterEach(to.name)
  handleBrowseRouteAfterEach(to.name)
})

export default router
