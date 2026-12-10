import { useEffect, useState } from 'react'
import { Table, Tag, Select, DatePicker, Button, Space } from 'antd'
import dayjs from 'dayjs'
import api from '../api/client'

export default function Events() {
  const [events, setEvents] = useState<any[]>([])
  const [type, setType] = useState('')
  const [range, setRange] = useState<any[]>([])

  const load = async () => {
    const params: any = {}
    if (type) params.type = type
    if (range?.length === 2) { params.start = range[0].toISOString(); params.end = range[1].toISOString() }
    const r: any = await api.get('/events', { params })
    setEvents(r || [])
  }

  useEffect(() => { load() }, [type, range])

  const typeLabels: Record<string, string> = { motion: '移动', person: '人形', vehicle: '车辆', region: '区域入侵', line: '越界', continuous: '连续', face_known: '识别到家人', face_unknown: '发现陌生人' }
  const typeColors: Record<string, string> = { motion: 'orange', person: 'green', vehicle: 'blue', region: 'red', line: 'red', continuous: 'purple', face_known: 'blue', face_unknown: 'magenta' }

  return (
    <div>
      <div className="page-header">
        <h1 className="page-title">事件记录</h1>
        <Space>
          <Select placeholder="事件类型" allowClear style={{ width: 140 }} value={type || undefined} onChange={(v) => setType(v || '')}
            options={Object.entries(typeLabels).map(([value, label]) => ({ value, label }))} />
          <DatePicker.RangePicker value={range as any} onChange={(v) => setRange(v ? [v[0], v[1]] : [])} />
          <Button onClick={load}>刷新</Button>
        </Space>
      </div>
      <Table dataSource={events} rowKey="id" size="small" pagination={{ pageSize: 30 }} scroll={{ x: 900 }}
        columns={[
          { title: '时间', dataIndex: 'event_time', key: 'event_time', render: (v: string) => dayjs(v).format('MM-DD HH:mm:ss') },
          { title: '类型', dataIndex: 'type', key: 'type', render: (v: string) => <Tag color={typeColors[v] || 'default'}>{typeLabels[v] || v}</Tag> },
          { title: '标签', dataIndex: 'label', key: 'label' },
          { title: '置信度', dataIndex: 'confidence', key: 'confidence', render: (v: number) => `${(v * 100).toFixed(0)}%` },
          { title: '位置', dataIndex: 'bbox', key: 'bbox', render: (v: string) => v || '-' },
        ]} />
    </div>
  )
}
