<template>
  <div v-if="count" class="gpu-picker">
    <BorrowConsent v-if="powerBorrowLimit == null" v-model="allowBorrow" :count="count" :disabled="disabled"
      :pool="manual && cards.length ? pool : undefined" />
    <div v-if="instanceId || nodeId" class="heading">
      <label v-if="!manualOnly">
        <input type="checkbox" :checked="manual" :disabled="disabled || (requiredBorrow && !allowBorrow)" @change="choices = $event.target.checked ? [] : undefined" />
        指定显卡
      </label>
      <strong v-else>指定显卡</strong>
      <span v-if="!manual">自动分配</span>
      <template v-else>
        <span>已选 {{ choices.length }} / {{ count }} 张</span>
        <el-button v-if="!disabled" link type="primary" :loading="loading" @click="refresh()">刷新显卡</el-button>
      </template>
    </div>
    <template v-if="manual && (instanceId || nodeId)">
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="loading" role="status">正在核对显卡…</p>
      <p v-else-if="!cards.length">暂无可选显卡</p>
      <template v-else>
        <div class="cards" role="group" aria-label="选择显卡">
          <label v-for="card in cards" :key="card.key" :class="{ selected: selected(card), unavailable: blocked(card) }">
            <input :type="count === 1 ? 'radio' : 'checkbox'" :aria-label="'选择 ' + card.index + ' 号卡'"
              :checked="selected(card)" :disabled="disabled || blocked(card)" @change="toggle(card)" />
            <span><strong>GPU {{ card.index }}</strong> · {{ kinds[card.kind] }}</span>
            <small>{{ description(card) }}</small>
          </label>
        </div>
        <p v-if="waiting">仅等待所选显卡，其他卡空闲时仍会继续等待。</p>
        <p v-if="waiting && !booking && allowBorrow && pool.managed && !pool.contributor">到号时仍优先使用公共卡。若届时公共卡充足，指定的贡献卡将继续等待。</p>
      </template>
    </template>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import service from '@/utils/request'
import BorrowConsent from './BorrowConsent.vue'

const props = defineProps({
  count: Number, instanceId: Number, nodeId: Number, powerBorrowLimit: Number,
  disabled: Boolean, waiting: Boolean, booking: Boolean, manualOnly: Boolean,
  requiredIndex: Number, requiredBorrow: Boolean
})
const choices = defineModel()
const allowBorrow = defineModel('allowBorrow', { type: Boolean, default: false })
const manual = computed(() => Array.isArray(choices.value))
const cards = ref([])
const error = ref('')
const loading = ref(false)
const kinds = { public: '公共卡', own: '自有贡献卡', borrow: '贡献卡' }
const states = { available: '可用', occupied: '占用中', reserved: '已预留', unavailable: '暂不可用' }
const pool = computed(() => ({
  managed: cards.value.some(card => card.kind !== 'public'),
  contributor: cards.value.some(card => card.kind === 'own')
}))
const borrowLimit = computed(() => {
  if (props.booking) return 0
  const available = cards.value.filter(card => card.kind === 'public' && card.state === 'available')
  return Math.min(props.powerBorrowLimit ?? props.count, Math.max(0, props.count - available.length))
})
const selected = card => choices.value?.some(item => item.key === card.key && item.index === card.index)
const selectedLoans = computed(() => cards.value.filter(card => card.kind === 'borrow' && selected(card)).length)
defineExpose({ selectedLoans })
function description(card) {
  const status = card.current ? '当前实例' : states[card.state]
  if (card.kind === 'borrow') {
    if (props.booking) return status + ' · 预约仅限公共卡'
    if (!borrowLimit.value) return status + ' · 公共卡优先'
    if (!allowBorrow.value) return status + ' · 需同意借用'
  }
  return status
}
function eligible(card) {
  return (card.state === 'available' || (props.waiting && ['occupied', 'reserved'].includes(card.state))) &&
    (card.kind !== 'borrow' || (allowBorrow.value && borrowLimit.value > 0))
}
function blocked(card) {
  if (!eligible(card)) return true
  if (props.requiredIndex != null && (props.count === 1 || card.index === props.requiredIndex)) return true
  if (selected(card) || props.count === 1) return false
  if (choices.value.length >= props.count) return true
  return card.kind === 'borrow' && selectedLoans.value >= borrowLimit.value
}
function choice({ index, key }) {
  return { index, key }
}
function toggle(card) {
  if (props.count === 1) choices.value = [choice(card)]
  else if (selected(card)) choices.value = choices.value.filter(item => item.key !== card.key)
  else choices.value = [...choices.value, choice(card)]
}
let pending
async function refresh(reset = false) {
  pending?.abort()
  const controller = new AbortController()
  pending = controller
  const previous = reset ? [] : choices.value
  choices.value = []
  error.value = ''
  loading.value = true
  try {
    const params = props.instanceId ? { instanceId: props.instanceId } : { nodeId: props.nodeId }
    const result = await service.get('/instance/gpuOptions', { params, signal: controller.signal, quiet: true, dontShowLoading: true })
    if (controller.signal.aborted) return
    if (result?.code !== 0 || !Array.isArray(result.data)) throw new Error(result?.msg)
    cards.value = result.data.sort((a, b) => a.index - b.index)
    const required = cards.value.find(card => card.index === props.requiredIndex && eligible(card))
    if (props.requiredIndex != null && !required) throw new Error('所申请的闲置卡状态已变，请刷新总览')
    const kept = required ? [choice(required)] : []
    let borrowed = required?.kind === 'borrow' ? 1 : 0
    for (const item of previous) {
      const card = cards.value.find(c => c.key === item.key && c.index === item.index)
      if (!card || !eligible(card) || card === required || kept.length >= props.count) continue
      if (card.kind === 'borrow' && ++borrowed > borrowLimit.value) continue
      kept.push(choice(card))
    }
    choices.value = kept
  } catch (cause) {
    if (!controller.signal.aborted) {
      cards.value = []
      error.value = cause.message || '显卡查询失败，请刷新重试'
    }
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}
watch(manual, enabled => {
  if (enabled) refresh()
  else pending?.abort()
}, { immediate: true })
watch(() => [props.instanceId, props.nodeId, props.count, props.booking, props.requiredIndex], () => {
  if (!props.count) allowBorrow.value = false
  if (!manual.value) return
  if (props.count && (props.instanceId || props.nodeId)) refresh(true)
  else {
    pending?.abort()
    cards.value = []
    choices.value = props.count ? [] : undefined
  }
})
watch(allowBorrow, allowed => {
  if (!allowed && props.requiredBorrow) {
    choices.value = undefined
    return
  }
  if (!allowed && manual.value) choices.value = choices.value.filter(item => cards.value.some(card => card.key === item.key && card.kind !== 'borrow'))
})
onBeforeUnmount(() => pending?.abort())
</script>

<style scoped>
.gpu-picker { display: grid; gap: 10px; margin-block: 12px; min-width: 0; }
.heading, .heading label { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
.heading > span, small, p { color: var(--el-text-color-secondary); font-size: 13px; }
.heading > span { margin-left: auto; }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(155px, 100%), 1fr)); gap: 8px; }
.cards label { display: grid; grid-template-columns: auto 1fr; gap: 3px 8px; padding: 9px; border: 1px solid var(--el-border-color); border-radius: 6px; cursor: pointer; }
.cards small { grid-column: 2; }
.cards .unavailable { cursor: default; color: var(--el-text-color-secondary); background: var(--el-fill-color-light); }
.cards .selected { border-color: var(--el-color-primary); color: var(--el-color-primary); background: var(--el-color-primary-light-9); }
input { accent-color: var(--el-color-primary); margin: 0; }
p { margin: 0; line-height: 1.5; }
[role=alert] { color: var(--el-color-danger); }
</style>
