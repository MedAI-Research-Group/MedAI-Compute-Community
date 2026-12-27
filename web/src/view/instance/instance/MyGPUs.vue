<template>
  <el-button @click="open">我的显卡</el-button>
  <el-drawer v-model="visible" title="我的显卡" size="min(740px, 100vw)" append-to-body
    :before-close="done => !busy && done()">
    <p>只能申请自己的贡献卡。缺卡时可等待或收回借出的卡，确认释放后为你预留 15 分钟。</p>
    <el-button :disabled="busy" @click="emit('refresh')">刷新</el-button>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-for="item in results" :key="item.instanceId" role="status">实例 #{{ item.instanceId }} · {{ item.result }}</p>
    <section v-for="node in nodes" :key="node">
      <h3>节点 #{{ node }}</h3>
      <article v-for="card in byNode(node)" :key="card.uuid">
        <label>
          <input v-if="card.state === 'borrowed'" v-model="selected" type="checkbox" :value="card.uuid"
            :disabled="busy" :aria-label="'选择 ' + card.index + ' 号卡'" />
          {{ card.index }} 号卡 · {{ card.name }} · {{ cardStates[card.state] }}
        </label>
        <span v-if="card.instanceId">实例 #{{ card.instanceId }} {{ card.borrowerName }}</span>
        <span v-if="card.state === 'borrowed' && card.startedAt">借用 {{ duration(card.startedAt) }}</span>
        <template v-if="card.state === 'held'">
          <span>剩余 {{ remaining(card.expiresAt) }}</span>
          <el-button :disabled="busy" @click="act({ action: 'release', nodeId: node, devices: [card.uuid] })">解除预留</el-button>
        </template>
        <small>{{ card.uuid }}</small>
      </article>
      <el-button type="primary" :disabled="busy || !chosen(node).length"
        @click="act({ action: 'preview', nodeId: node, devices: chosen(node) })">预览收回</el-button>
    </section>
  </el-drawer>
  <el-dialog :model-value="!!preview" title="确认收回显卡" width="min(560px, 96vw)" append-to-body
    :before-close="() => !busy && (preview = null)" :close-on-click-modal="false">
    <el-alert type="warning" :closable="false" title="以下实例将立即整机关闭，未保存的训练进度可能丢失。原环境、工作目录和已写入的数据会保留。" />
    <article v-for="item in preview?.instances" :key="item.instanceId">
      <strong>实例 #{{ item.instanceId }}<template v-if="item.borrowerName"> · {{ item.borrowerName }}</template></strong>
      <p>全部设备 · {{ item.devices.join('、') }}</p>
      <p>仅预留 · {{ item.selected.join('、') }}</p>
    </article>
    <template #footer>
      <el-button :disabled="busy" @click="preview = null">取消</el-button>
      <el-button type="danger" :loading="busy" @click="act(preview.request)">确认关机并收回</el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { cardStates, recallGPUs } from '@/api/instance/gpuSharing'

const props = defineProps({ report: { type: Object, required: true } })
const emit = defineEmits(['refresh'])
const visible = ref(false)
const busy = ref(false)
const selected = ref([])
const results = ref([])
const preview = ref(null)
const error = ref('')
const now = ref(Date.now())
const cards = computed(() => props.report.cards || [])
const nodes = computed(() => [...new Set(cards.value.map(card => card.nodeId))])
const byNode = node => cards.value.filter(card => card.nodeId === node)
const chosen = node => byNode(node).filter(card => card.state === 'borrowed' && selected.value.includes(card.uuid)).map(card => card.uuid)

function duration(start) {
  const minutes = Math.max(0, Math.floor((now.value - Date.parse(start)) / 60000))
  return Math.floor(minutes / 60) + ' 小时 ' + minutes % 60 + ' 分'
}

function remaining(end) {
  const seconds = Math.max(0, Math.ceil((Date.parse(end) - now.value) / 1000))
  return Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0')
}

watch(visible, (opened, _, cleanup) => {
  if (!opened) return
  const tick = setInterval(() => { now.value = Date.now() }, 1000)
  const poll = setInterval(() => {
    if (!busy.value && !preview.value) emit('refresh')
  }, 10000)
  cleanup(() => {
    clearInterval(tick)
    clearInterval(poll)
  })
})

function open() {
  selected.value = []
  results.value = []
  error.value = ''
  now.value = Date.now()
  visible.value = true
  emit('refresh')
}

async function act(request) {
  if (busy.value) return
  busy.value = true
  results.value = []
  error.value = ''
  const { code, msg, data } = await recallGPUs(request)
  busy.value = false
  preview.value = null
  if (code !== 0) error.value = msg || '操作未完成，请刷新后重试'
  else if (request.action === 'preview' && data?.token && data.instances?.length) {
    preview.value = { instances: data.instances, request: { ...request, action: 'confirm', token: data.token } }
    return
  } else if (request.action === 'confirm') results.value = data?.instances || []
  else if (request.action === 'preview') error.value = '没有可收回的显卡'
  selected.value = []
  emit('refresh')
}
</script>

<style scoped>
article { display: flex; flex-wrap: wrap; gap: 12px; padding: 14px 0; border-bottom: 1px solid var(--el-border-color); }
article p, small { width: 100%; margin: 0; overflow-wrap: anywhere; }
small { color: var(--el-text-color-secondary); }
section { margin: 20px 0; }
section > .el-button { margin-top: 12px; }
[role=alert] { color: var(--el-color-danger); }
</style>
