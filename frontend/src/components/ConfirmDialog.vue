<script setup lang="ts">
defineProps<{
  visible: boolean
  title: string
  message: string
  confirmText?: string
  danger?: boolean
}>()
const emit = defineEmits<{
  (e: 'confirm'): void
  (e: 'cancel'): void
}>()
</script>

<template>
  <div v-if="visible" class="overlay" @click.self="emit('cancel')">
    <div class="dialog card" style="width:520px;max-width:94vw">
      <div class="dlg-head">
        <h3>{{ title }}</h3>
        <button class="close" @click="emit('cancel')">&times;</button>
      </div>
      <div class="dlg-body">
        <!-- overflow-wrap：卷名/挂载点等长路径无空格，默认不会断词，窄容器会溢出 -->
        <p style="margin:0;font-size:13px;line-height:1.7;color:var(--text-2);overflow-wrap:anywhere">{{ message }}</p>
      </div>
      <div class="dlg-foot">
        <button class="btn btn-default" @click="emit('cancel')">取消</button>
        <button class="btn" :class="danger ? 'btn-danger' : 'btn-primary'" @click="emit('confirm')">
          {{ confirmText || '确认' }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay { position: fixed; inset: 0; background: rgba(0,0,0,.45); display: flex; align-items: center; justify-content: center; z-index: 1500; }
.dlg-head { display: flex; justify-content: space-between; padding: 15px 22px; border-bottom: 1px solid var(--border); }
.dlg-head h3 { font-size: 15.5px; font-weight: 700; }
.close { border: none; background: none; font-size: 20px; cursor: pointer; color: var(--text-3); }
.dlg-body { padding: 20px 22px; }
.dlg-foot { display: flex; justify-content: flex-end; gap: 10px; padding: 13px 22px; border-top: 1px solid var(--border); }
</style>
