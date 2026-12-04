<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/api/client'
import { pushToast } from '@/api/toast'
import {
  fetchTwoFAStatus, beginTwoFAEnrollment, confirmTwoFAEnrollment, disableTwoFA,
} from '@/api/twofa'
import type { TwoFAEnrollment } from '@/api/twofa'

const emit = defineEmits<{ (e: 'close'): void }>()
const auth = useAuthStore()

const enabled = ref(false)
const loading = ref(true)
const busy = ref(false)
const error = ref('')
// Two-phase enrollment: the secret lives only in this component's memory
// until the user proves possession with a code.
const enrollment = ref<TwoFAEnrollment | null>(null)
const confirmCode = ref('')
const disableCode = ref('')

// ─── 修改密码（自助，只能改当前登录账号） ─────────────────────
const pwForm = ref({ old: '', next: '', confirm: '' })
const pwBusy = ref(false)
const pwError = ref('')
const pwOk = ref('')

async function changePassword() {
  if (pwBusy.value) return
  pwError.value = ''
  pwOk.value = ''
  const { old, next, confirm } = pwForm.value
  if (!old) {
    pwError.value = '请输入当前密码'
    return
  }
  if (next.length < 8 || !/[A-Z]/.test(next) || !/[a-z]/.test(next)) {
    pwError.value = '新密码须 ≥8 位且含大小写字母'
    return
  }
  if (next !== confirm) {
    pwError.value = '两次输入的新密码不一致'
    return
  }
  if (next === old) {
    pwError.value = '新密码不能与当前密码相同'
    return
  }
  pwBusy.value = true
  try {
    await api.post('/api/v1/auth/password', { old_password: old, new_password: next })
    pwForm.value = { old: '', next: '', confirm: '' }
    pwOk.value = '密码已修改，下次登录请使用新密码'
    pushToast('success', '密码已修改')
  } catch (e: any) {
    pwError.value = e.response?.data?.error || '修改失败，请稍后重试'
  } finally {
    pwBusy.value = false
  }
}

async function load() {
  loading.value = true
  try {
    enabled.value = await fetchTwoFAStatus()
  } catch {
    error.value = '安全状态加载失败'
  } finally {
    loading.value = false
  }
}

async function startEnroll() {
  busy.value = true
  error.value = ''
  try {
    enrollment.value = await beginTwoFAEnrollment(auth.username || 'user')
  } catch {
    error.value = '生成密钥失败，请重试'
  } finally {
    busy.value = false
  }
}

async function confirm() {
  if (!enrollment.value || confirmCode.value.length !== 6) {
    error.value = '请输入 6 位验证码'
    return
  }
  busy.value = true
  error.value = ''
  try {
    enabled.value = await confirmTwoFAEnrollment(enrollment.value.enrollment_id, confirmCode.value)
    enrollment.value = null
    confirmCode.value = ''
    pushToast('success', '双因素认证已开启')
  } catch {
    error.value = '验证码错误或已过期，请重新输入'
  } finally {
    busy.value = false
  }
}

async function disable() {
  if (disableCode.value.length !== 6) {
    error.value = '请输入当前 6 位验证码'
    return
  }
  busy.value = true
  error.value = ''
  try {
    enabled.value = await disableTwoFA(disableCode.value)
    disableCode.value = ''
    pushToast('success', '双因素认证已关闭')
  } catch {
    error.value = '验证码错误，请使用当前认证器的 6 位码'
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="overlay" @click.self="emit('close')">
    <div class="dialog card" style="width: 500px">
      <div class="dlg-head">
        <h3>个人设置</h3>
        <button class="icon-btn" @click="emit('close')">×</button>
      </div>
      <div class="dlg-body">
        <div class="profile">
          <span class="avatar big">{{ auth.username?.[0] || '?' }}</span>
          <div>
            <div class="p-name">{{ auth.username || '未登录' }}</div>
            <div class="p-role">{{ auth.role || '访客' }}</div>
          </div>
        </div>

        <div class="section">
          <div class="section-title">修改密码</div>
          <p class="hint">修改后当前会话保持登录，下次登录请使用新密码。</p>
          <div class="pw-form">
            <div class="form-item">
              <label>当前密码</label>
              <input v-model="pwForm.old" type="password" class="input" autocomplete="current-password" />
            </div>
            <div class="form-item">
              <label>新密码</label>
              <input v-model="pwForm.next" type="password" class="input" autocomplete="new-password" placeholder="≥8 位且含大小写字母" />
            </div>
            <div class="form-item">
              <label>确认新密码</label>
              <input v-model="pwForm.confirm" type="password" class="input" autocomplete="new-password" @keyup.enter="changePassword" />
            </div>
            <p v-if="pwError" class="err">{{ pwError }}</p>
            <p v-if="pwOk" class="ok">{{ pwOk }}</p>
            <button class="btn btn-primary" :disabled="pwBusy" @click="changePassword">
              {{ pwBusy ? '提交中…' : '修改密码' }}
            </button>
          </div>
        </div>

        <div class="section">
          <div class="section-title">双因素认证（TOTP）</div>
          <p class="hint">双因素认证为登录增加一次性验证码。开启后，每次登录在密码之外还需输入认证器 App 的 6 位码。</p>

          <div v-if="loading" class="state">正在读取安全状态…</div>

          <template v-else-if="!enabled && !enrollment">
            <div class="status-off">
              <span class="badge off">未开启</span>
              <span>当前账号仅使用密码登录</span>
            </div>
            <button class="btn btn-primary" :disabled="busy" @click="startEnroll">
              {{ busy ? '生成中…' : '开启双因素认证' }}
            </button>
          </template>

          <template v-else-if="!enabled && enrollment">
            <div class="enroll-steps">
              <div class="step"><b>1</b> 用认证器 App 扫描下方二维码，或手动输入密钥</div>
              <div class="secret-box">
                <div class="secret-label">密钥（仅显示一次，请妥善保存）</div>
                <code class="secret">{{ enrollment.secret }}</code>
                <div class="uri">{{ enrollment.otpauth_url }}</div>
              </div>
              <div class="step"><b>2</b> 输入 App 显示的 6 位验证码完成绑定</div>
              <input v-model="confirmCode" class="input" maxlength="6" placeholder="6 位验证码" @keyup.enter="confirm" />
              <button class="btn btn-primary" :disabled="busy" @click="confirm">{{ busy ? '绑定中…' : '确认绑定' }}</button>
              <button class="btn btn-default" @click="enrollment = null; confirmCode = ''">取消</button>
            </div>
          </template>

          <template v-else>
            <div class="status-on">
              <span class="badge on">已开启</span>
              <span>登录需要密码 + 认证器验证码</span>
            </div>
            <div class="disable-area">
              <div class="step">关闭前需输入当前认证器的 6 位码</div>
              <input v-model="disableCode" class="input" maxlength="6" placeholder="当前 6 位验证码" @keyup.enter="disable" />
              <button class="btn btn-danger" :disabled="busy" @click="disable">{{ busy ? '关闭中…' : '关闭双因素认证' }}</button>
            </div>
          </template>

          <p v-if="error" class="err">{{ error }}</p>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay { position: fixed; inset: 0; background: rgba(0,0,0,.45); display: flex; align-items: center; justify-content: center; z-index: 1500; }
.dialog { display: flex; flex-direction: column; max-height: 88vh; }
.dlg-head { display: flex; align-items: center; justify-content: space-between; padding: 18px 20px; border-bottom: 1px solid var(--border); }
.dlg-head h3 { font-size: 15px; font-weight: 600; }
.icon-btn { background: none; border: none; font-size: 20px; color: var(--text-3); cursor: pointer; }
.dlg-body { padding: 20px; display: flex; flex-direction: column; gap: 14px; overflow-y: auto; }
.profile { display: flex; align-items: center; gap: 12px; }
.avatar.big { width: 44px; height: 44px; font-size: 17px; }
.p-name { font-size: 14px; font-weight: 600; }
.p-role { font-size: 12px; color: var(--text-3); margin-top: 2px; }
.section { display: flex; flex-direction: column; gap: 10px; padding-top: 14px; border-top: 1px solid var(--border); }
.section-title { font-size: 13.5px; font-weight: 600; color: var(--text-1); }
.pw-form { display: flex; flex-direction: column; gap: 10px; }
.form-item { display: flex; flex-direction: column; gap: 6px; }
.form-item label { font-size: 12.5px; color: var(--text-2); font-weight: 500; }
.ok { color: var(--success); font-size: 12.5px; }
.hint { font-size: 12.5px; color: var(--text-2); line-height: 1.6; }
.state { font-size: 13px; color: var(--text-2); }
.status-off, .status-on { display: flex; align-items: center; gap: 10px; font-size: 13px; }
.badge { padding: 2px 9px; border-radius: 10px; font-size: 11px; font-weight: 600; }
.badge.off { background: var(--bg-2, #f0f0f0); color: var(--text-2); }
.badge.on { background: #e6f7ff; color: #1677ff; }
.enroll-steps, .disable-area { display: flex; flex-direction: column; gap: 10px; }
.step { font-size: 12.5px; color: var(--text-2); display: flex; align-items: center; gap: 8px; }
.step b { display: inline-flex; align-items: center; justify-content: center; width: 18px; height: 18px; border-radius: 50%; background: var(--primary); color: #fff; font-size: 11px; flex-shrink: 0; }
.secret-box { border: 1px solid var(--border); border-radius: 6px; padding: 12px; display: flex; flex-direction: column; gap: 6px; background: var(--bg-1, transparent); }
.secret-label { font-size: 11px; color: var(--text-3); }
.secret { font-family: var(--font-mono, monospace); font-size: 15px; font-weight: 600; letter-spacing: 1px; user-select: all; word-break: break-all; }
.uri { font-size: 10px; color: var(--text-3); word-break: break-all; }
.err { color: var(--error); font-size: 12.5px; }
.btn-danger { background: var(--error); color: #fff; border: none; border-radius: 6px; height: 34px; cursor: pointer; }
</style>
