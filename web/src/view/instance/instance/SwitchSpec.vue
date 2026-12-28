<template>
  <el-button
    v-if="canSwitch"
    link
    type="primary"
    class="table-button"
    :disabled="!row.containerId || !['running', 'exited', 'stopped', 'created'].includes(row.containerStatus)"
    @click="open()"
  >
    {{ keepSpec ? '更换显卡' : '切换规格' }}
  </el-button>
  <el-button v-if="!keepSpec && canSwitch && running && row.spec?.gpuCount && row.userId === user.userInfo.ID" link type="primary"
    @click="open(0)">释放显卡</el-button>
  <el-dialog
    v-model="visible"
    :title="keepSpec ? '更换显卡并重启' : '切换规格并开机'"
    width="min(460px, 94vw)"
    append-to-body
    destroy-on-close
    :close-on-click-modal="false"
    :show-close="!busy"
    :close-on-press-escape="!busy"
    @close="release"
  >
    <SwitchProgress v-if="confirming" :instance-id="instanceId" :token="preview.token"
      :name="row.name" :target="keepSpec ? '更换显卡' : specs[gpus]" />
    <template v-else>
      <p class="summary">{{ row.name }} · {{ running ? '当前运行' : '上次配置' }} · {{ row.spec?.cpuCores }} 核 / {{ row.spec?.memoryGb }} GiB / {{ row.spec?.gpuCount || 0 }} 张 GPU</p>
      <p v-if="running && row.actualGpuDeviceIds?.length" class="summary">已分配设备 · {{ row.actualGpuDeviceIds.join('、') }}</p>
      <p v-if="activity" role="status">{{ activity }}</p>
      <el-radio-group v-if="!keepSpec" v-model="gpus" :disabled="busy || !!preview || releaseOnly" class="options" aria-label="目标规格">
        <el-radio v-for="(item, index) in specs" :key="index" :value="index" border>
          {{ item }}
        </el-radio>
      </el-radio-group>
      <p v-if="gpus === 2">双卡训练需要相应额度或有效审批。</p>
      <GPUChooser v-model="gpuChoices" v-model:allow-borrow="allowBorrow" :instance-id="instanceId"
        :manual-only="keepSpec" :count="gpus" :disabled="busy || !!preview" />
      <template v-if="preview">
        <p v-if="preview.publicGPUs || preview.borrowedGPUs">
          公共卡 {{ preview.publicGPUs }} 张 · 借用贡献卡 {{ preview.borrowedGPUs }} 张
        </p>
        <p>本次额度变化 · CPU {{ signed(preview.delta.cpu) }} 核 · 内存 {{ signed(preview.delta.memoryGiB) }} GiB · GPU {{ signed(preview.delta.gpu) }} 张</p>
        <p v-if="!busy">{{ remaining ? '目标资源保留 ' + remaining + ' 秒' : '预留已过期，请重新检查资源' }}</p>
        <p v-if="preview.running">网页终端 {{ preview.terminals ?? '未知' }} · 交互式 SSH 会话 {{ preview.sshSessions ?? '未知' }}。编辑器和转发连接也会断开。</p>
        <el-alert
          v-if="preview.running && !preview.forceRequired"
          title="切换会中断进程及终端、SSH 会话。请先保存文件和训练检查点，切换后按原配置重连。"
          type="warning" :closable="false"
        />
      </template>
      <p v-if="report?.idleShells">已识别 {{ report.idleShells }} 个空闲终端，不阻止切换。</p>
      <p>检查资源不会停机。切换后保留原工作目录 /data、环境和连接配置。</p>
      <el-alert v-if="failure" :title="failure" type="error" :closable="false" />
      <section v-if="report?.processes?.length" class="processes" aria-label="待核对进程">
        <strong>切换将中断以下进程</strong>
        <ul>
          <li v-for="proc in report.processes" :key="proc.name"><code>{{ proc.name }}</code> × {{ proc.count }}</li>
        </ul>
      </section>
      <template v-if="preview?.forceRequired && user.isAdmin">
        <el-alert type="error" :closable="false" title="强制切换将终止运行中的任务，未保存的进度无法恢复。请先联系使用者并保存检查点。" />
        <el-checkbox v-model="acknowledged" :disabled="busy">我已核对进程，确认可以中断任务</el-checkbox>
      </template>
    </template>
    <template v-if="!confirming" #footer>
      <el-button :disabled="busy" @click="visible = false">取消</el-button>
      <el-button :type="preview?.forceRequired ? 'danger' : 'primary'" :loading="busy"
        :disabled="incomplete || (!!preview?.forceRequired && (!user.isAdmin || !acknowledged))" @click="submit">
        {{ preview?.forceRequired ? '强制切换并开机' : preview && remaining ? (preview.running ? '已保存，确认切换' : '确认开机') : '检查资源' }}
      </el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useUserStore } from '@/pinia'
import SwitchProgress from './SwitchProgress.vue'
import GPUChooser from './GPUChooser.vue'
import service from '@/utils/request'

const props = defineProps({ row: { type: Object, required: true }, keepSpec: Boolean })
const emit = defineEmits(['refresh'])
const user = useUserStore()
const canSwitch = computed(() => user.isAdmin || (user.canManageInstances && props.row.userId === user.userInfo.ID))
const running = computed(() => props.row.containerStatus === 'running')
const specs = ['无卡开发 · 4 核 / 8 GiB', '单卡训练 · 12 核 / 24 GiB', '双卡训练 · 24 核 / 48 GiB']
const visible = ref(false)
const gpus = ref(0)
const gpuChoices = ref()
const incomplete = computed(() => gpuChoices.value && gpuChoices.value.length !== gpus.value)
const allowBorrow = ref(false)
const preview = ref(null)
const blocked = ref(null)
const report = computed(() => preview.value || blocked.value)
const acknowledged = ref(false)
const busy = ref(false)
const confirming = computed(() => busy.value && !!preview.value && remaining.value > 0)
const failure = ref('')
const remaining = ref(0)
const signed = n => n > 0 ? '+' + n : String(n)
let timer
let instanceId

const releaseOnly = ref(false)
const activity = ref('')
let check
async function showTraining(ID) {
  const controller = new AbortController()
  check = controller
  activity.value = '正在核对训练记录…'
  try {
    const result = await service.get('/instance/training', {
      params: { ID }, signal: controller.signal, quiet: true, dontShowLoading: true
    })
    if (controller.signal.aborted) return
    if (result?.code !== 0 || !Array.isArray(result.data)) throw new Error()
    const active = result.data.filter(item => !item.finishedAt).map(item => '训练 #' + item.id)
    activity.value = active.length
      ? '未结束的登记任务：' + active.join('、') + '。请先在训练记录中核对进度。'
      : '最近记录中没有未结束的训练。检查资源时还会核对实例进程。'
  } catch {
    if (!controller.signal.aborted) activity.value = '训练记录暂不可用，请先在终端核对任务并保存检查点。'
  }
}
function open(target) {
  allowBorrow.value = false
  instanceId = props.row.ID
  if (running.value && user.canUsePersonalTools && props.row.userId === user.userInfo.ID) showTraining(instanceId)
  releaseOnly.value = target === 0
  gpus.value = props.keepSpec ? props.row.spec.gpuCount : target ?? (props.row.spec?.gpuCount ? 0 : 1)
  gpuChoices.value = props.keepSpec ? [] : undefined
  failure.value = ''
  visible.value = true
}

function request(action, token) {
  return service({
    url: '/instance/switchSpec',
    method: 'post',
    params: { ID: instanceId },
    timeout: action === 'confirm' ? 600000 : 30000,
    quiet: action !== 'cancel',
    data: { instanceId, gpus: gpus.value, allowBorrow: allowBorrow.value, action, token,
      gpuChoices: gpuChoices.value, keepSpec: props.keepSpec || undefined,
      ...(action === 'confirm' && preview.value?.forceRequired && user.isAdmin && acknowledged.value ? { force: true } : {}) }
  })
}

function release() {
  check?.abort()
  activity.value = ''
  clearInterval(timer)
  if (preview.value) request('cancel', preview.value.token).catch(() => {})
  preview.value = null
  blocked.value = null
  acknowledged.value = false
}

async function submit() {
  if (busy.value || incomplete.value || (preview.value?.forceRequired && (!user.isAdmin || !acknowledged.value))) return
  busy.value = true
  failure.value = ''
  blocked.value = null
  const confirm = confirming.value
  const token = preview.value?.token
  clearInterval(timer)
  try {
    const result = await request(confirm ? 'confirm' : 'preview', token)
    if (result?.code !== 0) {
      blocked.value = result?.data?.processes?.length ? result.data : null
      failure.value = result?.msg || '操作未完成，请刷新后核对实例状态'
      preview.value = null
      return
    }
    if (confirm) {
      preview.value = null
      visible.value = false
      ElMessage.success('已切换并开机，可按原配置重连')
      return
    }
    preview.value = result.data
    const expires = Date.parse(result.data.expires)
    const tick = () => {
      remaining.value = Math.max(0, Math.ceil((expires - Date.now()) / 1000))
      if (!remaining.value) {
        clearInterval(timer)
        preview.value = null
        failure.value = '预留已过期，请重新检查资源'
      }
    }
    timer = setInterval(tick, 1000)
    tick()
  } catch {
    failure.value = '请求结果未确认，请刷新核对实例状态'
    preview.value = null
  } finally {
    acknowledged.value = false
    busy.value = false
    if (confirm) emit('refresh')
  }
}

onBeforeUnmount(release)
</script>

<style scoped>
.summary { overflow-wrap: anywhere; margin-top: 0; }
.processes { margin: 12px 0; }
.processes ul { display: flex; flex-wrap: wrap; gap: 6px; margin: 8px 0; padding: 0; list-style: none; max-height: 120px; overflow: auto; }
.processes li { padding: 4px 8px; background: var(--el-fill-color-light); border-radius: 4px; overflow-wrap: anywhere; }
.options { display: grid; gap: 8px; width: 100%; }
.options :deep(.el-radio) { margin: 0; height: 38px; }
p { line-height: 1.6; }
</style>
