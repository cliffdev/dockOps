<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '@/api/client'
import { confirmHeaders, issueConfirmToken } from '@/api/confirm'
import type { ContainerRow, ContainerListResult } from '@/api/types'
import Icon from '@/components/Icon.vue'
import LogsPanel from '@/components/LogsPanel.vue'
import Terminal from '@/components/Terminal.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { pushToast } from '@/api/toast'
import CreateWizard from '@/components/CreateWizard.vue'
import { useAuthStore } from '@/stores/auth'

// M15: 写操作按服务端权限点隐藏（服务端仍是唯一安全边界）。
const auth = useAuthStore()

const rows = ref<ContainerRow[]>([])
const total = ref(0)
const runningTotal = ref(0)
const pages = ref(1)
const page = ref(1)
const perPage = ref(10)
const loading = ref(false)
const kw = ref('')
const nodeFilter = ref('')
const statusFilter = ref('')
const selected = ref<ContainerRow[]>([])

// toast
const toastMsg = ref('')
const toastOk = ref(true)
let toastTimer: ReturnType<typeof setTimeout> | null = null
function toast(msg: string, ok = true) {
  toastMsg.value = msg
  toastOk.value = ok
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { toastMsg.value = '' }, 3000)
}

// nodes
const nodes = ref<{ id: number; name: string; env: string }[]>([])

// detail drawer
const detailRow = ref<ContainerRow | null>(null)
const detailTab = ref('base')
const detailData = ref<Record<string, any>>({})
const detailLoading = ref(false)
const detailTabs = [
  { key: 'base', label: '基础信息' },
  { key: 'stats', label: '资源监控' },
  { key: 'mount', label: '挂载' },
  { key: 'net',   label: '网络' },
  { key: 'ports', label: '端口映射' },
  { key: 'env',   label: '环境变量' },
]

// logs/terminal modal
const logRow = ref<ContainerRow | null>(null)
const termRow = ref<ContainerRow | null>(null)
const termError = ref('')

// wizard
const wizardOpen = ref(false)
// 镜像页「创建容器」跳转：?create=1&image=<ref>&node=<id>
const wizardImage = ref('')
const wizardNode = ref<number | undefined>(undefined)

onMounted(() => {
  // M19: 深链参数（全局搜索 / 节点详情跳转）：?kw= 名称、?node= 节点 ID。
  const route = useRoute()
  if (route.query.kw) kw.value = String(route.query.kw)
  if (route.query.node) nodeFilter.value = String(route.query.node)
  if (route.query.create === '1') {
    wizardImage.value = route.query.image ? String(route.query.image) : ''
    const n = Number(route.query.node)
    wizardNode.value = Number.isFinite(n) && n > 0 ? n : undefined
    if (auth.can('containers:create')) wizardOpen.value = true
  }
  load(); loadNodes()
})
onBeforeUnmount(() => { if (toastTimer) clearTimeout(toastTimer) })

async function load() {
  loading.value = true
  // M16: 选择只对当前页有效；翻页/改筛选后清空，避免批量操作误伤不可见行。
  selected.value = []
  try {
    const res = await api.get<ContainerListResult>('/api/v1/containers', {
      params: { kw: kw.value, node: nodeFilter.value, status: statusFilter.value, page: page.value, per_page: perPage.value },
    })
    rows.value = res.data.items || []
    total.value = res.data.total || 0
    runningTotal.value = Number((res.data as any).running ?? 0)
    pages.value = res.data.pages || 1
  } finally {
    loading.value = false
  }
}

async function loadNodes() {
  try {
    const res = await api.get('/api/v1/nodes')
    nodes.value = (res.data || []).map((n: any) => ({ id: n.id, name: n.name, env: n.env }))
  } catch { /* nodes optional */ }
}

async function action(r: ContainerRow, act: string) {
  try {
    await api.post(`/api/v1/containers/${r.node_id}/${r.id}/${act}`)
    await load()
  } catch (e: any) {
    toast(e.response?.data?.error || '操作失败', false)
  }
}

function toggleSel(r: ContainerRow) {
  const i = selected.value.findIndex((s) => s.id === r.id && s.node_id === r.node_id)
  if (i >= 0) selected.value.splice(i, 1)
  else selected.value.push(r)
}

function toggleAll() {
  if (selected.value.length === rows.value.filter(r => r.id && r.node_id).length && rows.value.length) {
    selected.value = []
  } else {
    selected.value = rows.value.filter(r => r.id && r.node_id)
  }
}

function clearSel() { selected.value = [] }

// M29: 后端返回 RFC3339，本地化展示（无效值原样回退）。
function fmtTime(s?: string) {
  if (!s) return '—'
  const d = new Date(s)
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString('zh-CN', { hour12: false })
}

// M16: 翻页必须重新请求后端（此前只改页码，表格内容不变）。
function goPage(p: number) {
  if (p < 1 || p > pages.value || p === page.value) return
  page.value = p
  load()
}

async function batch(act: string) {
  if (!selected.value.length) return
  try {
    // 删除类批量操作逐项携带一次性确认令牌（后端逐项校验，令牌不可复用）。
    const ids: Array<{ node_id: number; id: string; confirm_token?: string }> = []
    for (const s of selected.value) {
      if (act === 'remove') ids.push({ node_id: s.node_id, id: s.id, confirm_token: await issueConfirmToken() })
      else ids.push({ node_id: s.node_id, id: s.id })
    }
    const res = await api.post('/api/v1/containers/batch', { ids, action: act })
    const failed = (res.data.results || []).filter((x: any) => !x.ok)
    toast(`批量完成：成功 ${selected.value.length - failed.length} / 失败 ${failed.length}`)
    selected.value = []
    await load()
  } catch (e: any) {
    toast(e.response?.data?.error || '批量操作失败', false)
  }
}

function exportCSV() {
  const qs = new URLSearchParams()
  if (kw.value) qs.set('kw', kw.value)
  if (nodeFilter.value) qs.set('node', nodeFilter.value)
  if (statusFilter.value) qs.set('status', statusFilter.value)
  const auth = localStorage.getItem('dockops_token') || ''
  fetch(`/api/v1/containers/export?${qs}`, { headers: { Authorization: `Bearer ${auth}` } })
    .then((r) => r.blob())
    .then((b) => {
      const a = document.createElement('a')
      a.href = URL.createObjectURL(b)
      a.download = 'dockops-containers.csv'
      a.click()
      URL.revokeObjectURL(a.href)
    })
}

async function openDetail(r: ContainerRow) {
  detailRow.value = r
  detailTab.value = 'base'
  await loadDetail(r, 'base')
}

async function loadDetail(r: ContainerRow, tab: string) {
  detailTab.value = tab
  detailLoading.value = true
  detailData.value = {}
  try {
    const res = await api.get(`/api/v1/containers/${r.node_id}/detail/${r.id}/${tab}`)
    detailData.value = res.data?.data || res.data || {}
  } catch {
    detailData.value = {}
  } finally {
    detailLoading.value = false
  }
}

async function onCreated(id: string) {
  wizardOpen.value = false
  pushToast('success', `容器已创建：${id}`)
  await load()
}

function openLogs(r: ContainerRow) { logRow.value = r }
function openTerminal(r: ContainerRow) { termRow.value = r; termError.value = '' }

interface StatusInfo { t: string; cls: string; dot: string }
function statusInfo(s: string): StatusInfo {
  if (s.startsWith('Up')) return { t: '运行中', cls: 'tag-succ', dot: 'status-dot g' }
  if (s.startsWith('Exited')) {
    const m = s.match(/Exited\s*\((-?\d+)\)/)
    const abnormal = m ? Number(m[1]) !== 0 : false
    return {
      t: abnormal ? `已停止（退出码 ${m ? m[1] : '?'}）` : '已停止',
      cls: abnormal ? 'tag-err' : 'tag-gray',
      dot: abnormal ? 'status-dot r' : 'status-dot gray',
    }
  }
  return { t: s || '未知', cls: 'tag-err', dot: 'status-dot r' }
}

function cpuColor(pct: number) {
  if (pct > 80) return 'crit'
  if (pct > 60) return 'hot'
  return ''
}

function fmt(v: any) {
  if (v === null || v === undefined) return '—'
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}

const removeTarget = ref<ContainerRow | null>(null)
const batchRemoveOpen = ref(false)
function confirmRemove(r: ContainerRow) { removeTarget.value = r }
async function doRemove() {
  if (!removeTarget.value) return
  try {
    await api.delete(
      `/api/v1/containers/${removeTarget.value.node_id}/${removeTarget.value.id}`,
      await confirmHeaders(),
    )
    removeTarget.value = null
    await load()
  } catch (e: any) {
    toast(e.response?.data?.error || '删除失败', false)
  }
}
function confirmBatchRemove() { batchRemoveOpen.value = true }
async function doBatchRemove() {
  batchRemoveOpen.value = false
  await batch('remove')
}

// detail tab data parsers — API-driven, no hardcoded sample rows (4.2)
const detailMounts = computed<any[]>(() => (detailData.value as any)?.Mounts ?? [])
const detailNetworks = computed<any[]>(() => {
  const nets = (detailData.value as any)?.NetworkSettings?.Networks
  return nets ? Object.entries(nets).map(([name, cfg]: any) => ({ name, ip: cfg?.IPAddress ?? '—', aliases: (cfg?.Aliases ?? []).join(', ') })) : []
})
const detailPorts = computed<any[]>(() => {
  const ports = (detailData.value as any)?.NetworkSettings?.Ports
  const out: any[] = []
  if (!ports) return out
  for (const [proto, bindings] of Object.entries(ports)) {
    if (Array.isArray(bindings)) {
      for (const b of bindings) out.push({ proto, host: b?.HostPort ? `${b.HostIp ?? ''}:${b.HostPort}/${proto}` : `暴露于容器 ${proto}` })
    }
  }
  return out
})
const detailEnv = computed<string[]>(() => ((detailData.value as any)?.Config?.Env ?? []) as string[])
const statsCPU = computed(() => Number((detailData.value as any)?.cpu_percent ?? 0))
const statsMemMB = computed(() => Number((detailData.value as any)?.memory_stats?.usage ?? 0) / 1024 / 1024)
const statsMemLimit = computed(() => Number((detailData.value as any)?.memory_stats?.limit ?? 0))
const statsMemPct = computed(() =>
  statsMemLimit.value > 0 ? (statsMemMB.value / (statsMemLimit.value / 1024 / 1024)) * 100 : 0)

const allSelected = computed(() => rows.value.length > 0 && selected.value.length === rows.value.length)

const pageNums = computed(() => {
  const n = pages.value
  const cur = page.value
  const result: (number | string)[] = []
  if (n <= 7) {
    for (let i = 1; i <= n; i++) result.push(i)
  } else {
    result.push(1)
    if (cur > 3) result.push('…')
    const s = Math.max(2, cur - 1)
    const e = Math.min(n - 1, cur + 1)
    for (let i = s; i <= e; i++) result.push(i)
    if (cur < n - 2) result.push('…')
    result.push(n)
  }
  return result
})

</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <h1 class="page-title">容器管理</h1>
        <p class="page-sub">跨节点容器全生命周期管理：启停、重启、删除、日志、终端与详情。</p>
      </div>
    </div>

    <!-- filter bar -->
    <div class="filter-bar card">
      <div class="filter-item">
        <span class="fl">容器名称</span>
        <input v-model="kw" class="input input-s" placeholder="名称或容器 ID" @input="page = 1" />
      </div>
      <div class="filter-item">
        <span class="fl">所属节点</span>
        <select v-model="nodeFilter" class="input input-s" @change="page = 1; load()">
          <option value="">全部节点</option>
          <option v-for="n in nodes" :key="n.id" :value="String(n.id)">{{ n.name }}</option>
        </select>
      </div>
      <div class="filter-item">
        <span class="fl">状态</span>
        <select v-model="statusFilter" class="input input-s" @change="page = 1; load()">
          <option value="">全部状态</option>
          <option value="running">运行中</option>
          <option value="abnormal">异常（退出码≠0）</option>
          <option value="exited">已停止</option>
        </select>
      </div>
      <button class="btn btn-primary" @click="page = 1; load()">查询</button>
      <button class="btn btn-default" @click="kw=''; nodeFilter=''; statusFilter=''; page=1; load()">重置</button>
      <div class="filter-spacer"></div>
      <button class="btn btn-default" @click="exportCSV"><Icon name="download" :size="14" /> 导出</button>
      <button v-if="auth.can('containers:delete')" class="btn btn-danger" :disabled="!selected.length" @click="confirmBatchRemove"><Icon name="trash" :size="14" /> 批量删除</button>
      <button v-if="auth.can('containers:start')" class="btn btn-default" :disabled="!selected.length" @click="batch('stop')"><Icon name="stop" :size="14" /> 批量停止</button>
      <button v-if="auth.can('containers:start')" class="btn btn-default" :disabled="!selected.length" @click="batch('start')"><Icon name="play" :size="14" /> 批量启动</button>
      <button v-if="auth.can('containers:start')" class="btn btn-default" :disabled="!selected.length" @click="batch('restart')"><Icon name="refresh" :size="14" /> 批量重启</button>
      <button v-if="auth.can('containers:create')" class="btn btn-primary" @click="wizardOpen = true"><Icon name="plus" :size="14" /> 创建容器</button>
    </div>


    <!-- table -->
    <div class="card" style="padding:0">
      <div class="tbl-toolbar">
        <div class="flex">
          <span class="subtle">容器列表</span>
          <span class="tb-count">{{ total }} 个容器 · 运行中 {{ runningTotal }}</span>
        </div>
        <span v-if="selected.length" class="batch-tag">
          <Icon name="check" :size="13" /> 已选 {{ selected.length }} 个容器
          <span class="x" @click="clearSel"><Icon name="x" :size="12" /></span>
        </span>
        <div class="grow"></div>
        <span class="subtle" style="font-size:11.5px">状态图例：运行中 / 已停止 / 异常(Exit≠0)</span>
      </div>

      <div class="tbl-wrap">
        <table v-if="!loading" class="tbl">
          <thead>
            <tr>
              <th style="width:36px"><span class="cbx" :class="{ on: allSelected, ind: selected.length > 0 && !allSelected }" @click="toggleAll"></span></th>
              <th>容器名称</th><th>所属节点</th><th>镜像</th><th>端口映射</th><th>状态</th><th>CPU 占用</th><th>内存</th><th>创建时间</th><th style="width:210px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in rows" :key="r.id" :class="{ 'sel-row': selected.some(s => s.id === r.id && s.node_id === r.node_id) }">
              <td><span class="cbx" :class="{ on: selected.some(s => s.id === r.id && s.node_id === r.node_id) }" @click="toggleSel(r)"></span></td>
              <td>
                <div class="cell-main">{{ r.name }}</div>
                <div class="cell-sub mono">{{ r.id?.slice(0, 12) }}</div>
              </td>
              <td>{{ r.node }}</td>
              <td class="mono" style="font-size:12px;max-width:200px;overflow:hidden;text-overflow:ellipsis">{{ r.image }}</td>
              <td class="mono subtle" style="font-size:11.5px;max-width:190px;overflow:hidden;text-overflow:ellipsis">{{ r.ports || '—' }}</td>
              <td>
                <span class="st-cell" :class="statusInfo(r.status).dot">
                  <span class="status-dot" :class="statusInfo(r.status).dot.split(' ')[1]"></span>
                  {{ statusInfo(r.status).t }}
                </span>
              </td>
              <td>
                <div class="cbar">
                  <div class="track"><div class="fill" :class="cpuColor(r.cpu_pct)" :style="{ width: Math.min(100, r.cpu_pct) + '%' }"></div></div>
                  <span class="cv">{{ r.cpu_pct.toFixed(1) }}%</span>
                </div>
              </td>
              <td style="font-variant-numeric:tabular-nums">
                <div class="cbar">
                  <div class="track"><div class="fill" :class="cpuColor(r.mem_pct)" :style="{ width: Math.min(100, r.mem_pct) + '%' }"></div></div>
                  <span class="cv">{{ r.mem_pct > 0 ? r.mem_pct.toFixed(1) + '%' : '—' }}</span>
                </div>
              </td>
              <td class="subtle mono" style="font-size:11.5px">{{ fmtTime(r.created) }}</td>
              <td class="ops sticky-col">
                <button v-if="auth.can('containers:start') && r.status.startsWith('Exited')" class="op success" @click="action(r, 'start')">启动</button>
                <button v-else-if="auth.can('containers:start')" class="op" @click="action(r, 'stop')">停止</button>
                <button v-if="auth.can('containers:start')" class="op" @click="action(r, 'restart')">重启</button>
                <button class="op" @click="openLogs(r)">日志</button>
                <button v-if="auth.can('containers:term')" class="op" @click="openTerminal(r)">终端</button>
                <button class="op pri" @click="openDetail(r)"><Icon name="eye" :size="12" />详情</button>
                <button v-if="auth.can('containers:delete')" class="op dg" @click="confirmRemove(r)">删除</button>
              </td>
            </tr>
            <tr v-if="!rows.length"><td colspan="10">
              <div class="empty">
                <div class="e-t">暂无符合条件的容器</div>
                <div class="e-d">调整筛选条件，或点击「创建容器」部署新实例</div>
                <button v-if="auth.can('containers:create')" class="btn btn-primary e-act" @click="wizardOpen = true">+ 创建容器</button>
              </div>
            </td></tr>
          </tbody>
        </table>
        <div v-else class="loading">加载中…</div>
      </div>

      <!-- pagination -->
      <div class="pgn">
        <span class="total">共 {{ total }} 个 · 第 {{ page }}/{{ pages }} 页</span>
        <select v-model="perPage" class="input pp-sel" @change="page = 1; load()">
          <option :value="10">10 / 页</option><option :value="20">20 / 页</option><option :value="50">50 / 页</option>
        </select>
        <button class="pp" :class="{ dis: page <= 1 }" @click="goPage(page - 1)">&lsaquo;</button>
        <button v-for="(p2, i) in pageNums" :key="i"
                class="pp" :class="{ on: p2 === page, dis: typeof p2 === 'string' }"
                @click="typeof p2 === 'number' && p2 !== page && (page = p2, load())">{{ p2 }}</button>
        <button class="pp" :class="{ dis: page >= pages }" @click="goPage(page + 1)">&rsaquo;</button>
      </div>
    </div>

    <!-- logs modal -->
    <div v-if="logRow" class="overlay" @click.self="logRow = null">
      <div class="dialog card" style="width:860px">
        <div class="dlg-head">
          <h3>容器日志 · {{ logRow.name }}</h3>
          <button class="close" @click="logRow = null">&times;</button>
        </div>
        <div class="dlg-body">
          <LogsPanel :node="logRow.node" :container="logRow.id" :auto-refresh="true" />
        </div>
      </div>
    </div>

    <!-- terminal modal -->
    <div v-if="termRow" class="overlay" @click.self="termRow = null">
      <div class="dialog card" style="width:760px">
        <div class="dlg-head">
          <h3>容器终端 · {{ termRow.name }}</h3>
          <button class="close" @click="termRow = null">&times;</button>
        </div>
        <div v-if="termError" class="empty"><div class="e-t">{{ termError }}</div></div>
        <div v-else class="dlg-body"><Terminal :node="termRow.node" :container="termRow.id" :running="!termRow.status.startsWith('Exited')" @error="termError = $event" /></div>
      </div>
    </div>

    <!-- create wizard -->
    <CreateWizard v-if="wizardOpen" :nodes="nodes" :images="[]" :prefill-image="wizardImage" :prefill-node="wizardNode" @created="onCreated" @close="wizardOpen = false" />

    <!-- detail drawer: 6 tabs -->
    <div v-if="detailRow" class="overlay" @click.self="detailRow = null">
      <div class="drawer card">
        <div class="dlg-head">
          <h3>容器详情 · {{ detailRow.name }}</h3>
          <button class="close" @click="detailRow = null">&times;</button>
        </div>
        <div class="tabbar">
          <button v-for="t in detailTabs" :key="t.key" class="tab" :class="{ active: detailTab === t.key }" @click="loadDetail(detailRow, t.key)">{{ t.label }}</button>
        </div>
        <div class="dlg-body">
          <div v-if="detailLoading" class="loading">加载中…</div>

          <template v-else-if="detailTab === 'base'">
            <div class="dlist">
              <div class="dl-item"><span class="dk">容器 ID</span><span class="dv mono">{{ detailRow.id }}</span></div>
              <div class="dl-item"><span class="dk">所属节点</span><span class="dv">{{ detailRow.node }}</span></div>
              <div class="dl-item"><span class="dk">镜像</span><span class="dv mono">{{ detailRow.image }}</span></div>
              <div class="dl-item"><span class="dk">运行状态</span><span class="dv">
                <span class="tag" :class="statusInfo(detailRow.status).cls">
                  <span class="status-dot" :class="statusInfo(detailRow.status).dot.split(' ')[1]"></span>
                  {{ statusInfo(detailRow.status).t }}
                </span>
              </span></div>
              <div class="dl-item"><span class="dk">创建时间</span><span class="dv mono">{{ detailRow.created }}</span></div>
              <div class="dl-item" v-for="(v, k) in (detailData.info || {})" :key="k">
                <span class="dk">{{ k }}</span><span class="dv mono">{{ fmt(v) }}</span>
              </div>
            </div>
          </template>

          <template v-else-if="detailTab === 'stats'">
            <div v-if="detailRow.status.startsWith('Exited')" class="empty">
              <div class="e-t">容器未运行，暂无实时指标</div>
              <div class="e-d">容器停止期间不产生资源指标。</div>
            </div>
            <div v-else class="grid-2">
              <div class="card" style="padding:14px 16px">
                <div class="flexb mb12"><b style="font-size:13px">CPU 使用率</b><span class="subtle">实时采样</span></div>
                <div class="cbar big">
                  <div class="track"><div class="fill" :class="cpuColor(statsCPU)" :style="{ width: Math.min(100, statsCPU) + '%' }"></div></div>
                  <span class="cv">{{ statsCPU.toFixed(1) }}%</span>
                </div>
              </div>
              <div class="card" style="padding:14px 16px">
                <div class="flexb mb12"><b style="font-size:13px">内存占用</b><span class="subtle">{{ statsMemMB.toFixed(0) }} MB</span></div>
                <div class="cbar big">
                  <div class="track"><div class="fill" :class="cpuColor(statsMemPct)" :style="{ width: Math.min(100, statsMemPct) + '%' }"></div></div>
                  <span class="cv">{{ statsMemPct.toFixed(1) }}%</span>
                </div>
              </div>
            </div>
            <div class="f-help" style="margin-top:10px">实时采样来自平台容器指标通道（15s 周期）；历史曲线请前往监控中心查看。</div>
          </template>

          <template v-else-if="detailTab === 'mount'">
            <div v-if="!detailMounts.length" class="empty"><div class="e-t">该容器无挂载配置</div></div>
            <div v-else class="tbl-wrap">
              <table class="tbl">
                <thead><tr><th>类型</th><th>源</th><th>挂载到容器</th><th>权限</th></tr></thead>
                <tbody>
                  <tr v-for="(m, i) in detailMounts" :key="i">
                    <td><span class="tag" :class="m.Type === 'volume' ? 'tag-cy' : 'tag-gray'">{{ m.Type === 'volume' ? '数据卷' : m.Type === 'bind' ? '绑定挂载' : m.Type || '—' }}</span></td>
                    <td class="mono" style="font-size:12px">{{ m.Source || m.Name || '—' }}</td>
                    <td class="mono" style="font-size:12px">{{ m.Destination || '—' }}</td>
                    <td><span class="tag" :class="m.RW ? 'tag-info' : 'tag-warn'">{{ m.RW ? '读写 rw' : '只读 ro' }}</span></td>
                  </tr>
                </tbody>
              </table>
            </div>
          </template>

          <template v-else-if="detailTab === 'net'">
            <div v-if="!detailNetworks.length" class="empty"><div class="e-t">该容器未接入自定义网络</div><div class="e-d">仅使用默认 bridge 网络时此处为空</div></div>
            <div v-else class="dlist">
              <div class="dl-item" v-for="(n, i) in detailNetworks" :key="i">
                <span class="dk">网络 {{ n.name }}</span>
                <span class="dv mono">{{ n.ip }}<template v-if="n.aliases"> · 别名 {{ n.aliases }}</template></span>
              </div>
            </div>
            <div class="f-help" style="margin-top:10px">内嵌 DNS：容器名/别名可直接解析（127.0.0.11）。</div>
          </template>

          <template v-else-if="detailTab === 'ports'">
            <div v-if="!detailPorts.length" class="empty"><div class="e-t">该容器未发布端口</div></div>
            <div v-else class="tbl-wrap">
              <table class="tbl">
                <thead><tr><th>宿主绑定</th><th>容器端口</th><th>协议</th></tr></thead>
                <tbody>
                  <tr v-for="(p, i) in detailPorts" :key="i">
                    <td class="mono">{{ p.host || '—' }}</td>
                    <td class="mono">{{ p.container }}</td>
                    <td>{{ p.proto }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </template>

          <template v-else-if="detailTab === 'env'">
            <div v-if="!detailEnv.length" class="empty"><div class="e-t">该容器未设置环境变量</div></div>
            <div v-else class="tbl-wrap">
              <table class="tbl">
                <thead><tr><th>变量名</th><th>值</th></tr></thead>
                <tbody>
                  <tr v-for="(e, i) in detailEnv" :key="i">
                    <td class="mono" style="font-size:12px">{{ e.split('=')[0] || e }}</td>
                    <td class="mono" style="font-size:12px">{{ e.includes('=') ? e.slice(e.indexOf('=') + 1) : '' }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </template>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="detailRow = null">关闭</button>
        </div>
      </div>
    </div>

    <!-- confirms -->
    <ConfirmDialog
      :visible="removeTarget !== null"
      title="删除容器"
      :message="`确认删除容器 ${removeTarget?.name ?? ''}（${removeTarget?.node ?? ''}）？此操作不可撤销，容器可写层将被清除。`"
      confirm-text="确认删除"
      danger
      @confirm="doRemove"
      @cancel="removeTarget = null"
    />
    <ConfirmDialog
      :visible="batchRemoveOpen"
      title="批量删除容器"
      :message="`确认删除已选中的 ${selected.length} 个容器？停止状态的容器将连同其可写层一并删除，数据卷默认保留。`"
      confirm-text="批量删除"
      danger
      @confirm="doBatchRemove"
      @cancel="batchRemoveOpen = false"
    />
  </div>
</template>

<style scoped>
.page { padding: 18px 24px 28px; }
.page-head { display: flex; justify-content: space-between; align-items: flex-start; margin-bottom: 16px; }
.page-title { font-size: 20px; font-weight: 700; }
.page-sub { font-size: 12.5px; color: var(--text-3); margin-top: 4px; }
.head-actions { display: flex; gap: 10px; }
.filter-bar { display: flex; gap: 12px; align-items: center; padding: 14px 18px; margin-bottom: 16px; }
.batch-bar { display: flex; gap: 8px; align-items: center; padding: 10px 16px; margin: -6px 0 14px; border-left: 3px solid var(--brand); }
.input-s { width: 150px; }
.filter-spacer { flex: 1; }
.tbl-toolbar { display: flex; align-items: center; gap: 12px; padding: 12px 18px; border-bottom: 1px solid var(--border); }
.tbl-toolbar .grow { flex: 1; }
.ops .op { margin-right: 8px; }
.st-cell { font-size: 12.5px; }
.empty { display: flex; flex-direction: column; align-items: center; padding: 36px; color: var(--text-3); gap: 6px; }
.empty .e-t { font-size: 13.5px; color: var(--text-2); font-weight: 500; }
.empty .e-d { font-size: 12px; }
.empty-sm { color: var(--text-3); font-size: 12px; padding: 10px 0; }
.loading { padding: 40px; text-align: center; color: var(--text-3); }
.pgn { display: flex; align-items: center; gap: 8px; padding: 12px 18px; border-top: 1px solid var(--border); }
.pgn .total { font-size: 12px; color: var(--text-3); margin-right: auto; }
.pp { border: 1px solid var(--border); background: none; border-radius: 5px; padding: 3px 9px; font-size: 12px; cursor: pointer; color: var(--text-2); }
.pp.on { background: var(--primary); border-color: var(--primary); color: #fff; }
.pp.dis { opacity: .4; pointer-events: none; }
.pp-sel { height: 24px; width: auto; padding: 3px 6px; font-size: 12px; }
.cbar { display: flex; align-items: center; gap: 8px; }
.cbar .track { width: 70px; height: 7px; background: var(--hover-bg); border-radius: 4px; overflow: hidden; }
.cbar .fill { height: 100%; background: var(--success); }
.cbar .fill.hot { background: var(--orange); }
.cbar .fill.crit { background: var(--error); }
.cbar .cv { font-size: 11px; color: var(--text-3); width: 40px; }
.cbar.big .track { width: 100%; height: 10px; }
.overlay { position: fixed; inset: 0; background: rgba(0,0,0,.45); display: flex; align-items: center; justify-content: center; z-index: 1500; }
.dialog { display: flex; flex-direction: column; max-height: 88vh; }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.close { border: none; background: none; font-size: 20px; cursor: pointer; color: var(--text-3); }
.dlg-body { padding: 18px 22px; overflow-y: auto; flex: 1; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); }
.dlist { display: grid; grid-template-columns: repeat(2, 1fr); gap: 0 28px; }
.dlist .dl-item { display: flex; padding: 9px 0; border-bottom: 1px dashed var(--border); font-size: 13px; gap: 12px; }
.dlist .dk { width: 90px; color: var(--text-3); flex-shrink: 0; font-size: 12.5px; }
.dlist .dv { flex: 1; min-width: 0; word-break: break-all; }
.tabbar { display: flex; gap: 4px; padding: 10px 18px 0; border-bottom: 1px solid var(--border); }
.tab { padding: 8px 14px; font-size: 12.5px; border: none; background: none; cursor: pointer; color: var(--text-3); border-bottom: 2px solid transparent; }
.tab.active { color: var(--primary); border-bottom-color: var(--primary); font-weight: 600; }
.grid-2 { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.card-head { padding: 14px 18px 0; }
.flexb { display: flex; justify-content: space-between; align-items: center; }
.mb12 { margin-bottom: 12px; }

.subtle { color: var(--text-3); font-size: 12px; }
.cell-main { font-size: 13px; font-weight: 500; }
.cell-sub { font-size: 11px; color: var(--text-3); margin-top: 2px; }
.f-help { font-size: 11.5px; color: var(--text-3); }
</style>
