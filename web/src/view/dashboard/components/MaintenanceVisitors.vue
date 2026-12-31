<template>
  <section v-if="rows.length" aria-label="影响立即重启的平台访问" class="visitors">
    <strong>影响立即重启的平台访问 · {{ rows.length }} 人</strong>
    <div v-for="row in rows" :key="row.userId" class="visitor">
      <div>
        <b>{{ row.name }}</b> #{{ row.userId }}{{ row.self ? '（当前账号）' : '' }}
        <div>{{ row.action }} · {{ row.active ? '进行中' : '还需等待 ' + row.seconds + ' 秒' }}</div>
      </div>
      <el-button v-if="!row.self" link type="primary" :loading="sending === row.userId"
        :disabled="disabled || !!sending || row.reminded || sent.has(row.userId)" @click="remind(row)">
        {{ row.reminded || sent.has(row.userId) ? '已提醒' : '发送站内提醒' }}
      </el-button>
    </div>
    <small>页面自动刷新也会重新计时。请提醒成员先保存工作，再关闭平台标签页。最后一次访问结束 45 秒后可再试。</small>
  </section>
</template>

<script setup>
import { computed, onUnmounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import service from '@/utils/request'

const props = defineProps({ visitors: { type: Array, required: true }, disabled: Boolean })
const sending = ref(0)
const sent = ref(new Set())
const elapsed = ref(0)
let sampled = Date.now()
watch(() => props.visitors, () => {
  sampled = Date.now()
  elapsed.value = 0
  sent.value.clear()
})
const timer = setInterval(() => { elapsed.value = Math.floor((Date.now() - sampled) / 1000) }, 1000)
onUnmounted(() => clearInterval(timer))
const rows = computed(() => props.visitors.map(row => ({ ...row, seconds: row.remaining - elapsed.value }))
  .filter(row => row.active || row.seconds > 0))

async function remind(row) {
  if (props.disabled || row.self || sending.value || row.reminded || sent.value.has(row.userId)) return
  sending.value = row.userId
  try {
    const res = await service({ url: '/hostSystem/gpuMaintenance', method: 'post', quiet: true,
      data: { action: 'remind', userId: row.userId } })
    if (res.code !== 0) return ElMessage.error(res.msg || '站内提醒发送失败')
    sent.value.add(row.userId)
    ElMessage.success('已向' + row.name + '发送站内提醒')
  } catch {
    ElMessage.error('暂时无法确认提醒是否发送成功')
  } finally {
    sending.value = 0
  }
}
</script>

<style scoped>
.visitors { margin: 12px 0; padding: 10px 14px; border: 1px solid var(--medai-border); border-radius: 8px; background: var(--medai-surface); color: var(--medai-text); line-height: 1.6; font-size: 13px; }
.visitor { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 4px 12px; border-top: 1px solid var(--medai-rule); padding: 7px 0; margin-top: 5px; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
small { display: block; color: var(--medai-muted); font-size: 12px; }
</style>
