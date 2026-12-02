import { api } from './client'

export interface TwoFAEnrollment {
  enrollment_id: string
  secret: string
  otpauth_url: string
}

// Self-service 2FA management. Every route derives the actor from the JWT —
// callers never send a user id. The enrollment secret is returned by the
// server exactly once and is never sent back in a follow-up request.
export async function fetchTwoFAStatus(): Promise<boolean> {
  const res = await api.get('/api/v1/auth/2fa/status')
  return !!res.data?.enabled
}

export async function beginTwoFAEnrollment(account: string): Promise<TwoFAEnrollment> {
  const res = await api.post('/api/v1/auth/2fa/enroll', { account })
  return res.data as TwoFAEnrollment
}

export async function confirmTwoFAEnrollment(enrollmentId: string, code: string): Promise<boolean> {
  const res = await api.post('/api/v1/auth/2fa/confirm', { enrollment_id: enrollmentId, code })
  return !!res.data?.enabled
}

export async function disableTwoFA(code: string): Promise<boolean> {
  const res = await api.post('/api/v1/auth/2fa/disable', { code })
  return !!res.data?.enabled
}
