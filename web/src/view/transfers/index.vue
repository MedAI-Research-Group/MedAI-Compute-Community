<template>
  <section class="transfers">
    <header class="row">
      <h1>传输中心</h1>
      <template v-if="!creating && !job && !publication && !grants">
        <button v-if="user.isAdmin" @click="grants = true">来源授权</button>
        <button @click="refresh()">刷新</button>
        <button class="primary" @click="create({})">新建传输</button>
      </template>
    </header>
    <p v-if="error && !reviewing" role="alert">{{ error }}</p>
    <p v-else-if="refreshError" role="alert">刷新传输信息失败，{{ refreshError }}</p>
    <SourceGrants v-if="grants" :sources="overview.sources" @close="grants = false" @changed="refresh" />
    <TransferForm v-else-if="creating" :key="formKey" :initial="initial" :overview="overview" @close="back" @submitted="submitted" />
    <div v-else-if="publication" class="panel">
      <header class="row">
        <h2>{{ publication.name }} · {{ publication.version }}</h2>
        <span class="status" :class="publication.state">{{ states[publication.state] }}</span>
        <button @click="refresh">刷新</button>
        <button @click="back">返回列表</button>
      </header>
      <p>{{ publicationRoute(publication) }}</p>
      <PublicationProgress :item="publication" />
      <p v-if="user.isAdmin">申请人 {{ publication.owner }} #{{ publication.ownerId }}</p>
      <p v-if="publication.state === 'failed'" class="hint">
        {{ user.isAdmin ? '请在对应资源库的公开审核中重试发布或终止。' : '请联系管理员在公开审核中处理。' }}
      </p>
      <p v-else-if="publication.stage" class="hint">后台发布中，关闭页面不会中断任务。</p>
      <router-link v-if="publication.result" :to="publication.result">打开结果</router-link>
    </div>
    <div v-else-if="job" class="panel">
      <header class="row">
        <h2>{{ job.name }} · #{{ job.id }}</h2>
        <span class="status" :class="job.state">{{ states[job.state] }}</span>
        <button :disabled="uploading || busy" @click="refresh">刷新</button>
        <button :disabled="uploading || busy" @click="back">{{ route.query.from === 'approvals' ? '返回资源审批' : route.query.from === 'inbox' ? '返回待办' : '返回列表' }}</button>
      </header>
      <template v-if="job.state !== 'preparing'">
        <progress class="wide" :value="progressValue(job)" max="1" />
        <p>{{ displayBytes(job.received || 0) }} / {{ displayBytes(job.size) }}&emsp;{{ job.message }}</p>
        <p v-if="jobTiming" class="timing">{{ jobTiming }}</p>
      </template>
      <SshUpload v-if="own(job) && job.source === 'ssh' && (resumable || ['preparing', 'pending'].includes(job.state))"
        :key="job.id" :job="job" :ssh="overview.ssh" :initial-code="issued?.id === job.id ? issued.code : ''"
        @consumed="issued = undefined" @reset="refresh" />
      <div class="facts">
        <div><small>提交人</small>{{ job.owner }} #{{ job.ownerId }}</div>
        <div><small>来源</small>{{ sources[job.source] }} {{ job.sourceId ? '#' + job.sourceId : '' }} {{ job.sourcePath }}</div>
        <div><small>目标</small>{{ kinds[job.kind] }} · {{ job.kind === 'workspace' ? '#' + job.directoryId + ' ' + (job.destination || '指定落点') : (job.visibility === 'public' ? '公开' : '私有') + ' · ' + job.version }}</div>
        <div><small>提交时间</small>{{ localDateTime(job.submitted) }}</div>
        <div v-if="job.fileCount"><small>文件清单</small><span>{{ job.fileCount }} 个文件</span></div>
        <div v-if="job.kind === 'dataset'"><small>存储位置</small>{{ job.storage === 'ssd' ? 'SSD 固态' : 'HDD 机械' }}</div>
        <div v-if="job.baseVersionId"><small>追加文件</small>保留原版 #{{ job.baseVersionId }} 的 {{ job.baseCount }} 个文件，追加后约 {{ displayBytes(job.baseSize + job.size) }}</div>
        <div v-else-if="job.resourceId"><small>入库方式</small>完整新版</div>
        <div v-else-if="job.kind === 'dataset'"><small>入库方式</small>{{ job.extract ? '解压后入库' : '保留原文件' }}</div>
        <div v-if="job.extract"><small>解压上限</small>{{ displayBytes(job.expandedSize) }}</div>
        <div v-if="job.expiresAt"><small>进度保留至</small>{{ localDateTime(job.expiresAt) }}</div>
      </div>
      <details v-if="job.manifestRef" :open="!own(job)">
        <summary>传输摘要</summary>
        <div class="facts">
          <div><small>来源标识</small><code>{{ job.sourceRef }}</code></div>
          <div><small>清单标识</small><code>{{ job.manifestRef }}</code></div>
          <div><small>目标标识</small><code>{{ job.destinationRef }}</code></div>
        </div>
        <p class="hint">可与原任务比对，确认来源、清单或落点是否变化。私有路径仅提交人可见。</p>
      </details>
      <p v-if="job.description">{{ job.description }}</p>
      <p v-if="job.reason">用途&emsp;{{ job.reason }}</p>
      <p v-if="job.confirmed" class="hint">申请人已确认使用授权和脱敏要求。</p>
      <p v-if="job.publicRequest && job.baseVersionId" class="hint">新增文件将直接加入当前公开版本，对全体成员可见，已挂载的实例自动同步。原文件不会被覆盖。</p>
      <p v-else-if="job.publicRequest" class="hint">申请直接上传到公开库。批准并完成入库后，全体成员可见。</p>
      <p v-if="job.priorId">关联申请 <button @click="detail(job.priorId)">#{{ job.priorId }}</button></p>
      <p v-if="job.rejection" role="alert">驳回原因&emsp;{{ job.rejection }}</p>
      <details v-if="job.files?.length"><summary>查看文件清单（{{ job.files.length }}）</summary>
        <p v-for="f in job.files.slice(0, 100)" :key="f.path">{{ f.path }} · {{ displayBytes(f.size) }}<br><small>{{ f.sha256 }}</small></p>
        <small v-if="job.files.length > 100">展示前 100 项</small>
      </details>
      <div v-if="reviewing" class="review">
        <p v-if="error" role="alert">{{ error }}</p>
        <label>驳回原因<textarea v-model.trim="reason" :disabled="busy" placeholder="驳回时必填，成员可以据此修改申请" /></label>
        <div class="row">
          <button class="primary" :disabled="busy" @click="act('approve', job)">{{ action === 'approve' ? '批准中…' : '批准' }}</button>
          <button :disabled="!reason || busy" @click="act('reject', job)">{{ action === 'reject' ? '驳回中…' : '驳回' }}</button>
          <span v-if="action === 'approve'" role="status">正在核对申请和可用空间，请稍候。</span>
          <span v-else-if="action === 'reject'" role="status">正在提交驳回原因…</span>
        </div>
      </div>
      <template v-if="own(job)">
        <template v-if="job.source === 'local' && resumable">
          <template v-if="!uploading">
            <p v-if="matched">已核对原文件，准备就绪。</p>
            <p v-else>请选择创建任务时的原文件或文件夹，平台将核对摘要。</p>
            <LocalFiles :folder="!!job.folder" :multiple="!!job.folder && job.kind !== 'workspace'" @select="select" />
            <p v-if="chosen && !matched" role="alert">所选内容与文件清单不符，请重新选择。</p>
            <button class="primary" :disabled="!matched || busy" @click="start">
              {{ job.state === 'waiting' ? '开始上传' : job.state === 'failed' ? '重试' : '继续上传' }}
            </button>
          </template>
          <p v-else>正在上传，请保持页面打开。</p>
        </template>
        <footer class="row">
          <button v-if="['preparing', 'pending'].includes(job.state)" :disabled="busy" @click="act('withdraw', job)">撤回</button>
          <button v-if="job.state === 'rejected'" class="primary" @click="create({ ...job, priorId: job.id })">修改并重新申请</button>
          <button v-if="job.state === 'running'" :disabled="busy" @click="act('pause', job)">暂停</button>
          <button v-if="job.source !== 'local' && resumable && ['paused','failed'].includes(job.state)" :disabled="busy" @click="act('retry', job)">继续传输</button>
          <button v-if="resumable" :disabled="busy" @click="cancel">取消传输</button>
          <router-link v-if="job.state === 'done' && result" :to="result">打开结果</router-link>
        </footer>
      </template>
      <h3>任务记录</h3>
      <p v-for="(event, i) in job.events" :key="i" class="hint">{{ localDateTime(event.time) }}&emsp;{{ event.actor ? '账号 #' + event.actor : '系统' }}&emsp;{{ event.text }}</p>
    </div>
    <template v-else>
      <div class="facts panel">
        <div><small>私有库可用 · 数据集与模型共用</small>{{ free('private') }}</div>
        <div><small>工作目录可用</small>{{ free('workspace') }}</div>
        <div><small>待审批</small>{{ jobs.filter(j => j.state === 'pending').length }} 项</div>
        <div><small>正在传输或校验</small>{{ tasks.filter(inProgress).length }} 项</div>
      </div>
      <TaskList :jobs="tasks" :admin="user.isAdmin" :actor="user.userInfo.ID" :busy="busy" @detail="detail" @withdraw="act('withdraw', $event)" />
    </template>
  </section>
</template>

<script setup>
import { computed, inject, onBeforeUnmount, ref, shallowReactive, shallowRef, watch } from 'vue'
import { taskContext } from '../workbench/useTasks'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes, localDateTime } from '@/utils/hostFormat'
import TransferForm from './TransferForm.vue'
import TaskList from './TaskList.vue'
import PublicationProgress from './PublicationProgress.vue'
import SourceGrants from './SourceGrants.vue'
import LocalFiles from './LocalFiles.vue'
import SshUpload from './SshUpload.vue'
import { request, sources, kinds, states, progressValue, spaceMessage, publicationRoute, takeSelection } from './transfer'
import { match, upload } from './upload'
import { sampleRate, transferTiming } from './transferRate'

const active = ['waiting', 'running', 'paused', 'failed']
const user = useUserStore()
const own = item => item.ownerId === user.userInfo.ID
const overview = shallowRef({})
const jobs = computed(() => overview.value.jobs || [])
const job = ref()
const samples = shallowReactive(new Map())
const timing = item => transferTiming(item, samples.get(item.id))
const jobTiming = computed(() => job.value && timing(job.value))
const reviewing = computed(() => user.isAdmin && job.value?.state === 'pending')
const issued = shallowRef()
const creating = ref(false)
const error = ref('')
const refreshError = ref('')
const inbox = inject(taskContext)
const action = ref('')
const busy = computed(() => !!action.value)
const uploading = ref(false)
const cache = new Map()
const chosen = shallowRef()
const matched = computed(() => job.value && match(job.value, chosen.value))
const result = computed(() => /^\/layout\/(models|datasets|workDirectories)\?/.test(job.value?.result) ? job.value.result : '')
let controller
let generation = 0
let refreshing = false
let selectedId

const router = useRouter()
const route = useRoute()
const publications = computed(() => (overview.value.publications || []).map(item => ({ ...item, publication: true })))
const publication = computed(() => publications.value.find(item => item.id === route.query.publication))
const inProgress = item => ['running', 'verifying'].includes(item.state)
const tasks = computed(() => [...jobs.value.map(item =>
  item.state === 'running' ? { ...item, timing: timing(item) } : item), ...publications.value].sort((a, b) =>
  Number(inProgress(b)) - Number(inProgress(a)) ||
  Date.parse(b.updatedAt || b.submitted) - Date.parse(a.updatedAt || a.submitted)))
const reason = ref('')
const grants = ref(false)
const initial = shallowRef({})
const formKey = ref(0)
const resumable = computed(() => active.includes(job.value?.state) && (job.value.state !== 'failed' || !!job.value.expiresAt))
const free = kind => overview.value.space?.[kind] === -1 ? spaceMessage(overview.value, kind) : displayBytes(overview.value.space?.[kind])

function sampleJobs(list, current) {
  // The list and detail requests may return different snapshots of the same job.
  const active = new Set()
  for (const item of list) {
    if (item.id === current?.id || item.state !== 'running') continue
    active.add(item.id)
    samples.set(item.id, sampleRate(samples.get(item.id), item.received || 0))
  }
  if (current?.state === 'running') {
    active.add(current.id)
    samples.set(current.id, sampleRate(samples.get(current.id), current.received || 0))
  }
  for (const id of samples.keys()) if (!active.has(id)) samples.delete(id)
}

async function refresh() {
  const key = ++generation
  refreshing = true
  try {
    const [data, current] = await Promise.all([request(), selectedId ? request(null, { id: selectedId }) : null])
    if (key !== generation) return
    refreshError.value = ''
    sampleJobs(data.jobs || [], current)
    overview.value = data
    job.value = current
    if (current && (['done', 'cancelled', 'expired', 'withdrawn', 'rejected'].includes(current.state) ||
      (current.state === 'failed' && !current.expiresAt))) {
      cache.delete(current.id)
      chosen.value = undefined
    }
  } catch (e) {
    if (key === generation) {
      samples.clear()
      refreshError.value = e.message
    }
  } finally {
    if (key === generation) refreshing = false
  }
}
function detail(id, isPublication = false) {
  router.push({ name: 'transfers', query: isPublication ? { publication: id } : { id } })
}
function back() {
  if (route.query.from === 'inbox') return router.replace({ name: 'inbox', query: { tab: route.query.tab } })
  if (user.isAdmin && route.query.from === 'approvals') return router.replace({ name: 'resources', query: { approvals: '1' } })
  if (Object.keys(route.query).length) router.replace({ name: 'transfers' })
  else show({})
}
function create(fields) {
  formKey.value++
  initial.value = fields
  error.value = ''
  creating.value = true
}
function show(q) {
  controller?.abort()
  job.value = chosen.value = undefined
  grants.value = creating.value = false
  reason.value = error.value = ''
  selectedId = q.publication ? undefined : Number(q.id) || undefined
  if (selectedId !== issued.value?.id) issued.value = undefined
  else if (issued.value) job.value = issued.value.job
  const incoming = takeSelection(selectedId, user.userInfo.ID)
  if (incoming) cache.set(selectedId, incoming)
  chosen.value = cache.get(selectedId)
  if (!selectedId && q.kind) create(q)
  refresh().then(() => {
    const current = job.value
    if (incoming && incoming === chosen.value && user.isAdmin && current?.id === selectedId &&
      current.state === 'waiting' && current.publicRequest && current.baseVersionId &&
      current.ownerId === user.userInfo.ID && matched.value && !uploading.value) start()
  })
}
watch(() => route.fullPath, () => { if (route.name === 'transfers') show(route.query) }, { immediate: true })
function select(selection) {
  chosen.value = selection
  if (matched.value) cache.set(selectedId, selection)
  else cache.delete(selectedId)
}
// Use the confirmed result immediately, without retaining manifests or SSH codes in the list.
function updateList(item) {
  const { id, name, owner, ownerId, source, kind, version, state, size, received, approvedBy } = item
  const summary = { id, name, owner, ownerId, source, kind, version, state, size, received, approvedBy }
  const list = jobs.value.slice()
  const index = list.findIndex(j => j.id === id)
  if (index < 0) list.unshift(summary)
  else list[index] = summary
  overview.value = { ...overview.value, jobs: list }
}
function submitted(item, selection) {
  updateList(item)
  inbox.refresh()
  if (item.source === 'ssh') {
    const { sshCode, ...task } = item
    issued.value = { id: item.id, code: sshCode, job: task }
    ElMessage.success('SSH 任务 #' + item.id + ' 已创建，请在源服务器提交清单')
    return detail(item.id)
  }
  if (selection.local) cache.set(item.id, selection)
  if (item.publicRequest && item.baseVersionId && item.state === 'waiting') return detail(item.id)
  if (item.kind === 'workspace' && ['waiting', 'running'].includes(item.state)) {
    ElMessage.success(item.state === 'waiting' ? '传输已创建，请点击“开始上传”' : '已开始复制到工作目录')
    return detail(item.id)
  }
  ElMessage.success('传输申请 #' + item.id + ' 已提交，等待管理员审批')
  back()
}
async function act(operation, item) {
  if (busy.value) return
  if (uploading.value) controller.abort()
  action.value = operation
  error.value = ''
  try {
    const updated = await request(operation, { id: item.id, reason: operation === 'reject' ? reason.value : '' })
    samples.delete(item.id)
    updateList(updated)
    if (selectedId === item.id) {
      const { fileCount, manifestRef, sourceRef, destinationRef } = job.value || {}
      job.value = { fileCount, manifestRef, sourceRef, destinationRef, ...updated }
      reason.value = ''
    }
    if (['cancel','withdraw'].includes(operation)) cache.delete(item.id)
    if (updated.state === 'expired') {
      ElMessage.warning('传输申请 #' + item.id + ' 已到期，请重新申请')
    } else if (operation === 'approve' || operation === 'reject') {
      ElMessage.success('传输申请 #' + item.id + (operation === 'approve' ? ' 已批准' : ' 已驳回'))
    }
    inbox.refresh()
    refresh()
  } catch (e) {
    error.value = e.message
  } finally { action.value = '' }
}
async function cancel() {
  if (await ElMessageBox.confirm('将释放预留空间并清理暂存，原件不受影响。', '取消传输').catch(() => false)) await act('cancel', job.value)
}
async function start() {
  // A background refresh started before this upload can still report "waiting".
  generation++
  refreshing = false
  controller = new AbortController()
  const { signal } = controller
  const { id, state } = job.value
  error.value = ''
  uploading.value = true
  try {
    if (state !== 'running') await request(state === 'failed' ? 'retry' : 'start', { id })
    const current = await request(null, { id })
    const local = match(current, chosen.value)
    if (signal.aborted) return
    if (current.state !== 'running' || !local) throw new Error('请刷新并重新核对清单')
    job.value = current
    samples.set(id, sampleRate(null, current.received || 0))
    await upload(current, local, overview.value.chunkSize, signal, (received, sent = received) => {
      if (signal.aborted || job.value?.id !== id) return
      job.value.received = received
      samples.set(id, sampleRate(samples.get(id), sent))
    })
    cache.delete(id)
  } catch (e) {
    if (!signal.aborted) {
      samples.delete(id)
      error.value = '上传中断。' + e.message
    }
  } finally {
    if (!signal.aborted) {
      inbox.refresh()
      await refresh()
    }
    uploading.value = false
  }
}

let idleTicks = 0
const timer = setInterval(() => {
  if (refreshing || creating.value || busy.value || document.hidden || grants.value) return
  if (uploading.value) {
    const sample = samples.get(selectedId)
    if (sample) samples.set(selectedId, sampleRate(sample, sample.bytes))
    return
  }
  const activePublication = publications.value.some(p => p.stage)
  const activeJob = jobs.value.some(j => ['preparing','pending','running','verifying'].includes(j.state) ||
    (j.source === 'ssh' && j.state === 'waiting'))
  if (activePublication || activeJob || (!selectedId && ++idleTicks >= 4)) {
    idleTicks = 0
    refresh()
  }
}, 5000)
onBeforeUnmount(() => {
  clearInterval(timer)
  generation++
  controller?.abort()
})
</script>

<style>
.transfers { max-width: 1250px; margin: auto; overflow-wrap: anywhere; font-size: 14px; line-height: 1.6; }
.transfers * { box-sizing: border-box; min-width: 0; }
.transfers .row { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; }
.transfers h1, .transfers h2, .transfers strong { flex: 1; margin: 0; }
.transfers h1 { font-size: var(--medai-title-size, 24px); }
.transfers h2 { font-size: 17px; }
.transfers .panel { padding: 20px; margin-top: 16px; background: var(--medai-surface); border: 1px solid var(--medai-border); border-radius: var(--medai-radius); }
.transfers article { padding: 14px 0; border-bottom: 1px solid var(--el-border-color-lighter); }
.transfers label { display: block; margin: 12px 0; }
.transfers :is(button, input, select, textarea) { font: inherit; color: inherit; background: var(--el-bg-color); border-radius: 8px; border: 1px solid var(--el-border-color); padding: 7px 12px; max-width: 100%; }
.transfers label :is(input:not([type=checkbox]), textarea, select) { display: block; width: 100%; margin-top: 5px; }
.transfers button { cursor: pointer; border-radius: 8px; }
.transfers button:not(:disabled):hover { border-color: var(--medai-ring); }
.transfers .task-list { margin-top: 16px; display: grid; gap: 14px; }
.transfers .task { padding: 20px; }
.transfers .task .summary { overflow-wrap: anywhere; }
.transfers .filters .medai-segments button { padding: 5px 11px; font-size: 13px; background: transparent; border-color: transparent; }
.transfers .filters .medai-segments button[aria-pressed=true] { background: var(--medai-surface); border-color: var(--medai-border); }
.transfers .task-list .filters { padding: 0; border: none; }
.transfers .filters { padding-bottom: 12px; border-bottom: 1px solid var(--medai-border); }
.transfers button:disabled { opacity: .5; cursor: not-allowed; }
.transfers .primary { background: var(--el-color-primary); color: var(--medai-action-text); border-color: transparent; }
.transfers [role=alert] { color: var(--el-color-danger); }

.transfers .hint, .transfers small { color: var(--medai-muted, var(--el-text-color-secondary)); }
.transfers .facts, .transfers .form-grid { display: grid; gap: 12px 24px; grid-template-columns: repeat(auto-fit, minmax(min(100%, 210px), 1fr)); margin-top: 18px; }
.transfers .facts div { font-size: 16px; font-weight: 600; }
.transfers .facts small { display: block; font-weight: 400; font-size: 13px; }
.transfers .filters input { flex: 1; min-width: 140px; }
.transfers .summary { flex: 2; }
.transfers .progress { flex: 1; }
.transfers .timing { display: block; font-variant-numeric: tabular-nums; color: var(--medai-text, var(--el-text-color-primary)); }
.transfers progress { display: block; height: 8px; width: 100%; accent-color: var(--medai-primary); border: 0; border-radius: 999px; overflow: hidden; }
@supports selector(progress::-webkit-progress-value) {
  .transfers progress { appearance: none; }
}
.transfers progress::-webkit-progress-bar { background: var(--medai-border); border-radius: 999px; }
.transfers progress::-webkit-progress-value { background: var(--medai-primary); border-radius: 999px; }
.transfers .wide, .transfers footer, .transfers h3 { margin: 18px 0 8px; }
.transfers .entries { display: grid; max-height: 210px; overflow: auto; margin-top: 8px; }
.transfers .entries button { display: flex; justify-content: space-between; gap: 8px; text-align: left; }
.transfers .picked, .transfers .estimate, .transfers .review { background: var(--el-color-primary-light-9); border-radius: 12px; padding: 12px; }
.transfers .status { font-size: 13px; padding: 3px 10px; border-radius: 999px; background: var(--el-fill-color); }
.transfers .preparing, .transfers .pending, .transfers .waiting { background: var(--medai-warning-bg); color: var(--medai-warning); }
.transfers .running, .transfers .verifying { background: var(--el-color-primary-light-9); color: var(--el-color-primary); }
.transfers .done { color: var(--medai-success); background: var(--medai-success-bg); }
.transfers .failed, .transfers .rejected { color: var(--el-color-danger); }
.transfers .empty { text-align: center; padding: 30px 10px; }
.transfers summary { cursor: pointer; color: var(--el-color-primary); }
.transfers footer .hint { flex: 1; }
@media (max-width: 680px) {
  .transfers > header h1 { flex-basis: 100%; }
  .transfers .task { padding: 14px; }
  .transfers .task .summary { flex: 1 1 calc(100% - 60px); }
  .transfers .task .progress, .transfers .filters input { flex-basis: 100%; }
  .transfers .panel { padding: 14px; }
  .transfers .row { gap: 8px; }
  .transfers footer .hint { flex-basis: 100%; }
}
</style>
