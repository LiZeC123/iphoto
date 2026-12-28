import { api } from './client'
import type { Album, AlbumDeleteImpact, Asset, BrowseAlbumPage } from './types'

export type BrowseMode = 'favorites' | 'recommended' | 'random' | 'recent'

export function browsePageSize(mode: BrowseMode): number {
  return mode === 'favorites' || mode === 'recent' ? 40 : 20
}

export const browseApi = {
  list: (mode: BrowseMode, cursor = '', limit = browsePageSize(mode)) => {
    const search = new URLSearchParams({ mode, limit: String(limit) })
    if (cursor) search.set('cursor', cursor)
    return api.get<BrowseAlbumPage>(`/browse/albums?${search.toString()}`)
  },
  images: (limit = 40) => api.get<{ items: Asset[] }>(`/browse/images?limit=${limit}`),
  visit: (id: number) => api.post<Album>(`/browse/albums/${id}/visit`, {}),
  deleteImpact: (id: number) => api.get<AlbumDeleteImpact>(`/browse/albums/${id}/delete-impact`),
  remove: (id: number) => api.delete<{ deleted: number; trashed: number }>(`/browse/albums/${id}`),
}
