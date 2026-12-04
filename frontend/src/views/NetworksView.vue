<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { api } from '@/api/client'
import { confirmHeaders } from '@/api/confirm'
import { pushToast } from '@/api/toast'
import Icon from '@/components/Icon.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import type { NetworkRow } from '@/api/types'
import { useAuthStore } from '@/stores/auth'

// M15: 写操作按服务端权限点隐藏（服务端仍是唯一安全边界）。
const auth = useAuthStore()

const rows = ref<NetworkRow[]>([])
const loading = ref(false)
const nodes = ref<{ id: number; name: string }[]>([])
const kw = ref('')
const nodeFilter = ref<number | ''>('')
const page = ref(1)
const perPage = 10

const showForm = ref(false)
const form = ref({
  node_id: 0 as number, name: '', driver: 'bridge',
  subnet: '', gateway: '', internal: false,
})
const detail = ref<any>(null)
const detailName = ref('')
const removeTarget = ref<NetworkRow | null>(null)

const drivers = [
  { v: 'bridge', t: 'bridge · 标准单机网络' },
  { v: 'macvlan', t: 'macvlan · 直接占用宿主机 MAC' },
  { v: 'ipvlan', t: 'ipvlan · L2/L3 模式' },
]

async function load() {
  loading.value = true
  try {
    const res = await api.get('/api/v1/networks')
    let list = res.data || []
    if (kw.value) {
      const k = kw.value.toLowerCase()
      list = list.filter((r: NetworkRow) => r.name.toLowerCase().includes(k))
    }
    if (nodeFilter.value) list = list.filter((r: NetworkRow) => r.node_id === nodeFilter.value)
    rows.value = list
  } finally {
    loading.value = false
  }
}
const pages = computed(() => Math.max(1, Math.ceil(rows.value.length / perPage)))
const paged = computed(() => rows.value.slice((page.value - 1) * perPage, page.value * perPage))
function prevPage() { if (page.value > 1) page.value-- }
function nextPage() { if (page.value < pages.value) page.value++ }
function closeDetail() { detail.value = null; detailName.value = '' }
function fmtTime(s?: string) {
  if (!s) return '—'
  const d = new Date(s)
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString('zh-CN', { hour12: false })
}

async function loadNodes() {
  try {
    const res = await api.get('/api/v1/nodes')
    nodes.value = (res.data || []).map((n: any) => ({ id: n.id, name: n.name }))
  } catch { /* optional */ }
}

async function create() {
  if (!form.value.node_id || !form.value.name) {
    pushToast('error', '节点与网络名必填'); return
  }
  if (form.value.driver !== 'bridge' && !form.value.subnet) {
    pushToast('error', `${form.value.driver} 网络须提供子网 CIDR`); return
  }
  // H6 contract: structured fields mirror api.CreateOpts — the backend
  // builds the Docker IPAM/internal body from them (options is not parsed).
  const payload: any = {
    node_id: form.value.node_id, name: form.value.name, driver: form.value.driver,
  }
  if (form.value.subnet) payload.subnet = form.value.subnet
  if (form.value.gateway) payload.gateway = form.value.gateway
  if (form.value.internal) payload.internal = true
  try {
    await api.post('/api/v1/networks', payload)
    pushToast('success', `网络 ${form.value.name} 已创建`)
    showForm.value = false
    form.value = { node_id: 0, name: '', driver: 'bridge', subnet: '', gateway: '', internal: false }
    await load()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '创建失败')
  }
}

async function openDetail(r: NetworkRow) {
  try {
    const res = await api.get(`/api/v1/networks/${encodeURIComponent(r.name)}`, {
      data: { node_id: r.node_id },
    })
    detail.value = res.data
    detailName.value = r.name
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '详情加载失败')
  }
}

async function doRemove() {
  if (!removeTarget.value) return
  try {
    await api.delete(`/api/v1/networks/${encodeURIComponent(removeTarget.value.name)}`, {
      data: { node_id: removeTarget.value.node_id },
      ...await confirmHeaders(),
    })
    pushToast('success', `网络 ${removeTarget.value.name} 已删除`)
    removeTarget.value = null
    await load()
  } catch (e: any) {
    const code = e.response?.data?.code
    if (code === 4092 || e.response?.status === 409) {
      pushToast('error', '网络关联容器>0，拒绝删除（需先移除容器）')
    } else {
      pushToast('error', e.response?.data?.error || '删除失败')
    }
  }
}

onMounted(() => { load(); loadNodes() })
</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <h1 class="page-title">网络管理</h1>
        <p class="page-sub">容器网络的创建、子网规划与隔离；bridge / macvlan / ipvlan 三驱动白名单。</p>
      </div>
    </div>

    <div class="filter-bar card">
      <div class="filter-item">
        <span class="fl">网络名称</span>
        <input v-model="kw" class="input" style="width:180px" placeholder="如 app-net" @keyup.enter="page = 1; load()" />
      </div>
      <div class="filter-item">
        <span class="fl">所属节点</span>
        <select v-model="nodeFilter" class="input" style="width:150px" @change="page = 1; load()">
          <option value="">全部节点</option>
          <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}</option>
        </select>
      </div>
      <button class="btn btn-primary" @click="page = 1; load()"><Icon name="search" :size="14" /> 查询</button>
      <button class="btn btn-default" @click="kw=''; nodeFilter=''; page=1; load()">重置</button>
      <div class="filter-spacer"></div>
      <button v-if="auth.can('networks:create')" class="btn btn-primary" @click="showForm = true"><Icon name="plus" :size="14" /> 创建网络</button>
    </div>

    <div class="card" style="padding:0">
      <div class="tbl-toolbar">
        <div class="flex">
          <span class="subtle">Docker 网络</span>
          <span class="tb-count">{{ rows.length }} 个网络</span>
        </div>
        <div class="grow"></div>
        <button class="btn btn-default btn-sm" @click="load"><Icon name="refresh" :size="13" /> 刷新</button>
      </div>
      <div class="tbl-wrap">
        <table v-if="!loading" class="tbl">
          <thead><tr>
            <th>网络名称</th><th>网络 ID</th><th>所属节点</th><th>驱动</th><th>子网</th><th>网关</th><th>内网</th><th>关联容器</th><th>创建时间</th>
            <th class="sticky-col" style="width:110px">操作</th>
          </tr></thead>
          <tbody>
            <tr v-for="r in paged" :key="r.name + r.node_id">
              <td><div class="cell-main"><Icon name="network" :size="14" /> {{ r.name }}</div></td>
              <td class="mono subtle" :title="r.id || ''">{{ r.id ? r.id.slice(0, 12) : '—' }}</td>
              <td class="subtle">{{ r.node }}</td>
              <td><span class="tag" :class="r.driver === 'bridge' ? 'tag-info' : 'tag-cy'">{{ r.driver }}</span></td>
              <td class="mono subtle">{{ r.subnet || '—' }}</td>
              <td class="mono subtle">{{ r.gateway || '—' }}</td>
              <td><span v-if="r.internal" class="tag tag-warn">internal</span><span v-else class="subtle">—</span></td>
              <td>{{ r.containers ?? '—' }}</td>
              <td class="subtle mono" style="font-size:12px">{{ fmtTime(r.created_at) }}</td>
              <td class="ops sticky-col">
                <button class="op pri" @click="openDetail(r)"><Icon name="eye" :size="12" />详情</button>
                <button v-if="auth.can('networks:delete')" class="op dg" @click="removeTarget = r">删除</button>
              </td>
            </tr>
            <tr v-if="!rows.length"><td colspan="10">
              <div class="empty">
                <Icon name="network" :size="34" class="e-ic" />
                <div class="e-t">暂无网络</div>
                <div class="e-d">bridge 网络由 docker 自动创建；macvlan/ipvlan 需手动配置</div>
              </div>
            </td></tr>
          </tbody>
        </table>
        <div v-else class="loading">加载中…</div>
      </div>
      <div v-if="pages > 1" class="pgn">
        <span class="total">共 {{ rows.length }} 个网络 · 第 {{ page }}/{{ pages }} 页</span>
        <button class="pp" :class="{ dis: page <= 1 }" @click="prevPage">‹</button>
        <button v-for="p in pages" :key="p" class="pp" :class="{ on: p === page }" @click="page = p">{{ p }}</button>
        <button class="pp" :class="{ dis: page >= pages }" @click="nextPage">›</button>
      </div>
    </div>

    <div v-if="showForm" class="overlay" @click.self="showForm = false">
      <div class="dialog card" style="width:520px">
        <div class="dlg-head"><h3>新建网络</h3><button class="close" @click="showForm = false">&times;</button></div>
        <div class="dlg-body">
          <div class="form-item"><label>节点 *</label>
            <select v-model.number="form.node_id" class="input"><option :value="0">选择节点</option>
              <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}</option></select>
          </div>
          <div class="form-item"><label>网络名 *</label><input v-model="form.name" class="input" placeholder="app-net" /></div>
          <div class="form-item"><label>驱动</label>
            <select v-model="form.driver" class="input">
              <option v-for="d in drivers" :key="d.v" :value="d.v">{{ d.t }}</option>
            </select>
          </div>
          <div class="form-item"><label>子网 CIDR（非 bridge 必填）</label><input v-model="form.subnet" class="input mono" placeholder="172.20.0.0/16" /></div>
          <div class="form-item"><label>网关</label><input v-model="form.gateway" class="input mono" placeholder="172.20.0.1" /></div>
          <div class="form-item"><label class="check-row"><input type="checkbox" v-model="form.internal" /> 内嵌 DNS / 内部网络（internal）</label></div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="showForm = false">取消</button>
          <button class="btn btn-primary" @click="create">创建</button>
        </div>
      </div>
    </div>

    <div v-if="detailName" class="overlay" @click.self="closeDetail">
      <div class="dialog card" style="width:600px">
        <div class="dlg-head"><h3>网络详情：{{ detailName }}</h3><button class="close" @click="closeDetail">&times;</button></div>
        <div class="dlg-body">
          <div class="dlist">
            <div class="dl-item"><span class="dk">驱动</span><span class="dv">{{ detail?.driver }}</span></div>
            <div class="dl-item"><span class="dk">作用域</span><span class="dv">{{ detail?.scope }}</span></div>
            <div class="dl-item"><span class="dk">选项</span><span class="dv mono" style="font-size:11.5px">{{ JSON.stringify(detail?.options || {}) || '—' }}</span></div>
            <div class="dl-item"><span class="dk">IPAM</span><span class="dv mono" style="font-size:11.5px">{{ JSON.stringify(detail?.ipam || {}) || '—' }}</span></div>
          </div>

          <div class="sec-title">接入容器</div>
          <table v-if="(detail?.containers || []).length" class="tbl">
            <thead><tr><th>容器名</th><th>IP</th><th>别名</th></tr></thead>
            <tbody>
              <tr v-for="(c, i) in detail.containers" :key="i">
                <td>{{ c.name }}</td>
                <td class="mono subtle">{{ c.ipv4 || '—' }}</td>
                <td class="mono subtle">{{ (c.aliases || []).join(', ') || '—' }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="empty-sm">当前无容器接入</div>
          <div class="hint">内嵌 DNS：同一网络内容器可通过容器名/别名解析（127.0.0.11）。</div>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :visible="removeTarget !== null"
      title="删除网络"
      :message="`确认删除网络 ${removeTarget?.name ?? ''}（${removeTarget?.node ?? ''}）？关联容器>0 时将被拒绝。`"
      confirm-text="确认删除"
      danger
      @confirm="doRemove"
      @cancel="removeTarget = null"
    />
  </div>
</template>

<style scoped>

.subtle { color: var(--text-3); font-size: 12px; }
.cell-main { font-size: 13px; font-weight: 500; }
.empty { display: flex; flex-direction: column; align-items: center; padding: 36px; color: var(--text-3); gap: 6px; }
.empty .e-t { font-size: 13.5px; color: var(--text-2); font-weight: 500; }
.empty .e-d { font-size: 12px; }
.empty-sm { color: var(--text-3); font-size: 12px; padding: 10px 0; }
.loading { text-align: center; padding: 32px; color: var(--text-3); }
.filter-bar { display: flex; gap: 12px; align-items: center; padding: 14px 18px; margin-bottom: 16px; }
.pgn { display: flex; gap: 6px; padding: 12px 18px; border-top: 1px solid var(--border); }
.pp { border: 1px solid var(--border); background: none; border-radius: 5px; padding: 3px 9px; font-size: 12px; cursor: pointer; color: var(--text-2); }
.pp.on { background: var(--primary); border-color: var(--primary); color: #fff; }
.pp.dis { opacity: .4; pointer-events: none; }
.dlist { display: grid; grid-template-columns: 1fr 1fr; gap: 0 28px; margin-bottom: 6px; }
.dl-item { display: flex; padding: 9px 0; border-bottom: 1px dashed var(--border); font-size: 13px; gap: 12px; }
.dl-item .dk { width: 70px; color: var(--text-3); flex-shrink: 0; font-size: 12.5px; }
.dl-item .dv { flex: 1; min-width: 0; word-break: break-all; }
.sec-title { font-size: 13px; font-weight: 600; margin: 16px 0 8px; }
.check-row { display: flex; align-items: center; gap: 8px; font-size: 13px; }
.hint { font-size: 12px; color: var(--text-3); margin-top: 10px; line-height: 1.7; }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.dlg-body { padding: 18px 22px; overflow-y: auto; flex: 1; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); }
.form-item { display: flex; flex-direction: column; gap: 6px; margin-bottom: 12px; }
.form-item label { font-size: 12.5px; color: var(--text-2); font-weight: 500; }
</style>
