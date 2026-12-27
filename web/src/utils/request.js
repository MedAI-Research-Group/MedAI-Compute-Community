import axios from 'axios'
import { ElMessage } from 'element-plus'
import { useUserStore } from '@/pinia/modules/user'
import router from '@/router'

const service = axios.create({
  baseURL: import.meta.env.VITE_BASE_API || '/api',
  timeout: 45_000
})

service.interceptors.response.use(
  ({ data, config }) => {
    if (data?.code !== undefined && data.code !== 0 && !config.quiet) {
      ElMessage.error(data.msg || '操作失败')
    }
    return data
  },
  (error) => {
    if (axios.isCancel(error)) return Promise.reject(error)
    const status = error.response?.status
    const message = error.response?.data?.msg || (status === 403 ? '没有权限' : '请求失败，请重试')
    if (!error.config?.skipAuthRedirect && (status === 401 || error.response?.data?.code === 401)) {
      useUserStore().ClearStorage()
      if (router.currentRoute.value.name !== 'Login') router.replace({ name: 'Login' })
    }
    if (!error.config?.quiet) ElMessage.error(message)
    return { code: 7, msg: message }
  }
)
export default service

