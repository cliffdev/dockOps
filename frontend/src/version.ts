// 版本号的唯一来源是 package.json；构建期由 vite 以 __APP_VERSION__ 注入
// （见 vite.config.ts）。界面任何位置显示版本都必须引用这里，禁止硬编码，
// 否则原型稿里的旧版本号会长期漂移（L11）。
export const APP_VERSION: string = __APP_VERSION__

export function versionLabel(): string {
  return `v${APP_VERSION}`
}
