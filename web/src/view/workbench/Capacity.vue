<template>
  <section class="capacity">
    <div class="row">
      <h1 class="medai-page-title">算力与配额</h1>
      <el-button :loading="loading" :icon="RefreshRight" @click="refresh">刷新</el-button>
    </div>
    <div class="medai-card panel">
      <div class="row">
        <h2>我的计算配额</h2>
        <div class="tools">
          <StorageQuota />
          <GPUUsage v-if="eligible" />
        </div>
      </div>
      <p v-if="errors.quota" role="alert">暂时无法读取计算配额，请刷新重试。</p>
      <div v-else-if="account" class="metrics">
        <div v-for="[key, label] in quotaFields(quota.hasGPU)" :key="key">
          <span>{{ label }} · 可用</span>
          <strong>{{ account.available?.[key] ?? '—' }} <small>/ {{ account.limit?.[key] ?? '未配置' }}</small></strong>
          <div class="meter"><i :style="{ width: ratio(key) + '%' }"></i></div>
          <small>已用 {{ account.used?.[key] ?? '—' }} · 预留 {{ account.reserved?.[key] ?? '—' }}</small>
        </div>
      </div>
      <p v-else>{{ loading ? '正在读取配额…' : '未找到当前账号的计算配额，请联系管理员。' }}</p>
      <p v-if="account?.unverified" role="alert">已有实例规格暂时无法核实，请联系管理员。</p>
    </div>
    <div v-if="eligible" class="medai-card panel">
      <div class="row">
        <h2>我的排队与预约</h2>
        <div class="tools">
          <GPUGrant ref="grant" @changed="updated" />
          <GPUQueue ref="queue" :rows="targets" :load-targets="loadTargets" @refresh="refresh" />
        </div>
      </div>
      <p v-if="errors.queue" role="alert">排队信息读取失败，请刷新重试。</p>
      <template v-else-if="report">
        <p v-if="report.capacity?.paused" role="alert">节点暂停新增 GPU 分配，仍可使用无卡环境。</p>
        <p v-else>当前可分配 {{ report.capacity?.available ?? '—' }} 张 GPU。获批额度后仍需等待实际分配。</p>
        <div v-for="item in active" :key="item.id" class="row request">
          <div>
            <strong>实例 #{{ item.instanceId }} · {{ item.gpus }} 张 GPU</strong>
            <p v-if="item.status === 'authorization'">待授权期间不占卡、不计排位</p>
            <p v-else-if="item.status === 'held'">领取截止 {{ localDateTime(item.deadline) }}</p>
            <p v-else-if="item.startsAt">{{ localDateTime(item.startsAt) }} 至 {{ localDateTime(item.endsAt) }}</p>
            <p v-else-if="item.position">当前第 {{ item.position }} 位，前方 {{ item.ahead }} 个账号</p>
          </div>
          <div class="tools">
            <span class="state">{{ states[item.status] }}</span>
            <el-button link type="primary" @click="item.status === 'authorization' ? grant.open(item.instanceId) : queue.open()">
              {{ item.status === 'authorization' ? '查看授权' : '查看队列' }}
            </el-button>
          </div>
        </div>
        <p v-if="!active.length" class="empty">当前没有排队或预约中的实例</p>
      </template>
      <p v-else>正在读取队列…</p>
    </div>
    <p v-else>当前账号尚未开通实例自助操作，请联系管理员核对权限。</p>
    <p v-if="errors.sharing" role="alert">暂时无法核对显卡归属，请刷新重试。</p>
    <div v-else-if="sharing?.contributor && eligible" class="medai-card panel row">
      <div><h2>我的贡献卡</h2><p>收回借出的显卡可能关闭借用实例，请先核对影响。</p></div>
      <MyGPUs :report="sharing" @refresh="refresh" />
    </div>
  </section>
</template>

<script setup>
import { computed, inject, nextTick, onBeforeUnmount, onMounted, provide, reactive, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { RefreshRight } from '@element-plus/icons-vue'
import { useUserStore } from '@/pinia/modules/user'
import { getQuota, quotaFields } from '@/api/instance/computeQuota'
import { getSharing } from '@/api/instance/gpuSharing'
import { getInstanceList } from '@/api/instance/instance'
import { localDateTime } from '@/utils/hostFormat'
import service from '@/utils/request'
import GPUGrant from '../instance/instance/GPUGrant.vue'
import GPUQueue from '../instance/instance/GPUQueue.vue'
import GPUUsage from '../instance/instance/GPUUsage.vue'
import MyGPUs from '../instance/instance/MyGPUs.vue'
import StorageQuota from '../workDirectories/StorageQuota.vue'
import { taskContext } from './useTasks'

const user = useUserStore()
const tasks = inject(taskContext)
const route = useRoute()
const router = useRouter()
const eligible = computed(() => user.canManageInstances || user.canCreateInstances)
const states = { queued: '排队中', authorization: '待多卡授权', booked: '预约已确认', held: '等待领取', starting: '启动中' }
const loading = ref(false)
const errors = reactive({})
const targets = shallowRef([])
const sharing = shallowRef()
provide('gpuSharing', sharing)
const quota = shallowRef()
const account = computed(() => quota.value?.accounts?.[0])
const report = shallowRef()
const active = computed(() => (report.value?.requests || []).filter(item => item.mine && Object.hasOwn(states, item.status)))
const queue = ref()
const grant = ref()
function ratio(key) {
  const { limit, used, reserved } = account.value
  return limit?.[key] ? Math.min(100, 100 * ((used?.[key] || 0) + (reserved?.[key] || 0)) / limit[key]) : 0
}
async function loadTargets() {
  const userId = user.userInfo.ID
  const [result, cards] = await Promise.all([getInstanceList({ page: 1, pageSize: 0, userId, mine: true }), getSharing()])
  if (user.userInfo.ID !== userId || result.code !== 0 || cards.code !== 0) return false
  targets.value = (result.data.list || []).filter(row => row.userId === userId)
  sharing.value = cards.data
  return true
}
let request
async function refresh() {
  request?.abort()
  request = new AbortController()
  const { signal } = request
  loading.value = true
  async function read(key, source, target) {
    try {
      const result = await source
      if (signal.aborted) return
      if (result.code !== 0 || !result.data) throw new Error()
      errors[key] = false
      target.value = result.data
    } catch {
      if (!signal.aborted) errors[key] = true
    }
  }
  const reads = [read('quota', getQuota(signal), quota)]
  if (eligible.value) {
    reads.push(read('queue', service.get('/instance/gpuQueue', { signal, quiet: true }), report))
    reads.push(read('sharing', getSharing(signal), sharing))
  }
  await Promise.all(reads)
  if (!signal.aborted) loading.value = false
}
function updated() {
  refresh()
  tasks.refresh()
}
watch(() => route.query.tool, async tool => {
  if (!eligible.value || !['queue', 'grant'].includes(tool)) return
  await nextTick()
  if (tool === 'grant') grant.value?.open()
  else queue.value?.open()
  router.replace({ name: 'capacity' })
}, { immediate: true })
onMounted(refresh)
onBeforeUnmount(() => request?.abort())
</script>

<style scoped>
.capacity { display: grid; gap: 18px; grid-template-columns: minmax(0, 1fr); color: var(--medai-text); }
.panel { padding: 22px; }
.row, .tools { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.row { justify-content: space-between; }
.tools :deep(.el-button) { margin: 0; }
h2 { font-size: 16px; margin: 0; }
p, small, .metrics span { color: var(--medai-muted); font-size: 13px; margin: 6px 0 0; font-weight: 400; }
.metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(130px, 1fr)); gap: 20px; margin: 18px 0 0; }
.metrics strong { font-size: 24px; display: block; margin-top: 6px; font-variant-numeric: tabular-nums; }
.meter { background: var(--medai-secondary); border-radius: 8px; overflow: hidden; margin: 10px 0; }
.meter i { display: block; height: 5px; background: var(--medai-primary); }
.request { padding-top: 16px; border-top: 1px solid var(--medai-rule); margin-top: 16px; font-size: 14px; }
.state { font-size: 12px; color: var(--medai-primary); background: var(--medai-soft); padding: 4px 8px; border-radius: 6px; }
.empty { padding: 25px 0 10px; text-align: center; }
@media(max-width: 620px) { .panel { padding: 15px; } .metrics { gap: 14px; } }
</style>
