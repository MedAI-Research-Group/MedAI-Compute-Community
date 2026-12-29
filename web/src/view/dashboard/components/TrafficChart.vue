<template>
  <div ref="element" class="traffic-chart"></div>
</template>

<script setup>
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { init, use } from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { useAppearanceStore } from '@/pinia/modules/appearance'
import { chartColors } from '@/utils/chartColors'
import { displayBytes } from '@/utils/hostFormat'

use([LineChart, GridComponent, LegendComponent, TooltipComponent, CanvasRenderer])

const props = defineProps({ series: { type: Object, required: true } })
const appearance = useAppearanceStore()
const element = ref(null)
const formatter = new Intl.DateTimeFormat('zh-CN', {
  hour: '2-digit', minute: '2-digit', second: '2-digit', timeZone: 'Asia/Shanghai'
})
let chart
let resize

function drawChart() {
  if (!chart) return
  const { names, keys, points } = props.series
  const colors = chartColors(appearance.dark)
  chart.setOption({
    color: colors.series,
    animationDuration: 220,
    animationDurationUpdate: 220,
    tooltip: { trigger: 'axis', backgroundColor: colors.surface, borderColor: colors.grid, textStyle: { color: colors.text }, valueFormatter: (value) => displayBytes(value, true) },
    legend: { top: 2, right: 0, icon: 'circle', itemWidth: 8, itemHeight: 8, textStyle: { color: colors.label } },
    grid: { top: 36, right: 12, bottom: 26, left: 78 },
    xAxis: { type: 'category', data: points.map(({ timestamp }) => formatter.format(new Date(timestamp))), boundaryGap: false, axisLabel: { color: colors.label, hideOverlap: true }, axisLine: { lineStyle: { color: colors.grid } }, axisTick: { show: false } },
    yAxis: { type: 'value', min: 0, minInterval: 1, splitNumber: 4, axisLabel: { color: colors.label, formatter: (value) => displayBytes(value, true) }, splitLine: { lineStyle: { color: colors.grid, type: 'dashed' } } },
    series: keys.map((key, index) => ({
      type: 'line', name: names[index], data: points.map((point) => point[key] ?? null),
      smooth: true, showSymbol: points.length < 2, lineStyle: { width: 2 }, areaStyle: {
        color: {
          type: 'linear', x: 0, y: 0, x2: 0, y2: 1,
          colorStops: [{ offset: 0, color: colors.series[index] }, { offset: 1, color: 'transparent' }]
        },
        opacity: 0.18
      }
    }))
  }, { replaceMerge: ['series'] })
}

watch([() => props.series, () => appearance.dark], drawChart)
onMounted(() => {
  chart = init(element.value)
  drawChart()
  resize = new ResizeObserver(() => chart?.resize())
  resize.observe(element.value)
})

onUnmounted(() => {
  resize?.disconnect()
  chart?.dispose()
  chart = undefined
})
</script>

<style scoped>
.traffic-chart { width: 100%; height: 100%; }
</style>
