import { useCallback, useEffect, useRef, useState } from 'react'
import {
  Alert, Avatar, Button, Card, Descriptions, Divider, Input, Modal, Row,
  Space, Spin, Tag, Typography, message,
} from 'antd'
import {
  CheckCircleFilled, CloudOutlined, DeleteOutlined, QrcodeOutlined,
  ReloadOutlined, SyncOutlined, WarningFilled,
} from '@ant-design/icons'
import api, { type PollResult, type QRCodeResult, type StorageProvider } from '../api/client'

const { Title, Text, Paragraph } = Typography

const providerMeta: Record<string, { name: string; color: string; desc: string; tip: string }> = {
  aliyun: {
    name: '阿里云盘', color: '#ff6a00',
    desc: '阿里云盘（www.aliyundrive.com）个人版，支持扫码登录自动获取凭据',
    tip: '打开阿里云盘 App → 扫一扫 → 扫描下方二维码，并在手机上确认登录。',
  },
  wopan: {
    name: '联通云盘', color: '#1677ff',
    desc: '联通云盘（沃云盘）个人版，支持扫码登录自动获取凭据',
    tip: '打开联通云盘 App → 我的 → 右上角扫一扫 → 扫描下方二维码并确认。',
  },
  local: {
    name: '仅本地缓存', color: '#52c41a',
    desc: '仅本地缓存，不上传云端（录像不归档，适合无云盘账号时使用）',
    tip: '',
  },
}

export default function StorageSettings() {
  const [providers, setProviders] = useState<StorageProvider[]>([])
  const [active, setActive] = useState('local')
  const [loading, setLoading] = useState(true)
  const [qrModal, setQrModal] = useState(false)
  const [qrProvider, setQrProvider] = useState<'aliyun' | 'wopan'>('aliyun')
  const [qr, setQr] = useState<QRCodeResult | undefined>()
  const [poll, setPoll] = useState<PollResult | undefined>()
  const [qrLoading, setQrLoading] = useState(false)
  const [testing, setTesting] = useState<string | null>(null)
  const [dirDraft, setDirDraft] = useState<Record<string, string>>({})
  const [dirSaving, setDirSaving] = useState<string | null>(null)
  const pollTimer = useRef<number | null>(null)

  const stopPolling = useCallback(() => {
    if (pollTimer.current !== null) {
      window.clearInterval(pollTimer.current)
      pollTimer.current = null
    }
  }, [])

  useEffect(() => () => stopPolling(), [stopPolling])

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const res: any = await api.get('/storage/providers')
      setProviders(res.providers || [])
      setActive(res.active || 'local')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => { void load() }, [load])

  const startPoll = useCallback((provider: string, sessionID: string) => {
    stopPolling()
    pollTimer.current = window.setInterval(async () => {
      try {
        const res: PollResult = await api.get(`/storage/qrcode/${provider}/${sessionID}`)
        setPoll(res)
        if (res.status === 'confirmed' || res.status === 'expired') {
          stopPolling()
          if (res.status === 'confirmed') {
            message.success(`${res.display_name || '账号'} 登录成功`)
            void load()
          }
        }
      } catch {
        // 轮询期间网络抖动，忽略继续
      }
    }, 2000)
  }, [load, stopPolling])

  const openQR = useCallback(async (provider: 'aliyun' | 'wopan') => {
    setQrProvider(provider)
    setQr(undefined)
    setPoll(undefined)
    setQrModal(true)
    setQrLoading(true)
    stopPolling()
    try {
      const res: QRCodeResult = await api.post(`/storage/qrcode/${provider}`)
      setQr(res)
      startPoll(provider, res.session_id)
    } catch {
      // 错误信息已由拦截器提示
    } finally {
      setQrLoading(false)
    }
  }, [startPoll, stopPolling])

  const doActivate = useCallback(async (provider: string) => {
    try {
      await api.post(`/storage/activate/${provider}`)
      message.success('已切换存储后端')
      void load()
    } catch { /* 拦截器已提示 */ }
  }, [load])

  const doDelete = useCallback(async (provider: string) => {
    Modal.confirm({
      title: '确认删除凭据？',
      content: '删除后需要重新扫码登录，已归档的录像索引不受影响。',
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await api.delete(`/storage/credential/${provider}`)
          message.success('凭据已删除')
          void load()
        } catch { /* 拦截器已提示 */ }
      },
    })
  }, [load])

  const saveDir = useCallback(async (provider: string, fallback: string) => {
    const dir = (dirDraft[provider] ?? fallback ?? '').trim() || 'HomeSentry'
    setDirSaving(provider)
    try {
      await api.put(`/storage/upload-dir/${provider}`, { dir })
      message.success(`上传目录已设为 ${dir}`)
      setDirDraft((d) => ({ ...d, [provider]: dir }))
      void load()
    } catch { /* 拦截器已提示 */ } finally {
      setDirSaving(null)
    }
  }, [dirDraft, load])

  const doTest = useCallback(async (provider: string) => {    setTesting(provider)
    try {
      const res: any = await api.post(`/storage/test/${provider}`)
      const r = res.result || {}
      message.success(
        `连通正常 · 列表:${r.ListSupported ? '✓' : '✗'} ` +
        `直链:${r.DirectURLSupported ? '✓' : '✗'} ` +
        `删除:${r.DeleteSupported ? '✓' : '✗'}`
      )
    } catch { /* 拦截器已提示 */ } finally {
      setTesting(null)
    }
  }, [])

  const statusTag = (p: StorageProvider) => {
    if (!p.configured) return <Tag>未配置</Tag>
    const st = p.status || 'ok'
    if (st === 'ok') return <Tag color="success" icon={<CheckCircleFilled />}>正常</Tag>
    if (st === 'expired') return <Tag color="warning" icon={<WarningFilled />}>令牌过期</Tag>
    return <Tag color="error">{st}</Tag>
  }

  return (
    <div style={{ maxWidth: 1100, margin: '0 auto' }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 16 }}>
        <div>
          <Title level={3} style={{ margin: 0 }}>存储设置</Title>
          <Paragraph type="secondary" style={{ margin: '4px 0 0' }}>
            扫码登录云盘并管理录像归档后端。录像切片权威存储在云盘，本地仅作热缓存。
          </Paragraph>
        </div>
        <Button icon={<ReloadOutlined />} onClick={load} loading={loading}>刷新</Button>
      </div>

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 20 }}
        message="当前生效后端"
        description={
          <Space size="large" wrap>
            <Text>录像归档写入：</Text>
            <Tag color="blue" style={{ fontSize: 14, padding: '4px 12px' }}>
              {providerMeta[active]?.name || active}
            </Tag>
            <Text type="secondary">切换后端后建议重启服务，使录制器使用新凭据</Text>
          </Space>
        }
      />

      <Spin spinning={loading}>
        <Row gutter={[16, 16]}>
          {providers.filter(p => p.provider !== 'local').map(p => {
            const meta = providerMeta[p.provider]
            const isActive = p.active || active === p.provider
            return (
              <div style={{ width: '100%', maxWidth: 520 }} key={p.provider}>
                <Card
                  style={{ borderColor: isActive ? meta.color : undefined, borderWidth: isActive ? 2 : 1, height: '100%' }}
                  title={
                    <Space>
                      <Avatar style={{ backgroundColor: meta.color }} icon={<CloudOutlined />} />
                      <span>{p.name}</span>
                      {isActive && <Tag color="success">使用中</Tag>}
                    </Space>
                  }
                  extra={statusTag(p)}
                >
                  <Paragraph type="secondary" style={{ minHeight: 44 }}>{meta.desc}</Paragraph>

                  {p.configured ? (
                    <Descriptions size="small" column={1} bordered style={{ marginBottom: 16 }}>
                      <Descriptions.Item label="账号">{p.display_name || '-'}</Descriptions.Item>
                      <Descriptions.Item label="令牌">{p.masked_token || '-'}</Descriptions.Item>
                      <Descriptions.Item label="过期时间">
                        {p.token_expires ? new Date(p.token_expires).toLocaleString() : '长期有效'}
                      </Descriptions.Item>
                      {p.status_msg && <Descriptions.Item label="状态说明">{p.status_msg}</Descriptions.Item>}
                    </Descriptions>
                  ) : (
                    <Alert type="warning" showIcon message="尚未登录" description="点击下方按钮扫码授权" style={{ marginBottom: 16 }} />
                  )}

                  {p.configured && (
                    <div style={{ marginBottom: 16 }}>
                      <div style={{ fontSize: 13, marginBottom: 6, color: '#555' }}>上传目录（录像归档位置）</div>
                      <Space.Compact style={{ width: '100%' }}>
                        <Input
                          addonBefore="/"
                          placeholder="HomeSentry"
                          value={dirDraft[p.provider] ?? p.upload_dir ?? ''}
                          onChange={(e) => setDirDraft((d) => ({ ...d, [p.provider]: e.target.value }))}
                          onPressEnter={() => saveDir(p.provider, p.upload_dir || '')}
                        />
                        <Button
                          type="primary"
                          loading={dirSaving === p.provider}
                          onClick={() => saveDir(p.provider, p.upload_dir || '')}
                        >
                          保存
                        </Button>
                      </Space.Compact>
                      <div style={{ fontSize: 12, color: '#999', marginTop: 4 }}>
                        实际写入：<code>{(dirDraft[p.provider] ?? p.upload_dir ?? 'HomeSentry')}/流名称/日期/</code>，
                        文件按起始时间命名（如 <code>前门_20261214_160000.mp4</code>）
                      </div>
                    </div>
                  )}

                  <Space wrap>
                    <Button
                      type="primary"
                      icon={<QrcodeOutlined />}
                      onClick={() => openQR(p.provider as 'aliyun' | 'wopan')}
                    >
                      {p.configured ? '重新扫码登录' : '扫码登录'}
                    </Button>
                    {p.configured && !isActive && (
                      <Button icon={<CheckCircleFilled />} onClick={() => doActivate(p.provider)}>设为当前后端</Button>
                    )}
                    {p.configured && (
                      <Button icon={<SyncOutlined />} loading={testing === p.provider} onClick={() => doTest(p.provider)}>测试连接</Button>
                    )}
                    {p.configured && (
                      <Button danger icon={<DeleteOutlined />} onClick={() => doDelete(p.provider)}>删除</Button>
                    )}
                  </Space>
                </Card>
              </div>
            )
          })}

          {providers.filter(p => p.provider === 'local').map(p => (
            <div style={{ width: '100%', maxWidth: 520 }} key="local">
              <Card
                title={
                  <Space>
                    <Avatar style={{ backgroundColor: '#52c41a' }} icon={<CloudOutlined />} />
                    {p.name}
                  </Space>
                }
                extra={p.active ? <Tag color="success">使用中</Tag> : <Tag>可选</Tag>}
              >
                <Paragraph type="secondary">{providerMeta.local.desc}</Paragraph>
                {!p.active && <Button onClick={() => doActivate('local')}>设为当前后端</Button>}
              </Card>
            </div>
          ))}
        </Row>
      </Spin>

      <Modal
        open={qrModal}
        title={`扫码登录 ${providerMeta[qrProvider]?.name || ''}`}
        footer={null}
        onCancel={() => { stopPolling(); setQrModal(false) }}
        width={460}
      >
        <Paragraph type="secondary">{providerMeta[qrProvider]?.tip}</Paragraph>
        <div style={{ textAlign: 'center', padding: '12px 0', minHeight: 280 }}>
          {qrLoading && <Spin size="large" />}
          {!qrLoading && qr && (
            <img
              src={qr.image}
              alt="登录二维码"
              style={{ width: 256, height: 256, border: '1px solid #f0f0f0', borderRadius: 8 }}
            />
          )}
        </div>
        <div style={{ textAlign: 'center', minHeight: 40 }}>
          {poll && (
            <Space>
              {poll.status === 'scanned' && <Spin size="small" />}
              {poll.status === 'confirmed' && <CheckCircleFilled style={{ color: '#52c41a', fontSize: 18 }} />}
              {poll.status === 'expired' && <WarningFilled style={{ color: '#faad14', fontSize: 18 }} />}
              <Text type={poll.status === 'confirmed' ? 'success' : undefined}>{poll.tip}</Text>
            </Space>
          )}
          {qr && poll?.status !== 'confirmed' && (
            <div style={{ marginTop: 8 }}>
              <Text type="secondary" style={{ fontSize: 12 }}>二维码约 {qr.expires_in} 秒后过期</Text>
              <div style={{ marginTop: 8 }}>
                <Button size="small" icon={<ReloadOutlined />} onClick={() => openQR(qrProvider)}>刷新二维码</Button>
              </div>
            </div>
          )}
        </div>
        <Divider style={{ margin: '12px 0' }} />
        <Alert type="warning" showIcon message="安全提示" description="二维码仅用于授权登录，请勿泄露给他人。凭据加密存储在服务端数据库。" />
      </Modal>
    </div>
  )
}
