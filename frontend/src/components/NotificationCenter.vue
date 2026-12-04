<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount } from 'vue'
import { useRouter } from 'vue-router'
import Icon from '@/components/Icon.vue'
import { useNotifyStore } from '@/stores/notify'

const router = useRouter()
const store = useNotifyStore()
const open = ref(false)

const typeIcon: Record<string, string> = {
  node_offline: 'server-off',
  disk_watermark: 'disk',
  image_pulled: 'layers',
  container_error: 'alert-circle',
}

const typeColor: Record<string, string> = {
  node_offline: 'var(--error)',
  disk_watermark: 'var(--warning)',
  image_pulled: 'var(--success)',
  container_error: 'var(--error)',
}

function severityClass(sev: string) {
  if (sev === 'critical') return 'tag-error'
  if (sev === 'warning') return 'tag-warn'
  return 'tag-info'
}

function toggle() {
  open.value = !open.value
  if (open.value) store.loadItems(true)
}

async function markAll() {
  await store.markAllRead()
}

function goToAudit() {
  open.value = false
  router.push({ name: 'audit' })
}

function goToMonitor() {
  open.value = false
  router.push({ name: 'monitor' })
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && open.value) open.value = false
}

onMounted(() => {
  store.loadUnreadCount()
  // L11: 下拉面板原先只依赖自身的 @click.stop，点击页面其它区域无法关闭；
  // 遮罩层同时补上 Esc 关闭，键盘用户也能退出。
  document.addEventListener('keydown', onKeydown)
})
onBeforeUnmount(() => document.removeEventListener('keydown', onKeydown))
</script>

<template>
  <div class="notify-wrap">
    <button class="notify-btn" @click="toggle" title="通知中心">
      <Icon name="bell" :size="18" />
      <span v-if="store.unreadCount > 0" class="badge">{{ store.unreadCount > 99 ? '99+' : store.unreadCount }}</span>
    </button>

    <div v-if="open" class="notify-dropdown" @click.stop>
      <div class="nd-head">
        <span>通知中心</span>
        <button class="btn btn-primary btn-sm" @click="markAll"><Icon name="check" :size="13" /> 全部已读</button>
      </div>
      <div class="nd-body">
        <div v-if="store.items.length === 0" class="nd-empty">
          <Icon name="bell-off" :size="28" />
          <span>暂无通知</span>
        </div>
        <div
          v-for="n in store.items"
          :key="n.id"
          class="nd-item"
          :class="{ unread: !n.read }"
          @click="!n.read && store.markRead(n.id)"
        >
          <span class="nd-icon" :style="{ color: typeColor[n.type] || 'var(--text-3)' }">
            <Icon :name="typeIcon[n.type] || 'bell'" :size="16" />
          </span>
          <div class="nd-content">
            <div class="nd-title">{{ n.title }}</div>
            <div v-if="n.body" class="nd-body-text">{{ n.body }}</div>
            <div class="nd-meta">
              <span class="tag" :class="severityClass(n.severity)" style="font-size:10px;padding:0 5px">{{ n.severity }}</span>
              <span class="subtle" style="font-size:11px">{{ new Date(n.created_at).toLocaleString() }}</span>
            </div>
          </div>
        </div>
      </div>
      <div class="nd-foot">
        <button class="btn btn-default btn-sm" @click="goToMonitor"><Icon name="activity" :size="13" /> 监控中心</button>
        <button class="btn btn-default btn-sm" @click="goToAudit"><Icon name="file" :size="13" /> 查看全部</button>
      </div>
    </div>
    <div v-if="open" class="nd-mask" @click="open = false"></div>
  </div>
</template>

<style scoped>
.notify-wrap { position: relative; }
/* 与顶栏其余图标按钮（.tb-btn）保持一致：36×36、圆角、hover 底色。 */
.notify-btn { position: relative; width: 36px; height: 36px; border-radius: 7px; background: none; border: none; cursor: pointer; padding: 0; display: flex; align-items: center; justify-content: center; color: var(--text-2); transition: .15s; }
.notify-btn:hover { background: var(--hover-bg); color: var(--text); }
.badge { position: absolute; top: 4px; right: 4px; background: var(--error); color: #fff; font-size: 10px; font-weight: 700; border-radius: 8px; padding: 0 5px; min-width: 16px; height: 16px; line-height: 16px; text-align: center; }
.notify-dropdown { position: absolute; top: 100%; right: 0; width: 360px; background: var(--card-bg); border: 1px solid var(--card-border, var(--border)); border-radius: 10px; box-shadow: var(--shadow-2); z-index: 100; margin-top: 6px; }
.nd-head { display: flex; justify-content: space-between; align-items: center; padding: 12px 16px; border-bottom: 1px solid var(--border); font-weight: 600; font-size: 13px; }
.nd-body { max-height: 360px; overflow-y: auto; }
.nd-empty { display: flex; flex-direction: column; align-items: center; gap: 8px; padding: 32px; color: var(--text-3); font-size: 12.5px; }
.nd-item { display: flex; gap: 10px; padding: 10px 16px; cursor: pointer; border-bottom: 1px solid var(--hover-bg); }
.nd-item:hover { background: var(--hover-bg); }
.nd-item.unread { background: var(--info-bg); }
.nd-icon { flex-shrink: 0; padding-top: 2px; }
.nd-content { flex: 1; min-width: 0; }
.nd-title { font-size: 12.5px; font-weight: 500; line-height: 1.4; }
.nd-body-text { font-size: 11.5px; color: var(--text-3); margin-top: 2px; line-height: 1.4; }
.nd-meta { display: flex; gap: 8px; align-items: center; margin-top: 4px; }
.nd-foot { display: flex; justify-content: space-between; padding: 10px 16px; border-top: 1px solid var(--border); }
/* 点击遮罩关闭下拉：覆盖整个视口但保持透明，层级低于面板（z-index 100），
   避免下拉被遮罩盖住无法点击；高度由 topbar 的层叠上下文（z-index 15）限制。 */
.nd-mask { position: fixed; inset: 0; z-index: 90; background: transparent; }
</style>
