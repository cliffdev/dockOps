<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '@/api/client'
import { confirmHeaders } from '@/api/confirm'
import { pushToast } from '@/api/toast'
import Icon from '@/components/Icon.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { openImagesSession } from '@/api/ws'
import { buildPullPayload } from '@/api/pullpayload'
import type { ImageRow } from '@/api/types'
import { useAuthStore } from '@/stores/auth'

// M15: 写操作按服务端权限点隐藏（服务端仍是唯一安全边界）。
const auth = useAuthStore()
const router = useRouter()

interface PullFrame {
  ch: 'images'
  ref: string
  data: { stage: string; progress: number; layer?: string; message?: string; detail?: string }
}

const rows = ref<ImageRow[]>([])
const loading = ref(false)
const kw = ref('')
const nodeFilter = ref<number | ''>('')
const nodes = ref<{ id: number; name: string }[]>([])
const page = ref(1)
const perPage = 10
const pages = ref(1)
const selected = ref<string[]>([])

const pullNode = ref<number | null>(null)
const pullRef = ref('')
const pullRegistry = ref<number | null>(null) // 9.4: private registry credential
const registries = ref<{ id: number; name: string; url: string }[]>([])
const pulling = ref(false)
const pullFrames = ref<PullFrame[]>([])
const pullDone = ref(false)
const pullOpen = ref(false)
let pullSession: { close: () => void } | null = null

const removeTarget = ref<ImageRow | null>(null)
const batchRemoveOpen = ref(false)
const uploadTarget = ref<number | null>(null)
const uploadTag = ref('')

// 原型拉取弹窗的 6 个阶段。后端 stage 只有 Pulling/Downloading/Verifying/Complete，
// Digest 与 Status 从 detail（docker 原始 status 文本）识别，未出现则保持灰色，不伪造。
const PULL_STAGES = ['Pulling', 'Downloading', 'Verifying', 'Digest', 'Complete', 'Status']
function stageReached(st: string): boolean {
  return pullFrames.value.some((f) => {
    const s = f.data.stage
    const d = f.data.detail || ''
    if (st === 'Digest') return s === 'Digest' || /^Digest:/i.test(d)
    if (st === 'Status') return s === 'Status' || /^Status:/i.test(d)
    return s === st
  })
}
const reachedIdx = computed(() => {
  let idx = -1
  PULL_STAGES.forEach((st, i) => { if (stageReached(st)) idx = i })
  return idx
})

function keyOf(r: ImageRow) { return `${r.node_id}|${r.ref || `${r.repo}:${r.tag}`}` }

function fmtTime(s?: string) {
  if (!s) return '—'
  const d = new Date(s)
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString('zh-CN', { hour12: false })
}

async function load() {
  loading.value = true
  try {
    const res = await api.get('/api/v1/images')
    let list = res.data || []
    if (kw.value) {
      const k = kw.value.toLowerCase()
      list = list.filter((r: ImageRow) => (r.ref || `${r.repo}:${r.tag}`).toLowerCase().includes(k))
    }
    if (nodeFilter.value) list = list.filter((r: ImageRow) => r.node_id === nodeFilter.value)
    rows.value = list
    pages.value = Math.max(1, Math.ceil(list.length / perPage))
    // 选择只对当前筛选结果有效，刷新后剔除已不存在的行
    const alive = new Set(list.map((r: ImageRow) => keyOf(r)))
    selected.value = selected.value.filter((k) => alive.has(k))
  } finally {
    loading.value = false
  }
}
async function loadNodes() {
  try {
    const res = await api.get('/api/v1/nodes')
    nodes.value = (res.data || []).map((n: any) => ({ id: n.id, name: n.name }))
  } catch { /* optional */ }
}
async function loadRegistries() {
  try {
    const res = await api.get('/api/v1/registries')
    registries.value = (res.data || []).map((r: any) => ({ id: r.id, name: r.name, url: r.url }))
  } catch { /* optional */ }
}

const paged = computed(() => rows.value.slice((page.value - 1) * perPage, page.value * perPage))
const allChecked = computed({
  get: () => paged.value.length > 0 && paged.value.every((r) => selected.value.includes(keyOf(r))),
  set: (v: boolean) => {
    const keys = paged.value.map((r) => keyOf(r))
    if (v) selected.value = [...new Set([...selected.value, ...keys])]
    else selected.value = selected.value.filter((k) => !keys.includes(k))
  },
})
function toggleSel(r: ImageRow) {
  const k = keyOf(r)
  if (selected.value.includes(k)) selected.value = selected.value.filter((x) => x !== k)
  else selected.value.push(k)
}
function prevPage() { if (page.value > 1) page.value-- }
function nextPage() { if (page.value < pages.value) page.value++ }

// pull with live progress over WS ch:"images" (backend BroadcastImage)
function openPull(node?: number, ref_?: string) {
  pullOpen.value = true
  pullDone.value = false
  pullFrames.value = []
  if (node) pullNode.value = node
  if (ref_) pullRef.value = ref_
}
function closePullModal() {
  closePull()
  pullOpen.value = false
}
async function pull() {
  if (!pullNode.value || !pullRef.value) return
  pulling.value = true
  pullDone.value = false
  pullFrames.value = []
  try {
    await api.post('/api/v1/images/pull', buildPullPayload(pullNode.value, pullRef.value, pullRegistry.value))
    pullSession = openImagesSession(pullRef.value,
      (f: PullFrame) => {
        pullFrames.value = [...pullFrames.value, f]
        // M21: 后端在失败时广播 stage=Error，必须结束弹窗并提示，不能一直「拉取中」。
        if (f.data.stage === 'Error') {
          pushToast('error', f.data.message || '拉取失败')
          pullSession?.close()
          pullSession = null
          pulling.value = false
          return
        }
        if (f.data.stage === 'Complete') {
          pullDone.value = true
          pulling.value = false
          pullSession?.close()
          pullSession = null
          load()
        }
      },
      () => { pullSession = null },
    )
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '拉取失败')
    pulling.value = false
  }
}
function closePull() {
  pullSession?.close()
  pullSession = null
  pulling.value = false
}

// 从镜像创建容器：跳转容器页并带预填参数（原型 imgCreate）
function createFromImage(r: ImageRow) {
  router.push({
    name: 'containers',
    query: { create: '1', image: r.ref || `${r.repo}:${r.tag}`, node: String(r.node_id) },
  })
}

async function loadFile(e: Event) {
  const file = (e.target as HTMLInputElement).files?.[0]
  if (!file) return
  if (!uploadTarget.value) {
    pushToast('error', '请先选择上传目标节点（上传修复：此前 node_id 恒为 0）')
    return
  }
  const fd = new FormData()
  fd.append('file', file)
  fd.append('node_id', String(uploadTarget.value))
  if (uploadTag.value) fd.append('tag', uploadTag.value)
  try {
    const res = await api.post('/api/v1/images/load', fd, {
      headers: { 'Content-Type': 'multipart/form-data' },
    })
    pushToast('success', `镜像已加载到节点 ${nodes.value.find((n) => n.id === uploadTarget.value)?.name}：${res.data?.ref || '完成'}`)
    await load()
  } catch (err: any) {
    pushToast('error', err.response?.data?.error || '加载失败')
  }
}

async function doRemove() {
  if (!removeTarget.value) return
  try {
    // M20: ref 可能含 "/"（registry/team/app），走 query 传输避免路径分段。
    await api.delete('/api/v1/images', {
      params: { ref: removeTarget.value.ref },
      data: { node_id: removeTarget.value.node_id },
      ...await confirmHeaders(),
    })
    pushToast('success', `镜像 ${removeTarget.value.ref} 已删除`)
    removeTarget.value = null
    await load()
  } catch (e: any) {
    const code = e.response?.data?.code
    if (code === 4090) pushToast('error', '镜像被容器引用，无法删除（4090）')
    else pushToast('error', e.response?.data?.error || '删除失败')
  }
}

async function batchRemove() {
  const targets = rows.value.filter((r) => selected.value.includes(keyOf(r)))
  if (!targets.length) return
  let ok = 0
  let fail = 0
  for (const r of targets) {
    try {
      // 令牌一次性使用：每个删除请求前独立签发。
      await api.delete('/api/v1/images', { params: { ref: r.ref }, data: { node_id: r.node_id }, ...await confirmHeaders() })
      ok++
    } catch {
      fail++
    }
  }
  batchRemoveOpen.value = false
  if (fail > 0) pushToast('error', `批量删除完成：成功 ${ok} / 失败 ${fail}（被引用或节点不可达的镜像已跳过）`)
  else pushToast('success', `已删除 ${ok} 个镜像`)
  selected.value = []
  await load()
}

onMounted(() => { load(); loadNodes(); loadRegistries() })
onBeforeUnmount(() => { pullSession?.close() })
</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <h1 class="page-title">镜像管理</h1>
        <p class="page-sub">镜像的拉取、缓存与分发管理，支持私有仓库。</p>
      </div>
    </div>

    <div class="filter-bar card">
      <div class="filter-item">
        <span class="fl">镜像名称</span>
        <input v-model="kw" class="input" style="width:170px" placeholder="如 nginx" @keyup.enter="page = 1; load()" />
      </div>
      <div class="filter-item">
        <span class="fl">所属节点</span>
        <select v-model="nodeFilter" class="input" style="width:150px" @change="page = 1; load()">
          <option value="">全部节点</option>
          <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}</option>
        </select>
      </div>
      <button class="btn btn-primary" @click="page = 1; load()"><Icon name="search" :size="14" /> 查询</button>
      <button class="btn btn-default" @click="kw=''; nodeFilter=''; page=1; selected=[]; load()">重置</button>
      <div class="filter-spacer"></div>
      <button v-if="auth.can('images:delete')" class="btn btn-danger" :disabled="!selected.length" @click="batchRemoveOpen = true">
        <Icon name="trash" :size="14" /> 批量删除
      </button>
      <button v-if="auth.can('images:upload')" class="btn btn-default" @click="openPull()">
        <Icon name="upload" :size="14" /> 上传镜像
      </button>
      <button v-if="auth.can('images:pull')" class="btn btn-primary" @click="openPull()">
        <Icon name="download" :size="14" /> 拉取镜像
      </button>
    </div>

    <div class="card" style="padding:0">
      <div class="tbl-toolbar">
        <div class="flex">
          <span class="subtle">镜像缓存</span>
          <span class="tb-count">{{ rows.length }} 个镜像</span>
        </div>
        <span v-if="selected.length" class="batch-tag">
          <Icon name="check" :size="13" /> 已选 {{ selected.length }} 个镜像
          <span class="x" @click="selected = []"><Icon name="x" :size="12" /></span>
        </span>
        <div class="grow"></div>
        <button class="btn btn-default btn-sm" @click="load"><Icon name="refresh" :size="13" /> 刷新</button>
      </div>

      <div class="tbl-wrap">
        <table v-if="!loading" class="tbl">
          <thead>
            <tr>
              <th style="width:36px"><span class="cbx" :class="{ on: allChecked }" @click="allChecked = !allChecked"></span></th>
              <th>镜像名称 / 标签</th><th>镜像 ID</th><th>所属节点</th><th>大小</th><th>创建时间</th><th>引用</th>
              <th class="sticky-col" style="width:200px">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in paged" :key="keyOf(r)" :class="{ 'sel-row': selected.includes(keyOf(r)) }">
              <td><span class="cbx" :class="{ on: selected.includes(keyOf(r)) }" @click="toggleSel(r)"></span></td>
              <td>
                <div class="cell-main"><Icon name="layers" :size="14" /> {{ r.repo || (r.ref || '').split(':')[0] }}</div>
                <div class="cell-sub">{{ r.tag || (r.ref || '').split(':')[1] || 'latest' }}</div>
              </td>
              <td class="mono subtle">{{ r.id?.slice(0, 12) }}</td>
              <td class="subtle">{{ r.node }}</td>
              <td style="font-variant-numeric:tabular-nums">{{ r.size_mb }} MB</td>
              <td class="subtle mono" style="font-size:12px">{{ fmtTime(r.created_at) }}</td>
              <td>
                <span v-if="r.referenced > 1" class="tag tag-info" title="该 ref 存在的节点数">存在于 {{ r.referenced }} 个节点</span>
                <span v-else class="tag tag-gray">未被使用</span>
              </td>
              <td class="ops sticky-col">
                <button v-if="auth.can('containers:create')" class="op" @click="createFromImage(r)">创建容器</button>
                <button v-if="auth.can('images:pull')" class="op" @click="openPull(r.node_id, r.ref || `${r.repo}:${r.tag}`)">更新</button>
                <button v-if="auth.can('images:delete')" class="op dg" @click="removeTarget = r">删除</button>
              </td>
            </tr>
            <tr v-if="!rows.length"><td colspan="8">
              <div class="empty">
                <Icon name="layers" :size="34" class="e-ic" />
                <div class="e-t">暂无镜像</div>
                <div class="e-d">该节点还没有镜像缓存，可以拉取一个试试</div>
                <button v-if="auth.can('images:pull')" class="btn btn-primary" style="margin-top:6px" @click="openPull()"><Icon name="download" :size="14" /> 拉取镜像</button>
              </div>
            </td></tr>
          </tbody>
        </table>
        <div v-else class="loading">加载中…</div>
      </div>

      <div v-if="pages > 1" class="pgn">
        <span class="total">共 {{ rows.length }} 个镜像 · 第 {{ page }}/{{ pages }} 页</span>
        <button class="pp" :class="{ dis: page <= 1 }" @click="prevPage">‹</button>
        <button v-for="p in pages" :key="p" class="pp" :class="{ on: p === page }" @click="page = p">{{ p }}</button>
        <button class="pp" :class="{ dis: page >= pages }" @click="nextPage">›</button>
      </div>
    </div>

    <!-- 拉取 / 上传镜像弹窗（原型：拉取镜像按钮在筛选栏拉起弹窗） -->
    <div v-if="pullOpen" class="overlay" @click.self="closePullModal">
      <div class="dialog card" style="width:560px">
        <div class="dlg-head">
          <h3>拉取镜像{{ pullRef ? ' · ' + pullRef : '' }}</h3>
          <button class="close" @click="closePullModal">&times;</button>
        </div>
        <div class="dlg-body">
          <div class="form-item"><label>目标节点 *</label>
            <select v-model="pullNode" class="input" :disabled="pulling">
              <option :value="null">选择节点</option>
              <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}</option>
            </select>
          </div>
          <div class="form-item"><label>镜像 ref *</label>
            <input v-model="pullRef" class="input mono" placeholder="nginx:1.25" :disabled="pulling" />
          </div>
          <div class="form-item"><label>仓库凭证</label>
            <select v-model="pullRegistry" class="input" title="私有仓库凭证用于本次拉取（凭证不经过浏览器）" :disabled="pulling">
              <option :value="null">匿名 / 按镜像自动匹配</option>
              <option v-for="r in registries" :key="r.id" :value="r.id">{{ r.name }}</option>
            </select>
          </div>

          <div v-if="pulling || pullFrames.length" class="stage-strip">
            <div v-for="(st, i) in PULL_STAGES" :key="st" class="stage" :class="{ on: i === reachedIdx, done: i < reachedIdx }">{{ st }}</div>
          </div>
          <div v-if="pullFrames.length" class="frame-list">
            <div v-for="(f, i) in pullFrames.slice(-8)" :key="i" class="frame">
              <span class="f-stage" :class="{ complete: f.data.stage === 'Complete' }">{{ f.data.detail || f.data.stage }}</span>
              <div class="f-bar"><div class="f-fill" :style="{ width: Math.min(100, f.data.progress) + '%' }"></div></div>
              <span class="f-pct">{{ Math.round(f.data.progress) }}%</span>
            </div>
          </div>
          <div v-else-if="!pulling" class="f-help">填写节点与镜像 ref 后点击「开始拉取」。</div>
          <div v-else class="f-help">等待进度帧…</div>

          <div class="form-sec-title">或上传本地 tar</div>
          <div class="pull-row">
            <select v-model="uploadTarget" class="input" style="width:150px">
              <option :value="null">上传目标节点…</option>
              <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}</option>
            </select>
            <input v-model="uploadTag" class="input" style="flex:1" placeholder="重打标签（可选）" />
            <label v-if="auth.can('images:upload')" class="btn btn-default">选择 tar
              <input type="file" accept="application/x-tar" hidden @change="loadFile" />
            </label>
          </div>
        </div>
        <div class="dlg-foot">
          <span class="fl">{{ pullDone ? '拉取完成' : pulling ? '拉取中…' : '' }}</span>
          <button class="btn btn-default" @click="closePullModal">关闭</button>
          <button v-if="pulling" class="btn btn-default" @click="closePull">取消拉取</button>
          <button v-else-if="auth.can('images:pull')" class="btn btn-primary" :disabled="!pullNode || !pullRef" @click="pull">开始拉取</button>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :visible="removeTarget !== null"
      title="删除镜像"
      :message="`确认删除镜像 ${removeTarget?.ref ?? ''}（${removeTarget?.node ?? ''}）？被容器引用的镜像会被拒绝。`"
      confirm-text="确认删除"
      danger
      @confirm="doRemove"
      @cancel="removeTarget = null"
    />
    <ConfirmDialog
      :visible="batchRemoveOpen"
      title="批量删除镜像"
      :message="`确认删除选中的 ${selected.length} 个镜像？被容器引用的镜像将被自动跳过。`"
      confirm-text="批量删除"
      danger
      @confirm="batchRemove"
      @cancel="batchRemoveOpen = false"
    />
  </div>
</template>

<style scoped>
.subtle { color: var(--text-3); font-size: 12px; }
.cell-main { font-size: 13px; font-weight: 500; }
.cell-sub { font-size: 11px; color: var(--text-3); margin-top: 2px; }
.empty { display: flex; flex-direction: column; align-items: center; padding: 36px; color: var(--text-3); gap: 6px; }
.empty .e-t { font-size: 13.5px; color: var(--text-2); font-weight: 500; }
.empty .e-d { font-size: 12px; }
.loading { text-align: center; padding: 32px; color: var(--text-3); }
.pgn { display: flex; align-items: center; gap: 8px; padding: 12px 18px; border-top: 1px solid var(--border); }
.pgn .total { font-size: 12px; color: var(--text-3); margin-right: auto; }
.pp { border: 1px solid var(--border); background: none; border-radius: 5px; padding: 3px 9px; font-size: 12px; cursor: pointer; color: var(--text-2); }
.pp.on { background: var(--primary); border-color: var(--primary); color: #fff; }
.pp.dis { opacity: .4; pointer-events: none; }
.pull-row { display: flex; gap: 10px; align-items: center; }
.stage-strip { display: flex; gap: 6px; margin: 4px 0 14px; flex-wrap: wrap; }
.stage { flex: 1; min-width: 74px; text-align: center; font-size: 11.5px; padding: 6px 0; border-radius: 6px; border: 1px solid var(--border); color: var(--text-3); }
.stage.done { border-color: var(--success); color: var(--success); background: var(--success-bg); }
.stage.on { border-color: var(--primary); color: var(--primary); background: var(--info-bg); }
.frame-list { display: flex; flex-direction: column; gap: 8px; }
.frame { display: flex; align-items: center; gap: 10px; font-size: 12px; }
.f-stage { width: 130px; color: var(--text-2); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.f-stage.complete { color: var(--success); font-weight: 600; }
.f-bar { flex: 1; height: 8px; background: var(--hover-bg); border-radius: 4px; overflow: hidden; }
.f-fill { height: 100%; background: linear-gradient(90deg, #1677ff, #13c2c2); transition: width .4s; }
.f-pct { width: 44px; text-align: right; color: var(--text-3); font-variant-numeric: tabular-nums; }
.f-help { color: var(--text-3); font-size: 12px; }
.form-sec-title { font-size: 13px; font-weight: 600; margin: 16px 0 10px; }
.form-item { display: flex; flex-direction: column; gap: 6px; margin-bottom: 12px; }
.form-item label { font-size: 12.5px; color: var(--text-2); font-weight: 500; }
.dialog { display: flex; flex-direction: column; max-height: 88vh; }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); flex-shrink: 0; }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.dlg-body { padding: 18px 22px; overflow-y: auto; flex: 1; }
.dlg-foot { display: flex; justify-content: flex-end; align-items: center; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); flex-shrink: 0; }
.dlg-foot .fl { margin-right: auto; font-size: 12px; color: var(--text-3); }
</style>
