<template>
  <div class="resources">
    <header>
      <span class="medai-tile" :class="{ gray: !running, mint: running && row.spec?.gpuCount === 0 }">
        <el-icon><Monitor /></el-icon>
      </span>
      <div class="identity">
        <strong v-if="detail">{{ row.name }}</strong>
        <button v-else type="button" @click="$emit('details')">{{ row.name }}</button>
        <small v-if="compact && row.spec">{{ metrics.slice(0, 3).map(metric => metric.spec).join(' · ') }}</small>
        <small v-else-if="image" :title="image">{{ image }}</small>
      </div>
      <span class="status" :class="{ running }">{{ status }}</span>
    </header>
    <div v-if="!compact" class="metrics">
      <div v-for="metric in metrics" :key="metric.label" class="metric" :style="{ '--tone': metric.color }" :title="metric.hint">
        <small>{{ metric.label }} <span>{{ metric.percent == null ? metric.empty : metric.percent + '%' }}</span></small>
        <b>{{ metric.spec }}</b>
        <div class="track" aria-hidden="true">
          <i v-if="metric.percent != null" :style="{ width: Math.min(100, metric.percent) + '%' }"></i>
        </div>
      </div>
    </div>
    <template v-if="detail">
      <small>实例更新 {{ localDateTime(row.UpdatedAt) }} · 工作目录测量 {{ localDateTime(directory?.measuredAt) }}</small>
      <p v-if="running && row.actualGpuDeviceIds?.length">已分配设备 · {{ row.actualGpuDeviceIds.join('、') }}</p>
    </template>
    <p v-if="directory?.measurementError">{{ directory.measurementError }}{{ directory.diskBytes != null ? '，沿用上次结果' : '' }}</p>
    <p v-if="row.recoveryReason">{{ row.recoveryReason }}</p>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { Monitor } from '@element-plus/icons-vue'
import { displayBytes, localDateTime } from '@/utils/hostFormat'

const props = defineProps({
  row: { type: Object, required: true }, directory: Object, limitGiB: Number,
  image: String, compact: Boolean, detail: Boolean
})
defineEmits(['details'])
const running = computed(() => props.row.containerStatus === 'running')
const states = { running: '运行中', exited: '已停机', stopped: '已停机', created: '待启动', restarting: '重启中', paused: '已暂停', unknown: '待核对' }
const status = computed(() => states[props.row.containerStatus] || props.row.containerStatus || '待核对')
const rate = n => Number.isFinite(n) && n >= 0 ? Math.round(n * 10) / 10 : null
const metrics = computed(() => {
  const { row, directory, limitGiB } = props
  const spec = row.spec
  const bytes = row.hasWorkspace ? directory?.diskBytes : undefined
  const hasLimit = Number.isFinite(limitGiB) && limitGiB > 0
  const live = value => running.value ? rate(value) : null
  const empty = running.value ? '—' : ''
  return [
    { label: spec?.gpuCount ? 'GPU 显存' : 'GPU', color: '#609af8',
      spec: !spec ? '待核对' : spec.gpuCount ? (spec.gpuModel || 'GPU') + ' × ' + spec.gpuCount : '无卡开发',
      percent: spec?.gpuCount ? live(row.gpuMemoryUsageRate) : null, empty: spec?.gpuCount ? empty : '' },
    { label: 'CPU', color: '#9684ef', spec: spec?.cpuCores != null ? spec.cpuCores + ' 核' : '待核对', percent: live(row.cpuUsagePercent), empty },
    { label: '内存', color: '#41b9af', spec: spec?.memoryGb != null ? spec.memoryGb + ' GiB' : '待核对', percent: live(row.memoryUsagePercent), empty },
    { label: '工作目录', color: '#90a8c1', spec: row.hasWorkspace ? displayBytes(bytes) : '未挂载',
      hint: !row.hasWorkspace ? undefined : hasLimit ? '此目录占账号工作目录配额的比例，上限 ' + limitGiB + ' GiB' : '未配置或暂时无法获取工作目录配额',
      percent: Number.isFinite(bytes) && hasLimit ? rate(bytes / (limitGiB * 1024 ** 3) * 100) : null,
      empty: row.hasWorkspace ? '—' : '' }
  ]
})
</script>

<style scoped>
.resources { min-width: 0; overflow-wrap: anywhere; color: var(--medai-text); }
header { display: flex; align-items: center; gap: 12px; }
.identity { min-width: 0; flex: 1; }
.identity small { display: block; margin-top: 3px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
strong, button { font: 650 17px/1.45 var(--medai-font); letter-spacing: -.02em; }
button { border: 0; background: transparent; color: inherit; text-align: left; padding: 0; cursor: pointer; overflow-wrap: anywhere; }
button:hover { color: var(--medai-primary); }
.status { display: flex; align-items: center; flex: none; gap: 6px; border-radius: 6px; padding: 3px 8px; font-size: 12px; color: var(--medai-muted); background: var(--medai-secondary); }
.status::before { content: ''; width: 6px; height: 6px; background: currentColor; border-radius: 50%; }
.running { color: var(--medai-success); background: var(--medai-success-bg); }
small { color: var(--medai-muted); font-size: 12px; }
.metrics { display: grid; grid-template-columns: 1.36fr repeat(3, minmax(0, 1fr)); gap: 14px; margin: 20px 0; }
.metric { min-width: 0; display: grid; grid-template-rows: auto 1fr auto; gap: 6px; font-variant-numeric: tabular-nums; }
.metric small { display: flex; align-items: center; flex-wrap: wrap; justify-content: space-between; gap: 2px; }
b { font-size: 14px; font-weight: 600; }
.track { height: 5px; overflow: hidden; border-radius: 3px; background: var(--medai-secondary); }
.track i { display: block; height: 100%; background: var(--tone); border-radius: inherit; }
p { margin: 6px 0; font-size: 13px; }
@container (max-width: 395px) {
  .metrics { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; margin: 16px 0; }
  header { gap: 8px; }
  button { font-size: 15px; }
  small { font-size: 11px; }
}
</style>
