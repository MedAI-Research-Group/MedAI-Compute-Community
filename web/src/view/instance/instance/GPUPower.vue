<template>
  <el-dialog v-model="visible" :title="action + ' ' + row?.name" class="gpu-power-dialog" append-to-body
    destroy-on-close align-center width="min(512px, 94vw)" @close="finish(null)">
    <template v-if="row">
      <p class="intro">{{ intro }}</p>
      <div class="spec">
        <el-icon class="chip" :size="22"><Cpu /></el-icon>
        <div class="identity">
          <strong>{{ row.spec.gpuModel || 'GPU' }} × {{ row.spec.gpuCount }}</strong>
          <span class="availability"><i :class="{ waiting: shortage }" />{{ allocation }}</span>
        </div>
        <SwitchSpec v-if="running" :row="row" keep-spec @refresh="changed" />
        <label v-else-if="!shortage" class="mode">
          <select v-model="manual" aria-label="显卡分配方式">
            <option :value="false">自动分配</option>
            <option :value="true">指定显卡</option>
          </select>
          <el-icon><ArrowDown /></el-icon>
        </label>
      </div>
      <GPUChooser v-if="manual" ref="picker" v-model="choices" manual-only
        :instance-id="row.ID" :count="row.spec.gpuCount" :power-borrow-limit="plan.borrowedGPUs"
        :allow-borrow="plan.borrowedGPUs > 0" />
      <aside v-if="borrowed || running" class="warning">
        <el-icon :size="17"><Warning /></el-icon>
        <div>
          <strong v-if="running">重启会中断正在运行的任务。</strong>
          <template v-if="borrowed">
            <strong>贡献者收回显卡时，整台实例会立即关机</strong>
            <p>进度可能丢失，请定期保存检查点到 <code>/data</code>。</p>
          </template>
        </div>
      </aside>
    </template>
    <template #footer>
      <div class="buttons">
        <el-button v-if="borrowed && canQueue" link :icon="Clock" class="wait" @click="finish({ queue: true })">只用公共卡，去排队</el-button>
        <div class="actions">
          <el-button @click="finish(null)">取消</el-button>
          <el-button v-if="shortage" type="primary" @click="finish({ queue: true })">去排队</el-button>
          <el-button v-else type="primary" :disabled="incomplete" @click="confirm">{{ borrowed ? '同意借用并' : '确认' }}{{ action }}</el-button>
        </div>
      </div>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { ArrowDown, Clock, Cpu, Warning } from '@element-plus/icons-vue'
import { restartContainer, startContainer } from '@/api/instance/instance'
import GPUChooser from './GPUChooser.vue'
import SwitchSpec from './SwitchSpec.vue'

const emit = defineEmits(['refresh'])
const visible = ref(false)
const row = ref()
const action = ref('')
const choices = ref()
const picker = ref()
const plan = ref({})
const canQueue = ref(false)
const running = computed(() => row.value?.containerStatus === 'running')
const shortage = computed(() => plan.value.gpuShortage)
const manual = computed({
  get: () => Array.isArray(choices.value),
  set: enabled => { choices.value = enabled ? [] : undefined }
})
const incomplete = computed(() => manual.value && choices.value.length !== row.value.spec.gpuCount)
const borrowed = computed(() => manual.value && !incomplete.value
  ? picker.value?.selectedLoans ?? plan.value.borrowedGPUs
  : plan.value.borrowedGPUs)
const publicCount = computed(() => plan.value.publicGPUs + plan.value.borrowedGPUs - borrowed.value)
const intro = computed(() => {
  if (shortage.value) return '当前可用显卡不足，可先排队，到号后再启动。'
  if (!borrowed.value) return '显卡已就绪，确认后将' + action.value + '实例。'
  const reason = publicCount.value ? '公共卡不足' : '暂无空闲公共卡'
  return reason + '，可借用 ' + borrowed.value + ' 张贡献卡' + action.value + '。'
})
const allocation = computed(() => {
  if (shortage.value) return '等待可用显卡'
  if (borrowed.value && publicCount.value) return '公共卡 ' + publicCount.value + ' 张 · 贡献卡 ' + borrowed.value + ' 张'
  if (borrowed.value) return '贡献卡可用'
  return publicCount.value ? '公共卡可用' : '自有贡献卡可用'
})

let resolve
let previewing = false
async function open(target, label, queueAllowed) {
  if (resolve || previewing) return null
  const request = label === '启动' ? startContainer : restartContainer
  previewing = true
  try {
    const preview = await request({ ID: target.ID, preview: true })
    if (preview.code !== 0 && !(preview.data?.gpuShortage && queueAllowed)) {
      ElMessage.warning(preview.msg)
      return null
    }
    row.value = target
    action.value = label
    choices.value = undefined
    canQueue.value = queueAllowed
    plan.value = preview.data
    visible.value = true
    return new Promise(done => { resolve = done })
  } finally {
    previewing = false
  }
}
function finish(params) {
  resolve?.(params)
  resolve = undefined
  visible.value = false
}
function changed() {
  finish(null)
  emit('refresh', row.value)
}
function confirm() {
  if (shortage.value || incomplete.value) return
  const allowBorrow = borrowed.value > 0
  finish({
    allowBorrow,
    borrowToken: allowBorrow ? plan.value.borrowToken : undefined,
    gpuChoices: choices.value ? JSON.stringify(choices.value) : undefined
  })
}
onBeforeUnmount(() => finish(null))
defineExpose({ open })
</script>

<style>
.gpu-power-dialog .el-dialog__header { padding-bottom: 8px; overflow-wrap: anywhere; }
.gpu-power-dialog .el-dialog__title { font-size: 21px; line-height: 30px; }
.gpu-power-dialog .el-dialog__footer { padding-top: 0; }
</style>

<style scoped>
p { margin: 0; line-height: 1.6; }
.intro { margin-bottom: 18px; color: var(--medai-muted); }
.spec, .buttons, .actions, .availability, .mode { display: flex; align-items: center; }
.spec { border: 1px solid var(--medai-border); border-radius: 10px; gap: 12px; padding: 13px 14px; flex-wrap: wrap; }
.chip { width: 38px; height: 38px; background: var(--medai-secondary); border-radius: 9px; }
.identity { flex: 1 1 120px; min-width: 0; overflow-wrap: anywhere; }
.identity strong { color: var(--medai-text); font-size: 15px; line-height: 1.5; }
.availability { margin-top: 2px; gap: 6px; color: var(--medai-muted); font-size: 13px; }
.availability i { width: 7px; height: 7px; border-radius: 50%; background: var(--medai-success); flex: none; }
.availability .waiting { background: var(--medai-muted); }
.mode { position: relative; margin-left: auto; }
.mode select { appearance: none; background: var(--medai-surface); color: var(--medai-text); padding: 7px 26px 7px 8px; font-size: 13px; border: none; border-radius: 6px; cursor: pointer; }
.mode select:hover { background: var(--medai-secondary); }
.mode .el-icon { position: absolute; right: 6px; pointer-events: none; }
.warning { display: flex; gap: 10px; margin-top: 14px; padding: 13px 14px; border-radius: 10px; color: var(--medai-warning); background: var(--medai-warning-bg); line-height: 1.55; }
.warning .el-icon { margin-top: 2px; flex: none; }
.warning strong { display: block; }
.warning p { margin-top: 4px; font-size: 13px; }
.buttons { margin: 22px calc(-1 * var(--el-dialog-padding-primary)) -6px; border-top: 1px solid var(--medai-border); padding: 17px var(--el-dialog-padding-primary) 0; gap: 8px; flex-wrap: wrap; }
.actions { margin-left: auto; }
.actions .el-button { height: 38px; padding: 0 14px; border-radius: 8px; }
.actions .el-button + .el-button { margin-left: 9px; }
.wait { color: var(--medai-muted); font-size: 13px; }
@media (max-width: 465px) {
  .spec { padding: 12px 9px; gap: 9px; }
  .chip { width: 31px; height: 34px; }
  .identity strong, .warning strong { font-size: 13px; }
  .warning { padding: 12px 10px; }
  .buttons { padding-top: 12px; margin-bottom: 0; }
  .actions { width: 100%; }
  .actions .el-button { flex: 1; padding: 0 7px; }
  .actions .el-button--primary { flex: 2; }
}
</style>
