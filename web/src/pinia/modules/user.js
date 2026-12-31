import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { exchangeSSO, getUserInfo, login } from '@/api/user'
import { jsonInBlacklist } from '@/api/jwt'
import { asyncMenu } from '@/api/menu'
import { workspaceMenu } from '@/router/menu'

const sessionMarker = 'medai-tianqi-session'

export const useUserStore = defineStore('user', () => {
  const userInfo = ref({})
  const menu = ref([])
  const restoreFailed = ref(false)
  // Save only an already matched internal route, scoped to this tab.
  let destination
  function rememberTarget(route) {
    if (route.name && route.path.startsWith('/layout/')) {
      destination = { name: route.name, query: route.query, hash: route.hash }
    }
  }

  function takeTarget() {
    const target = destination || { name: 'dashboard' }
    destination = undefined
    return target
  }

  function resetView() {
    userInfo.value = {}
    menu.value = []
    restoreFailed.value = Boolean(localStorage.getItem(sessionMarker))
  }
  const isAdmin = computed(() => userInfo.value.authorityId === 888)
  const isMember = computed(() => [9001, 9002].includes(userInfo.value.authorityId))
  const isSelfServiceMember = computed(() => userInfo.value.authorityId === 9002 && userInfo.value.computeRole === 'member')
  const isReadOnly = computed(() => isMember.value && !isSelfServiceMember.value)
  const canUsePersonalTools = computed(() => Boolean(userInfo.value.ID) && (isAdmin.value || isSelfServiceMember.value))
  // Gate each operation separately as its server-side safeguards become available.
  const canManageInstances = computed(() => isAdmin.value || (isSelfServiceMember.value && userInfo.value.canManageInstances === true))
  const canCreateInstances = computed(() => isAdmin.value || (isSelfServiceMember.value && userInfo.value.canCreateInstances === true))

  function ResetUserInfo(fields = {}) {
    userInfo.value = { ...userInfo.value, ...fields }
  }

  function ClearStorage() {
    localStorage.removeItem(sessionMarker)
    resetView()
  }

  async function GetUserInfo() {
    const response = await getUserInfo()
    if (response.code === 0) userInfo.value = response.data.userInfo
    return response
  }

  async function loadMenu() {
    const response = await asyncMenu()
    if (response.code !== 0) return false
    menu.value = workspaceMenu(response.data.menus || [], canUsePersonalTools.value, isAdmin.value)
    return true
  }

  async function restore() {
    if (userInfo.value.ID && menu.value.length) return true
    restoreFailed.value = false
    if (!localStorage.getItem(sessionMarker)) return false
    const response = await GetUserInfo()
    if (response.code === 0 && await loadMenu()) return true
    resetView()
    return false
  }

  async function acceptLogin(user) {
    userInfo.value = user
    localStorage.setItem(sessionMarker, user.uuid + ':' + Date.now())
    restoreFailed.value = false
    if (!await loadMenu()) {
      resetView()
      return false
    }
    return true
  }

  async function LoginIn(credentials) {
    const response = await login(credentials)
    return response.code === 0 && acceptLogin(response.data.user)
  }

  async function ExchangeSSO(code) {
    const hadSession = !!localStorage.getItem(sessionMarker)
    ClearStorage()
    // The previous HttpOnly cookie can only be removed by the server.
    if (hadSession) await jsonInBlacklist({ quiet: true })
    if (typeof code !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(code)) {
      throw new Error('免登链接无效、已过期或已使用，请从 MedAI-Pulse 重新打开算力平台。')
    }
    const response = await exchangeSSO(code)
    if (response.code !== 0) throw new Error(response.msg)
    try {
      // Confirm which account the browser actually sends with protected requests.
      const session = await getUserInfo()
      const current = session.data?.userInfo
      const expected = response.data?.user
      if (session.code !== 0 || !current?.uuid || current.uuid !== expected?.uuid || current.ID !== expected.ID) {
        throw new Error('无法确认当前算力账号，请重新登录。')
      }
      if (!await acceptLogin(current)) throw new Error('暂时无法加载算力菜单，请重试。')
    } catch (error) {
      ClearStorage()
      await jsonInBlacklist({ quiet: true })
      throw error
    }
  }

  async function LoginOut() {
    destination = undefined
    await jsonInBlacklist()
    ClearStorage()
  }

  window.addEventListener('storage', (event) => {
    if (event.key === sessionMarker) window.location.reload()
  })

  return { userInfo, menu, restoreFailed, rememberTarget, takeTarget, isAdmin, isMember, isSelfServiceMember, isReadOnly, canUsePersonalTools, canManageInstances, canCreateInstances, ResetUserInfo, ClearStorage, GetUserInfo, restore, LoginIn, ExchangeSSO, LoginOut }
})

