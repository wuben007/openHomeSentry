import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Button, Card, DatePicker, Empty, Segmented, Space, Spin, Switch, Tag, Tooltip, message,
} from 'antd'
import {
  CameraOutlined, ClockCircleOutlined, CloudOutlined, LeftOutlined, PauseOutlined,
  PlayCircleOutlined, ReloadOutlined, RightOutlined, VideoCameraOutlined,
  ZoomInOutlined, ZoomOutOutlined,
} from '@ant-design/icons'
import dayjs, { Dayjs } from 'dayjs'
import api, { withToken, Clip, Stream } from '../api/client'

interface AIEvent {
  id: string
  stream_id: string
  type: string
  label: string
  event_time: string
  confidence: number
  snapshot_url: string
  clip_offset: number
}

const eventTypes = [
  { value: '', label: '全部' },
  { value: 'person', label: '人形' },
  { value: 'motion', label: '移动' },
  { value: 'continuous', label: '连续' },
  { value: 'region', label: '区域入侵' },
  { value: 'line', label: '越界' },
  { value: 'face_known', label: '识别到家人' },
  { value: 'face_unknown', label: '发现陌生人' },
]

const markerColor: Record<string, string> = {
  motion: '#faad14', person: '#52c41a', region: '#ff4d4f', line: '#fa541c',
  continuous: '#722ed1', face_known: '#1677ff', face_unknown: '#eb2f96',
  vehicle: '#13c2c2',
}

const ZOOMS = [1, 2, 4, 8, 16]
const ZOOM_LABEL = ['全天', '12 小时', '6 小时', '3 小时', '90 分钟']
const clamp = (v: number, a: number, b: number) => Math.min(b, Math.max(a, v))
const hhmmss = (sec: number) => {
  const s = ((Math.round(sec) % 86400) + 86400) % 86400
  return `${String(Math.floor(s / 3600)).padStart(2, '0')}:${String(Math.floor((s % 3600) / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`
}

export default function Playback() {
  const [streams, setStreams] = useState<Stream[]>([])
  const [streamID, setStreamID] = useState('')
  const [date, setDate] = useState<Dayjs>(dayjs())
  const [clips, setClips] = useState<Clip[]>([])
  const [events, setEvents] = useState<AIEvent[]>([])
  const [loading, setLoading] = useState(false)

  const [current, setCurrent] = useState<Clip | null>(null)
  const [playURL, setPlayURL] = useState('')
  const [cursorSec, setCursorSec] = useState(12 * 3600)
  const [anchorSec, setAnchorSec] = useState(12 * 3600)
  const [zoomIdx, setZoomIdx] = useState(0)
  const [dragPreview, setDragPreview] = useState<number | null>(null)
  const [markerType, setMarkerType] = useState('')
  const [markerAlertOnly, setMarkerAlertOnly] = useState(false)
  const [speed, setSpeed] = useState(1)
  const [playing, setPlaying] = useState(false)

  const videoRef = useRef<HTMLVideoElement>(null)
  const timelineRef = useRef<HTMLDivElement>(null)
  const pendingSeekRef = useRef<number | null>(null)
  const draggingRef = useRef(false)

  const dayStart = useMemo(() => date.startOf('day'), [date])
  const dayStartSec = dayStart.valueOf() / 1000
  const span = 86400 / ZOOMS[zoomIdx]
  const viewStart = clamp(anchorSec - span / 2, 0, 86400 - span)
  const viewEnd = viewStart + span

  const streamName = useCallback((id: string) => streams.find((s) => s.id === id)?.name || '未命名流', [streams])

  const loadStreams = useCallback(async () => {
    try {
      const list: Stream[] = await api.get('/streams')
      setStreams(list || [])
      setStreamID((prev) => prev || (list || []).find((s) => s.record_enabled)?.id || (list || [])[0]?.id || '')
    } catch { /* 拦截器已提示 */ }
  }, [])

  useEffect(() => { void loadStreams() }, [loadStreams])

  const loadDay = useCallback(async () => {
    if (!streamID) return
    setLoading(true)
    try {
      const start = dayStart.toISOString()
      const end = dayStart.add(1, 'day').toISOString()
      const [cr, er]: any[] = await Promise.all([
        api.get('/clips', { params: { stream_id: streamID, start, end, size: 200 } }),
        api.get('/events', { params: { stream_id: streamID, start, end } }),
      ])
      const items: Clip[] = cr.items || []
      setClips(items)
      setEvents(er || [])
    } finally {
      setLoading(false)
    }
  }, [streamID, dayStart])

  useEffect(() => { void loadDay() }, [loadDay])

  const locateClip = useCallback((sec: number): Clip | null => {
    const target = dayStartSec + sec
    return clips.find((c) => {
      const s = dayjs(c.start_time).valueOf() / 1000
      const e = dayjs(c.end_time).valueOf() / 1000
      return target >= s - 0.5 && target < e + 0.5
    }) || null
  }, [clips, dayStartSec])

  const openClip = useCallback(async (clip: Clip, offset: number) => {
    pendingSeekRef.current = offset
    setCurrent(clip)
    setPlayURL('')
    try {
      const r: any = await api.get(`/clips/${clip.id}/play`)
      setPlayURL(r.url || '')
    } catch { /* 拦截器已提示 */ }
  }, [])

  const seekToTime = useCallback((sec: number) => {
    const s = clamp(sec, 0, 86399)
    const hit = locateClip(s)
    setAnchorSec(s)
    setCursorSec(s)
    if (!hit) {
      pendingSeekRef.current = null
      message.info('该时刻没有录像')
      return
    }
    const offset = clamp(dayStartSec + s - dayjs(hit.start_time).valueOf() / 1000, 0, hit.duration_sec - 0.1)
    if (current?.id !== hit.id) {
      void openClip(hit, offset)
    } else if (videoRef.current) {
      videoRef.current.currentTime = offset
      videoRef.current.play().catch(() => {})
    }
  }, [locateClip, current, dayStartSec, openClip])

  const secFromPointer = (clientX: number) => {
    const el = timelineRef.current
    if (!el) return anchorSec
    const rect = el.getBoundingClientRect()
    const ratio = clamp((clientX - rect.left) / rect.width, 0, 1)
    return viewStart + ratio * span
  }

  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    draggingRef.current = true
    e.currentTarget.setPointerCapture(e.pointerId)
    const s = secFromPointer(e.clientX)
    setDragPreview(s)
    setAnchorSec(s)
    setCursorSec(s)
  }
  const onPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!draggingRef.current) return
    const s = secFromPointer(e.clientX)
    setDragPreview(s)
    setCursorSec(s)
  }
  const onPointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!draggingRef.current) return
    draggingRef.current = false
    const s = secFromPointer(e.clientX)
    setDragPreview(null)
    seekToTime(s)
  }

  const onLoadedMetadata = () => {
    const v = videoRef.current
    if (!v) return
    v.playbackRate = speed
    if (pendingSeekRef.current !== null) {
      v.currentTime = clamp(pendingSeekRef.current, 0, Math.max(0, v.duration - 0.2))
      pendingSeekRef.current = null
    }
    v.play().then(() => setPlaying(true)).catch(() => setPlaying(false))
  }

  const onTimeUpdate = () => {
    const v = videoRef.current
    if (!v || !current) return
    const abs = dayjs(current.start_time).valueOf() / 1000 + (v.currentTime || 0)
    const sec = abs - dayStartSec
    setCursorSec(sec)
    if (sec < viewStart + span * 0.08 || sec > viewEnd - span * 0.08) {
      setAnchorSec(sec)
    }
  }

  const jump = (delta: number) => {
    const v = videoRef.current
    if (!v) return
    v.currentTime = clamp(v.currentTime + delta, 0, Math.max(0, v.duration - 0.2))
  }

  const togglePlay = () => {
    const v = videoRef.current
    if (!v) return
    if (v.paused) v.play().then(() => setPlaying(true)).catch(() => {})
    else { v.pause(); setPlaying(false) }
  }

  const cycleSpeed = () => {
    const next = speed >= 2 ? 0.5 : speed >= 1.5 ? 2 : speed >= 1.25 ? 1.5 : speed >= 1 ? 1.25 : 1
    setSpeed(next)
    if (videoRef.current) videoRef.current.playbackRate = next
  }

  const snapshot = () => {
    const v = videoRef.current
    if (!v || !v.videoWidth) { message.warning('画面尚未加载'); return }
    const canvas = document.createElement('canvas')
    canvas.width = v.videoWidth
    canvas.height = v.videoHeight
    canvas.getContext('2d')!.drawImage(v, 0, 0)
    const a = document.createElement('a')
    a.href = canvas.toDataURL('image/png')
    a.download = `snapshot_${date.format('YYYYMMDD')}_${hhmmss(cursorSec).replace(/:/g, '')}.png`
    a.click()
  }

  const pip = async () => {
    const v = videoRef.current
    if (!v) return
    try {
      if (document.pictureInPictureElement) await document.exitPictureInPicture()
      else await (v as any).requestPictureInPicture()
    } catch { message.warning('浏览器不支持画中画') }
  }

  const visibleEvents = useMemo(() => events.filter((ev) =>
    (!markerType || ev.type === markerType) &&
    (!markerAlertOnly || clips.some((c) => {
      const t = dayjs(ev.event_time).valueOf() / 1000
      const s = dayjs(c.start_time).valueOf() / 1000
      return t >= s && t < s + c.duration_sec && c.is_alert
    }))
  ), [events, markerType, markerAlertOnly, clips])

  const dayBytes = clips.reduce((a, c) => a + (c.size_bytes || 0), 0)
  const daySecs = clips.reduce((a, c) => a + (c.duration_sec || 0), 0)

  // 时间刻度
  const tickStep = span <= 3 * 3600 ? 900 : span <= 6 * 3600 ? 1800 : span <= 12 * 3600 ? 3600 : 7200
  const ticks: number[] = []
  for (let t = Math.ceil(viewStart / tickStep) * tickStep; t <= viewEnd; t += tickStep) ticks.push(t)

  const pct = (sec: number) => ((sec - viewStart) / span) * 100

  return (
    <div>
      <div className="page-header" style={{ display: 'flex', alignItems: 'baseline', gap: 12, flexWrap: 'wrap' }}>
        <h1 className="page-title" style={{ margin: 0 }}>录像回放</h1>
        <span style={{ color: '#8c8c8c', fontSize: 13 }}>
          当天 {clips.length} 段 · {Math.round(daySecs / 60)} 分钟 · {(dayBytes / 1048576).toFixed(1)} MB
        </span>
      </div>

      <div className="pb-layout">
        {/* 左：视频流 + 日期 + 筛选 */}
        <div className="pb-side">
          <Card size="small" title={<Space><VideoCameraOutlined /><span>视频流</span></Space>} styles={{ body: { padding: 8 } }}>
            <div className="pb-stream-list">
              {streams.length === 0 && <div className="pb-empty-mini">没有视频流</div>}
              {streams.map((s) => (
                <div
                  key={s.id}
                  className={`pb-stream ${streamID === s.id ? 'active' : ''}`}
                  onClick={() => { setStreamID(s.id); setCurrent(null); setPlayURL('') }}
                >
                  <span className={`pb-dot ${s.status === 'online' ? 'on' : ''}`} />
                  <span className="pb-stream-name">{s.name}</span>
                  {s.record_enabled ? <Tag color="blue" style={{ margin: 0 }}>录像</Tag> : <Tag style={{ margin: 0 }}>未录</Tag>}
                </div>
              ))}
            </div>
          </Card>

          <Card size="small" title={<Space><ClockCircleOutlined /><span>日期</span></Space>} style={{ marginTop: 12 }} styles={{ body: { padding: 10 } }}>
            <div className="pb-datebar">
              <Button size="small" icon={<LeftOutlined />} onClick={() => setDate((d) => d.subtract(1, 'day'))} />
              <DatePicker
                size="small"
                value={date}
                onChange={(v) => { if (v) { setDate(v); setCurrent(null); setPlayURL('') } }}
                allowClear={false}
                style={{ flex: 1, minWidth: 0 }}
              />
              <Button size="small" icon={<RightOutlined />} onClick={() => setDate((d) => d.add(1, 'day'))} disabled={date.isSame(dayjs(), 'day')} />
            </div>
            <Segmented
              size="small"
              block
              value="cloud"
              options={[
                { value: 'cloud', label: '云录像' },
                { value: 'local', label: '卡录像', disabled: true },
              ]}
              onChange={() => {}}
              style={{ marginTop: 10 }}
            />
          </Card>

          <Card size="small" title={<Space><CloudOutlined /><span>事件筛选</span></Space>} style={{ marginTop: 12 }} styles={{ body: { padding: 10 } }}>
            <div className="pb-filter-legend">
              {eventTypes.filter((e) => e.value).map((e) => (
                <div key={e.value} className="pb-legend-row">
                  <span className="pb-legend-dot" style={{ background: markerColor[e.value] || '#8c8c8c' }} />
                  <span>{e.label}</span>
                </div>
              ))}
            </div>
            <Segmented
              size="small"
              block
              value={markerType}
              onChange={(v) => setMarkerType(String(v))}
              options={eventTypes}
              style={{ marginTop: 10 }}
            />
            <div className="pb-alert-switch">
              <span>只看告警录像</span>
              <Switch size="small" checked={markerAlertOnly} onChange={setMarkerAlertOnly} />
            </div>
          </Card>
        </div>

        {/* 右：播放器 + 时间轴 */}
        <div className="pb-main">
          <Card size="small" styles={{ body: { padding: 12 } }}>
            <div className="player-wrap">
              {playURL ? (
                <video
                  ref={videoRef}
                  src={withToken(playURL)}
                  controls
                  playsInline
                  onLoadedMetadata={onLoadedMetadata}
                  onTimeUpdate={onTimeUpdate}
                  onPlay={() => setPlaying(true)}
                  onPause={() => setPlaying(false)}
                  onEnded={() => setPlaying(false)}
                />
              ) : (
                <div className="pb-video-empty">
                  {loading ? <Spin /> : (
                    <div style={{ textAlign: 'center', color: '#8c8c8c' }}>
                      <PlayCircleOutlined style={{ fontSize: 44, opacity: .5 }} />
                      <div style={{ marginTop: 8 }}>在时间轴上点击有录像的区段开始回放</div>
                    </div>
                  )}
                </div>
              )}
            </div>

            {/* 播放控制 */}
            <div className="pb-controls">
              <Button size="small" type="text" icon={playing ? <PauseOutlined /> : <PlayCircleOutlined />} onClick={togglePlay} title={playing ? '暂停' : '播放'} />
              <Button size="small" type="text" onClick={() => jump(-10)} title="后退 10 秒">-10s</Button>
              <Button size="small" type="text" onClick={() => jump(10)} title="前进 10 秒">+10s</Button>
              <Button size="small" type="text" onClick={cycleSpeed} title="切换倍速">{speed}x</Button>
              <span className="pb-controls-time">{hhmmss(cursorSec)}</span>
              <div style={{ flex: 1 }} />
              <Button size="small" type="text" icon={<CameraOutlined />} onClick={snapshot} title="截图" />
              <Button size="small" type="text" onClick={() => void pip()} title="画中画">画中画</Button>
              <Button size="small" type="text" icon={<ReloadOutlined />} onClick={() => void loadDay()} title="刷新" />
            </div>

            {/* 24 小时时间轴 */}
            <div className="pb-timeline">
              <div className="pb-timeline-head">
                <Space size={6}>
                  <Button size="small" type="text" icon={<ZoomOutOutlined />} disabled={zoomIdx >= ZOOMS.length - 1} onClick={() => setZoomIdx((i) => clamp(i + 1, 0, ZOOMS.length - 1))} />
                  <span className="pb-zoom-label">{ZOOM_LABEL[zoomIdx]}</span>
                  <Button size="small" type="text" icon={<ZoomInOutlined />} disabled={zoomIdx === 0} onClick={() => setZoomIdx((i) => clamp(i - 1, 0, ZOOMS.length - 1))} />
                </Space>
                <Space size={10}>
                  <span className="pb-hint">拖动定位 · 点击跳转</span>
                  {(current || dragPreview !== null) && (
                    <Tag color="red" style={{ margin: 0, fontVariantNumeric: 'tabular-nums' }}>{hhmmss(dragPreview ?? cursorSec)}</Tag>
                  )}
                </Space>
              </div>

              <div className="pb-ticks">
                {ticks.map((t) => (
                  <div key={t} className="pb-tick" style={{ left: `${pct(t)}%` }}>
                    <span>{hhmmss(t).slice(0, 5)}</span>
                  </div>
                ))}
              </div>

              <div
                ref={timelineRef}
                className={`pb-timeline-track ${draggingRef.current ? 'dragging' : ''}`}
                onPointerDown={onPointerDown}
                onPointerMove={onPointerMove}
                onPointerUp={onPointerUp}
                onPointerCancel={() => { draggingRef.current = false; setDragPreview(null) }}
              >
                {/* 录像段色块 */}
                {clips.map((c) => {
                  const s = dayjs(c.start_time).valueOf() / 1000 - dayStartSec
                  const e = dayjs(c.end_time).valueOf() / 1000 - dayStartSec
                  if (e < viewStart || s > viewEnd) return null
                  const left = pct(Math.max(s, viewStart))
                  const width = pct(Math.min(e, viewEnd)) - left
                  return (
                    <Tooltip key={c.id} title={`${hhmmss(s)} - ${hhmmss(e)} · ${Math.round(c.duration_sec / 60)} 分钟${c.is_alert ? ' · 告警' : ''}`}>
                      <div
                        className={`pb-clip-block ${c.is_alert ? 'alert' : ''} ${current?.id === c.id ? 'active' : ''}`}
                        style={{ left: `${left}%`, width: `${width}%` }}
                      />
                    </Tooltip>
                  )
                })}

                {/* 事件彩色标记 */}
                {visibleEvents.map((ev) => {
                  const t = dayjs(ev.event_time).valueOf() / 1000 - dayStartSec
                  if (t < viewStart || t > viewEnd) return null
                  const color = markerColor[ev.type] || '#8c8c8c'
                  return (
                    <Tooltip key={ev.id} title={`${ev.label || ev.type} · ${hhmmss(t)}`}>
                      <div
                        className="pb-event-mark"
                        style={{ left: `${pct(t)}%`, background: color }}
                        onPointerDown={(e) => e.stopPropagation()}
                        onClick={(e) => { e.stopPropagation(); seekToTime(t) }}
                      />
                    </Tooltip>
                  )
                })}

                {/* 当前播放指针 */}
                <div className="pb-playhead" style={{ left: `${pct(cursorSec)}%` }}>
                  <div className="pb-playhead-label">{hhmmss(cursorSec)}</div>
                </div>
              </div>

              {clips.length === 0 && !loading && (
                <div className="pb-no-data">当天该视频流没有录像（录像每 30 分钟合成上传一次）</div>
              )}
            </div>
          </Card>
        </div>
      </div>
    </div>
  )
}
