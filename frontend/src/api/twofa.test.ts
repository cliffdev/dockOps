import { describe, expect, it, vi, beforeEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

// The 2FA helper must call the correct endpoints and must never put the
// enrollment secret into a request (only the server response carries it).
const { post, get } = vi.hoisted(() => ({ post: vi.fn(), get: vi.fn() }))
vi.mock('./client', () => ({ api: { post, get } }))

import { fetchTwoFAStatus, beginTwoFAEnrollment, confirmTwoFAEnrollment, disableTwoFA } from './twofa'

describe('twofa api helpers', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    post.mockReset()
    get.mockReset()
  })

  it('reads status from the status endpoint', async () => {
    get.mockResolvedValue({ data: { enabled: true } })
    const enabled = await fetchTwoFAStatus()
    expect(get).toHaveBeenCalledWith('/api/v1/auth/2fa/status')
    expect(enabled).toBe(true)
  })

  it('begins enrollment without leaking a secret in the request', async () => {
    post.mockResolvedValue({ data: { enrollment_id: 'e1', secret: 'JBSWY3', otpauth_url: 'otpauth://totp/...' } })
    const res = await beginTwoFAEnrollment('alice@example.com')
    expect(post).toHaveBeenCalledWith('/api/v1/auth/2fa/enroll', { account: 'alice@example.com' })
    expect(res.secret).toBe('JBSWY3')
  })

  it('confirms enrollment with id and code', async () => {
    post.mockResolvedValue({ data: { enabled: true } })
    const enabled = await confirmTwoFAEnrollment('e1', '123456')
    expect(post).toHaveBeenCalledWith('/api/v1/auth/2fa/confirm', { enrollment_id: 'e1', code: '123456' })
    expect(enabled).toBe(true)
  })

  it('disables with the current code only', async () => {
    post.mockResolvedValue({ data: { enabled: false } })
    const enabled = await disableTwoFA('654321')
    expect(post).toHaveBeenCalledWith('/api/v1/auth/2fa/disable', { code: '654321' })
    expect(enabled).toBe(false)
  })
})
