import { useEffect, useRef, useState } from 'react'
import { Button, Empty, Spin, Segmented } from 'antd'
import { ReloadOutlined, AppstoreOutlined } from '@ant-design/icons'
import api, { Stream } from '../api/client'
import mpegts from 'mpegts.js'
import hls from 'hls.js'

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
          <Segmented options={[{ label: 'FLV', value: 'flv' }, { label: 'HLS', value: 'hls' }]} value={schema} onChange={(v) => setSchema(v as string)} />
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
  const [err, setErr] = useState<string>('')
  const [playing, setPlaying] = useState(false)

  useEffect(() => {
    setErr('')
    setPlaying(false)
    api.get('/streams/play-url', { params: { app: stream.app, stream: stream.stream_id, schema } })
      .then((r: any) => setUrl(r.url))
      .catch((e: any) => setErr('获取播放地址失败：' + (e?.message || e)))
  }, [stream.app, stream.stream_id, schema])

  useEffect(() => {
    if (!url || !videoRef.current) return
    const video = videoRef.current
    let player: any = null
    let disposed = false
    let poll = 0
    let watchdog = 0
    const fail = (msg: string) => { if (!disposed) setErr(msg) }

    // 判断「是否真的出画面」以 video 元素状态为准，而不是只依赖 'playing' 事件：
    // 起播很快时 'playing' 可能在监听器挂上之前就派发完了，遮罩便永远撤不掉、
    // 表现就是「一直转圈没画面」。所以这里叠加轮询兜底。
    const markPlaying = () => {
      if (disposed) return
      if (video.readyState >= 2 && !video.paused && video.currentTime > 0) {
        setPlaying(true)
        setErr('')
      }
    }
    const onPlaying = () => { setPlaying(true); setErr('') }
    const onWaiting = () => setPlaying(false)
    video.addEventListener('playing', onPlaying)
    video.addEventListener('timeupdate', markPlaying)
    video.addEventListener('waiting', onWaiting)
    poll = window.setInterval(markPlaying, 1000)
    // 12s 还没出画面就不要无限转圈，直接告诉用户卡在哪一步。
    watchdog = window.setTimeout(() => {
      if (disposed) return
      if (video.readyState < 2) fail('已连上流，但 12 秒内没有收到视频数据，请检查采集端是否在推流')
    }, 12000)

    const hlsUrl = url.replace(/\.live\.flv$/, '/hls.m3u8')

    // HLS 兜底：FLV 不可用或失败时自动切换，避免界面一直转圈。
    const useHls = () => {
      if (disposed) return
      if (hls.isSupported()) {
        const h = new hls({ lowLatencyMode: false })
        h.loadSource(hlsUrl)
        h.attachMedia(video)
        h.on(hls.Events.ERROR, (_e: any, data: any) => {
          // 网络/媒体错误先由 hls.js 自行恢复，只有致命错误才提示用户。
          if (data?.fatal) fail('HLS 播放失败：' + (data?.details || '未知错误'))
        })
        player = h
        playersRef.current.set(stream.id, h)
      } else if (video.canPlayType('application/vnd.apple.mpegurl')) {
        video.src = hlsUrl
        video.play().catch(() => fail('浏览器阻止了自动播放，请点击画面播放'))
      } else {
        fail('当前浏览器不支持 FLV/HLS 播放')
      }
    }

    if (schema === 'flv' && mpegts.isSupported()) {
      // 用 mpegts.js（flv.js 的维护分支）。flv.js 1.6.2 经 Vite 打包后
      // 会在 _inherits 处抛 "Class extends value undefined"，播放器建不起来、
      // 表现就是一直转圈没有画面。
      const p = mpegts.createPlayer(
        { type: 'flv', isLive: true, url },
        {
          enableWorker: true,
          enableStashBuffer: false,
          lazyLoad: false,
          liveBufferLatencyChasing: true,
          liveBufferLatencyMaxLatency: 1.5,
          liveBufferLatencyMinRemain: 0.3,
        },
      )
      p.attachMediaElement(video)
      p.on(mpegts.Events.ERROR, (type: string, detail: string) => {
        console.warn('[mpegts] error', type, detail)
        // 网络类错误（流不存在 / 跨域 / 连接被拒）直接换成 HLS 再试一次，
        // 只有 HLS 也起不来才把错误抛给用户。
        if (type === 'NetworkError' || type === 'MediaError') {
          try { p.destroy() } catch { /* ignore */ }
          player = null
          useHls()
          return
        }
        fail('FLV 播放失败：' + detail)
      })
      p.on(mpegts.Events.MEDIA_INFO, (info: any) => {
        if (!info?.width) fail('流已连上但没有视频数据，请检查采集端是否在推流')
      })
      try { p.load(); p.play()?.catch?.(() => fail('浏览器阻止了自动播放，请点击画面播放')) } catch (e: any) { fail('FLV 初始化失败：' + e?.message) }
      player = p
    } else if (schema === 'hls') {
      useHls()
    } else {
      useHls()
    }

    playersRef.current.set(stream.id, player)
    return () => {
      disposed = true
      window.clearInterval(poll)
      window.clearTimeout(watchdog)
      video.removeEventListener('playing', onPlaying)
      video.removeEventListener('timeupdate', markPlaying)
      video.removeEventListener('waiting', onWaiting)
      try { player?.destroy?.() } catch { /* ignore */ }
      playersRef.current.delete(stream.id)
    }
  }, [url, schema])

  return (
    <div className="live-cell">
      <video
        ref={videoRef}
        muted
        autoPlay
        controls
        playsInline
        onClick={() => { const v = videoRef.current; if (v?.paused) v.play().catch(() => {}) }}
      />
      <div className="overlay">
        <span className="tag">{stream.name}</span>
        <span className="tag" style={{ background: 'rgba(82,196,26,.8)' }}>LIVE</span>
      </div>
      {err && <div className="player-error">{err}</div>}
      {!err && !playing && <div className="player-spin"><Spin /></div>}
    </div>
  )
}
