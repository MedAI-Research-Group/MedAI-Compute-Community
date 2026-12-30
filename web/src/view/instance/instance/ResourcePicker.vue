<template>
  <fieldset class="picker" :disabled="disabled">
    <div v-if="previous" class="previous">
      上次使用 {{ previous.cpuCores }} 核 · {{ previous.memoryGb }} GiB · {{ previousLabel }}
      <button type="button" :disabled="!canRestore" @click="restore">沿用上次配置</button>
      <span v-if="!loading && !canRestore">上次显卡不可用，请重新选择</span>
    </div>
    <div class="fields">
      <div v-for="field in fields" :key="field.name">
        <div class="label"><el-icon><component :is="field.icon" /></el-icon>{{ field.title }}</div>
        <div class="step">
          <button type="button" :aria-label="'减少' + field.name" :disabled="field.value <= 1" @click="field.set(field.value - 1)">−</button>
          <label>
            <input type="number" min="1" required inputmode="numeric" :aria-label="field.name"
              :value="field.value" @input="field.set($event.target.valueAsNumber)">
            {{ field.unit }}
          </label>
          <button type="button" :aria-label="'增加' + field.name" @click="field.set((field.value || 0) + 1)">+</button>
        </div>
      </div>
    </div>
    <p v-if="!valid" role="alert">CPU 核数和内存请填写正整数</p>
    <div class="quick" role="group" aria-label="常用 CPU 和内存组合">
      常用规格
      <button v-for="size in [4, 12, 24]" :key="size" type="button"
        :aria-pressed="cpu === size && memory === 2 * size" @click="useSize(size, 2 * size)">
        {{ size }} 核 / {{ 2 * size }} GiB
      </button>
    </div>
    <div class="row header">
      <strong>显卡</strong>
      <span>{{ model }}{{ model ? ' · ' : '' }}最多选 2 张</span>
      <button v-if="instanceId || nodeId" type="button" :disabled="loading" aria-label="刷新显卡" @click="reload++">
        <el-icon :class="{ 'is-loading': loading }"><Refresh /></el-icon>
      </button>
    </div>
    <div class="grid" role="group" aria-label="选择显卡">
      <button type="button" class="option" :aria-pressed="selection?.length === 0" @click="cards = []">
        <span class="row"><b>无卡</b><i><Check /></i></span>
        <small>仅使用 CPU 和内存</small>
      </button>
      <button v-for="card in options" :key="card.key" type="button" class="option"
        :aria-pressed="selected(card)" :disabled="blocked(card)" @click="toggle(card)">
        <span class="row"><b>GPU {{ card.index }}</b><i v-if="card.state === 'available'"><Check /></i></span>
        <small>{{ kinds[card.kind] }} <span :class="{ free: status(card) === '可用' }">{{ status(card) }}</span></small>
      </button>
    </div>
    <p v-if="error" role="alert">{{ error }}，仍可选择无卡。</p>
    <div class="hint" aria-live="polite" :class="{ warning: borrowed }">
      <template v-if="borrowed">
        <el-icon><Warning /></el-icon>
        <div><strong>贡献者收回显卡时，整台实例会立即关机</strong>进度可能丢失，请定期保存检查点到 <code>/data</code>。</div>
      </template>
      <template v-else-if="loading">正在查询显卡…</template>
      <template v-else-if="!selection">无法沿用当前显卡，请选择无卡或重新选卡。</template>
      <template v-else-if="cards.length">已选 {{ cards.map(c => 'GPU ' + c.index).join('、') }}，再次点击可取消。</template>
      <template v-else>无卡模式适合写代码、处理数据，不占用显卡。</template>
    </div>
  </fieldset>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { Check, Cpu, Monitor, Refresh, Warning } from '@element-plus/icons-vue'
import service from '@/utils/request'

const props = defineProps({ previous: Object, instanceId: Number, nodeId: Number, model: String, disabled: Boolean, activeCount: Number })
const cpu = defineModel('cpu', { required: true })
const memory = defineModel('memory', { required: true })
// A missing selection while checking a running instance is not consent to release its GPUs.
const selection = defineModel('cards', { required: true })
const cards = computed({ get: () => selection.value ?? [], set: value => { selection.value = value } })
const fields = computed(() => [
  { name: 'CPU 核数', title: 'CPU', icon: Cpu, unit: '核', value: cpu.value, set: n => { cpu.value = n } },
  { name: '内存 GiB', title: '内存', icon: Monitor, unit: 'GiB', value: memory.value, set: n => { memory.value = n } }
])
const valid = computed(() => fields.value.every(f => Number.isSafeInteger(f.value) && f.value > 0))
function useSize(cores, gib) {
  cpu.value = cores
  memory.value = gib
}

const kinds = { public: '公共卡', borrow: '贡献卡', own: '自有卡' }
const states = { occupied: '占用中', reserved: '已预留', unavailable: '暂不可用' }
const reload = ref(0)
const loading = ref(false)
const options = ref([])
const error = ref('')
const borrowed = computed(() => cards.value.some(c => c.kind === 'borrow'))
const previousCards = computed(() => options.value.filter(c => c.previous))
const previousLabel = computed(() => !props.previous.gpuCount ? '无卡' :
  previousCards.value.length === props.previous.gpuCount ? previousCards.value.map(c => 'GPU ' + c.index).join('、') :
    props.previous.gpuCount + ' 张显卡')
const publicCards = computed(() => options.value.filter(c => c.kind === 'public' && c.state === 'available'))
const canRestore = computed(() => !props.previous.gpuCount || (
  previousCards.value.length === props.previous.gpuCount && previousCards.value.length <= 2 &&
  previousCards.value.every(c => c.state === 'available') &&
  (!previousCards.value.some(c => c.kind === 'borrow') || publicCards.value.every(c => c.previous))
))
function restore() {
  useSize(props.previous.cpuCores, props.previous.memoryGb)
  cards.value = props.previous.gpuCount ? [...previousCards.value] : []
}
const selected = card => cards.value.some(c => c.key === card.key)
const publicFirst = card => card.kind === 'borrow' && publicCards.value.some(c => !selected(c))
function status(card) {
  if (card.external) return '外部占用'
  if (card.state !== 'available') return states[card.state] || '暂不可用'
  if (publicFirst(card)) return '公共卡优先'
  if (card.current) return '当前使用'
  return '可用'
}
function blocked(card) {
  return !selected(card) && (cards.value.length >= 2 || card.external || card.state !== 'available' || publicFirst(card))
}
function toggle(card) {
  if (selected(card)) {
    cards.value = cards.value.filter(c => c.key !== card.key && !(card.kind === 'public' && c.kind === 'borrow'))
  } else {
    cards.value = [...cards.value, card]
  }
}

watch([() => props.instanceId, () => props.nodeId, reload], async ([instanceId, nodeId], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  selection.value = props.activeCount ? null : []
  options.value = []
  error.value = ''
  loading.value = Boolean(instanceId || nodeId)
  if (!loading.value) return
  try {
    const params = instanceId ? { instanceId } : { nodeId }
    const res = await service.get('/instance/gpuOptions', { params, signal: controller.signal, quiet: true, dontShowLoading: true })
    if (controller.signal.aborted) return
    if (res?.code !== 0 || !Array.isArray(res.data)) throw new Error(res?.msg)
    options.value = res.data.sort((a, b) => a.index - b.index)
    if (props.activeCount && selection.value === null) {
      const current = options.value.filter(c => c.current && c.state === 'available' && !c.external)
      if (current.length === props.activeCount && current.length <= 2 &&
          (!current.some(c => c.kind === 'borrow') || publicCards.value.every(c => c.current))) {
        cards.value = current
      }
    }
  } catch (cause) {
    if (!controller.signal.aborted) error.value = cause.message || '无法查询显卡'
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })
</script>

<style scoped>
.picker { min-width: 0; border: 0; padding: 0; margin: 0; color: var(--medai-text); font-size: 14px; line-height: 1.5; }
button, input { color: inherit; font: inherit; border: none; background: transparent; padding: 0; }
button { display: inline-flex; align-items: center; justify-content: center; cursor: pointer; border-radius: 7px; }
button:disabled { cursor: not-allowed; opacity: .65; }
button:enabled:hover { background: var(--medai-secondary); }
.previous, .row, .step, .quick, .label, small, .hint { display: flex; align-items: center; gap: 7px; }
.previous, .quick, .hint { color: var(--medai-muted); flex-wrap: wrap; font-size: 13px; }
.previous { margin-bottom: 20px; }
.previous button, .header button { color: var(--medai-primary); padding: 2px 4px; }
.fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px; }
.label { font-weight: 600; margin-bottom: 8px; }
.label .el-icon { font-size: 17px; color: var(--medai-muted); }
.step { height: 42px; justify-content: space-between; border: 1px solid var(--medai-border); border-radius: 9px; padding: 3px; gap: 0; }
.step:focus-within { border-color: var(--medai-primary); }
.step button { width: 34px; height: 34px; color: var(--medai-muted); font-size: 20px; }
.step label { display: flex; align-items: baseline; gap: 3px; font-size: 13px; }
input { width: 4ch; outline: none; appearance: textfield; text-align: center; font-size: 16px; font-weight: 600; }
input::-webkit-inner-spin-button, input::-webkit-outer-spin-button { appearance: none; }
.quick { margin-top: 12px; font-size: 12px; }
.quick button { padding: 4px 9px; background: var(--medai-secondary); }
button[aria-pressed=true], .quick button:hover { background: color-mix(in srgb, var(--medai-primary) 7%, var(--medai-surface)); color: var(--medai-primary); }
.row { justify-content: space-between; }
.header { margin: 20px 0 12px; border-top: 1px solid var(--medai-border); padding-top: 17px; font-size: 15px; }
.header span { margin-left: auto; font-size: 12px; color: var(--medai-muted); }
.grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 9px; }
.option { flex-direction: column; align-items: stretch; gap: 5px; border: 1px solid var(--medai-border); border-radius: 10px; padding: 12px; text-align: left; }
.option:disabled { background: var(--medai-secondary); }
.option:enabled:hover, .option[aria-pressed=true] { border-color: var(--medai-primary); }
.option i { display: grid; place-items: center; width: 17px; height: 17px; border-radius: 5px; border: 1px solid var(--medai-border); color: transparent; }
.option[aria-pressed=true] i { background: var(--medai-primary); border-color: var(--medai-primary); color: var(--medai-surface); }
.option svg { width: 13px; }
small { font-size: 12px; color: var(--medai-muted); flex-wrap: wrap; gap: 3px 7px; }
.free { color: var(--medai-success); }
.free::before { content: ''; display: inline-block; vertical-align: 2px; margin-right: 4px; width: 6px; height: 6px; background: currentColor; border-radius: 50%; }
.hint { margin-top: 12px; align-items: flex-start; }
.warning { flex-wrap: nowrap; color: var(--medai-warning); background: var(--medai-warning-bg); padding: 12px; border-radius: 9px; }
.warning strong { display: block; margin-bottom: 3px; }
.warning .el-icon { margin-top: 3px; }
[role=alert] { margin: 8px 0 0; color: var(--el-color-danger); font-size: 13px; }
@media (max-width: 540px) {
  .grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .fields { gap: 8px; }
  .step button { width: 22px; }
  .option { padding: 10px 8px; }
  .quick { gap: 5px; }
  .quick button { padding: 4px 6px; }
}
</style>
