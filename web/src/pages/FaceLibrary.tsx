import { useEffect, useState } from 'react'
import { Card, Table, Button, Space, Tag, Modal, Form, Input, Switch, message, Popconfirm, Avatar, Alert, Upload } from 'antd'
import { PlusOutlined, EditOutlined, DeleteOutlined, UserOutlined } from '@ant-design/icons'
import api, { withToken } from '../api/client'

interface FacePerson {
  id: string
  name: string
  description: string
  photo_file_id: string
  photo_url: string
  enabled: boolean
  created_at: string
}

// 图片文件转 base64（不含 data: 前缀）
function fileToBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve((reader.result as string).split(',')[1] || '')
    reader.onerror = reject
    reader.readAsDataURL(file)
  })
}

export default function FaceLibrary() {
  const [persons, setPersons] = useState<FacePerson[]>([])
  const [loading, setLoading] = useState(false)
  const [modal, setModal] = useState(false)
  const [editing, setEditing] = useState<FacePerson | null>(null)
  const [photoB64, setPhotoB64] = useState('')
  const [saving, setSaving] = useState(false)
  const [form] = Form.useForm()

  const load = async () => {
    setLoading(true)
    try { const r: any = await api.get('/faces'); setPersons(r || []) } finally { setLoading(false) }
  }
  useEffect(() => { load() }, [])

  const openAdd = () => { setEditing(null); setPhotoB64(''); form.resetFields(); setModal(true) }
  const openEdit = (p: FacePerson) => {
    setEditing(p); setPhotoB64(''); form.setFieldsValue(p); setModal(true)
  }

  const save = async () => {
    const values = await form.validateFields()
    if (!editing && !photoB64) { message.warning('请上传一张清晰的正面照片'); return }
    setSaving(true)
    try {
      const payload = { ...values, photo_b64: photoB64 }
      if (editing) await api.put(`/faces/${editing.id}`, payload)
      else await api.post('/faces', payload)
      message.success('保存成功'); setModal(false); load()
    } catch (e: any) {
      message.error(e?.response?.data?.error || '保存失败')
    } finally { setSaving(false) }
  }

  const columns = [
    { title: '照片', dataIndex: 'photo_url', key: 'photo_url', width: 70,
      render: (v: string) => v ? <img src={withToken(v)} alt="face" style={{ width: 48, height: 48, objectFit: 'cover', borderRadius: '50%', background: '#222' }}
        onError={(e) => { (e.target as HTMLImageElement).style.display = 'none' }} /> : <Avatar icon={<UserOutlined />} /> },
    { title: '姓名', dataIndex: 'name', key: 'name' },
    { title: '备注', dataIndex: 'description', key: 'description' },
    { title: '状态', dataIndex: 'enabled', key: 'enabled', render: (v: boolean) => v ? <Tag color="green">启用</Tag> : <Tag>停用</Tag> },
    { title: '操作', key: 'action', render: (_: any, r: FacePerson) => <Space>
      <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(r)}>编辑</Button>
      <Popconfirm title="确定删除该家人档案？" onConfirm={async () => { await api.delete(`/faces/${r.id}`); message.success('已删除'); load() }}>
        <Button type="link" size="small" danger icon={<DeleteOutlined />}>删除</Button>
      </Popconfirm>
    </Space> },
  ]

  return (
    <div>
      <div className="page-header">
        <h1 className="page-title">家人人脸库</h1>
        <Space>
          <Button type="primary" icon={<PlusOutlined />} onClick={openAdd}>添加家人</Button>
          <Button onClick={load}>刷新</Button>
        </Space>
      </div>
      <Alert type="info" showIcon style={{ marginBottom: 16 }}
        message="用于区分家人与陌生人"
        description="上传每位家人清晰的正面照片，系统提取人脸特征建档。分析时识别到家人记为「识别到家人」，未匹配到任何档案的人脸记为「发现陌生人」。摄像头需在流管理中开启「人脸识别」开关。" />
      <Card>
        <Table dataSource={persons} columns={columns as any} rowKey="id" loading={loading} pagination={{ pageSize: 20 }} />
      </Card>

      <Modal open={modal} onCancel={() => setModal(false)} onOk={save} title={editing ? '编辑家人档案' : '添加家人'} width={520} okText="保存" confirmLoading={saving}>
        <Form form={form} layout="vertical" initialValues={{ enabled: true }}>
          <Form.Item name="name" label="姓名" rules={[{ required: true, message: '请输入姓名' }]}>
            <Input placeholder="例如：爸爸、妈妈、小明" />
          </Form.Item>
          <Form.Item name="description" label="备注">
            <Input placeholder="可选，例如与本人关系" />
          </Form.Item>
          <Form.Item label="人脸照片" extra={editing ? '不上传则保留原照片与原特征' : '请上传清晰的正面照片，建议只含一张人脸'}>
            <Upload accept="image/*" showUploadList={false} beforeUpload={(file) => {
              fileToBase64(file).then(setPhotoB64).catch(() => message.error('读取图片失败'))
              return false
            }}>
              <Button>{photoB64 ? '✓ 已选择照片（点击更换）' : '选择照片'}</Button>
            </Upload>
          </Form.Item>
          <Form.Item name="enabled" label="启用该档案" valuePropName="checked">
            <Switch />
          </Form.Item>
        </Form>
      </Modal>
    </div>
  )
}
