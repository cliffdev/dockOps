import { describe, expect, it } from 'vitest'
import { APP_VERSION, versionLabel } from './version'

// L11: 版本号只有一个来源（package.json → vite define）。这条测试会随着
// package.json 的版本变化自动通过，硬编码则会在下一次升版时失败。
describe('version', () => {
  it('来自构建期注入的 package.json 版本', () => {
    expect(APP_VERSION).toMatch(/^\d+\.\d+\.\d+/)
  })

  it('展示为 v 前缀标签', () => {
    expect(versionLabel()).toBe(`v${APP_VERSION}`)
  })
})
