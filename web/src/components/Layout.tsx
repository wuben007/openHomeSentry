import { useState, useEffect } from 'react'
import { Layout, Menu, Badge, Button, Dropdown, Avatar, Space } from 'antd'
import {
  VideoCameraOutlined, PlayCircleOutlined, AlertOutlined, DashboardOutlined,
  SettingOutlined, DatabaseOutlined, BellOutlined, LogoutOutlined, UserOutlined,
  SmileOutlined, MailOutlined, CloudDownloadOutlined, CloudServerOutlined,
} from '@ant-design/icons'
import { Outlet, useNavigate, useLocation } from 'react-router-dom'
import { useAuth } from '../stores/auth'
import api from '../api/client'

const { Header, Sider, Content } = Layout

const menuItems = [
  { key: '/live', icon: <VideoCameraOutlined />, label: '实时预览' },
  { key: '/playback', icon: <PlayCircleOutlined />, label: '录像回放' },
  { key: '/alerts', icon: <AlertOutlined />, label: '告警中心' },
  { key: '/events', icon: <DashboardOutlined />, label: '事件记录' },
  { key: '/streams', icon: <SettingOutlined />, label: '流管理' },
  { key: '/faces', icon: <SmileOutlined />, label: '家人人脸库' },
  { key: '/storage', icon: <DatabaseOutlined />, label: '存储用量' },
  { key: '/storage/settings', icon: <CloudServerOutlined />, label: '存储设置' },
  { key: '/restore', icon: <CloudDownloadOutlined />, label: '数据恢复' },
  { key: '/settings', icon: <MailOutlined />, label: '邮件通知' },
]

export default function MainLayout() {
  const [collapsed, setCollapsed] = useState(false)
  const [alertCount, setAlertCount] = useState(0)
  const navigate = useNavigate()
  const location = useLocation()
  const { user, logout } = useAuth()

  useEffect(() => {
    api.get('/alerts?status=pending&size=1').then((r: any) => setAlertCount(r.total || 0)).catch(() => {})
    // WebSocket 实时告警计数
    const token = localStorage.getItem('vms_token')
    if (!token) return
    const ws = new WebSocket(`${window.location.protocol === 'https:' ? 'wss' : 'ws'}://${window.location.host}/api/v1/ws?token=${token}`)
    ws.onmessage = (e) => {
      try {
        const ev = JSON.parse(e.data)
        if (ev.type === 'alert') setAlertCount((c) => c + 1)
      } catch {}
    }
    return () => ws.close()
  }, [])

  const onMenuClick = ({ key }: { key: string }) => navigate(key)

  return (
    <Layout style={{ minHeight: '100vh' }}>
      <Sider collapsible collapsed={collapsed} onCollapse={setCollapsed} theme="dark">
        <div style={{ height: 48, display: 'flex', alignItems: 'center', justifyContent: 'center', color: '#fff', fontSize: collapsed ? 16 : 14, fontWeight: 500 }}>
          {collapsed ? 'VMS' : '视频监控平台'}
        </div>
        <Menu theme="dark" mode="inline" selectedKeys={[location.pathname]} items={menuItems} onClick={onMenuClick} />
      </Sider>
      <Layout>
        <Header style={{ background: '#fff', padding: '0 24px', display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
          <div />
          <Space size="large">
            <Badge count={alertCount} size="small">
              <Button type="text" icon={<BellOutlined />} onClick={() => navigate('/alerts')} />
            </Badge>
            <Dropdown menu={{
              items: [{ key: 'logout', icon: <LogoutOutlined />, label: '退出登录' }],
              onClick: () => { logout(); navigate('/login') },
            }}>
              <Space style={{ cursor: 'pointer' }}>
                <Avatar icon={<UserOutlined />} />
                <span>{user?.username}</span>
              </Space>
            </Dropdown>
          </Space>
        </Header>
        <Content style={{ margin: 16, padding: 24, background: '#fff', borderRadius: 8, minHeight: 280 }}>
          <Outlet />
        </Content>
      </Layout>
    </Layout>
  )
}
