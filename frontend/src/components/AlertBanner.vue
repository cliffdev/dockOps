<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import Icon from '@/components/Icon.vue'
import { useNotifyStore } from '@/stores/notify'

const router = useRouter()
const store = useNotifyStore()

const criticalNotifications = computed(() => store.criticalItems.slice(0, 3))

// M13: 横幅依赖 store.items，但首页并不保证有人触发加载；
// 挂载时主动拉一次未读列表，否则横幅永远不出现。
onMounted(() => {
  store.loadItems(true).catch(() => {})
})

function dismiss() {
  // clear visible critical notifications by marking read
  criticalNotifications.value.forEach((n) => store.markRead(n.id))
}

function gotoAudit() {
  router.push({ name: 'audit' })
}
</script>

<template>
  <div v-if="criticalNotifications.length > 0" class="alert-banner">
    <div class="ab-items">
      <div v-for="n in criticalNotifications" :key="n.id" class="ab-item" @click="router.push({ name: 'monitor' })">
        <Icon name="alert-circle" :size="14" />
        <span>{{ n.title }}</span>
        <span class="ab-time">{{ new Date(n.created_at).toLocaleString() }}</span>
      </div>
    </div>
    <div class="ab-actions">
      <button class="link" @click="dismiss">关闭</button>
      <button class="link" @click="gotoAudit">查看审计</button>
    </div>
  </div>
</template>

<style scoped>
.alert-banner {
  display: flex; align-items: center; justify-content: space-between; gap: 12px;
  background: var(--error-bg); border: 1px solid var(--error); border-radius: 8px;
  padding: 8px 14px; margin-bottom: 16px;
}
.ab-items { display: flex; flex-direction: column; gap: 4px; flex: 1; }
.ab-item { display: flex; align-items: center; gap: 8px; font-size: 12.5px; color: var(--error); cursor: pointer; }
.ab-item:hover { text-decoration: underline; }
.ab-time { font-size: 11px; color: var(--text-3); margin-left: auto; }
.ab-actions { display: flex; gap: 12px; flex-shrink: 0; }
</style>
