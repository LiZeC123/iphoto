import type { BrowseMode } from '@/api/browse'
import type { Album, Asset } from '@/api/types'

export type BrowseTab = BrowseMode | 'discover' | 'search'

export interface BrowseViewSnapshot {
  activeTab: BrowseTab
  mode: BrowseMode
  queue: Album[]
  cursor: string
  hasMore: boolean
  listTotal: number
  searchInput: string
  searchQuery: string
  discoverAssets: Asset[]
  selectedIndex: number
  mainScrollTop: number
  windowScrollY: number
}

let snapshot: BrowseViewSnapshot | null = null
let awaitingDetailReturn = false
let restoreOnNextBrowse = false

function cloneSnapshot(state: BrowseViewSnapshot): BrowseViewSnapshot {
  return {
    ...state,
    queue: state.queue.map((album) => ({ ...album })),
    discoverAssets: state.discoverAssets.map((asset) => ({ ...asset })),
  }
}

/** 从浏览页的“查看详情”进入相册详情前，保存当前标签与列表上下文。 */
export function saveBrowseViewForDetail(state: BrowseViewSnapshot): void {
  snapshot = cloneSnapshot(state)
  awaitingDetailReturn = true
  restoreOnNextBrowse = false
}

/** 只有 browse → album-detail → browse 这条路径保留快照。 */
export function handleBrowseRouteAfterEach(toName: string | symbol | null | undefined): void {
  if (toName === 'album-detail') return
  if (toName === 'browse' && awaitingDetailReturn) {
    awaitingDetailReturn = false
    restoreOnNextBrowse = true
    return
  }
  awaitingDetailReturn = false
  restoreOnNextBrowse = false
  snapshot = null
}

/** 浏览页挂载时取出一次快照；取出后即消费。 */
export function takeBrowseViewRestore(): BrowseViewSnapshot | null {
  if (!restoreOnNextBrowse || !snapshot) {
    restoreOnNextBrowse = false
    return null
  }
  restoreOnNextBrowse = false
  const restored = cloneSnapshot(snapshot)
  snapshot = null
  return restored
}
