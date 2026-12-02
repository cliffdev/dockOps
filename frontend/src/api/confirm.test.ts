import { beforeEach, describe, expect, it, vi } from 'vitest'

const post = vi.fn()
vi.mock('./client', () => ({
  api: { post: (...args: unknown[]) => post(...args) },
}))

import { confirmHeaders, issueConfirmToken } from './confirm'

describe('confirm token helper', () => {
  beforeEach(() => {
    post.mockReset()
    post.mockResolvedValue({ data: { confirm_token: 'tok-1' } })
  })

  it('issues a server-generated token and wraps it in headers', async () => {
    expect(await issueConfirmToken()).toBe('tok-1')
    expect(post).toHaveBeenCalledWith('/api/v1/auth/confirm', {})
    expect(await confirmHeaders()).toEqual({ headers: { 'X-Confirm-Token': 'tok-1' } })
  })

  it('refuses to proceed when the server omits the token', async () => {
    post.mockResolvedValue({ data: {} })
    await expect(issueConfirmToken()).rejects.toThrow('确认令牌签发失败')
    await expect(confirmHeaders()).rejects.toThrow('确认令牌签发失败')
  })

  it('propagates issuance failures (e.g. session expired)', async () => {
    post.mockRejectedValue(new Error('401'))
    await expect(confirmHeaders()).rejects.toThrow('401')
    expect(post).toHaveBeenCalledTimes(1)
  })
})
