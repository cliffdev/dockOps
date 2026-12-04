// 图表数值格式化：LineChart / 监控卡片共用。
//
// 此前 y 轴刻度用 Math.round、tooltip 用 toFixed(1)：当磁盘 IO / 网络流量
// 整条曲线都小于 1 MB/s 时，所有刻度塌缩成 0 与 1 的重复（用户反馈的
// 「0 或 1 显示了多次」）。这里按数量级自适应保留有效数字。

/** 去掉浮点尾零（1.50 → 1.5，0.0200 → 0.02）。 */
function trimZeros(s: string): string {
  return s.includes('.') ? s.replace(/0+$/, '').replace(/\.$/, '') : s
}

/**
 * 单值格式化：>=1 保留 1 位小数；<1 时按数量级保留 1-5 位有效数字，
 * 保证 0.05 与 0.5、5 显示为不同数字而不是全部塌缩成 0.1。
 */
export function fmtNum(v: number, unit = ''): string {
  if (!Number.isFinite(v)) return '—' + unit
  if (v === 0) return '0' + unit
  const a = Math.abs(v)
  let s: string
  if (a >= 1) {
    s = a >= 100 ? String(Math.round(v)) : trimZeros(v.toFixed(a >= 10 ? 1 : 2))
  } else {
    // 0 < a < 1：以首个有效数字为准，保留 2 位有效数字
    const exp = Math.floor(Math.log10(a)) // -1 .. -inf
    const digits = Math.min(5, Math.max(2, -exp + 1))
    s = trimZeros(v.toFixed(digits))
    if (Number(s) === 0) s = '0' // 更小的值直接归零显示
  }
  return s + unit
}

/**
 * 坐标轴刻度：与 fmtNum 同规则，但刻度值通常整（maxY*i/4），
 * 整数时绝不带小数点；百分比刻度保持整数习惯。
 */
export function fmtAxis(v: number, unit = ''): string {
  if (!Number.isFinite(v)) return '—' + unit
  if (v === 0) return '0'
  if (Number.isInteger(v)) return String(v)
  const a = Math.abs(v)
  if (a >= 1) return trimZeros(v.toFixed(1))
  const exp = Math.floor(Math.log10(a))
  const digits = Math.min(5, Math.max(2, -exp + 1))
  return trimZeros(v.toFixed(digits))
}

/** 字节速率 → MB/s 显示串（Agent 上报为字节/秒）。 */
export function fmtRate(bytesPerSec: number): string {
  return fmtNum(bytesPerSec / 1024 / 1024)
}
