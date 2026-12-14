import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Badge, Button, Card, Col, DatePicker, Empty, Row, Select, Segmented, Space,
  Spin, Switch, Tag, Tooltip,
} from 'antd'
import {
  ClockCircleOutlined, CloudDownloadOutlined, PlayCircleOutlined,
  ReloadOutlined, VideoCameraOutlined,
} from '@ant-design/icons'
import dayjs, { Dayjs } from 'dayjs'
import api, { withToken, Clip, Stream } from '../api/client'

const { RangePicker } = DatePicker

const eventTypes = [
  { value: '', label: '全部事件' },
  { value: 'person', label: '人形' },
  { value: 'motion', label: '移动' },
  { value: 'continuous', label: '连续' },
  { value: 'region', label: '区域入侵' },
  { value: 'line', label: '越界' },
  { value: 'face_known', label: '识别到家人' },
  { value: 'face_unknown', label: '发现陌生人' },
]

const markerColor: Record<string, string> = {
  motion: '#faad14', person: '#52c41a', region: '#ff4d4f',
  line: '#fa541c', continuous: '#722ed1', face_known: '#1677ff', face_unknown: '#eb2f96',
}

function fmtDuration(sec: number) {
  const s = Math.max(0, Math.round(sec || 0))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const ss = s % 60
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${String(ss).padStart(2, '0')}`
    : `${m}:${String(ss).padStart(2, '0')}`
}

export default function Playback() {
  const [streams, setStreams] = useState<Stream[]>([])
  const [streamID, setStreamID] = useState<string>('')
  const [dateRange, setDateRange] = useState<[Dayjs, Dayjs]>([dayjs().subtract(6, 'day').startOf('day'), dayjs().endOf('day')])
  const [eventType, setEventType] = useState<string>('')
  const [onlyAlert, setOnlyAlert] = useState(false)
  const [clips, setClips] = useState<Clip[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(false)
  const [current, setCurrent] = useState<Clip | null>(null)
  const [playURL, setPlayURL] = useState('')
  const [playMode, setPlayMode] = useState('')
  const [progress, setProgress] = useState(0)
  const [events, setEvents] = useState<any[]>([])
  const [hoverTime, setHoverTime] = useState<number | null>(null)
  const [hoverRatio, setHoverRatio] = useState(0)
  // 时间轴上的叠加筛选（只影响标记与本段事件列表，不改变档案列表）
  const [markerType, setMarkerType] = useState<string>('')
  const [markerAlertOnly, setMarkerAlertOnly] = useState(false)
  const videoRef = useRef<HTMLVideoElement>(null)

  const streamName = useCallback((id: string) => streams.find((s) => s.id === id)?.name || '未命名流', [streams])

  const loadStreams = useCallback(async () => {
    try {
      const list: Stream[] = await api.get('/streams')
      setStreams(list || [])
    } catch { /* 拦截器已提示 */ }
  }, [])

  useEffect(() => { void loadStreams() }, [loadStreams])

  const loadClips = useCallback(async () => {
    setLoading(true)
    try {
      const r: any = await api.get('/clips', {
        params: {
          stream_id: streamID || undefined,
          event_type: eventType || undefined,
          only_alert: onlyAlert || undefined,
          start: dateRange[0].startOf('day').toISOString(),
          end: dateRange[1].endOf('day').toISOString(),
          size: 200,
        },
      })
      const items: Clip[] = r.items || []
      setClips(items)
      setTotal(r.total || items.length)
      // 默认选中最新一段，进入时间轴模式但等待用户点播放
      setCurrent((prev) => {
        if (prev && items.some((c) => c.id === prev.id)) return prev
        return items[0] || null
      })
    } finally {
      setLoading(false)
    }
  }, [streamID, eventType, onlyAlert, dateRange])

  useEffect(() => { void loadClips() }, [loadClips])

  const openClip = useCallback(async (clip: Clip) => {
    setCurrent(clip)
    setProgress(0)
    setHoverTime(null)
    setEvents([])
    try {
      const r: any = await api.get(`/clips/${clip.id}/play`)
      setPlayURL(r.url)
      setPlayMode(r.mode)
      const evs: any = await api.get(`/clips/${clip.id}/events`)
      setEvents(evs || [])
    } catch { /* 拦截器已提示 */ }
  }, [])

  // 选中变化时加载播放地址（含默认选中）
  useEffect(() => {
    if (current) void openClip(current)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [current?.id])

  // 按日期分组的归档列表
  const grouped = useMemo(() => {
    const map = new Map<string, Clip[]>()
    for (const c of clips) {
      const key = dayjs(c.start_time).format('YYYY-MM-DD')
      if (!map.has(key)) map.set(key, [])
      map.get(key)!.push(c)
    }
    return Array.from(map.entries())
  }, [clips])

  const stats = useMemo(() => {
    const bytes = clips.reduce((a, c) => a + (c.size_bytes || 0), 0)
    const secs = clips.reduce((a, c) => a + (c.duration_sec || 0), 0)
    return { bytes, secs }
  }, [clips])

  const visibleEvents = useMemo(() => events.filter((ev) =>
    (!markerType || ev.type === markerType) && (!markerAlertOnly || current?.is_alert)
  ), [events, markerType, markerAlertOnly, current])

  // 雪碧图裁剪位置
  const spriteFrame = () => {
    if (!current?.sprite_url || !current.sprite_frames || hoverTime === null) return null
    const interval = current.sprite_interval || (current.duration_sec / current.sprite_frames)
    const idx = Math.min(current.sprite_frames - 1, Math.max(0, Math.floor(hoverTime / interval)))
    const cols = current.sprite_cols || 5
    const col = idx % cols
    const row = Math.floor(idx / cols)
    return {
      bg: withToken(`/api/v1/snapshot/${current.sprite_url}`),
      pos: `${-col * current.sprite_frame_w}px ${-row * current.sprite_frame_h}px`,
      size: `${cols * current.sprite_frame_w}px ${Math.ceil(current.sprite_frames / cols) * current.sprite_frame_h}px`,
      w: current.sprite_frame_w,
      h: current.sprite_frame_h,
    }
  }

  const seekTo = (ratio: number) => {
    if (!current || !videoRef.current) return
    const r = Math.min(1, Math.max(0, ratio))
    setProgress(r)
    videoRef.current.currentTime = r * (current.duration_sec || 1)
    videoRef.current.play().catch(() => {})
  }

  const onTimelineClick = (e: React.MouseEvent<HTMLDivElement>) => {
    const rect = e.currentTarget.getBoundingClientRect()
    seekTo((e.clientX - rect.left) / rect.width)
  }

  return (
    <div>
      <div className="page-header" style={{ display: 'flex', alignItems: 'baseline', gap: 12, flexWrap: 'wrap' }}>
        <h1 className="page-title" style={{ margin: 0 }}>录像回放</h1>
        <span style={{ color: '#8c8c8c', fontSize: 13 }}>
          云盘已归档 {total} 段 · 总时长 {fmtDuration(stats.secs)} · 占用 {(stats.bytes / 1024 / 1024 / 1024).toFixed(2)} GB
        </span>
      </div>

      <Row gutter={16}>
        {/* 左：已归档视频列表 + 筛选 */}
        <Col xs={24} lg={9} xl={8}>
          <Card
            size="small"
            title={<Space><VideoCameraOutlined /><span>存储的视频</span></Space>}
            extra={<Button size="small" icon={<ReloadOutlined />} onClick={() => void loadClips()} loading={loading}>刷新</Button>}
            style={{ marginBottom: 12 }}
          >
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <Select
                placeholder="全部视频流"
                value={streamID || undefined}
                onChange={(v) => setStreamID(v || '')}
                allowClear
                options={streams.map((s) => ({ value: s.id, label: s.name }))}
              />
              <RangePicker
                value={dateRange}
                onChange={(v) => { if (v && v[0] && v[1]) setDateRange([v[0], v[1]]) }}
                style={{ width: '100%' }}
                allowClear={false}
              />
              <div style={{ display: 'flex', gap: 8 }}>
                <Select
                  value={eventType}
                  onChange={setEventType}
                  options={eventTypes}
                  style={{ flex: 1 }}
                />
                <Tooltip title="只显示包含告警事件的档案">
                  <span style={{ display: 'flex', alignItems: 'center', gap: 6, whiteSpace: 'nowrap' }}>
                    <Switch size="small" checked={onlyAlert} onChange={setOnlyAlert} />
                    <span style={{ fontSize: 12, color: '#666' }}>仅告警</span>
                  </span>
                </Tooltip>
              </div>
            </div>
          </Card>

          <Card size="small" styles={{ body: { padding: 8, maxHeight: 'calc(100vh - 320px)', overflowY: 'auto', minHeight: 320 } }}>
            {loading ? (
              <div style={{ textAlign: 'center', padding: 40 }}><Spin /></div>
            ) : grouped.length === 0 ? (
              <Empty description="所选条件下没有归档视频" image={Empty.PRESENTED_IMAGE_SIMPLE} />
            ) : (
              grouped.map(([date, items]) => (
                <div key={date}>
                  <div className="archive-date">
                    <span>{dayjs(date).format('MM-DD')}</span>
                    <span className="archive-date-week">{['周日', '周一', '周二', '周三', '周四', '周五', '周六'][dayjs(date).day()]}</span>
                    <span className="archive-date-count">{items.length} 段</span>
                  </div>
                  {items.map((c) => {
                    const active = current?.id === c.id
                    return (
                      <div
                        key={c.id}
                        className={`archive-item ${active ? 'active' : ''}`}
                        onClick={() => setCurrent(c)}
                      >
                        <div className="archive-thumb">
                          {c.snap_url ? (
                            <img
                              src={withToken(c.snap_url.startsWith('http') ? c.snap_url : `/api/v1/snapshot/${c.snap_url}`)}
                              alt=""
                              onError={(e) => { (e.target as HTMLImageElement).style.visibility = 'hidden' }}
                            />
                          ) : <VideoCameraOutlined style={{ color: '#bfbfbf' }} />}
                          {c.is_alert && <span className="archive-alert-dot" />}
                        </div>
                        <div className="archive-meta">
                          <div className="archive-time">
                            {dayjs(c.start_time).format('HH:mm:ss')} - {dayjs(c.end_time).format('HH:mm:ss')}
                          </div>
                          <div className="archive-sub">
                            <span>{streamName(c.stream_id)}</span>
                            <span>·</span>
                            <span>{fmtDuration(c.duration_sec)}</span>
                            <span>·</span>
                            <span>{(c.size_bytes / 1024 / 1024).toFixed(1)} MB</span>
                          </div>
                        </div>
                        <PlayCircleOutlined className="archive-play" />
                      </div>
                    )
                  })}
                </div>
              ))
            )}
          </Card>
        </Col>

        {/* 右：时间轴回放 */}
        <Col xs={24} lg={15} xl={16}>
          <Card
            size="small"
            title={
              current ? (
                <Space size={8} wrap>
                  <ClockCircleOutlined />
                  <span>{dayjs(current.start_time).format('YYYY-MM-DD HH:mm:ss')}</span>
                  <Tag>{streamName(current.stream_id)}</Tag>
                  {current.is_alert && <Tag color="red">告警片段</Tag>}
                </Space>
              ) : '时间轴回放'
            }
            extra={current && (
              <Space size={8}>
                <span style={{ fontSize: 12, color: '#8c8c8c' }}>
                  {playMode === 'direct' ? '云盘直链秒开' : '预拉取回源'}
                </span>
              </Space>
            )}
          >
            {current ? (
              <>
                <div className="player-wrap">
                  {playURL ? (
                    <video
                      ref={videoRef}
                      src={withToken(playURL)}
                      controls
                      autoPlay
                      onTimeUpdate={(e) => setProgress((e.currentTarget.currentTime || 0) / (current.duration_sec || 1))}
                      onEnded={() => setProgress(1)}
                    />
                  ) : (
                    <div style={{ width: '100%', height: '100%', display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                      <Spin />
                    </div>
                  )}
                </div>

                {/* 叠加在时间轴上的筛选条件 */}
                <div className="timeline-filters">
                  <Segmented
                    size="small"
                    value={markerType}
                    onChange={(v) => setMarkerType(String(v))}
                    options={eventTypes.map((e) => ({ value: e.value, label: e.label }))}
                  />
                  <Space size={6} style={{ marginLeft: 'auto' }}>
                    <span style={{ fontSize: 12, color: '#8c8c8c' }}>仅告警标记</span>
                    <Switch size="small" checked={markerAlertOnly} onChange={setMarkerAlertOnly} />
                  </Space>
                </div>

                <div className="timeline-wrap">
                  <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, color: '#888', marginBottom: 4 }}>
                    <span>{dayjs(current.start_time).format('HH:mm:ss')}</span>
                    <span>{dayjs(current.end_time).format('HH:mm:ss')}（{fmtDuration(current.duration_sec)}）</span>
                  </div>
                  <div className="timeline-bar-wrap">
                    {(() => {
                      const f = spriteFrame()
                      return f ? (
                        <div className="timeline-preview" style={{
                          left: `${Math.min(Math.max(hoverRatio * 100, 8), 92)}%`,
                          width: f.w, height: f.h,
                          backgroundImage: `url(${f.bg})`,
                          backgroundPosition: f.pos,
                          backgroundSize: f.size,
                        }} />
                      ) : null
                    })()}
                    <div
                      className="timeline-bar"
                      onClick={onTimelineClick}
                      onMouseMove={(e) => {
                        const rect = e.currentTarget.getBoundingClientRect()
                        const ratio = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width))
                        setHoverRatio(ratio)
                        setHoverTime(ratio * current.duration_sec)
                      }}
                      onMouseLeave={() => setHoverTime(null)}
                    >
                      <div className="timeline-fill" style={{ width: `${Math.min(progress * 100, 100)}%` }} />
                      {visibleEvents.map((ev, i) => (
                        <div
                          key={i}
                          className="timeline-marker"
                          style={{
                            left: `${Math.min((ev.clip_offset / (current.duration_sec || 1)) * 100, 99.5)}%`,
                            background: markerColor[ev.type] || '#8c8c8c',
                            width: 1.5,
                          }}
                          title={`${ev.label || ev.type} @ ${dayjs(current.start_time).add(ev.clip_offset, 'second').format('HH:mm:ss')}`}
                        />
                      ))}
                    </div>
                  </div>
                  {hoverTime !== null && (
                    <div style={{ fontSize: 12, color: '#1677ff', marginTop: 4 }}>
                      指向 {dayjs(current.start_time).add(hoverTime, 'second').format('HH:mm:ss')}（第 {hoverTime.toFixed(1)} 秒）
                    </div>
                  )}
                </div>

                <div className="event-list">
                  <div className="event-list-title">
                    本段时间内的分析事件 {visibleEvents.length > 0 && <span>（点击可跳转）</span>}
                  </div>
                  {visibleEvents.length === 0 ? (
                    <div style={{ color: '#bfbfbf', fontSize: 12, padding: '8px 0' }}>没有符合筛选条件的事件</div>
                  ) : (
                    <Space wrap size={8}>
                      {visibleEvents.map((ev, i) => (
                        <Badge key={i} color={markerColor[ev.type] || '#8c8c8c'}>
                          <div className="event-chip" onClick={() => seekTo(ev.clip_offset / (current.duration_sec || 1))}>
                            <span style={{ color: markerColor[ev.type] || '#8c8c8c' }}>{ev.label || ev.type}</span>
                            <span style={{ color: '#8c8c8c' }}>{dayjs(current.start_time).add(ev.clip_offset, 'second').format('HH:mm:ss')}</span>
                          </div>
                        </Badge>
                      ))}
                    </Space>
                  )}
                </div>

                {current.cloud_path && (
                  <div style={{ marginTop: 10, fontSize: 12, color: '#8c8c8c' }}>
                    <CloudDownloadOutlined style={{ marginRight: 4 }} />
                    云盘文件：{current.cloud_path}
                    {current.segment_count ? ` · ${current.segment_count} 个切片合成` : ''}
                  </div>
                )}
              </>
            ) : (
              <Empty description="从左侧选择一段已归档视频开始回放" style={{ padding: '60px 0' }} />
            )}
          </Card>
        </Col>
      </Row>
    </div>
  )
}
