import { computed, onBeforeUnmount, onMounted, ref, shallowReactive } from 'vue'
import service from '@/utils/request'
import { listQuotas } from '@/api/instance/computeQuota'
import { flattenMenu } from '@/router/menu'
import { useUserStore } from '@/pinia/modules/user'

export function useAccess() {
  const user = useUserStore()
  const names = computed(() => new Set(flattenMenu(user.menu).map(item => item.name)))
  return name => names.value.has(name)
}

export function quotaSources(allowed) {
  const sources = {}
  if (allowed('computeNode')) {
    sources.compute = ['计算配额', listQuotas]
    sources.system = ['系统盘', signal => service.get('/instance/systemDisk', { signal, quiet: true })]
  }
  if (allowed('workDirectories')) sources.storage = ['存储配额', signal => service.get('/instance/storageQuota', { signal, quiet: true })]
  return sources
}

// Each report can fail independently. Never mix an old account snapshot with a new one.
export function useReports(sources) {
  const reports = shallowReactive({})
  const errors = ref([])
  const loading = ref(false)
  const updated = ref()
  let request
  async function refresh() {
    request?.abort()
    request = new AbortController()
    const { signal } = request
    loading.value = true
    const entries = Object.entries(sources)
    const results = await Promise.allSettled(entries.map(async ([, [, get]]) => {
      const result = await get(signal)
      if (result.code !== 0 || result.data == null) throw new Error('读取失败')
      return result.data
    }))
    if (signal.aborted) return
    errors.value = []
    results.forEach((result, i) => {
      const [key, [label]] = entries[i]
      reports[key] = result.value
      if (result.status === 'rejected') errors.value.push(label)
    })
    updated.value = errors.value.length < entries.length ? new Date().toLocaleTimeString() : ''
    loading.value = false
  }
  onMounted(refresh)
  onBeforeUnmount(() => request?.abort())
  return { reports, errors, loading, updated, refresh }
}
