import { useEffect, useMemo, useRef, useState } from 'react'
import { Row, Col, Select, DatePicker, Button, Table, Tag, Card, Spin, Empty, Segmented, Slider, message } from 'antd'
import dayjs, { Dayjs } from 'dayjs'
import api, { withToken, Clip, Stream } from '../api/client'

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

export default function Playback() {
  const [streams, setStreams] = useState<Stream[]>([])
  const [streamID, setStreamID] = useState<string>('')
  const [eventType, setEventType] = useState<string>('')
  const [date, setDate] = useState<Dayjs | null>(dayjs())
  const [clips, setClips] = useState<Clip[]>([])
  const [calendar, setCalendar] = useState<any[]>([])
  const [loading, setLoading] = useState(false)
  const [current, setCurrent] = useState<Clip | null>(null)
  const [playURL, setPlayURL] = useState('')
  const [playMode, setPlayMode] = useState('')
  const [progress, setProgress] = useState(0)
  const [events, setEvents] = useState<any[]>([])
  const [hoverTime, setHoverTime] = useState<number | null>(null)
  const [hoverRatio, setHoverRatio] = useState(0)
  const videoRef = useRef<HTMLVideoElement>(null)

  // 根据 hover 时间点计算雪碧图中对应帧的裁剪位置
  const spriteFrame = () => {
    if (!current?.sprite_url || !current.sprite_frames || hoverTime === null) return null
    const interval = current.sprite_interval || (current.duration_sec / current.sprite_frames)
    const idx = Math.min(current.sprite_frames - 1, Math.max(0, Math.floor(hoverTime / interval)))
    const cols = current.sprite_cols || 4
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

  useEffect(() => {
    api.get('/streams').then((r: any) => {
      const list: Stream[] = r || []
      setStreams(list)
      // 自动选中：优先有开启录像的流，否则第一个
      // 否则用户不手动选流时 streamID 为空，loadClips 直接 return，页面永远是空列表
      setStreamID((prev) => {
        if (prev) return prev
        if (!list.length) return ''
        const rec = list.find((s: any) => s.record_enabled)
        return (rec || list[0]).id
      })
    }).catch(() => {})
  }, [])

  useEffect(() => {
    if (!streamID) return
    api.get('/clips/calendar', { params: { stream_id: streamID, days: 30 } }).then((r: any) => setCalendar(r || [])).catch(() => {})
  }, [streamID])

  const loadClips = async () => {
    if (!streamID) { message.info('请先选择视频流'); return }
    setLoading(true)
    try {
      const start = (date || dayjs()).startOf('day').toISOString()
      const end = (date || dayjs()).endOf('day').toISOString()
      const r: any = await api.get('/clips', { params: { stream_id: streamID, event_type: eventType, start, end, size: 100 } })
      setClips(r.items || [])
    } finally { setLoading(false) }
  }

  useEffect(() => { if (streamID) loadClips() }, [streamID, eventType, date])

  const playClip = async (clip: Clip) => {
    setCurrent(clip)
    const r: any = await api.get(`/clips/${clip.id}/play`)
    setPlayURL(r.url); setPlayMode(r.mode)
    const evs: any = await api.get(`/clips/${clip.id}/events`)
    setEvents(evs || [])
    setProgress(0)
  }

  const onTimelineClick = (e: React.MouseEvent<HTMLDivElement>) => {
    if (!current || !videoRef.current) return
    const rect = e.currentTarget.getBoundingClientRect()
    const ratio = (e.clientX - rect.left) / rect.width
    setProgress(ratio)
    videoRef.current.currentTime = ratio * current.duration_sec
    videoRef.current.play().catch(() => {})
  }

  const columns = [
    { title: '预览', dataIndex: 'snap_url', key: 'snap_url', width: 70,
      render: (v: string) => v ? <img
        src={withToken(v.startsWith('http') ? v : `/api/v1/snapshot/${v}`)}
        alt="preview" style={{ width: 56, height: 34, objectFit: 'cover', borderRadius: 3, background: '#000' }}
        onError={(e) => { (e.target as HTMLImageElement).style.display = 'none' }}
      /> : <div style={{ width: 56, height: 34, background: '#222', borderRadius: 3 }} /> },
    { title: '开始时间', dataIndex: 'start_time', key: 'start_time', render: (v: string) => dayjs(v).format('HH:mm:ss') },
    { title: '时长', dataIndex: 'duration_sec', key: 'duration_sec', render: (v: number) => `${v}s` },
    { title: '大小', dataIndex: 'size_bytes', key: 'size_bytes', render: (v: number) => `${(v/1024/1024).toFixed(1)} MB` },
    { title: '类型', dataIndex: 'is_alert', key: 'is_alert', render: (v: boolean) => v ? <Tag color="red">告警</Tag> : <Tag>普通</Tag> },
    { title: '操作', key: 'action', render: (_: any, r: Clip) => <Button type="link" onClick={() => playClip(r)}>播放</Button> },
  ]

  return (
    <div>
      <div className="page-header"><h1 className="page-title">录像回放</h1></div>
      <Row gutter={16}>
        <Col span={16}>
          <Card size="small" title={current ? `${dayjs(current.start_time).format('YYYY-MM-DD HH:mm:ss')} 片段` : '播放器'}>
            {current && playURL ? (
              <>
                <div className="player-wrap">
                  <video ref={videoRef} src={withToken(playURL)} controls autoPlay style={{ width: '100%', height: '100%' }}
                    onTimeUpdate={(e) => setProgress((e.currentTarget.currentTime || 0) / (current.duration_sec || 1))} />
                </div>
                <div className="timeline-wrap">
                  <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, color: '#888', marginBottom: 4 }}>
                    <span>{dayjs(current.start_time).format('HH:mm:ss')}</span>
                    <span>{dayjs(current.end_time).format('HH:mm:ss')}</span>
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
                    <div className="timeline-bar" onClick={onTimelineClick}
                      onMouseMove={(e) => {
                        const rect = e.currentTarget.getBoundingClientRect()
                        const ratio = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width))
                        setHoverRatio(ratio)
                        setHoverTime(ratio * current.duration_sec)
                      }}
                      onMouseLeave={() => setHoverTime(null)}>
                      <div className="timeline-fill" style={{ width: `${Math.min(progress*100,100)}%` }} />
                      {events.map((ev, i) => (
                        <div key={i} className={`timeline-marker ${ev.type}`}
                          style={{ left: `${Math.min((ev.clip_offset / current.duration_sec)*100, 99.5)}%` }}
                          title={`${ev.label} @ ${ev.clip_offset.toFixed(1)}s`} />
                      ))}
                    </div>
                  </div>
                  {hoverTime !== null && (
                    <div style={{ fontSize: 12, color: '#1677ff', marginTop: 4 }}>
                      指向 {hoverTime.toFixed(1)}s · {dayjs(current.start_time).add(hoverTime, 'second').format('HH:mm:ss')}
                    </div>
                  )}
                  <div style={{ fontSize: 12, color: '#888', marginTop: 6 }}>
                    播放模式：{playMode === 'direct' ? '直链边下边播（秒开）' : '预拉取回源（首帧约几秒）'}
                    <span style={{ marginLeft: 16 }}>
                      <Tag color="orange">移动</Tag><Tag color="green">人形</Tag><Tag color="red">区域</Tag><Tag color="purple">连续</Tag><Tag color="blue">家人</Tag><Tag color="magenta">陌生人</Tag>
                    </span>
                  </div>
                </div>
              </>
            ) : <Empty description="从右侧列表选择一个录像片段开始播放" />}
          </Card>
        </Col>
        <Col span={8}>
          <Card size="small" title="检索条件" style={{ marginBottom: 16 }}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              <Select placeholder="选择视频流" value={streamID || undefined} onChange={setStreamID} allowClear>
                {streams.map((s) => <Select.Option key={s.id} value={s.id}>{s.name}</Select.Option>)}
              </Select>
              <DatePicker value={date} onChange={setDate} style={{ width: '100%' }} />
              <Select placeholder="事件类型" value={eventType} onChange={setEventType} options={eventTypes} />
              <Button type="primary" onClick={loadClips}>查询</Button>
            </div>
          </Card>
          <Card size="small" title="日期日历（近30天）" style={{ marginBottom: 16 }}>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(6, 1fr)', gap: 4 }}>
              {calendar.map((d) => (
                <div key={d.date} className={`calendar-cell ${d.clips > 0 ? 'has-data' : ''}`}
                  onClick={() => d.clips > 0 && setDate(dayjs(d.date))} title={`${d.clips} 个片段, ${d.events} 个事件`}>
                  <div style={{ fontSize: 11 }}>{dayjs(d.date).format('MM-DD')}</div>
                  {d.events > 0 && <div style={{ fontSize: 10, color: '#ff4d4f' }}>●{d.events}</div>}
                </div>
              ))}
              {calendar.length === 0 && <div style={{ gridColumn: '1/-1', color: '#999', fontSize: 12 }}>选择流后显示</div>}
            </div>
          </Card>
          <Card size="small" title={`录像片段 (${clips.length})`}>
            {loading ? <Spin /> : <Table dataSource={clips} columns={columns as any} size="small" pagination={false} rowKey="id" scroll={{ y: 260 }} />}
          </Card>
        </Col>
      </Row>
    </div>
  )
}
