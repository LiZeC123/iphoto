import { api } from './client'
import type { Album, AlbumDeleteImpact, BrowseAlbumPage } from './types'

export type BrowseMode = 'random' | 'recommended' | 'recent'

export const browseApi = {
  list: (mode: BrowseMode, cursor = '', limit = 20) => {
    const search = new URLSearchParams({ mode, limit: String(limit) })
    if (cursor) search.set('cursor', cursor)
    return api.get<BrowseAlbumPage>(`/browse/albums?${search.toString()}`)
  },
  visit: (id: number) => api.post<Album>(`/browse/albums/${id}/visit`, {}),
  deleteImpact: (id: number) => api.get<AlbumDeleteImpact>(`/browse/albums/${id}/delete-impact`),
  remove: (id: number) => api.delete<{ deleted: number; trashed: number }>(`/browse/albums/${id}`),
}
