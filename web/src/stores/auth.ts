import { create } from 'zustand'

interface AuthState {
  token: string | null
  user: { id: string; username: string; role: string; zone: string } | null
  setAuth: (token: string, user: AuthState['user']) => void
  logout: () => void
}

export const useAuth = create<AuthState>((set) => ({
  token: localStorage.getItem('vms_token'),
  user: (() => {
    try { return JSON.parse(localStorage.getItem('vms_user') || 'null') } catch { return null }
  })(),
  setAuth: (token, user) => {
    localStorage.setItem('vms_token', token)
    localStorage.setItem('vms_user', JSON.stringify(user))
    set({ token, user })
  },
  logout: () => {
    localStorage.removeItem('vms_token')
    localStorage.removeItem('vms_user')
    set({ token: null, user: null })
  },
}))
