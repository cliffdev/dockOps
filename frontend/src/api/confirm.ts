import { api } from './client'

// 删除类等敏感操作需一次性确认令牌（后端校验 X-Confirm-Token 头，缺失/过期/
// 复用统一 403/4032）。令牌一次性使用：每个敏感请求前独立签发，不可复用。
export async function issueConfirmToken(): Promise<string> {
  const res = await api.post('/api/v1/auth/confirm', {})
  const tok = res.data?.confirm_token
  if (!tok) throw new Error('确认令牌签发失败')
  return tok
}

// 单个敏感请求的便捷封装：签发令牌并返回带 X-Confirm-Token 的请求配置。
export async function confirmHeaders(): Promise<{ headers: Record<string, string> }> {
  const tok = await issueConfirmToken()
  return { headers: { 'X-Confirm-Token': tok } }
}
