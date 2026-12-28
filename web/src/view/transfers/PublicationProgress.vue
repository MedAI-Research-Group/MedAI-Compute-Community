<template>
  <div class="progress publication-progress">
    <template v-if="item.state === 'running' || item.state === 'done'">
      <progress :value="progressValue(item)" max="1" aria-label="公开副本复制进度" />
      <small>{{ displayBytes(item.received) }} / {{ displayBytes(item.size) }} · {{ Math.floor(progressValue(item) * 100) }}%</small>
      <small v-if="item.state === 'running' && item.speed > 0">
        {{ displayBytes(item.speed, true) }} · {{ remaining }}
      </small>
      <small v-else-if="item.state === 'running'">正在测算复制速度</small>
    </template>
    <template v-else-if="item.state === 'verifying' || item.state === 'waiting'">
      <small>{{ stages[item.stage] || '正在处理' }} · {{ displayBytes(item.size) }}</small>
      <small v-if="item.received > 0">已复制 {{ displayBytes(item.received) }}</small>
    </template>
    <small v-else>{{ displayBytes(item.size) }}</small>
    <div v-if="item.message" :role="item.state === 'failed' ? 'alert' : undefined">{{ item.message }}</div>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { displayBytes } from '@/utils/hostFormat'
import { progressValue } from './transfer'

const props = defineProps({ item: { type: Object, required: true } })
const stages = {
  queued: '等待后台发布', checking: '检查公开库配额', source: '校验私有原件',
  verifying: '校验公开副本', permissions: '设置只读权限', registering: '登记公开版本'
}
const remaining = computed(() => {
  const { size, received, speed } = props.item
  const seconds = Math.ceil((size - received) / speed)
  if (seconds <= 0) return '正在完成复制'
  const duration = seconds < 60 ? seconds + ' 秒' : seconds < 3600
    ? Math.ceil(seconds / 60) + ' 分钟'
    : Math.floor(seconds / 3600) + ' 小时 ' + Math.floor(seconds % 3600 / 60) + ' 分钟'
  return '复制预计还需 ' + duration
})
</script>

<style scoped>
.publication-progress small { display: block; }
</style>
