import type { Album } from '@/api/types'

export interface AlbumListSnapshot {
  q: string
  type: string
  albums: Album[]
  total: number
  nextCursor: string
  hasMore: boolean
  mainScrollTop: number
  windowScrollY: number
}

let snapshot: AlbumListSnapshot | null = null
let awaitingDetailReturn = false
let restoreOnNextAlbums = false

/** 从相册主页打开详情前保存当前列表、筛选条件与滚动位置。 */
export function saveAlbumListForDetail(state: AlbumListSnapshot): void {
  snapshot = {
    ...state,
    albums: state.albums.map((album) => ({ ...album })),
  }
  awaitingDetailReturn = true
  restoreOnNextAlbums = false
}

/**
 * 路由完成后的快照生命周期：
 * 只有“相册列表 → 详情 → 相册列表”这一条路径保留快照；进入其他页面即失效。
 */
export function handleAlbumRouteAfterEach(toName: string | symbol | null | undefined): void {
  if (toName === 'album-detail') return
  if (toName === 'albums' && awaitingDetailReturn) {
    awaitingDetailReturn = false
    restoreOnNextAlbums = true
    return
  }
  awaitingDetailReturn = false
  restoreOnNextAlbums = false
  snapshot = null
}

/** 相册主页挂载时取出一次快照；取出后即消费，避免后续无关进入继续使用旧数据。 */
export function takeAlbumListRestore(): AlbumListSnapshot | null {
  if (!restoreOnNextAlbums || !snapshot) {
    restoreOnNextAlbums = false
    return null
  }
  restoreOnNextAlbums = false
  const restored = snapshot
  snapshot = null
  return {
    ...restored,
    albums: restored.albums.map((album) => ({ ...album })),
  }
}

/** 详情页改动收藏状态、数量、封面等字段时，只替换快照中的对应相册。 */
export function patchAlbumListSnapshot(updated: Album): void {
  if (!snapshot) return
  const index = snapshot.albums.findIndex((album) => album.id === updated.id)
  if (index >= 0) snapshot.albums[index] = { ...updated }
}

/** 详情页删除相册后，从快照中同步移除；返回列表时无需整个重拉。 */
export function removeAlbumFromListSnapshot(albumID: number): void {
  if (!snapshot) return
  const index = snapshot.albums.findIndex((album) => album.id === albumID)
  if (index >= 0) snapshot.albums.splice(index, 1)
  if (index >= 0) snapshot.total = Math.max(0, snapshot.total - 1)
}
