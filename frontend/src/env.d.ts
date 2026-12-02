/// <reference types="vite/client" />

declare module '*.vue' {
  import type { DefineComponent } from 'vue'
  const component: DefineComponent<Record<string, never>, Record<string, never>, unknown>
  export default component
}

// 构建期注入的应用版本号（来自 package.json，见 vite.config.ts）。
declare const __APP_VERSION__: string
