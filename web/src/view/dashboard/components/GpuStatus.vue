<template>
  <div class="gpu-panel">
    <div class="counts">
      <strong>共 {{ cards.length }} 张</strong>
      <span v-for="item in counts" :key="item.state" :class="item.state">
        {{ item.label }} {{ item.count }} 张
      </span>
      <small v-if="admin">右上角开关控制新申请，关闭不影响运行中的任务</small>
    </div>
    <div class="cards">
      <article v-for="card in cards" :key="card.index" :class="card.mode" :aria-label="'GPU ' + card.index">
        <div class="identity">
          <header>
            <strong>{{ card.index }} · {{ card.name }}</strong>
            <div class="tools">
              <span class="badge">{{ card.previous ? '上次' + labels[card.previous] : labels[card.mode] }}</span>
              <button v-if="admin && card.controlKey && card.controlNode" type="button" role="switch" class="request-switch"
                :aria-label="'GPU ' + card.index + ' 允许申请'" :aria-checked="!card.requestsPaused"
                :title="card.requestsPaused ? '恢复申请，仍需满足分配条件' : '暂停新申请，保留运行中的任务'"
                :disabled="!!pendingKey" :aria-busy="pendingKey === card.controlKey"
                @click="$emit('toggle', card)"><span aria-hidden="true">{{ card.requestsPaused ? '关' : '开' }}</span></button>
            </div>
          </header>
          <div class="assignment">
            <strong>{{ card.title }}</strong>
            <span v-if="card.duration" :title="card.durationNote">{{ card.duration }}</span>
          </div>
        </div>
        <div class="metrics">
          <div class="line">
            <span>利用率 <b>{{ percentage(card.utilizationPercent) }}</b></span>
            <span>{{ card.temperatureC == null ? '—' : card.temperatureC + ' °C' }}</span>
          </div>
          <div class="track" aria-hidden="true"><div :style="{ width: percentage(card.utilizationPercent ?? 0) }"></div></div>
          <div class="line">
            <span>剩余显存</span>
            <b>{{ memory(card) }}</b>
          </div>
        </div>
        <footer>
          <div>
            <strong v-if="card.timing" class="timing">
              <svg width="14" height="14" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
                <circle cx="10" cy="10" r="8"/><path d="M10 5.5V10l3 2"/>
              </svg>
              {{ card.timing }}
            </strong>
            <strong v-if="card.requestsPaused && card.mode !== 'paused'" class="pause-note">已暂停申请</strong>
            <span class="hint">{{ card.hint }}</span>
          </div>
          <button v-if="admin && card.canVerify && card.controlNode && card.controlKey" type="button"
            :disabled="!!verifyingKey || !!pendingKey" :aria-busy="verifyingKey === card.controlKey"
            title="独占空闲设备进行验证，可能需要两分钟，不改变申请开关"
            @click="$emit('verify', card)">{{ verifyingKey === card.controlKey ? '复验中…' : '手动复验' }}</button>
          <button v-if="canQueue && card.action && !card.requestsPaused" type="button" :disabled="busy || !!pendingKey"
            @click="$emit('apply', card.state === 'idle' ? card : null)">{{ card.action }}</button>
        </footer>
      </article>
    </div>
    <p v-if="cards.some(card => !card.requestsPaused && ['idle', 'quiet'].includes(card.mode))">
      公共卡和借用中的贡献卡连续 30 分钟无计算和显存占用后可申请。贡献卡仅限同组成员申请，外部占用不可申请。优先分配空闲卡，缺卡时才复核闲置实例。
    </p>
  </div>
</template>

<script setup>
import { computed, onUnmounted, ref, watch } from 'vue'
import { percentage } from '@/utils/hostFormat'

const props = defineProps({
  gpus: { type: Array, required: true }, status: Object, canQueue: Boolean, busy: Boolean,
  admin: Boolean, pendingKey: String, verifyingKey: String
})
defineEmits(['apply', 'toggle', 'verify'])
const labels = {
  free: '空闲', occupied: '使用中', external: '使用中', idle: '占用但闲置', quiet: '暂时闲置',
  reserved: '已预留', checking: '复验中', failed: '复验失败', unavailable: '不可用', unknown: '待核实',
  switching: '切换中', updating: '更新中', waiting: '专属预留', running: '优先使用中', cooldown: '闲置保护中',
  pending: '等待归还', paused: '暂停申请'
}
const guidance = {
  reserved: '已为其他请求保留，暂不可申请', checking: '正在核验，暂不分配', failed: '暂停分配，等待重新核验',
  unavailable: '当前暂停分配', unknown: '分配状态待核实',
  switching: '正在切换实例配置', updating: '分配状态正在更新'
}
const occupied = new Set(['occupied', 'idle', 'external'])
const age = ref(0)
let timer
watch(() => props.status && props.gpus, sample => {
  clearInterval(timer)
  age.value = 0
  if (!sample) return
  const received = Date.now()
  timer = setInterval(() => { age.value = Math.floor((Date.now() - received) / 1000) }, 1000)
}, { immediate: true })
onUnmounted(() => clearInterval(timer))

function remaining(seconds) {
  return Math.floor(seconds / 60) + ' 分 ' + String(seconds % 60).padStart(2, '0') + ' 秒'
}

function describe(gpu) {
  const status = props.status?.[gpu.index]
  const state = status?.requestsPaused && status.state === 'free' ? 'paused' : status?.state || 'unknown'
  const card = { ...gpu, ...status, state, mode: state, previous: state === 'updating' && status?.previous,
    title: status?.contributed ? '贡献卡' : '平台显卡',
    hint: status?.unavailableHint || guidance[state] }
  const observed = card.observedSeconds == null ? '' : elapsed(card.observedSeconds + age.value)
  if (occupied.has(state)) {
    card.title = card.owner || (state === 'external' ? '外部占用' : '已占用')
    if (card.seconds != null) card.duration = '已分配 ' + elapsed(card.seconds + age.value)
    else if (state === 'external' && observed) card.duration = '已观测 ' + observed
  } else if (observed && status.state !== 'free' && state === 'paused') {
    card.duration = '已暂停 ' + observed
    card.durationNote = '从最近一次连续监测到暂停申请时开始计算'
  } else if (observed && state !== 'paused') {
    card.duration = (state === 'free' ? '已空闲 ' : '已持续 ') + observed
    card.durationNote = '从最近一次连续监测到该状态时开始计算'
  }
  if (card.hostReason) {
    const phase = card.hostPhase
    card.mode = ({ waiting: 'waiting', idle: 'cooldown', running: 'running', pending: 'pending' })[phase] || state
    if (!occupied.has(state)) card.title = card.hostAccount || '优先用户'
    if (phase === 'running' && observed) card.duration = '已使用 ' + observed
    if (phase === 'waiting' || phase === 'idle') {
      card.duration = phase === 'waiting' ? '预留 120 分钟' : '保护 60 分钟'
      card.durationNote = ''
    }
    if (card.hostSeconds != null) {
      const left = card.hostSeconds - age.value
      card.timing = left > 0 ? '剩余 ' + remaining(left) : '已到期，等待核实'
    }
    card.hint = occupied.has(state) && card.hostAccount ? card.hostAccount + ' · ' + card.hostReason : card.hostReason
    return card
  }
  if (state === 'paused') {
    card.title = card.contributed ? '贡献卡' : '公共卡'
    card.hint = '管理员已暂停申请'
  } else if (state === 'free') {
    card.title = card.contributed ? '贡献卡' : '公共卡'
    card.hint = card.contributed ? '按贡献卡借用规则申请' : '可申请'
    card.action = '申请 GPU'
  } else if (state === 'idle' || (state === 'occupied' && card.idleSeconds != null)) {
    if (state === 'occupied') card.mode = 'quiet'
    card.timing = card.idleSeconds == null ? '已闲置至少 30 分钟'
      : '已闲置' + (card.idleLowerBound ? '至少 ' : ' ') + elapsed(card.idleSeconds + age.value)
    if (state === 'idle') {
      const eligible = card.idleCandidate && card.nodeId
      if (eligible) card.action = '申请使用'
      card.hint = card.idleHint || (eligible
        ? (card.contributed ? '贡献卡，需同意借用' : '缺卡时复核归还')
        : (card.contributed ? '暂不符合贡献卡借用条件' : '不符合闲置公共卡申请条件'))
    } else if (card.idleWait != null) {
      const left = card.idleWait - age.value
      card.hint = left > 0 ? '距可申请约 ' + remaining(left) : '等待确认连续闲置'
    } else {
      card.hint = '等待确认申请条件'
    }
  } else if (state === 'external') {
    card.hint = '外部占用期间不可申请'
  } else if (occupied.has(state)) {
    card.hint = gpu.utilizationPercent > 0 ? '正在计算，暂不可申请'
      : gpu.memoryUsedMiB > 0 ? '仍有显存占用，暂不可申请' : '等待确认连续闲置'
  }
  if (card.requestsPaused && occupied.has(state)) card.hint = '当前任务不受影响'
  return card
}

const cards = computed(() => props.gpus.map(describe))
const counts = computed(() => {
  const totals = { free: 0, occupied: 0, paused: 0, switching: 0, updating: 0, reserved: 0, checking: 0, failed: 0, unavailable: 0, unknown: 0 }
  for (const { state, mode } of cards.value) totals[occupied.has(state) || mode === 'running' ? 'occupied' : state]++
  return Object.entries(totals)
    .filter(([state, count]) => count || (['free', 'occupied'].includes(state) && !totals.unknown && !totals.updating && !totals.switching))
    .map(([state, count]) => ({ state, count, label: state === 'occupied' ? '占用' : labels[state] }))
})

function elapsed(seconds) {
  const minutes = Math.floor(seconds / 60)
  if (minutes < 1) return '不足 1 分钟'
  if (minutes < 60) return minutes + ' 分钟'
  const hours = Math.floor(minutes / 60)
  if (hours >= 24) return Math.floor(hours / 24) + ' 天 ' + hours % 24 + ' 小时'
  return hours + ' 小时 ' + minutes % 60 + ' 分钟'
}

function memory({ memoryTotalMiB: total, memoryUsedMiB: used }) {
  if (!Number.isFinite(total) || !Number.isFinite(used) || total <= 0 || used < 0 || used > total) return '—'
  return ((total - used) / 1024).toFixed(1) + ' / ' + (total / 1024).toFixed(1) + ' GiB'
}
</script>

<style scoped>
.gpu-panel { container-type: inline-size; font-size: 13px; line-height: 1.5; font-variant-numeric: tabular-nums; color: var(--medai-text); }
.free { --tone: var(--medai-success); --tint: var(--medai-success-bg); }
.occupied, .external, .running { --tone: var(--medai-primary); --tint: var(--medai-soft); }
.idle, .quiet, .checking, .switching, .pending { --tone: var(--medai-warning); --tint: var(--medai-warning-bg); }
.reserved, .waiting, .cooldown { --tone: light-dark(#7340b8, #d1b5ff); --tint: light-dark(#f4efff, #33264d); }
.unavailable, .failed { --tone: var(--medai-danger); --tint: var(--medai-danger-bg); }
.unknown, .updating, .paused { --tone: var(--medai-muted); --tint: var(--medai-secondary); }
.counts { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 16px; margin-bottom: 14px; }
.counts span, .timing { display: flex; align-items: center; gap: 6px; }
.counts span::before { content: ''; width: 7px; height: 7px; border-radius: 50%; background: var(--tone); }
.counts small { margin-left: auto; color: var(--medai-muted); font-size: 12px; }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 260px), 1fr)); gap: 12px; }
article { display: flex; flex-direction: column; min-width: 0; gap: 12px; border: 1px solid var(--medai-border); border-radius: 10px; padding: 14px; background: var(--medai-surface); }
header, .assignment, .line, footer { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 4px 8px; overflow-wrap: anywhere; }
header strong { font-size: 14px; }
.tools { display: flex; gap: 8px; align-items: center; }
.request-switch { position: relative; display: flex; align-items: center; justify-content: flex-end; width: 42px; height: 22px; padding: 0 6px; font: inherit; font-size: 11px; font-weight: 600; border: 0; border-radius: 999px; color: white; background: #64748b; cursor: pointer; }
.request-switch::after { content: ''; position: absolute; left: 3px; width: 16px; height: 16px; background: white; border-radius: 50%; }
.request-switch[aria-checked="true"] { background: #047857; justify-content: flex-start; }
.request-switch[aria-checked="true"]::after { left: 23px; }
.request-switch:focus-visible { outline: 2px solid var(--medai-primary); outline-offset: 3px; }
.pause-note { display: block; font-size: 12px; color: var(--medai-muted); }
.badge { font-size: 12px; font-weight: 550; color: var(--tone); background: var(--tint); padding: 3px 9px; border-radius: 6px; }
.assignment, .line, p, .hint { font-size: 12px; color: var(--medai-muted); }
.assignment { min-height: 20px; margin-top: 7px; }
.assignment strong { font-size: 13px; font-weight: 550; color: var(--medai-text); }
.line b, .line span:last-child { font-weight: 500; color: var(--medai-text); }
.track { margin: 5px 0 7px; height: 6px; overflow: hidden; border-radius: 999px; background: var(--medai-border); }
.track div { height: 100%; border-radius: inherit; background: var(--medai-primary); }
footer { border-top: 1px solid var(--medai-border); padding-top: 10px; min-height: 50px; margin-top: auto; }
footer > div { flex: 1 1 126px; }
.timing { color: var(--tone); font-weight: 600; }
.timing svg { flex-shrink: 0; }
.hint { display: block; }
footer button { font: inherit; font-size: 12px; font-weight: 550; padding: 6px 12px; color: var(--medai-action-text); border: 1px solid var(--medai-action); border-radius: 7px; background: var(--medai-action); cursor: pointer; }
button:hover { opacity: .85; }
button:disabled { opacity: .5; cursor: wait; }
p { margin: 12px 0 0; }
@container (min-width: 533px) and (max-width: 803px) {
  article:last-child:nth-child(odd) { grid-column: 1 / -1; display: grid; grid-template-columns: 1fr 1fr; column-gap: 26px; }
  article:last-child:nth-child(odd) footer { grid-column: 1 / -1; min-height: unset; }
}
</style>
