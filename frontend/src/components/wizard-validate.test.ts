import { describe, expect, it } from 'vitest'
import { validateDraftStep } from './wizard-validate'

// 工厂：合法的最小表单，各用例在此基础上覆写。
function baseForm() {
  return {
    node_id: 1,
    name: 'web-01',
    image: 'nginx:1.25',
    hostname: '',
    ports: [] as { host: number | ''; container: number | ''; protocol: string }[],
    env_vars: [{ k: 'TZ', v: 'Asia/Shanghai' }],
    workdir: '',
    command: [],
    restart: 'unless-stopped',
    mounts: [] as { type: 'volume' | 'bind' | 'tmpfs'; source: string; target: string; mode: 'rw' | 'ro' }[],
    network: { mode: '', aliases: [] },
  }
}

describe('validateDraftStep step1（回归：既有必填校验不回退）', () => {
  it('名称/镜像/节点缺失时报错', () => {
    const f = baseForm()
    f.name = ''
    f.image = ''
    f.node_id = 0
    const err = validateDraftStep(1, f)
    expect(Object.keys(err)).toEqual(expect.arrayContaining(['name', 'image', 'node_id']))
  })

  it('步骤1齐备时无错误', () => {
    expect(validateDraftStep(1, baseForm())).toEqual({})
  })
})

describe('validateDraftStep step2（端口映射）', () => {
  it('host 已填而 container 为空 → 容器端口必填（既有行为）', () => {
    const f = baseForm()
    f.ports = [{ host: 8080, container: '', protocol: 'tcp' }]
    expect(validateDraftStep(2, f)).toHaveProperty('port_container_0')
  })

  it('host 为 0 → 报宿主端口无效（原实现因 falsy 判断放过 0）', () => {
    const f = baseForm()
    f.ports = [{ host: 0, container: 80, protocol: 'tcp' }]
    const err = validateDraftStep(2, f)
    expect(err).toHaveProperty('port_host_0')
    expect(err).not.toHaveProperty('port_container_0')
  })

  it('host 超出 65535 → 报宿主端口无效', () => {
    const f = baseForm()
    f.ports = [{ host: 70000, container: 80, protocol: 'tcp' }]
    expect(validateDraftStep(2, f)).toHaveProperty('port_host_0')
  })

  it('container 为 0 → 报容器端口无效', () => {
    const f = baseForm()
    f.ports = [{ host: 8080, container: 0, protocol: 'tcp' }]
    expect(validateDraftStep(2, f)).toHaveProperty('port_container_0')
  })

  it('host 留空（自动分配）且 container 有效 → 无错误', () => {
    const f = baseForm()
    f.ports = [{ host: '', container: 80, protocol: 'tcp' }]
    expect(validateDraftStep(2, f)).toEqual({})
  })

  it('多条端口映射按索引分别报错', () => {
    const f = baseForm()
    f.ports = [
      { host: 8080, container: '', protocol: 'tcp' },
      { host: 0, container: 80, protocol: 'tcp' },
    ]
    const err = validateDraftStep(2, f)
    expect(err).toHaveProperty('port_container_0')
    expect(err).toHaveProperty('port_host_1')
  })
})

describe('validateDraftStep step3（挂载配置）', () => {
  it('卷挂载未选卷 → 报 vol_source；目标为空 → 报 vol_target', () => {
    const f = baseForm()
    f.mounts = [{ type: 'volume', source: '', target: '', mode: 'rw' }]
    const err = validateDraftStep(3, f)
    expect(err).toHaveProperty('vol_source_0')
    expect(err).toHaveProperty('vol_target_0')
  })

  it('绑定挂载宿主机路径为空 → 报 bind_source', () => {
    const f = baseForm()
    f.mounts = [{ type: 'bind', source: '', target: '/etc/nginx/nginx.conf', mode: 'rw' }]
    expect(validateDraftStep(3, f)).toHaveProperty('bind_source_0')
  })

  it('tmpfs 目标为空 → 报 tmpfs_target', () => {
    const f = baseForm()
    f.mounts = [{ type: 'tmpfs', source: '', target: '', mode: 'rw' }]
    expect(validateDraftStep(3, f)).toHaveProperty('tmpfs_target_0')
  })

  it('挂载目标为空（任意类型）→ 报对应 target 错', () => {
    const f = baseForm()
    f.mounts = [{ type: 'volume', source: 'web-data', target: '', mode: 'rw' }]
    expect(validateDraftStep(3, f)).toHaveProperty('vol_target_0')
  })

  it('混合类型时错误 key 按同类型 filter 后索引编号（与模板 v-for 索引一致）', () => {
    const f = baseForm()
    f.mounts = [
      { type: 'volume', source: 'web-data', target: '/data', mode: 'rw' },  // vol filter idx 0
      { type: 'bind', source: '', target: '/conf', mode: 'ro' },            // bind filter idx 0
      { type: 'volume', source: '', target: '/db', mode: 'rw' },            // vol filter idx 1
      { type: 'tmpfs', source: '', target: '', mode: 'rw' },                // tmpfs filter idx 0
    ]
    const err = validateDraftStep(3, f)
    expect(err).toHaveProperty('bind_source_0')
    expect(err).toHaveProperty('vol_source_1')
    expect(err).toHaveProperty('tmpfs_target_0')
    expect(err).not.toHaveProperty('vol_source_0')
  })

  it('齐备的挂载配置无错误', () => {
    const f = baseForm()
    f.mounts = [
      { type: 'volume', source: 'web-data', target: '/data', mode: 'rw' },
      { type: 'bind', source: '/data/conf', target: '/etc/nginx/nginx.conf', mode: 'ro' },
      { type: 'tmpfs', source: '', target: '/tmp', mode: 'rw' },
    ]
    expect(validateDraftStep(3, f)).toEqual({})
  })
})

describe('validateDraftStep step4', () => {
  it('网络 mode 为空（默认 bridge）是合法状态，无错误', () => {
    expect(validateDraftStep(4, baseForm())).toEqual({})
  })

  it('未知步骤返回无错误', () => {
    expect(validateDraftStep(99, baseForm())).toEqual({})
  })
})
