import { useAuthStore } from '@/stores/auth'

// WS client per design §4: single endpoint /ws, channels term|logs|ping.
// M27: 握手凭据优先使用一次性 ticket（POST /auth/ws-ticket），避免把长期
// access token 放进 URL（会进入代理与浏览器历史）。ticket 获取失败时回退
// 到 ?token=，保证旧部署仍可用。

export type WsChannel = 'term' | 'logs' | 'ping' | 'metrics' | 'images'

/** 心跳间隔：服务端 90s 无帧判定半开连接，这里 25s 一次留足余量。 */
const HEARTBEAT_MS = 25_000

export interface TermOpen {
  ch: 'term'
  node: string
  container: string
  cols: number
  rows: number
}

export interface LogsOpen {
  ch: 'logs'
  node: string
  container: string
  tail: number
}

export interface MetricsOpen {
  ch: 'metrics'
  scope: 'node' | 'container'
  id: string
  interval?: number
}

export interface MetricsFrame {
  ch: 'metrics'
  scope: 'node' | 'container'
  id: string
  data: {
    cpu: number
    mem_used: number
    mem_total: number
    disk_used: number
    disk_total: number
    net_rx: number
    net_tx: number
    t: number
  }
}

export interface LogFrame {
  t: string
  lv: string // INFO|WARN|ERROR
  msg: string
}

export interface ControlFrame {
  ev: 'resize' | 'exit'
  cols?: number
  rows?: number
  code?: number
}

export class DockOpsWS {
  private ws: WebSocket | null = null
  private onFrame: ((data: MetricsFrame | LogFrame | ControlFrame) => void) | null = null
  private onBinary: ((data: ArrayBuffer) => void) | null = null
  private onClose: (() => void) | null = null
  private closedByUser = false
  private heartbeat: ReturnType<typeof setInterval> | null = null

  constructor(
    private url: (channel: WsChannel) => string,
  ) {}

  /** 获取握手凭据：一次性 ticket 优先，失败回退 access token。 */
  private async credential(): Promise<string> {
    const auth = useAuthStore()
    try {
      const res = await fetch('/api/v1/auth/ws-ticket', {
        method: 'POST',
        headers: { Authorization: `Bearer ${auth.token}` },
      })
      if (res.ok) {
        const data = await res.json()
        if (data && data.ticket) return `ticket=${encodeURIComponent(data.ticket)}`
      }
    } catch {
      /* 网络失败时回退 */
    }
    return `token=${encodeURIComponent(auth.token)}`
  }

  /** Opens a channel subscription; resolves once the socket is live. */
  async open(channel: WsChannel) {
    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    const cred = await this.credential()
    const url = `${proto}://${location.host}${this.url(channel)}&${cred}`
    this.ws = new WebSocket(url)
    return new Promise<void>((resolve, reject) => {
      if (!this.ws) return reject(new Error('no socket'))
      this.ws.onopen = () => {
        this.startHeartbeat()
        resolve()
      }
      this.ws.onerror = () => reject(new Error('ws error'))
      this.ws.onclose = () => {
        this.stopHeartbeat()
        if (!this.closedByUser && this.onClose) this.onClose()
      }
      this.ws.onmessage = (ev) => {
        if (typeof ev.data === 'string') {
          try {
            const parsed = JSON.parse(ev.data)
            if (parsed.ch === 'err') {
              if (this.onFrame) this.onFrame(parsed)
              return
            }
            if (this.onFrame) this.onFrame(parsed)
          } catch {
            /* ignore malformed frames */
          }
        } else if (ev.data instanceof ArrayBuffer) {
          if (this.onBinary) this.onBinary(ev.data)
        }
      }
    })
  }

  send(frame: object) {
    this.ws?.send(JSON.stringify(frame))
  }

  sendBinary(data: ArrayBuffer | string) {
    this.ws?.send(data)
  }

  onTextFrame(cb: (data: any) => void) { this.onFrame = cb }
  onBinaryFrame(cb: (data: ArrayBuffer) => void) { this.onBinary = cb }
  onDisconnect(cb: () => void) { this.onClose = cb }

  /** M27：静默 90s 服务端会断开，定时 ping 保活。 */
  private startHeartbeat() {
    this.stopHeartbeat()
    this.heartbeat = setInterval(() => {
      try {
        this.ws?.send(JSON.stringify({ ch: 'ping' }))
      } catch {
        /* socket closed between checks */
      }
    }, HEARTBEAT_MS)
  }

  private stopHeartbeat() {
    if (this.heartbeat) {
      clearInterval(this.heartbeat)
      this.heartbeat = null
    }
  }

  close() {
    this.closedByUser = true
    this.stopHeartbeat()
    this.ws?.close()
    this.ws = null
  }
}

/** Convenience factory for a metrics subscription (P3 ﾧ3.2). */
export function openMetricsSession(
  scope: 'node' | 'container',
  id: string,
  onFrame: (f: MetricsFrame) => void,
  onDisconnect: () => void,
): DockOpsWS {
  const ws = new DockOpsWS(() => `/ws?ch=metrics&scope=${scope}&id=${encodeURIComponent(id)}`)
  ws.onTextFrame((d) => { if (d && d.ch === 'metrics' && d.data) onFrame(d as MetricsFrame) })
  ws.onDisconnect(onDisconnect)
  ws.open('metrics').then(() => ws.send({ ch: 'metrics', scope, id, interval: 15000 })).catch(() => onDisconnect())
  return ws
}

/** Convenience factory for a logs channel session. */
export function openLogsSession(
  node: string,
  container: string,
  tail: number,
  onFrame: (f: LogFrame) => void,
  onDisconnect: () => void,
): DockOpsWS {
  const ws = new DockOpsWS(() => `/ws?ch=logs&node=${encodeURIComponent(node)}&container=${encodeURIComponent(container)}&tail=${tail}`)
  ws.onTextFrame((d) => { if (d && d.msg !== undefined) onFrame(d) })
  ws.onDisconnect(onDisconnect)
  // The backend dispatches on subscription frames only: sending before the
  // socket is OPEN throws InvalidStateError and the stream never starts (C5).
  ws.open('logs')
    .then(() => ws.send({ ch: 'logs', node, container, tail }))
    .catch(() => onDisconnect())
  return ws
}

/** Convenience factory for a terminal session (term channel). */
export function openTerminalSession(
  node: string,
  container: string,
  cols: number,
  rows: number,
  onBinaryIn: (data: ArrayBuffer) => void,
  onTextOut: (f: ControlFrame) => void,
  onDisconnect: () => void,
): DockOpsWS {
  const ws = new DockOpsWS(() => `/ws?ch=term&node=${encodeURIComponent(node)}&container=${encodeURIComponent(container)}`)
  ws.onBinaryFrame(onBinaryIn)
  ws.onTextFrame((d) => { if (d && d.ev) onTextOut(d) })
  ws.onDisconnect(onDisconnect)
  ws.open('term').then(() => ws.send({ ch: 'term', node, container, cols, rows })).catch(() => onDisconnect())
  return ws
}

/** Image pull progress session (ch:"images", phase 4.2). */
export interface ImagesOpen {
  ch: 'images'
  container: string // image ref travels in the "container" field
}

export interface ImagesFrame {
  ch: 'images'
  ref: string
  data: { stage: string; progress: number; layer?: string; message?: string }
}

export function openImagesSession(
  ref: string,
  onFrame: (f: ImagesFrame) => void,
  onDisconnect: () => void,
): DockOpsWS {
  const ws = new DockOpsWS(() => `/ws?ch=images&container=${encodeURIComponent(ref)}`)
  ws.onTextFrame((d) => { if (d && d.ch === 'images' && d.data) onFrame(d as ImagesFrame) })
  ws.onDisconnect(onDisconnect)
  // Subscribe only once the socket is OPEN (same contract as logs/term).
  ws.open('images')
    .then(() => ws.send({ ch: 'images', container: ref }))
    .catch(() => onDisconnect())
  return ws
}
