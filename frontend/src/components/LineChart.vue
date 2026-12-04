<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount, watch, nextTick } from 'vue'
import { fmtNum, fmtAxis } from '@/utils/chartFmt'

interface Series { name: string; color: string; values: number[]; dash?: boolean; width?: number }
const props = withDefaults(defineProps<{
  labels: string[]
  series: Series[]
  height?: number
  unit?: string
  maxY?: number
  yFmt?: (v: number) => string
}>(), { height: 230, unit: '' })

// L13: 标签与系列名可能来自服务端（节点名等），拼进 innerHTML/SVG 前必须转义。
function esc(s: unknown): string {
  return String(s ?? '').replace(/[&<>"']/g, (c) => (
    { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string
  ))
}

// Catmull-Rom → Bezier smoothing (mirrors prototype smoothPath).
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

const chartEl = ref<HTMLDivElement>()
const tipEl = ref<HTMLDivElement>()
let svgEl: SVGSVGElement | null = null
let vline: SVGLineElement | null = null
let defs = ''
let body = ''
let gridLines = ''
let yLabels = ''
let xLabels = ''
let W = 640
const pad = { l: 44, r: 16, t: 16, b: 30 }

function render() {
  const el = chartEl.value
  if (!el) return
  W = Math.max(280, (el.clientWidth || 640))
  const H = props.height
  const iw = W - pad.l - pad.r
  const ih = H - pad.t - pad.b
  const n = props.series[0]?.values.length || 0
  if (!n) { el.innerHTML = ''; return }
  const maxY = props.maxY ?? (Math.max(...props.series.flatMap(s => s.values)) * 1.25 || 1)
  // 单点曲线（如容器刚运行只落了一个桶）居中绘制，避免 n-1=0 产生 NaN 坐标。
  const gx = (i: number) => n <= 1 ? pad.l + iw / 2 : pad.l + i / (n - 1) * iw
  const gy = (v: number) => pad.t + ih - (v / maxY) * ih

  // grid + y labels
  let g = ''
  let yl = ''
  for (let i = 0; i <= 4; i++) {
    const yy = pad.t + ih - ih * i / 4
    g += `<line x1="${pad.l}" y1="${yy}" x2="${W - pad.r}" y2="${yy}" stroke="var(--chart-grid)" stroke-width="1"/>`
    const val = maxY * i / 4
    // 刻度自适应精度：小值曲线（<1 MB/s）不再全部塌缩成 0/1。
    yl += `<text x="${pad.l - 8}" y="${yy}" text-anchor="end" dominant-baseline="middle" font-size="10" fill="var(--chart-axis)">${esc(props.yFmt ? props.yFmt(val) : fmtAxis(val))}</text>`
  }
  gridLines = g
  yLabels = yl

  // x labels
  let xl = ''
  const step = Math.max(1, Math.ceil(n / 8))
  props.labels.forEach((lb, i) => {
    if (i % step === 0) xl += `<text x="${gx(i)}" y="${H - 8}" text-anchor="middle" font-size="10" fill="var(--chart-axis)">${esc(lb)}</text>`
  })
  xLabels = xl

  // series
  defs = ''
  body = ''
  props.series.forEach((s, si) => {
    const pts = s.values.map((v, i) => [gx(i), gy(v)] as number[])
    // 用下标生成 id：中文/符号系列名 replace(\W) 后可能为空，造成多个系列共用同一渐变。
    const id = `grad-s${si}`
    defs += `<linearGradient id="${id}" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="${s.color}" stop-opacity=".22"/><stop offset="1" stop-color="${s.color}" stop-opacity="0"/></linearGradient>`
    body += `<path d="${smoothPath(pts)} L ${gx(n - 1)} ${pad.t + ih} L ${pad.l} ${pad.t + ih} Z" fill="url(#${id})" stroke="none"/>`
    if (s.dash) body += `<path d="${smoothPath(pts)}" stroke="${s.color}" stroke-width="${s.width || 1.8}" fill="none" stroke-linecap="round" stroke-dasharray="4 3" opacity=".75"/>`
    else body += `<path d="${smoothPath(pts)}" stroke="${s.color}" stroke-width="${s.width || 1.9}" fill="none" stroke-linecap="round"/>`
    pts.forEach((p, i) => { if (i % step === 0 || i === n - 1) body += `<circle cx="${p[0]}" cy="${p[1]}" r="${i === n - 1 ? 3 : 0.1}" fill="${s.color}"/>` })
    body += `<circle cx="${pts[n - 1][0]}" cy="${pts[n - 1][1]}" r="3.2" fill="${s.color}" class="lastpt"/>`
  })

  const ih2 = ih
  el.innerHTML = `<svg width="100%" viewBox="0 0 ${W} ${H}" style="display:block;overflow:visible" class="lc-svg">
    <defs>${defs}</defs>${gridLines}${yLabels}${xLabels}${body}
    <line x1="${pad.l}" y1="${pad.t}" x2="${pad.l}" y2="${pad.t + ih2}" stroke="var(--chart-grid)"/>
    <line x1="${pad.l}" y1="${pad.t + ih2}" x2="${W - pad.r}" y2="${pad.t + ih2}" stroke="var(--chart-grid)"/>
    <rect class="hover-line" x="0" y="0" width="0" height="${H}" fill="none"/>
    <line class="vline" x1="0" y1="${pad.t}" x2="0" y2="${pad.t + ih2}" stroke="var(--primary)" stroke-width="1" opacity="0" stroke-dasharray="3 3"/>
  </svg>`

  svgEl = el.querySelector('svg') as SVGSVGElement
  vline = el.querySelector('.vline') as SVGLineElement

  const move = (e: MouseEvent) => {
    if (!svgEl || !vline) return
    const rect = svgEl.getBoundingClientRect()
    const scale = rect.width / W
    const x = (e.clientX - rect.left) / scale
    if (x < pad.l - 8 || x > W - pad.r + 8) { leave(); return }
    const idx = Math.max(0, Math.min(n - 1, Math.round((x - pad.l) / iw * (n - 1))))
    vline.setAttribute('x1', String(gx(idx)))
    vline.setAttribute('x2', String(gx(idx)))
    vline.setAttribute('opacity', '.55')
    const rows = props.series.map(s => `<div class="ct-row"><i style="background:${esc(s.color)}"></i><span>${esc(s.name)}</span><b>${fmtNum(s.values[idx] ?? 0, esc(props.unit))}</b></div>`).join('')
    if (tipEl.value) {
      tipEl.value.innerHTML = `<div class="ct-t">${esc(props.labels[idx] || '')}</div>${rows}`
      tipEl.value.style.display = 'block'
      const tw = tipEl.value.offsetWidth, th = tipEl.value.offsetHeight
      let tx = e.clientX + 14
      if (tx + tw > innerWidth - 8) tx = e.clientX - tw - 14
      tipEl.value.style.left = tx + 'px'
      tipEl.value.style.top = Math.max(8, e.clientY - th - 10) + 'px'
    }
  }
  const leave = () => { if (vline) vline.setAttribute('opacity', '0'); if (tipEl.value) tipEl.value.style.display = 'none' }
  el.onmousemove = move
  el.onmouseleave = leave
}

onMounted(() => { nextTick(render) })
watch(() => [props.labels, props.series, props.height], () => nextTick(render))
onBeforeUnmount(() => { if (chartEl.value) { chartEl.value.onmousemove = null; chartEl.value.onmouseleave = null } })
</script>

<template>
  <div class="line-chart-wrap">
    <div ref="chartEl" class="chart-box"></div>
    <div ref="tipEl" class="chart-tip"></div>
  </div>
</template>

<style scoped>
.line-chart-wrap { position: relative; width: 100%; }
.chart-box { width: 100%; }
.chart-tip {
  position: fixed; z-index: 1200; display: none;
  background: var(--card-bg); border: 1px solid var(--card-border, var(--border));
  border-radius: 6px; box-shadow: var(--shadow-2); padding: 8px 10px;
  font-size: 11.5px; color: var(--text-2); pointer-events: none; min-width: 120px;
}
.chart-tip .ct-t { font-size: 11px; color: var(--text-3); margin-bottom: 4px; font-weight: 600; }
.chart-tip .ct-row { display: flex; align-items: center; gap: 6px; margin-top: 2px; }
.chart-tip .ct-row i { width: 8px; height: 8px; border-radius: 2px; flex-shrink: 0; }
.chart-tip .ct-row span { flex: 1; color: var(--text-2); }
.chart-tip .ct-row b { color: var(--text); font-variant-numeric: tabular-nums; }
</style>
