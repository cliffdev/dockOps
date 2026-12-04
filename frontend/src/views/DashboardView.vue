<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import type { MonitorNode } from '@/api/types'
import Icon from '@/components/Icon.vue'
import Sparkline from '@/components/Sparkline.vue'
import RingGauge from '@/components/RingGauge.vue'
import LineChart from '@/components/LineChart.vue'
import AlertBanner from '@/components/AlertBanner.vue'
import { containerCounts, imageCacheGB } from '@/utils/dashboard'
import { hostText } from '@/utils/nodeHost'

const router = useRouter()
const loading = ref(true)
const error = ref('')

interface StatCard {
  label: string; v: number; sub: string; ic: string; c: string
  spark: number[]
  // 24h 同比：metric 为快照表键名，delta 为「今日 - 昨日同期」；
  // undefined 表示没有历史基线（新装环境），此时不渲染趋势行。
  metric: string
  unit?: string
  delta?: number
}

// 计数快照接口（后端每 15 分钟落库，09:00 之后才有可比基线）。
interface StatCounts {
  nodes_online: number; nodes_total: number
  containers_running: number; containers_stopped: number
  images: number; volumes: number; networks: number
}
interface StatsOverview { current: StatCounts; previous: StatCounts | null; previous_at: string | null }

interface AuditRow { user: string; type: string; action: string; result: string; time: string }

const nodes = ref<MonitorNode[]>([])
// H12: dev role lacks nodes:view. A failed /nodes call must not blank the
// whole dashboard — hide the node section instead.
const nodeAccess = ref(true)
const stats = ref<StatCard[]>([])
const auditRows = ref<AuditRow[]>([])
const dashRange = ref<'1h' | '6h' | '24h'>('6h')
const dashLabels = ref<string[]>([])
const dashCpu = ref<number[]>([])
const dashMem = ref<number[]>([])

async function loadAll() {
  loading.value = true
  error.value = ''
  try {
    // nodes (H12: local failure degrades gracefully instead of failing the page)
    try {
      const nodeRes = await api.get('/api/v1/nodes', { params: { env: '' } })
      nodes.value = (nodeRes.data as MonitorNode[]) ?? []
      nodeAccess.value = true
    } catch {
      nodes.value = []
      nodeAccess.value = false
    }

    // stats (computed from nodes + containers/images/volumes/networks)
    const online = nodes.value.filter((n) => n.status === 'online').length
    const containersRes = await api.get('/api/v1/containers', { params: { page: 1 } })
    const { running, stopped } = containerCounts(containersRes.data)
    // images
    let imageCount = 0
    let imageCacheGBVal = 0
    try {
      const imgRes = await api.get('/api/v1/images')
      const imgItems = (imgRes.data as any[]) ?? []
      imageCount = imgItems.length
      imageCacheGBVal = imageCacheGB(imgItems)
    } catch { /* ignore */ }

    // volumes
    let volumeCount = 0
    try {
      const volRes = await api.get('/api/v1/volumes')
      volumeCount = (volRes.data as any[]).length
    } catch { /* ignore */ }

    // networks
    let networkCount = 0
    try {
      const netRes = await api.get('/api/v1/networks')
      networkCount = (netRes.data as any[]).length
    } catch { /* ignore */ }

    const cards: StatCard[] = []
    if (nodeAccess.value) {
      cards.push({ label: '在线节点', v: online, sub: `共 ${nodes.value.length} 台`, ic: 'server', c: '#1677ff', spark: sparkOf('cpu'), metric: 'nodes_online', unit: ' 台' })
    }
    cards.push(
      { label: '运行容器', v: running, sub: '跨多节点', ic: 'box', c: '#13c2c2', spark: sparkOf('cpu'), metric: 'containers_running' },
      { label: '停止容器', v: stopped, sub: '待处理', ic: 'stop', c: '#8c8c8c', spark: sparkOf('mem'), metric: 'containers_stopped' },
      { label: '镜像总数', v: imageCount, sub: `缓存 ${imageCacheGBVal.toFixed(1)} GB`, ic: 'layers', c: '#722ed1', spark: [], metric: 'images' },
      { label: '数据卷', v: volumeCount, sub: '', ic: 'database', c: '#fa8c16', spark: [], metric: 'volumes' },
      { label: 'Docker 网络', v: networkCount, sub: '', ic: 'network', c: '#eb2f96', spark: [], metric: 'networks' },
    )

    // 同比：只取后端快照里 24 小时前那条；没有基线就不显示趋势行。
    const prev = await loadStatsPrevious()
    if (prev) {
      for (const card of cards) {
        const key = card.metric as keyof StatCounts
        if (typeof prev[key] === 'number') card.delta = card.v - prev[key]
      }
    }
    stats.value = cards

    // audit (last 24h)
    try {
      // backend ranges are today/7d/30d — '24h' was silently ignored (H11).
      const auditRes = await api.get('/api/v1/audit', { params: { range: 'today', per_page: 8 } })
      const aItems = (auditRes.data as any).items ?? []
      auditRows.value = aItems.map((a: any) => ({
        user: a.actor_name || a.user || '系统',
        type: a.object_type || '',
        action: a.action || '',
        result: a.result || 'success',
        time: a.occurred_at ? new Date(a.occurred_at).toLocaleString() : '',
      }))
    } catch { auditRows.value = [] }

    // global resource load
    await loadDashMetrics()
  } catch (e: any) {
    error.value = e.message || '加载失败'
  } finally {
    loading.value = false
    updatedAt.value = fmtMinute(new Date())
  }
}

async function loadDashMetrics() {
  try {
    const res = await api.get('/api/v1/monitor', { params: { range: dashRange.value } })
    const m = res.data as any
    if (m?.has_data) {
      dashCpu.value = m.cpu ?? []
      dashMem.value = (m.mem ?? []).map((p: any) => p.total > 0 ? (p.used / p.total) * 100 : 0)
      dashLabels.value = m.labels ?? []
    } else {
      dashCpu.value = []
      dashMem.value = []
      dashLabels.value = []
    }
  } catch { /* ignore */ }
}

// 24h 基线：端点返回 previous=null 表示快照历史不足一天（新装环境），
// 此时卡片不渲染趋势行——不显示假的「持平」。
async function loadStatsPrevious(): Promise<StatCounts | null> {
  try {
    const res = await api.get('/api/v1/stats/overview')
    const ov = res.data as StatsOverview
    return ov?.previous ?? null
  } catch {
    return null
  }
}

function trendDir(delta: number): 'up' | 'down' | 'flat' {
  if (delta > 0) return 'up'
  if (delta < 0) return 'down'
  return 'flat'
}
function trendText(card: StatCard): string {
  const d = card.delta ?? 0
  if (d === 0) return '持平 较昨日'
  return `${d > 0 ? '+' : '-'}${Math.abs(d)}${card.unit || ''} 较昨日`
}

function setRange(r: '1h' | '6h' | '24h') {
  dashRange.value = r
  loadDashMetrics()
}

// phase 4.2: sparks come from the real metrics channel (no pseudo-random
// series); cards without a matching series render empty rather than fake.
function sparkOf(which: 'cpu' | 'mem'): number[] {
  const src = which === 'cpu' ? dashCpu.value : dashMem.value
  return src.length ? src.slice(-24) : []
}

function statusColor(st: string) {
  return st === 'online' ? 'var(--success)' : 'var(--error)'
}

// 原型 footer-note 格式：2026-11-25 10:00（到分钟，不带秒）
const updatedAt = ref('')
function fmtMinute(d: Date) {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

// 节点规格逐字段展示：docker/os/核数/内存来自节点引擎快照（连接测试或
// 后台补采写入），缺值显示 —，不合并成一段占位文案。
function nodeSpec(n: MonitorNode) {
  const memGB = n.mem_total ? Math.round(n.mem_total / (1024 * 1024 * 1024)) : 0
  return [
    `Docker ${n.docker || '—'}`,
    n.os || '—',
    `${n.cores ? `${n.cores}C` : '— C'} / ${memGB ? `${memGB}G` : '— G'}`,
  ]
}

onMounted(() => loadAll())
</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <div class="page-title">概览仪表盘</div>
        <div class="page-sub">集群全局资源运行态一览：节点、容器、镜像、卷与网络的健康状况和实时负载。</div>
      </div>
      <div class="page-actions">
        <button class="btn btn-default btn-sm" @click="router.push({ name: 'audit' })"><Icon name="file" :size="13" /> 审计日志</button>
      </div>
    </div>

    <div class="alert-link" @click="router.push({ name: 'audit' })"><AlertBanner /></div>

    <div v-if="error" class="alert-banner" style="background:var(--error-bg)">
      <Icon name="alert-circle" :size="14" /> {{ error }} <span class="link" @click="loadAll">重试</span>
    </div>

    <!-- stat cards -->
    <div v-if="!loading" class="dash-stats">
      <div v-for="s in stats" :key="s.label" class="stat-card" :style="{ '--sc': s.c }">
        <div class="stat-top">
          <div class="stat-ic"><Icon :name="s.ic" :size="20" /></div>
          <div class="grow">
            <div class="stat-label">{{ s.label }}<template v-if="s.sub"> · {{ s.sub }}</template></div>
            <div class="stat-value">{{ s.v }}</div>
          </div>
        </div>
        <div v-if="s.delta !== undefined" class="stat-bottom">
          <span class="stat-trend" :class="trendDir(s.delta)">
            <Icon :name="s.delta > 0 ? 'up' : s.delta < 0 ? 'down' : 'arrow-right'" :size="11" />
            {{ trendText(s) }}
          </span>
        </div>
        <div class="stat-spark"><Sparkline :values="s.spark" :color="s.c" /></div>
      </div>
    </div>
    <div v-else class="dash-stats">
      <div v-for="i in 6" :key="i" class="skel skel-card"></div>
    </div>

    <!-- node resources + recent ops -->
    <div class="dash-two">
      <div v-if="nodeAccess" class="card">
        <div class="card-head">
          <div class="ct"><Icon name="server" :size="16" /> 节点资源状态 <span class="sub">在线 {{ nodes.filter(n => n.status === 'online').length }}/{{ nodes.length }}</span></div>
          <span class="link" style="font-size:12.5px" @click="router.push({ name: 'nodes' })">管理节点 <Icon name="chev-right" :size="11" /></span>
        </div>
        <div v-if="!loading" class="card-body" style="padding:6px 20px">
          <div v-for="n in nodes" :key="n.id" class="node-row" @click="router.push({ name: 'nodes', query: { detail: n.name } })">
            <div class="node-info">
              <div class="n-name"><Icon name="server" :size="14" /><span class="nm">{{ n.name }}</span><span v-if="n.role" class="tag gray" style="font-size:10.5px">{{ n.role }}</span></div>
              <div class="n-meta">
                <span class="mono">{{ hostText(n.host) || n.ip || n.name }}</span>
                <span v-for="(f, i) in nodeSpec(n)" :key="i">{{ f }}</span>
              </div>
            </div>
            <template v-if="n.status === 'online' && (n.cpu || n.memu)">
              <div class="ring-wrap"><RingGauge :pct="n.cpu || 0" :size="54" color="#1677ff" /><span class="r-label">CPU</span></div>
              <div class="ring-wrap"><RingGauge :pct="n.memu || 0" :size="54" color="#13c2c2" /><span class="r-label">内存</span></div>
            </template>
            <template v-else>
              <div class="ring-wrap off-tag"><RingGauge :pct="0" :size="54" color="#b9bfc7" /><span class="r-label">CPU</span></div>
              <div class="ring-wrap off-tag"><RingGauge :pct="0" :size="54" color="#b9bfc7" /><span class="r-label">内存</span></div>
            </template>
            <div style="width:70px" :style="{ color: statusColor(n.status) }">
              <span class="status-dot" :class="n.status === 'online' ? 'g' : 'r'"></span>{{ n.status === 'online' ? '在线' : '离线' }}
            </div>
            <div class="flex gap4">
              <span class="icon-btn" title="查看详情" @click.stop="router.push({ name: 'nodes', query: { detail: n.name } })"><Icon name="chev-right" :size="15" /></span>
            </div>
          </div>
          <div v-if="nodes.length === 0" class="empty-state" style="padding:32px"><Icon name="server" :size="34" class="e-ic" /><span>暂无节点数据</span></div>
        </div>
        <div v-else class="card-body"><div class="skel" style="height:260px"></div></div>
      </div>

      <div class="card">
        <div class="card-head">
          <div class="ct"><Icon name="file" :size="16" /> 最近操作记录 <span class="sub">近 24 小时</span></div>
          <span class="link" style="font-size:12.5px" @click="router.push({ name: 'audit' })">全部日志 <Icon name="chev-right" :size="11" /></span>
        </div>
        <div v-if="!loading" class="tbl-wrap">
          <table class="tbl">
            <thead><tr><th>操作人</th><th>类型</th><th>操作内容</th><th>结果</th><th>时间</th></tr></thead>
            <tbody>
              <tr v-for="(a, i) in auditRows" :key="i">
                <td><div class="flex" style="gap:8px"><span class="avatar" style="width:22px;height:22px;font-size:10.5px">{{ a.user[0] }}</span><b>{{ a.user }}</b></div></td>
                <td><span class="tag" :class="a.type === '容器' ? 'tag-info' : a.type === '镜像' ? 'tag-cy' : 'tag-gray'">{{ a.type }}</span></td>
                <td style="max-width:230px;overflow:hidden;text-overflow:ellipsis" :title="a.action">{{ a.action }}</td>
                <td><span class="tag" :class="a.result === 'success' ? 'tag-success' : 'tag-error'"><span class="tdot"></span>{{ a.result === 'success' ? '成功' : '失败' }}</span></td>
                <td class="subtle mono" style="font-size:11.5px">{{ a.time }}</td>
              </tr>
              <tr v-if="auditRows.length === 0"><td colspan="5" class="empty-state"><Icon name="file" :size="34" class="e-ic" /><span>暂无操作记录</span></td></tr>
            </tbody>
          </table>
        </div>
        <div v-else class="card-body"><div class="skel" style="height:260px"></div></div>
      </div>
    </div>

    <!-- global resource load -->
    <div class="card">
      <div class="card-head">
        <div class="ct"><Icon name="activity" :size="16" /> 全局资源负载 <span class="sub">全部在线节点聚合</span></div>
        <div class="seg">
          <span class="si" :class="{ on: dashRange === '1h' }" @click="setRange('1h')">近 1 小时</span>
          <span class="si" :class="{ on: dashRange === '6h' }" @click="setRange('6h')">近 6 小时</span>
          <span class="si" :class="{ on: dashRange === '24h' }" @click="setRange('24h')">近 24 小时</span>
        </div>
      </div>
      <div class="card-body">
        <div v-if="dashCpu.length > 0">
          <div class="chart-legend" style="justify-content:flex-end;margin-bottom:6px">
            <span class="lg" style="color:#1677ff"><i></i>CPU 使用率</span>
            <span class="lg" style="color:#13c2c2"><i></i>内存使用率</span>
          </div>
          <LineChart :labels="dashLabels" :series="[
            { name: 'CPU', color: '#1677ff', values: dashCpu },
            { name: '内存', color: '#13c2c2', values: dashMem },
          ]" :height="236" unit="%" />
        </div>
        <div v-else class="empty-state" style="padding:32px"><Icon name="activity" :size="34" class="e-ic" /><span>暂无监控数据（节点 Agent 上线后实时显示）</span></div>
      </div>
    </div>

    <div class="footer-note"><span>DockOps · 企业容器管理平台</span><span>数据更新于 {{ updatedAt || '—' }} · 轮询周期 15s</span></div>
  </div>
</template>

<style scoped>
.alert-link { cursor: pointer; }
.page-actions { display: flex; gap: 8px; align-items: center; }
.tag .tdot { width: 6px; height: 6px; border-radius: 50%; background: currentColor; display: inline-block; }
.flex.gap4 { display: flex; gap: 4px; }
.ring-wrap.off-tag { filter: saturate(.55); }
</style>
