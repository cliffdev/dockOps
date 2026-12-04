// 节点环境枚举的唯一中文映射（表格、详情、筛选均使用）。
// 后端枚举固定为 prod / staging / dev（internal/node 校验一致）。
const ENV_LABELS: Record<string, string> = {
  prod: '生产',
  staging: '预发',
  dev: '开发',
}

export function envLabel(env?: string): string {
  if (!env) return '—'
  return ENV_LABELS[env] ?? env
}

// 与原型一致的环境标签配色：生产蓝、预发橙、开发绿，未知灰。
export function envTagClass(env?: string): string {
  switch (env) {
    case 'prod': return 'tag-info'
    case 'staging': return 'tag-warn'
    case 'dev': return 'tag-success'
    default: return 'tag-gray'
  }
}
