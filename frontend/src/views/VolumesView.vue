<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { api } from '@/api/client'
import { confirmHeaders } from '@/api/confirm'
import { pushToast } from '@/api/toast'
import Icon from '@/components/Icon.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import type { VolumeRow } from '@/api/types'
import { useAuthStore } from '@/stores/auth'

// M15: 写操作按服务端权限点隐藏（服务端仍是唯一安全边界）。
const auth = useAuthStore()

const rows = ref<VolumeRow[]>([])
const loading = ref(false)
const nodes = ref<{ id: number; name: string }[]>([])
const kw = ref('')
const nodeFilter = ref<number | ''>('')
const page = ref(1)
const perPage = 10

const showForm = ref(false)
const form = ref({ node_id: 0 as number, name: '', driver: 'local', nfs_device: '', note: '' })
const detail = ref<any>(null)
const detailName = ref('')
const removeTarget = ref<VolumeRow | null>(null)
// 导出前确认：确认后才发起打包下载（二次弹窗提示，防止误点触发大卷导出）。
const exportTarget = ref<VolumeRow | null>(null)
// 正在导出的卷名（行内 loading 态）
const exporting = ref('')

/** 确认后执行导出：经 Agent 隧道起临时容器把卷打成 tar 流回浏览器下载。
 *  不落盘平台侧；删除临时容器由后端在流结束时自动完成。 */
async function doExport() {
  const r = exportTarget.value
  if (!r || exporting.value) return
  exportTarget.value = null
  exporting.value = r.name
  try {
    const res = await api.get(`/api/v1/volumes/${encodeURIComponent(r.name)}/export`, {
      params: { node_id: r.node_id },
      responseType: 'blob',
    })
    const url = URL.createObjectURL(res.data as Blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `volume-${r.name}-${new Date().toISOString().slice(0, 10)}.tar`
    a.click()
    URL.revokeObjectURL(url)
    pushToast('success', `卷 ${r.name} 已导出为 tar 包`)
  } catch (e: any) {
    pushToast('error', e?.response?.data?.error || '导出失败：节点可能无可用基础镜像或卷不可达')
  } finally {
    exporting.value = ''
  }
}

async function load() {
  loading.value = true
  try {
    const res = await api.get('/api/v1/volumes')
    let list = res.data || []
    if (kw.value) {
      const k = kw.value.toLowerCase()
      list = list.filter((r: VolumeRow) => r.name.toLowerCase().includes(k))
    }
    if (nodeFilter.value) list = list.filter((r: VolumeRow) => r.node_id === nodeFilter.value)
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
    pushToast('error', '节点与卷名必填'); return
  }
  const payload: any = { node_id: form.value.node_id, name: form.value.name, driver: form.value.driver }
  if (form.value.driver === 'nfs') payload.options = { device: form.value.nfs_device }
  try {
    await api.post('/api/v1/volumes', payload)
    pushToast('success', `卷 ${form.value.name} 已创建`)
    showForm.value = false
    form.value = { node_id: 0, name: '', driver: 'local', nfs_device: '', note: '' }
    await load()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '创建失败')
  }
}

async function openDetail(r: VolumeRow) {
  try {
    const res = await api.get(`/api/v1/volumes/${encodeURIComponent(r.name)}/detail`, {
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
    await api.delete(`/api/v1/volumes/${encodeURIComponent(removeTarget.value.name)}`, {
      data: { node_id: removeTarget.value.node_id },
      ...await confirmHeaders(),
    })
    pushToast('success', `卷 ${removeTarget.value.name} 已删除`)
    removeTarget.value = null
    await load()
  } catch (e: any) {
    const code = e.response?.data?.code
    if (code === 4091 || e.response?.status === 409) {
      pushToast('error', '数据卷被容器挂载，拒绝删除（需先移除挂载）')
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
        <h1 class="page-title">数据卷管理</h1>
        <p class="page-sub">持久化存储的创建、挂载与回收；local / nfs 驱动，tmpfs 归容器创建挂载配置。</p>
      </div>
    </div>

    <div class="filter-bar card">
      <div class="filter-item">
        <span class="fl">卷名称</span>
        <input v-model="kw" class="input" style="width:180px" placeholder="如 mysql-data" @keyup.enter="page = 1; load()" />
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
      <button v-if="auth.can('volumes:create')" class="btn btn-primary" @click="showForm = true"><Icon name="plus" :size="14" /> 新增数据卷</button>
    </div>

    <div class="card" style="padding:0">
      <div class="tbl-toolbar">
        <div class="flex">
          <span class="subtle">数据卷</span>
          <span class="tb-count">{{ rows.length }} 个卷</span>
        </div>
        <div class="grow"></div>
        <button class="btn btn-default btn-sm" @click="load"><Icon name="refresh" :size="13" /> 刷新</button>
      </div>
      <div class="tbl-wrap">
        <table v-if="!loading" class="tbl">
          <thead><tr><th>卷名称</th><th>所属节点</th><th>驱动</th><th>挂载容器</th><th>占用大小</th><th>创建时间</th><th class="sticky-col" style="width:110px">操作</th></tr></thead>
          <tbody>
            <tr v-for="r in paged" :key="r.name + r.node_id">
              <td>
                <div class="cell-main" :title="r.note || ''"><Icon name="database" :size="14" /> {{ r.name }}</div>
                <div class="cell-sub mono" :title="r.mountpoint || '挂载点由节点上报'">{{ r.mountpoint || '—' }}</div>
              </td>
              <td class="subtle">{{ r.node }}</td>
              <td><span class="tag" :class="r.driver === 'local' ? 'tag-cy' : 'tag-info'">{{ r.driver }}</span></td>
              <td>
                <span v-if="r.containers === undefined" class="subtle" title="该节点容器统计失败，非 0">—</span>
                <span v-else-if="r.containers > 0" class="tag tag-info">{{ r.containers }} 个</span>
                <span v-else class="subtle">未挂载</span>
              </td>
              <td style="font-variant-numeric:tabular-nums">{{ r.size_mb ? r.size_mb + ' MB' : '—' }}</td>
              <td class="subtle mono" style="font-size:12px">{{ fmtTime(r.created_at) }}</td>
              <td class="ops sticky-col" style="width:160px">
                <button class="op pri" @click="openDetail(r)"><Icon name="eye" :size="12" />详情</button>
                <button class="op" :disabled="exporting === r.name" @click="exportTarget = r"><Icon name="download" :size="12" />{{ exporting === r.name ? '导出中…' : '导出' }}</button>
                <button v-if="auth.can('volumes:delete')" class="op dg" @click="removeTarget = r">删除</button>
              </td>
            </tr>
            <tr v-if="!rows.length"><td colspan="7">
              <div class="empty">
                <Icon name="database" :size="34" class="e-ic" />
                <div class="e-t">暂无数据卷</div>
                <div class="e-d">点击「新增数据卷」创建持久化存储，或由容器创建时按需自动创建</div>
              </div>
            </td></tr>
          </tbody>
        </table>
        <div v-else class="loading">加载中…</div>
      </div>
      <div v-if="pages > 1" class="pgn">
        <span class="total">共 {{ rows.length }} 个卷 · 第 {{ page }}/{{ pages }} 页</span>
        <button class="pp" :class="{ dis: page <= 1 }" @click="prevPage">‹</button>
        <button v-for="p in pages" :key="p" class="pp" :class="{ on: p === page }" @click="page = p">{{ p }}</button>
        <button class="pp" :class="{ dis: page >= pages }" @click="nextPage">›</button>
      </div>
    </div>

    <div v-if="showForm" class="overlay" @click.self="showForm = false">
      <div class="dialog card" style="width:460px">
        <div class="dlg-head"><h3>新建数据卷</h3><button class="close" @click="showForm = false">&times;</button></div>
        <div class="dlg-body">
          <div class="form-item"><label>节点 *</label>
            <select v-model.number="form.node_id" class="input"><option :value="0">选择节点</option>
              <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}</option></select>
          </div>
          <div class="form-item"><label>卷名 *</label><input v-model="form.name" class="input" placeholder="web-data" /></div>
          <div class="form-item"><label>驱动</label>
            <select v-model="form.driver" class="input"><option value="local">local</option><option value="nfs">nfs</option></select>
          </div>
          <div v-if="form.driver === 'nfs'" class="form-item"><label>NFS device *</label>
            <input v-model="form.nfs_device" class="input" placeholder="nfs://host:/export" /></div>
          <div class="form-item"><label>备注</label><input v-model="form.note" class="input" placeholder="可选，如「MySQL 数据卷」" /></div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="showForm = false">取消</button>
          <button class="btn btn-primary" @click="create">创建</button>
        </div>
      </div>
    </div>

    <div v-if="detailName" class="overlay" @click.self="closeDetail">
      <div class="dialog card" style="width:600px">
        <div class="dlg-head"><h3>卷详情：{{ detailName }}</h3><button class="close" @click="closeDetail">&times;</button></div>
        <div class="dlg-body">
          <div class="dlist">
            <div class="dl-item"><span class="dk">卷名称</span><span class="dv mono">{{ detailName }}</span></div>
            <div class="dl-item"><span class="dk">驱动</span><span class="dv">{{ detail?.driver }}</span></div>
            <div class="dl-item"><span class="dk">挂载点</span><span class="dv mono">{{ detail?.mountpoint || '—' }}</span></div>
            <div class="dl-item"><span class="dk">占用大小</span><span class="dv">{{ detail?.size ? Math.round(detail.size / 1024 / 1024) + ' MB' : '—' }}</span></div>
            <div class="dl-item"><span class="dk">挂载选项</span><span class="dv mono" style="font-size:11.5px">{{ JSON.stringify(detail?.options || {}) || '—' }}</span></div>
            <div class="dl-item"><span class="dk">备份策略</span><span class="dv">
              <span v-if="detail?.snapshot" class="tag tag-success">每日 02:00 快照</span>
              <span v-else class="tag tag-gray">未配置</span>
            </span></div>
          </div>

          <div class="sec-title">挂载中的容器</div>
          <table v-if="(detail?.usage || []).length" class="tbl">
          <thead><tr><th>容器名</th><th>容器 ID</th></tr></thead>
          <tbody>
            <tr v-for="(u, i) in detail.usage" :key="i">
              <td>{{ u.name }}</td><td class="mono subtle">{{ u.container?.slice(0, 12) }}</td>
            </tr>
          </tbody>
        </table>
        <div v-else class="empty-sm">当前无容器挂载</div>

          <div class="hint">v1 数据卷由 docker 驱动管理，平台侧尚未接入快照任务；生产备份建议对 nfs 卷做存储层快照，local 卷随节点备份任务覆盖。</div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-primary" @click="closeDetail">关闭</button>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :visible="removeTarget !== null"
      title="删除数据卷"
      :message="`确认删除数据卷 ${removeTarget?.name ?? ''}（${removeTarget?.node ?? ''}）？已挂载的卷将被拒绝。`"
      confirm-text="确认删除"
      danger
      @confirm="doRemove"
      @cancel="removeTarget = null"
    />

    <!-- export confirm（确认后才开始打包下载，导出为只读操作不影响卷数据） -->
    <ConfirmDialog
      :visible="exportTarget !== null"
      title="导出数据卷"
      :message="`将把数据卷 ${exportTarget?.name ?? ''}（${exportTarget?.node ?? ''}）的卷数据打包为 tar 包下载；大卷可能耗时较长。导出经只读临时容器完成，不影响卷内数据。确认导出吗？`"
      confirm-text="确认导出"
      @confirm="doExport"
      @cancel="exportTarget = null"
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
.hint { font-size: 12px; color: var(--text-3); line-height: 1.7; margin-top: 14px; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.dlg-body { padding: 18px 22px; overflow-y: auto; flex: 1; }
.form-item { display: flex; flex-direction: column; gap: 6px; margin-bottom: 12px; }
.form-item label { font-size: 12.5px; color: var(--text-2); font-weight: 500; }
</style>
