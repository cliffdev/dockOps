<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount, watch, nextTick } from 'vue'
import { openLogsSession, type LogFrame } from '@/api/ws'

const props = defineProps<{
  node: string
  container: string
  autoRefresh: boolean
}>()
const emit = defineEmits<{ (e: 'downloaded'): void }>()

interface LogLine { t: string; lv: string; msg: string; raw: string }

const lines = ref<LogLine[]>([])
const filter = ref('')
const follow = ref(true)
const autoRef = ref(props.autoRefresh)
let ws: ReturnType<typeof openLogsSession> | null = null
let timer: ReturnType<typeof setInterval> | null = null
const bodyEl = ref<HTMLDivElement>()

function levelClass(lv: string) {
  const l = lv.toUpperCase()
  if (l === 'ERROR') return 'lv-e'
  if (l === 'WARN')  return 'lv-w'
  if (l === 'DEBUG') return 'lv-d'
  return 'lv-i'
}

function connect() {
  disconnect()
  ws = openLogsSession(props.node, props.container, 200,
    (f: LogFrame) => {
      lines.value.push({ t: f.t, lv: f.lv, msg: f.msg, raw: `${f.t} ${f.lv} ${f.msg}` })
      if (lines.value.length > 2000) lines.value = lines.value.slice(-1500)
    },
    () => { /* stream ended */ },
  )
}

function disconnect() {
  ws?.close()
  ws = null
}

onMounted(connect)
onBeforeUnmount(() => {
  disconnect()
  if (timer) { clearInterval(timer); timer = null }
})

watch(() => [props.node, props.container], connect)
watch(follow, (v) => {
  if (v) { connect(); nextTick(() => { if (bodyEl.value) bodyEl.value.scrollTop = bodyEl.value.scrollHeight }) }
  else disconnect()
})
// phase 4.2: auto-refresh no longer fabricates log lines — the WS
// follow stream is the source of truth; auto-refresh just reconnects
// the session so a stalled stream resumes.
watch(() => props.autoRefresh, (v) => {
  autoRef.value = v
  if (v) {
    connect()
  } else {
    disconnect()
  }
}, { immediate: true })

// highlight matched keyword in message text
function highlight(msg: string): string {
  const kw = filter.value.trim()
  if (!kw) return escapeHtml(msg)
  const escaped = kw.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const re = new RegExp(`(${escaped})`, 'gi')
  return escapeHtml(msg).replace(re, '<mark>$1</mark>')
}

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

const filtered = computed(() => {
  const kw = filter.value.trim().toLowerCase()
  if (!kw) return lines.value
  return lines.value.filter((l) => l.raw.toLowerCase().includes(kw))
})

const statText = computed(() => {
  const kw = filter.value.trim()
  const total = lines.value.length
  const highlight = kw ? lines.value.filter(l => l.msg.toLowerCase().includes(kw.toLowerCase())).length : 0
  return `${total} 行 · 高亮 ${highlight} 条`
})

function download() {
  const blob = new Blob(lines.value.map((l) => l.raw), { type: 'text/plain' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${props.container.slice(0, 12)}.log`
  a.click()
  URL.revokeObjectURL(url)
  emit('downloaded')
}

function clearScreen() {
  lines.value = []
  filter.value = ''
}
</script>

<template>
  <div class="log-viewer">
    <div class="log-head">
      <span class="lv-title">docker logs -f {{ container.slice(0, 12) }}</span>
      <input v-model="filter" class="input" placeholder="过滤关键词，高亮匹配行" />
      <span class="switch sm" :class="{ on: autoRef }" @click="autoRef = !autoRef" title="自动刷新"></span>
      <span class="auto-label">自动刷新</span>
      <button class="icon-btn" @click="download" title="下载日志" style="color:#8b949e">⬇</button>
      <button class="icon-btn" @click="clearScreen" title="清屏" style="color:#8b949e">⌫</button>
    </div>
    <div ref="bodyEl" class="log-body">
      <div v-for="(l, i) in filtered" :key="i" class="l-line">
        <span class="l-t">{{ l.t }}</span>
        <span class="l-lv" :class="levelClass(l.lv)">{{ l.lv.toUpperCase() }}</span>
        <span class="l-msg" v-html="highlight(l.msg)"></span>
      </div>
      <div v-if="!filtered.length" class="log-empty-tip">日志已清空 · 等待新输出</div>
    </div>
    <div class="log-foot">
      <span>{{ statText }}</span>
      <div class="autoscroll">
        <span>跟随滚动</span>
        <span class="switch sm" :class="{ on: follow }" @click="follow = !follow"></span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.log-viewer {
  /* 空态提示以本容器定位；缺了这句 .log-empty-tip 的 inset:0 会相对
     .overlay 铺满整个视口，清屏后拦截关闭按钮与遮罩点击（P0）。 */
  position: relative;
  background: var(--term-bg, #0d1117);
  border-radius: 8px;
  border: 1px solid #1f2733;
  display: flex;
  flex-direction: column;
  height: 420px;
  overflow: hidden;
}

/* head */
.log-head {
  display: flex; align-items: center; gap: 10px;
  padding: 9px 14px; background: #161b22;
  border-bottom: 1px solid #21262d; flex-wrap: wrap;
}
.log-head .lv-title {
  font-family: 'JetBrains Mono', Consolas, monospace;
  font-size: 11.5px; color: #8b949e; flex: 1;
}
.log-head .input {
  height: 26px; font-size: 12px;
  background: #0d1117; border-color: #30363d; color: #c9d1d9; width: 170px;
}
.log-head .input:focus { box-shadow: 0 0 0 2px rgba(22,119,255,.2); }
.auto-label { font-size: 11px; color: #8b949e; }

/* body */
.log-body {
  flex: 1; overflow-y: auto;
  padding: 10px 14px;
  font-family: 'JetBrains Mono', 'Cascadia Code', Consolas, monospace;
  font-size: 12px; line-height: 1.7; color: #a8b3bf;
}
.l-line { display: flex; gap: 0; white-space: pre-wrap; word-break: break-all; }
.l-t { color: #54667a; margin-right: 8px; user-select: none; flex-shrink: 0; }
.l-lv { font-weight: 700; margin-right: 8px; flex-shrink: 0; }
.l-msg { color: #c9d1d9; word-break: break-all; }
.lv-i { color: #58a6ff; }
.lv-w { color: #e3b341; }
.lv-e { color: #ff7b72; }
.lv-d { color: #8b949e; }
.log-body :deep(mark) { background: rgba(250,173,20,.4); color: #fff39c; border-radius: 2px; padding: 0 1px; }

.log-empty-tip {
  position: absolute; inset: 0;
  display: flex; align-items: center; justify-content: center;
  color: #54667a; font-size: 12px;
  pointer-events: none; /* 仅作提示，不得拦截下方滚动与按钮 */
}

/* foot */
.log-foot {
  display: flex; align-items: center; gap: 8px;
  padding: 8px 14px; border-top: 1px solid #21262d;
  background: #161b22; font-size: 11px; color: #8b949e;
}
.autoscroll { margin-left: auto; display: flex; align-items: center; gap: 7px; }

/* switch */
.switch {
  width: 38px; height: 21px; border-radius: 11px;
  background: rgba(0,0,0,.25); position: relative;
  cursor: pointer; transition: background .2s; flex-shrink: 0; display: inline-block;
}
.switch .knob {
  position: absolute; top: 2px; left: 2px;
  width: 17px; height: 17px; border-radius: 50%;
  background: #fff; box-shadow: 0 1px 3px rgba(0,0,0,.25);
  transition: left .2s cubic-bezier(.4,0,.2,1);
}
.switch.on { background: var(--primary, #1677ff); }
.switch.on .knob { left: 19px; }
.switch.sm { width: 30px; height: 17px; }
.switch.sm .knob { width: 13px; height: 13px; top: 2px; left: 2px; }
.switch.sm.on .knob { left: 15px; }

/* icon-btn */
.icon-btn {
  width: 28px; height: 28px; border-radius: 5px;
  display: inline-flex; align-items: center; justify-content: center;
  cursor: pointer; color: var(--text-2); transition: .15s;
  border: none; background: transparent; font-size: 14px;
}
.icon-btn:hover { background: var(--primary-bg); color: var(--primary); }
</style>
