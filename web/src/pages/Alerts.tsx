import { useEffect, useState } from 'react'
import { Table, Tag, Button, Select, Space, Modal, Descriptions, Image, Badge, message } from 'antd'
import dayjs from 'dayjs'
import api, { withToken, Alert } from '../api/client'

const levelColors: Record<string, string> = { info: 'blue', warning: 'orange', critical: 'red' }
const statusColors: Record<string, string> = { pending: 'red', confirmed: 'orange', resolved: 'green', ignored: 'default' }
const statusLabels: Record<string, string> = { pending: '待处理', confirmed: '已确认', resolved: '已解决', ignored: '已忽略' }

export default function Alerts() {
  const [alerts, setAlerts] = useState<Alert[]>([])
  const [status, setStatus] = useState('')
  const [level, setLevel] = useState('')
  const [detail, setDetail] = useState<Alert | null>(null)
  const [loading, setLoading] = useState(false)

  const load = async () => {
    setLoading(true)
    try {
      const r: any = await api.get('/alerts', { params: { status, level, size: 200 } })
      setAlerts(r.items || [])
    } finally { setLoading(false) }
  }

  useEffect(() => { load() }, [status, level])

  const handle = async (id: string, newStatus: string) => {
    await api.put(`/alerts/${id}/handle`, { status: newStatus })
    message.success('已更新')
    load()
    setDetail(null)
  }

  const columns = [
    { title: '时间', dataIndex: 'event_time', key: 'event_time', render: (v: string) => dayjs(v).format('MM-DD HH:mm:ss'), sorter: (a: Alert, b: Alert) => dayjs(a.event_time).unix() - dayjs(b.event_time).unix(), defaultSortOrder: 'descend' as const },
    { title: '级别', dataIndex: 'level', key: 'level', render: (v: string) => <Tag color={levelColors[v]}>{v === 'critical' ? '严重' : v === 'warning' ? '警告' : '提示'}</Tag> },
    { title: '标题', dataIndex: 'title', key: 'title' },
    { title: '内容', dataIndex: 'content', key: 'content', ellipsis: true },
    { title: '区域', dataIndex: 'zone', key: 'zone', render: (v: string) => <Tag color={v === 'internal' ? 'blue' : 'green'}>{v === 'internal' ? '内网' : '公网'}</Tag> },
    { title: '状态', dataIndex: 'status', key: 'status', render: (v: string) => <Tag color={statusColors[v]}>{statusLabels[v]}</Tag> },
    { title: '操作', key: 'action', render: (_: any, r: Alert) => <Space>
      <Button type="link" size="small" onClick={() => setDetail(r)}>详情</Button>
      {r.status === 'pending' && <Button type="link" size="small" onClick={() => handle(r.id, 'confirmed')}>确认</Button>}
      {(r.status === 'pending' || r.status === 'confirmed') && <Button type="link" size="small" onClick={() => handle(r.id, 'resolved')}>解决</Button>}
    </Space> },
  ]

  return (
    <div>
      <div className="page-header">
        <h1 className="page-title">告警中心</h1>
        <Space>
          <Badge count={alerts.filter((a) => a.status === 'pending').length} />
          <Select placeholder="状态" allowClear style={{ width: 120 }} value={status || undefined} onChange={(v) => setStatus(v || '')}
            options={[{ value: 'pending', label: '待处理' }, { value: 'confirmed', label: '已确认' }, { value: 'resolved', label: '已解决' }, { value: 'ignored', label: '已忽略' }]} />
          <Select placeholder="级别" allowClear style={{ width: 120 }} value={level || undefined} onChange={(v) => setLevel(v || '')}
            options={[{ value: 'critical', label: '严重' }, { value: 'warning', label: '警告' }, { value: 'info', label: '提示' }]} />
          <Button onClick={load}>刷新</Button>
        </Space>
      </div>
      <Table dataSource={alerts} columns={columns as any} rowKey="id" loading={loading} pagination={{ pageSize: 20 }} scroll={{ x: 900 }} />

      <Modal open={!!detail} onCancel={() => setDetail(null)} footer={null} title="告警详情" width={700}>
        {detail && <Descriptions column={1} bordered size="small">
          <Descriptions.Item label="标题">{detail.title}</Descriptions.Item>
          <Descriptions.Item label="时间">{dayjs(detail.event_time).format('YYYY-MM-DD HH:mm:ss')}</Descriptions.Item>
          <Descriptions.Item label="级别"><Tag color={levelColors[detail.level]}>{detail.level}</Tag></Descriptions.Item>
          <Descriptions.Item label="内容">{detail.content}</Descriptions.Item>
          <Descriptions.Item label="区域">{detail.zone === 'internal' ? '内网' : '公网'}</Descriptions.Item>
          <Descriptions.Item label="状态"><Tag color={statusColors[detail.status]}>{statusLabels[detail.status]}</Tag></Descriptions.Item>
          {detail.snapshot_url && <Descriptions.Item label="截图">
            <Image
              src={withToken(detail.snapshot_url.startsWith('http') ? detail.snapshot_url : `/api/v1/snapshot/${detail.snapshot_url}`)}
              width={300} style={{ maxHeight: 200, objectFit: 'contain' }}
            />
          </Descriptions.Item>}
        </Descriptions>}
      </Modal>
    </div>
  )
}
