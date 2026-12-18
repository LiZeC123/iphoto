import { onBeforeUnmount, onMounted, ref, type Ref } from 'vue'

const MOBILE_QUERY = '(max-width: 767px)'

/** 与全局样式使用同一个断点，让 Vue 控制的面板状态和 CSS 布局保持一致。 */
export function useCompactLayout(): Ref<boolean> {
  const compact = ref(typeof window !== 'undefined' && window.matchMedia(MOBILE_QUERY).matches)
  let query: MediaQueryList | undefined
  const update = (event: MediaQueryListEvent): void => {
    compact.value = event.matches
  }

  onMounted(() => {
    query = window.matchMedia(MOBILE_QUERY)
    compact.value = query.matches
    query.addEventListener('change', update)
  })
  onBeforeUnmount(() => query?.removeEventListener('change', update))
  return compact
}
