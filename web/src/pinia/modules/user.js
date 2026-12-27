import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { exchangeSSO, getUserInfo, login } from '@/api/user'
import { jsonInBlacklist } from '@/api/jwt'
import { asyncMenu } from '@/api/menu'

const sessionMarker = 'medai-tianqi-session'

export const useUserStore = defineStore('user', () => {
  const userInfo = ref({})
  const menu = ref([])
  const isAdmin = computed(() => userInfo.value.authorityId === 888)
  const isMember = computed(() => [9001, 9002].includes(userInfo.value.authorityId))
  const isSelfServiceMember = computed(() => userInfo.value.authorityId === 9002 && userInfo.value.computeRole === 'member')
  const isReadOnly = computed(() => isMember.value && !isSelfServiceMember.value)
  // Gate each operation separately as its server-side safeguards become available.
  const canManageInstances = computed(() => isAdmin.value || (isSelfServiceMember.value && userInfo.value.canManageInstances === true))
  const canCreateInstances = computed(() => isAdmin.value || (isSelfServiceMember.value && userInfo.value.canCreateInstances === true))

  function ResetUserInfo(fields = {}) {
    userInfo.value = { ...userInfo.value, ...fields }
  }

  function ClearStorage() {
    userInfo.value = {}
    menu.value = []
    localStorage.removeItem(sessionMarker)
  }

  async function GetUserInfo() {
    const response = await getUserInfo()
    if (response.code === 0) userInfo.value = response.data.userInfo
    return response
  }

  async function loadMenu() {
    const response = await asyncMenu()
    if (response.code !== 0) return false
    menu.value = (response.data.menus || []).filter((item) => !item.hidden)
    return true
  }

  async function restore() {
    if (userInfo.value.ID && menu.value.length) return true
    if (!localStorage.getItem(sessionMarker)) return false
    const response = await GetUserInfo()
    if (response.code === 0 && await loadMenu()) return true
    ClearStorage()
    return false
  }

  async function acceptLogin(user) {
    userInfo.value = user
    if (!await loadMenu()) {
      ClearStorage()
      return false
    }
    localStorage.setItem(sessionMarker, userInfo.value.uuid + ':' + Date.now())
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
    await jsonInBlacklist()
    ClearStorage()
  }

  window.addEventListener('storage', (event) => {
    if (event.key === sessionMarker) window.location.reload()
  })

  return { userInfo, menu, isAdmin, isMember, isSelfServiceMember, isReadOnly, canManageInstances, canCreateInstances, ResetUserInfo, ClearStorage, GetUserInfo, restore, LoginIn, ExchangeSSO, LoginOut }
})

