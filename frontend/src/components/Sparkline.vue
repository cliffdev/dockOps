<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(defineProps<{
  values: number[]
  width?: number
  height?: number
  color?: string
}>(), { width: 92, height: 26, color: '#1677ff' })

const max = computed(() => Math.max(...props.values, 1) * 1.15 || 1)

// Catmull-Rom→Bezier smoothing, mirrors prototype smoothPath().
function smoothPath(pts: number[][]): string {
  if (!pts.length) return ''
  let d = `M ${pts[0][0].toFixed(1)} ${pts[0][1].toFixed(1)}`
  for (let i = 1; i < pts.length; i++) {
    const p0 = pts[Math.max(0, i - 2)]
    const p1 = pts[i - 1]
    const p2 = pts[i]
    const p3 = pts[Math.min(pts.length - 1, i + 1)]
    const c1x = p1[0] + (p2[0] - p0[0]) / 6
    const c1y = p1[1] + (p2[1] - p0[1]) / 6
    const c2x = p2[0] - (p3[0] - p1[0]) / 6
    const c2y = p2[1] - (p3[1] - p1[1]) / 6
    d += ` C ${c1x.toFixed(1)} ${c1y.toFixed(1)} ${c2x.toFixed(1)} ${c2y.toFixed(1)} ${p2[0].toFixed(1)} ${p2[1].toFixed(1)}`
  }
  return d
}

const pts = computed(() => props.values.map((v, i) => [
  i / Math.max(1, props.values.length - 1) * props.width,
  props.height - 3 - (v / max.value) * (props.height - 6),
] as number[]))

const path = computed(() => smoothPath(pts.value))
const area = computed(() => `${path.value} L ${props.width} ${props.height} L 0 ${props.height} Z`)
// Guard: an empty series (no metrics yet) must render nothing — reading
// lastPt[0] on undefined used to throw during render and blanked the
// whole dashboard (P0: stat cards never appeared).
const lastPt = computed(() => pts.value.length ? pts.value[pts.value.length - 1] : null)
const hasData = computed(() => props.values.length > 0)
</script>

<template>
  <svg v-if="hasData" :width="width" :height="height" viewBox="0 0 92 26" style="overflow: visible">
    <path :d="area" :fill="color" :opacity="0.13" stroke="none" />
    <path :d="path" :stroke="color" stroke-width="2" fill="none" stroke-linecap="round" />
    <circle v-if="lastPt" :cx="lastPt[0]" :cy="lastPt[1]" r="2.6" :fill="color" />
  </svg>
</template>
