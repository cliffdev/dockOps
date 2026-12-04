<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref, shallowRef } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
// xterm 的 CSS 从未导入，字符格渲染无样式（光标/行高错乱），终端看似不可用。
import '@xterm/xterm/css/xterm.css'
import { openTerminalSession, type ControlFrame } from '@/api/ws'

const props = defineProps<{
  node: string
  container: string
  running: boolean
}>()
const emit = defineEmits<{ (e: 'error', msg: string): void }>()

const termEl = ref<HTMLDivElement>()
const term = shallowRef<Terminal | null>(null)
let ws: ReturnType<typeof openTerminalSession> | null = null
let fitAddon: FitAddon | null = null
let resizeObserver: ResizeObserver | null = null

function doFit() {
  try { fitAddon?.fit() } catch { /* container not visible */ }
}

onMounted(async () => {
  if (!props.running) {
    emit('error', '容器未运行，请先启动容器再打开终端')
    return
  }
  if (!termEl.value) return

  term.value = new Terminal({
    cursorBlink: true,
    scrollback: 2000,
    fontSize: 13,
    fontFamily: "'JetBrains Mono', 'Cascadia Code', Consolas, monospace",
    theme: {
      background: '#0d1117',
      foreground: '#c9d1d9',
      cursor: '#7ee787',
      selectionBackground: 'rgba(22,119,255,.3)',
      black: '#0d1117',
      red: '#ff7b72',
      green: '#7ee787',
      yellow: '#e3b341',
      blue: '#79c0ff',
      magenta: '#d2a8ff',
      cyan: '#56d4dd',
      white: '#c9d1d9',
      brightBlack: '#484f58',
      brightRed: '#ffa198',
      brightGreen: '#7ee787',
      brightYellow: '#ffa657',
      brightBlue: '#79c0ff',
      brightMagenta: '#d2a8ff',
      brightCyan: '#56d4dd',
      brightWhite: '#e6edf3',
    },
  })
  fitAddon = new FitAddon()
  term.value.loadAddon(fitAddon)
  term.value.open(termEl.value)
  await doFit()

  ws = openTerminalSession(
    props.node,
    props.container,
    term.value.cols,
    term.value.rows,
    (buf) => term.value?.write(new Uint8Array(buf)),
    (f: ControlFrame) => {
      if (f.ev === 'resize' && term.value) {
        doFit()
      }
      if (f.ev === 'exit') {
        term.value?.writeln(`\r\n\x1b[33m[进程已退出 code=${f.code ?? 0}]\x1b[0m`)
      }
    },
    () => term.value?.writeln('\r\n\x1b[33m[连接已断开]\x1b[0m'),
    // 服务端 err 帧（容器未运行 / 权限不足 / 环境隔离）上抛给弹窗展示。
    (msg) => {
      emit('error', msg)
      ws?.close()
      ws = null
    },
  )

  term.value.onData((data) => ws?.sendBinary(data))

  term.value.writeln(`\x1b[36mDockOps 终端 · ${props.node} / ${props.container.slice(0, 12)}\x1b[0m\r\n`)
  term.value.writeln(`\x1b[2mType "help" to list available commands.\x1b[0m\r\n`)

  // auto-fit on window resize
  window.addEventListener('resize', doFit)
  // auto-fit when container becomes visible (e.g. modal transition)
  if (typeof ResizeObserver !== 'undefined' && termEl.value) {
    resizeObserver = new ResizeObserver(() => doFit())
    resizeObserver.observe(termEl.value)
  }
  // also refit after DOM settles
  setTimeout(doFit, 100)
  setTimeout(doFit, 300)
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', doFit)
  resizeObserver?.disconnect()
  ws?.close()
  ws = null
  term.value?.dispose()
  term.value = null
})
</script>

<template>
  <div class="term-shell">
    <div class="term-bar">
      <div class="dots"><i></i><i></i><i></i></div>
      <span class="t-title">exec -it {{ container.slice(0, 12) }} /bin/sh</span>
      <span class="t-badge">sh</span>
    </div>
    <div ref="termEl" class="term"></div>
  </div>
</template>

<style scoped>
.term-shell {
  background: var(--term-bg, #0d1117);
  border-radius: 8px;
  overflow: hidden;
  border: 1px solid #1f2733;
  display: flex;
  flex-direction: column;
  height: 420px;
}

.term-bar {
  display: flex; align-items: center; gap: 8px;
  padding: 9px 14px;
  background: #161b22;
  border-bottom: 1px solid #21262d;
  flex-shrink: 0;
}
.term-bar .dots { display: flex; gap: 6px; }
.term-bar .dots i { width: 11px; height: 11px; border-radius: 50%; }
.term-bar .dots i:nth-child(1) { background: #ff5f56; }
.term-bar .dots i:nth-child(2) { background: #ffbd2e; }
.term-bar .dots i:nth-child(3) { background: #27c93f; }
.term-bar .t-title {
  font-family: 'JetBrains Mono', Consolas, monospace;
  font-size: 11.5px; color: #8b949e;
  flex: 1; text-align: center;
}
.term-bar .t-badge {
  font-size: 10px; color: #8b949e;
  border: 1px solid #30363d; padding: 1px 7px;
  border-radius: 4px;
  font-family: 'JetBrains Mono', Consolas, monospace;
}

.term {
  flex: 1;
  overflow: hidden;
  padding: 4px 8px;
  background: #0d1117;
}
.term :deep(.xterm) { height: 100%; padding: 8px 12px; }
.term :deep(.xterm-viewport) { overflow-y: auto !important; }
</style>
