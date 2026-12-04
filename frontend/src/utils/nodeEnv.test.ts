import { describe, it, expect } from 'vitest'
import { envLabel, envTagClass } from './nodeEnv'

describe('envLabel', () => {
  it('映射三个内置环境为中文', () => {
    expect(envLabel('prod')).toBe('生产')
    expect(envLabel('staging')).toBe('预发')
    expect(envLabel('dev')).toBe('开发')
  })
  it('未知环境原样返回，空值返回占位符', () => {
    expect(envLabel('uat')).toBe('uat')
    expect(envLabel('')).toBe('—')
    expect(envLabel(undefined)).toBe('—')
  })
})

describe('envTagClass', () => {
  it('按环境返回对应标签色', () => {
    expect(envTagClass('prod')).toBe('tag-info')
    expect(envTagClass('staging')).toBe('tag-warn')
    expect(envTagClass('dev')).toBe('tag-success')
  })
  it('未知环境返回灰色标签', () => {
    expect(envTagClass('uat')).toBe('tag-gray')
    expect(envTagClass('')).toBe('tag-gray')
  })
})
