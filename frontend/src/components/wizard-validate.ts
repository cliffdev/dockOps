// 创建向导的表单校验（纯函数，便于单测）。
// 提取自 CreateWizard.vue 的 validateStep：原实现只覆盖步骤 1 和步骤 2 的
// 部分 case（TODO 7.6 遗留：端口 host 0、空挂载目标），本模块补齐步骤 2/3，
// 并修正 host 0 因 falsy 判断被放过的缺陷。
// 错误 key 与模板 v-for 索引一一对应：
//   - 步骤 2 端口直接遍历 form.ports → port_host_{i} / port_container_{i}
//   - 步骤 3 挂载按类型 filter 后渲染 → vol_{source|target}_{i}、
//     bind_{source|target}_{i}、tmpfs_target_{i}（i 为 filter 后索引）

export interface WizardPort {
  host: number | ''
  container: number | ''
  protocol: string
}

export interface WizardMount {
  type: 'volume' | 'bind' | 'tmpfs'
  source: string
  target: string
  mode: 'rw' | 'ro'
}

export interface WizardForm {
  node_id: number
  name: string
  image: string
  ports: WizardPort[]
  mounts: WizardMount[]
  network: { mode: string; aliases: string[] }
}

const MIN_PORT = 1
const MAX_PORT = 65535

/** v-model.number 下空输入是 ''，填 0 才是 0；只有"填了但越界"才判无效。 */
function portInvalid(v: number | ''): boolean {
  return v !== '' && (v < MIN_PORT || v > MAX_PORT)
}

function portFilled(v: number | ''): boolean {
  return v !== '' && v >= MIN_PORT && v <= MAX_PORT
}

function validateStep1(form: WizardForm): Record<string, string> {
  const err: Record<string, string> = {}
  if (!form.name.trim()) err.name = '容器名必填，仅支持小写字母、数字与 -_'
  if (!form.image.trim()) err.image = '请选择要运行的镜像'
  if (!form.node_id) err.node_id = '请选择部署节点'
  return err
}

function validateStep2(form: WizardForm): Record<string, string> {
  const err: Record<string, string> = {}
  form.ports.forEach((p, i) => {
    if (portInvalid(p.host)) err[`port_host_${i}`] = '宿主端口需为 1-65535，留空则自动分配'
    if (portInvalid(p.container)) err[`port_container_${i}`] = '容器端口需为 1-65535'
    // 宿主端口有效而容器端口未填：映射无意义（容器端口是映射目标）。
    if (portFilled(p.host) && p.container === '') err[`port_container_${i}`] = '容器端口必填'
  })
  return err
}

function validateStep3(form: WizardForm): Record<string, string> {
  const err: Record<string, string> = {}
  // 与模板一致：按类型 filter 后编号，保证错误 key 与行索引对应（M17）。
  const byType = (t: WizardMount['type']) => form.mounts.filter(m => m.type === t)
  byType('volume').forEach((m, i) => {
    if (!m.source) err[`vol_source_${i}`] = '请选择要挂载的卷'
    if (!m.target.trim()) err[`vol_target_${i}`] = '容器路径必填，如 /data'
  })
  byType('bind').forEach((m, i) => {
    if (!m.source.trim()) err[`bind_source_${i}`] = '宿主机路径必填，如 /data/conf'
    if (!m.target.trim()) err[`bind_target_${i}`] = '容器路径必填'
  })
  byType('tmpfs').forEach((m, i) => {
    if (!m.target.trim()) err[`tmpfs_target_${i}`] = '容器路径必填，如 /tmp'
  })
  return err
}

/** 校验第 s 步；返回错误表，空对象 = 通过。网络 mode 为空是合法状态（默认 bridge）。 */
export function validateDraftStep(step: number, form: WizardForm): Record<string, string> {
  switch (step) {
    case 1:
      return validateStep1(form)
    case 2:
      return validateStep2(form)
    case 3:
      return validateStep3(form)
    default:
      return {}
  }
}
