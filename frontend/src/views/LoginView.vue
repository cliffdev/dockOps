<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import Icon from '@/components/Icon.vue'
import { APP_VERSION } from '@/version'

const version = APP_VERSION
const router = useRouter()
const auth = useAuthStore()
const email = ref('')
const password = ref('')
const error = ref('')
const need2FA = ref(false)
const challengeId = ref('')
const totpCode = ref('')
const loading = ref(false)

async function handleLogin() {
  error.value = ''
  loading.value = true
  try {
    const res = await auth.login(email.value, password.value)
    if (res.need_2fa) {
      need2FA.value = true
      challengeId.value = res.challenge_id
    } else {
      router.push('/')
    }
  } catch (e: any) {
    // 429 rate limit: distinct from wrong credentials — no account probing
    error.value = e.response?.status === 429
      ? '登录尝试过于频繁，请稍后再试'
      : '用户名或密码错误'
  } finally {
    loading.value = false
  }
}

async function handle2FA() {
  error.value = ''
  loading.value = true
  try {
    await auth.verify2FA(challengeId.value, totpCode.value)
    router.push('/')
  } catch {
    error.value = '验证码错误或已过期'
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="login-page">
    <div class="login-card card">
      <div class="logo">
        <div class="logo-mark"><Icon name="lock" :size="20" /></div>
        <h1>Dock<b>Ops</b></h1>
        <span class="ver">v{{ version }}</span>
      </div>
      <template v-if="!need2FA">
        <div class="form-item">
          <label>邮箱</label>
          <input v-model="email" class="input" placeholder="admin@dockops.local" @keyup.enter="handleLogin" />
        </div>
        <div class="form-item">
          <label>密码</label>
          <input v-model="password" type="password" class="input" placeholder="请输入密码" @keyup.enter="handleLogin" />
        </div>
        <p v-if="error" class="err-msg">{{ error }}</p>
        <button class="btn btn-primary login-btn" :disabled="loading" @click="handleLogin">
          {{ loading ? '登录中…' : '登 录' }}
        </button>
      </template>
      <template v-else>
        <div class="form-item">
          <label>两步验证码</label>
          <input v-model="totpCode" class="input" placeholder="6 位 TOTP 码" @keyup.enter="handle2FA" />
        </div>
        <p v-if="error" class="err-msg">{{ error }}</p>
        <button class="btn btn-primary login-btn" :disabled="loading" @click="handle2FA">
          {{ loading ? '验证中…' : '验 证' }}
        </button>
        <button class="btn btn-default back-btn" @click="need2FA = false">返回</button>
      </template>
    </div>
  </div>
</template>

<style scoped>
.login-page { height: 100vh; display: flex; align-items: center; justify-content: center; background: var(--layout-bg); }
.login-card { width: 380px; padding: 40px 32px; display: flex; flex-direction: column; gap: 18px; }
.logo { display: flex; align-items: center; gap: 12px; margin-bottom: 8px; }
.logo-mark { width: 36px; height: 36px; border-radius: 8px; background: linear-gradient(135deg, #1677ff, #13c2c2); color: #fff; display: flex; align-items: center; justify-content: center; font-weight: 700; font-size: 18px; }
.logo h1 { font-size: 20px; font-weight: 700; }
.logo h1 b { color: var(--primary); }
.ver { font-size: 11px; color: var(--text-3); background: var(--card-bg); padding: 1px 7px; border-radius: 10px; }
.form-item { display: flex; flex-direction: column; gap: 7px; }
.form-item label { font-size: 13px; color: var(--text-2); font-weight: 500; }
.err-msg { color: var(--error); font-size: 12.5px; }
.login-btn { height: 40px; font-size: 14px; margin-top: 4px; }
.back-btn { margin-top: 8px; }
</style>
