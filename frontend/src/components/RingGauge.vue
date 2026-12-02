<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(defineProps<{
  pct: number
  color?: string
  size?: number
}>(), {
  color: '#1677ff',
  size: 54,
})

const r = computed(() => (props.size - 9) / 2)
const c = computed(() => 2 * Math.PI * r.value)
const dash = computed(() => {
  const v = Math.max(0, Math.min(100, props.pct))
  return `${(v / 100 * c.value).toFixed(1)} ${c.value.toFixed(1)}`
})
const fontSize = computed(() => Math.round(props.size * 0.21))
</script>

<template>
  <div class="ring-wrap">
    <svg :width="size" :height="size" :viewBox="`0 0 ${size} ${size}`">
      <circle :cx="size/2" :cy="size/2" :r="r" stroke="var(--hover-bg)" stroke-width="6.5" fill="none" />
      <circle :cx="size/2" :cy="size/2" :r="r" :stroke="color" stroke-width="6.5" fill="none"
        stroke-linecap="round" :stroke-dasharray="dash"
        :transform="`rotate(-90 ${size/2} ${size/2})`" style="transition: stroke-dasharray .5s" />
      <text x="50%" y="50%" text-anchor="middle" dominant-baseline="central"
        :font-size="fontSize" font-weight="700" fill="var(--text)">{{ Math.round(pct) }}%</text>
    </svg>
  </div>
</template>
