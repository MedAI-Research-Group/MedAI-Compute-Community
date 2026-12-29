<template>
  <article class="medai-card account">
    <header>
      <h2>服务器账号监控</h2>
      <nav aria-label="服务器账号">
        <button v-for="name in ['scj', 'ddf']" :key="name" type="button"
          :aria-pressed="name === account" @click="selectAccount(name)">{{ name }}</button>
      </nav>
      <span v-if="metrics" class="status" :class="{ online: !stale && metrics.sessions?.length }">
        {{ stale || !metrics.sessions ? '连接待核实' : metrics.sessions.length ? 'SSH 在线' : 'SSH 离线' }}
      </span>
      <small v-if="metrics" class="updated">{{ stamp(metrics.at) }} 采样 · 每 15 秒刷新</small>
    </header>
    <p v-if="error || stale" class="warning">{{ error || '采样已中断，以下为最近一次记录。' }}</p>
    <p v-else-if="!metrics">{{ report ? '该账号暂无采样记录' : '正在读取账号状态…' }}</p>
    <template v-if="metrics">
      <p v-if="metrics.issues.length" class="warning">{{ metrics.issues.join('、') }} 暂时无法更新</p>
      <div class="stats">
        <div><small>CPU 用量</small><b>{{ metrics.cpu == null ? '采样中' : metrics.cpu + ' 核' }}</b></div>
        <div><small>内存占用</small><b>{{ size(metrics.memory) }}</b></div>
        <div :title="'每 15 分钟统计一次，最近统计 ' + stamp(metrics.diskAt)"><small>家目录占用</small><b>{{ size(metrics.disk) }}</b></div>
        <div><small>使用中的显卡</small><b>{{ used }}</b></div>
        <div :title="'自 ' + stamp(metrics.since) + ' 起按卡累计'"><small>累计用卡时长（估算）</small><b>{{ duration(metrics.gpuSeconds) }}</b></div>
      </div>
      <p v-if="metrics.sessions?.length">当前连接 {{ metrics.sessions.join('、') }}</p>
      <p v-if="metrics.login">最近登录 {{ stamp(metrics.login.at) }} · {{ metrics.login.ip }}</p>
      <div v-for="job in report.jobs" :key="job.card + '-' + job.pid" class="row">
        <b>GPU {{ job.card }}</b><span>PID {{ job.pid }}</span>
        <span>显存 {{ job.mib == null ? '未知' : size(job.mib * 1048576) }}</span>
        <span>已观察 {{ duration(metrics.at - job.since) }}</span>
      </div>
      <div v-for="hold in report.holds" :key="hold.card" class="row">
        <b>GPU {{ hold.card }}</b><span>{{ hold.reason }}</span>
        <strong v-if="hold.until && !stale">{{ hold.until > now ? '剩余 ' + duration(hold.until - now) : '等待复核' }}</strong>
      </div>
      <p v-if="!report.holds.length && !metrics.issues.includes('预留状态')">暂无预留显卡</p>
      <details>
        <summary>近期操作记录（{{ report.events?.length || 0 }}）</summary>
        <nav aria-label="筛选操作记录">
          <button v-for="(label, key) in filters" :key="key" type="button" :aria-pressed="filter === key" @click="filter = key">{{ label }}</button>
        </nav>
        <div class="history">
          <div v-for="(event, i) in filtered" :key="i" class="row">
            <small>{{ stamp(event.at) }}</small>
            <b>{{ labels[event.kind] }}</b>
            <span v-if="event.cards">GPU {{ event.cards }}</span>
            <span v-if="event.ip">{{ event.ip }}</span>
            <span v-if="event.instanceId">实例 #{{ event.instanceId }}</span>
            <span v-if="event.pid">PID {{ event.pid }}</span>
            <span v-if="event.uid">{{ event.owner || 'UID ' + event.uid }}</span>
            <span v-if="event.duration">约 {{ duration(event.duration) }}</span>
          </div>
          <p v-if="!filtered.length">暂无相关操作</p>
        </div>
        <small>从 {{ stamp(metrics.since) }} 起按显卡累计占用时间。同卡并行进程只计一次，采样中断不计时。发送信号后进程可能仍在运行。</small>
      </details>
    </template>
  </article>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import service from '@/utils/request'

const report = shallowRef()
const account = ref('scj')
const metrics = computed(() => report.value?.metrics)
const error = ref('')
const now = ref(0)
const stale = computed(() => !!error.value || (metrics.value && now.value - metrics.value.at > 45))
const filter = ref('all')
const filters = { all: '全部', ssh: 'SSH 登录与退出', gpu: 'GPU 使用', signal: '结束请求', reserve: '归还与预留' }
const labels = {
  login: 'SSH 登录', logout: 'SSH 退出', start: '检测到 GPU 进程', end: 'GPU 进程不再占卡',
  stop: '已请求正常退出', kill: '已发送强制结束信号', denied: '结束请求被拒绝',
  host_request: '申请归还', host_return: '归还成功并预留', host_release: '主动释放',
  host_expired: '预留到期', host_changed: '原分配已变更'
}
const groups = { login: 'ssh', logout: 'ssh', start: 'gpu', end: 'gpu', stop: 'signal', kill: 'signal', denied: 'signal' }
const filtered = computed(() => (report.value?.events || []).filter(e => filter.value === 'all' || (groups[e.kind] || 'reserve') === filter.value))
const used = computed(() => {
  if (metrics.value.gpuAt !== metrics.value.at) return '待核实'
  const cards = [...new Set(report.value.jobs.map(job => job.card))]
  return cards.length ? 'GPU ' + cards.join('、') : '无'
})
function size(bytes) {
  if (bytes == null) return '—'
  if (!bytes) return '0 B'
  const i = Math.min(4, Math.floor(Math.log2(bytes) / 10))
  return (bytes / 1024 ** i).toFixed(1) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][i]
}
function duration(seconds) {
  if (seconds < 60) return seconds + ' 秒'
  const hours = Math.floor(seconds / 3600)
  return (hours ? hours + ' 小时 ' : '') + Math.floor(seconds % 3600 / 60) + ' 分钟'
}
function stamp(at) {
  return at ? new Date(at * 1000).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) : '—'
}
let timer, clock, request, offset = 0
const tick = () => { now.value = Math.floor(Date.now() / 1000) + offset }
function selectAccount(name) {
  if (name === account.value) return
  request?.abort()
  request = undefined
  report.value = undefined
  error.value = ''
  filter.value = 'all'
  account.value = name
  refresh()
}
async function refresh() {
  if (request || document.hidden) return
  const current = new AbortController()
  request = current
  try {
    const params = account.value === 'scj' ? undefined : { account: account.value }
    const result = await service.get('/hostSystem/ssh/account', { params, quiet: true, signal: current.signal, timeout: 10000 })
    if (current.signal.aborted) return
    if (result.code !== 0 || (result.data?.available && result.data.account !== account.value)) {
      if (result.code === 401 || result.msg === '没有权限') report.value = undefined
      error.value = '账号监控暂不可用，请稍后刷新。'
      return
    }
    report.value = result.data
    error.value = ''
    if (result.data?.available) {
      offset = result.data.now - Math.floor(Date.now() / 1000)
      tick()
    }
  } catch {
    if (!current.signal.aborted) error.value = '账号监控暂不可用，请稍后刷新。'
  } finally {
    if (request === current) request = undefined
  }
}
defineExpose({ refresh })
onMounted(() => {
  timer = setInterval(refresh, 15000)
  clock = setInterval(tick, 1000)
  document.addEventListener('visibilitychange', refresh)
})
onBeforeUnmount(() => {
  clearInterval(timer)
  clearInterval(clock)
  request?.abort()
  document.removeEventListener('visibilitychange', refresh)
})
</script>

<style scoped>
.account { min-width: 0; padding: 18px; font-size: 14px; }
header, .row, nav { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 16px; overflow-wrap: anywhere; }
h2 { margin: 0; font-size: 16px; }
strong { color: var(--el-color-primary); margin-left: 6px; }
.status, small, p { color: var(--medai-muted); font-size: 13px; }
.status::before { content: ''; display: inline-block; width: 7px; height: 7px; margin-right: 6px; border-radius: 50%; background: currentColor; }
.online { color: var(--el-color-success); }
.updated { margin-left: auto; }
.warning { color: var(--el-color-warning); }
.stats { display: grid; grid-template-columns: repeat(auto-fit, minmax(140px, 1fr)); gap: 16px; margin: 16px 0; background: var(--medai-secondary); border-radius: 10px; padding: 14px; }
.stats b { display: block; margin-top: 6px; font-size: 17px; font-variant-numeric: tabular-nums; }
.row, details { padding: 10px 0; border-top: 1px solid var(--el-border-color-lighter); }
details { padding-bottom: 0; margin-top: 12px; }
summary, button { cursor: pointer; font-weight: 600; }
nav { margin: 12px 0; }
button { padding: 5px 8px; border: 0; border-radius: 6px; color: var(--medai-muted); background: transparent; }
button[aria-pressed="true"] { color: var(--el-color-primary); background: var(--medai-secondary); }
.history { max-height: 330px; overflow: auto; margin-bottom: 10px; }
@media (max-width: 600px) { .updated { width: 100%; } .stats { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
</style>
