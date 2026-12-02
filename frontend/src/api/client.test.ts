import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { AxiosError } from 'axios'
import type { AxiosAdapter } from 'axios'
import { api } from './client'
import { useAuthStore } from '@/stores/auth'

// 环境准备：node 下没有 localStorage/window/client.ts 用到的全局量。
function installEnv() {
  const store = new Map<string, string>()
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    },
  })
  const location = { hash: '' }
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: { location },
  })
  setActivePinia(createPinia())
}

function unauthorized(config: { url?: string }): never {
  throw new AxiosError('unauthorized', 'ERR_BAD_REQUEST', config as never, null, {
    status: 401,
    data: { code: 4001, error: 'refresh token invalid or already used' },
  } as never)
}

// 业务请求与 refresh 均 401（refresh token 已失效）；logout 按生产语义
// 成功返回（公开端点），避免测试 adapter 自身制造 logout 循环。
function expiredSessionAdapter(): AxiosAdapter {
  return async (config) => {
    if ((config.url || '').includes('/api/v1/auth/logout')) {
      return { status: 200, data: { status: 'logged out' } } as never
    }
    unauthorized(config)
    throw new Error('unreachable')
  }
}

describe('auth interceptor on refresh failure', () => {
  beforeEach(() => {
    installEnv()
  })

  it('still rotates tokens and replays the request when refresh succeeds', async () => {
    const auth = useAuthStore()
    auth.setTokens('access-old', 'refresh-old', 'admin', 'admin')

    let retriedWith: string | null = null
    api.defaults.adapter = async (config) => {
      if ((config.url || '').includes('/api/v1/auth/refresh')) {
        return {
          status: 200,
          data: { access_token: 'access-new', refresh_token: 'refresh-new' },
        } as never
      }
      // refresh() 内部会再拉一次 /auth/me 刷新权限集合，同样放行。
      if ((config.url || '').includes('/api/v1/auth/me')) {
        return { status: 200, data: { role: 'admin', perms: ['nodes:view'] } } as never
      }
      if ((config as { __retry?: boolean }).__retry) {
        retriedWith = String(config.headers?.Authorization)
        return { status: 200, data: { items: [] } } as never
      }
      // 首次业务请求：401 触发轮换；重试时带新令牌放行。
      unauthorized(config)
      throw new Error('unreachable')
    }

    await api.get('/api/v1/nodes')
    expect(retriedWith).toBe('Bearer access-new')
    expect(auth.token).toBe('access-new')
    expect(auth.refreshToken).toBe('refresh-new')
  })

  // 回归场景（本次修复的缺陷）：refresh token 已失效时服务端返回 401+4001。
  // 拦截器不能对这条内部 refresh 请求再发起一次轮换（会自排队死锁），
  // 必须直接清理会话并跳回登录页。
  it('clears the session and redirects to login when the refresh token is invalid', async () => {
    const auth = useAuthStore()
    auth.setTokens('access-old', 'refresh-old', 'admin', 'admin')

    api.defaults.adapter = expiredSessionAdapter()
    const location = (globalThis as { window: { location: { hash: string } } }).window.location

    await expect(api.get('/api/v1/nodes')).rejects.toBeDefined()

    expect(auth.token).toBe('')
    expect(auth.refreshToken).toBe('')
    expect(location.hash).toBe('#/login')
  })
})
