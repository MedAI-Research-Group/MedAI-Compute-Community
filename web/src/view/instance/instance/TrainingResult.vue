<template>
  <section aria-label="训练结果">
    <template v-if="item">
      <strong>实例 #{{ item.instanceId }} · 训练 #{{ item.id }} · {{ states[item.status] }}</strong>
      <TrainingOutcome :item="item" />
      <p v-if="item.result">{{ item.result }}</p>
    </template>
    <span v-else>{{ loading ? '正在读取训练结果…' : '无法读取训练结果，请核对账号与实例。' }}</span>
    <el-button link type="primary" @click="close">关闭结果</el-button>
  </section>
</template>

<script setup>
import { outcomes as states } from './trainingStates'
import { ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import service from '@/utils/request'
import TrainingOutcome from './TrainingOutcome.vue'

const route = useRoute()
const router = useRouter()

const item = ref()
const loading = ref(false)
function close() {
  const { training, ...query } = route.query
  router.replace({ query })
}
watch(() => route.query.training, async (result, _, cleanup) => {
  let current = true
  cleanup(() => { current = false })
  item.value = undefined
  loading.value = false
  if (typeof result !== 'string' || !/^[1-9]\d{0,9}$/.test(result)) return
  loading.value = true
  try {
    const response = await service({ url: '/instance/training', method: 'get', params: { result }, dontShowLoading: true })
    if (current && response?.code === 0 && String(response.data?.id) === result) item.value = response.data
  } catch {
    // Keep the same message for missing, inaccessible and unavailable results.
  } finally {
    if (current) loading.value = false
  }
}, { immediate: true, flush: 'sync' })
</script>

<style scoped>
section { padding: 14px; margin-bottom: 12px; border: 1px solid var(--el-border-color); border-radius: 8px; }
</style>
