import { onBeforeUnmount, onMounted } from 'vue'

const VIEWER_STATE_KEY = '__iphotoBrowseViewer'

function stateWithoutViewer(): Record<string, unknown> {
  const state = (window.history.state ?? {}) as Record<string, unknown>
  return { ...state, [VIEWER_STATE_KEY]: false }
}

/**
 * 图片查看器打开期间在浏览器历史里放一层同 URL 标记。
 * 系统边缘返回 / 安卓返回键只会消费这一层并关闭查看器；查看器关闭后的返回仍是正常浏览行为。
 */
export function useViewerHistoryLayer(onBack: () => void): {
  open: () => void
  close: () => void
} {
  let active = false

  function open(): void {
    if (active) return
    window.history.pushState(
      { ...(window.history.state ?? {}), [VIEWER_STATE_KEY]: true },
      '',
      window.location.href,
    )
    active = true
  }

  function close(): void {
    if (!active) return
    active = false
    window.history.back()
  }

  function onPopState(): void {
    if (!active) return
    active = false
    onBack()
  }

  onMounted(() => {
    // 刷新时 Vue 的查看器状态不会恢复；清掉上次遗留的标记，避免下一次返回被误吞。
    if ((window.history.state as Record<string, unknown> | null)?.[VIEWER_STATE_KEY]) {
      window.history.replaceState(stateWithoutViewer(), '', window.location.href)
    }
    window.addEventListener('popstate', onPopState)
  })

  onBeforeUnmount(() => {
    window.removeEventListener('popstate', onPopState)
    if (active) {
      active = false
      window.history.replaceState(stateWithoutViewer(), '', window.location.href)
    }
  })

  return { open, close }
}
