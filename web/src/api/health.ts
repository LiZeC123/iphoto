import { api } from './client'

export interface Health {
  status: string
  version: string
  schema_version: number
  time: string
  library: string
  runtime: string
  port: number
  ffmpeg: boolean
  /** 由启动参数 --profile=vault 开启；只影响前端是否展示隐藏图片入口。 */
  hidden_mode: boolean
}

export const fetchHealth = () => api.get<Health>('/health')
