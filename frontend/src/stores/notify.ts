import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { api } from '@/api/client'
import type { NotificationItem } from '@/api/types'

export const useNotifyStore = defineStore('notify', () => {
  const items = ref<NotificationItem[]>([])
  const unreadCount = ref(0)
  const loading = ref(false)

  const hasUnread = computed(() => unreadCount.value > 0)
  const criticalItems = computed(() => items.value.filter((n) => !n.read && n.severity === 'critical'))

  async function loadUnreadCount() {
    try {
      const res = await api.get('/api/v1/notifications/unread-count')
      unreadCount.value = res.data.count ?? 0
    } catch { /* ignore */ }
  }

  async function loadItems(unreadOnly = false) {
    loading.value = true
    try {
      const res = await api.get('/api/v1/notifications', { params: unreadOnly ? { unread: 1 } : {} })
      items.value = res.data.items ?? []
    } finally {
      loading.value = false
    }
  }

  async function markRead(id: number) {
    try {
      await api.post('/api/v1/notifications/read', { id })
      const n = items.value.find((x) => x.id === id)
      if (n) { n.read = true; n.read_at = new Date().toISOString() }
      unreadCount.value = Math.max(0, unreadCount.value - 1)
    } catch { /* ignore */ }
  }

  async function markAllRead() {
    try {
      await api.post('/api/v1/notifications/read-all', {})
      items.value.forEach((n) => { n.read = true; n.read_at = new Date().toISOString() })
      unreadCount.value = 0
    } catch { /* ignore */ }
  }

  return { items, unreadCount, loading, hasUnread, criticalItems, loadUnreadCount, loadItems, markRead, markAllRead }
})
