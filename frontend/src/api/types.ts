export interface ContainerRow {
  id: string
  name: string
  image: string
  status: string
  node_id: number
  node: string
  env: string
  cpu_pct: number
  mem_pct: number
  created: string
  ports: string
}

export interface ContainerListResult {
  items: ContainerRow[]
  total: number
  page: number
  pages: number
}

export interface ImageRow {
  id: string
  repo: string
  tag: string
  ref: string
  digest: string
  node_id: number
  node: string
  size_mb: number
  referenced: number
  // 镜像构建时间（RFC3339）；docker 未返回时为空
  created_at?: string
}

export interface VolumeRow {
  name: string
  driver: string
  node_id: number
  node: string
  env: string
  size_mb?: number
  note?: string
  mountpoint?: string
  created_at?: string
  // 挂载容器数；undefined 表示该节点统计失败（显示 —），0 表示确实未挂载
  containers?: number
}

export interface NetworkRow {
  name: string
  id?: string
  driver: string
  scope: string
  subnet?: string
  gateway?: string
  node_id: number
  node: string
  containers?: number
  internal?: boolean
  ipam?: boolean
  created_at?: string
}

export interface DraftPayload {
  name: string
  image: string
  node_id: number
  step: number
  ports?: PortCfg[]
  env_vars?: EnvVarCfg[]
  workdir?: string
  command?: string[]
  restart?: string
  mounts?: MountCfg[]
  network?: NetworkCfg
}

export interface PortCfg { host: number; container: number; protocol: string }
export interface EnvVarCfg { k: string; v: string }
export interface MountCfg { type: 'volume' | 'bind' | 'tmpfs'; source: string; target: string; mode: 'rw' | 'ro' }
export interface NetworkCfg { mode: string; aliases: string[] }

export interface BatchResult {
  id: string
  node_id: number
  action: string
  ok: boolean
  err?: string
}

// error payload shape used by the API (code + error)
export interface ApiError { code: number; error: string }

export interface AuditRecord {
  id: string
  user: string
  node: string
  type: string
  action: string
  result: 'success' | 'error'
  time: string
  params: string
}

export interface MonitorNode {
  id: number
  name: string
  host?: string
  ip: string
  docker: string
  os: string
  cores: number
  mem: number
  status: 'online' | 'offline'
  cpu: number
  memu: number
  disk: number
  role: string
  // 节点规格快照（/api/v1/nodes 实际返回字段）：docker 版本、系统、核数与内存字节
  mem_total?: number
  facts_updated_at?: string
}

export interface SeriesPoint { time: string; value: number }

// ─── P3: Monitor metrics ─────────────────────────────────────

export interface MonitorMemPoint { used: number; total: number }
export interface MonitorDiskIOPoint { read: number; write: number }
export interface MonitorNetPoint { rx: number; tx: number }

export interface MetricsResult {
  node_id: number
  has_data: boolean
  cpu: number[]
  mem: MonitorMemPoint[]
  disk_io: MonitorDiskIOPoint[]
  net: MonitorNetPoint[]
  labels: string[]
}

export interface TopContainer {
  node_id: number
  container: string
  name: string
  cpu: number
  mem_usage: number
  mem_limit: number
  net_rx: number
  net_tx: number
  t: number
}

// ─── P3: Notifications ──────────────────────────────────────

export interface NotificationItem {
  id: number
  type: string
  node_id?: number
  node_name?: string
  title: string
  body?: string
  severity: 'info' | 'warning' | 'critical'
  read: boolean
  created_at: string
  read_at?: string
}
