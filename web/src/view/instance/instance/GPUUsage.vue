<template>
  <el-button @click="open">GPU 用量报表</el-button>
  <el-drawer v-model="visible" title="GPU 用量报表" append-to-body size="min(100%, 1060px)" @closed="clear">
    <div class="usage">
      <form class="filters" @submit.prevent="load">
        <el-radio-group v-model="filters.period" aria-label="统计周期">
          <el-radio-button value="week">本周</el-radio-button>
          <el-radio-button value="month">本月</el-radio-button>
          <el-radio-button value="custom">自选</el-radio-button>
        </el-radio-group>
        <template v-if="filters.period === 'custom'">
          <label>开始日期<input v-model="filters.from" type="date" required /></label>
          <label>结束日期<input v-model="filters.to" type="date" required :min="filters.from" /></label>
        </template>
        <label v-if="admin">成员 ID<input v-model="filters.ownerId" type="number" min="1" placeholder="全部成员" /></label>
        <label v-else-if="owners.length > 1">成员
          <select v-model="filters.ownerId">
            <option value="">全部授权范围</option>
            <option v-for="id in owners" :key="id" :value="id">#{{ id }}</option>
          </select>
        </label>
        <label v-if="admin || owners.length > 1">训练方向<input v-model.trim="filters.direction" maxlength="128" placeholder="全部方向或未归类" /></label>
        <label>节点 ID<input v-model="filters.nodeId" type="number" min="1" placeholder="全部节点" /></label>
        <label>设备<input v-model.trim="filters.device" placeholder="完整 GPU UUID" maxlength="80" /></label>
        <el-button native-type="submit" type="primary" :loading="busy">查询</el-button>
        <el-button :disabled="busy || !report || changed" @click="download">导出 CSV</el-button>
      </form>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-if="changed && report" role="status">筛选条件已修改，请查询后再导出。</p>
      <template v-if="report">
        <p><span v-if="applied.workspaceId">工作区 #{{ applied.workspaceId }} · </span>{{ date(report.from) }} 至 {{ date(report.to) }} · 上海时间，周一为每周首日</p>
        <dl>
          <div v-for="[label, value] in metrics" :key="label">
            <dt>{{ label }}</dt>
            <dd>{{ value }}</dd>
          </div>
        </dl>
        <GPUDistribution v-if="admin || owners.length > 1" :rows="report.rows" :admin="admin" :disabled="changed || busy" :format="num" @inspect="inspect" />
        <TrainingProgress v-if="report.training" :progress="report.training" :date="date" :format="num" />
        <StorageTrend v-if="report.storage" :trend="report.storage" />
        <GPUReservations v-if="report.reservations && (admin || owners.length > 1)" :schedule="report.reservations" :disabled="changed || busy" @refresh="load" />
        <p>按每张卡的分配时长累计，待核期间继续计时。利用率和显存占用按有效采样时长加权，缺样不补零。低利用指 GPU 利用率低于 10%，空闲指 GPU 利用率与显存占用均为零。</p>
        <p v-if="applied.device">按设备查询时只统计收回预留，不含尚未绑定设备的排队和预约。预留时间不计入卡时。</p>
        <el-table :data="pageRows" empty-text="此范围内暂无用量记录" max-height="430" stripe>
          <el-table-column label="类型 / 状态" width="152">
            <template #default="{ row }">{{ labels[row.kind] || row.kind }}<br />{{ labels[row.status] || row.status }}</template>
          </el-table-column>
          <el-table-column label="成员 / 实例" width="120">
            <template #default="{ row }">{{ refID(row.ownerId) }} / {{ refID(row.instanceId) }}</template>
          </el-table-column>
          <el-table-column label="节点 / 设备" min-width="175">
            <template #default="{ row }">{{ refID(row.nodeId) }} · {{ row.device || (row.cards ? row.cards + ' 卡' : '—') }}</template>
          </el-table-column>
          <el-table-column label="统计区间" width="182">
            <template #default="{ row }">{{ date(row.start) }}<br v-if="row.end !== row.start" />{{ row.end !== row.start ? date(row.end) : '' }}</template>
          </el-table-column>
          <el-table-column label="卡时 / 覆盖率" width="130">
            <template #default="{ row }">{{ row.cardHours ? num(row.cardHours) + ' / ' + pct(row.coverage) : '—' }}</template>
          </el-table-column>
          <el-table-column label="利用率 / 显存" width="139">
            <template #default="{ row }">{{ row.cardHours ? pct(row.utilization) + ' / ' + pct(row.memory) : '—' }}</template>
          </el-table-column>
          <el-table-column label="低利用 / 空闲卡时" width="149">
            <template #default="{ row }">{{ row.sampleHours ? num(row.lowHours) + ' / ' + num(row.idleHours) : '—' }}</template>
          </el-table-column>
          <el-table-column label="排队 / 保留分钟" width="145">
            <template #default="{ row }">{{ row.waitMinutes || row.holdMinutes ? num(row.waitMinutes) + ' / ' + num(row.holdMinutes) : '—' }}</template>
          </el-table-column>
          <el-table-column v-if="admin" label="操作人 ID" width="97">
            <template #default="{ row }">{{ refID(row.actorId) }}</template>
          </el-table-column>
        </el-table>
        <el-pagination v-if="report.rows.length > 25" v-model:current-page="page" layout="prev, pager, next" :page-size="25" :total="report.rows.length" />
        <details v-if="admin">
          <summary>教师查看权限</summary>
          <p>用量报表含 CSV 导出。实验摘要不含模型与日志。多卡审批请在多卡申请中单独管理。</p>
          <form @submit.prevent="authorize(scope === 'experiment' ? { ...grant, scope } : grant, true)">
            <label>授权范围<select v-model="scope">
              <option value="report">用量报表</option>
              <option value="experiment">实验摘要</option>
            </select></label>
            <label>教师 ID<input v-model.number="grant.viewerId" required type="number" min="1" /></label>
            <label>成员 ID<input v-model.number="grant.ownerId" required type="number" min="1" /></label>
            <el-button native-type="submit" :disabled="busy">授权查看</el-button>
          </form>
          <div v-for="g in report.grants" :key="g.viewerId + '/' + g.ownerId">
            教师 #{{ g.viewerId }} 可查看成员 #{{ g.ownerId }} 的用量报表
            <el-button text type="danger" :disabled="busy" @click="authorize(g, false)">撤销</el-button>
          </div>
          <div v-for="g in report.experimentGrants" :key="'exp/' + g.viewerId + '/' + g.ownerId">
            教师 #{{ g.viewerId }} 可查看成员 #{{ g.ownerId }} 的实验摘要
            <el-button text type="danger" :disabled="busy" @click="authorize({ ...g, scope: 'experiment' }, false)">撤销</el-button>
          </div>
        </details>
      </template>
    </div>
  </el-drawer>
</template>

<script setup>
import { useRoute } from 'vue-router'
import { computed, ref, watch } from 'vue'
import TrainingProgress from './TrainingProgress.vue'
import GPUDistribution from './GPUDistribution.vue'
import StorageTrend from './StorageTrend.vue'
import GPUReservations from './GPUReservations.vue'
import service from '@/utils/request'

const route = useRoute()
const endpoint = '/instance/gpuUsage'
const visible = ref(false)
const report = ref(null)
const busy = ref(false)
const error = ref('')
const page = ref(1)
const admin = ref(false)
const owners = ref([])
const scope = ref('report')
const grant = ref({})
const filters = ref({ period: 'week' })
const applied = ref({})
const params = computed(() => Object.fromEntries(Object.entries(filters.value).filter(([key, value]) =>
  value !== '' && (filters.value.period === 'custom' || !['from', 'to'].includes(key)))))
const changed = computed(() => JSON.stringify(params.value) !== JSON.stringify(applied.value))
const pageRows = computed(() => report.value.rows.slice((page.value - 1) * 25, page.value * 25))
const labels = {
  released: '已解除预留', claimed: '已领取', held: '待领取', booked: '已预约', queued: '排队中', expired: '已过期', cancelled: '已取消',
  started: '已启动', starting: '启动中', failed: '失败', success: '成功', failure: '失败', denied: '已拒绝',
  'idle.notify': '闲置提醒', 'idle.stop': '闲置停机', 'gpu.reclaim': '回收', 'idle.release': '闲置释放',
  'gpu.report.grant': '报表授权', 'gpu.report.revoke': '撤销授权', 'instance.stop': '人工停机',
  'instance.start': '人工启动', reserved: '已保留'
}
const refID = id => id ? '#' + id : '—'
const date = value => new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false })
const num = value => value > 0 && value < 0.01 ? '<0.01' : value.toFixed(2)
const pct = value => value == null ? '未知' : num(value) + '%'
const metrics = computed(() => {
  const r = report.value
  return [
    ['累计卡时', num(r.cardHours)], ['有效利用率', pct(r.utilization)], ['采样覆盖率', pct(r.coverage)],
    ['显存占用', pct(r.memory)], ['低利用卡时', r.sampleHours ? num(r.lowHours) : '未知'],
    ['空闲卡时', r.sampleHours ? num(r.idleHours) : '未知'],
    ['排队分钟', applied.value.device ? '—' : num(r.waitMinutes)], [applied.value.device ? '收回预留分钟' : '保留分钟', num(r.holdMinutes)]
  ]
})
let generation = 0
function clear() {
  generation++
  filters.value = { period: 'week' }
  if (route.query.usageWorkspace) filters.value.workspaceId = route.query.usageWorkspace
  report.value = null
  busy.value = admin.value = false
  owners.value = []
  scope.value = 'report'
  grant.value = {}
  error.value = ''
}
function open() {
  clear()
  visible.value = true
  load()
}
watch(() => route.query.usageWorkspace, workspace => {
  if (workspace) open()
  else if (visible.value) {
    clear()
    visible.value = false
  }
}, { immediate: true })
function inspect(filter) {
  Object.assign(filters.value, filter)
  load()
}
async function load() {
  const teacher = owners.value.length > 1
  const current = ++generation
  busy.value = true
  error.value = ''
  report.value = null
  applied.value = params.value
  const result = await service.get(endpoint, { params: applied.value, quiet: true })
  if (current !== generation) return
  busy.value = false
  if (result.code !== 0 || (teacher && !result.data?.admin && !(result.data?.owners?.length > 1))) {
    clear()
    error.value = result.code === 0 ? '授权范围已变更，请重新打开报表' : result.msg || '查询失败'
    return
  }
  page.value = 1
  report.value = result.data
  admin.value = result.data.admin
  owners.value = result.data.owners || []
}
async function authorize(ids, allow) {
  const current = generation
  busy.value = true
  const result = await service.post(endpoint, { ...ids, grant: allow }, { quiet: true })
  if (current !== generation) return
  busy.value = false
  if (result.code !== 0) {
    error.value = result.msg || '更新权限失败'
    return
  }
  grant.value = {}
  await load()
}
async function download() {
  const current = generation
  busy.value = true
  const data = await service.get(endpoint, { params: { ...applied.value, ...(owners.value.length > 1 ? { mentor: true } : {}), export: true }, responseType: 'blob', quiet: true })
  if (current !== generation) return
  busy.value = false
  if (!(data instanceof Blob) || !data.type.startsWith('text/csv')) {
    clear()
    error.value = '导出失败，请重新查询并核对权限'
    return
  }
  const link = document.createElement('a')
  link.href = URL.createObjectURL(data)
  link.download = 'gpu-usage.csv'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
</script>

<style scoped>
.usage { color: var(--el-text-color-primary); font-size: 14px; }
form { display: flex; align-items: end; gap: 12px; flex-wrap: wrap; margin: 14px 0; }
label { display: grid; gap: 5px; }
input, select { box-sizing: border-box; width: 146px; min-height: 32px; padding: 5px 8px; border: 1px solid var(--el-border-color); border-radius: 4px; color: inherit; background: var(--el-bg-color); }
dl { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 8px; }
dl div { padding: 14px; background: var(--el-fill-color-light); border-radius: 6px; }
p, dt { color: var(--el-text-color-secondary); line-height: 1.65; }
dd { margin: 5px 0 0; font-size: 21px; font-variant-numeric: tabular-nums; }
summary { cursor: pointer; font-weight: 600; }
details { margin: 22px 0; }
[role=alert] { color: var(--el-color-danger); }

dl div:first-child { color:var(--el-color-primary); background:var(--el-color-primary-light-9); }
@media(max-width:540px) {
  dl { grid-template-columns:repeat(2,minmax(0,1fr)); }
  dl div { padding:10px; }
  dd { font-size:18px; }
  label { flex:1 1 120px; min-width:0; }
  input, select { width:100%; min-width:0; }
  .el-radio-group { width:100%; }
}
</style>
