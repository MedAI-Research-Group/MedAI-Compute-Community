import { computed, onBeforeUnmount, provide, reactive, watch } from 'vue'
import { useRoute } from 'vue-router'
import service from '@/utils/request'
import { getResourceApprovals } from '@/api/resources'
import { getDatasetLibrary } from '@/api/instance/datasetLibrary'
import { listModels } from '@/api/modelLibrary'
import { useUserStore } from '@/pinia/modules/user'
import { flattenMenu } from '@/router/menu'
import { approvalItems, grantItems, publicationItems, transferItems } from './tasks'

export const taskContext = Symbol('workbench')

export function provideTasks() {
  const user = useUserStore()
  const route = useRoute()
  const authorized = computed(() => new Set(flattenMenu(user.menu).map(item => item.name)))
  const enabled = computed(() => user.canUsePersonalTools && authorized.value.has('inbox'))
  const groups = reactive({})
  const items = computed(() => Object.values(groups).flatMap(source => source.items)
    .sort((a, b) => (Date.parse(a.submitted) || 0) - (Date.parse(b.submitted) || 0)))
  const errors = computed(() => Object.keys(groups).filter(key => groups[key].error))
  const busy = computed(() => Object.values(groups).some(source => source.loading))
  const count = computed(() => items.value.filter(item => item.group !== 'mine').length)
  let controller
  function reset() {
    controller?.abort()
    Object.keys(groups).forEach(key => delete groups[key])
  }
  function refresh() {
    controller?.abort()
    if (!enabled.value) return reset()
    controller = new AbortController()
    const { signal } = controller
    const actor = user.userInfo.ID
    const admin = user.isAdmin
    const get = url => service.get('/instance/' + url, { signal, quiet: true })
    async function load(label, request, map) {
      groups[label] = { items: groups[label]?.items || [], loading: true }
      try {
        const response = await request()
        if (signal.aborted || !groups[label]) return
        if (response.code !== 0) throw new Error()
        groups[label] = { items: map(response.data) }
      } catch {
        if (!signal.aborted && groups[label]) groups[label] = { items: [], error: true }
      }
    }
    if (admin) load('资源审批', () => getResourceApprovals(signal), approvalItems)
    if (route.name === 'inbox') {
      if (authorized.value.has('datasets')) load('我的数据集申请', () => getDatasetLibrary('private', signal), data => publicationItems('dataset', data))
      if (authorized.value.has('models')) load('我的模型申请', () => listModels(signal), data => publicationItems('model', data))
    }
    if (user.canManageInstances || user.canCreateInstances) {
      load('多卡额度', () => get('gpuGrant'), data => grantItems(data, actor))
    }
    if (authorized.value.has('transfers')) {
      load('传输任务', () => get('transfers'), data => transferItems(data.jobs || [], actor, admin))
    }
  }
  watch([enabled, () => user.userInfo.ID, () => user.userInfo.authorityId], () => {
    reset()
    refresh()
  }, { immediate: true })
  watch(() => route.name, (name, from) => {
    if (['dashboard', 'inbox'].includes(name)) refresh()
    else if (from === 'inbox') {
      delete groups['我的数据集申请']
      delete groups['我的模型申请']
    }
  })
  onBeforeUnmount(reset)
  const state = reactive({ enabled, items, errors, busy, count, refresh })
  provide(taskContext, state)
  return state
}
