<script setup lang="ts">
// 无任何可用权限时的落地页：避免路由守卫在 dashboard 与目标页之间死循环。
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import Icon from '@/components/Icon.vue'

const router = useRouter()
const auth = useAuthStore()

function backToLogin() {
  auth.logout()
  router.push({ name: 'login' })
}
</script>

<template>
  <div class="forbidden">
    <div class="fb-card">
      <Icon name="x-circle" :size="56" class="fb-ic" />
      <div class="fb-code">403</div>
      <h2>当前角色没有可访问的页面</h2>
      <p>账号已登录，但角色未被授予任何页面权限。请联系管理员在「系统设置 · 角色」中分配权限。</p>
      <div class="fb-actions">
        <button class="btn" @click="backToLogin">重新登录</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.forbidden { min-height: 100vh; display: grid; place-items: center; background: var(--layout-bg); }
.fb-card { max-width: 420px; padding: 32px; text-align: center; background: var(--card-bg); border: 1px solid var(--border); border-radius: 12px; }
.fb-ic { color: var(--text-3); margin-bottom: 12px; }
.fb-code { font-size: 44px; font-weight: 700; color: var(--text-3); letter-spacing: .08em; }
.fb-card h2 { margin: 8px 0 10px; font-size: 18px; color: var(--text); }
.fb-card p { color: var(--text-3); font-size: 13px; line-height: 1.7; }
.fb-actions { margin-top: 20px; }
</style>
