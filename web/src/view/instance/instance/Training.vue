<template>
  <el-button v-if="allowed" link type="primary" @click="open"><slot>训练</slot></el-button>
  <el-drawer v-model="visible" append-to-body destroy-on-close size="min(100%, 580px)"
    :title="'训练跟踪 · ' + row.name + ' #' + row.ID" @close="reset">
    <div class="training">
      <p v-if="retryOf">重试训练 #{{ retryOf }}。请重新输入原命令，并确认当前环境。新批次使用独立日志，请避免命令覆盖旧检查点。
        <el-button :disabled="busy" @click="resetSubmission">退出重试</el-button>
      </p>
      <h3>实验档案</h3>
      <p>提交和手工登记按同名实验归组。登记留空时归入「手工登记」。请勿填写凭据或样本信息。</p>
      <label>已有实验
        <select :disabled="!!retryOf" :value="preview?.experiments?.includes(form.experiment) ? form.experiment : ''" @change="form.experiment = $event.target.value">
          <option value="">新建实验</option>
          <option v-for="name in preview?.experiments" :key="name">{{ name }}</option>
        </select>
      </label>
      <label>实验名称<input v-model.trim="form.experiment" :disabled="!!retryOf" maxlength="128" /></label>
      <div class="controls">
        <label v-for="(label, key) in parameterLabels" :key="key">{{ label }}
          <input v-model.number="parameters[key]" :disabled="!!retryOf" type="number" min="0" :step="key === 'learningRate' ? 'any' : 1" placeholder="可选" />
        </label>
      </div>
      <h3>{{ form.cards === 2 ? '双卡' : '单卡' }}训练</h3>
      <template v-if="preview?.dual">
        <p>双卡规格 24 核、48 GiB、2 张 GPU。当前缺 {{ preview.dual.cpu }} 核、{{ preview.dual.memory }} GiB、{{ preview.dual.gpu }} 张 GPU。</p>
        <p v-if="preview.dual.until">临时授权至 {{ format(preview.dual.until) }}。</p>
        <p>临时额度须覆盖启动至预计结束或整个预约时段。待授权时不占卡、不计排位。</p>
        <GPUGrant :instance-id="row.ID">申请双卡或查看审批</GPUGrant>
      </template>
      <p v-if="preview?.image">镜像 {{ preview.image }} · {{ preview.queue && form.cards === 2 ? 24 : preview.cpu }} 核 · {{ preview.queue && form.cards === 2 ? 48 : preview.memory }} GiB · 账号额度 {{ preview.gpuLimit }} 张 GPU · 工作空间 {{ preview.storage }} GiB</p>
      <p v-if="preview?.mounts">读写 /data · 只读数据集 {{ preview.mounts.join('、') || '无' }}</p>
      <p v-if="preview?.shutdownAt">本次运行计划于 {{ format(preview.shutdownAt) }} 关机，{{ preview.interrupt ? '已允许到点中断训练，请提前保存检查点' : '检测到活动任务时将延期' }}。</p>
      <p v-if="preview?.blocked">{{ preview.blocked }}</p>
      <form v-else-if="preview?.boot" @submit.prevent="submit">
        <label>项目目录<input v-model="form.project" :disabled="!!retryOf" required /></label>
        <label>训练命令<textarea ref="commandInput" v-model="form.command" required maxlength="4096" placeholder="python train.py" /></label>
        <div class="controls">
          <label>显卡张数<select v-model="form.cards" :disabled="!!retryOf"><option v-if="preview.cards !== 2" :value="1">1</option><option v-if="preview.queue || preview.cards === 2" :value="2">2（双卡）</option></select></label>
          <label>预计时长（分钟）<input v-model.number="form.minutes" :disabled="!!retryOf" type="number" min="1" max="525600" required /></label>
          <label>成功后<select v-model="form.action" :disabled="!!retryOf">
            <option v-for="(label, key) in actions" :key="key" :value="key">{{ label }}</option>
          </select></label>
          <label>通知<select v-model="form.notification" :disabled="!!retryOf" aria-label="通知">
            <option value="local">站内</option><option value="feishu" :disabled="!preview.feishu">站内和飞书</option>
          </select></label>
        </div>
        <p v-if="form.cards === 2 && preview.dual?.until && requestedEnd > Date.parse(preview.dual.until)">
          当前临时授权无法覆盖至 {{ format(requestedEnd) }}，请申请延长时段或调整计划。
        </p>
        <p v-if="!preview.feishu">飞书不可用，请在通知中心检查绑定和训练订阅。</p>
        <p>失败、中断或取消时不执行成功动作，已写入的日志和检查点保留。定时关机与闲置回收仍按原规则执行。</p>
        <p>预计时长仅供参考，到时不会自动关机。请使用前台命令，勿填写密钥。成功后转无卡或关机会断开连接，请先保存工作。</p>
        <template v-if="preview.queue">
          <GPUChooser v-model="gpuChoices" v-model:allow-borrow="allowBorrow" :instance-id="row.ID"
            :count="form.cards" :disabled="busy" waiting :booking="mode === 'book'" />
          <label>调度方式<select v-model="mode">
            <option value="queue">直接排队</option><option value="book">预约</option><option value="short">短任务</option>
          </select></label>
          <template v-if="mode === 'book'">
            <label>预约开始<input v-model="start" type="datetime-local" required /></label>
            <label>预约结束<input v-model="end" type="datetime-local" required /></label>
            <label><span><input v-model="waitlist" type="checkbox" /> 时段冲突时加入候补</span></label>
          </template>
          <template v-if="mode === 'short'">
            <label>关机截止<input v-model="end" type="datetime-local" required @input="interrupt = false" /></label>
            <label><span><input v-model="interrupt" type="checkbox" required /> 同意于 {{ end }} 到点强制关机，训练会中断，未保存进度将丢失</span></label>
          </template>
          <p>当前无卡。提交后按队列和预约顺序等候，到号后仅自动启动本次训练。请先保存工作并关闭终端与编辑器。</p>
          <label><span><input v-model="allowSwitch" type="checkbox" required /> 同意到号时中断当前会话并切换到{{ form.cards === 2 ? '双卡' : '单卡' }}环境</span></label>
        </template>
        <div v-else>使用实例当前分配的显卡。<SwitchSpec :row="row" keep-spec @refresh="load()" /></div>
        <el-button native-type="submit" type="primary" :disabled="busy || incomplete || !form.experiment || !form.command.trim() || (form.notification === 'feishu' && !preview.feishu) || (preview.queue && (!allowSwitch || (mode === 'short' && !interrupt)))">{{ retryOf ? '提交重试' : '提交训练' }}</el-button>
      </form>
      <h3>手工登记</h3>
      <p>在 /data/train.sh 写好前台训练脚本。登记后，用网页终端或 VS Code 执行批次指令，平台会在下一轮检查时用 Bash 启动脚本。镜像需提供 python3 和 bash。</p>
      <p>可断开连接。只有成功退出才执行所选动作。请先保存工作并关闭终端和编辑器，有其他任务或状态不明时会跳过。日志和工作目录保留。</p>
      <div class="controls">
        <label>成功后
          <select v-model="action" :disabled="busy">
            <option v-for="(label, key) in actions" :key="key" :value="key">{{ label }}</option>
          </select>
        </label>
        <el-button type="primary" :disabled="busy || !!retryOf || row.containerStatus !== 'running'" @click="save('register', undefined, action)">登记训练</el-button>
        <el-button :disabled="busy" @click="load()">刷新记录</el-button>
      </div>
      <p v-if="row.containerStatus !== 'running'">请先启动实例再登记训练。</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <article v-for="item in rows" :key="item.run">
        <strong>训练 #{{ item.id }} · {{ item.queue?.status === 'authorization' ? '待授权' : item.queue?.status === 'booked' ? '已预约' : states[item.status] }}{{ item.cancelRequested && !item.finishedAt ? ' · 已请求取消' : '' }}</strong>
        <p v-if="item.experiment">{{ item.experiment }} · {{ item.project }} <span v-if="item.cards != null">· {{ item.cards }} 张 GPU</span> <span v-if="item.minutes">· 预计 {{ item.minutes }} 分钟</span></p>
        <p>批次 {{ item.run }} <span v-if="item.retryOf">· 重试自训练 #{{ item.retryOf }}</span></p>
        <p>{{ item.startedAt ? '开始' : '登记' }}于 {{ format(item.startedAt || item.createdAt) }}
          <span v-if="item.finishedAt"> · 结束于 {{ format(item.finishedAt) }}</span>
        </p>
        <TrainingOutcome :item="item" />
        <template v-if="item.status === 'waiting'">
          <p>登记后一小时内执行以下指令。请保持脚本不变，直到任务启动。</p>
          <code>touch /data/medai-{{ item.run }}.start</code>
        </template>
        <p v-if="item.queue">
          <span v-if="item.queue.gpuChoices?.length">指定 GPU {{ item.queue.gpuChoices.map(card => card.index).join('、') }} · </span>
          <span v-if="item.queue.position">队列第 {{ item.queue.position }} 位 · </span>{{ item.queue.reason }}
          <span v-if="item.queue.startsAt"> · {{ format(item.queue.startsAt) }} 至 {{ format(item.queue.endsAt) }}</span>
          <span v-if="item.queue.shortJob"> · 强制关机 {{ format(item.queue.endsAt) }}</span>
          <span v-if="item.queue.deadline"> · 到号保留至 {{ format(item.queue.deadline) }}</span>
        </p>
        <details v-if="item.queue?.startsAt && ['booked', 'queued', 'authorization'].includes(item.queue.status)">
          <summary>调整预约</summary>
          <form @submit.prevent="reschedule(item.queue, $event.target)">
            <label>新的开始时间<input type="datetime-local" name="start" required /></label>
            <label>新的结束时间<input type="datetime-local" name="end" required /></label>
            <label><span><input name="waitlist" type="checkbox" /> 冲突时改为候补</span></label>
            <el-button native-type="submit" :disabled="busy">确认改期</el-button>
          </form>
        </details>
        <p v-if="item.result">{{ item.result }}</p>
        <p v-if="item.status === 'unknown'">待核对。请勿重复启动，可查看已有日志和工作目录中的检查点。若状态持续不变，请联系管理员并提供训练编号。</p>
        <div class="controls">
          <label v-if="!item.finishedAt && !item.cancelRequested && item.status !== 'unknown'">成功后
            <select :aria-label="'训练 #' + item.id + ' 成功后'" :value="item.action" :disabled="busy"
              @change="save('plan', item.run, $event.target.value)">
              <option v-for="(label, key) in actions" :key="key" :value="key">{{ label }}</option>
            </select>
          </label>
          <span v-else>预选动作 · {{ actions[item.action] }}</span>
          <el-button v-if="!item.finishedAt && !item.cancelRequested && item.status !== 'starting'" type="danger" plain :disabled="busy" @click="cancel(item)">
            {{ item.status === 'queued' ? '撤回排队' : mayHaveStarted(item) ? '取消训练' : '撤销登记' }}
          </el-button>
          <el-button v-if="item.finishedAt && item.submittedAction" :disabled="busy || !preview?.boot || !!preview.blocked || (item.notification === 'feishu' && !preview.feishu)" @click="retry(item)">按原配置重试</el-button>
          <el-button v-if="mayHaveStarted(item) || item.status === 'interrupted'" :disabled="busy" @click="load(item.run)">查看日志</el-button>
        </div>
        <template v-if="logRun === item.run">
          <p>日志尾部 · /data/medai-{{ item.run }}.log</p>
          <pre>{{ log || '暂无输出' }}</pre>
        </template>
      </article>
      <p v-if="!busy && !rows.length && !error">尚未登记训练</p>
    </div>
  </el-drawer>
</template>

<script setup>
import { archiveStates } from './trainingStates'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessageBox } from 'element-plus'
import { useUserStore } from '@/pinia'
import GPUChooser from './GPUChooser.vue'
import SwitchSpec from './SwitchSpec.vue'
import service from '@/utils/request'
import { newCreationRequestId } from '@/api/instance/instance'
import GPUGrant from './GPUGrant.vue'
import TrainingOutcome from './TrainingOutcome.vue'

const props = defineProps({ row: { type: Object, required: true } })
const user = useUserStore()
const allowed = computed(() => user.canUsePersonalTools && user.userInfo.ID === props.row.userId)
const actions = { keep: '仅通知并保留实例', cpu: '转无卡', stop: '关机' }
const allowSwitch = ref(false)
const states = { queued: '等待显卡', ...archiveStates }
const format = time => new Date(time).toLocaleString()
const visible = ref(false)
const preview = ref()
const defaults = () => ({ experiment: '', project: '/data', command: '', cards: 1, minutes: 60, action: 'cpu', notification: 'local' })
const form = ref(defaults())
const parameterLabels = { learningRate: '学习率', epochs: '轮次', batchSize: '批大小', seed: '随机种子' }
const parameters = ref({})
function experimentFields() {
  const entries = Object.entries(parameters.value).filter(([, v]) => v !== '')
  return {
    ...(form.value.experiment ? { experiment: form.value.experiment } : {}),
    ...(entries.length ? { parameters: Object.fromEntries(entries) } : {})
  }
}
const retryOf = ref()
const commandInput = ref()
const allowBorrow = ref(false)
const gpuChoices = ref()
const incomplete = computed(() => preview.value?.queue && gpuChoices.value && gpuChoices.value.length !== form.value.cards)
const mode = ref('queue')
const start = ref('')
const end = ref('')
const requestedEnd = computed(() => mode.value === 'queue' ? Date.now() + form.value.minutes * 60000 : Date.parse(end.value))
const waitlist = ref(false)
const interrupt = ref(false)
watch([mode, () => form.value.cards], () => {
  allowBorrow.value = allowSwitch.value = interrupt.value = waitlist.value = false
  start.value = end.value = ''
})
let pending
function resetSubmission() {
  gpuChoices.value = undefined
  retryOf.value = pending = undefined
  allowBorrow.value = allowSwitch.value = false
  form.value = defaults()
  parameters.value = {}
}
function retry(item) {
  resetSubmission()
  retryOf.value = item.id
  const { experiment, project, cards, minutes, notification, submittedAction } = item
  form.value = { experiment, project, cards, minutes, notification, action: submittedAction, command: '' }
  parameters.value = { ...item.metadata?.parameters }
  nextTick(() => commandInput.value?.focus())
}
function submit() {
  const change = { op: 'submit', ...form.value, ...experimentFields(), boot: preview.value.boot }
  if (retryOf.value) change.retryOf = retryOf.value
  if (preview.value.queue) {
    if (!allowSwitch.value || incomplete.value) return
    change.gpuChoices = gpuChoices.value
    change.allowSwitch = true
    change.allowBorrow = allowBorrow.value
    if (mode.value === 'book') {
      change.startsAt = new Date(start.value).toISOString()
      change.endsAt = new Date(end.value).toISOString()
      change.waitlist = waitlist.value
    } else if (mode.value === 'short') {
      if (!interrupt.value) return
      Object.assign(change, { shortJob: true, confirmShutdown: true, endsAt: new Date(end.value).toISOString() })
    }
  }
  const signature = JSON.stringify(change)
  if (pending?.signature !== signature) {
    const key = newCreationRequestId()
    pending = { signature, key }
  }
  load(undefined, { ...change, key: pending.key })
}
const busy = ref(false)
const rows = ref([])
const action = ref('keep')
const error = ref('')
const log = ref('')
const logRun = ref('')
const url = '/instance/training'
let generation = 0
let timer

function reset() {
  generation++
  allowSwitch.value = false
  mode.value = 'queue'
  interrupt.value = false
  clearInterval(timer)
  busy.value = visible.value = false
  rows.value = []
  preview.value = undefined
  resetSubmission()
  log.value = logRun.value = error.value = ''
  action.value = 'keep'
}
watch([allowed, () => props.row.ID, () => user.userInfo.ID], reset, { flush: 'sync' })
onBeforeUnmount(reset)

function open() {
  reset()
  visible.value = true
  load()
  timer = setInterval(() => {
    if (!busy.value && !document.hidden && rows.value.some(item => !item.finishedAt || ['waiting', 'pending', 'sending', 'retry'].includes(item.delivery))) load()
  }, 15000)
}

async function reschedule(queue, element) {
  const fields = new FormData(element)
  const data = {
    action: 'reschedule', id: queue.id, version: queue.version, requestId: newCreationRequestId(),
    startsAt: new Date(fields.get('start')).toISOString(), endsAt: new Date(fields.get('end')).toISOString(),
    waitlist: fields.has('waitlist')
  }
  const current = generation
  busy.value = true
  try {
    const response = await service({ url: '/instance/gpuQueue', method: 'post', data })
    if (current !== generation) return
    if (response?.code !== 0) error.value = response?.msg || '改期未确认，请刷新记录'
    else {
      busy.value = false
      await load()
    }
  } catch {
    if (current === generation) error.value = '改期未确认，请刷新记录'
  } finally {
    if (current === generation) busy.value = false
  }
}

async function load(run, change) {
  if (busy.value || !visible.value || !allowed.value) return
  const current = generation
  const ID = props.row.ID
  busy.value = true
  error.value = ''
  try {
    if (change) {
      const response = await service({ url, method: 'post', data: { ID, ...change } })
      if (current !== generation) return
      if (response?.code !== 0) error.value = response?.msg || '更新未确认，请刷新记录'
      else if (change.op === 'submit') {
        gpuChoices.value = undefined
        retryOf.value = pending = undefined
        form.value.command = ''
        interrupt.value = false
        allowBorrow.value = allowSwitch.value = false
      } else action.value = 'keep'
    }
    const response = await service({ url, method: 'get', params: { ID, run }, dontShowLoading: true })
    if (current !== generation) return
    if (response?.code !== 0) throw new Error()
    if (run) {
      logRun.value = run
      log.value = response.data
    } else {
      rows.value = response.data
      const check = await service({ url, method: 'get', params: { ID, preview: 1 }, dontShowLoading: true })
      if (current !== generation) return
      const next = check?.data
      if (preview.value?.boot !== next?.boot) {
        allowBorrow.value = allowSwitch.value = interrupt.value = false
        mode.value = 'queue'
      }
      if (preview.value?.boot && next?.boot && preview.value.boot !== next.boot) {
        resetSubmission()
        error.value = '实例已重启，请重新核对环境并填写训练。'
      }
      preview.value = next?.boot || next?.blocked ? next : { blocked: '暂时无法核实训练环境，请稍后重试。' }
      if (!next?.feishu && !retryOf.value) form.value.notification = 'local'
      if (!next?.queue && !retryOf.value) form.value.cards = next?.cards || 1
    }
  } catch {
    if (current === generation) {
      if (!change && !run) preview.value = undefined
      error.value = run ? '日志暂不可读，请检查工作目录' : '请求未确认，请刷新记录'
    }
  } finally {
    if (current === generation) busy.value = false
  }
}
const save = (op, run, action) => load(undefined, { op, run, action, ...(op === 'register' ? experimentFields() : {}) })
const mayHaveStarted = item => item.startedAt || item.status === 'unknown' || item.status === 'running'
async function cancel(item) {
  const current = generation
  if (mayHaveStarted(item)) {
    try {
      await ElMessageBox.confirm('即将终止本批次训练进程组，未保存的进度可能丢失。等待退出期间继续计量，实例和工作目录保留。', '取消训练')
    } catch { return }
  }
  if (current === generation) load(undefined, { op: 'cancel', run: item.run, ...(mayHaveStarted(item) ? { confirmed: true } : {}) })
}
</script>

<style scoped>
.training { line-height: 1.65; overflow-wrap: anywhere; color: var(--el-text-color-regular); }
.training p { margin: 0 0 10px; }
article { border-top: 1px solid var(--el-border-color-light); padding: 18px 0; }
strong { color: var(--el-text-color-primary); }
.controls { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; margin: 12px 0; }
.controls button { margin: 0; }
form label, .training > label, .controls label { display: grid; gap: 4px; margin-bottom: 8px; min-width: 0; }
select, input, textarea { padding: 7px; max-width: 100%; min-width: 0; color: inherit; background: var(--el-bg-color); border: 1px solid var(--el-border-color); border-radius: 4px; }
code, pre { display: block; padding: 10px; background: var(--el-fill-color-light); white-space: pre-wrap; overflow: auto; max-height: 300px; }
[role=alert] { color: var(--el-color-danger); }
</style>
