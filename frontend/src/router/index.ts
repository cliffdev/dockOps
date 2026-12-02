import { createRouter, createWebHashHistory } from 'vue-router'
import { useAuthStore } from '@/stores/auth'

const routes = [
  { path: '/login', name: 'login', component: () => import('@/views/LoginView.vue'), meta: { public: true } },
  // M14: 没有任何可用权限时的兜底页（不挂在 LayoutView 下，避免再触发守卫）。
  { path: '/forbidden', name: 'forbidden', component: () => import('@/views/ForbiddenView.vue'), meta: { public: true } },
  {
    path: '/',
    component: () => import('@/views/LayoutView.vue'),
    children: [
      { path: '', name: 'dashboard', component: () => import('@/views/DashboardView.vue'), meta: { perm: 'monitor:view' } },
      { path: 'nodes', name: 'nodes', component: () => import('@/views/NodesView.vue'), meta: { perm: 'nodes:view' } },
      { path: 'containers', name: 'containers', component: () => import('@/views/ContainersView.vue'), meta: { perm: 'containers:view' } },
      { path: 'images', name: 'images', component: () => import('@/views/ImagesView.vue'), meta: { perm: 'images:view' } },
      { path: 'volumes', name: 'volumes', component: () => import('@/views/VolumesView.vue'), meta: { perm: 'volumes:view' } },
      { path: 'networks', name: 'networks', component: () => import('@/views/NetworksView.vue'), meta: { perm: 'networks:view' } },
      { path: 'monitor', name: 'monitor', component: () => import('@/views/MonitorView.vue'), meta: { perm: 'monitor:view' } },
      { path: 'audit', name: 'audit', component: () => import('@/views/AuditView.vue'), meta: { perm: 'audit:view' } },
      { path: 'settings', name: 'settings', component: () => import('@/views/SettingsView.vue'), meta: { perm: 'settings:admin' } },
    ],
  },
]

const router = createRouter({
  history: createWebHashHistory(),
  routes,
})

// M14: 每个页面所需的权限点与路由 meta 保持一致，用于在无权限时挑选
// 第一个可访问的页面，而不是无条件跳 dashboard（自定义角色会死循环）。
const PAGE_PERMS: Record<string, string> = {
  dashboard: 'monitor:view',
  nodes: 'nodes:view',
  containers: 'containers:view',
  images: 'images:view',
  volumes: 'volumes:view',
  networks: 'networks:view',
  monitor: 'monitor:view',
  audit: 'audit:view',
  settings: 'settings:admin',
}

const PAGE_ORDER = ['dashboard', 'nodes', 'containers', 'images', 'volumes', 'networks', 'monitor', 'audit', 'settings']

function firstAllowed(auth: ReturnType<typeof useAuthStore>) {
  for (const name of PAGE_ORDER) {
    if (auth.can(PAGE_PERMS[name])) return { name }
  }
  return { name: 'forbidden' }
}

// Phase 4.3: routes are gated by permission points (UX layer — hiding
// entries; the API enforces RBAC server-side regardless).
router.beforeEach(async (to) => {
  const auth = useAuthStore()
  if (to.meta.public) return true
  if (!auth.token) {
    return { name: 'login' }
  }
  // H16: hydrate the server-side permission set once per session.
  if (!auth.meLoaded) {
    await auth.loadMe()
  }
  if (to.meta.perm && !auth.can(to.meta.perm as string)) {
    // no permission for this page → land on the first page the role can see
    return firstAllowed(auth)
  }
  return true
})

export default router
