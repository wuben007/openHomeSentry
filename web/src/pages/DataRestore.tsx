import { useEffect, useState } from 'react'
import { Alert, Button, Card, Col, Descriptions, Modal, Row, Select, Space, Spin, Statistic, Table, Tag, message } from 'antd'
import dayjs from 'dayjs'
import api, { RestoreRecord, Stream } from '../api/client'

export default function DataRestore() {
  const [records, setRecords] = useState<RestoreRecord[]>([])
  const [streams, setStreams] = useState<Stream[]>([])
  const [loading, setLoading] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [preview, setPreview] = useState<any>(null)
  const [result, setResult] = useState<RestoreRecord | null>(null)
  const [targetStream, setTargetStream] = useState<string>('')

  const load = async () => {
    setLoading(true)
    try {
      const [recs, sts]: any[] = await Promise.all([
        api.get('/restore/records'),
        api.get('/streams'),
      ])
      setRecords(recs || [])
      setStreams(sts || [])
    } finally { setLoading(false) }
  }
  useEffect(() => { load() }, [])

  const doPreview = async () => {
    setScanning(true)
    try {
      const r: any = await api.post('/restore/scan?preview=true')
      setPreview(r)
      message.success('扫描完成')
    } finally { setScanning(false) }
  }

  const doScan = async () => {
    setScanning(true)
    try {
      const params: any = {}
      if (targetStream) params.stream_id = targetStream
      const r: any = await api.post('/restore/scan', null, { params })
      setResult(r)
      message.success(`恢复完成：新增 ${r.created_clips} 个切片`)
      load()
    } finally { setScanning(false) }
  }

  return (
    <div>
      <div className="page-header">
        <h1 className="page-title">数据恢复</h1>
        <Space>
          <Button onClick={doPreview} loading={scanning} icon={<span>🔍</span>}>预览云盘</Button>
          <Button type="primary" onClick={doScan} loading={scanning} icon={<span>↻</span>}>从云盘恢复历史数据</Button>
          <Button onClick={load}>刷新</Button>
        </Space>
      </div>

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="从联通云盘重建录像索引"
        description="系统会扫描云盘目录，按录像文件名还原流、切片时间与缩略图索引，并自动跳过已存在的记录。可在「流管理」同步 ZLM 流后，选择指定流恢复，或恢复全部历史数据。服务启动时默认自动执行一次（可用 RESTORE_ON_START=false 关闭）。"
      />

      {preview && (
        <Card title="扫描预览（不写入数据库）" size="small" style={{ marginBottom: 16 }}>
          <Row gutter={16}>
            <Col span={4}><Statistic title="目录数" value={preview.dirs} /></Col>
            <Col span={4}><Statistic title="文件数" value={preview.files} /></Col>
            <Col span={4}><Statistic title="可恢复切片" value={preview.clips} /></Col>
            <Col span={4}><Statistic title="缩略图" value={preview.snaps} /></Col>
            <Col span={4}><Statistic title="雪碧图" value={preview.sprites} /></Col>
            <Col span={4}><Statistic title="跳过/错误" value={`${preview.skipped}/${preview.errors}`} /></Col>
          </Row>
        </Card>
      )}

      <Spin spinning={loading}>
        <Table
          dataSource={records}
          rowKey="id"
          size="small"
          pagination={{ pageSize: 20 }}
          columns={[
            { title: '时间', dataIndex: 'created_at', key: 'created_at', render: (v: string) => dayjs(v).format('YYYY-MM-DD HH:mm:ss') },
            { title: '模式', dataIndex: 'mode', key: 'mode', render: (v: string) => <Tag color={v === 'full' ? 'blue' : 'green'}>{v === 'full' ? '全量' : '指定流'}</Tag> },
            { title: '目录', dataIndex: 'scanned_dirs', key: 'scanned_dirs' },
            { title: '文件', dataIndex: 'scanned_files', key: 'scanned_files' },
            { title: '新增切片', dataIndex: 'created_clips', key: 'created_clips', render: (v: number) => <b style={{ color: v > 0 ? '#52c41a' : undefined }}>{v}</b> },
            { title: '新增流', dataIndex: 'created_streams', key: 'created_streams' },
            { title: '缩略图', dataIndex: 'linked_snaps', key: 'linked_snaps' },
            { title: '雪碧图', dataIndex: 'linked_sprites', key: 'linked_sprites' },
            { title: '跳过', dataIndex: 'skipped', key: 'skipped' },
            { title: '错误', dataIndex: 'errors', key: 'errors', render: (v: number) => v > 0 ? <Tag color="red">{v}</Tag> : v },
          ]}
        />
      </Spin>

      <Modal
        open={!!result}
        onCancel={() => setResult(null)}
        footer={<Button type="primary" onClick={() => setResult(null)}>知道了</Button>}
        title="恢复结果"
      >
        {result && (
          <Descriptions column={1} bordered size="small">
            <Descriptions.Item label="扫描文件">{result.scanned_files}</Descriptions.Item>
            <Descriptions.Item label="新增切片">{result.created_clips}</Descriptions.Item>
            <Descriptions.Item label="新增流">{result.created_streams}</Descriptions.Item>
            <Descriptions.Item label="关联缩略图">{result.linked_snaps}</Descriptions.Item>
            <Descriptions.Item label="关联雪碧图">{result.linked_sprites}</Descriptions.Item>
            <Descriptions.Item label="跳过">{result.skipped}</Descriptions.Item>
            <Descriptions.Item label="错误">{result.errors}</Descriptions.Item>
          </Descriptions>
        )}
      </Modal>

      <div style={{ marginTop: 24 }}>
        <Card title="按流恢复" size="small">
          <Space>
            <Select
              value={targetStream}
              onChange={(v) => setTargetStream(v)}
              style={{ minWidth: 260 }}
              options={[
                { value: '', label: '全部视频流（全量恢复）' },
                ...streams.map((s) => ({ value: s.stream_id, label: `${s.name} (${s.app}/${s.stream_id})` })),
              ]}
            />
            <span style={{ color: '#888', fontSize: 12 }}>选择后仅恢复该流的历史录像，留空则恢复全部</span>
          </Space>
        </Card>
      </div>
    </div>
  )
}
