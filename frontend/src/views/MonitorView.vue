<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import type { MetricsResult, TopContainer } from '@/api/types'
import Icon from '@/components/Icon.vue'
import LineChart from '@/components/LineChart.vue'
import { openMetricsSession, type MetricsFrame } from '@/api/ws'
import { fmtNum } from '@/utils/chartFmt'

const router = useRouter()

const loading = ref(true)
const error = ref('')

// filter state
const range = ref<'1h' | '6h' | '24h' | '7d'>('6h')
const nodeId = ref<number | ''>('')
const autoRefresh = ref(true)
const nodes = ref<{ id: number; name: string }[]>([])
const nodeName = (id: number) => nodes.value.find((n) => n.id === id)?.name ?? `#${id}`

// metric data
const metrics = ref<MetricsResult | null>(null)
const topContainers = ref<TopContainer[]>([])
const sortKey = ref<'cpu' | 'mem' | 'net'>('cpu')

let wsSession: { close: () => void } | null = null
let pollTimer: ReturnType<typeof setInterval> | null = null

interface ChartCard {
  title: string; sub: string; unit: string; now?: number
  series: { name: string; color: string; values: number[]; dash?: boolean }[]
}

// mutable series: HTTP poll replaces, WS live frames append (phase 4.2)
const cpuSeries = ref<number[]>([])
const memSeries = ref<number[]>([])
const diskReadSeries = computed(() => (metrics.value?.disk_io ?? []).map((d) => d.read / 1024 / 1024))
const diskWriteSeries = computed(() => (metrics.value?.disk_io ?? []).map((d) => d.write / 1024 / 1024))
const netRXSeries = computed(() => (metrics.value?.net ?? []).map((n) => n.rx / 1024 / 1024))
const netTXSeries = computed(() => (metrics.value?.net ?? []).map((n) => n.tx / 1024 / 1024))
const labels = computed(() => metrics.value?.labels ?? [])

const cpuNow = computed(() => cpuSeries.value.at(-1) ?? 0)
const memNow = computed(() => memSeries.value.at(-1) ?? 0)
const charts = computed<ChartCard[]>(() => [
  {
    title: 'CPU 使用率', sub: nodeId.value ? '单节点' : '全部在线节点聚合', unit: '%',
    series: [{ name: 'CPU', color: '#1677ff', values: cpuSeries.value }],
    now: cpuNow.value,
  },
  {
    title: '内存使用率', sub: '当前 ' + fmtNum(memNow.value) + '%', unit: '%',
    series: [{ name: '内存', color: '#13c2c2', values: memSeries.value }],
    now: memNow.value,
  },
  {
    title: '磁盘 IO', sub: '读写双线 · MB/s', unit: '',
    series: [
      { name: '读', color: '#1677ff', values: diskReadSeries.value },
      { name: '写', color: '#fa8c16', values: diskWriteSeries.value, dash: true },
    ],
  },
  {
    title: '网络流量', sub: '收发双线 · MB/s', unit: '',
    series: [
      { name: '接收', color: '#722ed1', values: netRXSeries.value },
      { name: '发送', color: '#13c2c2', values: netTXSeries.value, dash: true },
    ],
  },
])

const sortedTop = computed(() =>
  [...topContainers.value].sort((a, b) => {
    if (sortKey.value === 'cpu') return b.cpu - a.cpu
    if (sortKey.value === 'mem') return b.mem_usage - a.mem_usage
    return (b.net_rx + b.net_tx) - (a.net_rx + a.net_tx)
  }),
)
// 原型 seg 使用中文文案
const rangeLabels: Record<string, string> = { '1h': '近 1 小时', '6h': '近 6 小时', '24h': '近 24 小时', '7d': '近 7 天' }

// agent 上报的 mem/net 均为字节
function memMB(c: TopContainer): number { return c.mem_usage / 1024 / 1024 }
function memPct(c: TopContainer): number {
  return c.mem_limit > 0 ? (c.mem_usage / c.mem_limit) * 100 : 0
}
function netMB(bytes: number): string { return fmtNum(bytes / 1024 / 1024) }
function gotoContainer(c: TopContainer) {
  router.push({ name: 'containers', query: { kw: c.name } })
}

async function loadNodes() {
  try {
    const res = await api.get('/api/v1/nodes', { params: { env: '' } })
    nodes.value = (res.data as any[]).map((n) => ({ id: n.id, name: n.name }))
  } catch { /* ignore */ }
}

async function loadMetrics() {
  try {
    const params: Record<string, string> = { range: range.value }
    if (nodeId.value) params.node = String(nodeId.value)
    const res = await api.get('/api/v1/monitor', { params })
    metrics.value = res.data
    cpuSeries.value = res.data.cpu ?? []
    memSeries.value = (res.data.mem ?? []).map((m: any) => (m.total > 0 ? (m.used / m.total) * 100 : 0))
    error.value = ''
  } catch (e: any) {
    error.value = e.message || '加载失败'
  } finally {
    loading.value = false
  }
}

async function loadTopContainers() {
  // TOP 8 from the real stats channel (previously a mock shim zeroing
  // mem/net — phase 4.2)
  try {
    const params: Record<string, string> = {}
    if (nodeId.value) params.node = String(nodeId.value)
    const res = await api.get('/api/v1/monitor/top', { params: { ...params, sort: sortKey.value } })
    topContainers.value = (res.data.items ?? []) as TopContainer[]
  } catch { /* ignore */ }
}

async function exportSnapshot() {
  try {
    const res = await api.post('/api/v1/monitor/snapshot/export', {}, { responseType: 'blob' })
    const url = URL.createObjectURL(res.data as Blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `dockops-monitor-${new Date().toISOString().slice(0, 10)}.csv`
    a.click()
    URL.revokeObjectURL(url)
  } catch (e: any) {
    error.value = e.message || '导出失败'
  }
}

function setRange(r: typeof range.value) {
  range.value = r
  loadMetrics()
}
function setSort(k: typeof sortKey.value) {
  sortKey.value = k
  loadTopContainers()
}
function setNode(n: number | '') {
  nodeId.value = n
  loadMetrics()
}

function toggleAutoRefresh() {
  autoRefresh.value = !autoRefresh.value
  if (autoRefresh.value) {
    startAutoRefresh()
  } else {
    stopAutoRefresh()
  }
}

function startAutoRefresh() {
  stopAutoRefresh()
  if (!autoRefresh.value) return
  pollTimer = setInterval(() => { loadMetrics(); loadTopContainers() }, 15000)
  // WS live push — frame carries the latest sample directly
  if (nodeId.value) {
    wsSession = openMetricsSession('node', String(nodeId.value), (f: MetricsFrame) => {
      const d = f.data
      cpuSeries.value = [...cpuSeries.value, d.cpu].slice(-960)
      memSeries.value = [...memSeries.value, d.mem_total > 0 ? (d.mem_used / d.mem_total) * 100 : 0].slice(-960)
      loadTopContainers()
    }, () => {
      wsSession = null
    })
  }
}
function stopAutoRefresh() {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = null }
  if (wsSession) { wsSession.close(); wsSession = null }
}

onMounted(async () => {
  await loadNodes()
  await loadMetrics()
  await loadTopContainers()
  loading.value = false
  startAutoRefresh()
})

onBeforeUnmount(() => { stopAutoRefresh() })
</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <div class="page-title">监控中心</div>
        <div class="page-sub">节点与容器资源实时监控：CPU、内存、磁盘 IO、网络流量与容器 TOP 排名。</div>
      </div>
    </div>

    <!-- filter bar -->
    <div class="filter-bar">
      <div class="filter-item">
        <span class="fl">节点</span>
        <select v-model="nodeId" @change="setNode(nodeId === '' ? '' : Number(nodeId))" style="padding:4px 8px;border:1px solid var(--border);border-radius:4px;font-size:12.5px">
          <option value="">全部节点</option>
          <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}</option>
        </select>
      </div>
      <div class="filter-item"><span class="fl">时间范围</span>
        <div class="seg">
          <span v-for="r in (['1h', '6h', '24h', '7d'] as const)" :key="r" class="si" :class="{ on: range === r }" @click="setRange(r)">{{ rangeLabels[r] }}</span>
        </div>
      </div>
      <div class="filter-item"><span class="fl">自动刷新</span>
        <div class="switch-row">
          <span class="switch" :class="{ on: autoRefresh }" @click="toggleAutoRefresh"><span class="knob"></span></span>
          <span class="subtle" style="font-size:12px">每 15s</span>
        </div>
      </div>
      <div class="filter-spacer"></div>
      <button class="btn btn-default" @click="exportSnapshot"><Icon name="download" :size="14" /> 导出快照</button>
    </div>

    <div v-if="error" class="alert-banner" style="background:var(--error-bg)"><Icon name="alert-circle" :size="14" /> {{ error }} <span class="link" @click="loadMetrics">重试</span></div>

    <!-- 4 charts -->
    <div v-if="!loading" class="monitor-grid">
      <div v-for="c in charts" :key="c.title" class="card">
        <div class="card-head"><div class="ct">{{ c.title }} <span v-if="c.now != null" class="badge-run">{{ fmtNum(c.now, c.unit) }}</span> <span class="sub">{{ c.sub }}</span></div></div>
        <div class="card-body">
          <div class="chart-legend" style="justify-content:flex-end;margin-bottom:6px">
            <span v-for="s in c.series" :key="s.name" class="lg" :style="{ color: s.color }"><i></i>{{ s.name }}</span>
          </div>
          <LineChart :labels="labels" :series="c.series" :height="200" :unit="c.unit" />
        </div>
      </div>
    </div>
    <div v-else class="grid-4">
      <div v-for="i in 4" :key="i" class="skel" style="height:280px;border-radius:8px"></div>
    </div>

    <!-- container TOP 8 -->
    <div class="card" style="margin-top:16px">
      <div class="card-head">
        <div class="ct"><Icon name="box" :size="16" /> 容器 TOP 8</div>
        <div class="seg">
          <span class="si" :class="{ on: sortKey === 'cpu' }" @click="setSort('cpu')">CPU</span>
          <span class="si" :class="{ on: sortKey === 'mem' }" @click="setSort('mem')">内存</span>
          <span class="si" :class="{ on: sortKey === 'net' }" @click="setSort('net')">网络</span>
        </div>
      </div>
      <div v-if="!loading" class="tbl-wrap">
        <table class="tbl">
          <thead><tr>
            <th style="width:60px">排名</th><th>容器</th><th>节点</th><th>CPU 使用率</th><th>内存</th><th>内存使用率</th><th>网络 IO（入/出）</th><th style="width:70px">操作</th>
          </tr></thead>
          <tbody>
            <tr v-for="(c, i) in sortedTop" :key="c.container">
              <td><span class="rank-badge" :class="{ top3: i < 3 }">#{{ i + 1 }}</span></td>
              <td><div class="cell-main"><Icon name="box" :size="13" /> {{ c.name }}</div></td>
              <td class="subtle">{{ nodeName(c.node_id) }}</td>
              <td>
                <div class="cbar">
                  <span class="track"><span class="fill" :class="{ hot: c.cpu > 60, crit: c.cpu > 80 }" :style="{ width: Math.min(100, c.cpu) + '%' }"></span></span>
                  <span class="cv">{{ c.cpu.toFixed(1) }}%</span>
                </div>
              </td>
              <td style="font-variant-numeric:tabular-nums">{{ fmtNum(memMB(c)) }} MB</td>
              <td>
                <div class="cbar">
                  <span class="track"><span class="fill" :class="{ hot: memPct(c) > 60, crit: memPct(c) > 80 }" :style="{ width: Math.min(100, memPct(c)) + '%' }"></span></span>
                  <span class="cv">{{ memPct(c).toFixed(1) }}%</span>
                </div>
              </td>
              <td class="mono" style="font-size:12px">{{ netMB(c.net_rx) }} / {{ netMB(c.net_tx) }} MB</td>
              <td class="ops"><button class="op pri" @click="gotoContainer(c)"><Icon name="eye" :size="12" />详情</button></td>
            </tr>
            <tr v-if="!sortedTop.length"><td colspan="8"><div class="empty"><Icon name="box" :size="34" class="e-ic" /><div class="e-t">无运行中容器</div><div class="e-d">选定节点暂无运行容器，或 Agent 指标尚未上报</div></div></td></tr>
          </tbody>
        </table>
      </div>
      <div v-else class="card-body"><div class="skel" style="height:200px"></div></div>
    </div>

    <div class="footer-note"><span>DockOps · 企业容器管理平台</span><span>指标来源：dockops-agent · 采集周期 15s</span><span>数据窗口：4 小时滑动缓冲</span></div>
  </div>
</template>

<style scoped>
.rank-badge { display: inline-flex; align-items: center; justify-content: center; width: 22px; height: 22px; border-radius: 50%; font-size: 11.5px; font-weight: 700; background: var(--hover-bg); color: var(--text-3); }
.rank-badge.top3 { background: var(--error); color: #fff; }
.cbar .fill.hot { background: var(--orange); }
.cbar .fill.crit { background: var(--error); }
.empty { display: flex; flex-direction: column; align-items: center; padding: 36px; color: var(--text-3); gap: 6px; }
.empty .e-t { font-size: 13.5px; color: var(--text-2); font-weight: 500; }
.empty .e-d { font-size: 12px; }
.switch-row { display: flex; align-items: center; gap: 8px; }
</style>
