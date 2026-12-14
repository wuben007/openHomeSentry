import axios from 'axios'
import { message } from 'antd'

const api = axios.create({ baseURL: '/api/v1', timeout: 30000 })

api.interceptors.request.use((config) => {
  const token = localStorage.getItem('vms_token')
  if (token) config.headers.Authorization = `Bearer ${token}`
  return config
})

api.interceptors.response.use(
  (res) => res.data,
  (err) => {
    if (err.response?.status === 401) {
      localStorage.removeItem('vms_token')
      window.location.href = '/login'
    } else {
      message.error(err.response?.data?.error || err.message || '请求失败')
    }
    return Promise.reject(err)
  },
)

export default api

// 给 <video>/<img> 等无法设置 Header 的资源 URL 附加 token
export function withToken(url: string): string {
  if (!url.startsWith('/api/')) return url
  const token = localStorage.getItem('vms_token') || ''
  return `${url}${url.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}`
}

export interface Stream {
  id: string
  name: string
  app: string
  stream_id: string
  status: 'online' | 'offline'
  record_enabled: boolean
  retention_days: number
  record_schedule: string
  clip_duration_sec: number
  alert_retention_days: number
  analysis_enabled: boolean
  motion_enabled: boolean
  object_enabled: boolean
  face_enabled: boolean
}

export interface Clip {
  id: string
  stream_id: string
  start_time: string
  end_time: string
  duration_sec: number
  size_bytes: number
  status: string
  is_alert: boolean
  snap_url: string
  sprite_url: string
  sprite_frames: number
  sprite_cols: number
  sprite_frame_w: number
  sprite_frame_h: number
  sprite_interval: number
  // 归档信息
  cloud_path?: string
  segment_count?: number
  title?: string
}

export interface Alert {
  id: string
  stream_id: string
  title: string
  level: 'info' | 'warning' | 'critical'
  status: 'pending' | 'confirmed' | 'resolved' | 'ignored'
  content: string
  snapshot_url: string
  clip_id: string
  clip_offset: number
  event_time: string
}

export interface Rule {
  id: string
  stream_id: string
  name: string
  type: 'region' | 'line'
  points: string
  classes: string
  min_score: number
  enabled: boolean
}

export interface RestoreRecord {
  id: string
  created_at: string
  scanned_dirs: number
  scanned_files: number
  created_clips: number
  created_streams: number
  linked_snaps: number
  linked_sprites: number
  skipped: number
  errors: number
  mode: string
  detail: string
  finished_at: string
}

export interface StorageProvider {
  provider: 'aliyun' | 'wopan' | 'local'
  name: string
  configured: boolean
  active: boolean
  display_name?: string
  masked_token?: string
  status?: string
  status_msg?: string
  token_expires?: string | null
  upload_dir?: string
}

export interface QRCodeResult {
  session_id: string
  image: string
  expires_in: number
  provider: string
}

export interface PollResult {
  status: 'waiting' | 'scanned' | 'confirmed' | 'expired' | 'error'
  tip: string
  display_name?: string
  provider?: string
  credential_id?: string
}
