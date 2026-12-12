import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom'
import { useAuth } from './stores/auth'
import Login from './pages/Login'
import MainLayout from './components/Layout'
import LiveView from './pages/LiveView'
import Playback from './pages/Playback'
import Alerts from './pages/Alerts'
import Events from './pages/Events'
import StreamManage from './pages/StreamManage'
import StorageUsage from './pages/StorageUsage'
import DataRestore from './pages/DataRestore'
import MailSettings from './pages/MailSettings'
import FaceLibrary from './pages/FaceLibrary'
import StorageSettings from './pages/StorageSettings'

function PrivateRoute({ children }: { children: React.ReactNode }) {
  const token = useAuth((s) => s.token)
  return token ? <>{children}</> : <Navigate to="/login" replace />
}

export default function App() {
  return (
    <BrowserRouter>
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="/" element={<PrivateRoute><MainLayout /></PrivateRoute>}>
          <Route index element={<Navigate to="/live" replace />} />
          <Route path="live" element={<LiveView />} />
          <Route path="playback" element={<Playback />} />
          <Route path="alerts" element={<Alerts />} />
          <Route path="events" element={<Events />} />
          <Route path="streams" element={<StreamManage />} />
          <Route path="storage" element={<StorageUsage />} />
          <Route path="storage/settings" element={<StorageSettings />} />
          <Route path="restore" element={<DataRestore />} />
          <Route path="faces" element={<FaceLibrary />} />
          <Route path="settings" element={<MailSettings />} />
        </Route>
      </Routes>
    </BrowserRouter>
  )
}
