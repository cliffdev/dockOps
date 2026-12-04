<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { api } from '@/api/client'
import { confirmHeaders } from '@/api/confirm'
import { pushToast } from '@/api/toast'
import { useAuthStore } from '@/stores/auth'
import Icon from '@/components/Icon.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'

const auth = useAuthStore()
const tab = ref<'users' | 'roles' | 'registries' | 'notifications'>('users')
const loading = ref(true)

// ─── users ─────────────────────────────────────────────────
interface UserRow { id: number; name: string; email: string; role_id?: number; role?: string; enabled: boolean; created_at?: string }
const users = ref<UserRow[]>([])
const usersError = ref('')
const userForm = ref({ name: '', email: '', password: '', role_id: 0 })
const editingUser = ref<UserRow | null>(null)
const showUserForm = ref(false)
const showDeleteUser = ref<number | null>(null)

// ─── roles ─────────────────────────────────────────────────
interface RoleRow { id: number; name: string; code: string; is_builtin: boolean; descr: string; color: string; perm_keys: string[] }
const roles = ref<RoleRow[]>([])
const editingRole = ref<RoleRow | null>(null)
const roleFormKeys = ref<string[]>([])
const showRoleForm = ref(false)
const showRoleEdit = ref<RoleRow | null>(null) // full create/edit (not just perms)
const showCreateRole = ref(false)
const roleEditForm = ref({ name: '', code: '', descr: '', color: '' })
const showDeleteRole = ref<number | null>(null)

// ─── registries ────────────────────────────────────────────
interface RegistryRow { id: number; url: string; name: string; account: string; enabled: boolean }
const registries = ref<RegistryRow[]>([])
const registryForm = ref({ url: '', name: '', account: '', token: '' })
const showDeleteRegistry = ref<number | null>(null)
const testingRegistry = ref<number | null>(null)
const testResult = ref<Record<number, { online: boolean; latency_ms: number; error?: string }>>({})

// ─── 告警与通知（阶段十七 P0-2）────────────────────────────
interface AlertRuleRow {
  id: number; name: string; type: string; op: string; threshold: number
  duration_minutes: number; severity: string; silence_minutes: number; enabled: boolean
  channel_ids: number[]
}
interface NotifyChannelRow {
  id: number; name: string; type: string; config: Record<string, string>; enabled: boolean
}
const alertRules = ref<AlertRuleRow[]>([])
const channels = ref<NotifyChannelRow[]>([])
const ruleForm = ref({ name: '', type: 'disk_watermark', op: '>=', threshold: 80, duration_minutes: 0, severity: 'warning', silence_minutes: 60, enabled: true, channel_ids: [] as number[] })
const channelForm = ref({ name: '', type: 'webhook', config: { url: '' } as Record<string, string>, secret: '', enabled: true })
const showRuleForm = ref(false)
const showChannelForm = ref(false)
const editingRule = ref<AlertRuleRow | null>(null)
const editingChannel = ref<NotifyChannelRow | null>(null)
const testingChannel = ref<number | null>(null)

const ruleTypes = [
  { v: 'node_offline', t: '节点离线（小时）' },
  { v: 'disk_watermark', t: '磁盘水位（%）' },
  { v: 'cpu_high', t: 'CPU 使用率（%）' },
  { v: 'mem_high', t: '内存使用率（%）' },
  { v: 'container_exit', t: '容器异常退出' },
]
const severities = ['info', 'warning', 'critical']

async function loadAlertRules() {
  try {
    const res = await api.get('/api/v1/alert-rules')
    alertRules.value = (res.data as AlertRuleRow[]) || []
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '告警规则加载失败')
  }
}
async function loadChannels() {
  try {
    const res = await api.get('/api/v1/notify-channels')
    channels.value = (res.data as NotifyChannelRow[]) || []
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '通知渠道加载失败')
  }
}
function openCreateRule() {
  editingRule.value = null
  ruleForm.value = { name: '', type: 'disk_watermark', op: '>=', threshold: 80, duration_minutes: 0, severity: 'warning', silence_minutes: 60, enabled: true, channel_ids: [] }
  showRuleForm.value = true
}
function openEditRule(r: AlertRuleRow) {
  editingRule.value = r
  ruleForm.value = { ...r, channel_ids: [...(r.channel_ids || [])] }
  showRuleForm.value = true
}
// 规则表格的渠道路由展示：空 = 全部启用渠道。
function channelNames(ids?: number[]): string {
  if (!ids || !ids.length) return '全部启用'
  const names = ids.map((id) => channels.value.find((c) => c.id === id)?.name).filter(Boolean) as string[]
  return names.length ? names.join('、') : '（渠道已删除）'
}
async function submitRule() {
  try {
    if (editingRule.value) {
      await api.put(`/api/v1/alert-rules/${editingRule.value.id}`, ruleForm.value)
      pushToast('success', '规则已更新')
    } else {
      await api.post('/api/v1/alert-rules', ruleForm.value)
      pushToast('success', '规则已创建')
    }
    showRuleForm.value = false
    await loadAlertRules()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '保存失败')
  }
}
async function deleteRule(r: AlertRuleRow) {
  try {
    await api.delete(`/api/v1/alert-rules/${r.id}`, await confirmHeaders())
    pushToast('success', '规则已删除')
    await loadAlertRules()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '删除失败')
  }
}
async function toggleRule(r: AlertRuleRow) {
  try {
    await api.put(`/api/v1/alert-rules/${r.id}`, { ...r, enabled: !r.enabled })
    await loadAlertRules()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '更新失败')
  }
}
function openCreateChannel() {
  editingChannel.value = null
  channelForm.value = { name: '', type: 'webhook', config: { url: '' }, secret: '', enabled: true }
  showChannelForm.value = true
}
function openEditChannel(c: NotifyChannelRow) {
  editingChannel.value = c
  channelForm.value = { name: c.name, type: c.type, config: { ...c.config }, secret: '', enabled: c.enabled }
  showChannelForm.value = true
}
async function submitChannel() {
  try {
    const body = { ...channelForm.value }
    if (editingChannel.value) {
      await api.put(`/api/v1/notify-channels/${editingChannel.value.id}`, body)
      pushToast('success', '渠道已更新（留空密钥则保留原凭证）')
    } else {
      await api.post('/api/v1/notify-channels', body)
      pushToast('success', '渠道已创建')
    }
    showChannelForm.value = false
    await loadChannels()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '保存失败')
  }
}
async function deleteChannel(c: NotifyChannelRow) {
  try {
    await api.delete(`/api/v1/notify-channels/${c.id}`, await confirmHeaders())
    pushToast('success', '渠道已删除')
    await loadChannels()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '删除失败')
  }
}
async function testChannel(c: NotifyChannelRow) {
  testingChannel.value = c.id
  try {
    await api.post(`/api/v1/notify-channels/${c.id}/test`)
    pushToast('success', '测试通知已发送')
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '测试发送失败')
  } finally {
    testingChannel.value = null
  }
}

// 权限点单一来源：后端 /api/v1/permissions（模块分组 + 中文标签）。
// 加载失败时回退到角色现有 perm_keys 的并集，保证矩阵仍可打开。
interface PermMeta { key: string; label: string }
interface PermGroup { module: string; title: string; perms: PermMeta[] }
const permGroups = ref<PermGroup[]>([])
const ALL_PERMS = computed<string[]>(() => {
  if (permGroups.value.length) return permGroups.value.flatMap((g) => g.perms.map((p) => p.key))
  return [...new Set(roles.value.flatMap((r) => r.perm_keys))].sort()
})

// 超级管理员保护：系统管理员角色权限矩阵不可改；系统管理员账号不可删/停用/降级。
const isAdminRole = (r: RoleRow) => r.code === 'admin'
const isAdminUser = (u: UserRow) => u.role === '系统管理员'
// 仅系统管理员自己可授予系统管理员角色（后端 403 兑底）。
const amAdmin = computed(() => auth.role === '系统管理员')
// 操作者非系统管理员时，角色下拉不提供系统管理员选项。
const assignableRoles = computed(() => amAdmin.value ? roles.value : roles.value.filter((r) => r.code !== 'admin'))

// 角色标签色取自角色配置（找不到时回落中性灰）
function roleColor(name?: string) {
  const r = roles.value.find((x) => x.name === (name || ''))
  return r?.color || '#8c8c8c'
}

async function loadUsers() {
  usersError.value = ''
  try {
    const res = await api.get('/api/v1/users')
    users.value = res.data as UserRow[]
  } catch (e: any) {
    usersError.value = e.response?.data?.error || '用户列表加载失败'
  }
}
async function loadRoles() {
  try {
    const res = await api.get('/api/v1/roles')
    roles.value = res.data as RoleRow[]
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '角色列表加载失败')
  }
}
async function loadPerms() {
  try {
    const res = await api.get('/api/v1/permissions')
    permGroups.value = res.data as PermGroup[]
  } catch {
    /* 回退到角色 perm_keys 并集（ALL_PERMS computed 兑底） */
  }
}
async function loadRegistries() {
  try {
    const res = await api.get('/api/v1/registries')
    registries.value = res.data as RegistryRow[]
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '仓库列表加载失败')
  }
}

function openCreateUser() {
  editingUser.value = null
  userForm.value = { name: '', email: '', password: '', role_id: 0 }
  showUserForm.value = true
}
function openEditUser(u: UserRow) {
  editingUser.value = u
  userForm.value = { name: u.name, email: u.email, password: '', role_id: u.role_id ?? 0 }
  showUserForm.value = true
}
function closeUserForm() { showUserForm.value = false }

async function submitUser() {
  try {
    if (editingUser.value) {
      await api.put(`/api/v1/users/${editingUser.value.id}`,
        { name: userForm.value.name, email: userForm.value.email, enabled: editingUser.value.enabled, role_id: userForm.value.role_id })
      pushToast('success', `用户 ${userForm.value.email} 已更新`)
    } else {
      if (userForm.value.password.length < 8 || !/[A-Z]/.test(userForm.value.password) || !/[a-z]/.test(userForm.value.password)) {
        pushToast('error', '密码须 ≥8 位且含大小写字母'); return
      }
      const res = await api.post('/api/v1/users', {
        name: userForm.value.name, email: userForm.value.email, password: userForm.value.password,
        role_id: userForm.value.role_id,
      })
      pushToast('success', `用户 ${res.data.email} 已创建`)
    }
    closeUserForm()
    await loadUsers()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '保存失败')
  }
}

async function toggleUserEnabled(u: UserRow) {
  try {
    await api.put(`/api/v1/users/${u.id}`, { name: u.name, email: u.email, enabled: !u.enabled })
    pushToast('success', `用户 ${u.email} 已${u.enabled ? '停用' : '启用'}`)
    await loadUsers()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '操作失败')
  }
}
async function removeUser() {
  if (showDeleteUser.value === null) return
  try {
    await api.delete(`/api/v1/users/${showDeleteUser.value}`, await confirmHeaders())
    pushToast('success', '用户已删除（审计留痕）')
    showDeleteUser.value = null
    await loadUsers()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '删除失败')
  }
}

// 重置密码：留空则由后端生成随机密码；新密码仅在结果态展示一次（含复制）。
const showResetPw = ref<UserRow | null>(null)
const resetPwInput = ref('')
const resetPwResult = ref('')
const resetting = ref(false)
function openResetPw(u: UserRow) { showResetPw.value = u; resetPwInput.value = ''; resetPwResult.value = '' }
function closeResetPw() { showResetPw.value = null; resetPwInput.value = ''; resetPwResult.value = '' }
async function submitResetPw() {
  if (!showResetPw.value || resetting.value) return
  const manual = resetPwInput.value
  if (manual && (manual.length < 8 || !/[A-Z]/.test(manual) || !/[a-z]/.test(manual))) {
    pushToast('error', '密码须 ≥8 位且含大小写字母'); return
  }
  resetting.value = true
  try {
    // 敏感操作：先签发一次性确认令牌（后端 403/4032 校验）。
    const res = await api.post(`/api/v1/users/${showResetPw.value.id}/password`,
      manual ? { password: manual } : {}, await confirmHeaders())
    resetPwResult.value = res.data?.password || ''
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '重置失败')
  } finally {
    resetting.value = false
  }
}
async function copyResetPw() {
  try {
    await navigator.clipboard.writeText(resetPwResult.value)
    pushToast('success', '已复制到剪贴板')
  } catch {
    pushToast('error', '复制失败，请手动选择复制')
  }
}

// roles
function openEditRole(r: RoleRow) {
  if (isAdminRole(r)) {
    pushToast('error', '系统管理员默认拥有全部权限，不可修改')
    return
  }
  editingRole.value = r
  roleFormKeys.value = [...r.perm_keys]
  showRoleForm.value = true
}
async function saveRole() {
  if (!editingRole.value) return
  // sensitive permission change: confirmation token required (backend checks)
  try {
    await api.put(`/api/v1/roles/${editingRole.value.id}/perms`,
      { perm_keys: roleFormKeys.value }, await confirmHeaders())
    pushToast('success', `角色「${editingRole.value.name}」权限已保存（实时生效）`)
    showRoleForm.value = false
    await loadRoles()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '保存失败')
  }
}

function openCreateRole() {
  showRoleEdit.value = null
  roleEditForm.value = { name: '', code: '', descr: '', color: '' }
  showCreateRole.value = true
}
function openEditRoleInfo(r: RoleRow) {
  roleEditForm.value = { name: r.name, code: r.code, descr: r.descr, color: r.color }
  showRoleEdit.value = r
  showCreateRole.value = false
}
function closeRoleEdit() {
  showRoleEdit.value = null
  showCreateRole.value = false
}

async function submitRole() {
  if (showCreateRole.value) {
    // create mode: code is required and immutable afterwards
    const code = roleEditForm.value.code.trim().toLowerCase()
    if (!/^[a-zA-Z][a-zA-Z0-9_-]{1,31}$/.test(code)) {
      pushToast('error', '角色代码须为 2-32 位，字母开头，仅含字母/数字/下划线/连字符'); return
    }
    if (!roleEditForm.value.name.trim()) {
      pushToast('error', '角色名称必填'); return
    }
    try {
      await api.post('/api/v1/roles', {
        name: roleEditForm.value.name.trim(), code,
        descr: roleEditForm.value.descr, color: roleEditForm.value.color,
      })
      pushToast('success', `角色「${roleEditForm.value.name.trim()}」已创建（代码 ${code}）`)
      showCreateRole.value = false
      await loadRoles()
    } catch (e: any) {
      pushToast('error', e.response?.data?.error || '创建失败')
    }
    return
  }
  if (!showRoleEdit.value) return
  const r = showRoleEdit.value
  try {
    // code is immutable (builtin roles' codes are locked server-side)
    await api.put(`/api/v1/roles/${r.id}`, {
      name: roleEditForm.value.name.trim() || r.name,
      descr: roleEditForm.value.descr, color: roleEditForm.value.color,
    })
    pushToast('success', `角色「${r.name}」已更新（代码 ${r.code} 保持不变）`)
    showRoleEdit.value = null
    await loadRoles()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '保存失败')
  }
}
async function removeRole() {
  if (showDeleteRole.value === null) return
  try {
    await api.delete(`/api/v1/roles/${showDeleteRole.value}`, await confirmHeaders())
    pushToast('success', '角色已删除（权限映射级联清除）')
    showDeleteRole.value = null
    await loadRoles()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '删除失败')
  }
}

// registries
async function submitRegistry() {
  if (!registryForm.value.url || !registryForm.value.name) {
    pushToast('error', '仓库 URL 与名称必填'); return
  }
  try {
    await api.post('/api/v1/registries', registryForm.value)
    pushToast('success', `仓库 ${registryForm.value.name} 已接入（Token 已加密落库）`)
    registryForm.value = { url: '', name: '', account: '', token: '' }
    await loadRegistries()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '接入失败')
  }
}
async function testRegistry(r: RegistryRow) {
  testingRegistry.value = r.id
  try {
    const res = await api.post(`/api/v1/registries/${r.id}/test`)
    testResult.value[r.id] = res.data
    if (res.data.online) pushToast('success', `仓库 ${r.name} 连通正常（${res.data.latency_ms}ms）`)
    else pushToast('error', res.data.error || `仓库 ${r.name} 连通失败`)
  } catch (e: any) {
    testResult.value[r.id] = { online: false, latency_ms: 0, error: e.response?.data?.error || '探测失败' }
    pushToast('error', `仓库 ${r.name} 探测失败`)
  } finally {
    testingRegistry.value = null
  }
}
// 启用/停用：PUT 只切换 enabled，凭证与地址沿用已存值（token 留空即保留）。
async function toggleRegistry(r: RegistryRow) {
  try {
    await api.put(`/api/v1/registries/${r.id}`, {
      url: r.url, name: r.name, account: r.account, enabled: !r.enabled,
    })
    pushToast('success', `仓库 ${r.name} 已${r.enabled ? '停用' : '启用'}`)
    await loadRegistries()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '状态更新失败')
  }
}

async function removeRegistry() {  if (showDeleteRegistry.value === null) return
  try {
    await api.delete(`/api/v1/registries/${showDeleteRegistry.value}`, await confirmHeaders())
    pushToast('success', '仓库已删除')
    showDeleteRegistry.value = null
    await loadRegistries()
  } catch (e: any) {
    pushToast('error', e.response?.data?.error || '删除失败')
  }
}

onMounted(async () => {
  await Promise.all([loadUsers(), loadRoles(), loadRegistries(), loadPerms(), loadAlertRules(), loadChannels()])
  loading.value = false
})
</script>

<template>
  <div>
    <div class="page-head">
      <div>
        <div class="page-title">系统设置</div>
        <div class="page-sub">用户与账号、角色权限矩阵、镜像仓库凭证管理。</div>
      </div>
    </div>

    <div class="seg settings-seg">
      <span class="si" :class="{ on: tab === 'users' }" @click="tab = 'users'">用户管理<span class="t-badge">{{ users.length }}</span></span>
      <span class="si" :class="{ on: tab === 'roles' }" @click="tab = 'roles'">角色权限<span class="t-badge">{{ roles.length }}</span></span>
      <span class="si" :class="{ on: tab === 'registries' }" @click="tab = 'registries'">镜像仓库<span class="t-badge">{{ registries.length }}</span></span>
      <span v-if="auth.can('notifications:manage')" class="si" :class="{ on: tab === 'notifications' }" @click="tab = 'notifications'">告警与通知<span class="t-badge">{{ alertRules.length }}</span></span>
    </div>

    <!-- users tab -->
    <div v-if="tab === 'users' && !loading">
      <div class="filter-bar card">
        <button class="btn btn-primary" @click="openCreateUser"><Icon name="user-plus" :size="14" /> 新增用户</button>
        <div class="filter-spacer"></div>
        <button class="btn btn-default" @click="loadUsers"><Icon name="refresh" :size="14" /> 刷新</button>
      </div>
      <div v-if="usersError" class="alert-banner" style="background:var(--error-bg)"><Icon name="alert-circle" :size="14" /> {{ usersError }}</div>
      <div class="card" style="padding:0">
        <div class="tbl-toolbar">
          <div class="flex"><span class="subtle">平台用户</span><span class="tb-count">{{ users.length }} 个账号</span></div>
        </div>
        <table class="tbl">
          <thead><tr><th>用户</th><th>角色</th><th>启用状态</th><th>创建时间</th><th style="width:130px">操作</th></tr></thead>
          <tbody>
            <tr v-for="u in users" :key="u.id">
              <td>
                <div class="flex" style="gap:10px">
                  <span class="avatar" style="width:30px;height:30px;font-size:12px">{{ (u.name || '?')[0] }}</span>
                  <div>
                    <div style="font-weight:600">{{ u.name }}</div>
                    <div class="cell-sub mono">{{ u.email }}</div>
                  </div>
                </div>
              </td>
              <td><span class="tag" :style="{ background: roleColor(u.role) + '18', color: roleColor(u.role) }">{{ u.role || '只读访客' }}</span></td>
              <td>
                <div class="switch-row">
                  <span class="switch sm" :class="{ on: u.enabled, locked: isAdminUser(u) }"
                        :title="isAdminUser(u) ? '系统管理员账号不可停用' : ''"
                        @click="!isAdminUser(u) && toggleUserEnabled(u)"><span class="knob"></span></span>
                  <span class="subtle" style="font-size:12px">{{ u.enabled ? '已启用' : '已停用' }}</span>
                </div>
              </td>
              <td class="subtle mono" style="font-size:12px">{{ u.created_at ? new Date(u.created_at).toLocaleString('zh-CN', { hour12: false }) : '—' }}</td>
              <td class="ops">
                <button class="op" @click="openEditUser(u)">编辑</button>
                <button class="op" @click="openResetPw(u)">重置密码</button>
                <button v-if="!isAdminUser(u)" class="op dg" @click="showDeleteUser = u.id">删除</button>
                <span v-else class="op-shield" title="超级管理员不可删除"><Icon name="shield" :size="13" /></span>
              </td>
            </tr>
            <tr v-if="!users.length"><td colspan="5" class="empty"><Icon name="user" :size="34" class="e-ic" /><div class="e-t">暂无用户</div></td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- roles tab -->
    <div v-if="tab === 'roles' && !loading">
      <div class="filter-bar card">
        <button class="btn btn-primary" @click="openCreateRole"><Icon name="user-plus" :size="14" /> 新增角色</button>
        <div class="filter-spacer"></div>
        <button class="btn btn-default" @click="loadRoles"><Icon name="refresh" :size="14" /> 刷新</button>
      </div>
      <div class="card" style="padding:0">
        <table class="tbl">
          <thead><tr><th>角色名称</th><th>角色代码</th><th>类型</th><th>说明</th><th>权限点</th><th>操作</th></tr></thead>
          <tbody>
            <tr v-for="r in roles" :key="r.id">
              <td><div class="cell-main"><span class="role-dot" :style="{ background: r.color }"></span>{{ r.name }}</div></td>
              <td class="mono">{{ r.code }}</td>
              <td><span v-if="r.is_builtin" class="tag tag-purple">内置</span><span v-else class="tag tag-gray">自定义</span></td>
              <td class="subtle">{{ r.descr }}</td>
              <td class="subtle">{{ r.perm_keys.length }} 项</td>
              <td class="ops">
                <button class="op" @click="openEditRoleInfo(r)">编辑</button>
                <button class="op" :disabled="isAdminRole(r)"
                        :title="isAdminRole(r) ? '系统管理员默认拥有全部权限，不可修改' : '编辑权限矩阵'"
                        @click="openEditRole(r)">权限</button>
                <button v-if="!r.is_builtin" class="op danger" @click="showDeleteRole = r.id">删除</button>
              </td>
            </tr>
            <tr v-if="!roles.length"><td colspan="6" class="empty"><Icon name="shield" :size="34" class="e-ic" /><div class="e-t">暂无角色</div></td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- registries tab -->
    <div v-if="tab === 'registries' && !loading">
      <div class="card" style="padding:16px 18px;margin-bottom:16px">
        <div class="form-title"><Icon name="database" :size="15" /> 接入新仓库</div>
        <div class="form-grid">
          <div class="form-item"><label>仓库 URL *</label><input v-model="registryForm.url" class="input" placeholder="https://registry.example.com" /></div>
          <div class="form-item"><label>名称 *</label><input v-model="registryForm.name" class="input" placeholder="公司私有仓库" /></div>
          <div class="form-item"><label>账号</label><input v-model="registryForm.account" class="input" placeholder="robot\$dockops" /></div>
          <div class="form-item"><label>访问 Token</label><input v-model="registryForm.token" type="password" class="input" placeholder="AES-256-GCM 加密落库" /></div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-primary" @click="submitRegistry"><Icon name="plus" :size="14" /> 接入仓库</button>
        </div>
      </div>
      <div class="repo-list">
        <div v-for="r in registries" :key="r.id" class="card repo-card" :class="{ off: !r.enabled }">
          <span class="repo-ic"><Icon name="globe" :size="17" /></span>
          <div class="grow" style="min-width:200px">
            <div class="mono" style="font-size:13px;font-weight:600">{{ r.url }}</div>
            <div class="subtle" style="font-size:12px;margin-top:3px">{{ r.name }} · 账号 {{ r.account || '—' }}</div>
          </div>
          <div class="switch-row">
            <span class="switch sm" :class="{ on: r.enabled }" @click="toggleRegistry(r)"><span class="knob"></span></span>
            <span class="subtle" style="font-size:12px">{{ r.enabled ? '已启用' : '已停用' }}</span>
          </div>
          <div class="flex gap4">
            <span class="icon-btn" title="测试连通" @click="testRegistry(r)">
              <span v-if="testingRegistry === r.id" class="subtle" style="font-size:11px">…</span>
              <Icon v-else name="refresh" :size="15" />
            </span>
            <span v-if="testResult[r.id]" class="tag" :class="testResult[r.id].online ? 'tag-success' : 'tag-error'">
              {{ testResult[r.id].online ? `${testResult[r.id].latency_ms}ms` : '失败' }}
            </span>
            <span class="icon-btn danger" title="删除" @click="showDeleteRegistry = r.id"><Icon name="trash" :size="15" /></span>
          </div>
        </div>
        <div v-if="!registries.length" class="empty"><Icon name="globe" :size="34" class="e-ic" /><div class="e-t">暂无仓库</div><div class="e-d">接入镜像仓库后可配置拉取/推送的默认凭证</div></div>
      </div>
    </div>

    <!-- 告警与通知（阶段十七 P0-2） -->
    <div v-if="tab === 'notifications' && !loading">
      <div class="card" style="padding:16px 18px;margin-bottom:16px">
        <div class="form-title">
          <Icon name="alert-triangle" :size="15" /> 告警规则
          <button class="btn btn-primary btn-sm" style="margin-left:auto" @click="openCreateRule"><Icon name="plus" :size="13" /> 新增规则</button>
        </div>
        <div v-if="showRuleForm" class="inline-form">
          <div class="form-grid">
            <div class="form-item"><label>规则名 *</label><input v-model="ruleForm.name" class="input mono" placeholder="cpu_high_90" /></div>
            <div class="form-item"><label>类型 *</label>
              <select v-model="ruleForm.type" class="input">
                <option v-for="t in ruleTypes" :key="t.v" :value="t.v">{{ t.t }}</option>
              </select>
            </div>
            <div class="form-item"><label>比较符</label>
              <select v-model="ruleForm.op" class="input">
                <option value=">=">≥ 大于等于</option>
                <option value="<=">≤ 小于等于</option>
              </select>
            </div>
            <div class="form-item"><label>阈值</label><input v-model.number="ruleForm.threshold" type="number" class="input" /></div>
            <div class="form-item"><label>持续（分钟）</label><input v-model.number="ruleForm.duration_minutes" type="number" min="0" class="input" /></div>
            <div class="form-item"><label>静默（分钟）</label><input v-model.number="ruleForm.silence_minutes" type="number" min="0" class="input" /></div>
            <div class="form-item"><label>级别</label>
              <select v-model="ruleForm.severity" class="input">
                <option v-for="sv in severities" :key="sv" :value="sv">{{ sv }}</option>
              </select>
            </div>
            <div class="form-item" style="grid-column: span 2">
              <label>通知渠道（不选 = 全部启用渠道）</label>
              <div class="flex gap8" style="flex-wrap:wrap;padding:4px 0">
                <label v-for="c in channels" :key="c.id" class="flex" style="gap:5px;font-size:12.5px;cursor:pointer">
                  <input v-model="ruleForm.channel_ids" type="checkbox" :value="c.id" />
                  <span>{{ c.name }}<span v-if="!c.enabled" class="subtle">（停用）</span></span>
                </label>
                <span v-if="!channels.length" class="subtle" style="font-size:12.5px">暂无渠道：仅站内通知</span>
              </div>
            </div>
            <div class="form-item"><label>启用</label>
              <select v-model="ruleForm.enabled" class="input">
                <option :value="true">启用</option>
                <option :value="false">停用</option>
              </select>
            </div>
          </div>
          <div class="dlg-foot">
            <button class="btn btn-default" @click="showRuleForm = false">取消</button>
            <button class="btn btn-primary" @click="submitRule">保存规则</button>
          </div>
        </div>
        <table class="tbl">
          <thead><tr><th>规则名</th><th>类型</th><th>条件</th><th>持续</th><th>静默</th><th>级别</th><th>通知渠道</th><th>启用</th><th style="width:130px">操作</th></tr></thead>
          <tbody>
            <tr v-for="r in alertRules" :key="r.id">
              <td class="mono">{{ r.name }}</td>
              <td>{{ ruleTypes.find(t => t.v === r.type)?.t || r.type }}</td>
              <td class="mono">{{ r.op }} {{ r.threshold }}</td>
              <td>{{ r.duration_minutes ? r.duration_minutes + ' 分钟' : '立即' }}</td>
              <td>{{ r.silence_minutes }} 分钟</td>
              <td><span class="tag" :class="r.severity === 'critical' ? 'tag-error' : r.severity === 'warning' ? 'tag-warning' : 'tag-gray'">{{ r.severity }}</span></td>
              <td class="cell-sub" style="font-size:12px">{{ channelNames(r.channel_ids) }}</td>
              <td>
                <div class="switch-row">
                  <span class="switch sm" :class="{ on: r.enabled }" @click="toggleRule(r)"><span class="knob"></span></span>
                  <span class="subtle" style="font-size:12px">{{ r.enabled ? '启用' : '停用' }}</span>
                </div>
              </td>
              <td>
                <div class="flex gap4">
                  <span class="icon-btn" title="编辑" @click="openEditRule(r)"><Icon name="edit" :size="15" /></span>
                  <span class="icon-btn danger" title="删除" @click="deleteRule(r)"><Icon name="trash" :size="15" /></span>
                </div>
              </td>
            </tr>
            <tr v-if="!alertRules.length"><td colspan="9" class="empty-cell">暂无规则（出厂两条内置规则见种子数据）</td></tr>
          </tbody>
        </table>
      </div>

      <div class="card" style="padding:16px 18px;margin-bottom:16px">
        <div class="form-title">
          <Icon name="bell" :size="15" /> 通知渠道（邮件 / Webhook）
          <button class="btn btn-primary btn-sm" style="margin-left:auto" @click="openCreateChannel"><Icon name="plus" :size="13" /> 新增渠道</button>
        </div>
        <div v-if="showChannelForm" class="inline-form">
          <div class="form-grid">
            <div class="form-item"><label>渠道名 *</label><input v-model="channelForm.name" class="input" placeholder="ops-webhook" /></div>
            <div class="form-item"><label>类型 *</label>
              <select v-model="channelForm.type" class="input" @change="channelForm.config = channelForm.type === 'webhook' ? { url: '' } : { host: '', port: '587', from: '', to: '', username: '' }">
                <option value="webhook">Webhook（钉钉/企微/飞书/自建）</option>
                <option value="email">邮件（SMTP）</option>
              </select>
            </div>
            <template v-if="channelForm.type === 'webhook'">
              <div class="form-item" style="grid-column: span 2"><label>Webhook URL *</label><input v-model="channelForm.config.url" class="input mono" placeholder="https://oapi.dingtalk.com/robot/send?access_token=..." /></div>
            </template>
            <template v-else>
              <div class="form-item"><label>SMTP 主机 *</label><input v-model="channelForm.config.host" class="input" placeholder="smtp.example.com" /></div>
              <div class="form-item"><label>端口 *</label><input v-model="channelForm.config.port" class="input" placeholder="587" /></div>
              <div class="form-item"><label>发件人 *</label><input v-model="channelForm.config.from" class="input" placeholder="dockops@example.com" /></div>
              <div class="form-item"><label>收件人（逗号分隔）*</label><input v-model="channelForm.config.to" class="input" placeholder="ops@example.com, sre@example.com" /></div>
              <div class="form-item"><label>SMTP 用户名</label><input v-model="channelForm.config.username" class="input" placeholder="可选" /></div>
            </template>
            <div class="form-item"><label>凭证（密码 / Bearer Token）</label><input v-model="channelForm.secret" type="password" class="input" placeholder="AES-256-GCM 加密落库；编辑留空则保留原凭证" /></div>
            <div class="form-item"><label>启用</label>
              <select v-model="channelForm.enabled" class="input">
                <option :value="true">启用</option>
                <option :value="false">停用</option>
              </select>
            </div>
          </div>
          <div class="dlg-foot">
            <button class="btn btn-default" @click="showChannelForm = false">取消</button>
            <button class="btn btn-primary" @click="submitChannel">保存渠道</button>
          </div>
        </div>
        <table class="tbl">
          <thead><tr><th>渠道名</th><th>类型</th><th>配置</th><th>启用</th><th style="width:170px">操作</th></tr></thead>
          <tbody>
            <tr v-for="c in channels" :key="c.id">
              <td class="mono">{{ c.name }}</td>
              <td><span class="tag" :class="c.type === 'email' ? 'tag-gray' : 'tag-primary'">{{ c.type }}</span></td>
              <td class="mono cell-sub" style="font-size:12px">{{ c.type === 'webhook' ? c.config.url : `${c.config.host}:${c.config.port} → ${c.config.to}` }}</td>
              <td>
                <div class="switch-row">
                  <span class="switch sm" :class="{ on: c.enabled }" @click="openEditChannel(c)"><span class="knob"></span></span>
                  <span class="subtle" style="font-size:12px">{{ c.enabled ? '启用' : '停用' }}</span>
                </div>
              </td>
              <td>
                <div class="flex gap4">
                  <button class="btn btn-default btn-sm" :disabled="testingChannel === c.id" @click="testChannel(c)">
                    {{ testingChannel === c.id ? '发送中…' : '测试' }}
                  </button>
                  <span class="icon-btn" title="编辑" @click="openEditChannel(c)"><Icon name="edit" :size="15" /></span>
                  <span class="icon-btn danger" title="删除" @click="deleteChannel(c)"><Icon name="trash" :size="15" /></span>
                </div>
              </td>
            </tr>
            <tr v-if="!channels.length"><td colspan="5" class="empty-cell">暂无渠道：规则命中时仅站内通知</td></tr>
          </tbody>
        </table>
        <div class="f-help mt8">规则命中后除站内通知外分发到规则所选渠道（未选 = 全部启用渠道，停用/已删除渠道跳过）；webhook 载荷含 type/node/title/body/severity/occurred_at。</div>
      </div>
    </div>

    <div v-if="loading" class="loading">加载中…</div>

    <!-- user form -->
    <div v-if="showUserForm" class="overlay" @click.self="closeUserForm">
      <div class="dialog card" style="width:460px">
        <div class="dlg-head"><h3>{{ editingUser ? '编辑用户' : '新增用户' }}</h3><button class="close" @click="closeUserForm">&times;</button></div>
        <div class="dlg-body">
          <div class="form-item"><label>姓名 *</label><input v-model="userForm.name" class="input" /></div>
          <div class="form-item"><label>登录邮箱 *</label><input v-model="userForm.email" class="input" placeholder="user@dockops.local" /></div>
          <div class="form-item"><label>角色</label>
            <select v-model.number="userForm.role_id" class="input" :disabled="!!editingUser && isAdminUser(editingUser)">
              <option :value="0">只读访客（默认）</option>
              <option v-for="r in assignableRoles" :key="r.id" :value="r.id">{{ r.name }}</option>
            </select>
            <div v-if="editingUser && isAdminUser(editingUser)" class="f-help">系统管理员账号不可降级或停用</div>
            <div v-else-if="!amAdmin" class="f-help">仅系统管理员可授予系统管理员角色</div>
          </div>
          <div v-if="!editingUser" class="form-item"><label>初始密码 *</label><input v-model="userForm.password" type="password" class="input" /><div class="f-help">≥8 位且含大小写字母</div></div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="closeUserForm">取消</button>
          <button class="btn btn-primary" @click="submitUser">保存</button>
        </div>
      </div>
    </div>

    <!-- role permission editor -->
    <div v-if="showRoleForm && editingRole" class="overlay" @click.self="showRoleForm = false">
      <div class="dialog card" style="width:680px;max-height:86vh">
        <div class="dlg-head"><h3>编辑权限 · {{ editingRole.name }}</h3><button class="close" @click="showRoleForm = false">&times;</button></div>
        <div class="dlg-body">
          <p class="f-help">勾选权限点；保存需二次确认（X-Confirm-Token），保存后实时生效。</p>
          <template v-if="permGroups.length">
            <div v-for="g in permGroups" :key="g.module" class="perm-group">
              <div class="perm-group-title">{{ g.title }}<span class="pg-count">{{ g.perms.filter((p) => roleFormKeys.includes(p.key)).length }}/{{ g.perms.length }}</span></div>
              <div class="perm-grid">
                <label v-for="p in g.perms" :key="p.key" class="perm-item" :class="{ on: roleFormKeys.includes(p.key) }">
                  <input type="checkbox" :value="p.key" v-model="roleFormKeys" />
                  <span class="perm-txt">{{ p.label }}<em>{{ p.key }}</em></span>
                </label>
              </div>
            </div>
          </template>
          <div v-else class="perm-grid">
            <label v-for="p in ALL_PERMS" :key="p" class="perm-item">
              <input type="checkbox" :value="p" v-model="roleFormKeys" />
              <span>{{ p }}</span>
            </label>
          </div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="showRoleForm = false">取消</button>
          <button class="btn btn-primary" @click="saveRole"><Icon name="save" :size="14" /> 保存并实时生效</button>
        </div>
      </div>
    </div>

    <!-- role create/edit dialog (code is immutable after create; builtin locked) -->
    <div v-if="showCreateRole || showRoleEdit" class="overlay" @click.self="closeRoleEdit">
      <div class="dialog card" style="width:460px">
        <div class="dlg-head"><h3>{{ showCreateRole ? '新增角色' : '编辑角色' }}</h3><button class="close" @click="closeRoleEdit">&times;</button></div>
        <div class="dlg-body">
          <div class="form-item"><label>角色名称 *</label><input v-model="roleEditForm.name" class="input" placeholder="如：测试工程师" /></div>
          <div class="form-item">
            <label>角色代码 {{ showRoleEdit ? '（不可修改）' : '*' }}</label>
            <!-- 原实现用 :value + @update:model-value 做受控输入，但该事件名在原生 input
                 上不会派发，表单数据始终为空串：输入内容丢失、重渲染即被写回空、提交必报
                 格式错。改回 v-model；小写归一在提交时统一处理（与后端 ValidateCode 一致）。 -->
            <input
              v-model="roleEditForm.code"
              :readonly="!showCreateRole"
              class="input" :class="{ inputLocked: !!showRoleEdit }"
              :placeholder="showRoleEdit ? '内置与自定义角色的代码均不可修改' : '字母开头，2-32 位字母/数字/下划线'"
            />
            <div class="f-help">{{ showCreateRole ? '创建后代码不可更改' : '角色代码唯一，创建后锁定' }}</div>
          </div>
          <div class="form-item"><label>角色说明</label><input v-model="roleEditForm.descr" class="input" placeholder="角色用途说明" /></div>
          <div class="form-item"><label>标签色</label><input v-model="roleEditForm.color" class="input" placeholder="#722ed1" /></div>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="closeRoleEdit">取消</button>
          <button class="btn btn-primary" @click="submitRole">保存</button>
        </div>
      </div>
    </div>

    <!-- reset password dialog (admin action; new password shown once) -->
    <div v-if="showResetPw" class="overlay" @click.self="closeResetPw">
      <div class="dialog card" style="width:460px">
        <div class="dlg-head"><h3>重置密码 · {{ showResetPw.name }}</h3><button class="close" @click="closeResetPw">&times;</button></div>
        <div class="dlg-body" v-if="!resetPwResult">
          <p class="f-help">为账号设置新密码；留空则由系统生成 12 位随机密码。重置后原密码立即失效，该用户需重新登录。</p>
          <div class="form-item">
            <label>新密码（留空随机生成）</label>
            <input v-model="resetPwInput" type="text" class="input mono" autocomplete="off" placeholder="≥8 位且含大小写字母" />
          </div>
        </div>
        <div class="dlg-body" v-else>
          <p class="f-help">新密码已生效，仅显示一次，请立即复制并告知用户：</p>
          <div class="pw-result mono">{{ resetPwResult }}</div>
          <button class="btn btn-default" style="margin-top:10px" @click="copyResetPw"><Icon name="copy" :size="14" /> 复制密码</button>
        </div>
        <div class="dlg-foot">
          <button class="btn btn-default" @click="closeResetPw">{{ resetPwResult ? '关闭' : '取消' }}</button>
          <button v-if="!resetPwResult" class="btn btn-primary" :disabled="resetting" @click="submitResetPw">
            <Icon name="lock" :size="14" /> {{ resetting ? '重置中…' : '确认重置' }}
          </button>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :visible="showDeleteUser !== null"
      title="删除用户"
      message="删除后该账号将无法登录，操作将记入审计日志。"
      confirm-text="确认删除"
      danger
      @confirm="removeUser"
      @cancel="showDeleteUser = null"
    />
    <ConfirmDialog
      :visible="showDeleteRole !== null"
      title="删除角色"
      message="删除后该角色的权限映射将级联清除，使用中的用户将回落到默认角色。"
      confirm-text="确认删除"
      danger
      @confirm="removeRole"
      @cancel="showDeleteRole = null"
    />
    <ConfirmDialog
      :visible="showDeleteRegistry !== null"
      title="删除仓库"
      message="删除后该仓库凭证将被移除。"
      confirm-text="确认删除"
      danger
      @confirm="removeRegistry"
      @cancel="showDeleteRegistry = null"
    />
  </div>
</template>

<style scoped>
.page-head { margin-bottom: 16px; }
.page-title { font-size: 20px; font-weight: 700; }
.page-sub { font-size: 12.5px; color: var(--text-3); margin-top: 4px; }
.settings-seg { margin-bottom: 16px; }
.filter-bar { display: flex; gap: 12px; align-items: center; padding: 14px 18px; margin-bottom: 16px; }
.filter-spacer { flex: 1; }
.tbl-wrap { overflow-x: auto; }
.ops .op { margin-right: 8px; }
.empty { display: flex; flex-direction: column; align-items: center; padding: 40px 20px; color: var(--text-3); gap: 6px; }
.empty .e-t { font-size: 13.5px; color: var(--text-2); font-weight: 500; }
.empty .e-d { font-size: 12px; }
.loading { text-align: center; padding: 32px; color: var(--text-3); }

.subtle { color: var(--text-3); }
.cell-main { font-size: 13px; font-weight: 500; }
.cell-sub { font-size: 11px; margin-top: 2px; }
.role-dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; margin-right: 7px; }
.form-title { font-size: 14px; font-weight: 600; margin-bottom: 12px; }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.form-item { display: flex; flex-direction: column; gap: 6px; }
.form-item label { font-size: 12.5px; color: var(--text-2); font-weight: 500; }
.f-help { font-size: 11.5px; color: var(--text-3); }
.overlay { position: fixed; inset: 0; background: rgba(0,0,0,.45); display: flex; align-items: center; justify-content: center; z-index: 1500; }
.dialog { display: flex; flex-direction: column; max-height: 88vh; }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); flex-shrink: 0; }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.close { border: none; background: none; font-size: 20px; cursor: pointer; color: var(--text-3); }
.dlg-body { padding: 18px 22px; overflow-y: auto; flex: 1; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); }
.perm-grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; }
.inputLocked { background: var(--hover-bg); color: var(--text-2); cursor: not-allowed; }
.perm-group { margin-bottom: 6px; }
.perm-group-title { display: flex; align-items: center; gap: 8px; font-size: 13px; font-weight: 600; color: var(--text-1); padding: 10px 0 8px; border-bottom: 1px dashed var(--border); margin-bottom: 10px; }
.perm-group-title .pg-count { font-size: 11px; font-weight: 600; color: var(--primary); background: var(--info-bg); border-radius: 999px; padding: 1px 8px; }
.perm-item { display: flex; align-items: center; gap: 7px; font-size: 12.5px; color: var(--text-2); padding: 5px 8px; border: 1px solid var(--border); border-radius: 6px; cursor: pointer; transition: .12s; }
.perm-item:hover { background: var(--hover-bg); }
.perm-item.on { border-color: color-mix(in srgb, var(--primary) 45%, transparent); background: var(--info-bg); }
.perm-item .perm-txt { display: flex; flex-direction: column; line-height: 1.25; }
.perm-item .perm-txt em { font-style: normal; font-size: 10.5px; color: var(--text-3); }
.switch.sm.locked { opacity: .5; cursor: not-allowed; }
.op-shield { display: inline-flex; align-items: center; color: var(--text-3); padding: 0 6px; }
.pw-result { font-size: 15px; letter-spacing: 1px; background: var(--hover-bg); border: 1px dashed var(--border); border-radius: 8px; padding: 12px 14px; text-align: center; user-select: all; }
.settings-seg .t-badge { display: inline-flex; align-items: center; justify-content: center; min-width: 18px; height: 17px; padding: 0 5px; margin-left: 6px; border-radius: 9px; background: var(--hover-bg); color: var(--text-3); font-size: 11px; font-weight: 600; }
.settings-seg .si.on .t-badge { background: var(--info-bg); color: var(--primary); }
.switch.sm { width: 32px; height: 18px; border-radius: 9px; }
.switch.sm .knob { width: 14px; height: 14px; }
.switch.sm.on .knob { left: 16px; }
.repo-list { display: flex; flex-direction: column; gap: 12px; }
.repo-card { display: flex; align-items: center; gap: 14px; padding: 14px 18px; flex-wrap: wrap; }
.repo-card.off { opacity: .62; }
.repo-ic { width: 34px; height: 34px; border-radius: 9px; display: inline-flex; align-items: center; justify-content: center; background: var(--info-bg); color: var(--primary); flex-shrink: 0; }
.icon-btn.danger:hover { background: var(--error-bg); color: var(--error); }
</style>
