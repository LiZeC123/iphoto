import { computed, ref } from 'vue'

import { fetchHealth, type Health } from '@/api/health'

// 进程级会话状态：health 只请求一次，App、路由守卫与隐藏页共用。
// hiddenMode 完全由后端 --profile=vault 决定，普通模式下不会出现任何隐藏入口。
const health = ref<Health | null>(null)
const healthError = ref('')
let pending: Promise<boolean> | null = null

export const hiddenMode = computed(() => health.value?.hidden_mode === true)

/** 确保 health 已加载；成功返回 hidden_mode，失败返回 false（不阻塞普通页面）。 */
export function ensureHealth(): Promise<boolean> {
  if (health.value) return Promise.resolve(hiddenMode.value)
  if (!pending) {
    pending = fetchHealth()
      .then((data) => {
        health.value = data
        healthError.value = ''
        return hiddenMode.value
      })
      .catch((err: unknown) => {
        healthError.value = err instanceof Error ? err.message : String(err)
        return false
      })
      .finally(() => {
        pending = null
      })
  }
  return pending
}

export { health, healthError }
