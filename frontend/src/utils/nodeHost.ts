// 节点「主机 IP」列：后端把 Agent 上报的多个网卡地址以 ", " 拼接存入
// ops_nodes.host。展示前拆分为独立条目，一列多行显示。
export function hostIPs(host?: string | null): string[] {
  return (host || '')
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
}

// 单行场景（仪表盘节点摘要）用 " / " 连接，避免换行破坏行高。
export function hostText(host?: string | null): string {
  return hostIPs(host).join(' / ')
}
