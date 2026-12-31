import { createRouter, createWebHashHistory } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useUserStore } from '@/pinia/modules/user'
import { flattenMenu } from './menu'

const pages = [
  { name: 'gpuAdmin', title: 'GPU 管理', adminOnly: true, component: () => import('@/view/admin/GpuAdmin.vue') },
  { name: 'quotaAdmin', title: '配额管理', adminOnly: true, component: () => import('@/view/admin/QuotaAdmin.vue') },
  { name: 'opsOverview', title: '运维总览', systemPath: 'overview', component: () => import('@/view/admin/OpsOverview.vue') },
  { name: 'dashboard', title: '工作台', component: () => import('@/view/dashboard/index.vue') },
  { name: 'instance', title: '开发环境', component: () => import('@/view/instance/instance/instance.vue') },
  { name: 'inbox', title: '待办中心', component: () => import('@/view/workbench/Inbox.vue') },
  { name: 'capacity', title: '算力与配额', component: () => import('@/view/workbench/Capacity.vue') },
  { name: 'workDirectories', title: '工作目录', component: () => import('@/view/workDirectories/index.vue') },
  { name: 'computeNode', title: '算力节点', component: () => import('@/view/computenode/computeNode/computeNode.vue') },
  { name: 'productSpec', title: '产品规格', component: () => import('@/view/product/productSpec/productSpec.vue') },
  { name: 'imageRegistry', title: '镜像库', component: () => import('@/view/imageregistry/imageRegistry/imageRegistry.vue') },
  { name: 'usersAccess', title: '用户与权限', component: () => import('@/view/superAdmin/usersAccess.vue') },
  { name: 'transfers', title: '传输中心', component: () => import('@/view/transfers/index.vue') },
  { name: 'resources', title: '资源库', component: () => import('@/view/resources/index.vue') },
  { name: 'datasets', title: '数据集', component: () => import('@/view/datasets/index.vue') },
  { name: 'models', title: '模型库', component: () => import('@/view/models/index.vue') },
  { name: 'hostFiles', title: '主机文件', systemPath: 'files', component: () => import('@/view/hostSystem/files.vue') },
  { name: 'hostMonitor', title: '主机监控', systemPath: 'monitor', component: () => import('@/view/hostSystem/monitor.vue') },
  { name: 'hostProcesses', title: '进程管理', systemPath: 'processes', component: () => import('@/view/hostSystem/processes.vue') },
  { name: 'hostSsh', title: 'SSH 管理', systemPath: 'ssh', component: () => import('@/view/hostSystem/ssh.vue') },
  { name: 'hostAudit', title: '操作审计', systemPath: 'audit', component: () => import('@/view/hostSystem/audit.vue') },
  { name: 'hostDisk', title: '存储管理', systemPath: 'disk', component: () => import('@/view/hostSystem/disk.vue') },
  { name: 'portForward', title: '网络与端口', systemPath: 'portForward', component: () => import('@/plugin/portforward/view/portForward.vue') },
  { name: 'person', title: '个人信息', component: () => import('@/view/person/person.vue') }
]

const router = createRouter({
  history: createWebHashHistory(),
  routes: [
    { path: '/', redirect: { name: 'dashboard' } },
    { path: '/sso', name: 'SSO', component: () => import('@/view/sso/index.vue'), meta: { title: '免登' } },
    { path: '/login', name: 'Login', component: () => import('@/view/login/index.vue'), meta: { title: '登录' } },
    {
      path: '/layout', component: () => import('@/view/layout/index.vue'), redirect: { name: 'dashboard' },
      children: [
        ...pages.map(({ name, title, component, systemPath, adminOnly }) => ({
          path: name, name, component, meta: { title, adminOnly: Boolean(adminOnly || systemPath) },
          ...(systemPath ? { alias: 'hostSystem/' + systemPath } : {})
        })),
        { path: 'hostSystem', redirect: { name: 'opsOverview' } }
      ]
    },
    { path: '/:pathMatch(.*)*', redirect: { name: 'dashboard' } }
  ]
})

router.beforeEach(async (to) => {
  if (to.name === 'SSO') return true
  const user = useUserStore()
  if (to.name === 'Login' && user.restoreFailed) return true
  if (!await user.restore()) {
    if (to.name === 'Login') return true
    user.rememberTarget(to)
    return { name: 'Login' }
  }
  if (to.name === 'Login') return user.takeTarget()
  if (user.isAdmin && to.name === 'person') return true
  const authorized = new Set(flattenMenu(user.menu).map((item) => item.name))
  const allowed = authorized.has(to.name) && (!to.meta.adminOnly || user.isAdmin) &&
    (!['inbox', 'capacity'].includes(to.name) || user.canUsePersonalTools)
  if (allowed) return true
  if (to.name === 'dashboard') {
    user.ClearStorage()
    return { name: 'Login' }
  }
  ElMessage.warning('没有权限访问此页面')
  const landing = pages.find((page) => authorized.has(page.name) && (!(page.systemPath || page.adminOnly) || user.isAdmin))
  return { name: landing?.name || 'dashboard' }
})

// Tabs can outlive the hashed route bundles they started with. Never reload
// without consent: the current view may contain edits or a live terminal.
let askingToReload = false
router.onError((error, to) => {
  const loadFailure = /failed to fetch dynamically imported module|importing a module script failed|error loading dynamically imported module|unable to preload css/i
  if (!loadFailure.test(error?.message)) {
    console.error(error)
    return
  }
  if (askingToReload) return
  askingToReload = true
  ElMessageBox.confirm('网站可能已更新，或网络连接暂时中断。刷新会丢失未保存的内容，请先保存再继续。', '页面资源加载失败', {
    confirmButtonText: '刷新并打开',
    cancelButtonText: '暂不刷新',
    type: 'warning'
  }).then(() => {
    // A failed hash navigation has not committed the intended URL yet.
    window.history.replaceState(window.history.state, '', '#' + to.fullPath)
    window.location.reload()
  }, () => {}).finally(() => { askingToReload = false })
})

router.afterEach((to) => {
  document.title = to.meta.title ? to.meta.title + ' · MedAI 算力平台' : 'MedAI 算力平台'
})

export default router

