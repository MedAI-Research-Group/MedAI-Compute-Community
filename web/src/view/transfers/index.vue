<template>
  <section class="transfers">
    <header class="row">
      <h1>传输中心</h1>
      <template v-if="!creating && !job && !grants">
        <button v-if="user.isAdmin" @click="grants = true">来源授权</button>
        <button @click="refresh()">刷新</button>
        <button class="primary" @click="create({})">新建传输</button>
      </template>
    </header>
    <p v-if="error || refreshError" role="alert">{{ error || refreshError }}</p>
    <SourceGrants v-if="grants" :sources="overview.sources" @close="grants = false" @changed="refresh" />
    <TransferForm v-else-if="creating" :key="formKey" :initial="initial" :overview="overview" @close="back" @submitted="submitted" />
    <div v-else-if="job" class="panel">
      <header class="row">
        <h2>{{ job.name }} · #{{ job.id }}</h2>
        <span class="status" :class="job.state">{{ states[job.state] }}</span>
        <button :disabled="uploading" @click="refresh">刷新</button>
        <button :disabled="uploading" @click="back">返回列表</button>
      </header>
      <template v-if="job.state !== 'preparing'">
        <progress class="wide" :value="progressValue(job)" max="1" />
        <p>{{ displayBytes(job.received || 0) }} / {{ displayBytes(job.size) }}　{{ job.message }}</p>
      </template>
      <SshUpload v-if="own(job) && job.source === 'ssh' && (resumable || ['preparing', 'pending'].includes(job.state))"
        :key="job.id" :job="job" :ssh="overview.ssh" :initial-code="issued?.id === job.id ? issued.code : ''"
        @consumed="issued = undefined" @reset="refresh" />
      <div class="facts">
        <div><small>申请人</small>{{ job.owner }} #{{ job.ownerId }}</div>
        <div><small>来源</small>{{ sources[job.source] }} {{ job.sourceId ? '#' + job.sourceId : '' }} {{ job.sourcePath }}</div>
        <div><small>目标</small>{{ kinds[job.kind] }} · {{ job.kind === 'workspace' ? '#' + job.directoryId + ' ' + (job.destination || '指定落点') : (job.visibility === 'public' ? '公开' : '私有') + ' · ' + job.version }}</div>
        <div><small>提交时间</small>{{ localDateTime(job.submitted) }}</div>
        <div v-if="job.fileCount"><small>文件清单</small><span>{{ job.fileCount }} 个文件</span></div>
        <div v-if="job.kind === 'dataset'"><small>入库方式</small>{{ job.extract ? '解压后入库' : '保留原文件' }}</div>
        <div v-if="job.extract"><small>解压上限</small>{{ displayBytes(job.expandedSize) }}</div>
        <div v-if="job.expiresAt"><small>进度保留至</small>{{ localDateTime(job.expiresAt) }}</div>
      </div>
      <details v-if="job.manifestRef" :open="!own(job)">
        <summary>申请摘要</summary>
        <div class="facts">
          <div><small>来源标识</small><code>{{ job.sourceRef }}</code></div>
          <div><small>清单标识</small><code>{{ job.manifestRef }}</code></div>
          <div><small>目标标识</small><code>{{ job.destinationRef }}</code></div>
        </div>
        <p class="hint">可与原申请比对，确认来源、清单或落点是否变化。私有路径仅申请人可见。</p>
      </details>
      <p v-if="job.description">{{ job.description }}</p>
      <p>用途　{{ job.reason }}</p>
      <p v-if="job.confirmed" class="hint">申请人已确认使用授权和脱敏要求。</p>
      <p v-if="job.priorId">关联申请 <button @click="detail(job.priorId)">#{{ job.priorId }}</button></p>
      <p v-if="job.rejection" role="alert">驳回原因　{{ job.rejection }}</p>
      <details v-if="job.files?.length"><summary>查看文件清单（{{ job.files.length }}）</summary>
        <p v-for="f in job.files.slice(0, 100)" :key="f.path">{{ f.path }} · {{ displayBytes(f.size) }}<br><small>{{ f.sha256 }}</small></p>
        <small v-if="job.files.length > 100">展示前 100 项</small>
      </details>
      <div v-if="user.isAdmin && job.state === 'pending'" class="review">
        <label>驳回原因<textarea v-model.trim="reason" placeholder="驳回时必填，成员可以据此修改申请" /></label>
        <div class="row">
          <button class="primary" :disabled="busy" @click="act('approve', job)">批准</button>
          <button :disabled="!reason || busy" @click="act('reject', job)">驳回</button>
        </div>
      </div>
      <template v-if="own(job)">
        <template v-if="job.source === 'local' && resumable">
          <template v-if="!uploading">
            <p v-if="matched">已核对原文件，准备就绪。</p>
            <p v-else>请选择申请时的原文件或文件夹，平台将核对摘要。</p>
            <LocalFiles :folder="!!job.folder" @select="select" />
            <p v-if="chosen && !matched" role="alert">所选内容与申请清单不符，请重新选择。</p>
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
      <p v-for="(event, i) in job.events" :key="i" class="hint">{{ localDateTime(event.time) }}　{{ event.actor ? '账号 #' + event.actor : '系统' }}　{{ event.text }}</p>
    </div>
    <template v-else>
      <div class="facts panel">
        <div><small>私有库可用 · 数据集与模型共用</small>{{ free('private') }}</div>
        <div><small>工作目录可用</small>{{ free('workspace') }}</div>
        <div><small>待审批</small>{{ jobs.filter(j => j.state === 'pending').length }} 项</div>
        <div><small>正在传输或校验</small>{{ jobs.filter(j => ['running','verifying'].includes(j.state)).length }} 项</div>
      </div>
      <TaskList :jobs="jobs" :admin="user.isAdmin" :actor="user.userInfo.ID" :busy="busy" @detail="detail" @withdraw="act('withdraw', $event)" />
    </template>
  </section>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes, localDateTime } from '@/utils/hostFormat'
import TransferForm from './TransferForm.vue'
import TaskList from './TaskList.vue'
import SourceGrants from './SourceGrants.vue'
import LocalFiles from './LocalFiles.vue'
import SshUpload from './SshUpload.vue'
import { request, sources, kinds, states, progressValue, spaceMessage } from './transfer'
import { match, upload } from './upload'

const active = ['waiting', 'running', 'paused', 'failed']
const user = useUserStore()
const own = item => item.ownerId === user.userInfo.ID
const overview = shallowRef({})
const jobs = computed(() => overview.value.jobs || [])
const job = ref()
const issued = shallowRef()
const creating = ref(false)
const error = ref('')
const refreshError = ref('')
const busy = ref(false)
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
const reason = ref('')
const grants = ref(false)
const initial = shallowRef({})
const formKey = ref(0)
const resumable = computed(() => active.includes(job.value?.state) && (job.value.state !== 'failed' || !!job.value.expiresAt))
const free = kind => overview.value.space?.[kind] === -1 ? spaceMessage(overview.value, kind) : displayBytes(overview.value.space?.[kind])

async function refresh() {
  const key = ++generation
  refreshing = true
  try {
    const [data, current] = await Promise.all([request(), selectedId ? request(null, { id: selectedId }) : null])
    if (key !== generation) return
    refreshError.value = ''
    overview.value = data
    job.value = current
    if (current && (['done', 'cancelled', 'expired', 'withdrawn', 'rejected'].includes(current.state) ||
      (current.state === 'failed' && !current.expiresAt))) {
      cache.delete(current.id)
      chosen.value = undefined
    }
  } catch (e) {
    if (key === generation) refreshError.value = e.message
  } finally {
    if (key === generation) refreshing = false
  }
}
function detail(id) {
  router.push({ name: 'transfers', query: { id } })
}
function back() {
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
  selectedId = Number(q.id) || undefined
  if (selectedId !== issued.value?.id) issued.value = undefined
  chosen.value = cache.get(selectedId)
  if (!selectedId && q.kind) create(q)
  refresh()
}
watch(() => route.fullPath, () => { if (route.name === 'transfers') show(route.query) }, { immediate: true })
function select(selection) {
  chosen.value = selection
  if (matched.value) cache.set(selectedId, selection)
  else cache.delete(selectedId)
}
function submitted(item, selection) {
  if (item.source === 'ssh') {
    issued.value = { id: item.id, code: item.sshCode }
    return detail(item.id)
  }
  if (selection.local) cache.set(item.id, selection)
  back()
}
async function act(action, item) {
  if (busy.value) return
  if (uploading.value) controller.abort()
  busy.value = true
  error.value = ''
  try {
    await request(action, { id: item.id, reason: action === 'reject' ? reason.value : '' })
    if (['cancel','withdraw'].includes(action)) cache.delete(item.id)
    reason.value = ''
    await refresh()
  } catch (e) {
    error.value = e.message
  } finally { busy.value = false }
}
async function cancel() {
  if (await ElMessageBox.confirm('将释放预留空间并清理暂存，原件不受影响。', '取消传输').catch(() => false)) await act('cancel', job.value)
}
async function start() {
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
    await upload(current, local, overview.value.chunkSize, signal, received => { if (job.value?.id === id) job.value.received = received })
    cache.delete(id)
  } catch (e) {
    if (!signal.aborted) error.value = '上传中断。' + e.message
  } finally {
    if (!signal.aborted) await refresh()
    uploading.value = false
  }
}

const timer = setInterval(() => {
  if (!refreshing && !creating.value && !uploading.value && !busy.value && !document.hidden &&
    jobs.value.some(j => ['preparing','pending','running','verifying'].includes(j.state) ||
      (j.source === 'ssh' && j.state === 'waiting'))) refresh()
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
.transfers .panel { padding: 20px; margin-top: 16px; background: var(--el-bg-color); border: 1px solid var(--el-border-color-lighter); border-radius: 12px; }
.transfers article { padding: 14px 0; border-bottom: 1px solid var(--el-border-color-lighter); }
.transfers label { display: block; margin: 12px 0; }
.transfers :is(button, input, select, textarea) { font: inherit; color: inherit; background: var(--el-bg-color); border-radius: 8px; border: 1px solid var(--el-border-color); padding: 7px 12px; max-width: 100%; }
.transfers label :is(input:not([type=checkbox]), textarea, select) { display: block; width: 100%; margin-top: 5px; }
.transfers button { cursor: pointer; }
.transfers button:disabled { opacity: .5; cursor: not-allowed; }
.transfers .primary { background: var(--el-color-primary); color: white; border-color: transparent; }
.transfers [role=alert] { color: var(--el-color-danger); }

.transfers .hint, .transfers small { color: var(--medai-muted, var(--el-text-color-secondary)); }
.transfers .facts, .transfers .form-grid { display: grid; gap: 12px 24px; grid-template-columns: repeat(auto-fit, minmax(min(100%, 210px), 1fr)); margin-top: 18px; }
.transfers .facts div { font-size: 16px; font-weight: 600; }
.transfers .facts small { display: block; font-weight: 400; font-size: 13px; }
.transfers .filters input { flex: 1; min-width: 140px; }
.transfers .summary { flex: 2; }
.transfers .progress { flex: 1; }
.transfers progress { display: block; height: 10px; width: 100%; accent-color: var(--el-color-primary); }
.transfers .wide, .transfers footer, .transfers h3 { margin: 18px 0 8px; }
.transfers .entries { display: grid; max-height: 210px; overflow: auto; margin-top: 8px; }
.transfers .entries button { display: flex; justify-content: space-between; gap: 8px; text-align: left; }
.transfers .picked, .transfers .estimate, .transfers .review { background: var(--el-color-primary-light-9); border-radius: 8px; padding: 12px; }
.transfers .status { font-size: 13px; padding: 3px 10px; border-radius: 8px; background: var(--el-fill-color); }
.transfers .preparing, .transfers .pending, .transfers .waiting { background: var(--el-color-warning-light-9); color: var(--el-color-warning-dark-2); }
.transfers .running, .transfers .verifying { background: var(--el-color-primary-light-9); color: var(--el-color-primary); }
.transfers .done { color: var(--el-color-success-dark-2); background: var(--el-color-success-light-9); }
.transfers .failed, .transfers .rejected { color: var(--el-color-danger); }
.transfers .empty { text-align: center; padding: 30px 10px; }
.transfers summary { cursor: pointer; color: var(--el-color-primary); }
.transfers footer .hint { flex: 1; }
@media (max-width: 680px) {
  .transfers .task .summary, .transfers .filters input { flex-basis: 100%; }
  .transfers .panel { padding: 14px; }
  .transfers .row { gap: 8px; }
  .transfers footer .hint { flex-basis: 100%; }
}
</style>
