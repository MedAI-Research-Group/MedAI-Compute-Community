<template>
  <el-button v-if="!headless" @click="open(instanceId)"><slot>多卡额度</slot></el-button>
  <el-drawer v-model="visible" :title="reviewersOnly ? '教师审批授权' : '多卡额度'" size="min(760px, 100vw)" append-to-body>
    <div v-loading="busy" class="grants">
      <el-button :disabled="busy" @click="refresh">刷新进度</el-button>
      <p v-if="!reviewersOnly">批准后按账号总量计算，不叠加额度，也不保证有空闲卡。禁用项保持禁用。到期或撤销后，已有训练可继续，重新开机按当时额度检查。</p>
      <template v-if="report">
        <details v-if="!selectedId && report.admin && !reviewersOnly && defaults">
          <summary>预览默认配置</summary>
          <p>当前 · {{ describe(defaults.current) }}</p>
          <p>启用后 · {{ describe(defaults.proposed) }}</p>
          <p>工作目录 {{ defaults.workspace || '未配置' }} → <el-input-number v-model="workspace" aria-label="工作目录 GiB" :min="200" :max="500" :precision="0" /> GiB</p>
          <p><template v-if="!defaults.privateUnlimited">私有资源库 {{ defaults.private || '未配置' }} → 100 GiB，</template>系统盘累计 {{ defaults.disk ?? '未配置' }} → 100 GiB。</p>
          <p>保留已有规格、个人覆盖和运行中的任务。未覆盖账号跟随默认，0 表示禁用。可在配额管理的计算配额中恢复跟随默认。</p>
          <div v-for="a in defaults.overrides" :key="a.ownerId">#{{ a.ownerId }} · GPU {{ a.gpu || '禁用' }} · {{ describe(a) }}</div>
          <p v-for="s in defaults.existing" :key="s.ID">保留 · {{ spec(s) }} {{ s.isOnShelf ? '' : '（已下架）' }}</p>
          <p v-for="s in defaults.add" :key="s.name">新增 · {{ spec(s) }} · 系统盘 {{ s.systemDiskGb }} GiB</p>
          <el-button type="primary" :disabled="busy || !workspace" @click="apply">启用以上配置</el-button>
        </details>
        <details v-if="!selectedId && report.admin" :open="reviewersOpen" @toggle="reviewersOpen = $event.target.open">
          <summary>教师审批权限</summary>
          <p v-if="memberError" role="alert">当前无法核对候选账号，请刷新重试。</p>
          <p>按成员授权教师批准、驳回和撤销多卡申请。报表权限单独设置。收回审批权不影响已批准的额度。</p>
          <div class="fields">
            <div>教师账号
              <el-select v-model="teacherId" clearable filterable aria-label="教师账号" placeholder="搜索账号、昵称或 ID">
                <el-option v-for="a in eligible" :key="a.ownerId" :value="a.ownerId" :label="accountLabel(a)" :disabled="a.ownerId === memberId" />
              </el-select>
            </div>
            <div>成员账号
              <el-select v-model="memberId" clearable filterable aria-label="成员账号" placeholder="搜索账号、昵称或 ID">
                <el-option v-for="a in eligible" :key="a.ownerId" :value="a.ownerId" :label="accountLabel(a)" :disabled="a.ownerId === teacherId" />
              </el-select>
            </div>
          </div>
          <el-button :disabled="busy || !validPair" @click="post({ action: 'grantReviewer', teacherId, memberId })">授予审批权</el-button>
          <p v-for="pair in report.reviewers" :key="pair.teacherId + '-' + pair.memberId">
            教师 #{{ pair.teacherId }} {{ accounts[pair.teacherId]?.username }} · 成员 #{{ pair.memberId }} {{ accounts[pair.memberId]?.username }}
            <el-button :disabled="busy" @click="post({ action: 'revokeReviewer', teacherId: pair.teacherId, memberId: pair.memberId })">收回审批权</el-button>
          </p>
        </details>
        <template v-if="!reviewersOnly">
          <section v-if="!selectedId">
            <h3>申请限时额度</h3>
            <div class="fields">
              <label>申请实例
                <select v-model.number="form.instanceId" aria-label="申请实例">
                  <option :value="0">新建实例</option>
                  <option v-for="item in report.targets" :key="item.id" :value="item.id">#{{ item.id }} {{ item.name }}</option>
                </select>
              </label>
              <label v-if="!form.instanceId">实验名称<input v-model.trim="form.name" maxlength="255"></label>
              <label>GPU 张数<input v-model.number="form.gpu" type="number" min="2"></label>
              <label>CPU 线程<input v-model.number="form.cpu" type="number" min="1"></label>
              <label>内存 GiB<input v-model.number="form.memoryGiB" type="number" min="1"></label>
              <label>开始（本地时间）<input v-model="form.startsAt" type="datetime-local"></label>
              <label>结束（本地时间）<input v-model="form.endsAt" type="datetime-local"></label>
            </div>
            <label>实验用途<textarea v-model.trim="form.purpose" maxlength="1000" /></label>
            <el-button type="primary" :disabled="busy || !valid" @click="submit">提交申请</el-button>
          </section>
          <h3>{{ report.admin || report.accounts?.length ? '申请与审批' : '我的申请' }}</h3>
          <p v-if="!rows.length">{{ selectedId ? '申请不存在或当前账号无权查看。' : '暂无申请' }}</p>
          <section v-for="row in rows" :key="row.id">
            <strong>#{{ row.id }} · {{ row.instanceId ? '实例 #' + row.instanceId : '新建' }} {{ row.name }} · {{ status(row) }}</strong>
            <p>{{ row.gpu }} 张 GPU · {{ row.cpu }} 线程 · {{ row.memoryGiB }} GiB · {{ row.purpose }}</p>
            <p>{{ date(row.startsAt) }} 至 {{ date(row.endsAt) }}</p>
            <template v-if="report.admin || canReview(row)">
              <p>账号 #{{ row.ownerId }} {{ accounts[row.ownerId]?.username }} · 近 30 天 {{ report.hours?.[row.ownerId]?.toFixed(2) ?? '无记录' }} 卡时</p>
              <ComputeUsage v-if="accounts[row.ownerId]" :account="accounts[row.ownerId]" has-g-p-u :request="row" />
              <p v-for="event in report.events?.filter(e => e.grantId === row.id)" :key="event.id">
                {{ date(event.createdAt) }} · #{{ event.actorId }} {{ actions[event.action] }} {{ event.reason }}
              </p>
            </template>
            <p v-if="!report.admin && row.reason">审批意见 · {{ row.reason }}</p>
            <el-button v-if="row.ownerId === report.actor && row.status === 'pending'" :disabled="busy" @click="post({ action: 'withdraw', id: row.id })">撤回</el-button>
            <template v-if="canReview(row) && ['pending', 'approved'].includes(row.status) && status(row) !== '已过期'">
              <label>审批理由<input v-model.trim="reasons[row.id]" maxlength="1000"></label>
              <el-button
                v-for="action in row.status === 'pending' ? ['approve', 'reject'] : ['revoke']" :key="action"
                :disabled="busy || !reasons[row.id]" @click="post({ action, id: row.id, reason: reasons[row.id] })"
              >{{ actions[action] }}</el-button>
            </template>
          </section>
        </template>
      </template>
    </div>
  </el-drawer>
</template>

<script setup>
import { computed, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import service from '@/utils/request'
import ComputeUsage from '@/components/ComputeUsage.vue'
import { canReviewGrant } from '@/view/workbench/tasks'

const url = '/instance/gpuGrant'
const visible = ref(false)
const busy = ref(false)
const report = ref()
const defaults = computed(() => report.value?.defaults)
const accounts = computed(() => Object.fromEntries((report.value?.accounts || []).map(a => [a.ownerId, a])))
const reviewersOnly = ref(false)
const memberError = ref(false)
const eligible = computed(() => (report.value?.accounts || []).filter(a => a.grantEligible))
const accountLabel = a => [a.username, a.nickName, '#' + a.ownerId].filter(Boolean).join(' · ')
const reviewersOpen = ref(false)
const teacherId = ref()
const memberId = ref()
const validPair = computed(() => teacherId.value !== memberId.value &&
  [teacherId.value, memberId.value].every(id => eligible.value.some(a => a.ownerId === id)) &&
  !report.value?.reviewers?.some(pair => pair.teacherId === teacherId.value && pair.memberId === memberId.value))
const canReview = row => canReviewGrant(report.value, row)
const selectedId = ref()
const rows = computed(() => selectedId.value ? report.value.rows.filter(r => r.id === selectedId.value) : report.value.rows)
const workspace = ref(500)
const reasons = reactive({})
const form = reactive({})
const actions = { approve: '批准', reject: '驳回', revoke: '撤销', submit: '提交', withdraw: '撤回' }
const valid = computed(() => (form.instanceId || form.name) && form.purpose && form.gpu >= 2 && form.cpu > 0 && form.memoryGiB > 0 &&
  new Date(form.startsAt) < new Date(form.endsAt) && new Date(form.endsAt).getTime() > Date.now())
const describe = a => a ? a.gpu + ' 张 GPU / ' + a.cpu + ' 线程 / ' + a.memoryGiB + ' GiB / ' + a.instances + ' 实例 / 同时运行 ' + a.running : '未配置'
const spec = s => s.name + ' · ' + (s.gpuCount || 0) + ' 张 GPU / ' + s.cpuCores + ' 线程 / ' + s.memoryGb + ' GiB'
const date = value => new Date(value).toLocaleString()
function status(row) {
  if (['approved', 'pending'].includes(row.status) && new Date(row.endsAt) <= new Date()) return '已过期'
  return { approved: '已批准', pending: '待审批', withdrawn: '已撤回', revoked: '已撤销', rejected: '已驳回' }[row.status]
}
function localTime(offset) {
  const d = new Date(Date.now() + offset)
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
defineProps({ instanceId: { type: Number, default: 0 }, headless: Boolean })
const emit = defineEmits(['changed'])
defineExpose({ open, authorize })
function authorize(id) {
  open()
  reviewersOnly.value = true
  memberId.value = id
  reviewersOpen.value = true
}
function open(instanceId = 0, id = 0) {
  reviewersOpen.value = false
  reviewersOnly.value = false
  teacherId.value = undefined
  memberId.value = undefined
  selectedId.value = id
  visible.value = true
  Object.assign(form, { name: '', instanceId, gpu: 2, cpu: 24, memoryGiB: 48, purpose: '', startsAt: localTime(0), endsAt: localTime(86400000) })
  refresh()
}
async function refresh() {
  busy.value = true
  report.value = null
  try {
    const { code, data } = await service({ url, method: 'get' })
    if (code === 0) {
      memberError.value = false
      if (import.meta.env.DEV && import.meta.env.MODE === 'review' && data.admin && !selectedId.value &&
        data.accounts?.some(a => a.grantEligible == null)) {
        const { reviewMembers } = await import('@/api/liveReview')
        const members = await reviewMembers()
        memberError.value = !members
        for (const account of data.accounts) account.grantEligible = !!members?.has(account.ownerId)
      }
      report.value = data
      const current = defaults.value?.workspace
      workspace.value = current >= 200 && current <= 500 ? current : 500
    }
  } finally {
    busy.value = false
  }
}
async function post(data) {
  if (busy.value) return
  busy.value = true
  try {
    const { code } = await service({ url, method: 'post', data })
    if (code !== 0) return
    ElMessage.success('已更新')
    emit('changed')
    if (selectedId.value) {
      visible.value = false
      return
    }
    if (data.action === 'submit') form.purpose = ''
    await refresh()
  } finally {
    busy.value = false
  }
}
function submit() {
  return post({ ...form, action: 'submit', startsAt: new Date(form.startsAt).toISOString(), endsAt: new Date(form.endsAt).toISOString() })
}
async function apply() {
  const data = { action: 'defaults', preview: defaults.value.version, workspaceGiB: workspace.value }
  const confirmed = await ElMessageBox.confirm('确认更新默认额度、工作目录及新增规格？', '启用默认配置', { confirmButtonText: '确认启用' }).catch(() => false)
  if (confirmed) await post(data)
}
</script>

<style scoped>
.grants { overflow-wrap: anywhere; line-height: 1.6; }
.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 185px), 1fr)); gap: 8px; }
section, details { padding: 14px; border: 1px solid var(--el-border-color); border-radius: 8px; margin: 14px 0; }
summary { cursor: pointer; color: var(--el-color-primary); }
label { display: grid; gap: 4px; margin: 8px 0; font-size: 13px; }
input, textarea, select { min-width: 0; padding: 8px; background: var(--el-bg-color); color: inherit; border: 1px solid var(--el-border-color); border-radius: 4px; }
p { margin: 8px 0; font-size: 13px; }
</style>
