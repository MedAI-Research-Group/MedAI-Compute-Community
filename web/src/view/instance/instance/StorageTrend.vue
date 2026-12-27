<template>
  <section aria-label="存储增长趋势">
    <h2>存储增长趋势</h2>
    <div class="kinds">
      <button v-for="(label, key) in kinds" :key="key" type="button" :aria-pressed="kind === key" @click="kind = key">{{ label }}</button>
    </div>
    <p>{{ trend.earliest[kind] ? '最早可用 ' + trend.earliest[kind] : '暂无可用历史' }} · 每日一次，按已分配磁盘块计量。{{ kind === 'public' ? '全平台公开库只计一次。' : '按所选成员汇总，包含闲置工作目录，不按节点或设备拆分。' }}</p>
    <p>色条表示用量，增减与区间内前一日比较。缺样时不计算增减。</p>
    <ol tabindex="0" aria-label="每日存储用量">
      <li v-for="{ day, point } in rows" :key="day">
        <time :datetime="day">{{ day }}</time>
        <template v-if="point.status === 'ok'">
          <strong>{{ size(point.usedBytes) }}</strong>
          <span>{{ point.deltaBytes == null ? '无可比数据' : (point.deltaBytes > 0 ? '+' : '') + size(point.deltaBytes) }}</span>
          <i><i :style="{ width: 100 * point.usedBytes / peak + '%' }" /></i>
          <small>
            <template v-if="kind === 'workspace'">闲置 {{ size(point.idleBytes) }} · </template>
            {{ point.limitGiB ? '额度 ' + point.limitGiB + ' GiB' + (point.enforced ? '（已生效）' : '（未全部核实）') : '额度未完整配置' }}
          </small>
        </template>
        <span v-else>{{ point.status === 'history' ? '历史不足' : '采集缺失' }}</span>
      </li>
    </ol>
  </section>
</template>

<script setup>
import { computed, ref } from 'vue'

const props = defineProps({ trend: { type: Object, required: true } })
const kinds = { workspace: '工作目录', private: '私有数据集', public: '公开数据集' }
const kind = ref('workspace')
const rows = computed(() => props.trend.days.map(day => ({ day: day.day, point: day[kind.value] })).reverse())
const peak = computed(() => Math.max(1, ...rows.value.map(({ point }) => point.usedBytes || 0)))
function size(bytes) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let index = 0
  while (Math.abs(bytes) >= 1024 && index < units.length - 1) {
    bytes /= 1024
    index++
  }
  return Number(bytes.toFixed(2)) + ' ' + units[index]
}
</script>

<style scoped>
section { margin: 18px 0; }
h2 { font-size: 18px; font-weight: 650; }
.kinds { display: flex; flex-wrap: wrap; gap: 4px; margin: 8px 0; }
button { color: inherit; font: inherit; cursor: pointer; padding: 6px 8px; border-radius: 6px; }
button[aria-pressed=true] { background: var(--el-color-primary-light-9); color: var(--el-color-primary); }
p, small { color: var(--el-text-color-regular); }
ol { margin-top: 8px; max-height: 330px; overflow: auto; font-variant-numeric: tabular-nums; }
li { display: grid; grid-template-columns: 100px 1fr auto; gap: 6px; padding: 10px; border-bottom: 1px solid var(--el-border-color); }
small, i { grid-column: 1 / -1; }
i { display: block; background: var(--el-fill-color-dark); height: 5px; border-radius: 4px; }
i i { background: var(--el-color-primary); }
@media (max-width: 520px) {
  li { grid-template-columns: 1fr auto; }
  time { grid-column: 1 / -1; }
}
</style>
