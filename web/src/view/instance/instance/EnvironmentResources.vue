<template>
  <div class="resources">
    <header>
      <strong>{{ row.name }}</strong>
      <el-tag :type="running ? 'success' : 'info'">{{ status }}</el-tag>
      <small>实例更新 {{ localDateTime(row.UpdatedAt) }}</small>
    </header>
    <div class="metrics">
      <div v-for="metric in metrics" :key="metric.label">
        <small>{{ metric.label }}</small>
        <b>{{ metric.spec }}</b>
        <span>{{ metric.sample }}</span>
      </div>
    </div>
    <p v-if="running && row.actualGpuDeviceIds?.length">已分配设备 · {{ row.actualGpuDeviceIds.join('、') }}</p>
    <p v-if="row.recoveryReason">{{ row.recoveryReason }}</p>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { displayBytes, localDateTime } from '@/utils/hostFormat'

const props = defineProps({ row: { type: Object, required: true }, directory: Object })
const running = computed(() => props.row.containerStatus === 'running')
const states = { running: '运行中', exited: '已停机', stopped: '已停机', created: '待启动', restarting: '重启中', paused: '已暂停', unknown: '待核对' }
const status = computed(() => states[props.row.containerStatus] || props.row.containerStatus || '待核对')
function usage(value, label) {
  if (!running.value) return '暂无实时用量'
  return Number.isFinite(value) ? label + ' ' + value + '%' : '等待采样'
}
const metrics = computed(() => {
  const { row, directory } = props
  const spec = row.spec
  return [
    { label: 'GPU 规格', spec: !spec ? '待核对' : spec.gpuCount ? (spec.gpuModel || 'GPU') + ' × ' + spec.gpuCount : '无卡开发',
      sample: spec?.gpuCount ? usage(row.gpuMemoryUsageRate, '显存') : '—' },
    { label: 'CPU 上限', spec: spec ? spec.cpuCores + ' 核' : '待核对', sample: usage(row.cpuUsagePercent, '已用') },
    { label: '内存上限', spec: spec ? spec.memoryGb + ' GiB' : '待核对', sample: usage(row.memoryUsagePercent, '已用') },
    { label: '工作目录 /data', spec: displayBytes(directory?.diskBytes),
      sample: directory?.measuredAt ? localDateTime(directory.measuredAt) : row.hasWorkspace ? '暂无统计' : '未挂载' }
  ]
})
</script>

<style scoped>
.resources { overflow-wrap: anywhere; line-height: 1.5; color: var(--el-text-color-primary); }
header { display: flex; align-items: center; gap: 6px 12px; flex-wrap: wrap; }
strong { font-size: 17px; }
small, span { color: var(--el-text-color-regular); font-size: 12px; }
header small { margin-left: auto; }
.metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(120px, 45%), 1fr)); gap: 8px; margin: 12px 0; }
.metrics div { display: grid; align-content: start; gap: 3px; padding: 10px; border-radius: 8px; background: var(--el-fill-color-light); }
b { font-size: 16px; font-variant-numeric: tabular-nums; }
p { margin: 6px 0; }
</style>
