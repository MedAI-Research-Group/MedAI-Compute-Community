<template>
  <section class="progress" aria-label="迁移进度">
    <div class="target">{{ name }} → {{ target }}</div>
    <div class="panel" :class="{ rollback: progress?.stage === 'rollback' }">
      <div class="line">
        <strong role="status">
          <el-icon class="is-loading"><Loading /></el-icon>
          {{ progress ? stages[progress.stage] : '等待迁移进度' }}
        </strong>
        <span>已用 {{ elapsed }}</span>
      </div>
      <template v-if="progress">
        <div v-if="progress.totalEntries > 0" class="meter">
          <div class="line">
            <span>本阶段变更项</span>
            <span>{{ progress.entries }} / {{ progress.totalEntries }} 项</span>
          </div>
          <progress aria-label="本阶段变更项" :value="progress.entries" :max="progress.totalEntries" />
        </div>
        <div v-else-if="progress.entries > 0">已处理 {{ progress.entries }} 项</div>
        <div v-if="progress.scannedBytes > 0 || diskStage">本阶段已读取 {{ bytes(progress.scannedBytes) }}</div>
      </template>
    </div>
    <div class="hint">{{ retrying ? '进度暂未更新，正在重试。' : '请保持页面打开，等待切换结果。' }}</div>
  </section>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Loading } from '@element-plus/icons-vue'
import service from '@/utils/request'

const props = defineProps({
  instanceId: { type: Number, required: true },
  token: { type: String, required: true },
  name: String,
  target: String
})
const stages = {
  checking: '核对实例状态',
  preflight: '系统盘预检',
  preparing: '准备新实例',
  stopping: '停止原实例',
  copying: '迁移系统盘',
  verifying: '校验系统盘',
  starting: '启动新实例',
  committing: '提交切换结果',
  rollback: '正在回滚'
}
const progress = ref(null)
const retrying = ref(false)
const diskStage = computed(() => ['preflight', 'copying', 'verifying'].includes(progress.value?.stage))
const seconds = ref(0)
const elapsed = computed(() => Math.floor(seconds.value / 60) + ' 分 ' + seconds.value % 60 + ' 秒')

function bytes(value = 0) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let index = 0
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024
    index++
  }
  return Number(value.toFixed(1)) + ' ' + units[index]
}

const controller = new AbortController()
let clock
let nextPoll
async function poll() {
  try {
    const result = await service.get('/instance/switchProgress', {
      params: { ID: props.instanceId },
      headers: { 'X-Switch-Token': props.token },
      signal: controller.signal,
      timeout: 5000,
      quiet: true,
      skipAuthRedirect: true
    })
    if (controller.signal.aborted) return
    if (result?.code === 0 && Object.hasOwn(stages, result.data?.stage)) {
      progress.value = result.data
      retrying.value = false
    } else {
      retrying.value = !!progress.value || seconds.value >= 3
    }
  } catch {
    if (!controller.signal.aborted) retrying.value = true
  } finally {
    if (!controller.signal.aborted) nextPoll = setTimeout(poll, 1000)
  }
}

onMounted(() => {
  const start = Date.now()
  clock = setInterval(() => { seconds.value = Math.floor((Date.now() - start) / 1000) }, 1000)
  poll()
})
onBeforeUnmount(() => {
  clearInterval(clock)
  clearTimeout(nextPoll)
  controller.abort()
})
</script>

<style scoped>
.progress { display: grid; gap: 12px; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.panel { --accent: var(--el-color-primary); display: grid; gap: 12px; padding: 16px; border-radius: 10px; background: var(--el-fill-color-light); }
.rollback { --accent: var(--el-color-warning); }
.line { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px; }
strong { display: inline-flex; align-items: center; gap: 8px; font-size: 16px; color: var(--el-text-color-primary); }
.el-icon { color: var(--accent); }
progress { display: block; width: 100%; height: 8px; margin-top: 6px; accent-color: var(--accent); }
.hint { font-size: 13px; color: var(--el-text-color-regular); }
@media (prefers-reduced-motion: reduce) { .is-loading { animation: none; } }
</style>
