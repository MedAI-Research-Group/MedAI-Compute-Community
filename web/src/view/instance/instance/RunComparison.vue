<template>
  <section aria-label="运行对比">
    <strong>运行对比 · 已选 {{ runs.length }} 个批次</strong>
    <el-button link type="primary" @click="$emit('clear')">清空选择</el-button>
    <p v-if="runs.length < 2">再勾选一个批次即可对比。切换实验筛选会保留选择。</p>
    <template v-else>
      <el-button :disabled="busy" @click="load">{{ busy ? '读取中…' : pages.some(p => p.more) ? '继续加载对比样本' : '刷新对比' }}</el-button>
      <p v-if="failed" role="alert">无法读取对比，请核对账号与运行权限后重试。</p>
      <template v-if="pages.length">
        <div v-for="p in pages" :key="p.run">
          <p>#{{ p.id }} · {{ p.experiment || '历史登记' }} · 批次 {{ p.run }} · 查询于 {{ new Date(p.checkedAt).toLocaleString() }}</p>
          <p v-if="p.more">样本尚未加载完整</p>
          <p v-for="warning in p.warnings" :key="warning">{{ warning }}</p>
        </div>
        <label>对比指标
          <select v-model="metric">
            <option v-for="(name, id) in choices" :key="id" :value="id">{{ name }}</option>
          </select>
        </label>
        <template v-if="metric !== 'gpu'">
          <label>数据划分
            <select v-model="split">
              <option value="train">训练集</option>
              <option value="val">验证集</option>
            </select>
          </label>
          <label>对比坐标
            <select v-model="axis">
              <option v-for="(name, id) in axes" :key="id" :value="id">{{ name }}</option>
            </select>
          </label>
        </template>
        <h4>{{ metric === 'gpu' ? '平台采样' : 'TensorBoard' }} · {{ choices[metric] }}（{{ unit }}） · {{ axes[x] }}</h4>
        <p v-for="warning in result.warnings" :key="warning" class="warning">{{ warning }}</p>
        <p v-if="observed < 2">有效批次不足，无法直接比较。</p>
        <p v-for="line in summaries" :key="line">{{ line }}</p>
        <VChart v-if="summaries.length" class="plot" autoresize :option="chart" :update-options="{ notMerge: true }" />
        <p>仅显示实测点，不插值。请核对单位和数据划分，平台无法验证自填标签的实际含义。</p>
        <h4>超参数与版本 · 未知项无法确认是否相同</h4>
        <div class="scroll">
          <table>
            <thead><tr><th>配置</th><th v-for="r in runs" :key="r.run">#{{ r.id }}</th></tr></thead>
            <tbody>
              <tr v-for="row in fields" :key="row.label" :class="{ changed: row.changed }">
                <th>{{ row.label }} <small v-if="row.changed">差异</small></th>
                <td v-for="(value, i) in row.values" :key="i">{{ value }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </template>
  </section>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { use } from 'echarts/core'
import { ScatterChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import VChart from 'vue-echarts'
import service from '@/utils/request'
import { metrics, mergeSeries } from './series.mjs'
import { compareSeries, configuration, ratios } from './comparison.mjs'

use([ScatterChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer])
const props = defineProps({ runs: { type: Array, required: true } })
defineEmits(['clear'])
const pages = shallowRef([])
const failed = ref(false)
const busy = ref(false)
let request
watch(() => props.runs, () => {
  request?.abort()
  pages.value = []
  if (props.runs.length >= 2) load()
}, { immediate: true })
onBeforeUnmount(() => request?.abort())

async function load() {
  request = new AbortController()
  const { signal } = request
  const previous = pages.value
  pages.value = []
  busy.value = true
  failed.value = false
  try {
    const next = []
    for (const { id, run, experiment } of props.runs) {
      const old = previous.find(p => p.run === run)
      const params = { series: run, cursor: old?.cursor }
      const res = await service({ url: '/instance/training', method: 'get', params, signal, quiet: true })
      if (res?.code !== 0 || res.data.run !== run) throw new Error()
      next.push({ ...res.data, id, experiment, points: mergeSeries(old?.points || [], res.data) })
    }
    if (!signal.aborted) pages.value = next
  } catch {
    if (!signal.aborted) failed.value = true
  } finally {
    if (!signal.aborted) busy.value = false
  }
}

const choices = { ...metrics, gpu: '逐卡显存占用' }
const axes = { step: '步数', epoch: '轮次', time: '时间' }
const metric = ref('loss')
const axis = ref('step')
const split = ref('train')
const x = computed(() => metric.value === 'gpu' ? 'time' : axis.value)
const unit = computed(() => metric.value === 'gpu' ? '%' : ratios.includes(metric.value) ? '0–1 比例' : '无量纲原值')
const fields = computed(() => configuration(props.runs))
const result = computed(() => compareSeries(pages.value, metric.value, split.value, x.value))
const samples = computed(() => result.value.lines.map(({ id, name, data }) => ({
  id, name, data: data.filter(([, y]) => Number.isFinite(y))
})).filter(l => l.data.length))
const observed = computed(() => new Set(samples.value.map(l => l.id)).size)
const summaries = computed(() => samples.value.map(({ name, data }) =>
  name + ' · ' + data.length + ' 个样本 · 末值 ' + Number(data.at(-1)[1].toPrecision(7))))
const chart = computed(() => ({
  animation: false,
  legend: { type: 'scroll', textStyle: { color: '#8796ac' } },
  tooltip: { trigger: 'item', confine: true },
  grid: { left: 4, right: 24, top: 40, bottom: 8, containLabel: true },
  xAxis: { type: x.value === 'time' ? 'time' : 'value', scale: true, minInterval: 1, splitNumber: 3 },
  yAxis: { type: 'value', scale: true },
  series: samples.value.map(({ name, data }) => ({ type: 'scatter', name, data, symbolSize: 7 }))
}))
</script>

<style scoped>
section { padding: 12px 0; overflow-wrap: anywhere; font-size: 13px; }
p { margin: 6px 0; }
label { display: inline-block; margin: 6px 8px 6px 0; }
select { padding: 5px; background: var(--el-bg-color); color: inherit; }
.plot { height: 250px; width: 100%; }
.scroll { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; }
th, td { min-width: 96px; max-width: 180px; padding: 6px; text-align: left; white-space: pre-line; border: 1px solid var(--el-border-color); }
.changed { background: var(--el-fill-color-light); }
.warning, small { color: var(--el-color-warning-dark-2); }
</style>
