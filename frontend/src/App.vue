<script setup lang="ts">
import { ref, provide } from 'vue'
import Toaster from '@/components/Toaster.vue'

const theme = ref(localStorage.getItem('dockops_theme') || 'light')
// L12: 启动时立即落到 <html data-theme>，否则深色偏好在刷新后丢失
//（此前只在 toggle 时写入）。
document.documentElement.dataset.theme = theme.value

function toggleTheme() {
  theme.value = theme.value === 'light' ? 'dark' : 'light'
  document.documentElement.dataset.theme = theme.value
  localStorage.setItem('dockops_theme', theme.value)
}
provide('theme', theme)
provide('toggleTheme', toggleTheme)
</script>

<template>
  <Toaster />
  <router-view />
</template>
