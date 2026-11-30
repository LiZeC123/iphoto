import { ref, type Ref } from 'vue'

import type { Asset } from '@/api/types'

export interface PickPayload {
  hash: string
  index: number
  shift: boolean
}

/**
 * 图库 / 时间线 / 隐藏页共用的多选状态。
 * 选中集合整体替换（而不是原地 mutate），保持 Vue 的响应式与 Shift 连选行为一致。
 */
export function useAssetSelection(items: Ref<Asset[]>) {
  const selectable = ref(false)
  const selected = ref(new Set<string>())
  const anchorIndex = ref<number | null>(null)

  function enter(): void {
    selectable.value = true
    selected.value = new Set()
    anchorIndex.value = null
  }

  function exit(): void {
    selectable.value = false
    selected.value = new Set()
    anchorIndex.value = null
  }

  function onPick(payload: PickPayload): void {
    const next = new Set(selected.value)
    if (payload.shift && anchorIndex.value !== null) {
      const start = Math.min(anchorIndex.value, payload.index)
      const end = Math.max(anchorIndex.value, payload.index)
      for (let i = start; i <= end; i += 1) {
        const item = items.value[i]
        if (item) next.add(item.hash)
      }
    } else {
      if (next.has(payload.hash)) next.delete(payload.hash)
      else next.add(payload.hash)
      anchorIndex.value = payload.index
    }
    selected.value = next
  }

  function selectAll(): void {
    selected.value = new Set(items.value.map((item) => item.hash))
    anchorIndex.value = null
  }

  function clear(): void {
    selected.value = new Set()
    anchorIndex.value = null
  }

  return { selectable, selected, anchorIndex, enter, exit, onPick, selectAll, clear }
}
