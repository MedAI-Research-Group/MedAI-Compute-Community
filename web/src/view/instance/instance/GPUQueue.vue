<template>
  <el-button :disabled="busy" @click="open()">GPU 排队与预约</el-button>
  <el-drawer v-model="visible" append-to-body title="GPU 排队与预约" size="min(100%, 560px)">
    <div class="queue">
      <header>
        <span>时间均为 {{ zone }}</span>
        <el-button :loading="busy" @click="load()">刷新队列</el-button>
      </header>
      <p v-if="loadError || error" role="alert">{{ loadError || error }}</p>
      <p v-else-if="notice" role="status">{{ notice }}</p>
      <template v-if="state">
        <section v-if="state.capacity" role="status">
          <strong>GPU 可分配 {{ state.capacity.available }} 张</strong>
          <p v-if="state.capacity.paused">节点暂停新增 GPU 分配，请联系管理员。可继续使用无卡环境。</p>
          <p v-else-if="state.capacity.states.length">
            {{ state.capacity.states.join('、') }}。缺卡时可排队等待，异常持续请联系管理员。
          </p>
        </section>
        <article v-for="item in state.requests" :key="item.id">
          <strong>{{ instance(item.instanceId)?.name || '实例 #' + item.instanceId }} · {{ item.gpus }} 卡 · {{ labels[item.status] || item.status }}</strong>
          <p v-if="item.gpuChoices?.length">指定 GPU {{ item.gpuChoices.map(card => card.index).join('、') }}</p>
          <p v-if="item.allowBorrow">允许借用贡献卡，收回时会立即整机关机。</p>
          <p v-if="item.shortJob">短任务将于 {{ format(item.endsAt) }} 关机，届时会中断任务。</p>
          <p v-if="item.startsAt">{{ format(item.startsAt) }} 至 {{ format(item.endsAt) }}</p>
          <p v-if="item.status === 'queued'">
            <span v-if="item.startsAt">时段候补，尚未保证容量。</span>
            第 {{ item.position }} 位，前方 {{ item.ahead }} 个账号
          </p>
          <p v-if="item.reason">{{ item.reason }}</p>
          <p v-if="item.trainingRunId">训练 #{{ item.trainingRunId }} · 由平台自动领取，取消排队会一并撤回训练。</p>
          <template v-if="waiting(item)">
            <p>{{ item.autoStart ? (item.allowSwitch ? '自动开机，已允许切换会话' : '自动开机，保留运行中会话') : '到号后手动领取' }}</p>
            <div class="actions">
              <el-button v-if="item.mine !== false && !item.trainingRunId" :disabled="locked" @click="edit(item)">修改申请</el-button>
              <el-button v-if="item.mine !== false && !item.trainingRunId && item.autoStart" :disabled="locked" @click="submit('update', item, { ...settings(item), waitlist: item.status === 'queued' && !!item.startsAt, autoStart: false, allowSwitch: false })">撤销自动开机</el-button>
              <el-button :disabled="locked" @click="submit('cancel', item)">{{ item.status === 'booked' ? '取消预约' : '取消排队' }}</el-button>
            </div>
            <form v-if="state.admin && item.mine === false && item.status === 'queued'" @submit.prevent="prioritize(item)">
              <label>调整原因<input v-model.trim="reasons[item.id]" required /></label>
              <el-button native-type="submit" :disabled="locked">优先调度</el-button>
            </form>
          </template>
          <template v-if="item.status === 'held'">
            <p>领取截止 {{ format(item.deadline) }} · 剩余 {{ countdown(item.deadline) }}，超时自动顺延</p>
            <label v-if="item.mine !== false && !item.trainingRunId && needsConsent(item)" class="check">
              <input v-model="consents[key(item)]" type="checkbox" />同意中断当前会话并切换 GPU，请先保存工作
            </label>
            <div class="actions">
              <el-button v-if="item.mine !== false && !item.trainingRunId" type="primary" :disabled="locked || !remaining(item.deadline) || (needsConsent(item) && !consents[key(item)])"
                @click="submit('claim', item, { allowBorrow: !!item.allowBorrow, allowSwitch: needsConsent(item) && !!consents[key(item)] })">领取并启动</el-button>
              <el-button :disabled="locked" @click="submit('cancel', item)">放弃领取</el-button>
            </div>
          </template>
        </article>
        <form v-if="!active || editing" @submit.prevent="save">
          <p v-if="candidate && !draft.gpuChoices">
            节点 #{{ candidate.nodeId }} 优先分配空闲卡，不保证指定卡号。缺卡时立即复核 GPU {{ candidate.index }} 及所属实例，
            无需原使用者确认。验证已过期的显卡归还后自动复验，通过后才能分配。无法安全归还或复验未通过时继续排队，到号后按设置领取。
          </p>
          <p v-else-if="candidate">指定 GPU {{ candidate.index }} 后，仅在空闲卡不足时复核该卡及所属实例。通过安全检查后，平台可将原实例切回无卡模式。</p>
          <p v-if="!editing && targetsError" role="alert">无法加载目标实例，请刷新队列重试。</p>
          <p v-else-if="!editing && !targets.length && loadTargets">{{ candidate ? '该节点' : '' }}暂无自己的实例，请先在实例管理中创建。</p>
          <strong v-if="editing">修改实例 #{{ editing.instanceId }} 的申请</strong>
          <label v-else>目标实例
            <select v-model="draft.instanceId" required @change="draft.allowSwitch = draft.allowBorrow = false">
              <option disabled value="">{{ loadTargets ? '请选择实例' : '请选择当前页实例' }}</option>
              <option v-for="row in targets" :key="row.ID" :value="row.ID">{{ row.name }} (#{{ row.ID }})</option>
            </select>
          </label>
          <label>申请卡数
            <select v-model="draft.gpus"><option :value="1">1 卡</option><option :value="2">2 卡</option></select>
          </label>
          <GPUChooser :key="editing?.id ?? 'new'" v-model="draft.gpuChoices" v-model:allow-borrow="draft.allowBorrow"
            :instance-id="draft.instanceId || undefined" :count="draft.gpus" :disabled="locked"
            waiting :booking="booking" :required-index="candidate?.index" :required-borrow="candidate?.contributed" />
          <p v-if="candidate?.contributed && !draft.allowBorrow">申请这张闲置贡献卡，请先勾选同意借用。</p>
          <p v-if="editing && editing.gpus !== draft.gpus">修改卡数将重新排队。</p>
          <label v-if="!candidate" class="check"><input v-model="booking" type="checkbox" :disabled="!!editing" />预约时段</label>
          <template v-if="booking">
            <label>开始时间<input v-model="start" type="datetime-local" required /></label>
            <label>结束时间<input v-model="end" type="datetime-local" required /></label>
            <label class="check"><input v-model="draft.waitlist" type="checkbox" />时段冲突时加入候补，到点有空卡才可领取</label>
            <p>提交后校验整个时段。以“预约已确认”为准，冲突时可改期，候补不保证容量。</p>
          </template>
          <template v-else-if="!candidate">
            <p>仅暂时缺卡且符合资格时可排队。排队不扣运行资源，不会停止当前会话。</p>
            <label class="check"><input v-model="draft.shortJob" type="checkbox" />短任务，允许到点中断任务并关机</label>
            <template v-if="draft.shortJob">
              <label>短任务关机时间<input v-model="end" type="datetime-local" required /></label>
              <p>至少提前 6 分钟领取。若能在多卡任务预计开始前至少 2 分钟关机，可优先利用空卡。请提前保存检查点。</p>
            </template>
          </template>
          <label class="check"><input v-model="draft.autoStart" type="checkbox" @change="draft.allowSwitch = false" />到号自动开机</label>
          <template v-if="draft.autoStart">
            <p>仅本次申请生效，关闭页面后仍可启动。发现新任务或无法判断时需手动领取。</p>
            <label class="check"><input v-model="draft.allowSwitch" type="checkbox" />允许自动中断运行中的无卡会话并切换 GPU</label>
          </template>
          <div class="actions">
            <el-button native-type="submit" type="primary" :disabled="locked || incomplete || (!editing && !validTarget)">
              {{ editing ? '保存修改' : booking ? '提交预约' : '加入队列' }}
            </el-button>
            <el-button v-if="editing" @click="reset">放弃修改</el-button>
          </div>
        </form>
        <section v-if="state.policy">
          <strong>公平调度</strong>
          <p>已确认预约优先，其次是队列，最后是即时请求。相同优先级按等待先后排序，同时入队时近 {{ state.policy.fairHours }} 小时用卡少者优先，再按序号排序。预约、资格和优先级变化会影响位置。</p>
          <p>并发上限 {{ state.policy.maxCards }} 卡。每次运行最多确认续用 {{ state.policy.maxRenewals ?? 1 }} 次，有候补时暂停续用。多卡等待 {{ state.policy.starveMinutes }} 分钟后逐步预留，凑齐后启动。</p>
          <form v-if="state.admin" @submit.prevent="submit('policy', null, { policy })">
            <label>统计窗口（小时）<input v-model.number="policy.fairHours" type="number" min="1" required /></label>
            <label>多卡等待阈值（分钟）<input v-model.number="policy.starveMinutes" type="number" min="1" required /></label>
            <label v-if="policy.maxRenewals != null">每次运行最多续用次数<input v-model.number="policy.maxRenewals" type="number" min="0" max="24" required /></label>
            <label>并发卡数上限<input v-model.number="policy.maxCards" type="number" min="1" required /></label>
            <el-button native-type="submit" :disabled="locked">保存策略</el-button>
          </form>
        </section>
      </template>
    </div>
  </el-drawer>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import GPUChooser from './GPUChooser.vue'
import service from '@/utils/request'
import { newCreationRequestId } from '@/api/instance/instance'

const props = defineProps({ rows: { type: Array, default: () => [] }, loadTargets: Function })
const emit = defineEmits(['refresh'])
const instance = id => props.rows.find(row => row.ID === id)
const labels = { authorization: '待授权', queued: '排队中', booked: '预约已确认', held: '等待领取', starting: '启动中', started: '已启动', cancelled: '已取消', expired: '已过期', failed: '启动失败' }
const visible = ref(false)
const state = ref(null)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const loadError = ref('')
const locked = computed(() => busy.value || !!loadError.value)
const policy = ref({})
const reasons = ref({})
const consents = ref({})
const editing = ref(null)
const draft = ref({})
const candidate = ref(null)
const incomplete = computed(() => (candidate.value?.contributed && !draft.value.allowBorrow) ||
  (draft.value.gpuChoices && draft.value.gpuChoices.length !== draft.value.gpus))
let lastApplication
const targetsError = ref(false)
const targets = computed(() => candidate.value ? props.rows.filter(row => row.nodeId === candidate.value.nodeId) : props.rows)
const validTarget = computed(() => !targetsError.value && targets.value.some(row => row.ID === draft.value.instanceId))
const booking = ref(false)
const start = ref('')
const end = ref('')
const now = ref(Date.now())
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
const waiting = item => ['queued', 'booked', 'authorization'].includes(item.status)
const active = computed(() => state.value?.requests.some(item => item.mine !== false && (waiting(item) || ['held', 'starting'].includes(item.status))))
const key = item => item.id + '-' + item.version
const needsConsent = item => !['exited', 'stopped', 'created'].includes(instance(item.instanceId)?.containerStatus)
const url = '/instance/gpuQueue'

function localTime(value) {
  if (!value) return ''
  const date = new Date(value)
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
const format = value => localTime(value).replace('T', ' ')
const remaining = value => Math.max(0, Math.ceil((Date.parse(value) - now.value) / 1000) || 0)
function countdown(value) {
  const seconds = remaining(value)
  return Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0')
}

watch(visible, (opened, _, onCleanup) => {
  if (!opened) return
  const clock = setInterval(() => { now.value = Date.now() }, 1000)
  const poll = setInterval(() => load(true), 15000)
  onCleanup(() => {
    clearInterval(clock)
    clearInterval(poll)
  })
})

function reset() {
  candidate.value = null
  lastApplication = undefined
  editing.value = null
  draft.value = { instanceId: '', gpus: 1, allowBorrow: false, autoStart: false, allowSwitch: false }
  booking.value = false
  start.value = end.value = ''
  consents.value = {}
  error.value = notice.value = ''
}

function open(card = null, target = null, count = null) {
  if (busy.value) return
  visible.value = true
  now.value = Date.now()
  reset()
  candidate.value = card
  if (target) {
    draft.value.instanceId = target.ID
    draft.value.gpus = count || target.spec.gpuCount || 1
  }
  reasons.value = {}
  state.value = null
  load()
}
defineExpose({ open, busy })

function settings(item) {
  const { instanceId, gpus, allowBorrow, autoStart, allowSwitch, startsAt, endsAt, shortJob } = item
  return { instanceId, gpus, gpuChoices: item.gpuChoices, allowBorrow, autoStart, allowSwitch, startsAt, endsAt, shortJob }
}

function edit(item) {
  reset()
  editing.value = item
  draft.value = { ...settings(item), waitlist: item.status === "queued" && !!item.startsAt }
  booking.value = !!item.startsAt
  start.value = localTime(item.startsAt)
  end.value = localTime(item.endsAt)
}

function save() {
  if (incomplete.value || (!editing.value && !validTarget.value)) return
  const fields = { ...draft.value }
  if (candidate.value) fields.idleCandidate = candidate.value.idleCandidate
  if (booking.value) {
    const from = new Date(start.value)
    const to = new Date(end.value)
    if (!(to > from && from.getTime() > Date.now())) {
      error.value = '请选择未来时段，结束时间须晚于开始时间'
      return
    }
    fields.startsAt = from.toISOString()
    fields.endsAt = to.toISOString()
    fields.shortJob = false
  } else if (fields.shortJob) {
    const deadline = new Date(end.value)
    if (!(deadline.getTime() > Date.now() + 360000)) {
      error.value = '请将关机时间设在至少 6 分钟后'
      return
    }
    fields.endsAt = deadline.toISOString()
  } else {
    delete fields.endsAt
  }
  if (fields.idleCandidate) {
    const payload = JSON.stringify(fields)
    if (lastApplication?.payload !== payload) lastApplication = { payload, requestId: newCreationRequestId() }
    fields.requestId = lastApplication.requestId
  }
  submit(editing.value ? 'update' : booking.value ? 'book' : 'join', editing.value, fields)
}

function prioritize(item) {
  const reason = reasons.value[item.id]
  if (reason) submit('prioritize', item, { reason })
}

watch(() => draft.value.allowBorrow, () => {
  if (visible.value && !busy.value) load(true)
})

async function load(background = false) {
  if (busy.value) return
  busy.value = true
  try {
    if (props.loadTargets && (!background || !state.value)) {
      targetsError.value = !(await props.loadTargets().catch(() => false))
    }
    const result = await service.get(url, { quiet: true, params: draft.value.allowBorrow ? { allowBorrow: true } : undefined })
    if (result?.code !== 0 || !Array.isArray(result.data?.requests)) {
      loadError.value = result?.msg || '无法加载队列，请刷新重试'
      return
    }
    if (!background || !state.value) policy.value = { ...result.data.policy }
    state.value = result.data
    loadError.value = ''
    if (candidate.value && active.value) {
      candidate.value = null
      notice.value = '已有进行中的申请，请查看当前进度。'
    }
    if (editing.value && !state.value.requests.some(item => waiting(item) && key(item) === key(editing.value))) {
      reset()
      notice.value = '申请状态已变化，请核对最新记录'
    }
  } catch {
    loadError.value = '无法加载队列，请刷新重试'
  } finally {
    busy.value = false
  }
}

async function submit(action, item, fields = {}) {
  if (locked.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const result = await service.post(url, {
      action, requestId: fields.requestId || newCreationRequestId(), id: item?.id, version: item?.version, ...fields
    }, { quiet: true, ...(action === 'claim' || fields.idleCandidate ? { timeout: 600_000 } : {}) })
    if (result?.code !== 0) {
      error.value = result?.msg || '操作失败，请核对队列后重试'
    } else {
      reset()
      reasons.value = {}
      notice.value = result.msg || '操作成功'
      emit('refresh')
    }
  } catch {
    error.value = '操作结果未知，请核对队列后重试'
  } finally {
    busy.value = false
    await load()
  }
}
</script>

<style scoped>
.queue, form, section, article { display: grid; gap: 12px; min-width: 0; }
.queue { line-height: 1.6; overflow-wrap: anywhere; }
article, form, section { padding: 14px; border: 1px solid var(--el-border-color); border-radius: 8px; }
header, .actions, .check { display: flex; align-items: center; gap: 8px; }
header { justify-content: space-between; }
.actions { flex-wrap: wrap; }
.actions .el-button { margin: 0; }
p { margin: 0; color: var(--el-text-color-secondary); }
[role=alert] { color: var(--el-color-danger); }
input:not([type=checkbox]), select {
  display: block; width: 100%; min-width: 0; box-sizing: border-box; padding: 7px;
  color: inherit; background: var(--el-bg-color); border: 1px solid var(--el-border-color); border-radius: 4px;
}
</style>
