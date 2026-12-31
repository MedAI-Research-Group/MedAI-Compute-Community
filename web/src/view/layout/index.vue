<template>
  <div class="shell" :class="{ 'sidebar-collapsed': compact && !isMobile, 'mobile-nav-open': mobileNavOpen }">
    <aside id="workspace-nav" class="sidebar" :inert="isMobile && !mobileNavOpen">
      <div class="sidebar-brand">
        <router-link :to="{ name: 'dashboard' }" class="brand" aria-label="MedAI 算力平台" @click="closeMobileNav">
          <img :src="logo" alt="" class="medai-logo" />
          <span class="brand-label">
            <strong>MedAI 课题组</strong>
            <small>算力工作空间</small>
          </span>
        </router-link>
        <button v-if="isMobile" ref="closeNavButton" type="button" class="icon-button" aria-label="关闭侧栏" @click="closeMobileNav">
          <el-icon><Close /></el-icon>
        </button>
      </div>

      <nav aria-label="快捷导航">
        <section v-for="section in sections" :key="section.title" class="nav-section">
          <h2 v-if="section.title">{{ section.title }}</h2>
          <template v-for="item in section.items" :key="item.name">
            <div v-if="item.children.length" class="nav-group">
              <button
                type="button"
                class="nav-item"
                :class="{ active: isGroupActive(item) && !isExpanded(item.name) }"
                :aria-label="item.meta.title"
                :aria-expanded="isExpanded(item.name)"
                :title="item.meta.title"
                @click="toggleGroup(item.name)"
              >
                <el-icon><component :is="menuIcon(item.meta.icon)" /></el-icon>
                <span>{{ item.meta.title }}</span>
                <el-icon class="nav-chevron" :class="{ open: isExpanded(item.name) }"><ArrowDown /></el-icon>
              </button>
              <div v-show="isExpanded(item.name)" class="nav-children">
                <router-link
                  v-for="child in item.children"
                  :key="child.name"
                  :to="{ name: child.name }"
                  class="nav-item"
                  :aria-label="child.meta.title"
                  :title="child.meta.title"
                  @click="closeMobileNav"
                >
                  <el-icon><component :is="menuIcon(child.meta.icon)" /></el-icon>
                  <span>{{ child.meta.title }}</span>
                </router-link>
              </div>
            </div>
            <router-link
              v-else
              :to="{ name: item.name }"
              class="nav-item"
              :class="{ active: item.name === 'resources' && ['datasets', 'models'].includes(route.name) }"
              :aria-label="item.meta.title"
              :title="item.meta.title"
              @click="closeMobileNav"
            >
              <el-icon><component :is="menuIcon(item.meta.icon)" /></el-icon>
              <span>{{ item.meta.title }}</span>
            </router-link>
          </template>
        </section>
      </nav>

      <div class="sidebar-footer">
        <AccountMenu detailed :compact="compact && !isMobile" />
      </div>
    </aside>
    <button v-if="mobileNavOpen" type="button" class="nav-overlay" aria-label="关闭导航" tabindex="-1" @click="closeMobileNav"></button>

    <div class="workspace" :inert="mobileNavOpen">
      <header class="top-bar">
        <div class="breadcrumbs">
          <button
            ref="navToggle"
            type="button"
            class="icon-button"
            :aria-label="isMobile ? '打开主导航' : compact ? '展开侧栏' : '收起侧栏'"
            aria-controls="workspace-nav"
            :aria-expanded="isMobile ? mobileNavOpen : !compact"
            title="切换侧栏"
            @click="toggleSidebar"
          >
            <el-icon><Expand v-if="isMobile || compact" /><Fold v-else /></el-icon>
          </button>
          <span class="breadcrumb-divider" aria-hidden="true"></span>
          <span class="workspace-name">算力工作空间</span>
          <el-icon class="breadcrumb-chevron" aria-hidden="true"><ArrowRight /></el-icon>
          <router-link v-if="['models', 'datasets'].includes(route.name)" class="parent-link" aria-label="返回资源目录" :to="{ name: 'resources' }">资源库 /</router-link>
          <strong>{{ currentTitle }}</strong>
        </div>
        <div class="top-actions">
          <button type="button" class="search-trigger" aria-label="搜索页面" title="搜索页面" :aria-expanded="searchOpen" @click="openSearch">
            <el-icon><Search /></el-icon><span>搜索页面…</span><kbd>Ctrl K</kbd>
          </button>
          <router-link v-if="tasks.enabled" class="inbox-link" :to="{ name: 'inbox' }" title="待办中心" aria-label="待办中心">
            <el-icon><Checked /></el-icon><span>待办</span>
            <b v-if="tasks.count || tasks.errors.length">{{ tasks.count || '!' }}</b>
          </router-link>
          <Notices v-if="tasks.enabled" :key="user.userInfo.ID" />
          <button
            type="button"
            class="icon-button"
            aria-label="切换深浅主题"
            :title="appearance.dark ? '切换浅色主题' : '切换深色主题'"
            @click="appearance.dark = !appearance.dark"
          >
            <el-icon><Sunny v-if="appearance.dark" /><Moon v-else /></el-icon>
          </button>
        </div>
      </header>
      <main id="gva-base-load-dom" class="content">
        <div v-if="liveReview" class="review-notice" role="status">本地审阅 · 显示当前账号的线上数据，保存、删除、审批和实例操作已禁用。</div>
        <h1 v-if="showHeading" class="medai-page-title default-heading">{{ route.meta.title }}</h1>
        <router-view v-slot="{ Component }">
          <ResourceCatalog v-if="route.name === 'resources' || catalogDetail" ref="catalog" />
          <component v-if="route.name !== 'resources'" :is="Component" v-bind="catalogDetail ? { catalogDetail: true } : {}" />
        </router-view>
      </main>
    </div>

    <el-dialog v-model="searchOpen" title="搜索页面" width="min(460px, 92vw)" append-to-body @opened="searchInput?.focus()">
      <el-input
        ref="searchInput"
        v-model.trim="searchQuery"
        :prefix-icon="Search"
        placeholder="输入页面名称"
        aria-label="页面名称"
        clearable
        @keydown.enter.prevent="openFirstResult"
      />
      <ul v-if="searchResults.length" class="search-results" aria-label="搜索结果">
        <li v-for="item in searchResults" :key="item.name">
          <router-link :to="{ name: item.name }" class="nav-item" @click="searchOpen = false">
            <el-icon><component :is="menuIcon(item.meta.icon)" /></el-icon>
            <span>{{ item.meta.title }}</span>
          </router-link>
        </li>
      </ul>
      <p v-else class="no-results" role="status">没有匹配的页面</p>
    </el-dialog>
  </div>
</template>

<script setup>
import { computed, defineAsyncComponent, nextTick, ref, watch } from 'vue'
import { useEventListener, useMediaQuery, useStorage } from '@vueuse/core'
import {
  Box, Checked, Coin, Connection, Cpu, DataLine, Document, Files, Folder, FolderOpened, Grid, List, Odometer, Search, Setting, Switch, User
} from '@element-plus/icons-vue'
import { useRoute, useRouter } from 'vue-router'
import logo from '@/assets/medai-logo.png'
import { useAppearanceStore } from '@/pinia/modules/appearance'
import { useUserStore } from '@/pinia/modules/user'
import { displayMenu, findPages, flattenMenu, menuSections } from '@/router/menu'
import { provideTasks } from '@/view/workbench/useTasks'
import Notices from '@/view/instance/instance/Notices.vue'
import AccountMenu from './accountMenu.vue'

const user = useUserStore()
const appearance = useAppearanceStore()
const route = useRoute()
const router = useRouter()
const compact = useStorage('medai-bento-sidebar-compact', false)
const isMobile = useMediaQuery('(max-width: 620px)')
const mobileNavOpen = ref(false)
const navToggle = ref(null)
const closeNavButton = ref(null)
const expandedGroups = ref({ hostSystem: false })
const searchOpen = ref(false)
const searchInput = ref(null)
const searchQuery = ref('')

const tasks = provideTasks()
const ResourceCatalog = defineAsyncComponent(() => import('../resources/index.vue'))
const catalog = ref()
const catalogDetail = ref(false)
// Only an in-place visit from the catalog has a list to return to. Deep links still work on their own.
watch(() => route.name, (name, from) => {
  const returning = catalogDetail.value && name === 'resources'
  catalogDetail.value = from === 'resources' && ['datasets', 'models'].includes(name) && !!route.query.versionId
  if (returning) nextTick(() => catalog.value?.refresh())
})
const menuIcons = { Box, Checked, Coin, Connection, Cpu, DataLine, Document, Files, Folder, FolderOpened, Grid, List, Odometer, Setting, Switch, User }
const pagesWithoutHeading = new Set(['computeNode', 'productSpec', 'imageRegistry', 'usersAccess'])
const liveReview = import.meta.env.DEV && import.meta.env.MODE === 'review'
const showHeading = computed(() => pagesWithoutHeading.has(route.name))
const navigation = computed(() => displayMenu(user.menu || []))
const currentTitle = computed(() => flattenMenu(navigation.value).find(item => item.name === route.name)?.meta.title || route.meta.title)
const sections = computed(() => menuSections(navigation.value))
const searchResults = computed(() => findPages(navigation.value, searchQuery.value))

function menuIcon(name) {
  if (name === 'Sort') return Switch
  return Object.hasOwn(menuIcons, name) ? menuIcons[name] : Grid
}

function isExpanded(name) {
  return expandedGroups.value[name] !== false
}

function toggleGroup(name) {
  expandedGroups.value = { ...expandedGroups.value, [name]: !isExpanded(name) }
}

function isGroupActive(item) {
  return item.children.some((child) => child.name === route.name)
}

async function closeMobileNav() {
  if (!mobileNavOpen.value) return
  mobileNavOpen.value = false
  await nextTick()
  navToggle.value?.focus()
}

async function toggleSidebar() {
  if (!isMobile.value) {
    compact.value = !compact.value
  } else if (mobileNavOpen.value) {
    await closeMobileNav()
  } else {
    mobileNavOpen.value = true
    await nextTick()
    closeNavButton.value?.focus()
  }
}

async function openSearch() {
  await closeMobileNav()
  searchQuery.value = ''
  searchOpen.value = true
}

function openFirstResult() {
  const item = searchResults.value[0]
  if (!item) return
  searchOpen.value = false
  router.push({ name: item.name })
}

watch(isMobile, (mobile) => {
  if (!mobile) mobileNavOpen.value = false
})

watch(
  () => [route.name, navigation.value],
  () => {
    for (const item of navigation.value) {
      if (item.children.length && isGroupActive(item) && !isExpanded(item.name)) {
        expandedGroups.value = { ...expandedGroups.value, [item.name]: true }
      }
    }
  },
  { immediate: true }
)

useEventListener(window, 'keydown', (event) => {
  if (event.key === 'Escape' && mobileNavOpen.value) closeMobileNav()
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
    event.preventDefault()
    openSearch()
  }
})
</script>

<style scoped>
.review-notice { font-size: 13px; color: var(--medai-muted); margin-bottom: 16px; line-height: 1.6; }
.shell {
  --sidebar-width: 248px;
  min-height: 100dvh;
  display: flow-root;
  background: var(--medai-canvas);
}

.shell.sidebar-collapsed { --sidebar-width: 72px; }

.sidebar {
  position: fixed;
  inset: 0 auto 0 0;
  z-index: 40;
  width: var(--sidebar-width);
  padding: 20px 12px 12px;
  display: flex;
  flex-direction: column;
  background: var(--medai-sidebar);
  border-right: 1px solid var(--medai-rule);
  transition: width 200ms linear, transform 200ms ease;
}

.sidebar-brand {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  flex-shrink: 0;
  min-height: 72px;
  padding: 4px 6px 24px;
}

.brand {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  color: var(--medai-text);
  white-space: nowrap;
}

.brand-label { overflow: hidden; }
.brand-label strong { display: block; font-size: 14px; font-weight: 650; }
.brand-label small { display: block; margin-top: 2px; color: var(--medai-muted); font-size: 11px; }

.sidebar nav { flex: 1; padding-bottom: 8px; overflow: auto; scrollbar-width: thin; }
.nav-section h2 { margin: 0; padding: 15px 12px 7px; color: var(--medai-muted); font-size: 12px; font-weight: 500; }

.nav-item {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-height: 40px;
  margin: 4px 0;
  padding: 8px 14px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--medai-muted);
  cursor: pointer;
  text-align: left;
  white-space: nowrap;
}

.nav-item > span { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.nav-item :deep(.el-icon) { flex: none; font-size: 17px; }
.nav-item:hover, .nav-item:focus-visible { background: var(--medai-secondary); color: var(--medai-text); }
.nav-item.router-link-active :deep(.el-icon), .nav-item.active :deep(.el-icon) { color: var(--medai-primary); }
.nav-item.router-link-active, .nav-item.active { background: var(--medai-selected); color: var(--medai-text); font-weight: 600; }
.nav-children { margin-left: 22px; padding-left: 6px; border-left: 1px solid var(--medai-border); }
.nav-children .nav-item { min-height: 34px; padding-block: 6px; font-size: 13px; }
.nav-chevron { margin-left: auto; color: var(--medai-muted); transition: transform 150ms ease; }
.nav-item :deep(.nav-chevron) { font-size: 12px; }
.nav-chevron.open { transform: rotate(180deg); }

.sidebar-footer { padding: 12px 4px 0; border-top: 1px solid var(--medai-border); }
.sidebar-footer :deep(.el-dropdown) { display: block; }
.sidebar-collapsed :is(.brand-label, .nav-section h2, .nav-item > span, .nav-chevron) { display: none; }
.sidebar-collapsed .nav-children { margin: 0; padding: 0; border: 0; }
.sidebar-collapsed .nav-item { justify-content: center; padding-inline: 0; }

.workspace {
  min-width: 0;
  min-height: 100dvh;
  margin-left: var(--sidebar-width);
  transition: margin-left 200ms linear;
}

.top-bar {
  position: sticky;
  top: 0;
  z-index: 20;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  height: 58px;
  padding: 0 28px;
  border-bottom: 1px solid var(--medai-rule);
  background: var(--medai-canvas);
}

.breadcrumbs, .top-actions { display: flex; align-items: center; gap: 10px; }
.breadcrumbs { min-width: 0; font-size: 12px; }
.breadcrumbs strong { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 550; }
.breadcrumb-divider { flex: none; width: 1px; height: 16px; background: var(--medai-border); }
.workspace-name, .breadcrumb-chevron { flex: none; color: var(--medai-muted); }
.top-actions { flex: none; }

.icon-button {
  flex: none;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: none;
  color: var(--medai-text);
  font-size: 17px;
  cursor: pointer;
}

.icon-button:hover, .search-trigger:hover { background: var(--medai-secondary); }
.search-trigger {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
  padding: 0 8px;
  border: 1px solid var(--medai-input);
  border-radius: 8px;
  background: color-mix(in srgb, var(--medai-secondary) 30%, var(--medai-canvas));
  color: var(--medai-muted);
  font-size: 12px;
  cursor: pointer;
}

.search-trigger span { min-width: 100px; text-align: left; }
.search-trigger kbd { color: inherit; font-size: 10px; }
.search-results { max-height: 44dvh; margin: 8px 0 0; padding: 0; overflow: auto; list-style: none; }
.search-results .nav-item { padding-inline: 8px; }
.no-results { margin: 12px 0 0; color: var(--medai-muted); }

.content { min-width: 0; max-width: 1200px; margin-inline: auto; padding: 26px 28px 36px; }
.default-heading { margin-bottom: 24px; }
.parent-link { color: var(--medai-muted); white-space: nowrap; }
.inbox-link { display: inline-flex; gap: 6px; align-items: center; padding: 5px 8px; border-radius: 7px; color: var(--medai-text); font-size: 13px; }
.inbox-link:hover, .inbox-link.router-link-active { background: var(--medai-secondary); }
.inbox-link .el-icon { font-size: 17px; }
.inbox-link b { font-size: 11px; color: white; background: #c03943; border-radius: 12px; padding: 1px 6px; }
@media (max-width: 740px) {
  .inbox-link span, .parent-link { display: none; }
  .inbox-link { gap: 2px; padding: 4px; }
}

@media (min-width: 621px) and (max-width: 1150px) {
  .shell:not(.sidebar-collapsed) { --sidebar-width: clamp(154px, 21.5vw, 230px); }
  .sidebar { padding: 16px 9px 12px; }
  .sidebar-brand { padding: 4px 3px 16px; min-height: 62px; }
  .brand { gap: 8px; }
  .brand-label strong, .nav-item { font-size: 13px; }
}
@media (max-width: 900px) {
  .content { padding: 18px 16px 24px; }
  .top-bar { padding-inline: 16px; height: 52px; }
}

@media (max-width: 620px) {
  .sidebar { transform: translateX(-100%); }
  .mobile-nav-open .sidebar { transform: translateX(0); }
  .sidebar[inert] { pointer-events: none; }
  .nav-overlay {
    position: fixed;
    inset: 0;
    z-index: 35;
    width: 100%;
    border: 0;
    background: #0006;
    backdrop-filter: blur(2px);
  }

  .workspace { margin: 0; }
  .top-bar { height: 52px; padding-inline: 12px; }
  .content { padding: 18px 12px; }
  .default-heading { margin-bottom: 20px; }
}

@media (max-width: 740px) {
  .workspace-name, .breadcrumb-chevron, .search-trigger :is(span, kbd) { display: none; }
  .top-bar { gap: 8px; }
  .top-actions, .breadcrumbs { gap: 6px; }
  .search-trigger { padding-inline: 8px; }
}

@media (prefers-reduced-motion: reduce) {
  .sidebar, .workspace, .nav-chevron { transition: none; }
}
</style>

