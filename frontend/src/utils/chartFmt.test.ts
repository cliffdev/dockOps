import { describe, it, expect } from 'vitest'
import { fmtNum, fmtAxis, fmtRate } from './chartFmt'

describe('fmtNum', () => {
  it('零值固定显示 0', () => {
    expect(fmtNum(0)).toBe('0')
    expect(fmtNum(0, '%')).toBe('0%')
  })
  it('大值保留 1 位小数', () => {
    expect(fmtNum(12.34)).toBe('12.3')
    expect(fmtNum(100)).toBe('100')
    expect(fmtNum(99.99)).toBe('100')
  })
  it('小值自适应增加小数位，避免 0/1 反复出现', () => {
    expect(fmtNum(0.5)).toBe('0.5')
    expect(fmtNum(0.05)).toBe('0.05')
    expect(fmtNum(0.004)).toBe('0.004')
    expect(fmtNum(0.0004)).toBe('0.0004')
    expect(fmtNum(0.00004)).toBe('0.00004')
  })
  it('单位直接拼接', () => {
    expect(fmtNum(1.5, ' MB/s')).toBe('1.5 MB/s')
    expect(fmtNum(0.02, ' MB/s')).toBe('0.02 MB/s')
  })
})

describe('fmtAxis', () => {
  it('百分比坐标轴：整数刻度不带小数', () => {
    expect(fmtAxis(25, '%')).toBe('25')
    expect(fmtAxis(0, '%')).toBe('0')
  })
  it('速率坐标轴：小刻度保留有效数字', () => {
    expect(fmtAxis(0.3, ' MB/s')).toBe('0.3')
    expect(fmtAxis(0.25, ' MB/s')).toBe('0.25')
    // 2 位有效数字：0.0125 → 0.013（相邻刻度不会塌缩成同一个数）
    expect(fmtAxis(0.0125, ' MB/s')).toBe('0.013')
  })
})

describe('fmtRate', () => {
  it('字节速率转 MB/s，零值干净显示', () => {
    expect(fmtRate(0)).toBe('0')
    expect(fmtRate(1024 * 1024)).toBe('1')
    expect(fmtRate(512 * 1024)).toBe('0.5')
    // 51200 B/s = 0.0488 MB/s，2 位有效数字
    expect(fmtRate(50 * 1024)).toBe('0.049')
  })
})
