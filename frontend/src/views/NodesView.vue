<script setup lang="ts">
import { ref, onMounted, computed } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '@/api/client'
import { confirmHeaders } from '@/api/confirm'
import { pushToast } from '@/api/toast'
import Icon from '@/components/Icon.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import LineChart from '@/components/LineChart.vue'
import type { MetricsResult } from '@/api/types'
import { emptyNodeForm, nodeToForm, type NodeForm } from '@/utils/nodeForm'
import { envLabel, envTagClass } from '@/utils/nodeEnv'
import { fmtNum } from '@/utils/chartFmt'
import { hostIPs } from '@/utils/nodeHost'
import { useAuthStore } from '@/stores/auth'

// M15: 写操作按服务端权限点隐藏（服务端仍是唯一安全边界）。
const auth = useAuthStore()

interface Node {
  id: number; name: string; host?: string
  env: string; role_tag: string; status: string
  note?: string
  labels?: string[]
  created_at?: string; last_heartbeat_at?: string
  // 引擎规格快照（连接测试 / 后台补采写入）
  docker?: string; os?: string; cores?: number
  mem_total?: number; facts_updated_at?: string
}

const nodes = ref<Node[]>([])
const kw = ref('')
const ipFilter = ref('')
const statusFilter = ref('')
const envFilter = ref('')
const labelFilter = ref('')
const page = ref(1)
const perPage = 10
const loading = ref(true)
const showForm = ref(false)
const editing = ref<Node | null>(null)
const showDelete = ref<number | null>(null)
// 轮换接入令牌前确认：旧令牌立即失效会断开当前 Agent 连接。
const showRotate = ref<Node | null>(null)
const selected = ref<number[]>([])
const testing = ref<number | null>(null)
const testResult = ref<Record<number, { online: boolean; error?: string }>>({})

// detail modal (3 tabs)
const detailNode = ref<Node | null>(null)
const detailTab = ref<'base' | 'monitor' | 'containers'>('base')
const detailMetrics = ref<MetricsResult | null>(null)
const detailContainers = ref<any[]>([])

const route = useRoute()
onMounted(async () => {
  await load()
  // deep-link from dashboard/global search: open detail modal (after nodes
  // are loaded)。复用 openDetail：在线节点会同步加载资源监控与容器列表，
  // 与节点管理页内点击行为一致（此前只开抽屉不加载面板，两个 tab 恒空）。
  if (route.query.detail) {
    const found = nodes.value.find((n) => n.name === String(route.query.detail)) ?? null
    if (found) await openDetail(found)
  }
})

const pages = computed(() => Math.max(1, Math.ceil(filteredNodes.value.length / perPage)))
const filteredNodes = computed(() => {
  let list = nodes.value
  if (kw.value) {
    const k = kw.value.toLowerCase()
    list = list.filter((n) => n.name.toLowerCase().includes(k))
  }
  // 原型将「节点名称」与「主机 IP」拆成两个独立筛选；后端 kw 同时匹配
  // name/host，这里按 IP 再收窄一次，两组条件互不覆盖。
  if (ipFilter.value) list = list.filter((n) => (n.host || '').includes(ipFilter.value.trim()))
  if (statusFilter.value) list = list.filter((n) => n.status === statusFilter.value)
  if (envFilter.value) list = list.filter((n) => n.env === envFilter.value)
  if (labelFilter.value) list = list.filter((n) => (n.labels || []).includes(labelFilter.value))
  return list
})
const paged = computed(() =>
  filteredNodes.value.slice((page.value - 1) * perPage, page.value * perPage))

async function load() {
  loading.value = true
  try {
    const res = await api.get('/api/v1/nodes', {
      params: { kw: kw.value, env: envFilter.value, status: statusFilter.value, label: labelFilter.value },
    })
    nodes.value = res.data as Node[]
  } catch (e: any) {
    pushToast('error', e.message || '节点列表加载失败')
  } finally {
    loading.value = false
  }
}

function openCreate() {
  editing.value = null
  form.value = emptyNodeForm()
  showForm.value = true
}
function openEdit(n: Node) {
  editing.value = n
  // H7: prefill the saved config; credential fields stay blank (keep stored).
  form.value = nodeToForm(n)
  showForm.value = true
}

async function save() {
  // client-side validation mirroring the server rules (design 1.4)
  if (form.value.name.length < 2 || form.value.name.length > 32) {
    pushToast('error', '节点名称须为 2-32 个字符'); return
  }
  if (!/^[a-zA-Z][a-zA-Z0-9-]*$/.test(form.value.name)) {
    pushToast('error', '节点名称须以字母开头，仅含字母/数字/连字符'); return
  }
  const labels = form.value.labels.split(',').map(l => l.trim()).filter(Boolean)
  if (labels.length > 10) { pushToast('error', '标签最多 10 个'); return }
  if (labels.some(l => l.length > 32)) { pushToast('error', '单个标签最多 32 个字符'); return }
  const body = {
    name: form.value.name,
    env: form.value.env, role_tag: form.value.role_tag, note: form.value.note, labels,
  }
  try {
    if (editing.value) {
      await api.put(`/api/v1/nodes/${editing.value.id}`, body)
      pushToast('success', `节点 ${body.name} 已更新`)
    } else {
      const res = await api.post('/api/v1/nodes', body)
      showTokenModal(res.data?.token || '', res.data?.id)
    }
    showForm.value = false
    await load()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || e.message || '保存失败')
  }
}

// 接入命令：节点以容器方式运行 agent，无二进制、无 SSH 信息。
// token 仅在接入命令中展示一次；platform URL 取浏览器当前地址。
const tokenModal = ref<{ token: string; nodeId: number } | null>(null)
const defaultAgentImage = 'ghcr.io/dockops/dockops-agent:latest'
function onboardCommand(token: string, nodeId: number) {
  const base = window.location.origin
  return [
    'docker run -d --name dockops-agent --restart=unless-stopped \\',
    // host 网络：Agent 才能看到宿主机全部网卡（多 IP 上报）与真实网络流量；
    // Agent 不监听端口，仅做出站连接，不引入入站暴露面。
    '  --network host \\',
    '  -v /var/run/docker.sock:/var/run/docker.sock:ro \\',
    // agent 日志本地时间与平台一致（时间戳上报为 Unix ms，本身时区无关）
    '  -e TZ=Asia/Shanghai \\',
    `  -e DOCKOPS_PLATFORM_URL=${base} \\`,
    `  -e DOCKOPS_NODE_ID=${nodeId} \\`,
    `  -e DOCKOPS_TOKEN=${token} \\`,
    `  ${defaultAgentImage}`,
  ].join('\n')
}
function showTokenModal(t: string, nodeId: number) {
  if (!t) { pushToast('success', '节点已接入'); return }
  tokenModal.value = { token: t, nodeId }
  pushToast('success', '节点已接入，请在节点上执行接入命令启动 Agent')
}
function copyToken() {
  if (!tokenModal.value) return
  navigator.clipboard?.writeText(tokenModal.value.token)
  pushToast('success', 'Token 已复制')
}
function copyCommand() {
  if (!tokenModal.value) return
  navigator.clipboard?.writeText(onboardCommand(tokenModal.value.token, tokenModal.value.nodeId))
  pushToast('success', '接入命令已复制')
}

// 点击「接入命令」先弹确认——轮换会使当前 Agent 掉线，确认后才执行。
function rotateToken(n: Node) {
  showRotate.value = n
}

// 确认后执行轮换并展示新命令。
async function doRotate() {
  const n = showRotate.value
  if (!n) return
  showRotate.value = null
  try {
    const res = await api.post(`/api/v1/nodes/${n.id}/rotate-token`)
    showTokenModal(res.data?.token || '', n.id)
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || e.message || '重置接入令牌失败')
  }
}

async function testNode(n: Node) {
  testing.value = n.id
  try {
    const res = await api.post(`/api/v1/nodes/${n.id}/test`)
    testResult.value[n.id] = res.data
    if (res.data.online) pushToast('success', `节点 ${n.name} 连接正常`)
    else pushToast('error', res.data.error || `节点 ${n.name} 连接失败`)
  } catch (e: any) {
    testResult.value[n.id] = { online: false, error: e.response?.data?.error || '连接超时' }
    pushToast('error', `节点 ${n.name} 连接失败`)
  } finally {
    testing.value = null
  }
}

// deletion requires a confirmation token (backend X-Confirm-Token check)
async function remove() {
  if (showDelete.value === null) return
  try {
    await api.delete(`/api/v1/nodes/${showDelete.value}`, await confirmHeaders())
    pushToast('success', '节点已删除（审计留痕）')
    showDelete.value = null
    await load()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || e.message || '删除失败')
  }
}

function toggleSelect(id: number, checked: boolean) {
  if (checked) selected.value.push(id)
  else selected.value = selected.value.filter((s) => s !== id)
}
const allChecked = computed({
  get: () => paged.value.length > 0 && paged.value.every((n) => selected.value.includes(n.id)),
  set: (v: boolean) => {
    if (v) selected.value = [...new Set([...selected.value, ...paged.value.map((n) => n.id)])]
    else selected.value = selected.value.filter((id) => !paged.value.some((n) => n.id === id))
  },
})
async function batch(action: 'test' | 'delete') {
  if (!selected.value.length) return
  if (action === 'delete') {
    showBatchDelete.value = true
    return
  }
  for (const id of selected.value) {
    try {
      const res = await api.post(`/api/v1/nodes/${id}/test`)
      testResult.value[id] = res.data
    } catch { /* batch partial-failure tolerated */ }
  }
  pushToast('success', `批量测试完成（${selected.value.length} 个节点）`)
  selected.value = []
  await load()
}
const showBatchDelete = ref(false)
// 原型「批量操作」为下拉菜单（批量测试 / 批量删除），未选中时菜单项 disabled。
const batchMenu = ref(false)
function toggleBatchMenu() { batchMenu.value = !batchMenu.value }
function closeBatchMenu() { batchMenu.value = false }
function runBatch(action: 'test' | 'delete') {
  closeBatchMenu()
  if (!selected.value.length) return
  batch(action)
}
async function batchDelete() {
  try {
    let okCount = 0
    let failCount = 0
    for (const id of selected.value) {
      try {
        await api.delete(`/api/v1/nodes/${id}`, await confirmHeaders())
        okCount++
      } catch {
        failCount++
      }
    }
    if (failCount > 0) {
      pushToast('error', `批量删除完成：成功 ${okCount} / 失败 ${failCount}`)
    } else {
      pushToast('success', `已删除 ${okCount} 个节点`)
    }
    showBatchDelete.value = false
    selected.value = []
    await load()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '批量删除失败')
  }
}

// node detail: 3 tabs (base / monitor / containers)
async function openDetail(n: Node) {
  detailNode.value = n
  detailTab.value = 'base'
  detailMetrics.value = null
  detailContainers.value = []
  if (n.status === 'online') {
    loadDetailPanels(n.id)
  }
}
async function loadDetailPanels(id: number) {
  try {
    const [m, c] = await Promise.all([
      api.get('/api/v1/monitor', { params: { node: id, range: '1h' } }),
      api.get('/api/v1/containers', { params: { node: String(id), page: 1 } }),
    ])
    detailMetrics.value = m.data as MetricsResult
    detailContainers.value = (c.data as any).items ?? []
  } catch { /* panels optional */ }
}
const cpuSeries = computed(() => detailMetrics.value?.cpu ?? [])
const memSeries = computed(() =>
  (detailMetrics.value?.mem ?? []).map((m) => (m.total > 0 ? (m.used / m.total) * 100 : 0)))
// Agent 上报的磁盘/网络是每秒字节数，图表统一按 MB/s 展示（同监控中心）。
const diskReadSeries = computed(() => (detailMetrics.value?.disk_io ?? []).map((d) => d.read / 1024 / 1024))
const diskWriteSeries = computed(() => (detailMetrics.value?.disk_io ?? []).map((d) => d.write / 1024 / 1024))
const netRXSeries = computed(() => (detailMetrics.value?.net ?? []).map((n) => n.rx / 1024 / 1024))
const netTXSeries = computed(() => (detailMetrics.value?.net ?? []).map((n) => n.tx / 1024 / 1024))
const diskNow = computed(() => {
  const last = detailMetrics.value?.disk_io?.at(-1)
  return last ? (last.read + last.write) / 1024 / 1024 : 0
})
const netNow = computed(() => {
  const last = detailMetrics.value?.net?.at(-1)
  return last ? (last.rx + last.tx) / 1024 / 1024 : 0
})

const form = ref<NodeForm>(emptyNodeForm())

function fmtTime(s?: string) {
  return s ? new Date(s).toLocaleString('zh-CN', { hour12: false }) : '—'
}

// 内存总量在接口里是字节，表格按 GB 展示（原型 "16 GB"）。
function memGB(n: Node) {
  return n.mem_total ? Math.round(n.mem_total / (1024 * 1024 * 1024)) : 0
}
</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <h1 class="page-title">节点管理</h1>
        <p class="page-sub">统一纳管多台 Docker 主机：认证接入、健康巡检与资源视图。</p>
      </div>
    </div>

    <div class="filter-bar card">
      <div class="filter-item">
        <span class="fl">节点名称</span>
        <input v-model="kw" class="input" style="width:160px" placeholder="输入节点名称" @keyup.enter="page = 1; load()" @change="page = 1" />
      </div>
      <div class="filter-item">
        <span class="fl">主机 IP</span>
        <input v-model="ipFilter" class="input" style="width:150px" placeholder="Agent 上报的主机 IP" @keyup.enter="page = 1; load()" @change="page = 1; load()" />
      </div>
      <div class="filter-item">
        <span class="fl">状态</span>
        <select v-model="statusFilter" class="input" style="width:110px" @change="page = 1; load()">
          <option value="">全部状态</option>
          <option value="online">在线</option>
          <option value="offline">离线</option>
        </select>
      </div>
      <div class="filter-item">
        <span class="fl">标签</span>
        <input v-model="labelFilter" class="input" style="width:130px" placeholder="如 web" @keyup.enter="page = 1; load()" @change="page = 1; load()" />
      </div>
      <div class="filter-item">
        <span class="fl">环境</span>
        <select v-model="envFilter" class="input" style="width:110px" @change="page = 1; load()">
          <option value="">全部环境</option>
          <option value="prod">生产</option>
          <option value="staging">预发</option>
          <option value="dev">开发</option>
        </select>
      </div>
      <button class="btn btn-primary" @click="page = 1; load()">查询</button>
      <button class="btn btn-default" @click="kw=''; ipFilter=''; statusFilter=''; envFilter=''; labelFilter=''; page=1; load()">重置</button>
      <div class="filter-spacer"></div>
      <div class="dd">
        <button class="btn btn-default" :class="{ 'dd-on': batchMenu }" @click="toggleBatchMenu">
          <Icon name="more" :size="14" /> 批量操作
        </button>
        <div v-if="batchMenu" class="dd-menu" @click="closeBatchMenu">
          <span class="dd-item" :class="{ dis: !selected.length }" @click.stop="runBatch('test')">批量测试{{ selected.length ? `（${selected.length}）` : '' }}</span>
          <span v-if="auth.can('nodes:delete')" class="dd-item danger" :class="{ dis: !selected.length }" @click.stop="runBatch('delete')">批量删除{{ selected.length ? `（${selected.length}）` : '' }}</span>
        </div>
      </div>
      <button v-if="auth.can('nodes:edit')" class="btn btn-primary" @click="openCreate"><Icon name="plus" :size="14" /> 新增节点</button>
    </div>

    <div class="card" style="padding:0">
      <div class="tbl-toolbar">
        <div class="flex">
          <span class="subtle">Docker 主机节点</span>
          <span class="tb-count">{{ filteredNodes.length }} 条</span>
        </div>
        <span v-if="selected.length" class="batch-tag">
          <Icon name="check" :size="13" /> 已选 {{ selected.length }} 项
          <span class="x" @click="selected = []"><Icon name="x" :size="12" /></span>
        </span>
        <div class="grow"></div>
        <button class="btn btn-default btn-sm" @click="load"><Icon name="refresh" :size="13" /> 刷新</button>
      </div>
      <div v-if="!loading" class="tbl-wrap">
        <table class="tbl">
          <thead>
            <tr>
              <th style="width:36px"><input type="checkbox" :checked="allChecked" @change="(e) => (allChecked = (e.target as HTMLInputElement).checked)" /></th>
              <th>节点名称</th><th>主机 IP</th><th>Docker 版本</th><th>操作系统</th><th>CPU</th><th>内存</th>
              <th>环境</th><th>状态</th><th>创建时间</th><th class="sticky-col" style="width:220px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="n in paged" :key="n.id" :class="{ 'sel-row': selected.includes(n.id) }">
              <td><input type="checkbox" :checked="selected.includes(n.id)" @change="(e) => toggleSelect(n.id, (e.target as HTMLInputElement).checked)" /></td>
              <td>
                <div class="cell-main">{{ n.name }}</div>
                <div class="cell-sub">{{ n.role_tag || '未设置角色' }}</div>
                <div v-if="n.labels && n.labels.length" class="flex" style="gap:4px;margin-top:4px;flex-wrap:wrap">
                  <span v-for="l in n.labels" :key="l" class="tag tag-gray" style="font-size:11px;padding:0 6px">{{ l }}</span>
                </div>
              </td>
              <td class="mono">
                <template v-if="hostIPs(n.host).length">
                  <div v-for="ip in hostIPs(n.host)" :key="ip">{{ ip }}</div>
                </template>
                <span v-else>—</span>
              </td>
              <td>
                <span v-if="n.docker" class="tag tag-info" style="font-size:11px">v{{ n.docker }}</span>
                <span v-else class="subtle" title="尚未采集：节点连接测试成功或后台补采后自动填充">—</span>
              </td>
              <td class="subtle">{{ n.os || '—' }}</td>
              <td style="font-variant-numeric:tabular-nums">{{ n.cores ? n.cores + ' 核' : '—' }}</td>
              <td style="font-variant-numeric:tabular-nums">{{ memGB(n) ? memGB(n) + ' GB' : '—' }}</td>
              <td><span class="tag" :class="envTagClass(n.env)">{{ envLabel(n.env) }}</span></td>
              <td>
                <span v-if="testing === n.id" class="subtle">测试中…</span>
                <template v-else-if="testResult[n.id]">
                  <span class="tag" :class="testResult[n.id].online ? 'tag-success' : 'tag-error'">
                    {{ testResult[n.id].online ? '在线' : '离线' }}
                  </span>
                  <div v-if="testResult[n.id]?.error && !testResult[n.id]?.online" class="cell-sub" style="color:var(--error)">{{ (testResult[n.id]?.error ?? '').slice(0, 30) }}</div>
                </template>
                <template v-else>
                  <span class="status-dot" :class="n.status==='online'?'g':'r'"></span>
                  {{ n.status==='online'?'在线':'离线' }}
                </template>
              </td>
              <td class="subtle" style="font-size:11.5px">{{ fmtTime(n.created_at) }}</td>
              <td class="ops sticky-col">
                <button class="op pri" @click="openDetail(n)"><Icon name="eye" :size="12" />详情</button>
                <button v-if="auth.can('nodes:test')" class="op" :disabled="testing === n.id" @click="testNode(n)">连接测试</button>
                <button v-if="auth.can('nodes:edit')" class="op" @click="rotateToken(n)">接入命令</button>
                <button v-if="auth.can('nodes:edit')" class="op" @click="openEdit(n)">编辑</button>
                <button v-if="auth.can('nodes:delete')" class="op dg" @click="showDelete = n.id">删除</button>
              </td>
            </tr>
            <tr v-if="!filteredNodes.length"><td colspan="11" class="empty"><Icon name="server" :size="34" class="e-ic" /><div class="e-t">暂无符合条件的节点</div><div class="e-d">尝试调整筛选条件，或点击右上角「新增节点」接入主机</div><button v-if="auth.can('nodes:edit')" class="btn btn-primary" style="margin-top:6px" @click="openCreate"><Icon name="plus" :size="14" /> 新增节点</button></td></tr>
          </tbody>
        </table>
      </div>
      <div v-else class="loading">加载中…</div>

      <div v-if="pages > 1" class="pgn">
        <span class="total">共 {{ filteredNodes.length }} 条</span>
        <button class="pp" :class="{ dis: page <= 1 }" @click="page > 1 && (page--)">‹</button>
        <button v-for="p in pages" :key="p" class="pp" :class="{ on: p === page }" @click="page = p">{{ p }}</button>
        <button class="pp" :class="{ dis: page >= pages }" @click="page < pages && (page++)">›</button>
      </div>
    </div>

    <!-- add/edit form -->
    <div v-if="showForm" class="overlay" @click.self="showForm=false">
      <div class="dialog card" style="width:560px">
        <div class="dlg-head">
          <h3>{{ editing ? '编辑节点' : '接入新节点' }}</h3>
          <button class="close" @click="showForm=false">&times;</button>
        </div>
        <div class="dlg-body">
          <p v-if="!editing" class="f-help" style="margin:0">
            只需填写节点名称与环境。创建后在目标节点上运行生成的 docker run 命令，Agent 会主动连回平台，无需 SSH、无需开放节点端口。
          </p>
          <div class="form-item"><label>节点名称 *</label><input v-model="form.name" class="input" placeholder="2-32 位，字母开头" /></div>
          <div class="form-item"><label>环境</label>
            <select v-model="form.env" class="input"><option value="prod">生产</option><option value="staging">预发</option><option value="dev">开发</option></select>
          </div>
          <div class="form-item"><label>角色标签</label><input v-model="form.role_tag" class="input" /></div>
          <div class="form-item"><label>节点标签（逗号分隔，用于筛选/批量）</label><input v-model="form.labels" class="input" placeholder="web, mysql, ap-south" /></div>
          <div class="form-item"><label>备注</label><input v-model="form.note" class="input" /></div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="showForm=false">取消</button>
          <button class="btn btn-primary" @click="save">{{ editing ? '保存' : '接入并生成接入命令' }}</button>
        </div>
      </div>
    </div>

    <!-- one-time onboarding command display -->
    <div v-if="tokenModal" class="overlay" @click.self="tokenModal=null">
      <div class="dialog card" style="width:620px">
        <div class="dlg-head"><h3>Agent 接入命令（Token 仅显示一次）</h3><button class="close" @click="tokenModal=null">&times;</button></div>
        <div class="dlg-body">
          <p style="font-size:12.5px;color:var(--text-2)">在目标节点上执行以下命令，Agent 容器将主动连回平台完成接入：</p>
          <pre class="token-pre">{{ tokenModal ? onboardCommand(tokenModal.token, tokenModal.nodeId) : '' }}</pre>
          <p class="f-help">命令含节点 Token，请勿外传。重置 Token 后需用新命令重启节点上的 agent 容器。</p>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="tokenModal=null">关闭</button>
          <button class="btn btn-default" @click="copyToken"><Icon name="copy" :size="13" /> 复制 Token</button>
          <button class="btn btn-primary" @click="copyCommand"><Icon name="copy" :size="13" /> 复制命令</button>
        </div>
      </div>
    </div>

    <!-- delete confirm -->
    <ConfirmDialog
      :visible="showDelete !== null"
      title="删除节点"
      :message="`删除后节点记录将移除，但宿主机数据不受影响。此操作将记入审计日志。`"
      confirm-text="确认删除"
      danger
      @confirm="remove"
      @cancel="showDelete = null"
    />

    <!-- batch delete confirm -->
    <ConfirmDialog
      :visible="showBatchDelete"
      title="批量删除节点"
      :message="`确认删除已选定的 ${selected.length} 个节点？此操作不可撤销，将记入审计日志。`"
      confirm-text="批量删除"
      danger
      @confirm="batchDelete"
      @cancel="showBatchDelete = false"
    />

    <!-- rotate token confirm（旧令牌立即失效，Agent 将断连） -->
    <ConfirmDialog
      :visible="showRotate !== null"
      title="重新生成接入命令"
      :message="`重新生成后节点「${showRotate?.name || ''}」的当前接入令牌立即失效，节点上的 Agent 将断开连接，需在节点上用新命令重新部署后才能恢复。确认要重新生成吗？`"
      confirm-text="确认重新生成"
      danger
      @confirm="doRotate"
      @cancel="showRotate = null"
    />

    <!-- node detail: 3 tabs（右侧固定宽度抽屉，宽度不随 tab 内容变化） -->
    <div v-if="detailNode" class="overlay drawer-mask" @click.self="detailNode=null">
      <div class="drawer card">
        <div class="dlg-head">
          <h3>节点详情 · {{ detailNode.name }}</h3>
          <button class="close" @click="detailNode=null">&times;</button>
        </div>
        <div class="dlg-body drawer-body">
          <div class="seg detail-seg">
            <span class="si" :class="{ on: detailTab==='base' }" @click="detailTab='base'">基础信息</span>
            <span class="si" :class="{ on: detailTab==='monitor' }" @click="detailTab='monitor'">资源监控</span>
            <span class="si" :class="{ on: detailTab==='containers' }" @click="detailTab='containers'">节点容器</span>
          </div>

          <div v-if="detailTab==='base'" class="dlist full">
            <div class="dl-item"><span class="dk">主机 IP</span><span class="dv mono">
              <template v-if="hostIPs(detailNode.host).length">
                <div v-for="ip in hostIPs(detailNode.host)" :key="ip">{{ ip }}</div>
              </template>
              <template v-else>Agent 未上报（首次连接后自动记录）</template>
            </span></div>
            <div class="dl-item"><span class="dk">接入方式</span><span class="dv">Agent 容器（出站连接，无需 SSH）</span></div>
            <div class="dl-item"><span class="dk">环境</span><span class="dv"><span class="tag" :class="envTagClass(detailNode.env)">{{ envLabel(detailNode.env) }}</span></span></div>
            <div class="dl-item"><span class="dk">角色标签</span><span class="dv">{{ detailNode.role_tag || '—' }}</span></div>
            <div class="dl-item"><span class="dk">节点标签</span><span class="dv">{{ (detailNode.labels || []).join(', ') || '—' }}</span></div>
            <div class="dl-item"><span class="dk">状态</span><span class="dv"><span class="status-dot" :class="detailNode.status==='online'?'g':'r'"></span>{{ detailNode.status === 'online' ? '在线' : '离线' }}</span></div>
            <div class="dl-item"><span class="dk">备注</span><span class="dv">{{ detailNode.note || '—' }}</span></div>
            <div class="dl-item"><span class="dk">最近心跳</span><span class="dv">{{ fmtTime(detailNode.last_heartbeat_at) }}</span></div>
            <div class="dl-item"><span class="dk">创建时间</span><span class="dv">{{ fmtTime(detailNode.created_at) }}</span></div>
          </div>

          <div v-else-if="detailTab==='monitor' && detailNode.status==='online'">
            <div v-if="detailMetrics?.has_data" class="chart-grid">
              <div class="card">
                <div class="card-head"><div class="ct">CPU 使用率 <span class="badge-run">{{ fmtNum(detailMetrics.cpu.at(-1) ?? 0, '%') }}</span></div></div>
                <div class="card-body"><LineChart :labels="detailMetrics.labels" :series="[{ name: 'CPU', color: '#1677ff', values: cpuSeries }]" :height="160" unit="%" /></div>
              </div>
              <div class="card">
                <div class="card-head"><div class="ct">内存使用率 <span class="badge-run">{{ fmtNum(memSeries.at(-1) ?? 0, '%') }}</span></div></div>
                <div class="card-body"><LineChart :labels="detailMetrics.labels" :series="[{ name: '内存', color: '#13c2c2', values: memSeries }]" :height="160" unit="%" /></div>
              </div>
              <div class="card">
                <div class="card-head"><div class="ct">磁盘 IO（1h） <span class="badge-run">{{ fmtNum(diskNow, ' MB/s') }}</span> <span class="sub">读写双线</span></div></div>
                <div class="card-body">
                  <div class="chart-legend" style="justify-content:flex-end;margin-bottom:6px">
                    <span class="lg" style="color:#1677ff"><i></i>读</span>
                    <span class="lg" style="color:#fa8c16"><i></i>写</span>
                  </div>
                  <LineChart :labels="detailMetrics.labels" :series="[
                    { name: '读', color: '#1677ff', values: diskReadSeries },
                    { name: '写', color: '#fa8c16', values: diskWriteSeries, dash: true },
                  ]" :height="160" unit=" MB/s" />
                </div>
              </div>
              <div class="card">
                <div class="card-head"><div class="ct">网络流量（1h） <span class="badge-run">{{ fmtNum(netNow, ' MB/s') }}</span> <span class="sub">收发双线</span></div></div>
                <div class="card-body">
                  <div class="chart-legend" style="justify-content:flex-end;margin-bottom:6px">
                    <span class="lg" style="color:#722ed1"><i></i>接收</span>
                    <span class="lg" style="color:#13c2c2"><i></i>发送</span>
                  </div>
                  <LineChart :labels="detailMetrics.labels" :series="[
                    { name: '接收', color: '#722ed1', values: netRXSeries },
                    { name: '发送', color: '#13c2c2', values: netTXSeries, dash: true },
                  ]" :height="160" unit=" MB/s" />
                </div>
              </div>
            </div>
            <div v-else class="empty"><Icon name="activity" :size="34" class="e-ic" /><div class="e-t">暂无监控数据</div><div class="e-d">节点 Agent 上线后开始采集（15s 周期）</div></div>
          </div>
          <div v-else-if="detailTab==='monitor'" class="empty"><Icon name="alert-circle" :size="34" class="e-ic" /><div class="e-t">节点离线</div><div class="e-d">节点恢复在线后展示实时资源曲线</div></div>

          <div v-else class="tbl-wrap">
            <table class="tbl">
              <thead><tr><th>容器名称</th><th>镜像</th><th>状态</th><th>端口</th><th>操作</th></tr></thead>
              <tbody>
                <tr v-for="c in detailContainers" :key="c.id">
                  <td><div class="cell-main">{{ c.name }}</div></td>
                  <td class="mono subtle">{{ c.image }}</td>
                  <td><span class="tag" :class="c.status.startsWith('Up') ? 'tag-success' : 'tag-gray'">{{ c.status }}</span></td>
                  <td class="mono subtle">{{ c.ports || '—' }}</td>
                  <td class="ops"><router-link class="op pri" :to="{ name: 'containers', query: { node: String(detailNode.id) } }"><Icon name="eye" :size="12" />在容器页打开</router-link></td>
                </tr>
                <tr v-if="!detailContainers.length"><td colspan="5" class="empty"><Icon name="box" :size="34" class="e-ic" /><div class="e-t">该节点暂无容器</div></td></tr>
              </tbody>
            </table>
          </div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="detailNode=null">关闭</button>
        </div>
      </div>
    </div>

  </div>
</template>

<style scoped>
.page-head { display: flex; justify-content: space-between; align-items: flex-start; margin-bottom: 16px; }
.page-title { font-size: 20px; font-weight: 700; }
.page-sub { font-size: 12.5px; color: var(--text-3); margin-top: 4px; }
.filter-bar { display: flex; gap: 12px; align-items: center; padding: 14px 18px; margin-bottom: 16px; }
.filter-spacer { flex: 1; }
.tbl-wrap { overflow-x: auto; }
.ops { white-space: nowrap; }
.ops .op { margin-right: 8px; }
.batch-bar { display: flex; align-items: center; gap: 10px; padding: 10px 18px; border-top: 1px solid var(--border); background: var(--hover-bg); }
.dd { position: relative; }
.dd-on { border-color: var(--primary); color: var(--primary); }
.dd-menu { position: absolute; right: 0; top: 36px; z-index: 20; min-width: 156px; background: var(--card-bg); border: 1px solid var(--border); border-radius: 8px; box-shadow: var(--shadow-2); padding: 5px; display: flex; flex-direction: column; }
.dd-item { padding: 8px 10px; border-radius: 5px; font-size: 13px; color: var(--text); cursor: pointer; white-space: nowrap; }
.dd-item:hover { background: var(--hover-bg); }
.dd-item.danger { color: var(--error); }
.dd-item.danger:hover { background: var(--error-bg); }
.dd-item.dis { opacity: .45; pointer-events: none; }
.empty { display: flex; flex-direction: column; align-items: center; padding: 40px 20px; color: var(--text-3); gap: 6px; }
.empty .e-t { font-size: 13.5px; color: var(--text-2); font-weight: 500; }
.empty .e-d { font-size: 12px; }
.loading { text-align: center; padding: 32px; color: var(--text-3); }

.subtle { color: var(--text-3); }
.overlay { position: fixed; inset: 0; background: rgba(0,0,0,.45); display: flex; align-items: center; justify-content: center; z-index: 1500; }
/* 详情抽屉：覆盖上面的居中对齐（scoped 与全局同权重，顺序后到） */
.overlay.drawer-mask { justify-content: flex-end; align-items: stretch; padding: 0; }
.dialog { width: 480px; max-width: 92vw; }
.dlg-head { display: flex; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); flex-shrink: 0; }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.close { border: none; background: none; font-size: 20px; cursor: pointer; color: var(--text-3); }
.dlg-body { padding: 20px 22px; display: flex; flex-direction: column; gap: 14px; overflow-y: auto; max-height: 70vh; }
/* 抽屉体：占满剩余高度，滚动区域固定（宽度/高度均不随 tab 切换变化） */
.drawer .dlg-body.drawer-body { max-height: none; flex: 1; min-height: 0; }
.form-item { display: flex; flex-direction: column; gap: 6px; }
.form-item label { font-size: 13px; color: var(--text-2); font-weight: 500; }
.f-help { font-size: 11.5px; color: var(--text-3); }
.textarea { height: auto; padding: 8px 11px; min-height: 72px; resize: vertical; line-height: 1.6; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); flex-shrink: 0; }
.token-pre { background: #0d1117; color: #7ee787; padding: 12px 14px; border-radius: 8px; font-size: 11.5px; font-family: monospace; overflow-x: auto; margin: 0; }
.pgn { display: flex; align-items: center; gap: 8px; padding: 12px 18px; border-top: 1px solid var(--border); }
.pgn .total { font-size: 12px; color: var(--text-3); margin-right: auto; }
.pp { border: 1px solid var(--border); background: none; border-radius: 5px; padding: 3px 9px; font-size: 12px; cursor: pointer; color: var(--text-2); }
.pp.on { background: var(--primary); border-color: var(--primary); color: #fff; }
.pp.dis { opacity: .4; pointer-events: none; }
.detail-seg { margin-bottom: 16px; }
.dlist { display: grid; grid-template-columns: repeat(2, 1fr); gap: 0 28px; }
.dlist.full { grid-template-columns: 1fr 1fr; }
.dl-item { display: flex; padding: 9px 0; border-bottom: 1px dashed var(--border); font-size: 13px; align-items: flex-start; gap: 12px; }
.dl-item .dk { width: 110px; color: var(--text-3); flex-shrink: 0; font-size: 12.5px; }
.dl-item .dv { flex: 1; min-width: 0; word-break: break-all; color: var(--text); font-weight: 500; }
.chart-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.cell-main { font-size: 13px; font-weight: 500; }
.cell-sub { font-size: 11px; color: var(--text-3); margin-top: 2px; }
</style>
