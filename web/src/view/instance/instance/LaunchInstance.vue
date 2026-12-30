<template>
  <el-dialog v-model="visible" :title="'启动 ' + row.name" width="min(568px, 94vw)" append-to-body
    align-center destroy-on-close :show-close="!busy" :close-on-click-modal="false"
    :close-on-press-escape="!busy" @closed="emit('close')">
    <SwitchProgress v-if="token" :instance-id="row.ID" :name="row.name" :token="token"
      :target="cpu + ' 核 · ' + memory + ' GiB · ' + cards.length + ' 张 GPU'" />
    <ResourcePicker v-else v-model:cpu="cpu" v-model:memory="memory" v-model:cards="cards"
      :previous="row.spec" :instance-id="row.ID" :model="model" :disabled="busy" />
    <p v-if="error" role="alert">{{ error }}</p>
    <template #footer>
      <div class="footer">
        <el-button v-if="queue" link :disabled="busy" :icon="Clock" @click="enqueue">公共卡排队</el-button>
        <el-button :disabled="busy" class="cancel" @click="visible = false">取消</el-button>
        <el-button type="primary" :loading="busy" :disabled="!valid" @click="launch">
          {{ loans ? '同意借用并启动' : cards.length ? '确认启动' : '无卡启动' }}
        </el-button>
      </div>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Clock } from '@element-plus/icons-vue'
import { ElMessage } from 'element-plus'
import { startContainer } from '@/api/instance/instance'
import service from '@/utils/request'
import ResourcePicker from './ResourcePicker.vue'
import SwitchProgress from './SwitchProgress.vue'

const props = defineProps({ row: { type: Object, required: true }, queue: Boolean, model: String })
const emit = defineEmits(['refresh', 'queue', 'close'])
const visible = ref(true)
const busy = ref(false)
const error = ref('')
const cpu = ref(4)
const memory = ref(8)
const cards = ref([])
const token = ref('')
const loans = computed(() => cards.value.filter(c => c.kind === 'borrow').length)
const valid = computed(() => [cpu.value, memory.value].every(n => Number.isSafeInteger(n) && n > 0))
watch([cpu, memory, cards], () => { error.value = '' })
let disposed = false
onBeforeUnmount(() => { disposed = true })

function enqueue() {
  visible.value = false
  emit('queue', cards.value.length || Math.min(2, props.row.spec.gpuCount) || 1)
}

async function startExisting(ID, choices) {
  const params = { ID, gpuChoices: choices && JSON.stringify(choices), allowBorrow: loans.value > 0 }
  if (params.allowBorrow) {
    const preview = await startContainer({ ...params, preview: true })
    if (preview.code !== 0) throw new Error(preview.msg)
    if (!preview.data?.borrowToken || preview.data.borrowedGPUs !== loans.value) throw new Error('借用状态已变化，请刷新显卡后重新选择')
    params.borrowToken = preview.data.borrowToken
  }
  if (disposed) return
  return startContainer(params)
}

async function resize(instanceId, gpuChoices) {
  const plan = { instanceId, cpuCores: cpu.value, memoryGb: memory.value, gpus: cards.value.length,
    gpuChoices, allowBorrow: loans.value > 0 }
  const request = (action, token) => service({
    url: '/instance/switchSpec', method: 'post', params: { ID: instanceId },
    timeout: action === 'confirm' ? 600000 : 30000, quiet: true, dontShowLoading: true,
    data: { ...plan, action, token }
  })
  const { code, msg, data } = await request('preview')
  if (code !== 0) throw new Error(msg)
  if (disposed || !data?.token || data.running || data.forceRequired || data.borrowedGPUs !== loans.value ||
      data.target?.cpuCores !== plan.cpuCores || data.target.memoryGb !== plan.memoryGb || data.target.gpuCount !== plan.gpus) {
    if (data?.token) await request('cancel', data.token)
    throw new Error('实例状态或配置已变化，请刷新后重试')
  }
  token.value = data.token
  return request('confirm', data.token)
}

async function launch() {
  if (busy.value || !valid.value) return
  busy.value = true
  error.value = ''
  const { ID, spec } = props.row
  const unchanged = cpu.value === spec.cpuCores && memory.value === spec.memoryGb && cards.value.length === spec.gpuCount
  const choices = cards.value.length ? cards.value.map(({ key, index }) => ({ index, key })) : undefined
  try {
    const result = await (unchanged ? startExisting(ID, choices) : resize(ID, choices))
    if (disposed) return
    if (result.code !== 0) throw new Error(result.msg)
    ElMessage.success('启动成功')
    visible.value = false
  } catch (cause) {
    error.value = cause.message || '启动失败，请刷新后重试'
  } finally {
    token.value = ''
    busy.value = false
    emit('refresh', props.row)
  }
}
</script>

<style scoped>
.footer { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; border-top: 1px solid var(--medai-border); padding-top: 16px; }
.footer .el-button { margin: 0; height: 38px; border-radius: 8px; }
.footer .is-link { color: var(--medai-muted); font-size: 13px; }
.footer .cancel { margin-left: auto; }
[role=alert] { color: var(--el-color-danger); margin: 12px 0 0; }
@media (max-width: 430px) {
  .footer .is-link { width: 100%; justify-content: flex-start; height: 24px; }
  .footer .el-button:not(.is-link) { flex: 1; }
}
</style>
