<script setup lang="ts">
import { useToasts } from '@/api/toast'
const toasts = useToasts()
</script>

<template>
  <div class="toast-root">
    <div v-for="t in toasts" :key="t.id" class="toast" :class="t.type">
      {{ t.message }}
    </div>
  </div>
</template>

<style scoped>
.toast-root { position: fixed; top: 16px; right: 16px; z-index: 3000; display: flex; flex-direction: column; gap: 10px; }
.toast { position: relative; padding: 11px 14px; border-radius: 8px; background: var(--card-bg); border: 1px solid var(--border); box-shadow: 0 6px 16px rgba(0,0,0,.08); font-size: 13px; animation: slideIn .3s ease; overflow: hidden; }
.toast::before { content: ''; position: absolute; left: 0; top: 0; bottom: 0; width: 3px; }
.toast.success::before { background: var(--success); }
.toast.error::before { background: var(--error); }
.toast.warning::before { background: var(--warning); }
.toast.info::before { background: var(--primary); }
@keyframes slideIn { from { transform: translateX(30px); opacity: 0 } to { transform: none; opacity: 1 } }
</style>
