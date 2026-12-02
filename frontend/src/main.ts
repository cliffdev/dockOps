import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import router from './router'
import './assets/main.css'

const app = createApp(App)
app.use(createPinia())
app.use(router)
app.mount('#app')

// 浏览器控制台欢迎语：开发者信息
console.log(
  '%c欢迎使用本系统\n%c文档地址: https://www.cnblogs.com/cliffdev/p/23850398\ngithub地址: https://github.com/cliffdev/dockOps\ngitee地址:  https://gitee.com/cliffdev/dockOps',
  'font-size: 16px; font-weight: bold; color: #1677ff;',
  'font-size: 12px; color: #595959;',
)
