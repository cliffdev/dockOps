// Agent-only node form: onboarding needs just a name and an environment —
// there are no SSH fields anywhere; connectivity comes from the agent's
// outbound tunnel and its reported source address fills the host display.
export interface NodeForm {
  name: string
  env: string
  role_tag: string
  note: string
  // 阶段十七 P1-2：标签以逗号分隔编辑，提交时拆分为数组。
  labels: string
}

export interface NodeLike {
  name: string
  env: string
  role_tag?: string
  note?: string
  labels?: string[]
}

export function emptyNodeForm(): NodeForm {
  return {
    name: '', env: 'prod', role_tag: '', note: '', labels: '',
  }
}

export function nodeToForm(n: NodeLike): NodeForm {
  return {
    name: n.name,
    env: n.env,
    role_tag: n.role_tag || '',
    note: n.note || '',
    labels: (n.labels || []).join(', '),
  }
}
