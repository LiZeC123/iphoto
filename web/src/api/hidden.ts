import { api } from './client'
import type { AssetQuery } from './assets'
import { queryString } from './assets'
import type { AssetPage, MonthCount } from './types'

export interface AssetOpResult {
  hash: string
  ok: boolean
  error?: string
}

export const hiddenApi = {
  list: (query: AssetQuery = {}) => api.get<AssetPage>(`/hidden${queryString(query)}`),
  months: () => api.get<{ months: MonthCount[] }>('/hidden/months'),
  hide: (hashes: string[]) =>
    api.post<{ hidden: number; results: AssetOpResult[] }>('/hidden/hide', { hashes }),
  unhide: (hashes: string[]) =>
    api.post<{ unhidden: number; results: AssetOpResult[] }>('/hidden/unhide', { hashes }),
}
