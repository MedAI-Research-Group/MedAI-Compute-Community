<template>
  <section aria-label="训练进展">
    <h2>训练进展</h2>
    <p>运行中和待核对显示当前状态，已结束批次按完成时间统计结果，跨期批次只在本期计入重叠卡时。多方向只计首个方向，缺失时列入未归类。方向筛选仅作用于训练进展及其导出。</p>
    <p>训练卡时按所列批次在查询期内的运行时长和所选设备估算，未知批次不计入卡时。分配账目另计。</p>
    <article v-for="item in [progress.total, ...progress.groups]" :key="item.direction || ''">
      <strong>{{ item.direction || '合计' }}</strong>
      <span>{{ format(item.cardHours) }} 训练卡时</span>
      <span v-if="item.missing">卡时未知 {{ item.missing }} 批</span>
      <span v-for="(label, key) in labels" :key="key">{{ label }} {{ item[key] || 0 }}</span>
    </article>
    <div class="batches">
      <p v-if="!progress.runs.length">此范围内暂无训练批次</p>
      <article v-for="run in progress.runs" :key="run.run">
        <strong>{{ run.status }} · {{ run.direction }}</strong>
        <span>成员 #{{ run.ownerId }} · 节点 #{{ run.nodeId }} · {{ run.devices?.join(' / ') || '—' }}</span>
        <span>{{ run.cardHours == null ? '卡时未知' : format(run.cardHours) + ' 训练卡时' }}</span>
        <span>批次 {{ run.run }}</span>
        <span v-if="run.startedAt">开始 {{ date(run.startedAt) }}</span>
        <span v-if="run.finishedAt">完成 {{ date(run.finishedAt) }}</span>
      </article>
    </div>
  </section>
</template>

<script setup>
import { progressLabels as labels } from './trainingStates'
defineProps({ progress: Object, date: Function, format: Function })

</script>

<style scoped>
h2 { font-size: 18px; font-weight: 650; margin-top: 18px; }
p { color: var(--el-text-color-secondary); line-height: 1.65; }
article { display: flex; flex-wrap: wrap; gap: 6px 14px; padding: 10px 0; border-bottom: 1px solid var(--el-border-color); overflow-wrap: anywhere; }
.batches { max-height: 310px; overflow: auto; }
strong { color: var(--el-color-primary); }
</style>
