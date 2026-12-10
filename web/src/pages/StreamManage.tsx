import { useEffect, useState } from 'react'
import { Table, Button, Space, Tag, Modal, Form, Input, InputNumber, Switch, Select, message, Popconfirm } from 'antd'
import dayjs from 'dayjs'
import api, { Stream } from '../api/client'
import { useAuth } from '../stores/auth'

export default function StreamManage() {
  const [streams, setStreams] = useState<Stream[]>([])
  const [loading, setLoading] = useState(false)
  const [modal, setModal] = useState(false)
  const [editing, setEditing] = useState<Stream | null>(null)
  const [form] = Form.useForm()
  const { user } = useAuth()
  const canEdit = user?.role === 'admin' || user?.role === 'operator'
  const isInternal = user?.zone === 'internal'

  const load = async () => {
    setLoading(true)
    try { const r: any = await api.get('/streams'); setStreams(r || []) } finally { setLoading(false) }
  }
  useEffect(() => { load() }, [])

  const sync = async () => {
    try { const r: any = await api.post('/streams/sync'); message.success(`同步完成，新增 ${r.synced} 条流`); load() }
    catch (e: any) { message.error(e?.response?.data?.error || '同步失败') }
  }

  const save = async () => {
    const values = await form.validateFields()
    if (editing) await api.put(`/streams/${editing.id}`, values)
    else await api.post('/streams', values)
    message.success('保存成功'); setModal(false); load()
  }

  const edit = (s: Stream) => { setEditing(s); form.setFieldsValue(s); setModal(true) }

  const columns = [
    { title: '名称', dataIndex: 'name', key: 'name' },
    { title: '流 ID', dataIndex: 'stream_id', key: 'stream_id', render: (v: string, r: Stream) => `${r.app}/${v}` },
    { title: '区域', dataIndex: 'zone', key: 'zone', render: (v: string) => <Tag color={v === 'internal' ? 'blue' : 'green'}>{v === 'internal' ? '内网' : '公网'}</Tag> },
    { title: '状态', dataIndex: 'status', key: 'status', render: (v: string) => <Tag color={v === 'online' ? 'success' : 'default'}>{v === 'online' ? '在线' : '离线'}</Tag> },
    { title: '存储', dataIndex: 'record_enabled', key: 'record_enabled', render: (v: boolean) => v ? <Tag color="green">开启</Tag> : <Tag>关闭</Tag> },
    { title: '保留天数', dataIndex: 'retention_days', key: 'retention_days' },
    { title: '分析', dataIndex: 'analysis_enabled', key: 'analysis_enabled', render: (v: boolean) => v ? <Tag color="blue">开启</Tag> : <Tag>关闭</Tag> },
    { title: '切片', dataIndex: 'clip_duration_sec', key: 'clip_duration_sec', render: (v: number) => `${v}s` },
    { title: '操作', key: 'action', render: (_: any, r: Stream) => canEdit && isInternal ? <Space>
      <Button type="link" size="small" onClick={() => edit(r)}>配置</Button>
      <Popconfirm title="确定删除？" onConfirm={async () => { await api.delete(`/streams/${r.id}`); message.success('已删除'); load() }}>
        <Button type="link" size="small" danger>删除</Button>
      </Popconfirm>
    </Space> : '-' },
  ]

  return (
    <div>
      <div className="page-header">
        <h1 className="page-title">流管理</h1>
        <Space>
          {canEdit && isInternal && <Button type="primary" onClick={sync}>同步 ZLM 流</Button>}
          {canEdit && isInternal && <Button onClick={() => { setEditing(null); form.resetFields(); setModal(true) }}>新增流</Button>}
          <Button onClick={load}>刷新</Button>
        </Space>
      </div>
      <Table dataSource={streams} columns={columns as any} rowKey="id" loading={loading} pagination={{ pageSize: 20 }} scroll={{ x: 1100 }} />

      <Modal open={modal} onCancel={() => setModal(false)} onOk={save} title={editing ? '配置视频流' : '新增视频流'} width={600} okText="保存">
        <Form form={form} layout="vertical" initialValues={{ record_enabled: false, analysis_enabled: false, retention_days: 30, clip_duration_sec: 120, alert_retention_days: 90, motion_enabled: true, object_enabled: true }}>
          <Form.Item name="name" label="名称" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item name="app" label="应用名 (app)" rules={[{ required: true }]}><Input placeholder="live" /></Form.Item>
          <Form.Item name="stream_id" label="流 ID" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item name="origin_url" label="拉流源地址（可选，用于添加代理）"><Input placeholder="rtsp://..." /></Form.Item>
          <Form.Item name="record_enabled" label="是否存储录像" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name="retention_days" label="录像保留天数"><InputNumber min={1} max={3650} style={{ width: '100%' }} /></Form.Item>
          <Form.Item name="record_schedule" label="录制时段"><Input placeholder="00:00-24:00" /></Form.Item>
          <Form.Item name="clip_duration_sec" label="切片时长（秒）"><InputNumber min={30} max={600} style={{ width: '100%' }} /></Form.Item>
          <Form.Item name="alert_retention_days" label="告警片段保留天数"><InputNumber min={1} max={3650} style={{ width: '100%' }} /></Form.Item>
          <Form.Item name="analysis_enabled" label="启用智能分析" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name="motion_enabled" label="移动侦测" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name="object_enabled" label="目标检测" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item name="face_enabled" label="人脸识别（家人/陌生人）" valuePropName="checked"><Switch /></Form.Item>
        </Form>
      </Modal>
    </div>
  )
}
