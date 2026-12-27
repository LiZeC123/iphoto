import { api } from './client'

export type TranscodeCodec = 'av1' | 'h264'
export type TranscodeTier = 'high' | 'low'

export interface EncoderInfo {
  codec: TranscodeCodec
  name: string
  hardware: boolean
}

export interface TranscodeCapabilities {
  available: boolean
  reason?: string
  encoders: EncoderInfo[]
  default_codec: TranscodeCodec
  default_tier: TranscodeTier
}

export interface TranscodeQuoteItem {
  hash: string
  original_name?: string
  duration_ms: number
  width: number
  height: number
  fps: number
  actual_bit_rate: number
  recommended_bit_rate: number
  target_bit_rate: number
  estimated_bytes: number
  required_bytes: number
  video_codec?: string
  supported: boolean
  reason?: string
}

export interface TranscodeQuote {
  capabilities: TranscodeCapabilities
  codec: TranscodeCodec
  tier: TranscodeTier
  items: TranscodeQuoteItem[]
}

export type TranscodeJobStatus =
  | 'queued'
  | 'running'
  | 'verifying'
  | 'committing'
  | 'done'
  | 'failed'
  | 'cancelled'
  | 'interrupted'
  | 'blocked'

export interface TranscodeJob {
  id: string
  batch_id: string
  asset_hash: string
  codec: TranscodeCodec
  encoder: string
  tier: TranscodeTier
  target_bit_rate: number
  estimated_bytes: number
  status: TranscodeJobStatus
  progress: number
  error?: string
  result_hash?: string
  created_at: string
  started_at?: string
  finished_at?: string
}

export interface TranscodeBatch {
  id: string
  created_at: string
  jobs: TranscodeJob[]
}

export interface StoryboardStatus {
  state: 'ready' | 'pending' | 'unavailable' | 'failed'
  message?: string
  image_url?: string
  image_count?: number
  columns?: number
  rows?: number
  cell_width?: number
  cell_height?: number
}

export interface SystemInfo {
  cpu: { model: string; logical_cores: number; architecture: string }
  disks: { path: string; total_bytes: number; free_bytes: number; used_bytes: number }[]
}

export interface TranscodeRequest {
  hashes: string[]
  codec?: TranscodeCodec | ''
  tier?: TranscodeTier | ''
  target_bit_rate?: number
}

export const transcodeApi = {
  capabilities: () => api.get<TranscodeCapabilities>('/transcode/capabilities'),
  preview: (body: TranscodeRequest) => api.post<TranscodeQuote>('/transcode/preview', body),
  create: (body: TranscodeRequest) => api.post<TranscodeBatch>('/transcode/jobs', body),
  forAsset: (hash: string) =>
    api.get<{ batch: TranscodeBatch | null }>(`/transcode/jobs?asset_hash=${encodeURIComponent(hash)}`),
  batch: (id: string) => api.get<TranscodeBatch>(`/transcode/batches/${encodeURIComponent(id)}`),
  cancel: (id: string) =>
    api.post<{ cancelled: boolean }>(`/transcode/jobs/${encodeURIComponent(id)}/cancel`, {}),
  storyboard: (hash: string) =>
    api.get<StoryboardStatus>(`/assets/${encodeURIComponent(hash)}/storyboard`),
  systemInfo: () => api.get<SystemInfo>('/system/info'),
}

export const BITRATE_STORAGE_KEY = 'iphoto.transcode.globalTargetKbps'

export function storedTargetBitRate(): number | null {
  try {
    const raw = window.localStorage.getItem(BITRATE_STORAGE_KEY)
    if (!raw) return null
    const value = Number(raw)
    return Number.isInteger(value) && value > 0 ? value : null
  } catch {
    return null
  }
}

export function storeTargetBitRate(value: number | null): void {
  try {
    if (value === null) window.localStorage.removeItem(BITRATE_STORAGE_KEY)
    else window.localStorage.setItem(BITRATE_STORAGE_KEY, String(value))
  } catch {
    // 浏览器禁用本地存储时仍允许本次输入。
  }
}
