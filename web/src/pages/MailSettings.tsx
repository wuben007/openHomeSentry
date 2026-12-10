import { useEffect, useState } from 'react'
import { Card, Form, Input, InputNumber, Switch, Select, Button, Space, message, Tag, Divider, Alert } from 'antd'
import { MailOutlined, SendOutlined } from '@ant-design/icons'
import api from '../api/client'

const eventOptions = [
  { value: 'person', label: '检测到人形' },
  { value: 'face_known', label: '识别到家人' },
  { value: 'face_unknown', label: '发现陌生人' },
  { value: 'region', label: '区域入侵' },
  { value: 'line', label: '越界' },
  { value: 'continuous', label: '持续异常' },
  { value: 'motion', label: '移动侦测（高频，慎选）' },
  { value: '*', label: '所有事件' },
]

export default function MailSettings() {
  const [form] = Form.useForm()
  const [loading, setLoading] = useState(false)
  const [testing, setTesting] = useState(false)

  useEffect(() => {
    api.get('/settings/mail').then((data: any) => {
      form.setFieldsValue({
        ...data,
        smtp_password: data.smtp_password || '',
        mail_recipients: data.mail_recipients || [],
        mail_event_types: data.mail_event_types || [],
      })
    }).catch(() => {})
  }, [])

  const save = async () => {
    const values = await form.validateFields()
    setLoading(true)
    try {
      await api.put('/settings/mail', values)
      message.success('邮件通知配置已保存')
    } finally { setLoading(false) }
  }

  const test = async () => {
    const values = form.getFieldsValue()
    // 先保存再测试，确保用最新配置
    setTesting(true)
    try {
      await api.put('/settings/mail', values)
      await api.post('/settings/mail/test')
      message.success('测试邮件已发送，请查收收件箱')
    } catch (e: any) {
      message.error(e?.response?.data?.error || '发送失败，请检查 SMTP 配置')
    } finally { setTesting(false) }
  }

  return (
    <div>
      <div className="page-header"><h1 className="page-title">邮件通知设置</h1></div>
      <Alert type="info" showIcon style={{ marginBottom: 16 }}
        message="异常事件可通过邮件通知"
        description="在下方勾选需要发邮件的事件类型，并为每种事件设置节流间隔，避免高频事件刷屏。配置仅对当前账号生效。" />
      <Card style={{ maxWidth: 760 }}>
        <Form form={form} layout="vertical" initialValues={{
          mail_enabled: false, smtp_port: 465, mail_use_tls: true,
          mail_throttle_sec: 300, mail_recipients: [], mail_event_types: [],
        }}>
          <Form.Item name="mail_enabled" label="启用邮件通知" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Divider orientation="left">SMTP 服务器</Divider>
          <Form.Item name="smtp_host" label="SMTP 地址" rules={[{ required: true, message: '请输入 SMTP 地址' }]}>
            <Input prefix={<MailOutlined />} placeholder="smtp.qq.com" />
          </Form.Item>
          <Space style={{ width: '100%' }} size={12}>
            <Form.Item name="smtp_port" label="端口" style={{ width: 140 }}>
              <InputNumber min={1} max={65535} style={{ width: '100%' }} />
            </Form.Item>
            <Form.Item name="mail_use_tls" label="使用 SSL/TLS" valuePropName="checked">
              <Switch checkedChildren="465 SSL" unCheckedChildren="587/明文" />
            </Form.Item>
          </Space>
          <Form.Item name="smtp_user" label="邮箱账号" rules={[{ required: true, message: '请输入邮箱账号' }]}>
            <Input placeholder="you@example.com" />
          </Form.Item>
          <Form.Item name="smtp_password" label="邮箱密码 / 授权码" extra="留空或保持 ******** 表示不修改">
            <Input.Password placeholder="SMTP 授权码" />
          </Form.Item>
          <Form.Item name="smtp_from" label="发件人显示（可选）">
            <Input placeholder="留空则使用邮箱账号" />
          </Form.Item>
          <Divider orientation="left">收件人</Divider>
          <Form.Item name="mail_recipients" label="收件人邮箱" rules={[{ required: true, message: '请至少添加一个收件人' }]}>
            <Select mode="tags" placeholder="输入邮箱后回车添加" tokenSeparators={[',', ' ']} />
          </Form.Item>
          <Divider orientation="left">通知事件</Divider>
          <Form.Item name="mail_event_types" label="发送邮件的事件类型" extra="未勾选的事件只在平台内告警，不发邮件">
            <Select mode="multiple" placeholder="选择事件类型" options={eventOptions} />
          </Form.Item>
          <Form.Item name="mail_throttle_sec" label="节流间隔（秒）" extra="同一视频流、同一事件类型在此间隔内只发一封邮件">
            <InputNumber min={10} max={86400} style={{ width: 200 }} />
          </Form.Item>
          <Form.Item>
            <Space>
              <Button type="primary" loading={loading} onClick={save}>保存配置</Button>
              <Button icon={<SendOutlined />} loading={testing} onClick={test}>发送测试邮件</Button>
            </Space>
          </Form.Item>
        </Form>
      </Card>
    </div>
  )
}
