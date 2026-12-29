<template>
  <div class="gpu-panel">
    <div class="counts">
      <strong>共 {{ cards.length }} 张</strong>
      <span v-for="item in counts" :key="item.state" :class="item.state">
        {{ item.label }} {{ item.count }} 张
      </span>
    </div>
    <div class="cards">
      <article v-for="card in cards" :key="card.index" :class="card.state" :aria-label="'GPU ' + card.index">
        <header>
          <strong>{{ card.index }} · {{ card.name }}</strong>
          <span class="badge">{{ card.previous ? '上次' + labels[card.previous] : labels[card.state] }}</span>
        </header>
        <div class="assignment" v-if="occupied.has(card.state)">
          <strong>{{ card.owner || (card.state === 'external' ? '外部占用' : '已占用') }}</strong>
          <span v-if="card.seconds != null">已用 {{ elapsed(card.seconds) }}</span>
        </div>
        <div v-else-if="!card.hostReason" class="assignment">{{ guidance[card.state] }}</div>
        <div v-if="card.hostReason" class="assignment">
          <span>{{ card.hostReason }}</span>
          <strong v-if="card.hostSeconds != null">{{ remaining(card.hostSeconds) }}</strong>
        </div>
        <div class="line">
          <span>利用率 {{ percentage(card.utilizationPercent) }}</span>
          <span>{{ card.temperatureC == null ? '—' : card.temperatureC + ' °C' }}</span>
        </div>
        <div class="track" aria-hidden="true"><div :style="{ width: percentage(card.utilizationPercent ?? 0) }"></div></div>
        <div class="line">
          <span>剩余显存</span>
          <span>{{ memory(card) }}</span>
        </div>
        <template v-if="card.state === 'idle'">
          <p v-if="card.idleHint">{{ card.idleHint }}</p>
          <el-button v-if="canQueue && card.idleCandidate && card.nodeId" type="primary" plain :disabled="busy" @click="$emit('apply', card)">申请使用</el-button>
          <p v-else-if="!card.idleHint">不符合闲置公共卡申请条件</p>
        </template>
      </article>
    </div>
    <p v-if="cards.some(card => card.state === 'idle')">占用但闲置表示连续 30 分钟未检测到 GPU 计算或显存占用。“已用”表示分配时长。</p>
  </div>
</template>

<script setup>
import { computed, onUnmounted, ref, watch } from 'vue'
import { percentage } from '@/utils/hostFormat'

const props = defineProps({ gpus: { type: Array, required: true }, status: Object, canQueue: Boolean, busy: Boolean })
defineEmits(['apply'])
const labels = {
  free: '空闲', occupied: '使用中', external: '使用中', idle: '占用但闲置',
  reserved: '已预留', checking: '复验中', failed: '复验失败', unavailable: '不可用', unknown: '待核实',
  switching: '切换中', updating: '更新中'
}
const guidance = {
  free: '可申请', reserved: '暂不可申请', checking: '正在核验，暂不分配', failed: '暂停分配，等待重新核验',
  unavailable: '暂停分配', unknown: '分配状态待核实',
  switching: '正在切换实例配置', updating: '分配状态正在更新'
}
const occupied = new Set(['occupied', 'idle', 'external'])
const age = ref(0)
let timer
watch(() => props.status, status => {
  clearInterval(timer)
  age.value = 0
  if (Object.values(status || {}).some(item => item?.hostSeconds != null)) {
    const received = Date.now()
    timer = setInterval(() => { age.value = Math.floor((Date.now() - received) / 1000) }, 1000)
  }
}, { immediate: true })
onUnmounted(() => clearInterval(timer))

function remaining(seconds) {
  const left = seconds - age.value
  if (left <= 0) return '已到期，等待核实'
  return '剩余 ' + Math.floor(left / 60) + ' 分 ' + String(left % 60).padStart(2, '0') + ' 秒'
}

const cards = computed(() => props.gpus.map(gpu => {
  const status = props.status?.[gpu.index]
  return { ...gpu, state: status?.state || 'unknown', previous: status?.state === 'updating' && status.previous,
    owner: status?.owner, seconds: status?.seconds,
    hostReason: status?.hostReason, hostSeconds: status?.hostSeconds,
    nodeId: status?.nodeId, idleCandidate: status?.idleCandidate, idleHint: status?.idleHint }
}))
const counts = computed(() => {
  const totals = { free: 0, occupied: 0, switching: 0, updating: 0, reserved: 0, checking: 0, failed: 0, unavailable: 0, unknown: 0 }
  for (const { state } of cards.value) totals[occupied.has(state) ? 'occupied' : state]++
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
.gpu-panel { container-type: inline-size; font-size: 13px; font-variant-numeric: tabular-nums; color: var(--medai-text); }
.free { --tone: var(--medai-success); --tint: var(--medai-success-bg); }
.occupied, .external { --tone: var(--medai-primary); --tint: var(--medai-soft); }
.idle, .reserved, .checking, .switching { --tone: var(--medai-warning); --tint: var(--medai-warning-bg); }
.unavailable, .failed { --tone: var(--medai-danger); --tint: var(--medai-danger-bg); }
.unknown, .updating { --tone: var(--medai-muted); --tint: var(--medai-secondary); }
.counts { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 16px; margin-bottom: 14px; }
.counts span { display: flex; align-items: center; gap: 6px; }
.counts span::before { content: ''; width: 7px; height: 7px; border-radius: 50%; background: var(--tone); }
.cards { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; }
article { display: grid; align-content: start; gap: 8px; border: 1px solid var(--medai-border); border-radius: 9px; padding: 12px; }
header, .assignment, .line { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 4px 8px; overflow-wrap: anywhere; }
.badge { font-size: 12px; color: var(--tone); background: var(--tint); padding: 2px 7px; border-radius: 5px; }
.assignment, .line, p { font-size: 12px; color: var(--medai-muted); }
.assignment { min-height: 18px; }
.assignment strong { font-size: 13px; color: var(--medai-text); }
.line span:last-child { color: var(--medai-text); }
.track { height: 4px; overflow: hidden; border-radius: 2px; background: var(--medai-ring); }
.track div { height: 100%; background: var(--medai-primary); }
p { margin: 12px 0 0; }
@container (min-width: 990px) { .cards { grid-template-columns: repeat(4, minmax(0, 1fr)); } }
@container (max-width: 475px) { .cards { grid-template-columns: minmax(0, 1fr); } }
</style>
