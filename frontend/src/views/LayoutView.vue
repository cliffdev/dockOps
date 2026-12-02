<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount, inject, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { api } from '@/api/client'
import { pushToast } from '@/api/toast'
import Icon from '@/components/Icon.vue'
import NotificationCenter from '@/components/NotificationCenter.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import SecurityPanel from '@/components/SecurityPanel.vue'
import { APP_VERSION } from '@/version'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const theme = inject<ReturnType<typeof ref>>('theme')!
const toggleTheme = inject<() => void>('toggleTheme')!

// L11: 版本号统一来自 package.json（构建期注入），不再硬编码。
const version = APP_VERSION

// ---------- sidebar menu (5 groups, 9 items — mirrors prototype MENU) ----------
// M15: 每项声明所需权限点，菜单按服务端返回的权限集合过滤。
const menuGroups: { group: string; items: { k: string; label: string; icon: string; perm: string }[] }[] = [
  { group: '总览', items: [{ k: 'dashboard', label: '概览仪表盘', icon: 'grid', perm: 'monitor:view' }] },
  { group: '计算资源', items: [
    { k: 'nodes', label: '节点管理', icon: 'server', perm: 'nodes:view' },
    { k: 'containers', label: '容器管理', icon: 'box', perm: 'containers:view' },
    { k: 'images', label: '镜像管理', icon: 'layers', perm: 'images:view' },
  ]},
  { group: '存储与网络', items: [
    { k: 'volumes', label: '数据卷管理', icon: 'database', perm: 'volumes:view' },
    { k: 'networks', label: '网络管理', icon: 'network', perm: 'networks:view' },
  ]},
  { group: '可观测性', items: [
    { k: 'monitor', label: '监控中心', icon: 'activity', perm: 'monitor:view' },
    { k: 'audit', label: '操作审计', icon: 'file', perm: 'audit:view' },
  ]},
  { group: '系统', items: [{ k: 'settings', label: '系统设置', icon: 'sliders', perm: 'settings:admin' }] },
]

// 没有权限的分组整组隐藏；分组全空时不渲染标题。
const visibleMenuGroups = computed(() =>
  menuGroups
    .map(g => ({ ...g, items: g.items.filter(i => auth.can(i.perm)) }))
    .filter(g => g.items.length > 0),
)

const activeName = ref('')
watch(() => route.name, (n) => { activeName.value = String(n) }, { immediate: true })

function goTo(name: string) { router.push({ name }) }

// ---------- fold ----------
const folded = ref(localStorage.getItem('dockops_folded') === '1')
function toggleFold() {
  folded.value = !folded.value
  localStorage.setItem('dockops_folded', folded.value ? '1' : '0')
}

// ---------- global search（/api/v1/search：容器/节点/镜像 + 菜单页名本地匹配） ----------
const searchKw = ref('')
const searchFailed = ref(false)
const searchOpen = ref(false)
const searchInputRef = ref<HTMLInputElement>()
const searchResults = ref({
  pages: [] as { k: string; label: string; sub: string; icon: string; kind: string; t: string }[],
  conts: [] as { t: string; sub: string; icon: string; kind: string }[],
  nodes: [] as { t: string; sub: string; icon: string; kind: string }[],
  imgs: [] as { t: string; sub: string; icon: string; kind: string }[],
  has: false,
})

function filterSearchResults() {
  const kw = searchKw.value.trim().toLowerCase()
  if (!kw) {
    searchResults.value.has = false
    return
  }
  // pages from menu
  searchResults.value.pages = visibleMenuGroups.value.flatMap(g => g.items)
    .filter(i => i.label.toLowerCase().includes(kw))
    .map(i => ({ k: i.k, label: i.label, sub: '', icon: i.icon, kind: 'page', t: i.label }))
  searchResults.value.has = searchResults.value.pages.length > 0 ||
    searchResults.value.conts.length > 0 ||
    searchResults.value.nodes.length > 0 ||
    searchResults.value.imgs.length > 0
}

async function searchAPI(kw: string) {
  if (!kw) return
  searchFailed.value = false
  try {
    const res = await api.get('/api/v1/search', { params: { kw } })
    const data = res.data as any
    if (data?.containers) {
      searchResults.value.conts = data.containers.map((c: any) => ({ t: c.name, sub: `${c.node} · ${c.status}`, icon: 'box', kind: 'cont' }))
    }
    if (data?.nodes) {
      searchResults.value.nodes = data.nodes.map((n: any) => ({ t: n.name, sub: n.host || n.ip, icon: 'server', kind: 'node' }))
    }
    if (data?.images) {
      searchResults.value.imgs = data.images.map((i: any) => ({ t: i.ref, sub: i.node, icon: 'layers', kind: 'img' }))
    }
    filterSearchResults()
  } catch {
    // /search 失败（权限不足、网络异常等）不再静默吞错：保留菜单页名匹配，
    // 并在结果区提示资源搜索不可用，避免用户搜不到数据却无感知。
    searchFailed.value = true
  }
}

function openSearch() {
  searchOpen.value = true
  setTimeout(() => searchInputRef.value?.focus(), 0)
  filterSearchResults()
}
function closeSearch() { searchOpen.value = false; searchKw.value = '' }
function onSearchBlur() { setTimeout(closeSearch, 150) }
watch(searchKw, (kw) => { if (searchOpen.value && kw) searchAPI(kw) })
function gotoSearchPage(k: string) {
  closeSearch()
  router.push({ name: k })
}
function gotoSearchCont(name: string) {
  closeSearch()
  pushToast('info', `已定位容器 ${name}（跳转容器管理）`)
  router.push({ name: 'containers', query: { kw: name } })
}
function gotoSearchNode() {
  closeSearch()
  // node detail modal is opened by NodesView via query param
  router.push({ name: 'nodes', query: { detail: searchResults.value.nodes[0]?.t || '' } })
}
function gotoSearchImg() {
  closeSearch()
  router.push({ name: 'images', query: { kw: searchResults.value.imgs[0]?.t || '' } })
}

// ---------- user menu ----------
const userOpen = ref(false)
const showLogoutConfirm = ref(false)
const showSecurity = ref(false)
function toggleUser() { userOpen.value = !userOpen.value }
function askLogout() { userOpen.value = false; showLogoutConfirm.value = true }
function doLogout() {
  showLogoutConfirm.value = false
  auth.logout()
  // Full reload ensures the login page renders (SPA top-level route swap
  // can leave LayoutView mounted when token is cleared mid-navigation).
  window.location.replace(window.location.origin + '/#/login')
}

// close popovers on outside click / Esc
function onDocClick(e: MouseEvent) {
  const t = e.target as HTMLElement
  if (!t.closest('.g-search-wrap') && !t.closest('.search-pop')) searchOpen.value = false
  if (!t.closest('.user-wrap') && !t.closest('.user-pop')) userOpen.value = false
}
function onKey(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && (e.key === 'k' || e.key === 'K')) { e.preventDefault(); openSearch() }
  if (e.key === 'Escape') { searchOpen.value = false; userOpen.value = false }
}
onMounted(() => {
  document.addEventListener('click', onDocClick)
  // 此前只定义了 onKey 却没注册，Ctrl/⌘+K 与 Esc 从未生效。
  document.addEventListener('keydown', onKey)
  if (innerWidth < 1500) folded.value = true
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocClick)
  document.removeEventListener('keydown', onKey)
})

const currentLabel = computed(() =>
  menuGroups.flatMap(g => g.items).find(i => i.k === activeName.value)?.label || '')
</script>

<template>
  <div class="app-layout" :class="{ folded }">
    <!-- sidebar -->
    <aside class="sidebar">
      <nav class="side-menu">
        <div v-for="g in visibleMenuGroups" :key="g.group" class="menu-group">
          <div class="menu-group-title">{{ g.group }}</div>
          <div v-for="item in g.items" :key="item.k"
               class="mi" :class="{ active: activeName === item.k }"
               @click="goTo(item.k)">
            <span class="mi-ic"><Icon :name="item.icon" :size="17" /></span>
            <span class="mi-label">{{ item.label }}</span>
            <span class="mi-tip">{{ item.label }}</span>
          </div>
        </div>
      </nav>
      <div class="side-footer">
        <span class="sf-brand">DockOps</span>
        <span class="sf-ver">· v{{ version }}</span>
      </div>
    </aside>

    <div class="main">
      <!-- topbar -->
      <header class="topbar">
        <div class="tb-left">
          <button class="tb-fold" @click="toggleFold" :title="folded ? '展开' : '折叠'">
            <Icon :name="folded ? 'menu' : 'x'" :size="18" />
          </button>
          <div class="tb-logo">
            <div class="logo-mark">
              <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="#fff" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/>
                <polyline points="3.27 6.96 12 12.01 20.73 6.96"/>
                <line x1="12" y1="22.08" x2="12" y2="12"/>
              </svg>
            </div>
            <div class="logo-name">Dock<b>Ops</b></div>
            <span class="ver">v{{ version }}</span>
          </div>
        </div>

        <div class="tb-right">
          <!-- global search -->
          <div class="g-search-wrap" @click="openSearch">
            <span class="gs-ic"><Icon name="search" :size="14" /></span>
            <input
              ref="searchInputRef"
              v-model="searchKw"
              class="gs-input"
              placeholder="搜索容器、节点、镜像…"
              @focus="searchOpen = true"
              @blur="onSearchBlur"
            />
            <kbd>Ctrl K</kbd>
            <div v-if="searchOpen" class="search-pop">
              <template v-if="searchResults.has">
                <div v-if="searchResults.pages.length" class="sr-group">页面</div>
                <div v-for="p in searchResults.pages" :key="'p' + p.k" class="sr-item" @mousedown="gotoSearchPage(p.k)">
                  <Icon :name="menuGroups.flatMap(g => g.items).find(i => i.k === p.k)?.icon || 'grid'" :size="14" />
                  <span>{{ p.label }}</span><span class="sr-sub">页面</span>
                </div>
                <div v-if="searchResults.conts.length" class="sr-group">容器</div>
                <div v-for="c in searchResults.conts" :key="'c' + c.t" class="sr-item" @mousedown="gotoSearchCont(c.t)">
                  <Icon name="box" :size="14" />
                  <span>{{ c.t }}</span><span class="sr-sub mono">{{ c.sub }}</span>
                </div>
                <div v-if="searchResults.nodes.length" class="sr-group">节点</div>
                <div v-for="n in searchResults.nodes" :key="'n' + n.t" class="sr-item" @mousedown="gotoSearchNode">
                  <Icon name="server" :size="14" />
                  <span>{{ n.t }}</span><span class="sr-sub mono">{{ n.sub }}</span>
                </div>
                <div v-if="searchResults.imgs.length" class="sr-group">镜像</div>
                <div v-for="i in searchResults.imgs" :key="'i' + i.t" class="sr-item" @mousedown="gotoSearchImg">
                  <Icon name="layers" :size="14" />
                  <span class="mono">{{ i.t }}</span><span class="sr-sub mono">{{ i.sub }}</span>
                </div>
                <div v-if="searchFailed" class="sr-fail">资源搜索服务暂不可用，当前仅匹配菜单页面</div>
              </template>
              <div v-else class="sr-empty">
                没有找到与「{{ searchKw }}」相关的结果
                <div v-if="searchFailed" class="sr-fail">资源搜索服务暂不可用，当前仅匹配菜单页面</div>
              </div>
            </div>
          </div>

          <!-- theme -->
          <button class="tb-btn" @click="toggleTheme" :title="theme === 'dark' ? '切换到浅色' : '切换到深色'">
            <Icon :name="theme === 'dark' ? 'sun' : 'moon'" :size="18" />
          </button>

          <!-- notifications -->
          <NotificationCenter />

          <!-- user menu -->
          <div class="user-wrap">
            <div class="tb-user" @click.stop="toggleUser">
              <div class="avatar">{{ auth.username?.[0] || '?' }}</div>
              <div class="user-info">
                <div class="un">{{ auth.username || '未登录' }}</div>
                <div class="ur">{{ auth.role || '' }}</div>
              </div>
              <span class="chev"><Icon name="chev-down" :size="12" /></span>
            </div>
            <div v-if="userOpen" class="user-pop">
              <div class="up-head">
                <div class="avatar">{{ auth.username?.[0] || '?' }}</div>
                <div>
                  <div class="up-name">{{ auth.username || '未登录' }}</div>
                  <div class="up-role">{{ auth.role || '访客' }}</div>
                </div>
              </div>
              <div class="up-item" @click="userOpen = false; showSecurity = true">
                <Icon name="user" :size="15" /> 安全设置 · 2FA
              </div>
              <div class="up-item" @click="userOpen = false; router.push({ name: 'settings' })">
                <Icon name="sliders" :size="15" /> 系统设置
              </div>
              <div class="up-item danger" @click="askLogout">
                <Icon name="logout" :size="15" /> 退出登录
              </div>
            </div>
          </div>
        </div>
      </header>

      <!-- breadcrumb -->
      <div class="crumbs-bar">
        <Icon name="grid" :size="12" />
        <span class="c-link" @click="router.push({ name: 'dashboard' })">控制台</span>
        <Icon name="chev-right" :size="11" />
        <span class="cur">{{ currentLabel }}</span>
      </div>

      <main class="content">
        <router-view :key="route.path" />
      </main>
    </div>

    <!-- logout confirmation (phase 4.3: native confirm replaced) -->
    <ConfirmDialog
      :visible="showLogoutConfirm"
      title="退出登录"
      message="确定要退出当前账号吗？未保存的页面状态将丢失。"
      confirm-text="退出"
      danger
      @confirm="doLogout"
      @cancel="showLogoutConfirm = false"
    />

    <!-- 9.4: self-service 2FA enrollment / disable -->
    <SecurityPanel v-if="showSecurity" @close="showSecurity = false" />
  </div>
</template>

<style scoped>
.app-layout { display: flex; height: 100vh; width: 100%; overflow: hidden; }
.app-layout.folded .sidebar { width: 64px; }

/* sidebar */
.sidebar { width: 232px; background: var(--sidebar-bg); display: flex; flex-direction: column; flex-shrink: 0; transition: width .25s cubic-bezier(.4,0,.2,1); position: relative; z-index: 20; border-right: 1px solid rgba(255,255,255,.04); }
.side-menu { flex: 1; overflow-y: auto; padding: 10px 12px 20px; }
.side-menu::-webkit-scrollbar { width: 4px; }
.side-menu::-webkit-scrollbar-thumb { background: rgba(255,255,255,.15); }
.menu-group { margin-top: 14px; }
.menu-group:first-child { margin-top: 2px; }
.menu-group-title { font-size: 11px; letter-spacing: .08em; text-transform: uppercase; color: rgba(255,255,255,.32); padding: 0 10px 6px; font-weight: 600; white-space: nowrap; overflow: hidden; }
.mi { display: flex; align-items: center; gap: 10px; padding: 9px 10px; border-radius: 6px; color: rgba(255,255,255,.62); cursor: pointer; transition: background .18s, color .18s; position: relative; margin-bottom: 2px; font-size: 13.5px; white-space: nowrap; }
.mi:hover { background: rgba(255,255,255,.06); color: #fff; }
.mi.active { background: linear-gradient(90deg, rgba(22,119,255,.9), rgba(22,119,255,.72)); color: #fff; box-shadow: 0 2px 8px rgba(22,119,255,.35); }
.mi.active::before { content: ''; position: absolute; left: -12px; top: 6px; bottom: 6px; width: 3px; border-radius: 0 3px 3px 0; background: #4096ff; }
.mi-ic { width: 20px; height: 20px; flex-shrink: 0; display: flex; align-items: center; justify-content: center; opacity: .92; }
.mi-label { flex: 1; overflow: hidden; text-overflow: ellipsis; }
.mi-tip { display: none; position: fixed; left: 70px; background: #333; color: #fff; padding: 4px 10px; border-radius: 4px; font-size: 12px; z-index: 2000; box-shadow: var(--shadow-2); white-space: nowrap; }
.app-layout.folded .mi { justify-content: center; padding: 9px 0; }
.app-layout.folded .mi-label, .app-layout.folded .mi-tip { display: none; }
.app-layout.folded .menu-group-title { text-align: center; font-size: 0; }
.app-layout.folded .menu-group-title::after { content: '·'; font-size: 12px; }
.side-footer { padding: 10px 16px; color: rgba(255,255,255,.25); font-size: 11px; border-top: 1px solid rgba(255,255,255,.06); white-space: nowrap; overflow: hidden; display: flex; gap: 4px; }
.app-layout.folded .side-footer { justify-content: center; padding: 10px 0; }
.app-layout.folded .side-footer .sf-brand { display: none; }
.app-layout.folded .side-footer .sf-ver { font-size: 10px; color: rgba(255,255,255,.35); }

/* main + topbar */
.main { flex: 1; min-width: 0; display: flex; flex-direction: column; overflow: hidden; }
.topbar { height: 56px; min-height: 56px; background: var(--topbar-bg, var(--card-bg)); border-bottom: 1px solid var(--topbar-border, var(--border)); display: flex; align-items: center; padding: 0 20px; gap: 8px; z-index: 15; position: relative; }
.tb-left { display: flex; align-items: center; gap: 8px; }
.tb-fold { width: 32px; height: 32px; display: flex; align-items: center; justify-content: center; border-radius: 6px; cursor: pointer; color: var(--text-2, rgba(0,0,0,.6)); transition: .15s; border: none; background: none; }
.tb-fold:hover { background: var(--hover-bg); color: var(--text); }
.tb-logo { display: flex; align-items: center; gap: 10px; padding: 0 8px 0 2px; }
.logo-mark { width: 30px; height: 30px; border-radius: 7px; background: linear-gradient(135deg, #1677ff, #13c2c2); display: flex; align-items: center; justify-content: center; box-shadow: 0 3px 8px rgba(22,119,255,.35); }
.logo-name { font-size: 16px; font-weight: 700; letter-spacing: .02em; }
.logo-name b { color: var(--primary); }
.ver { font-size: 11px; color: var(--text-3); background: var(--hover-bg); padding: 1px 7px; border-radius: 10px; margin-left: 2px; font-weight: 500; }

.tb-right { margin-left: auto; display: flex; align-items: center; gap: 4px; }

/* global search */
.g-search-wrap { position: relative; display: flex; align-items: center; background: var(--hover-bg); border: 1px solid transparent; border-radius: 7px; height: 34px; padding: 0 10px; gap: 8px; cursor: pointer; }
.g-search-wrap:hover { border-color: var(--input-border, #d9d9d9); }
.gs-ic { color: var(--text-3); display: flex; }
.gs-input { border: none; background: transparent; outline: none; flex: 1; font-size: 13px; color: var(--text); font-family: inherit; }
.gs-input::placeholder { color: var(--text-3); }
.g-search-wrap kbd { font-family: inherit; font-size: 10.5px; background: var(--card-bg); border: 1px solid var(--card-border, var(--border)); border-radius: 4px; padding: 1px 5px; color: var(--text-3); box-shadow: 0 1px 0 var(--card-border, var(--border)); }
.search-pop { position: absolute; top: calc(100% + 6px); left: 0; right: 0; background: var(--card-bg); border: 1px solid var(--card-border, var(--border)); border-radius: 8px; box-shadow: var(--shadow-2); z-index: 1100; padding: 6px; max-height: 360px; overflow-y: auto; }
.sr-group { font-size: 11px; color: var(--text-3); padding: 8px 10px 4px; font-weight: 600; }
.sr-item { display: flex; align-items: center; gap: 8px; padding: 7px 10px; border-radius: 5px; font-size: 13px; cursor: pointer; color: var(--text-2); }
.sr-item:hover { background: var(--primary-bg); color: var(--text); }
.sr-item span:first-of-type { flex: 1; }
.sr-sub { font-size: 11px; color: var(--text-3); }
.sr-empty { padding: 18px 14px; text-align: center; color: var(--text-3); font-size: 13px; }
.sr-fail { padding: 6px 12px; margin: 4px 8px 8px; font-size: 11.5px; color: var(--warn, #ad6800); background: color-mix(in srgb, var(--warn, #ad6800) 10%, transparent); border-radius: 6px; }

/* generic tb-btn */
.tb-btn { position: relative; width: 36px; height: 36px; border-radius: 7px; display: flex; align-items: center; justify-content: center; cursor: pointer; color: var(--text-2); transition: .15s; border: none; background: none; }
.tb-btn:hover { background: var(--hover-bg); color: var(--text); }
.tb-btn .dot { position: absolute; top: 7px; right: 7px; width: 7px; height: 7px; border-radius: 50%; background: var(--error); border: 1.5px solid var(--topbar-bg, var(--card-bg)); }

/* notifications */
.notif-wrap { position: relative; }
.notif-pop { position: absolute; top: calc(100% + 8px); right: 0; width: 340px; background: var(--card-bg); border: 1px solid var(--card-border, var(--border)); border-radius: 8px; box-shadow: var(--shadow-2); z-index: 1100; padding: 6px; }
.pop-head { display: flex; align-items: center; gap: 8px; padding: 8px 10px; font-size: 13px; font-weight: 600; border-bottom: 1px solid var(--border); margin-bottom: 4px; }
.pop-head .sub { font-size: 12px; color: var(--text-3); font-weight: 400; }
.pop-head .link { margin-left: auto; font-size: 12px; color: var(--primary); cursor: pointer; font-weight: 500; }
.notif-item { display: flex; gap: 10px; padding: 9px 10px; border-radius: 5px; }
.notif-item:hover { background: var(--hover-bg); }
.notif-item .n-ic { width: 30px; height: 30px; border-radius: 7px; display: flex; align-items: center; justify-content: center; flex-shrink: 0; }
.notif-item .grow { flex: 1; min-width: 0; }
.notif-item .n-t { font-size: 12.5px; font-weight: 600; color: var(--text); }
.notif-item .n-d { font-size: 11.5px; color: var(--text-2); margin-top: 2px; line-height: 1.5; }
.notif-item .n-time { font-size: 11px; color: var(--text-3); margin-top: 4px; }
.pop-item { padding: 8px 10px; font-size: 12.5px; color: var(--text-2); cursor: pointer; border-radius: 5px; }
.pop-item:hover { background: var(--primary-bg); color: var(--primary); }
.pop-item.center { text-align: center; font-weight: 500; border-top: 1px solid var(--border); margin-top: 4px; }

/* user menu */
.user-wrap { position: relative; }
.tb-user { display: flex; align-items: center; gap: 9px; padding: 4px 8px; border-radius: 7px; cursor: pointer; transition: .15s; }
.tb-user:hover { background: var(--hover-bg); }
.tb-user .avatar { width: 32px; height: 32px; border-radius: 50%; background: linear-gradient(135deg, #1677ff, #722ed1); color: #fff; display: flex; align-items: center; justify-content: center; font-size: 13px; font-weight: 600; }
.user-info { line-height: 1.2; }
.user-info .un { font-size: 13px; font-weight: 500; }
.user-info .ur { font-size: 11px; color: var(--text-3); }
.tb-user .chev { color: var(--text-3); display: flex; }
.user-pop { position: absolute; top: calc(100% + 6px); right: 0; width: 220px; background: var(--card-bg); border: 1px solid var(--card-border, var(--border)); border-radius: 8px; box-shadow: var(--shadow-2); z-index: 1100; padding: 6px; }
.up-head { display: flex; gap: 10px; align-items: center; padding: 8px 10px; }
.up-head .avatar { width: 38px; height: 38px; font-size: 15px; }
.up-name { font-size: 13.5px; font-weight: 600; }
.up-role { font-size: 11.5px; color: var(--text-3); margin-top: 2px; }
.up-item { display: flex; align-items: center; gap: 9px; padding: 8px 10px; border-radius: 5px; font-size: 13px; color: var(--text-2); cursor: pointer; }
.up-item:hover { background: var(--hover-bg); color: var(--text); }
.up-item.danger { color: var(--error); }
.up-item.danger:hover { background: var(--error-bg); color: var(--error); }

/* breadcrumb */
.crumbs-bar { display: flex; align-items: center; gap: 6px; font-size: 12.5px; color: var(--text-3); padding: 10px 24px 0; }
.crumbs-bar .c-link { color: var(--text-3); cursor: pointer; }
.crumbs-bar .c-link:hover { color: var(--primary); }
.crumbs-bar .cur { color: var(--text-2); }

.content { flex: 1; overflow-y: auto; padding: 14px 24px 28px; }
</style>
