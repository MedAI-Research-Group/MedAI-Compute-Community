import service from '@/utils/request'

const url = '/instance/computeQuota'
export const getQuota = signal => service({ url, method: 'get', params: { mine: true }, signal, quiet: true })
export const listQuotas = signal => service({ url, method: 'get', signal, quiet: !!signal })
export const updateQuota = (ownerId, limit) => service({ url, method: 'put', data: { ownerId, limit } })

export function quotaFields(hasGPU) {
  const fields = [['instances', '实例总数'], ['running', '同时运行'], ['cpu', 'CPU 核数'], ['memoryGiB', '内存 GiB']]
  if (hasGPU) fields.push(['gpu', 'GPU 张数'])
  return fields
}
