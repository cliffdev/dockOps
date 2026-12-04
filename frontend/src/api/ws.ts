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

/** 服务端错误帧：{"ch":"err","msg":"…"}（终端/日志订阅失败时下发）。 */
export interface ErrFrame {
  ch: 'err'
  msg: string
}

export class DockOpsWS {
  private ws: WebSocket | null = null
  private onFrame: ((data: MetricsFrame | LogFrame | ControlFrame) => void) | null = null
  private onBinary: ((data: ArrayBuffer) => void) | null = null
  private onClose: (() => void) | null = null
  private closedByUser = false
  private heartbeat: ReturnType<typeof setInterval> | null = null
  /** 握手完成前缓冲的二进制输入（终端击键），订阅帧发出后按序补发。 */
  private pendingBinary: (ArrayBuffer | string)[] = []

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
    // 浏览器默认 binaryType 是 "blob"，而下方的收帧判断用
    // instanceof ArrayBuffer——终端回显/输出全部是二进制帧，Blob
    // 永远不匹配会被整体丢弃，表现为终端无法输入命令（键入有去无回）。
    this.ws.binaryType = 'arraybuffer'
    return new Promise<void>((resolve, reject) => {
      if (!this.ws) return reject(new Error('no socket'))
      this.ws.onopen = () => {
        this.startHeartbeat()
        // 缓冲击键不在这里 flush：订阅帧（工厂 .then 里发送）必须最先
        // 到达服务端，否则击键在通道建立前被当作 bad frame 丢弃。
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
    if (!this.ws) return
    // open() 异步握手（ticket 请求 + WS 连接）期间用户就可能开始打字；
    // CONNECTING 状态 send() 抛 InvalidStateError，击键会直接丢失。
    if (this.ws.readyState !== WebSocket.OPEN) {
      this.pendingBinary.push(data)
      return
    }
    this.ws.send(data)
  }

  /** 订阅帧发出后调用：按序补发握手期间缓冲的终端击键。 */
  flushPendingBinary() {
    const buffered = this.pendingBinary
    this.pendingBinary = []
    for (const b of buffered) {
      try { this.ws?.send(b) } catch { /* socket died mid-flush */ }
    }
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
    this.pendingBinary = []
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
  onError?: (msg: string) => void,
): DockOpsWS {
  const ws = new DockOpsWS(() => `/ws?ch=term&node=${encodeURIComponent(node)}&container=${encodeURIComponent(container)}`)
  ws.onBinaryFrame(onBinaryIn)
  ws.onTextFrame((d) => {
    // 服务端错误帧此前被静默丢弃，终端打不开时用户只看到黑屏；
    // 现在把 err.msg 上抛给调用方展示（如容器未运行、权限不足）。
    if (d && d.ch === 'err') {
      onError?.(String(d.msg || '终端会话被拒绝'))
      return
    }
    if (d && d.ev) onTextOut(d)
  })
  ws.onDisconnect(onDisconnect)
  // 订阅帧先发，击键缓冲后补发（顺序不可颠倒：服务端按订阅帧建立 exec）。
  ws.open('term')
    .then(() => {
      ws.send({ ch: 'term', node, container, cols, rows })
      ws.flushPendingBinary()
    })
    .catch(() => onDisconnect())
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
