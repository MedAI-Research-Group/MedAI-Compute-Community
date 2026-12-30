<template>
  <section class="system-monitor">
    <header class="heading">
      <div>
        <h1>宿主机监控</h1>
        <p v-if="history && history.points.length">每 {{ history.intervalSeconds }} 秒采样 · 最近更新 {{ localDateTime(history.points.at(-1).timestamp) }}</p>
      </div>
      <DevComponents />
      <NetworkPolicy />
      <el-radio-group v-model="period" aria-label="监控时间范围">
        <el-radio-button value="15m">15 分钟</el-radio-button>
        <el-radio-button value="1h">1 小时</el-radio-button>
        <el-radio-button value="6h">6 小时</el-radio-button>
        <el-radio-button value="24h">24 小时</el-radio-button>
      </el-radio-group>
    </header>
    <el-alert v-if="failed" title="暂时无法更新监控数据" type="warning" :closable="false" show-icon />
    <el-empty v-if="history && history.points.length === 0" description="正在等待主机指标采样" />
    <div v-else v-loading="!history && !failed" class="charts">
      <article v-for="chart in charts" :key="chart.id" class="chart-card medai-card">
        <div class="chart-heading">
          <h2>{{ chart.title }}</h2>
          <el-select v-if="chart.id === 'network'" v-model="nic" aria-label="网卡" size="small">
            <el-option label="所有网卡" value="" />
            <el-option v-for="name in interfaces" :key="name" :value="name" />
          </el-select>
          <el-select v-if="chart.id === 'gpu' && gpus.length > 1" v-model="gpuId" aria-label="GPU" size="small">
            <el-option v-for="gpu in gpus" :key="gpu.index" :value="gpu.index" :label="gpu.index + ' · ' + gpu.name" />
          </el-select>
        </div>
        <el-empty v-if="chart.id === 'gpu' && !gpus.length" :image-size="48" description="暂无 GPU 采样数据" />
        <VChart v-else class="chart" :option="chart.option" autoresize />
      </article>
    </div>
  </section>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import VChart from 'vue-echarts'
import { use } from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { monitorHost } from '@/api/hostSystem'
import NetworkPolicy from './NetworkPolicy.vue'
import DevComponents from './DevComponents.vue'
import { useAppearanceStore } from '@/pinia/modules/appearance'
import { chartColors } from '@/utils/chartColors'
import { displayBytes, localDateTime, percentage } from '@/utils/hostFormat'

use([LineChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer])

const appearance = useAppearanceStore()
const period = ref('15m')
const nic = ref('')
const gpuId = ref()
const history = shallowRef()
const failed = ref(false)
const points = computed(() => history.value?.points || [])
const interfaces = computed(() => [...new Set(points.value.flatMap((point) => Object.keys(point.network.byInterface)))].sort())
const gpus = computed(() => [...new Map(points.value.flatMap((point) => point.gpus || []).map((gpu) => [gpu.index, gpu])).values()].sort((a, b) => a.index - b.index))
let request
let interval

const rate = (value) => displayBytes(value, true)
const options = {
  percent: { format: percentage, max: 100 },
  bytes: { format: (value) => displayBytes(value) },
  rate: { format: rate }
}

function chart(id, title, metrics, axes = [{}]) {
  const colors = chartColors(appearance.dark)
  return {
    id, title,
    option: {
      animation: false,
      color: colors.series,
      legend: { type: 'scroll', top: 0, textStyle: { color: colors.label, fontSize: 11 } },
      tooltip: { trigger: 'axis', renderMode: 'richText', backgroundColor: colors.surface, borderColor: colors.grid, textStyle: { color: colors.text } },
      grid: { left: 62, right: axes.length > 1 ? 58 : 16, bottom: 33, top: 33 },
      xAxis: { type: 'time', axisLabel: { color: colors.label, hideOverlap: true }, axisLine: { lineStyle: { color: colors.grid } } },
      yAxis: axes.map(({ format, max }) => ({
        type: 'value', min: 0, max, splitNumber: 4, axisLabel: { color: colors.label, formatter: format },
        splitLine: { lineStyle: { color: colors.grid, type: 'dashed' } }
      })),
      series: metrics.map(([name, pick, axis = 0]) => ({
        name, type: 'line', yAxisIndex: axis, showSymbol: points.value.length < 2,
        lineStyle: { width: 2, cap: 'round', join: 'round' },
        areaStyle: metrics.length <= 2 ? { opacity: 0.07 } : undefined,
        tooltip: { valueFormatter: axes[axis].format },
        data: points.value.map((point) => [Date.parse(point.timestamp), pick(point) ?? null])
      }))
    }
  }
}

const charts = computed(() => {
  const network = (point) => nic.value ? point.network.byInterface[nic.value] : point.network
  const gpu = (point) => point.gpus?.find((item) => item.index === (gpuId.value ?? gpus.value[0]?.index))
  return [
    chart('cpu', 'CPU', [
      ['总用量', (p) => p.cpu.usedPercent], ['用户态', (p) => p.cpu.userPercent],
      ['系统态', (p) => p.cpu.systemPercent], ['I/O 等待', (p) => p.cpu.iowaitPercent], ['空闲', (p) => p.cpu.idlePercent]
    ], [options.percent]),
    chart('memory', '内存与 Swap', [
      ['内存已用', (p) => p.memory.usedBytes], ['内存可用', (p) => p.memory.availableBytes],
      ['Swap 已用', (p) => p.memory.swapUsedBytes], ['Swap 总量', (p) => p.memory.swapTotalBytes]
    ], [options.bytes]),
    chart('load', '系统负载', [
      ['1 分钟', (p) => p.load.load1], ['5 分钟', (p) => p.load.load5], ['15 分钟', (p) => p.load.load15]
    ]),
    chart('network', '网络流量', [
      ['接收', (p) => network(p)?.rxBytesPerSec], ['发送', (p) => network(p)?.txBytesPerSec]
    ], [options.rate]),
    chart('disk', '磁盘 I/O', [
      ['读取', (p) => p.diskIo.readBytesPerSec], ['写入', (p) => p.diskIo.writeBytesPerSec]
    ], [options.rate]),
    chart('gpu', 'GPU', [
      ['利用率 (%)', (p) => gpu(p)?.utilizationPercent], ['温度 (°C)', (p) => gpu(p)?.temperatureC],
      ['显存使用', (p) => gpu(p)?.memoryUsedMiB, 1], ['显存总量', (p) => gpu(p)?.memoryTotalMiB, 1]
    ], [{ max: 100 }, { format: (value) => Number.isFinite(value) ? value + ' MiB' : '—' }])
  ]
})

async function refresh(replace = false) {
  if (request && !replace) return
  request?.abort()
  const current = new AbortController()
  request = current
  try {
    const result = await monitorHost(period.value, current.signal)
    if (current.signal.aborted) return
    failed.value = result.code !== 0
    if (failed.value) return
    history.value = result.data
    if (nic.value && !interfaces.value.includes(nic.value)) nic.value = ''
    if (gpuId.value != null && !gpus.value.some((item) => item.index === gpuId.value)) gpuId.value = undefined
  } catch {
    if (!current.signal.aborted) failed.value = true
  } finally {
    if (request === current) request = undefined
  }
}

watch(period, () => refresh(true))
onMounted(() => {
  refresh()
  interval = setInterval(refresh, 5000)
})
onUnmounted(() => {
  clearInterval(interval)
  request?.abort()
})
</script>

<style scoped>
.system-monitor { display: grid; gap: 16px; }
.heading, .chart-heading { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 10px; }
h1 { margin: 0; font-size: var(--medai-title-size); letter-spacing: -.04em; }
h2 { margin: 0; font-size: 16px; }
p { margin: 6px 0 0; color: var(--medai-muted); font-size: 12px; }
.charts { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 15px; }
.chart-card { min-width: 0; padding: 20px; }
.chart-heading { min-height: 30px; margin-bottom: 7px; }
.chart-heading :deep(.el-select) { width: min(190px, 100%); }
.chart { height: 218px; }
@media (max-width: 900px) { .charts { grid-template-columns: minmax(0, 1fr); } }
</style>
