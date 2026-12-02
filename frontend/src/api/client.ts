import axios from 'axios'
import { useAuthStore } from '@/stores/auth'

export const api = axios.create({ baseURL: '/' })

api.interceptors.request.use((config) => {
  const auth = useAuthStore()
  if (auth.token) {
    config.headers.Authorization = `Bearer ${auth.token}`
  }
  return config
})

// On 401: try to rotate the refresh token once; if that fails (or there is
// no refresh token) clear the session and go back to login. The in-flight
// queue replays failed requests after a successful rotation (phase 4.3).
let isRefreshing = false
let refreshSubscribers: Array<(token: string | null) => void> = []

function subscribe(cb: (token: string | null) => void) {
  refreshSubscribers.push(cb)
}

function onRefreshed(token: string | null) {
  refreshSubscribers.forEach((cb) => cb(token))
  refreshSubscribers = []
}

api.interceptors.response.use(
  (res) => res,
  async (err) => {
    const auth = useAuthStore()
    const original = err.config
    if (err.response?.status === 401 && !original.__retry) {
      // login/logout 端点失败是认证问题而非轮换问题：logout 是清理调用，
      // 其自身失败（如竞态下 token 已失效）不得再触发登出/跳转，否则形成
      // logout→401→logout 无限循环。
      const url = original.url || ''
      if (url.includes('/auth/login') || url.includes('/auth/login/verify') ||
          url.includes('/auth/logout')) {
        return Promise.reject(err)
      }
      // refresh 端点自身失败（401 + 4001）意味着会话已死，无法靠轮换续命。
      // 直接清理会话跳回登录页；若把它排到进行中的轮换后面就是自等待死锁
      // ——轮换请求的响应也会流经本拦截器并再次排队，永远不会 resolve。
      if (url.includes('/auth/refresh')) {
        auth.logout()
        window.location.hash = '#/login'
        return Promise.reject(err)
      }
      if (!auth.refreshToken) {
        auth.logout()
        window.location.hash = '#/login'
        return Promise.reject(err)
      }
      if (isRefreshing) {
        // queue until the in-flight rotation resolves
        return new Promise((resolve, reject) => {
          subscribe((token) => {
            if (!token) {
              reject(err)
              return
            }
            original.headers.Authorization = `Bearer ${token}`
            original.__retry = true
            resolve(api(original))
          })
        })
      }
      original.__retry = true
      isRefreshing = true
      try {
        const res = await auth.refresh()
        if (!res) throw new Error('refresh failed')
        onRefreshed(res)
        original.headers.Authorization = `Bearer ${res}`
        return api(original)
      } catch (e) {
        onRefreshed(null)
        auth.logout()
        window.location.hash = '#/login'
        return Promise.reject(e)
      } finally {
        isRefreshing = false
      }
    }
    return Promise.reject(err)
  },
)
