import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { api } from '@/api/client'
import { encryptPassword, hasSubtleCrypto } from '@/api/crypto'

export const useAuthStore = defineStore('auth', () => {
  const token = ref(localStorage.getItem('dockops_token') || '')
  const refreshToken = ref(localStorage.getItem('dockops_refresh') || '')
  const username = ref(localStorage.getItem('dockops_user') || '')
  const role = ref(localStorage.getItem('dockops_role') || '')

  const isAuthenticated = computed(() => !!token.value)

  // M14: 权限只来自服务端 GET /auth/me。前端不再硬编码角色→权限映射，
  // 否则自定义角色在权限加载前会得到空集合，路由守卫会把它弹回首页。
  const serverPerms = ref<string[]>(loadStoredPerms())
  const meLoaded = ref(false)
  const perms = computed<string[]>(() => serverPerms.value)

  function loadStoredPerms(): string[] {
    try {
      const raw = localStorage.getItem('dockops_perms')
      return raw ? JSON.parse(raw) : []
    } catch { return [] }
  }

  async function loadMe() {
    if (!token.value) return
    try {
      const res = await api.get('/api/v1/auth/me')
      if (res.data?.role) role.value = res.data.role
      serverPerms.value = Array.isArray(res.data?.perms) ? res.data.perms : []
      localStorage.setItem('dockops_role', role.value)
      localStorage.setItem('dockops_perms', JSON.stringify(serverPerms.value))
      meLoaded.value = true
    } catch { /* keep fallback permissions */ }
  }

  function can(perm: string): boolean {
    return perms.value.includes(perm)
  }

  function setTokens(access: string, refresh: string, user: string, r: string) {
    // Fresh login/rotation: drop cached permissions until /auth/me answers.
    serverPerms.value = []
    meLoaded.value = false
    localStorage.removeItem('dockops_perms')
    token.value = access
    refreshToken.value = refresh
    username.value = user
    role.value = r
    localStorage.setItem('dockops_token', access)
    localStorage.setItem('dockops_refresh', refresh)
    localStorage.setItem('dockops_user', user)
    localStorage.setItem('dockops_role', r)
  }

  // Password never travels in clear text: the browser encrypts it with
  // the server's RSA public key (GET /auth/pubkey) before POST /login.
  // Browsers without WebCrypto fall back to plaintext (server still accepts
  // it for API clients — TLS is then the only transport protection).
  async function login(email: string, password: string) {
    const payload: Record<string, string> = { email }
    if (hasSubtleCrypto()) {
      try {
        payload.encrypted_password = await encryptPassword(password)
      } catch {
        payload.password = password // graceful fallback: TLS still applies
      }
    } else {
      payload.password = password
    }
    const res = await api.post('/api/v1/auth/login', payload)
    if (res.data?.access_token) {
      setTokens(res.data.access_token, res.data.refresh_token || '', res.data.username || '', res.data.role || '')
      await loadMe()
    }
    return res.data
  }

  async function verify2FA(challengeId: string, code: string) {
    const res = await api.post('/api/v1/auth/login/verify', { challenge_id: challengeId, code })
    if (res.data?.access_token) {
      setTokens(res.data.access_token, res.data.refresh_token || '', res.data.username || '', res.data.role || '')
      await loadMe()
    }
    return res.data
  }

  // refresh rotates the pair: the old refresh token is single-use, so the
  // server revokes it — the new access/refresh replace the stored ones.
  async function refresh(): Promise<string | null> {
    if (!refreshToken.value) return null
    try {
      const res = await api.post('/api/v1/auth/refresh', { refresh_token: refreshToken.value })
      if (res.data?.access_token) {
        setTokens(res.data.access_token, res.data.refresh_token || '', username.value, role.value)
        // H16: role changes take effect on the next rotation.
        await loadMe()
        return res.data.access_token
      }
      return null
    } catch {
      return null
    }
  }

  function logout() {
    api.post('/api/v1/auth/logout', { refresh_token: refreshToken.value }).catch(() => {})
    token.value = ''
    refreshToken.value = ''
    username.value = ''
    role.value = ''
    localStorage.removeItem('dockops_token')
    localStorage.removeItem('dockops_refresh')
    localStorage.removeItem('dockops_user')
    localStorage.removeItem('dockops_role')
    localStorage.removeItem('dockops_perms')
    serverPerms.value = []
    meLoaded.value = false
  }

  return { token, refreshToken, username, role, perms, meLoaded, isAuthenticated, login, verify2FA, refresh, loadMe, logout, can, setTokens }
})
