<template>
  <div class="dashboard">
    <IdleActivity v-if="user.isSelfServiceMember" />
    <section class="overview" aria-labelledby="overview-title">
      <div>
        <h1 id="overview-title" class="medai-page-title">工作台 <span v-if="user.isMember" class="read-only">{{ user.isSelfServiceMember ? '自助成员' : '只读成员' }}</span></h1>
        <div v-if="metrics" class="summary">
          <span :class="['status-dot', { running: instances.runningCount > 0 }]"></span>
          <span><strong>{{ instances.runningCount }}</strong> / {{ instances.totalCount }} 个实例运行中</span>
          <span class="summary-rule"></span>
          <span>{{ gpuBlocked ? 'GPU 暂停分配' : metrics.gpus.length ? metrics.gpus.length + ' 张 GPU' : 'GPU 数据暂不可用' }}</span>
        </div>
        <p v-else class="summary" role="status">{{ unavailable ? '暂时无法获取主机状态' : '正在读取主机状态…' }}</p>
      </div>
      <div class="actions">
        <router-link v-if="user.canCreateInstances" :to="createLink" class="action primary">+ 新建实例</router-link>
      </div>
    </section>

    <div v-if="tasks.enabled" class="overview-grid">
      <Inbox compact />
      <section class="medai-card shortcuts">
        <h2>{{ user.isAdmin ? '平台管理' : '继续工作' }}</h2>
        <button v-for="item in shortcuts" :key="item.name" type="button" @click="$router.push(item.to)">
          <el-icon><component :is="item.icon" /></el-icon>
          <span>{{ item.name }}</span><span aria-hidden="true">→</span>
        </button>
      </section>
    </div>
    <DefineGpuPanel>
      <section class="medai-card card gpu-panel" aria-labelledby="status-title">
        <div class="card-heading gpu-heading">
          <h2 id="status-title">GPU 状态</h2>
          <span v-if="metrics" class="freshness" :class="{ stale: !gpuLive }" role="status">
            <span class="status-dot" :class="{ running: gpuLive }"></span>
            {{ unavailable ? '更新中断' : gpuBlocked ? '已暂停新分配' : gpuLive ? '硬件数据实时' : '等待 GPU 采样' }}
          </span>
          <GPUQueue v-if="canQueue" ref="queue" :rows="queueRows" :load-targets="loadTargets" @refresh="refresh" />
        </div>
        <GpuMaintenance v-if="metrics?.gpuGuard" :guard="metrics.gpuGuard" :admin="user.isAdmin" :offline="unavailable" />
        <p v-if="!metrics" class="summary">{{ unavailable ? '暂时无法读取 GPU 状态' : '正在读取 GPU 状态…' }}</p>
        <p v-else-if="!metrics.gpus.length && !gpuBlocked" class="summary">GPU 采样暂不可用，请检查宿主机驱动和采集服务。</p>
        <GpuStatus v-else-if="metrics.gpus.length" :gpus="metrics.gpus" :status="gpuLive ? metrics.gpuStatus : undefined"
          :admin="user.isAdmin" :pending-key="pendingKey" :can-queue="canQueue" :busy="queue?.busy"
          :verifying-key="verifyingKey" @verify="verifyGPU" @toggle="toggleRequests" @apply="queue.open($event)" />
      </section>
    </DefineGpuPanel>
    <GpuPanel v-if="!user.isAdmin" />

    <section v-if="user.isSelfServiceMember && user.canCreateInstances" class="medai-card card" aria-label="个人计算配额">
      <div class="card-heading">
        <h2>我的剩余额度</h2>
        <el-button v-if="myQuota" link type="primary" @click="quotaOpen = true">额度详情 →</el-button>
        <el-button v-else link type="primary" :loading="quotaLoading" @click="refreshQuota">刷新额度</el-button>
      </div>
      <div v-if="myQuota" class="available-quota">
        <span v-for="[key, label, unit] in quotaSummary" :key="key">
          {{ label }} <b>可用 {{ myQuota.available?.[key] ?? '—' }} {{ unit }}</b>
        </span>
      </div>
      <p v-else role="status">{{ quotaLoading ? '正在读取个人配额…' : '无法查询个人配额，请刷新重试' }}</p>
      <p v-if="myQuota?.unverified" role="alert">已有实例规格无法核实，请联系管理员。</p>
      <el-dialog v-model="quotaOpen" title="个人计算配额" width="min(680px, 94vw)" append-to-body>
        <ComputeUsage v-if="myQuota" :account="myQuota" :has-g-p-u="quota.hasGPU" />
        <p v-else role="status">{{ quotaLoading ? '正在读取个人配额…' : '无法查询个人配额，请刷新重试' }}</p>
        <template #footer>
          <el-button :loading="quotaLoading" @click="refreshQuota">刷新额度</el-button>
        </template>
      </el-dialog>
    </section>

    <section v-if="!user.isAdmin" class="medai-card card containers" aria-labelledby="container-title">
      <div class="card-heading">
        <h2 id="container-title">我的实例</h2>
        <router-link :to="{ name: 'instance' }">{{ user.canManageInstances ? '全部实例' : '查看实例' }} <span aria-hidden="true">→</span></router-link>
      </div>
      <div v-if="!metrics" class="empty-state" role="status">{{ unavailable ? '暂时无法获取容器列表' : '正在读取容器列表…' }}</div>
      <div v-else-if="!instances.recent.length" class="empty-state">
        <div class="empty-icon"><el-icon><Box /></el-icon></div>
        <strong>暂无实例</strong>
      </div>
      <ul v-else class="recent">
        <li v-for="instance in instances.recent" :key="instance.id">
          <span class="medai-tile" :class="{ gray: instance.status !== 'running' }" aria-hidden="true">
            <el-icon><Monitor /></el-icon>
          </span>
          <div class="identity">
            <strong>{{ instance.name }}</strong>
            <span>{{ [instance.image, instance.spec].filter(Boolean).join(' · ') || '—' }}</span>
          </div>
          <span class="badge" :class="{ live: instance.status === 'running' }">{{ labels[instance.status] || instance.status || '未知' }}</span>
          <router-link class="action secondary" :to="{ name: 'instance', query: { name: instance.name } }">{{ user.canManageInstances ? '管理' : '查看' }}</router-link>
        </li>
      </ul>
    </section>

    <details class="system-details" :open="user.isAdmin">
      <summary>主机资源与监控</summary>
      <div v-if="hasReservedSpace" class="switcher" role="group" aria-label="磁盘统计方式">
        <button type="button" :aria-pressed="!includeReserved" @click="includeReserved = false">磁盘实际用量</button>
        <button type="button" :aria-pressed="includeReserved" @click="includeReserved = true">含预留</button>
      </div>
      <section class="resource-grid" aria-label="主机资源用量">
        <el-popover v-for="gauge in gauges" :key="gauge.label" :trigger="['hover', 'focus']"
          placement="bottom-start" :width="330" :show-after="100" :hide-after="180" popper-class="gauge-popover">
          <GaugeDetails :kind="gauge.kind" :title="gauge.label" :disk="gauge.disk" :metrics="metrics" :load-status="gauge.status" :admin="user.isAdmin" />
          <template #reference>
            <button type="button" class="medai-card resource-stat" :data-gauge="gauge.disk?.mount ?? gauge.kind"
              :aria-label="gauge.label + ' 详情'" :aria-description="[percentage(gauge.percent), gauge.prefix, gauge.detail].filter(Boolean).join('，')">
              <span class="resource-label">{{ gauge.label }}<el-icon><component :is="gauge.icon" /></el-icon></span>
              <span class="resource-ring">
                <svg viewBox="0 0 108 108" aria-hidden="true">
                  <circle cx="54" cy="54" r="48" class="ring-track" />
                  <circle cx="54" cy="54" r="48" class="ring-arc" pathLength="100"
                    :stroke-dasharray="ringLength(gauge.percent) + ' 100'" :opacity="gauge.percent > 0 ? 1 : 0" />
                </svg>
                <strong>{{ percentage(gauge.percent) }}</strong>
              </span>
              <small><span v-if="gauge.prefix" :class="{ 'disk-prefix': gauge.disk.allocation }">{{ gauge.prefix + ' ' }}</span>{{ gauge.detail }}</small>
            </button>
          </template>
        </el-popover>
      </section>
      <GpuPanel v-if="user.isAdmin" />
      <div class="grid status-grid">
        <section class="medai-card card" aria-labelledby="host-title">
          <div class="card-heading"><h2 id="host-title">系统信息</h2></div>
          <dl class="host-list">
            <div v-for="[label, value] in hostDetails" :key="label"><dt>{{ label }}</dt><dd>{{ value || '—' }}</dd></div>
            <div class="ssh-line">
              <dt>SSH 跳板机</dt>
              <dd><code>{{ jumpboxAddress || '—' }}</code> <button v-if="jumpboxAddress" class="copy" type="button" @click="copyJumpbox">复制</button></dd>
            </div>
          </dl>
        </section>
        <section class="medai-card card" aria-labelledby="monitor-title">
          <div class="card-heading monitor-heading">
            <h2 id="monitor-title">监控</h2>
            <div class="chart-controls">
              <div class="switcher" role="group" aria-label="监控指标">
                <button v-for="item in modes" :key="item.id" :aria-pressed="mode === item.id" type="button" @click="mode = item.id">{{ item.label }}</button>
              </div>
              <label v-if="mode === 'network'" class="nic">
                网卡
                <select v-model="selectedNIC">
                  <option value="">所有</option>
                  <option v-for="name in metrics?.network.interfaces || []" :key="name" :value="name">{{ name }}</option>
                </select>
              </label>
            </div>
          </div>
          <div class="metric-summary">
            <div v-for="metric in monitorSummary" :key="metric.label" class="metric">
              <span>{{ metric.label }}</span><strong>{{ displayBytes(metric.value, metric.rate) }}</strong>
            </div>
          </div>
          <div ref="chartElement" class="chart" role="img" :aria-label="mode === 'network' ? '实时网络流量' : '实时磁盘读写'" :data-points="series.points.length">
            <TrafficChart v-if="chartVisible" :series="series" />
          </div>
        </section>
      </div>
    </details>
    <MemberContainers v-if="user.isAdmin" />
  </div>
</template>

<script setup>
import IdleActivity from '@/view/instance/instance/IdleActivity.vue'
import { computed, defineAsyncComponent, inject, onMounted, onUnmounted, provide, ref, shallowRef } from 'vue'
import GPUQueue from '@/view/instance/instance/GPUQueue.vue'
import { getInstanceList } from '@/api/instance/instance'
import { getSharing } from '@/api/instance/gpuSharing'
import { createReusableTemplate, useIntersectionObserver } from '@vueuse/core'
import { Coin, Cpu, DataBoard, Monitor, Odometer, User, Box, FolderOpened, Checked } from '@element-plus/icons-vue'
import { flattenMenu } from '@/router/menu'
import { taskContext } from '../workbench/useTasks'
import { diskUsage } from '../admin/management'
import Inbox from '../workbench/Inbox.vue'
import { ElMessage } from 'element-plus'
import ComputeUsage from '@/components/ComputeUsage.vue'
import { getQuota } from '@/api/instance/computeQuota'
import { getHostMetrics } from '@/api/hostMetrics'
import service from '@/utils/request'
import { displayBytes, percentage } from '@/utils/hostFormat'
import { useUserStore } from '@/pinia/modules/user'
import { copyText } from '@/utils/copyText'
import GaugeDetails from './components/gaugeDetails.vue'
import GpuStatus from './components/GpuStatus.vue'
import GpuMaintenance from './components/GpuMaintenance.vue'
import MemberContainers from './components/memberContainers.vue'

const TrafficChart = defineAsyncComponent(() => import('./components/TrafficChart.vue'))
const [DefineGpuPanel, GpuPanel] = createReusableTemplate()
const user = useUserStore()
const tasks = inject(taskContext)
const shortcuts = computed(() => {
  const allowed = new Set(flattenMenu(user.menu).map(page => page.name))
  return (user.isAdmin ? [
    { name: '待我审批', to: { name: 'inbox', query: { tab: 'review' } }, icon: Checked },
    { name: '配额管理', to: { name: 'quotaAdmin' }, icon: User },
    { name: 'GPU 管理', to: { name: 'gpuAdmin' }, icon: Cpu },
    { name: '运维总览', to: { name: 'opsOverview' }, icon: Monitor }
  ] : [
    { name: '我的开发环境', to: { name: 'instance' }, icon: Box },
    { name: 'GPU 排队进度', to: { name: 'capacity', query: { tool: 'queue' } }, icon: Cpu },
    { name: '打开工作目录', to: { name: 'workDirectories' }, icon: FolderOpened }
  ]).filter(item => allowed.has(item.to.name) && (!item.to.query?.tool || canQueue.value))
})
const canQueue = computed(() => user.canManageInstances || user.canCreateInstances)
const queue = ref(null)
const queueRows = ref([])
const sharing = ref(null)
provide('gpuSharing', sharing)

async function loadTargets() {
  const userId = user.userInfo.ID
  const [instances, report] = await Promise.all([
    getInstanceList({ page: 1, pageSize: 0, userId, mine: true }), getSharing()
  ])
  if (instances.code !== 0 || report.code !== 0 || userId !== user.userInfo.ID) return false
  queueRows.value = (instances.data.list || []).filter(row => row.userId === userId)
  sharing.value = report.data
  return true
}

const createLink = { name: 'instance', query: { create: '1' } }
const modes = [{ id: 'network', label: '流量' }, { id: 'disk', label: '磁盘 IO' }]
const labels = { running: '运行中', exited: '已停止', stopped: '已停止', created: '已创建', creating: '创建中', paused: '已暂停', failed: '创建失败', restarting: '重启中', dead: '异常' }

const metrics = shallowRef(null)
const gpuBlocked = computed(() => !!metrics.value?.gpuGuard && metrics.value.gpuGuard.state !== 'healthy')
const gpuLive = computed(() => !unavailable.value && !gpuBlocked.value && !!metrics.value?.gpus.length)
const pendingKey = ref('')
const verifyingKey = ref('')
const includeReserved = ref(false)
const hasReservedSpace = computed(() => metrics.value?.disks?.some(disk => disk.allocation && !disk.unavailable))
const ringLength = value => Number.isFinite(value) ? Math.min(100, Math.max(0, value)) : 0
const unavailable = ref(false)
const mode = ref('network')
const selectedNIC = ref('')
const chartElement = ref(null)
const chartVisible = ref(false)
const { isSupported, stop } = useIntersectionObserver(chartElement, ([entry]) => {
  if (!entry?.isIntersecting) return
  chartVisible.value = true
  stop()
}, { rootMargin: '0px 0px 80px' })

let timer
let currentRequest

const jumpboxAddress = computed(() => {
  const jumpbox = metrics.value?.jumpbox
  return jumpbox ? jumpbox.host + ':' + jumpbox.port : ''
})
const instances = computed(() => metrics.value?.instances)
const hostDetails = computed(() => {
  const host = metrics.value?.host
  return [
    ['主机名', host?.hostname], ['操作系统', host?.os], ['内核版本', host?.kernel],
    ['系统架构', host?.arch], ['主机 IP', host?.ip],
    ['开机时间', host?.bootTime?.replace('T', ' ').replace('+08:00', ' (UTC+8)')],
    ['运行时间', host && duration(host.uptimeSeconds)]
  ]
})
const gauges = computed(() => {
  const sample = metrics.value
  const load = sample?.load
  const cpu = sample?.cpu
  const memory = sample?.memory
  const status = load?.loadPercent >= 90 ? '负载较高' : load?.loadPercent >= 65 ? '运行繁忙' : '运行流畅'
  const disks = ['/', '/data'].map((mount) => {
    const disk = sample?.disks?.find((entry) => entry.mount === mount)
    const usage = diskUsage(disk, includeReserved.value)
    const label = mount === '/' ? '系统盘 /' : '数据盘 /data'
    return {
      label, kind: 'disk', disk, icon: Coin,
      percent: usage.percent,
      prefix: usage.unavailable ? '' : usage.allocation ? '实际已用' : '主机已用',
      detail: usage.unavailable ? '—' : displayBytes(usage.used) + ' / ' + displayBytes(disk.totalBytes)
    }
  })
  return [
    { label: '负载', kind: 'load', icon: Odometer, status, percent: load?.loadPercent, detail: load ? status + ' · ' + load.load1.toFixed(2) + ' / ' + load.cpuCores : '—' },
    { label: 'CPU', kind: 'cpu', icon: Cpu, percent: cpu?.usedPercent, detail: cpu ? (cpu.usedPercent * cpu.cores / 100).toFixed(1) + ' / ' + cpu.cores + ' 核' : '—' },
    { label: '内存', kind: 'memory', icon: DataBoard, percent: memory?.usedPercent, detail: memory ? gib(memory.usedBytes) + ' / ' + gib(memory.totalBytes) + ' GB' : '—' },
    ...disks
  ]
})
const network = computed(() => {
  const data = metrics.value?.network
  return selectedNIC.value ? data?.byInterface[selectedNIC.value] : data?.all
})
const monitorSummary = computed(() => {
  if (mode.value === 'disk') {
    const disk = metrics.value?.diskIo
    return [
      { label: '读取', value: disk?.readBytesPerSec, rate: true },
      { label: '写入', value: disk?.writeBytesPerSec, rate: true },
      { label: '总读取', value: disk?.totalReadBytes },
      { label: '总写入', value: disk?.totalWriteBytes }
    ]
  }
  const nic = network.value
  return [
    { label: '上行', value: nic?.txBytesPerSec, rate: true },
    { label: '下行', value: nic?.rxBytesPerSec, rate: true },
    { label: '总发送', value: nic?.totalTxBytes },
    { label: '总接收', value: nic?.totalRxBytes }
  ]
})
const series = computed(() => {
  if (mode.value === 'disk') {
    return { names: ['读取', '写入'], keys: ['readBytesPerSec', 'writeBytesPerSec'], points: metrics.value?.diskIo.history || [] }
  }
  const points = (metrics.value?.network.history || []).map((point) => {
    if (!selectedNIC.value) return point
    return { timestamp: point.timestamp, ...point.byInterface[selectedNIC.value] }
  })
  return { names: ['上行', '下行'], keys: ['txBytesPerSec', 'rxBytesPerSec'], points }
})

function duration(seconds) {
  return Math.floor(seconds / 86400) + ' 天 ' + Math.floor(seconds % 86400 / 3600) + ' 小时 ' + Math.floor(seconds % 3600 / 60) + ' 分钟'
}
function gib(bytes) {
  return (bytes / 1024 ** 3).toFixed(1)
}
async function copyJumpbox() {
  try {
    await copyText(jumpboxAddress.value)
    ElMessage.success('已复制跳板机地址')
  } catch {
    ElMessage.error('复制失败，请选中地址后复制')
  }
}

const quota = shallowRef()
const myQuota = computed(() => quota.value?.accounts?.[0])
const quotaOpen = ref(false)
const quotaSummary = computed(() => [
  ...(quota.value?.hasGPU ? [['gpu', 'GPU', '张']] : []),
  ['cpu', 'CPU', '核'], ['memoryGiB', '内存', 'GiB']
])
const quotaLoading = ref(false)
const quotaRequest = new AbortController()
async function refreshQuota() {
  quotaLoading.value = true
  try {
    const response = await getQuota(quotaRequest.signal)
    quota.value = response.code === 0 ? response.data : undefined
  } catch {
    quota.value = undefined
  } finally {
    quotaLoading.value = false
  }
}

async function verifyGPU({ controlNode: nodeId, controlKey, index, canVerify }) {
  if (!user.isAdmin || !canVerify || !nodeId || !controlKey || verifyingKey.value || pendingKey.value) return
  // Verification can take two minutes. Keep polling the rest of the dashboard.
  verifyingKey.value = controlKey
  try {
    const { code } = await service({
      url: '/instance/gpuInventory', method: 'post', timeout: 150_000,
      data: { nodeId, controlKey, action: 'verify', reason: '工作台手动复验显卡' }
    })
    if (code === 0) ElMessage.success('GPU ' + index + ' 复验通过')
  } finally {
    verifyingKey.value = ''
    refresh()
  }
}

async function toggleRequests(card) {
  const { controlNode: nodeId, controlKey, index, requestsPaused } = card
  if (!user.isAdmin || pendingKey.value || !controlKey || !nodeId) return
  pendingKey.value = controlKey
  try {
    const { code } = await service({
      url: '/instance/gpuInventory', method: 'post',
      data: { nodeId, controlKey, action: requestsPaused ? 'resume' : 'pause',
        reason: requestsPaused ? '仪表盘恢复显卡申请' : '仪表盘暂停显卡申请' }
    })
    if (code !== 0) return
    currentRequest?.abort()
    const status = metrics.value?.gpuStatus
    if (status?.[index]?.controlKey === controlKey) {
      const updated = { ...status[index], requestsPaused: !requestsPaused }
      // Restoring admission does not prove that a previously paused card is free.
      if (updated.state === 'paused' && requestsPaused) updated.state = 'updating'
      metrics.value = { ...metrics.value, gpuStatus: { ...status, [index]: updated } }
    }
    ElMessage.success('GPU ' + index + (requestsPaused ? ' 已恢复申请，仍按原有条件分配' : ' 已暂停申请，当前任务不受影响'))
  } finally {
    pendingKey.value = ''
  }
}

async function refresh() {
  if (currentRequest) return
  const request = new AbortController()
  currentRequest = request
  try {
    const response = await getHostMetrics(request.signal)
    if (request.signal.aborted || pendingKey.value) return
    if (response.code !== 0) {
      unavailable.value = true
      return
    }
    metrics.value = response.data
    unavailable.value = false
    if (selectedNIC.value && !response.data.network.interfaces.includes(selectedNIC.value)) selectedNIC.value = ''
  } catch (error) {
    if (!request.signal.aborted) unavailable.value = true
  } finally {
    currentRequest = undefined
  }
}

onMounted(() => {
  if (!isSupported.value) chartVisible.value = true
  if (user.isSelfServiceMember && user.canCreateInstances) refreshQuota()
  refresh()
  timer = window.setInterval(refresh, 5000)
})
onUnmounted(() => {
  window.clearInterval(timer)
  quotaRequest.abort()
  currentRequest?.abort()
})
</script>

<style scoped>
.read-only { display: inline-block; margin-left: 8px; padding: 2px 8px; border: 1px solid var(--medai-border); border-radius: 8px; color: var(--medai-muted); font-size: 12px; font-weight: 550; vertical-align: middle; }
.dashboard { display: grid; gap: 20px; grid-template-columns: minmax(0, 1fr); container-type: inline-size; }
.card { padding: 22px; }
.overview-grid { display: grid; grid-template-columns: minmax(0, 1fr) minmax(205px, 25%); gap: 18px; }
.shortcuts { padding: 18px 20px; display: grid; align-content: start; gap: 3px; }
.shortcuts h2 { margin-bottom: 6px; }
.shortcuts button { display: flex; align-items: center; gap: 10px; padding: 7px 0; color: var(--medai-text); font-size: 13px; background: none; border: 0; cursor: pointer; }
.shortcuts button:hover, .shortcuts .el-icon { color: var(--medai-primary); }
.shortcuts span:last-child { margin-left: auto; color: var(--medai-muted); }
@container (max-width: 840px) {
  .overview-grid { grid-template-columns: minmax(0, 1fr); gap: 12px; }
  .shortcuts { display: flex; flex-wrap: wrap; gap: 8px 16px; padding: 12px 14px; }
  .shortcuts h2, .shortcuts span:last-child { display: none; }
}
.system-details { min-width: 0; }
.system-details summary { cursor: pointer; font-weight: 600; }
.system-details > .switcher { width: fit-content; margin-top: 14px; }
.system-details > :is(.resource-grid, .gpu-panel, .status-grid) { margin-top: 16px; }
.overview { display: flex; align-items: flex-start; justify-content: space-between; gap: 20px; }
h2 { margin: 0; font-size: 15px; font-weight: 600; letter-spacing: -.02em; }
.summary { display: flex; align-items: center; flex-wrap: wrap; gap: 9px; margin: 9px 0 0; color: var(--medai-muted); font-size: 13px; }
.summary strong { color: var(--medai-text); }
.summary-rule { height: 13px; width: 1px; background: var(--medai-border); margin: 0 2px; }
.status-dot { background: var(--medai-ring); border-radius: 50%; width: 7px; height: 7px; display: inline-block; flex: none; }
.status-dot.running { background: var(--medai-success); }
.actions { display: flex; gap: 9px; flex-wrap: wrap; }
.action { display: inline-flex; align-items: center; justify-content: center; border-radius: 8px; padding: 8px 12px; font-size: 13px; font-weight: 620; white-space: nowrap; }
.primary { background: var(--medai-action); border: 1px solid var(--medai-action); color: var(--medai-action-text); }
.primary:hover { background: var(--el-color-primary-light-3); }
.secondary { color: var(--medai-text); background: var(--medai-surface); border: 1px solid var(--medai-input); }
.secondary:hover { background: var(--medai-secondary); }
.grid { display: grid; gap: 20px; }
.status-grid { grid-template-columns: minmax(0, 1fr) minmax(0, 1.5fr); }
.card-heading { display: flex; align-items: center; justify-content: space-between; gap: 10px; min-height: 30px; margin-bottom: 12px; }
.gpu-heading { flex-wrap: wrap; }
.freshness { color: var(--medai-success); font-size: 12px; display: inline-flex; align-items: center; gap: 5px; }
.freshness.stale { color: var(--medai-warning); }
.resource-grid { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); gap: clamp(9px, 1.1cqi, 16px); }
.resource-stat {
  --arc: #5289ee;
  width: 100%; min-width: 0; padding: clamp(14px, 1.4cqi, 22px) clamp(8px, 1.25cqi, 20px);
  display: grid; grid-template-rows: auto auto 1fr; justify-items: center; align-items: center;
  text-align: center; color: var(--medai-text); cursor: pointer; font-variant-numeric: tabular-nums;
}
.resource-stat[data-gauge="cpu"] { --arc: #4686ed; }
.resource-stat[data-gauge="memory"] { --arc: #0db9a6; }
.resource-stat[data-gauge="/"] { --arc: #1777f5; }
.resource-stat[data-gauge="/data"] { --arc: #5555ef; }
.resource-stat:hover, .resource-stat:focus-visible { border-color: var(--medai-ring); }
.resource-label { width: 100%; display: flex; justify-content: space-between; align-items: center; gap: 4px; font-size: 13px; font-weight: 600; }
.resource-label :deep(.el-icon) {
  color: var(--arc); font-size: 16px; padding: 7px; box-sizing: content-box;
  background: color-mix(in srgb, var(--arc) 12%, transparent); border-radius: 11px;
}
.resource-ring {
  position: relative; display: grid; place-items: center; width: min(90%, 144px); aspect-ratio: 1;
  margin: 16px 0 12px; container-type: inline-size;
}
.resource-ring svg { position: absolute; inset: 0; width: 100%; height: 100%; transform: rotate(-90deg); fill: none; stroke-width: 8; }
.ring-track { stroke: var(--medai-border); }
.ring-arc { stroke: var(--arc); stroke-linecap: round; transition: stroke-dasharray .45s ease, opacity .2s; }
.resource-ring strong { font-size: 21cqi; line-height: 1; letter-spacing: -.045em; font-weight: 680; }
.resource-stat small { color: var(--medai-muted); font-size: clamp(11px, 1cqi, 13px); line-height: 1.6; text-wrap: balance; }
@media (prefers-reduced-motion: reduce) { .ring-arc { transition: none; } }
:global(.gauge-popover) { max-width: calc(100vw - 28px); }
.host-list { margin: 0; font-size: 12.5px; }
.host-list > div { display: grid; grid-template-columns: 80px minmax(0, 1fr); align-items: center; gap: 4px; padding: 6px 0; border-bottom: 1px solid var(--medai-border); }
.host-list > div:last-child { border-bottom: 0; padding-bottom: 0; }
dt { color: var(--medai-muted); }
dd { margin: 0; overflow-wrap: anywhere; }
code { font-size: 12px; }
.copy { background: none; border: 0; border-radius: 4px; color: var(--medai-primary); cursor: pointer; padding: 2px 5px; font-size: 12px; }
.copy:hover { background: var(--medai-soft); }
.chart-controls, .switcher { display: flex; align-items: center; gap: 4px; }
.chart-controls { gap: 8px; flex-wrap: wrap; }
.switcher { background: var(--medai-secondary); border-radius: 8px; padding: 3px; }
.switcher button { background: transparent; border: 0; color: var(--medai-muted); padding: 4px 8px; border-radius: 8px; font-size: 12px; cursor: pointer; white-space: nowrap; }
.switcher button[aria-pressed="true"] { background: var(--medai-canvas); color: var(--medai-text); box-shadow: var(--medai-shadow); }
.nic { color: var(--medai-muted); white-space: nowrap; font-size: 12px; }
.nic select { max-width: 115px; border: 1px solid var(--medai-input); border-radius: 5px; background: var(--medai-surface); padding: 3px 4px; color: var(--medai-text); }
.metric-summary { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 7px; margin-block: 13px; }
.metric { display: grid; gap: 4px; padding: 8px; background: var(--medai-secondary); border-radius: 8px; font-size: 11.5px; color: var(--medai-muted); }
.metric strong { color: var(--medai-text); font-size: 12.5px; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.chart { height: 224px; width: 100%; }
.containers .card-heading a { font-size: 12.5px; white-space: nowrap; }
.empty-state { display: grid; justify-items: center; align-content: center; gap: 12px; min-height: 210px; color: var(--medai-muted); font-size: 13px; }
.empty-icon { width: 48px; height: 48px; display: grid; place-items: center; border-radius: 13px; background: var(--medai-soft); color: var(--medai-primary); font-size: 25px; }
.available-quota, .recent li { display: flex; align-items: center; gap: 12px; font-size: 14px; }
.available-quota { flex-wrap: wrap; column-gap: 24px; color: var(--medai-muted); }
.available-quota b { margin-left: 4px; color: var(--medai-text); }
.recent { list-style: none; padding: 0; margin: 0; }
.recent li { padding: 12px 0; }
.recent li + li { border-top: 1px solid var(--medai-border); }
.recent li:last-child { padding-bottom: 0; }
.recent .identity { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.recent .identity span { display: block; font-size: 12px; margin-top: 3px; color: var(--medai-muted); }
.recent .badge { font-size: 12px; }
.badge { display: inline-block; border-radius: 5px; padding: 3px 5px; background: var(--medai-secondary); color: var(--medai-text); white-space: nowrap; }
.badge.live { background: var(--medai-success-bg); color: var(--medai-success); }
@container (660px < width < 900px) or (width < 350px) {
  .disk-prefix { display: none; }
}
@container (max-width: 660px) {
  .recent li { gap: 7px; }
  .recent .action { padding: 5px 8px; }
  .available-quota { font-size: 13px; gap: 10px 16px; }
  .overview { align-items: flex-start; flex-direction: column; gap: 12px; }
  .actions .switcher { flex-basis: 100%; }
  .actions .switcher button { flex: 1; min-height: 30px; }
  .resource-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
  .resource-stat { padding: 14px 10px; }
  .resource-ring { max-width: 116px; margin: 12px 0 8px; }
  .resource-stat[data-gauge="load"] { grid-column: 1 / -1; grid-template-columns: 1fr 1fr; grid-template-rows: 1fr 1fr; }
  .resource-stat[data-gauge="load"] .resource-ring { grid-area: 1 / 2 / 3 / 3; max-width: 92px; margin: 0; }
  .resource-stat[data-gauge="load"] .resource-label { justify-content: center; gap: 10px; align-self: end; }
  .resource-stat[data-gauge="load"] small { align-self: start; margin-top: 8px; }
}
@media (max-width: 1030px) { .status-grid { grid-template-columns: minmax(0, 1fr); } }
@media (max-width: 540px) {
  .card { padding: 16px; }
  .metric-summary { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .monitor-heading { align-items: flex-start; flex-direction: column; }
}
</style>

