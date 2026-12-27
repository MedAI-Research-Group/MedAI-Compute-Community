import service from '@/utils/request'

export function getHostMetrics(signal) {
  return service.get('/system/hostMetrics', { signal, quiet: true, timeout: 4500 })
}

export function getMemberContainers(signal) {
  return service.get('/hostSystem/memberContainers', { signal, quiet: true, timeout: 4500 })
}

