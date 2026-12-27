import axios from 'axios'
import { ElMessage } from 'element-plus'
import { useUserStore } from '@/pinia/modules/user'
import router from '@/router'

const service = axios.create({
  baseURL: import.meta.env.VITE_BASE_API || '/api',
  timeout: 45_000
})

function expireSession(config) {
  if (config?.skipAuthRedirect) return
  const user = useUserStore()
  const route = router.currentRoute.value
  user.ClearStorage()
  if (route.path.startsWith('/layout/')) {
    user.rememberTarget(route)
    router.replace({ name: 'Login' })
  }
}

service.interceptors.response.use(
  ({ data, config }) => {
    if (data?.code === 401) expireSession(config)
    if (data?.code !== undefined && data.code !== 0 && !config.quiet) {
      ElMessage.error(data.msg || '操作失败')
    }
    return data
  },
  (error) => {
    if (axios.isCancel(error)) return Promise.reject(error)
    const status = error.response?.status
    const message = error.response?.data?.msg || (status === 403 ? '没有权限' : '请求失败，请重试')
    if (status === 401 || error.response?.data?.code === 401) expireSession(error.config)
    if (!error.config?.quiet) ElMessage.error(message)
    return { code: 7, msg: message }
  }
)
export default service

