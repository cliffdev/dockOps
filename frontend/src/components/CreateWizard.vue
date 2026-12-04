<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { api } from '@/api/client'
import { pushToast } from '@/api/toast'
import { validateDraftStep } from './wizard-validate'

const deployError = ref('')
const deploying = ref(false)

const props = defineProps<{
  nodes: { id: number; name: string; env: string }[]
  images: string[]
  // 镜像管理页「创建容器」入口：预填镜像 ref 与来源节点
  prefillImage?: string
  prefillNode?: number
}>()
const emit = defineEmits<{ (e: 'created', id: string): void; (e: 'close'): void }>()

interface WizardForm {
  name: string; image: string; node_id: number; hostname: string; step: number
  ports: { host: number; container: number; protocol: string }[]
  env_vars: { k: string; v: string }[]
  workdir: string
  command: string[]
  restart: string
  // 阶段十七：资源限额（0 = 不限额）
  cpu_limit: number
  mem_limit_mb: number
  mounts: { type: 'volume' | 'bind' | 'tmpfs'; source: string; target: string; mode: 'rw' | 'ro' }[]
  network: { mode: string; aliases: string[] }
}

const step = ref(1)
const stepNames = ['基础配置', '高级配置', '挂载配置', '网络配置']
const stepSubs = ['选择节点与镜像', '端口、环境变量与策略', '数据卷与绑定挂载', '容器网络接入']
const restartOptions = [
  { v: 'no',           t: 'no · 不自动重启' },
  { v: 'always',       t: 'always · 退出总是重启' },
  { v: 'unless-stopped', t: 'unless-stopped · 除非手动停止' },
  { v: 'on-failure',   t: 'on-failure · 仅异常退出时重启' },
]

// selectors are fetched live (phase 4.2: no more free-text/free-input)
const imageList = ref<string[]>([])
const volumes = ref<{ name: string; driver: string }[]>([])
const networks = ref<{ name: string; driver: string }[]>([])
const showNewVolume = ref(false)
const newVolumeName = ref('')
const curNodeId = computed(() => form.value.node_id)

onMounted(async () => {
  // images: use prop when provided, else fetch from API
  if (props.images?.length) imageList.value = props.images
  await refreshSelectors()
  await loadTemplates()
  // 预填（来自镜像页的「创建容器」）：只填镜像与节点，其余步骤仍由用户确认。
  if (props.prefillImage) {
    if (!imageList.value.includes(props.prefillImage)) {
      imageList.value = [props.prefillImage, ...imageList.value]
    }
    form.value.image = props.prefillImage
  }
  if (props.prefillNode) form.value.node_id = props.prefillNode
  // 用户手册承诺「刷新不丢配置」：从最近一次草稿恢复；显式预填入口不覆盖。
  if (!props.prefillImage && !props.prefillNode) await restoreDraft()
})

// 阶段十七 P1-3：容器配置模板（团队共享，单容器）。
const templateList = ref<{ id: number; name: string; payload: any }[]>([])
const templateName = ref('')

async function loadTemplates() {
  try {
    const res = await api.get('/api/v1/templates')
    templateList.value = Array.isArray(res.data) ? res.data : []
  } catch { /* 模板不可用不阻塞创建 */ }
}

/** 从模板带入步骤 2/3/4 的配置（名称/节点保持当前值）。 */
function applyTemplate(id: number) {
  const tpl = templateList.value.find(t => t.id === id)
  if (!tpl || !tpl.payload) return
  const p = tpl.payload
  if (p.image) form.value.image = p.image
  if (p.hostname) form.value.hostname = p.hostname
  if (Array.isArray(p.ports)) form.value.ports = JSON.parse(JSON.stringify(p.ports))
  if (Array.isArray(p.env_vars)) form.value.env_vars = JSON.parse(JSON.stringify(p.env_vars))
  if (Array.isArray(p.mounts)) form.value.mounts = JSON.parse(JSON.stringify(p.mounts))
  if (p.network && typeof p.network === 'object') {
    form.value.network = { mode: p.network.mode || '', aliases: [...(p.network.aliases || [])] }
  }
  form.value.workdir = p.workdir || ''
  if (Array.isArray(p.command)) form.value.command = [...p.command]
  if (p.restart) form.value.restart = p.restart
  form.value.cpu_limit = Number(p.cpu_limit) || 0
  form.value.mem_limit_mb = Number(p.mem_limit_mb) || 0
  pushToast('success', '已从模板带入配置')
}

/** 把当前向导配置存为模板（payload 与草稿同构）。 */
async function saveAsTemplate() {
  const name = templateName.value.trim()
  if (name.length < 2) { pushToast('warning', '模板名至少 2 个字符'); return }
  try {
    const payload = { ...form.value, step: 4 }
    await api.post('/api/v1/templates', { name, payload })
    pushToast('success', '已保存为模板')
    templateName.value = ''
    await loadTemplates()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '保存模板失败')
  }
}

/** 打开向导时恢复当前用户最近一次草稿（按 updated_at）。 */
async function restoreDraft() {
  try {
    const res = await api.get('/api/v1/drafts')
    const list = Array.isArray(res.data) ? res.data : []
    if (!list.length) return
    const latest = [...list].sort((a: any, b: any) =>
      String(b.updated_at || '').localeCompare(String(a.updated_at || '')))[0]
    const p = latest.payload || latest
    form.value.name = p.name || latest.name || ''
    form.value.image = p.image || latest.image || ''
    form.value.node_id = Number(p.node_id ?? latest.node_id) || 0
    form.value.hostname = p.hostname || ''
    if (Array.isArray(p.ports) && p.ports.length) form.value.ports = p.ports
    if (Array.isArray(p.env_vars) && p.env_vars.length) form.value.env_vars = p.env_vars
    form.value.workdir = p.workdir || ''
    form.value.command = Array.isArray(p.command) ? p.command : []
    form.value.restart = p.restart || form.value.restart
    form.value.cpu_limit = Number(p.cpu_limit) || 0
    form.value.mem_limit_mb = Number(p.mem_limit_mb) || 0
    form.value.mounts = Array.isArray(p.mounts) ? p.mounts : []
    if (p.network && typeof p.network === 'object') {
      form.value.network = { mode: p.network.mode || '', aliases: p.network.aliases || [] }
    }
    step.value = Math.min(4, Math.max(1, Number(latest.step || p.step || 1)))
    form.value.step = step.value
  } catch { /* 恢复失败不阻塞新建 */ }
}
async function refreshSelectors() {
  try {
    const [imgs, vols, nets] = await Promise.all([
      api.get('/api/v1/images'),
      api.get('/api/v1/volumes'),
      api.get('/api/v1/networks'),
    ])
    imageList.value = (imgs.data as any[]).map((i) => i.ref || `${i.repo}:${i.tag}`)
    volumes.value = (vols.data as any[]).map((v) => ({ name: v.name, driver: v.driver }))
    networks.value = (nets.data as any[]).map((n) => ({ name: n.name, driver: n.driver }))
  } catch { /* selectors best-effort */ }
}

// inline volume creation (phase 4.2: ＋创建新卷…)
async function createVolume() {
  if (!newVolumeName.value.trim()) { pushToast('error', '卷名必填'); return }
  try {
    await api.post('/api/v1/volumes', {
      node_id: curNodeId.value, name: newVolumeName.value.trim(), driver: 'local',
    })
    pushToast('success', `卷 ${newVolumeName.value} 已创建`)
    volumes.value = [...volumes.value, { name: newVolumeName.value.trim(), driver: 'local' }]
    form.value.mounts.push({ type: 'volume', source: newVolumeName.value.trim(), target: '', mode: 'rw' })
    showNewVolume.value = false
    newVolumeName.value = ''
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '创建卷失败')
  }
}

const form = ref<WizardForm>({
  name: '', image: '', node_id: 0, hostname: '', step: 1,
  ports: [{ host: 8080, container: 80, protocol: 'tcp' }],
  env_vars: [{ k: 'TZ', v: 'Asia/Shanghai' }],
  workdir: '', command: [], restart: 'unless-stopped', cpu_limit: 0, mem_limit_mb: 0,
  mounts: [], network: { mode: '', aliases: [] },
})

const errors = ref<Record<string, string>>({})
const touched = ref<Set<string>>(new Set())

function addPort() {
  form.value.ports.push({ host: 0, container: 80, protocol: 'tcp' })
}
function removePort(i: number) { form.value.ports.splice(i, 1) }
function addEnv() { form.value.env_vars.push({ k: '', v: '' }) }
function removeEnv(i: number) { form.value.env_vars.splice(i, 1) }
function addMount(type: 'volume' | 'bind' | 'tmpfs') {
  form.value.mounts.push({ type, source: '', target: '', mode: 'rw' })
}
function removeMount(i: number) { form.value.mounts.splice(i, 1) }
// M17: 模板按 type 过滤后遍历，过滤结果的下标不是原数组下标；
// 移除时必须用对象引用找回原位置，否则会删错挂载项。
function removeMountItem(m: { type: string; source: string; target: string; mode: string }) {
  const i = form.value.mounts.findIndex(x => x === m)
  if (i >= 0) removeMount(i)
}
function addAlias() { form.value.network.aliases.push('') }
function removeAlias(i: number) { form.value.network.aliases.splice(i, 1) }

function next() {
  // 步骤 1–3 客户端校验见 wizard-validate.ts（TODO 7.6 遗留缺口在此补齐）。
  const err = validateDraftStep(step.value, form.value)
  errors.value = err
  touched.value = new Set(Object.keys(err))
  if (Object.keys(err).length) return
  step.value = Math.min(4, step.value + 1)
  form.value.step = step.value
  errors.value = {}
  void persistDraft()
}

function prev() {
  step.value = Math.max(1, step.value - 1)
  form.value.step = step.value
  void persistDraft()
}

function gotoStep(n: number) {
  if (n < step.value) {
    step.value = n
    form.value.step = n
    errors.value = {}
    void persistDraft()
  }
}

/** 步骤切换时保存草稿（用户手册：1–3 步即时保存，刷新不丢）。
 *  失败不在此处打断流程：部署仍会再存一次并在失败时阻止。 */
async function persistDraft() {
  if (!form.value.name.trim()) return
  try { await api.put('/api/v1/drafts', form.value) } catch { /* deploy re-saves */ }
}

/** Persist draft for steps 1-3 (design 2.2: refresh must not lose config).
 *  Returns true on success; a failed save must block deployment (H3) so the
 *  backend never deploys a stale draft. */
async function saveDraft(): Promise<boolean> {
  try {
    await api.put('/api/v1/drafts', form.value)
    return true
  } catch (e: any) {
    deployError.value = e.response?.data?.error
      ? `草稿保存失败：${e.response.data.error}`
      : '草稿保存失败，已阻止部署（请重试）'
    return false
  }
}

async function deploy() {
  deploying.value = true
  deployError.value = ''
  try {
    form.value.step = 4
    if (!(await saveDraft())) return
    const drafts = await api.get('/api/v1/drafts')
    const draft = (drafts.data || []).find((d: any) => d.name === form.value.name)
    if (!draft) { deployError.value = '草稿丢失，请重试'; return }
    const res = await api.post('/api/v1/containers', { draft_id: draft.id })
    emit('created', res.data.id)
  } catch (e: any) {
    const code = e.response?.data?.code
    deployError.value = e.response?.data?.error || (code === 4220 ? '端口冲突，请调整端口映射' : '部署失败')
  } finally {
    deploying.value = false
  }
}

// deployment preview summary
const summary = computed(() => {
  const f = form.value
  const node = props.nodes.find(n => n.id === f.node_id)
  const portStr = f.ports.length
    ? f.ports.map(p => `${p.host || '?'}:${p.container || '?'}/${p.protocol}`).join(', ')
    : '无'
  return {
    node: node ? `${node.name}（${node.env}）` : '—',
    name: f.name || '—',
    image: f.image || '—',
    network: f.network.mode || '未指定 · 默认 bridge',
    restart: restartOptions.find(r => r.v === f.restart)?.t || f.restart,
    ports: portStr,
    envCount: f.env_vars.filter(e => e.k).length,
    mountCount: f.mounts.length,
    aliases: f.network.aliases.filter(Boolean).join(', ') || '无',
    limits: [
      f.cpu_limit > 0 ? `${f.cpu_limit} 核 CPU` : '',
      f.mem_limit_mb > 0 ? `${f.mem_limit_mb} MiB 内存` : '',
    ].filter(Boolean).join(' / ') || '不限额',
  }
})
</script>

<template>
  <div class="overlay" @click.self="$emit('close')">
    <div class="dialog card wizard">
      <div class="dlg-head">
        <h3>创建容器</h3>
        <button class="close" @click="$emit('close')">&times;</button>
      </div>

      <!-- steps indicator -->
      <div class="steps">
        <template v-for="(s, i) in stepNames" :key="s">
          <div class="step" :class="{ on: step === i + 1, done: step > i + 1 }" @click="gotoStep(i + 1)">
            <span class="s-dot">{{ step > i + 1 ? '✓' : i + 1 }}</span>
            <div>
              <div class="s-txt">{{ s }}</div>
              <div class="s-sub">{{ stepSubs[i] }}</div>
            </div>
          </div>
          <div v-if="i < stepNames.length - 1" class="step-line" :class="{ done: step > i + 1 }"></div>
        </template>
      </div>

      <div class="dlg-body">
        <!-- step 1: basics -->
        <template v-if="step === 1">
          <div class="row-flex">
            <div class="form-item req">
              <label class="f-label">目标节点</label>
              <select v-model.number="form.node_id" class="input">
                <option :value="0">请选择部署节点</option>
                <option v-for="n in nodes" :key="n.id" :value="n.id">{{ n.name }}（{{ n.env }}）</option>
              </select>
              <div v-if="errors.node_id" class="f-err show">{{ errors.node_id }}</div>
            </div>
            <div class="form-item req">
              <label class="f-label">容器名称</label>
              <input v-model="form.name" class="input" :class="{ err: errors.name }" placeholder="如 api-gateway-01" />
              <div v-if="errors.name" class="f-err show">{{ errors.name }}</div>
            </div>
          </div>

          <div class="form-item req">
            <label class="f-label">选择镜像</label>
            <select v-model="form.image" class="input" :class="{ err: errors.image }">
              <option value="">请选择镜像</option>
              <option v-for="img in imageList" :key="img" :value="img">{{ img }}</option>
            </select>
            <div v-if="errors.image" class="f-err show">{{ errors.image }}</div>
          </div>

          <div class="form-item">
            <label class="f-label">从模板开始（可选）</label>
            <select class="input" @change="applyTemplate(Number(($event.target as HTMLSelectElement).value))">
              <option value="0">不使用模板</option>
              <option v-for="t in templateList" :key="t.id" :value="t.id">{{ t.name }}</option>
            </select>
            <div class="f-help mt8">模板由团队共享，带入镜像、端口、环境变量、挂载与限额；名称/节点仍由本次填写。</div>
          </div>

          <div class="form-item">
            <label class="f-label">容器主机名</label>
            <input v-model="form.hostname" class="input" placeholder="默认与容器名称一致" />
          </div>

          <div class="form-sec-title">运行摘要</div>
          <div class="dlist full">
            <div class="dl-item"><span class="dk">默认网络</span><span class="dv">bridge（可后续步骤更改）</span></div>
            <div class="dl-item"><span class="dk">默认重启策略</span><span class="dv">unless-stopped（可后续步骤更改）</span></div>
          </div>
        </template>

        <!-- step 2: advanced -->
        <template v-if="step === 2">
          <div class="form-sec-title">端口映射</div>
          <template v-for="(p, i) in form.ports" :key="i">
            <div class="kv-row">
              <input v-model.number="p.host" type="number" class="input" :class="{ err: errors[`port_host_${i}`] }" placeholder="宿主端口，如 8080" style="width:100px" />
              <span class="subtle">→</span>
              <input v-model.number="p.container" type="number" class="input" :class="{ err: errors[`port_container_${i}`] }" placeholder="容器端口，如 80" style="width:100px" />
              <select v-model="p.protocol" class="input" style="width:86px">
                <option value="tcp">TCP</option>
                <option value="udp">UDP</option>
              </select>
              <button class="icon-btn x" @click="removePort(i)" title="移除">&times;</button>
            </div>
            <div v-if="errors[`port_host_${i}`] || errors[`port_container_${i}`]" class="f-err show kv-err">
              {{ errors[`port_host_${i}`] || errors[`port_container_${i}`] }}
            </div>
          </template>
          <span class="kv-add" @click="addPort">+ 添加端口映射</span>

          <div class="form-sec-title mt16">环境变量</div>
          <div v-for="(e, i) in form.env_vars" :key="i" class="kv-row">
            <input v-model="e.k" class="input mono" placeholder="KEY，如 TZ" style="width:160px" />
            <input v-model="e.v" class="input mono" placeholder="VALUE，如 Asia/Shanghai" style="flex:1" />
            <button class="icon-btn x" @click="removeEnv(i)" title="移除">&times;</button>
          </div>
          <span class="kv-add" @click="addEnv">+ 添加环境变量</span>

          <div class="row-flex mt16">
            <div class="form-item">
              <label class="f-label">工作目录</label>
              <input v-model="form.workdir" class="input mono" placeholder="/app" />
            </div>
            <div class="form-item">
              <label class="f-label">启动命令</label>
              <input :value="(form.command || []).join(' ')" class="input mono"
                     @input="form.command = ($event.target as HTMLInputElement).value.split(' ').filter(Boolean)"
                     placeholder="覆盖镜像默认 CMD" />
            </div>
          </div>

          <div class="form-item mt16">
            <label class="f-label">重启策略</label>
            <select v-model="form.restart" class="input">
              <option v-for="r in restartOptions" :key="r.v" :value="r.v">{{ r.t }}</option>
            </select>
          </div>

          <div class="form-sec-title mt16">资源限额</div>
          <div class="row-flex">
            <div class="form-item">
              <label class="f-label">CPU 限额（核）</label>
              <input v-model.number="form.cpu_limit" type="number" min="0" step="0.1" class="input" placeholder="0 表示不限额，如 1.5" />
            </div>
            <div class="form-item">
              <label class="f-label">内存限额（MiB）</label>
              <input v-model.number="form.mem_limit_mb" type="number" min="0" step="64" class="input" placeholder="0 表示不限额，如 512" />
            </div>
          </div>
          <div class="f-help mt8">限额写入 Docker HostConfig（NanoCpus/Memory），防止单容器耗尽宿主机资源。</div>
        </template>

        <!-- step 3: mounts -->
        <template v-if="step === 3">
          <div class="form-sec-title">数据卷挂载</div>
          <template v-for="(m, i) in form.mounts.filter(m => m.type === 'volume')" :key="'vol-' + i">
            <div class="kv-row">
              <select v-model="m.source" class="input mono" :class="{ err: errors[`vol_source_${i}`] }" style="width:160px">
                <option value="">选择已有卷</option>
                <option v-for="v in volumes" :key="v.name" :value="v.name">{{ v.name }}（{{ v.driver }}）</option>
              </select>
              <input v-model="m.target" class="input mono" :class="{ err: errors[`vol_target_${i}`] }" placeholder="容器路径，如 /data" style="flex:1" />
              <select v-model="m.mode" class="input" style="width:90px">
                <option value="rw">读写 rw</option>
                <option value="ro">只读 ro</option>
              </select>
              <button class="icon-btn x" @click="removeMountItem(m)" title="移除">&times;</button>
            </div>
            <div v-if="errors[`vol_source_${i}`] || errors[`vol_target_${i}`]" class="f-err show kv-err">
              {{ errors[`vol_source_${i}`] || errors[`vol_target_${i}`] }}
            </div>
          </template>
          <div class="kv-row">
            <button class="btn btn-default btn-sm" @click="showNewVolume = !showNewVolume">＋ 创建新卷…</button>
            <span class="kv-add" @click="addMount('volume')">+ 添加卷挂载</span>
          </div>
          <div v-if="showNewVolume" class="kv-row new-vol">
            <input v-model="newVolumeName" class="input mono" placeholder="新卷名称，仅字母/数字/下划线/连字符" style="flex:1" @keyup.enter="createVolume" />
            <button class="btn btn-primary btn-sm" @click="createVolume">创建</button>
            <button class="btn btn-default btn-sm" @click="showNewVolume = false; newVolumeName = ''">取消</button>
          </div>

          <div class="form-sec-title mt16">绑定挂载（宿主机路径）</div>
          <template v-for="(m, i) in form.mounts.filter(m => m.type === 'bind')" :key="'bind-' + i">
            <div class="kv-row">
              <input v-model="m.source" class="input mono" :class="{ err: errors[`bind_source_${i}`] }" placeholder="宿主机路径，如 /data/conf" style="flex:1" />
              <span class="subtle">→</span>
              <input v-model="m.target" class="input mono" :class="{ err: errors[`bind_target_${i}`] }" placeholder="容器路径，如 /etc/nginx/nginx.conf" style="flex:1" />
              <select v-model="m.mode" class="input" style="width:90px">
                <option value="rw">读写 rw</option>
                <option value="ro">只读 ro</option>
              </select>
              <button class="icon-btn x" @click="removeMountItem(m)" title="移除">&times;</button>
            </div>
            <div v-if="errors[`bind_source_${i}`] || errors[`bind_target_${i}`]" class="f-err show kv-err">
              {{ errors[`bind_source_${i}`] || errors[`bind_target_${i}`] }}
            </div>
          </template>
          <span class="kv-add" @click="addMount('bind')">+ 添加绑定挂载</span>

          <div class="form-sec-title mt16">临时挂载（tmpfs）</div>
          <template v-for="(m, i) in form.mounts.filter(m => m.type === 'tmpfs')" :key="'tmpfs-' + i">
            <div class="kv-row">
              <input v-model="m.target" class="input mono" :class="{ err: errors[`tmpfs_target_${i}`] }" placeholder="容器路径，如 /tmp" style="flex:1" />
              <select v-model="m.mode" class="input" style="width:90px">
                <option value="rw">读写 rw</option>
                <option value="ro">只读 ro</option>
              </select>
              <button class="icon-btn x" @click="removeMountItem(m)" title="移除">&times;</button>
            </div>
            <div v-if="errors[`tmpfs_target_${i}`]" class="f-err show kv-err">{{ errors[`tmpfs_target_${i}`] }}</div>
          </template>
          <span class="kv-add" @click="addMount('tmpfs')">+ 添加 tmpfs 挂载</span>
          <div class="f-help mt8">tmpfs 挂载仅存在于容器生命周期，不占宿主机磁盘。</div>

          <div class="warn-strip mt16">
            <span>⚠</span>
            <span>绑定挂载将直接暴露宿主机文件系统路径，请确认路径可信，避免敏感目录泄漏。</span>
          </div>
        </template>

        <!-- step 4: network + summary -->
        <template v-if="step === 4">
          <div class="form-item req">
            <label class="f-label">Docker 网络</label>
            <select v-model="form.network.mode" class="input">
              <option value="">默认 bridge</option>
              <option v-for="n in networks" :key="n.name" :value="n.name">{{ n.name }}（{{ n.driver }}）</option>
            </select>
            <div class="f-help mt8">同一网络内的容器可通过容器名 / 别名互相访问。</div>
          </div>

          <div class="form-item mt16">
            <label class="f-label">网络别名</label>
            <div v-for="(a, i) in form.network.aliases" :key="i" class="kv-row">
              <input v-model="form.network.aliases[i]" class="input mono" placeholder="如 api backend" style="flex:1" />
              <button class="icon-btn x" @click="removeAlias(i)" title="移除">&times;</button>
            </div>
            <span class="kv-add" @click="addAlias">+ 添加别名</span>
          </div>

          <div class="form-sec-title mt16">部署预览</div>
          <div class="dlist full">
            <div class="dl-item"><span class="dk">目标节点</span><span class="dv">{{ summary.node }}</span></div>
            <div class="dl-item"><span class="dk">容器名称</span><span class="dv">{{ summary.name }}</span></div>
            <div class="dl-item"><span class="dk">镜像</span><span class="dv mono">{{ summary.image }}</span></div>
            <div class="dl-item"><span class="dk">网络</span><span class="dv">{{ summary.network }}</span></div>
            <div class="dl-item"><span class="dk">重启策略</span><span class="dv">{{ summary.restart }}</span></div>
            <div class="dl-item"><span class="dk">端口映射</span><span class="dv mono" style="font-size:12px">{{ summary.ports }}</span></div>
            <div class="dl-item"><span class="dk">环境变量</span><span class="dv">{{ summary.envCount }} 项</span></div>
            <div class="dl-item"><span class="dk">挂载配置</span><span class="dv">{{ summary.mountCount }} 项</span></div>
            <div class="dl-item"><span class="dk">网络别名</span><span class="dv mono">{{ summary.aliases }}</span></div>
            <div class="dl-item"><span class="dk">资源限额</span><span class="dv">{{ summary.limits }}</span></div>
          </div>

          <div class="form-item mt16">
            <label class="f-label">保存为模板（可选）</label>
            <div class="kv-row">
              <input v-model="templateName" class="input" placeholder="模板名，如 nginx-standard" style="flex:1" />
              <button class="btn btn-default btn-sm" @click="saveAsTemplate">存为模板</button>
            </div>
          </div>

          <div class="f-help mt8">以上配置将随部署提交：后端在创建时执行端口冲突预检，网络与卷按步骤自动创建。</div>
        </template>
      </div>

      <div v-if="deployError" class="dlg-error">{{ deployError }}</div>

      <!-- footer -->
      <div class="dlg-foot">
        <span class="fl">步骤 {{ step }} / 4</span>
        <button class="btn btn-default" @click="$emit('close')">取消</button>
        <button v-if="step > 1" class="btn btn-default" @click="prev">上一步</button>
        <button v-if="step < 4" class="btn btn-primary" @click="next">下一步</button>
        <button v-if="step === 4" class="btn btn-primary" :disabled="deploying" @click="deploy">
          <span v-if="deploying" class="spin"></span>
          {{ deploying ? '部署中…' : '创建并启动' }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay { position: fixed; inset: 0; background: var(--mask, rgba(0,0,0,.45)); z-index: 1500; display: flex; align-items: center; justify-content: center; padding: 24px; }
.wizard { width: 720px; max-width: 94vw; max-height: 88vh; display: flex; flex-direction: column; }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); flex-shrink: 0; }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.dlg-head .close { width: 28px; height: 28px; border-radius: 6px; border: none; background: none; cursor: pointer; color: var(--text-3); font-size: 18px; }
.dlg-head .close:hover { background: var(--hover-bg); color: var(--text); }

/* steps indicator */
.steps { display: flex; align-items: center; margin-bottom: 22px; padding: 2px 6px; flex-shrink: 0; }
.step { display: flex; align-items: center; flex: 1; min-width: 0; cursor: default; }
.step:last-child { flex: 0 0 auto; }
.step .s-dot { width: 28px; height: 28px; border-radius: 50%; display: flex; align-items: center; justify-content: center; font-size: 12.5px; font-weight: 600; background: var(--hover-bg); color: var(--text-3); flex-shrink: 0; border: 1.5px solid var(--border); transition: .2s; }
.step.on .s-dot { background: var(--primary); color: #fff; border-color: var(--primary); box-shadow: 0 0 0 4px rgba(22,119,255,.15); }
.step.done .s-dot { background: var(--success-bg, rgba(82,196,26,.1)); color: var(--success); border-color: var(--success); }
.step .s-txt { margin-left: 9px; font-size: 13px; color: var(--text-3); white-space: nowrap; font-weight: 500; }
.step.on .s-txt { color: var(--text); font-weight: 600; }
.step.done .s-txt { color: var(--text-2); }
.step .s-sub { font-size: 11px; color: var(--text-3); margin-top: 1px; }
.step-line { flex: 1; height: 1.5px; background: var(--border); margin: 0 10px; min-width: 16px; }
.step-line.done { background: var(--success); }

/* body */
.dlg-body { padding: 20px 22px; overflow-y: auto; flex: 1; min-height: 0; }

.form-item { margin-bottom: 18px; }
.form-item.req .f-label::before { content: '*'; color: var(--error); margin-right: 4px; font-size: 12px; }
.f-label { display: block; font-size: 13px; color: var(--text-2); margin-bottom: 7px; font-weight: 500; }
.f-help { font-size: 11.5px; color: var(--text-3); margin-top: 5px; }
.f-err { font-size: 11.5px; color: var(--error); margin-top: 5px; display: none; }
.f-err.show { display: block; }
.kv-err { margin-top: 2px; margin-bottom: 4px; }
.form-sec-title { font-size: 13px; font-weight: 600; color: var(--text); margin: 4px 0 14px; display: flex; align-items: center; gap: 8px; }
.form-sec-title::before { content: ''; width: 3px; height: 14px; border-radius: 2px; background: var(--primary); }
.row-flex { display: flex; gap: 12px; }
.row-flex > * { flex: 1; min-width: 0; }
.mt16 { margin-top: 16px; }

/* kv rows */
.kv-row { display: flex; gap: 8px; margin-bottom: 8px; align-items: center; }
.kv-add { font-size: 12.5px; color: var(--primary); cursor: pointer; display: inline-flex; align-items: center; gap: 5px; padding: 4px 2px; font-weight: 500; }
.kv-add:hover { opacity: .8; }

/* icon-btn x */
.icon-btn.x { width: 24px; height: 24px; border-radius: 4px; display: inline-flex; align-items: center; justify-content: center; cursor: pointer; color: var(--text-3); border: none; background: transparent; font-size: 14px; flex-shrink: 0; }
.icon-btn.x:hover { background: var(--error-bg); color: var(--error); }

/* dlist summary */
.dlist { display: grid; grid-template-columns: repeat(2, 1fr); gap: 0 28px; }
.dlist.full { grid-template-columns: 1fr; }
.dl-item { display: flex; padding: 9px 0; border-bottom: 1px dashed var(--border); font-size: 13px; align-items: flex-start; gap: 12px; }
.dl-item .dk { width: 100px; color: var(--text-3); flex-shrink: 0; font-size: 12.5px; }
.dl-item .dv { flex: 1; min-width: 0; word-break: break-all; color: var(--text); font-weight: 500; }
.dl-item .dv .mono { font-size: 12px; }

/* warn / ok strips */
.warn-strip { display: flex; gap: 8px; align-items: flex-start; padding: 10px 12px; background: var(--warning-bg, rgba(250,173,20,.12)); border-radius: 6px; font-size: 12.5px; color: var(--text-2); }
.warn-strip span:first-child { color: var(--warning); font-weight: 700; flex-shrink: 0; }
.ok-strip { display: flex; gap: 8px; align-items: flex-start; padding: 10px 12px; background: var(--success-bg, rgba(82,196,26,.1)); border-radius: 6px; font-size: 12.5px; color: var(--text-2); }
.ok-strip span:first-child { color: var(--success); font-weight: 700; flex-shrink: 0; }

/* footer */
.dlg-error { margin: 10px 22px 0; color: var(--error); font-size: 12.5px; background: var(--error-bg); border-radius: 6px; padding: 8px 10px; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); flex-shrink: 0; align-items: center; }
.dlg-foot .fl { margin-right: auto; font-size: 12px; color: var(--text-3); }

/* loading spin */
.spin { display: inline-block; width: 13px; height: 13px; border: 1.6px solid rgba(255,255,255,.35); border-top-color: #fff; border-radius: 50%; animation: spin .7s linear infinite; margin-right: 4px; }
@keyframes spin { to { transform: rotate(360deg); } }

.mono { font-family: 'JetBrains Mono', 'Cascadia Code', Consolas, monospace; }
.subtle { color: var(--text-3); }
</style>
