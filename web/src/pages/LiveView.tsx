import { useEffect, useRef, useState } from 'react'
import { Row, Col, Select, Button, Empty, Spin, Segmented, message } from 'antd'
import { ReloadOutlined, AppstoreOutlined, UnorderedListOutlined } from '@ant-design/icons'
import api, { Stream } from '../api/client'
import flvjs from 'flv.js'
import hls from 'hls.js'

const { Option } = Select

export default function LiveView() {
  const [streams, setStreams] = useState<Stream[]>([])
  const [loading, setLoading] = useState(true)
  const [schema, setSchema] = useState('flv')
  const [cols, setCols] = useState(2)
  const playersRef = useRef<Map<string, any>>(new Map())

  const loadStreams = async () => {
    setLoading(true)
    try {
      const data: any = await api.get('/streams?status=online')
      setStreams(data || [])
    } finally { setLoading(false) }
  }

  useEffect(() => { loadStreams(); return () => { playersRef.current.forEach((p) => p?.destroy?.()) } }, [])

  return (
    <div>
      <div className="page-header">
        <h1 className="page-title">实时预览</h1>
        <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
          <Segmented options={[{ label: 'FLV', value: 'flv' }, { label: 'HLS', value: 'hls' }]} value={schema} onChange={setSchema} />
          <Button icon={<AppstoreOutlined />} onClick={() => setCols(cols === 2 ? 3 : 2)}>{cols} 列</Button>
          <Button icon={<ReloadOutlined />} onClick={loadStreams}>刷新</Button>
        </div>
      </div>
      {loading ? <Spin size="large" /> : streams.length === 0 ? (
        <Empty description="暂无在线流，请先在流管理中同步 ZLM 流列表" />
      ) : (
        <div className="live-grid" style={{ gridTemplateColumns: `repeat(${cols}, 1fr)` }}>
          {streams.map((s) => (
            <LiveCell key={s.id} stream={s} schema={schema} playersRef={playersRef} />
          ))}
        </div>
      )}
    </div>
  )
}

function LiveCell({ stream, schema, playersRef }: { stream: Stream; schema: string; playersRef: React.MutableRefObject<Map<string, any>> }) {
  const videoRef = useRef<HTMLVideoElement>(null)
  const [url, setUrl] = useState<string>('')

  useEffect(() => {
    api.get('/streams/play-url', { params: { app: stream.app, stream: stream.stream_id, schema } })
      .then((r: any) => setUrl(r.url)).catch(() => {})
  }, [stream.app, stream.stream_id, schema])

  useEffect(() => {
    if (!url || !videoRef.current) return
    const video = videoRef.current
    let player: any = null
    if (schema === 'flv' && flvjs.isSupported()) {
      player = flvjs.createPlayer({ type: 'flv', url, isLive: true }, { enableWorker: true, lazyLoadMaxDuration: 10 })
      player.attachMediaElement(video)
      player.load(); player.play().catch(() => {})
    } else if (schema === 'hls' && hls.isSupported()) {
      player = new hls(); player.loadSource(url); player.attachMedia(video)
    } else if (video.canPlayType('application/vnd.apple.mpegurl')) {
      video.src = url; video.play().catch(() => {})
    }
    playersRef.current.set(stream.id, player)
    return () => { player?.destroy?.(); playersRef.current.delete(stream.id) }
  }, [url, schema])

  return (
    <div className="live-cell">
      <video ref={videoRef} muted autoPlay controls playsInline />
      <div className="overlay">
        <span className="tag">{stream.name}</span>
        <span className="tag" style={{ background: 'rgba(82,196,26,.8)' }}>LIVE</span>
      </div>
    </div>
  )
}
