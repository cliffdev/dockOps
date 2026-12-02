import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { resolve } from 'path'
import { readFileSync } from 'fs'

// 版本号唯一来源：package.json。注入到前端，避免界面里出现第二份硬编码。
const pkg = JSON.parse(readFileSync(resolve(__dirname, 'package.json'), 'utf-8'))

// 后端地址：默认 localhost:8080，开发环境可经 VITE_API_TARGET 指向远程后端
const apiTarget = process.env.VITE_API_TARGET || 'http://192.168.0.49:8080'

export default defineConfig({
  plugins: [vue()],
  define: {
    __APP_VERSION__: JSON.stringify(pkg.version),
  },
  resolve: {
    alias: { '@': resolve(__dirname, 'src') },
  },
  server: {
    host: true, // 监听 0.0.0.0，局域网其他机器可访问
    port: 3000,
    proxy: {
      '/api': { target: apiTarget, changeOrigin: true },
      '/ws': { target: apiTarget.replace(/^http/, 'ws'), ws: true },
    },
  },
})
