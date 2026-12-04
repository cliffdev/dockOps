<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { api } from '@/api/client'
import Icon from '@/components/Icon.vue'
import { pushToast } from '@/api/toast'
import { useAuthStore } from '@/stores/auth'

// M15: 导出属于 audit:export，按权限隐藏入口。
const auth = useAuthStore()

interface AuditRow {
  id: number; occurred_at: string; actor_name: string; node_name: string
  object_type: string; action: string; result: string
  params: any; client_ip: string; duration_ms: number | null
}

const rows = ref<AuditRow[]>([])
const total = ref(0)
const successRate = ref<number | null>(null)
const loading = ref(true)

// filters (four dimensions)
const fRange = ref<'today' | '7d' | '30d' | 'all'>('7d')
const fUser = ref('')
const fType = ref('')
const fResult = ref('')
const page = ref(1)
const perPage = 10

const types = ['容器', '镜像', '节点', '数据卷', '网络', '登录', '用户', '角色', '仓库', '通知']

async function load() {
  loading.value = true
  try {
    const params: Record<string, string> = { page: String(page.value), per_page: String(perPage) }
    if (fRange.value === 'today') params.range = 'today'
    else if (fRange.value === '7d') params.range = '7d'
    else if (fRange.value === '30d') params.range = '30d'
    if (fUser.value) params.user = fUser.value
    if (fType.value) params.type = fType.value
    if (fResult.value) params.result = fResult.value
    const res = await api.get('/api/v1/audit', { params })
    rows.value = res.data.items ?? []
    total.value = res.data.total ?? 0
    successRate.value = res.data.success_rate ?? null
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || e.message || '审计记录加载失败')
  } finally {
    loading.value = false
  }
}

function reset() { fUser.value = ''; fType.value = ''; fResult.value = ''; page.value = 1; load() }
function fmtTime(iso: string) {
  return new Date(iso).toLocaleString('zh-CN', { hour12: false }).replace(/\//g, '-')
}
function fmtParams(p: any): string {
  if (!p) return ''
  try { return (typeof p === 'string') ? p : JSON.stringify(p) } catch { return String(p) }
}
function tryParseParams(p: string): { ok: boolean; pretty: string } {
  try { return { ok: true, pretty: JSON.stringify(JSON.parse(p), null, 2) } }
  catch { return { ok: false, pretty: p } }
}
const detailRow = ref<AuditRow | null>(null)
function openDetail(r: AuditRow) { detailRow.value = r }
function closeDetail() { detailRow.value = null }
// actor_name 为空时后端 omitempty 会省略该字段；直接取 [0] 会让整页渲染崩溃。
function actorInitial(name?: string) { return (name || '?').slice(0, 1) }
const detailParsed = computed(() => detailRow.value ? tryParseParams(fmtParams(detailRow.value.params)) : { ok: true, pretty: '' })
const detailError = computed(() => {
  if (!detailRow.value || detailRow.value.result !== 'error') return ''
  try { return JSON.parse(fmtParams(detailRow.value.params)).error || fmtParams(detailRow.value.params) }
  catch { return fmtParams(detailRow.value.params) }
})
async function copyParams() {
  try { await navigator.clipboard.writeText(detailParsed.value.pretty); pushToast('success', '已复制 JSON') }
  catch { /* ignore */ }
}
async function exportCSV() {
  try {
    const params: Record<string, string> = {}
    if (fRange.value !== 'all') params.range = fRange.value
    if (fUser.value) params.user = fUser.value
    if (fType.value) params.type = fType.value
    if (fResult.value) params.result = fResult.value
    const res = await api.get('/api/v1/audit/export', { params, responseType: 'blob' })
    const url = URL.createObjectURL(res.data as Blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `dockops-audit-${new Date().toISOString().slice(0, 10)}.csv`
    a.click()
    URL.revokeObjectURL(url)
    pushToast('success', '审计 CSV 已导出')
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '导出失败')
  }
}
function fmtDuration(ms: number | null | undefined) {
  if (ms == null) return '—'
  return ms >= 1000 ? (ms / 1000).toFixed(1) + 's' : ms + 'ms'
}

const pages = computed(() => Math.max(1, Math.ceil(total.value / perPage)))
// H10: the backend already paginated `rows` for this page — slicing again
// made page >= 2 always empty.
const paged = computed(() => rows.value)

onMounted(load)
</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <div class="page-title">操作审计</div>
        <div class="page-sub">全量操作留痕：时间范围、操作人、类型、结果四维筛选，详情弹窗含 params JSON 高亮与复制。</div>
      </div>
    </div>

    <!-- filter bar -->
    <div class="filter-bar">
      <div class="filter-item"><span class="fl">时间范围</span>
        <select v-model="fRange" class="input input-s" @change="page = 1; load()">
          <option value="today">今日</option><option value="7d">近 7 天</option><option value="30d">近 30 天</option><option value="all">全部</option>
        </select>
      </div>
      <div class="filter-item"><span class="fl">操作人</span>
        <input v-model="fUser" class="input input-s" placeholder="按操作人筛选" @keyup.enter="page = 1; load()" />
      </div>
      <div class="filter-item"><span class="fl">类型</span>
        <select v-model="fType" class="input input-s" @change="page = 1; load()">
          <option value="">全部</option><option v-for="t in types" :key="t" :value="t">{{ t }}</option>
        </select>
      </div>
      <div class="filter-item"><span class="fl">结果</span>
        <select v-model="fResult" class="input input-s" @change="page = 1; load()">
          <option value="">全部</option><option value="success">成功</option><option value="error">失败</option>
        </select>
      </div>
      <button class="btn btn-primary" @click="page = 1; load()"><Icon name="search" :size="14" /> 查询</button>
      <button class="btn btn-default" @click="reset">重置</button>
      <div class="filter-spacer"></div>
      <span v-if="successRate != null" class="tag tag-success" style="margin-right:8px">成功率 {{ successRate }}%</span>
      <button v-if="auth.can('audit:export')" class="btn btn-default" @click="exportCSV"><Icon name="download" :size="14" /> 导出 CSV</button>
    </div>

    <!-- table -->
    <div class="card" style="padding:0">
      <div v-if="!loading" class="tbl-wrap">
        <table class="tbl">
          <thead><tr><th>时间</th><th>记录 ID</th><th>操作人</th><th>操作节点</th><th>类型</th><th>操作内容</th><th>结果</th><th>耗时</th><th>客户端 IP</th><th style="width:60px">详情</th></tr></thead>
          <tbody>
            <tr v-for="r in paged" :key="r.id">
              <td class="subtle mono" style="font-size:11.5px">{{ fmtTime(r.occurred_at) }}</td>
              <td class="mono subtle">#{{ r.id }}</td>
              <td><div class="flex" style="gap:8px"><span class="avatar" style="width:22px;height:22px;font-size:10.5px">{{ actorInitial(r.actor_name) }}</span><b>{{ r.actor_name || '—' }}</b></div></td>
              <td class="subtle">{{ r.node_name || '—' }}</td>
              <td><span class="tag" :class="r.object_type === '容器' ? 'tag-info' : r.object_type === '镜像' ? 'tag-cy' : r.object_type === '登录' ? 'tag-warn' : 'tag-gray'">{{ r.object_type }}</span></td>
              <td style="max-width:280px;overflow:hidden;text-overflow:ellipsis" :title="r.action">{{ r.action }}</td>
              <td><span class="tag" :class="r.result === 'success' ? 'tag-success' : 'tag-error'"><span class="tdot"></span>{{ r.result === 'success' ? '成功' : '失败' }}</span></td>
              <td class="mono subtle">{{ fmtDuration(r.duration_ms) }}</td>
              <td class="mono subtle" style="font-size:11.5px">{{ r.client_ip }}</td>
              <td class="ops"><button class="op pri" @click="openDetail(r)"><Icon name="eye" :size="12" />详情</button></td>
            </tr>
            <tr v-if="!paged.length"><td colspan="10"><div class="empty"><Icon name="file" :size="34" class="e-ic" /><div class="e-t">暂无符合条件的审计记录</div><div class="e-d">调整筛选条件后重试</div></div></td></tr>
          </tbody>
        </table>
      </div>
      <div v-else class="card-body"><div class="skel" style="height:300px"></div></div>

      <!-- pagination -->
      <div class="pgn">
        <span class="total">共 {{ total }} 条记录 · 按月分区留存 180 天（到期自动清理），应用账号无修改/删除权限</span>
        <button class="pp" :class="{ dis: page <= 1 }" @click="if (page > 1) { page--; load() }">‹</button>
        <button v-for="p in pages" :key="p" class="pp" :class="{ on: p === page }" @click="page = p; load()">{{ p }}</button>
        <button class="pp" :class="{ dis: page >= pages }" @click="if (page < pages) { page++; load() }">›</button>
      </div>
    </div>

    <!-- detail modal -->
    <div v-if="detailRow" class="overlay" @click.self="closeDetail">
      <div class="dialog card" style="width:640px">
        <div class="dlg-head">
          <h3>审计详情 · {{ detailRow.id }}</h3>
          <button class="close" @click="closeDetail">&times;</button>
        </div>
        <div class="dlg-body">
          <div class="dlist full">
            <div class="dl-item"><span class="dk">记录 ID</span><span class="dv mono">#{{ detailRow.id }}</span></div>
            <div class="dl-item"><span class="dk">操作节点</span><span class="dv">{{ detailRow.node_name || '—' }}</span></div>
            <div class="dl-item"><span class="dk">操作人</span><span class="dv">{{ detailRow.actor_name || '—' }}</span></div>
            <div class="dl-item"><span class="dk">操作类型</span><span class="dv">{{ detailRow.object_type }}</span></div>
            <div class="dl-item"><span class="dk">操作内容</span><span class="dv">{{ detailRow.action }}</span></div>
            <div class="dl-item"><span class="dk">结果</span><span class="dv"><span class="tag" :class="detailRow.result === 'success' ? 'tag-success' : 'tag-error'">{{ detailRow.result === 'success' ? '成功' : '失败' }}</span></span></div>
            <div class="dl-item"><span class="dk">操作时间</span><span class="dv mono">{{ fmtTime(detailRow.occurred_at) }}</span></div>
            <div class="dl-item"><span class="dk">客户端 IP</span><span class="dv mono">{{ detailRow.client_ip }}</span></div>
            <div class="dl-item"><span class="dk">耗时</span><span class="dv mono">{{ fmtDuration(detailRow.duration_ms) }}</span></div>
            <div class="dl-item"><span class="dk">节点</span><span class="dv">{{ detailRow.node_name }}</span></div>
          </div>

          <div v-if="detailError" class="err-strip">
            <Icon name="alert-circle" :size="14" />
            <span>错误摘要：{{ detailError }}</span>
          </div>

          <div class="json-sec-title">请求参数 (params)</div>
          <div class="json-actions">
            <button class="btn btn-default btn-sm" @click="copyParams"><Icon name="copy" :size="13" /> 复制 JSON</button>
          </div>
          <pre class="json-pre">{{ detailRow && detailRow.params == null ? '（无参数）' : detailParsed.pretty }}</pre>
        </div>
        <div class="dlg-foot">
          <span class="fl">事件 ID #{{ detailRow.id }} · 留存 180 天，到期自动清理</span>
          <button class="btn btn-primary" @click="closeDetail">关闭</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.input-s { width: 150px; }
.tag .tdot { width: 6px; height: 6px; border-radius: 50%; background: currentColor; display: inline-block; }
.empty { display: flex; flex-direction: column; align-items: center; padding: 48px 20px; color: var(--text-3); gap: 6px; }
.empty .e-t { font-size: 13.5px; color: var(--text-2); font-weight: 500; }
.empty .e-d { font-size: 12px; }
.overlay { position: fixed; inset: 0; background: var(--mask, rgba(0,0,0,.45)); z-index: 1500; display: flex; align-items: center; justify-content: center; padding: 24px; }
.dialog { display: flex; flex-direction: column; max-height: 88vh; }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); flex-shrink: 0; }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.dlg-head .close { width: 28px; height: 28px; border-radius: 6px; border: none; background: none; cursor: pointer; color: var(--text-3); font-size: 18px; }
.dlg-head .close:hover { background: var(--hover-bg); color: var(--text); }
.dlg-body { padding: 18px 22px; overflow-y: auto; flex: 1; }
.dlist { display: grid; grid-template-columns: repeat(2, 1fr); gap: 0 28px; }
.dlist.full { grid-template-columns: 1fr; }
.dl-item { display: flex; padding: 9px 0; border-bottom: 1px dashed var(--border); font-size: 13px; align-items: flex-start; gap: 12px; }
.dl-item .dk { width: 100px; color: var(--text-3); flex-shrink: 0; font-size: 12.5px; }
.dl-item .dv { flex: 1; min-width: 0; word-break: break-all; color: var(--text); font-weight: 500; }
.dl-item .dv .mono { font-size: 12px; }
.err-strip { display: flex; gap: 8px; align-items: flex-start; margin-top: 16px; padding: 10px 12px; background: var(--error-bg); border-radius: 6px; font-size: 12.5px; color: var(--error); }
.json-sec-title { font-size: 13px; font-weight: 600; margin: 18px 0 8px; display: flex; align-items: center; gap: 8px; }
.json-sec-title::before { content: ''; width: 3px; height: 14px; border-radius: 2px; background: var(--primary); }
.json-actions { display: flex; justify-content: flex-end; margin-bottom: 8px; }
.json-pre { background: #0d1117; color: #7ee787; padding: 14px 16px; border-radius: 8px; font-size: 12px; line-height: 1.6; overflow: auto; max-height: 260px; font-family: 'JetBrains Mono', Consolas, monospace; margin: 0; }
.dlg-foot { display: flex; align-items: center; gap: 10px; padding: 12px 20px; border-top: 1px solid var(--border); }
.dlg-foot .fl { margin-right: auto; font-size: 12px; color: var(--text-3); }
</style>
