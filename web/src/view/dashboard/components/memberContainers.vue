<template>
  <section class="medai-card member-board" aria-labelledby="member-containers-title">
    <GPUPower ref="power" @refresh="refresh(true)" />
    <div class="board-heading">
      <div>
        <h2 id="member-containers-title">成员算力看板</h2>
        <p class="muted">点击成员查看容器。确认停止后释放 CPU、内存和 GPU，状态未确认时继续预留。</p>
      </div>
      <div class="refresh-controls">
        <span class="muted" :class="{ warning: failed }" role="status">
          {{ failed ? '更新失败' : updatedAt ? '更新于 ' + timeFormat.format(updatedAt) : '等待更新' }}
        </span>
        <el-button size="small" :loading="loading" @click="refresh()">刷新</el-button>
      </div>
    </div>

    <el-alert v-for="[id, message] in operationErrors" :key="id" type="error" :title="message" @close="operationErrors.delete(id)" />
    <div class="filters">
      <el-input v-model="search" clearable placeholder="搜索成员或容器" aria-label="搜索成员或容器" />
      <el-checkbox v-model="runningOnly">仅看运行中</el-checkbox>
    </div>

    <div v-if="!containers" class="board-empty" role="status">
      {{ failed ? '暂时无法读取容器列表，请刷新重试' : '正在读取容器列表…' }}
    </div>
    <div v-else-if="!visibleMembers.length" class="board-empty" role="status">
      {{ containers.length ? '没有符合筛选条件的容器' : '暂无已登记的容器' }}
    </div>
    <div v-else class="table-scroll">
      <table>
        <thead>
          <tr>
            <th scope="col">成员 / 容器</th>
            <th scope="col">状态</th>
            <th scope="col">CPU 用量</th>
            <th scope="col">内存用量</th>
            <th scope="col">GPU 分配</th>
            <th scope="col">操作</th>
          </tr>
        </thead>
        <tbody v-for="member in visibleMembers" :key="member.id">
          <tr class="member-row">
            <th scope="row">
              <button class="member-toggle" type="button" :aria-expanded="isExpanded(member)" @click="toggle(member)">
                <el-icon class="chevron" aria-hidden="true"><ArrowRight /></el-icon>
                <span>
                  {{ member.name }}
                  <small v-if="member.username && member.username !== member.name">{{ member.username }}</small>
                </span>
              </button>
            </th>
            <td>
              <span :class="['badge', { running: member.running > 0 }]">{{ member.running }} / {{ member.instances.length }} 运行中</span>
              <small v-if="member.sampled < member.active">{{ member.sampled }} / {{ member.active }} 已采样</small>
            </td>
            <td>
              <strong>{{ formatUnits(member.cpu, ' 核') }}</strong>
              <small>预留 {{ formatUnits(member.reservedCPU, ' 核', member.incompleteReservation) }}</small>
            </td>
            <td>
              <strong>{{ displayBytes(member.memory) }}</strong>
              <small>预留 {{ formatUnits(member.reservedMemory, ' GiB', member.incompleteReservation) }}</small>
            </td>
            <td>
              <strong>{{ formatUnits(member.runningGPU, ' 张', member.incompleteRunningGPU) }}</strong> 运行中
              <small>预留 {{ formatUnits(member.reservedGPU, ' 张', member.incompleteReservation) }}</small>
            </td>
            <td></td>
          </tr>
          <template v-if="isExpanded(member)">
            <tr v-for="instance in member.visibleInstances" :key="instance.id" class="instance-row">
              <th scope="row">
                {{ containerName(instance) }}
                <small>{{ instance.node ? instance.node + ' · ' : '' }}#{{ instance.id }}</small>
              </th>
              <td><span :class="['badge', { running: instance.status === 'running' }]">{{ statusLabels[instance.status] || '状态未知' }}</span></td>
              <td :title="sampleTime(instance)">
                {{ formatUnits(instance.usage?.cpuCores, ' 核') }}
                <small>预留 {{ formatUnits(instance.reservation?.cpuCores, ' 核') }}</small>
              </td>
              <td :title="sampleTime(instance)">
                {{ displayBytes(instance.usage?.memoryBytes) }}
                <small>预留 {{ formatUnits(instance.reservation?.memoryGiB, ' GiB') }}</small>
              </td>
              <td>
                {{ formatUnits(instance.reservation?.gpuCount, ' 张') }}
                <small v-if="instance.reservation?.gpuCount">{{ gpuDetails(instance.reservation) }}</small>
              </td>
              <td class="row-actions">
                <span v-if="pending.has(instance.id)" class="muted" role="status">{{ pending.get(instance.id) }}</span>
                <template v-else-if="availableActions(instance).length">
                  <el-button
                    v-for="action in availableActions(instance)" :key="action" link
                    :type="action === 'stop' ? 'danger' : 'primary'" :disabled="failed"
                    :aria-label="actions[action].label + ' ' + containerName(instance)"
                    @click="operate(instance.id, action)"
                  >{{ actions[action].label }}</el-button>
                </template>
                <span v-else class="muted">—</span>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, onUnmounted, reactive, ref, shallowRef, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { getMemberContainers } from '@/api/hostMetrics'
import { findInstance, restartContainer, startContainer, stopContainer } from '@/api/instance/instance'
import GPUPower from '@/view/instance/instance/GPUPower.vue'
import { displayBytes } from '@/utils/hostFormat'

const statusLabels = {
  running: '运行中', paused: '已暂停', exited: '已停止', stopped: '已停止',
  starting: '启动中', stopping: '停止中', created: '已创建', creating: '创建中', restarting: '重启中', removing: '移除中',
  failed: '创建失败', dead: '异常'
}
const actions = {
  start: { label: '启动', request: startContainer },
  stop: { label: '停止', request: stopContainer },
  restart: { label: '重启', request: restartContainer }
}
const timeFormat = new Intl.DateTimeFormat('zh-CN', { timeStyle: 'medium', hour12: false })
const numberFormat = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })
const search = ref('')
const runningOnly = ref(false)
const containers = shallowRef(null)
const updatedAt = ref(null)
const failed = ref(false)
const loading = ref(false)
const expanded = reactive(new Map())
const operationErrors = reactive(new Map())
const pending = reactive(new Map())
const power = ref()
let currentRequest
let timer
let active = false

const searchTerm = computed(() => search.value.trim().toLocaleLowerCase())
const members = computed(() => {
  const byOwner = new Map()
  for (const instance of containers.value || []) {
    if (!byOwner.has(instance.userId)) {
      byOwner.set(instance.userId, {
        id: instance.userId,
        username: instance.username,
        name: instance.nickname || instance.username || (instance.userId ? '成员 #' + instance.userId : '未登记成员'),
        instances: []
      })
    }
    byOwner.get(instance.userId).instances.push(instance)
  }
  return Array.from(byOwner.values(), summarize).sort((a, b) => b.running - a.running || a.name.localeCompare(b.name, 'zh-CN'))
})
const visibleMembers = computed(() => members.value.map((member) => {
  const matchesMember = [member.name, member.username].some(matchesSearch)
  const visibleInstances = member.instances.filter((instance) =>
    (!runningOnly.value || isRunning(instance)) && (matchesMember || matchesSearch(containerName(instance))))
  return { ...member, visibleInstances }
}).filter((member) => member.visibleInstances.length))

watch(searchTerm, () => expanded.clear())

function sum(rows, pick) {
  return rows.reduce((total, row) => total + pick(row), 0)
}

function summarize(member) {
  const running = member.instances.filter(isRunning)
  const active = member.instances.filter((instance) => !instance.status || ['running', 'paused', 'restarting', 'unknown'].includes(instance.status))
  const sampled = active.filter((instance) => instance.usage)
  const reserved = member.instances.filter((instance) => instance.reservation)
  const runningReserved = running.filter((instance) => instance.reservation)
  return {
    ...member,
    instances: [...member.instances].sort((a, b) => Number(isRunning(b)) - Number(isRunning(a)) || b.id - a.id),
    running: running.length,
    active: active.length,
    sampled: sampled.length,
    cpu: sampled.length || !active.length ? sum(sampled, (row) => row.usage.cpuCores) : null,
    memory: sampled.length || !active.length ? sum(sampled, (row) => row.usage.memoryBytes) : null,
    reservedCPU: reserved.length ? sum(reserved, (row) => row.reservation.cpuCores) : null,
    reservedMemory: reserved.length ? sum(reserved, (row) => row.reservation.memoryGiB) : null,
    reservedGPU: reserved.length ? sum(reserved, (row) => row.reservation.gpuCount) : null,
    runningGPU: runningReserved.length || !running.length ? sum(runningReserved, (row) => row.reservation.gpuCount) : null,
    incompleteReservation: reserved.length < member.instances.length,
    incompleteRunningGPU: runningReserved.length < running.length
  }
}

function matchesSearch(value) {
  return value.toLocaleLowerCase().includes(searchTerm.value)
}

function isRunning(instance) {
  return instance.status === 'running'
}

function containerName(instance) {
  return instance.name || '容器 #' + instance.id
}

function formatUnits(value, unit, partial = false) {
  if (!Number.isFinite(value)) return '—'
  return (partial ? '≥ ' : '') + numberFormat.format(value) + unit
}

function sampleTime(instance) {
  return instance.usage ? '采样于 ' + timeFormat.format(new Date(instance.usage.sampledAt)) : '暂无有效采样'
}

function gpuDetails(reservation) {
  const details = [reservation.gpuModel]
  if (reservation.gpuIds?.length) details.push('编号 ' + reservation.gpuIds.join('、'))
  if (reservation.sharedGPU) details.push('可共享')
  return details.filter(Boolean).join(' · ')
}

function isExpanded(member) {
  return expanded.get(member.id) ?? (visibleMembers.value.length === 1 || Boolean(searchTerm.value))
}

function toggle(member) {
  expanded.set(member.id, !isExpanded(member))
}

function availableActions(instance) {
  if (!instance?.canControl) return []
  if (isRunning(instance)) return ['stop', 'restart']
  if (['exited', 'stopped', 'created'].includes(instance.status)) return ['start']
  return []
}

async function refresh(afterOperation = false) {
  if (!active || (currentRequest && !afterOperation)) return
  currentRequest?.abort()
  const request = new AbortController()
  currentRequest = request
  loading.value = true
  try {
    const response = await getMemberContainers(request.signal)
    if (request.signal.aborted) return
    failed.value = response?.code !== 0 || !Array.isArray(response.data)
    if (!failed.value) {
      containers.value = response.data
      updatedAt.value = new Date()
    }
  } catch {
    if (!request.signal.aborted) failed.value = true
  } finally {
    if (currentRequest === request) {
      currentRequest = undefined
      loading.value = false
    }
  }
}

async function operate(id, action) {
  const instance = containers.value.find((row) => row.id === id)
  if (failed.value || pending.has(id) || !availableActions(instance).includes(action)) return
  const { label, request } = actions[action]
  pending.set(id, '待确认')
  try {
    let params = {}
    if (action !== 'stop' && (instance.configuredGPUs || instance.reservation?.gpuCount)) {
      const detail = await findInstance({ ID: id })
      if (!active || detail?.code !== 0 || !detail.data?.spec?.gpuCount) {
        if (active) ElMessage.warning('容器配置已变化，请刷新后重试')
        return
      }
      params = await power.value.open(detail.data, label)
      if (!params) return
    } else if (action !== 'start') {
      const confirmed = await ElMessageBox.confirm(`${label}「${containerName(instance)}」(#${id}) 会中断正在运行的任务。`, `${label}容器`, {
        confirmButtonText: label, cancelButtonText: '取消', type: 'warning'
      }).then(() => true, () => false)
      if (!confirmed) return
    }
    const latest = containers.value.find((row) => row.id === id)
    if (!active || failed.value || !availableActions(latest).includes(action)) {
      if (active) ElMessage.warning('容器状态已变化，请刷新后重试')
      return
    }
    pending.set(id, label + '中…')
    operationErrors.delete(id)
    const result = await request({ ID: id, ...params })
    if (result?.code === 0) ElMessage.success(label + '成功')
    else operationErrors.set(id, containerName(instance) + ' · ' + (result?.msg || label + '失败'))
    await refresh(true)
  } catch {
    ElMessage.error(label + '请求失败，请核对容器状态')
    await refresh(true)
  } finally {
    pending.delete(id)
  }
}

onMounted(() => {
  active = true
  refresh()
  timer = window.setInterval(() => {
    if (!document.hidden) refresh()
  }, 10000)
})
onUnmounted(() => {
  active = false
  window.clearInterval(timer)
  currentRequest?.abort()
})
</script>

<style scoped>
.member-board { min-width: 0; padding: 22px; }
.board-heading, .filters, .refresh-controls { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.board-heading { justify-content: space-between; margin-bottom: 14px; }
h2 { margin: 0; font-size: 15px; font-weight: 600; letter-spacing: -.02em; }
p { margin: 5px 0 0; }
.muted, small { color: var(--medai-muted); font-size: 12px; }
.warning { color: var(--medai-warning); }
.filters { margin-bottom: 12px; }
.filters :deep(.el-input) { width: min(100%, 240px); }
.board-empty { padding: 30px 0; color: var(--medai-muted); font-size: 13px; text-align: center; }
.table-scroll { overflow-x: auto; border: 1px solid var(--medai-border); border-radius: 14px; }
table { width: 100%; min-width: 710px; border-collapse: collapse; text-align: left; font-size: 13px; }
th, td { padding: 10px 12px; border-bottom: 1px solid var(--medai-border); vertical-align: middle; }
thead th { background: var(--el-fill-color-lighter); color: var(--medai-muted); font-size: 12px; font-weight: 600; }
tbody:last-child tr:last-child > * { border-bottom: 0; }
tbody th { min-width: 136px; max-width: 240px; overflow-wrap: anywhere; font-weight: 600; }
tbody td { font-variant-numeric: tabular-nums; }
.member-row { background: var(--medai-secondary); }
.member-toggle { display: flex; align-items: center; gap: 8px; border: 0; border-radius: 4px; background: transparent; padding: 2px 0; text-align: left; color: var(--medai-text); font: inherit; cursor: pointer; }
.member-toggle:hover { color: var(--medai-primary); }
.chevron { flex: none; color: var(--medai-primary); }
.member-toggle[aria-expanded="true"] .chevron { transform: rotate(90deg); }
.instance-row th { padding-left: 33px; }
small { display: block; margin-top: 3px; font-weight: normal; }
.badge { display: inline-block; border-radius: 999px; padding: 3px 6px; background: var(--medai-secondary); color: var(--medai-text); white-space: nowrap; font-size: 12px; }
.badge.running { background: var(--medai-success-bg); color: var(--medai-success); }
.row-actions { min-width: 100px; white-space: nowrap; }
@media (max-width: 540px) {
  .member-board { padding: 14px; }
  .board-heading, .filters { gap: 8px; }
}
</style>
