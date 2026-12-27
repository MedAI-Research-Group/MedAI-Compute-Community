<template>
  <el-button :aria-expanded="open" @click="toggle">{{ open ? '收起曲线' : '查看曲线' }}</el-button>
  <section v-if="open">
    <el-button :disabled="busy" @click="load">{{ busy ? '读取中…' : page?.more ? '继续加载样本' : '增量刷新' }}</el-button>
    <p v-if="failed" role="alert">无法读取指标，请核对账号与运行权限。</p>
    <template v-if="page">
      <p>查询于 {{ time(page.checkedAt) }} · 仅显示已写入样本</p>
      <p v-if="page.more">仍有样本待加载，当前曲线不完整。</p>
      <p v-for="warning in page.warnings" :key="warning">{{ warning }}</p>
      <label>训练指标
        <select v-model="metric">
          <option v-for="(name, id) in metrics" :key="id" :value="id">{{ name }}</option>
        </select>
      </label>
      <label>横坐标
        <select v-model="axis">
          <option value="step">步数</option>
          <option value="epoch">轮次</option>
          <option value="time">时间</option>
        </select>
      </label>
      <h4>TensorBoard · {{ metrics[metric] }}（无量纲原值）</h4>
      <p v-for="line in training" :key="line.name">{{ line.summary }}</p>
      <VChart v-if="training.some(l => l.data.length)" class="plot" autoresize :option="chart(training, axis)" />
      <BestCheckpoint :key="run" :run="run" :metric="metric" />
      <h4>平台 GPU 采样 · 显存占用（%） · 时间</h4>
      <p v-if="!memory.length">无逐卡采样</p>
      <p v-for="line in memory" :key="line.name">{{ line.summary }}</p>
      <VChart v-if="memory.some(l => l.data.some(d => d[1] != null))" class="plot" autoresize :option="chart(memory, 'time')" />
      <p>采样间隔不同。显存空值或间隔超过 {{ page.gapMs / 1000 }} 秒处断开。单点仅表示一次观测。</p>
    </template>
  </section>
</template>

<script setup>
import { computed, ref, shallowRef } from 'vue'
import { use } from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import VChart from 'vue-echarts'
import BestCheckpoint from './BestCheckpoint.vue'
import service from '@/utils/request'
import { metrics, mergeSeries, coordinates, memorySamples } from './series.mjs'

use([LineChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer])
const props = defineProps({ run: { type: String, required: true } })
const open = ref(false)
const busy = ref(false)
const failed = ref(false)
const metric = ref('loss')
const axis = ref('step')
const page = shallowRef(null)
const rows = shallowRef([])
let generation = 0
function toggle() {
  generation++
  open.value = !open.value
  page.value = null
  rows.value = []
  if (open.value) load()
}
async function load() {
  const current = generation
  busy.value = true
  failed.value = false
  try {
    const params = { series: props.run, cursor: page.value?.cursor }
    const res = await service({ url: '/instance/training', method: 'get', params })
    if (current !== generation) return
    if (res?.code !== 0 || res.data.run !== props.run) throw new Error()
    rows.value = mergeSeries(rows.value, res.data)
    page.value = res.data
  } catch {
    if (current !== generation) return
    failed.value = true
    rows.value = []
    page.value = null
  } finally {
    if (current === generation) busy.value = false
  }
}

const time = t => new Date(t).toLocaleString()
function describe(name, data, samples, unit, reason) {
  const latest = samples.reduce((best, p) => !best || p.time >= best.time ? p : best, null)
  let summary = name + ' · ' + reason
  if (latest) {
    const delay = Math.round((page.value.checkedAt - latest.time) / 1000)
    summary = name + ' · ' + data.filter(d => d[1] != null).length + ' 个样本 · 最新 ' +
      Number(latest.value.toPrecision(7)) + unit + ' · ' + time(latest.time) +
      (delay >= 0 ? '（距查询 ' + delay + ' 秒）' : '（时钟偏差）')
  }
  return { name, data, summary }
}
const training = computed(() => ['train', 'val'].map(split => {
  const data = coordinates(rows.value, metric.value, split, axis.value)
  const all = rows.value.filter(p => p.metric === metric.value && p.split === split)
  const name = split === 'train' ? '训练集' : '验证集'
  const line = describe(name, data, all, '', '无对应标签或有效样本')
  if (all.length > data.length) line.summary += ' · ' + (all.length - data.length) + ' 个样本缺少同一步的轮次'
  return line
}))
const memory = computed(() => page.value.gpu.map((samples, i) => {
  const data = memorySamples(samples, page.value.gapMs)
  return describe('GPU ' + (i + 1), data, (samples || []).filter(p => p.value != null), '%', '无有效采样')
}))
function chart(lines, x) {
  return {
    animation: false,
    legend: { type: 'scroll', textStyle: { color: '#8796ac' } },
    tooltip: { trigger: 'item', confine: true },
    grid: { left: 4, right: 22, top: 40, bottom: 8, containLabel: true },
    xAxis: { type: x === 'time' ? 'time' : 'value', scale: true, minInterval: 1, splitNumber: 3 },
    yAxis: { type: 'value', scale: true },
    series: lines.map(({ name, data }) => ({ type: 'line', name, data, symbolSize: 6, connectNulls: false }))
  }
}
</script>

<style scoped>
section { margin-block: 12px; font-size: 13px; }
label { display: inline-block; margin-right: 12px; }
select { background: var(--el-bg-color); color: inherit; padding: 5px; }
.plot { width: 100%; height: 220px; }
h4 { margin-block: 12px 4px; }
</style>
