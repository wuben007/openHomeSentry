import { useEffect, useState } from 'react'
import { Row, Col, Card, Table, Statistic, DatePicker } from 'antd'
import dayjs from 'dayjs'
import api from '../api/client'

export default function StorageUsage() {
  const [usage, setUsage] = useState<any[]>([])
  const [streams, setStreams] = useState<any[]>([])

  useEffect(() => {
    api.get('/storage/usage').then((r: any) => setUsage(r || [])).catch(() => {})
    api.get('/streams').then((r: any) => setStreams(r || [])).catch(() => {})
  }, [])

  const totalBytes = usage.reduce((s, u) => s + (u.bytes || 0), 0)
  const totalClips = usage.reduce((s, u) => s + (u.clip_count || 0), 0)
  const nameOf = (id: string) => streams.find((s) => s.id === id)?.name || id.slice(0, 8)

  return (
    <div>
      <div className="page-header"><h1 className="page-title">存储用量</h1></div>
      <Row gutter={16} style={{ marginBottom: 16 }}>
        <Col span={8}><Card><Statistic title="总存储量" value={(totalBytes / 1024 / 1024 / 1024).toFixed(2)} suffix="GB" /></Card></Col>
        <Col span={8}><Card><Statistic title="录像切片数" value={totalClips} suffix="个" /></Card></Col>
        <Col span={8}><Card><Statistic title="统计天数" value={new Set(usage.map((u) => u.date)).size} suffix="天" /></Card></Col>
      </Row>
      <Table dataSource={usage} rowKey={(r) => r.stream_id + r.date} size="small" pagination={{ pageSize: 30 }}
        columns={[
          { title: '日期', dataIndex: 'date', key: 'date', render: (v: string) => dayjs(v).format('YYYY-MM-DD') },
          { title: '视频流', dataIndex: 'stream_id', key: 'stream_id', render: (v: string) => nameOf(v) },
          { title: '存储量', dataIndex: 'bytes', key: 'bytes', render: (v: number) => `${(v / 1024 / 1024).toFixed(1)} MB` },
          { title: '切片数', dataIndex: 'clip_count', key: 'clip_count' },
        ]} />
    </div>
  )
}
