import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { openImagesSession, openLogsSession, openTerminalSession } from './ws'

// FakeWebSocket enforces the real browser contract: send() throws while the
// socket is still CONNECTING. Frames sent before onopen are therefore lost
// (or throw), which is exactly the bug class under test.
class FakeWebSocket {
  static instances: FakeWebSocket[] = []
  static CONNECTING = 0
  static OPEN = 1
  static CLOSED = 3
  // 默认异步 open；需要精确控制时序的用例可关掉后手动 open()。
  static autoOpen = true

  // 真实浏览器默认 binaryType 是 "blob"——这是终端回显丢失缺陷的前提。
  binaryType = 'blob'
  readyState = FakeWebSocket.CONNECTING
  sent: string[] = []
  onopen: (() => void) | null = null
  onerror: ((ev: unknown) => void) | null = null
  onclose: (() => void) | null = null
  onmessage: ((ev: unknown) => void) | null = null

  constructor(public url: string) {
    FakeWebSocket.instances.push(this)
    if (FakeWebSocket.autoOpen) {
      setTimeout(() => this.open(), 0)
    }
  }

  open() {
    this.readyState = FakeWebSocket.OPEN
    this.onopen?.()
  }

  send(data: string) {
    if (this.readyState !== FakeWebSocket.OPEN) {
      throw new Error('InvalidStateError: WebSocket is not open')
    }
    this.sent.push(data)
  }

  close() {
    this.readyState = FakeWebSocket.CLOSED
    this.onclose?.()
  }
}

function installEnv() {
  FakeWebSocket.instances = []
  FakeWebSocket.autoOpen = true
  const store = new Map<string, string>()
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
      removeItem: (k: string) => store.delete(k),
    },
  })
  Object.defineProperty(globalThis, 'location', {
    configurable: true,
    value: { protocol: 'http:', host: 'localhost:3000' },
  })
  Object.defineProperty(globalThis, 'WebSocket', {
    configurable: true,
    value: FakeWebSocket,
  })
  // 默认 ticket 端点不可用：旧用例走 token 回退，避免真实网络请求。
  Object.defineProperty(globalThis, 'fetch', {
    configurable: true,
    value: vi.fn(async () => {
      throw new Error('offline')
    }),
  })
  setActivePinia(createPinia())
}

describe('ws channel subscriptions', () => {
  beforeEach(() => {
    installEnv()
  })

  // C5: logs never worked because the client only opened the socket and
  // never sent the {"ch":"logs"} subscription frame.
  it('openLogsSession sends the logs subscription frame after open', async () => {
    const ws = openLogsSession('prod-node-01', 'abc123', 200, () => {}, () => {})

    await vi.waitFor(() => {
      expect(FakeWebSocket.instances[0]?.sent.length).toBe(1)
    })
    expect(JSON.parse(FakeWebSocket.instances[0].sent[0])).toEqual({
      ch: 'logs',
      node: 'prod-node-01',
      container: 'abc123',
      tail: 200,
    })
    ws.close()
  })

  // M21 (same pattern, fixed together): the images subscription frame was
  // sent while the socket was still CONNECTING.
  it('openImagesSession sends the images subscription frame after open', async () => {
    const ws = openImagesSession('nginx:1.25', () => {}, () => {})

    await vi.waitFor(() => {
      expect(FakeWebSocket.instances[0]?.sent.length).toBe(1)
    })
    expect(JSON.parse(FakeWebSocket.instances[0].sent[0])).toEqual({
      ch: 'images',
      container: 'nginx:1.25',
    })
    ws.close()
  })

  // M27: 优先用一次性 ticket 握手，长期 access token 不再出现在 URL。
  it('uses a one-time ticket in the ws URL when the endpoint is available', async () => {
    Object.defineProperty(globalThis, 'fetch', {
      configurable: true,
      value: vi.fn(async () => ({ ok: true, json: async () => ({ ticket: 'tick-123' }) })),
    })
    const ws = openLogsSession('prod-node-01', 'abc123', 200, () => {}, () => {})

    await vi.waitFor(() => {
      expect(FakeWebSocket.instances.length).toBe(1)
    })
    const url = FakeWebSocket.instances[0].url
    expect(url).toContain('ticket=tick-123')
    expect(url).not.toContain('token=')
    ws.close()
  })

  // 回退路径：ticket 端点不可用时仍能建立连接（旧部署兼容）。
  it('falls back to the access token when the ticket endpoint fails', async () => {
    const ws = openLogsSession('prod-node-01', 'abc123', 200, () => {}, () => {})

    await vi.waitFor(() => {
      expect(FakeWebSocket.instances.length).toBe(1)
    })
    expect(FakeWebSocket.instances[0].url).toContain('token=')
    ws.close()
  })

  // 终端回归：binaryType 必须改成 arraybuffer。浏览器默认值是 "blob"，
  // 而收帧判断用 instanceof ArrayBuffer——终端输出全部是二进制帧，
  // Blob 永远不匹配，回显/提示符整体被丢弃，表现为“无法输入命令”。
  it('terminal session sets binaryType to arraybuffer and delivers binary frames', async () => {
    const onBinary = vi.fn()
    const ws = openTerminalSession('prod-node-01', 'abc123', 120, 32, onBinary, () => {}, () => {})

    await vi.waitFor(() => {
      expect(FakeWebSocket.instances.length).toBe(1)
    })
    const sock = FakeWebSocket.instances[0]
    expect(sock.binaryType).toBe('arraybuffer')

    // open 之后模拟服务端二进制帧（终端回显）
    sock.onmessage?.({ data: new Uint8Array([1, 2, 3]).buffer })
    await vi.waitFor(() => expect(onBinary).toHaveBeenCalledTimes(1))
    ws.close()
  })

  // 握手完成前的击键不得丢失（CONNECTING 时 send 会抛 InvalidStateError）：
  // 必须缓冲，open 后按序补发。
  it('terminal keystrokes sent before open are buffered and flushed in order', async () => {
    FakeWebSocket.autoOpen = false // 手动控制开门时机
    const ws = openTerminalSession('prod-node-01', 'abc123', 120, 32, () => {}, () => {}, () => {})

    await vi.waitFor(() => expect(FakeWebSocket.instances.length).toBe(1))
    const sock = FakeWebSocket.instances[0]
    expect(sock.readyState).toBe(FakeWebSocket.CONNECTING)
    ws.sendBinary('ls\r')
    // CONNECTING 期间不触发真实 send：缓冲区持有一个待发帧
    expect(sock.sent.length).toBe(0)

    sock.open()
    await vi.waitFor(() => {
      // 订阅帧 + 缓冲的击键
      expect(sock.sent.length).toBeGreaterThanOrEqual(2)
    })
    const frames = sock.sent.map((s) => {
      try { return JSON.parse(s) } catch { return s }
    })
    expect(frames[0]).toMatchObject({ ch: 'term' })
    expect(frames).toContain('ls\r')
    ws.close()
  })
})
