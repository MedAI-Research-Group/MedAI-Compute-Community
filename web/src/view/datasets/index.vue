<template>
  <section :class="catalogDetail ? 'overlay' : 'library'">
    <template v-if="!catalogDetail">
    <header class="bar">
      <div class="actions"><router-link :to="{ name: 'resources' }">返回资源库</router-link><h1>数据集库</h1></div>
      <div class="actions">
        <StorageQuota />
        <el-button v-if="user.isAdmin" @click="showApprovals = true">审核公开申请</el-button>
        <el-button @click="refresh">刷新</el-button>
        <el-button v-if="canTransfer" @click="transfer()">传输中心</el-button>
        <el-button v-if="manage" type="primary" @click="start('create')">创建数据集</el-button>
      </div>
    </header>
    <p v-if="user.isReadOnly">当前账号仅可浏览数据集，无法上传、删除或申请公开。</p>
    <el-tabs class="page-tabs" v-model="visibility">
      <el-tab-pane label="公开数据集" name="public" />
      <el-tab-pane label="私有数据集" name="private" />
    </el-tabs>
    <el-drawer v-if="user.isAdmin" v-model="showApprovals" title="审核公开申请" size="min(650px, 100vw)"
      destroy-on-close @open="loadApplications" @close="applicationRequest?.abort()">
      <el-button :loading="applicationLoading" @click="loadApplications">刷新申请</el-button>
      <p v-if="applicationError" role="alert">读取申请失败，请刷新重试。</p>
      <PublicationReviews v-else-if="applications.length" :reviews="applications" admin @changed="afterReview" />
      <p v-else-if="applicationLoading" role="status">正在读取申请…</p>
      <el-empty v-else description="暂无待审核的数据集公开申请" />
    </el-drawer>
    <div v-if="quota" class="quota medai-card">
      <div class="amounts">
        <span>{{ personal ? '我的私有库' : '公开库' }}</span>
        <strong>数据集文件 {{ displayBytes(quota.datasetUsed) }}</strong>
        <span>模型文件 {{ displayBytes(quota.modelUsed) }}</span>
      </div>
      <span>共享磁盘已用 {{ displayBytes(quota.used) }}</span>
      <span v-if="!quota.unlimited">上限 {{ quota.total ? displayBytes(quota.total) : '未配置' }}</span>
      <span>预留 {{ displayBytes(quota.reserved) }}</span>
      <span v-if="!quota.unlimited">剩余 {{ quota.total ? displayBytes(quota.remaining) : '—' }}</span>
      <span v-if="quota.enforced === false">磁盘用量为估算值</span>
      <span v-if="quota.reason">{{ quota.reason }}</span>
      <div v-if="!quota.unlimited && quota.total > 0" class="meter">
        <i :style="{ width: quota.used / quota.total * 100 + '%' }"></i>
        <i :style="{ width: quota.reserved / quota.total * 100 + '%' }"></i>
      </div>
      <p v-if="quota.unlimited">资源库不设固定上限，上传受磁盘可用空间限制。文件大小包含历史版本。</p>
      <p v-else>文件大小包含历史版本。模型和数据集共用配额，磁盘占用还包括目录和临时文件。</p>
    </div>
    <div v-if="manage" class="bar intro medai-card">
      <div>
        <strong>通过传输中心导入数据</strong>
        <p>{{ personal ? '每次传输前均须管理员批准。' : '' }}校验通过后生成只读版本，已有实例继续使用原版本。</p>
      </div>
      <el-button @click="start('import')">从工作目录导入</el-button>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <div class="bar">
      <el-input v-model="query" class="search" clearable aria-label="搜索数据集" :placeholder="personal && user.isAdmin ? '搜索名称或归属账号' : '搜索数据集名称'" />
      <div class="actions">
        <select v-model="status" aria-label="按状态筛选">
          <option value="">全部状态</option>
          <option value="ready">已就绪</option>
          <option v-for="state in states" :key="state" :value="state">{{ label(state) }}</option>
        </select>
        <select v-model="sort" aria-label="排序">
          <option value="date">最近更新</option>
          <option value="size">容量优先</option>
          <option value="name">名称排序</option>
        </select>
      </div>
    </div>
    <div v-if="visibleTasks.length" class="panel medai-card">
      <h2>关联传输任务</h2>
      <div v-for="task in visibleTasks.slice(0, taskLimit)" :key="task.id" class="bar row">
        <div>{{ task.name }} {{ task.number ? 'v' + task.number : '' }} · {{ label(task.status) }}
          <p v-if="task.reason">{{ task.reason }}</p>
        </div>
        <el-button v-if="canTransfer" link type="primary" @click="router.push({ name: 'transfers', query: { id: task.id } })">查看任务</el-button>
      </div>
      <el-button v-if="visibleTasks.length > taskLimit" @click="taskLimit += 50">加载更多任务</el-button>
    </div>
    <div class="medai-card panel">
      <p v-if="!library && !error" role="status">正在读取数据集…</p>
      <p v-else-if="!rows.length && !error">{{ query || status ? '没有符合条件的数据集' : '暂无就绪版本' }}</p>
      <article v-for="{ item, latest, count } in rows" :key="item.id" class="row entry">
        <div>
          <button class="name" @click="select(item)">{{ item.name }}</button>
          <p v-if="item.ownerLabel">归属账号 {{ item.ownerLabel }}{{ item.otherOwner ? '' : '（我）' }}</p>
          <p>{{ item.description || '暂无简介' }}</p>
        </div>
        <div><strong>v{{ latest.number }}</strong> · <span class="ready">已就绪</span>
          <el-tag v-if="latest.inPlace" size="small">原地登记 · 只读</el-tag>
          <p>{{ localDateTime(latest.readyAt) }}</p>
        </div>
        <div>{{ displayBytes(latest.size) }} · {{ latest.fileCount }} 个文件<p>共 {{ item.versions.length }} 个版本</p></div>
        <span v-if="item.otherOwner">仅可查看基本信息</span>
        <span v-else>{{ count }} 个挂载实例</span>
        <el-button @click="select(item)">查看详情</el-button>
      </article>
    </div>
    <PublicationReviews v-if="personal && reviews.length" :reviews="reviews" @changed="refresh" />
    <template v-if="personal">
      <div>
        <el-button :aria-expanded="legacy" @click="legacy = !legacy">旧目录（版本未知）</el-button>
      </div>
      <FileManager v-if="legacy" datasets dataset-visibility="private" :writable="false" />
    </template>
    <el-dialog v-model="creating" :title="action === 'import' ? '从工作目录导入' : '创建数据集'" width="min(440px, 94vw)">
      <el-form label-position="top" @submit.prevent="continueTransfer">
        <el-form-item label="数据集名称"><el-input v-model="name" /></el-form-item>
        <el-form-item label="简介（可选）"><el-input v-model="description" type="textarea" /></el-form-item>
        <p v-if="reservedName" role="alert">同名数据集已原地登记，无法追加版本，请更名。</p>
        <p v-else-if="duplicate">已有同名数据集，请更名或追加版本。原版本会保留。</p>
        <p v-if="personal">请在传输中心确认已脱敏并取得使用授权，待管理员批准后再传输。</p>
        <el-button type="primary" native-type="submit" :disabled="!name.trim() || !library || reservedName">
          {{ duplicate && !reservedName ? '追加版本' : '前往传输中心' }}
        </el-button>
      </el-form>
    </el-dialog>
    </template>
    <el-drawer v-model="details" title="数据集详情" size="min(960px, 100vw)" append-to-body destroy-on-close
      @close="catalogDetail && router.back()">
      <DatasetDetail v-if="selected" :key="initialVersion" :initial-version="initialVersion" :item="selected" :manage="manage && !selected.otherOwner && !hasInPlace(selected)" :reviews="reviews"
        @append="version => append(selected, version)" @changed="refresh" @deleted="details = false; refresh()" />
    </el-drawer>
  </section>
</template>

<script setup>
import { taskContext } from '../workbench/useTasks'
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { getDatasetLibrary } from '@/api/instance/datasetLibrary'
import { displayBytes, localDateTime } from '@/utils/hostFormat'
import { useUserStore } from '@/pinia/modules/user'
import FileManager from '@/components/fileManager/index.vue'
import StorageQuota from '@/view/workDirectories/StorageQuota.vue'
import DatasetDetail from './DatasetDetail.vue'
import PublicationReviews from './PublicationReviews.vue'

const props = defineProps({ catalogDetail: Boolean })
const router = useRouter()
const route = useRoute()
const user = useUserStore()
const visibility = ref(route.query.visibility === 'private' && !route.query.versionId ? 'private' : 'public')
const personal = computed(() => visibility.value === 'private')
const canTransfer = computed(() => user.isAdmin || user.isSelfServiceMember)
const manage = computed(() => user.isAdmin || (personal.value && user.isSelfServiceMember))
const library = shallowRef()
const quota = computed(() => library.value?.quota)
const datasets = computed(() => library.value?.datasets || [])
const tasks = computed(() => library.value?.tasks || [])
const reviews = computed(() => library.value?.reviews || [])
const showApprovals = ref(false)
const applications = shallowRef([])
const applicationError = ref(false)
const applicationLoading = ref(false)
let applicationRequest
async function loadApplications() {
  applicationRequest?.abort()
  applicationRequest = new AbortController()
  const { signal } = applicationRequest
  applicationLoading.value = true
  applicationError.value = false
  applications.value = []
  try {
    const response = await getDatasetLibrary('public', signal)
    if (signal.aborted) return
    if (response.code !== 0) throw new Error()
    applications.value = response.data.reviews || []
  } catch {
    if (!signal.aborted) applicationError.value = true
  } finally {
    if (!signal.aborted) applicationLoading.value = false
  }
}
const inbox = inject(taskContext, null)
function afterReview() {
  inbox?.refresh()
  loadApplications()
  if (personal.value) refresh()
}
const legacy = ref(false)
const error = ref('')
const query = ref('')
const status = ref('')
const sort = ref('date')
const details = ref(false)
const selectedId = ref()
const initialVersion = ref()
const selected = computed(() => datasets.value.find(item => item.id === selectedId.value))
const creating = ref(false)
const name = ref('')
const description = ref('')
const action = ref('')
const duplicate = computed(() => datasets.value.find(item => !item.otherOwner && item.name === name.value.trim()))
const hasInPlace = item => item?.versions?.some(version => version.inPlace)
const reservedName = computed(() => hasInPlace(duplicate.value))
const states = computed(() => [...new Set(tasks.value.map(task => task.status))].filter(state => state !== 'ready'))
const labels = {
  preparing: '等待 SSH 文件清单',
  pending: '待审批', approved: '已批准', rejected: '已驳回', queued: '排队中', transferring: '传输中',
  uploading: '上传中', paused: '已暂停', verifying: '校验中', failed: '失败', cancelled: '已取消',
  withdrawn: '已撤回', waiting: '等待传输', running: '传输中', done: '已完成', expired: '已过期'
}
const label = state => labels[state] || state
const matches = item => [item.name, item.ownerLabel].some(value => value?.toLowerCase().includes(query.value.trim().toLowerCase()))
const taskLimit = ref(50)
watch([query, status, visibility], () => { taskLimit.value = 50 })
const visibleTasks = computed(() => tasks.value.filter(task => matches(task) && (!status.value || task.status === status.value)))
const rows = computed(() => {
  const related = new Set(visibleTasks.value.map(task => task.datasetId))
  return datasets.value.filter(item => item.versions?.length && matches(item) &&
    (!status.value || status.value === 'ready' || related.has(item.id))).map(item => ({
    item, latest: item.versions[0],
    count: new Set(item.versions.flatMap(version => (version.mounts || []).map(mount => mount.id))).size
  })).sort((a, b) => {
    if (sort.value === 'name') return a.item.name.localeCompare(b.item.name, 'zh-CN')
    if (sort.value === 'size') return b.latest.size - a.latest.size
    return Date.parse(b.latest.readyAt) - Date.parse(a.latest.readyAt)
  })
})

let request
let locating
async function refresh() {
  request?.abort()
  request = new AbortController()
  const { signal } = request
  try {
    const response = await getDatasetLibrary(visibility.value, signal)
    if (signal.aborted) return
    error.value = response.code === 0 ? '' : response.msg || '读取失败，请刷新重试'
    library.value = response.code === 0 ? response.data : undefined
    if (locating && library.value) {
      const item = datasets.value.find(item => item.versions?.some(v => v.id === locating))
      if (!item && !personal.value) {
        visibility.value = 'private'
        return
      }
      if (item) select(item, locating)
      else error.value = '指定版本不存在或无权访问'
      locating = undefined
    }
    if (!selected.value) details.value = false
    if (status.value !== 'ready' && !states.value.includes(status.value)) status.value = ''
  } catch (err) {
    if (!signal.aborted) error.value = '读取失败，请刷新重试'
  } finally {
    if (request?.signal === signal) {
      request = undefined
      if (props.catalogDetail && error.value && !details.value && !signal.aborted) {
        ElMessage.warning(error.value)
        router.back()
      }
    }
  }
}
watch(() => route.query.versionId, id => {
  locating = Number(id) || undefined
  if (locating) {
    if (personal.value) visibility.value = 'public'
    else refresh()
  }
})
locating = Number(route.query.versionId) || undefined
watch(visibility, () => {
  query.value = status.value = ''
  sort.value = 'date'
  library.value = undefined
  legacy.value = details.value = false
  refresh()
}, { immediate: true })
const timer = setInterval(() => {
  if (!request && !document.hidden && !creating.value && !details.value) refresh()
}, 15000)
onBeforeUnmount(() => {
  clearInterval(timer)
  request?.abort()
  applicationRequest?.abort()
})

function select(item, id = item.versions[0].id) {
  initialVersion.value = id
  selectedId.value = item.id
  details.value = true
}
function start(mode) {
  action.value = mode
  name.value = description.value = ''
  creating.value = true
}
function transfer(fields = {}) {
  router.push({ name: 'transfers', query: { kind: 'dataset', visibility: visibility.value, ...fields } })
}
function append(item, version, source) {
  transfer({ resourceId: item.id, versionId: version.id, version: (item.lastNumber || item.versions[0].number) + 1,
    name: item.name, description: item.description, source })
}
function continueTransfer() {
  if (!name.value.trim() || !library.value || reservedName.value) return
  const source = action.value === 'import' ? 'workspace' : undefined
  if (duplicate.value) return append(duplicate.value, duplicate.value.versions[0], source)
  transfer({ version: 1, name: name.value.trim(), description: description.value.trim(), source })
}
</script>

<style scoped>
.overlay { display: contents; }
.library { display: grid; grid-template-columns: minmax(0, 1fr); gap: 16px; overflow-wrap: anywhere; }
.bar, .actions, .quota { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.bar { justify-content: space-between; }
header a { color: var(--medai-primary); font-size: 13px; }
.actions .el-button { margin: 0; }
h1, h2 { margin: 0; font-size: var(--medai-title-size); letter-spacing: -.04em; }
h2 { font-size: 16px; }
p { color: var(--medai-muted); font-size: 13px; margin: 5px 0; }
.quota, .intro, .panel { padding: 16px 18px; }
.quota { gap: 10px 18px; font-size: 13px; overflow-wrap: anywhere; }
.amounts { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px 18px; width: 100%; }
.amounts strong { font-size: 16px; }
.quota p { width: 100%; margin: 0; line-height: 1.6; }
.meter { display: flex; width: 100%; height: 6px; border-radius: 4px; overflow: hidden; background: var(--medai-secondary); }
.meter i:first-child { background: linear-gradient(90deg, #38bdf8, #6366f1); }
.meter i + i { background: var(--medai-ring); }
.library :deep(.el-tabs__header) { margin: 0; }
.search { width: min(340px, 100%); }
select { background: var(--medai-surface); color: inherit; border: 1px solid var(--medai-border); border-radius: 11px; padding: 6px 10px; }
.row { padding: 14px 0; }
.row + .row { border-top: 1px solid var(--medai-border); }
.row:first-child { padding-top: 0; }
.row:last-child { padding-bottom: 0; }
.entry { display: grid; grid-template-columns: 2fr 1.5fr 1.3fr 1fr auto; align-items: center; gap: 12px; font-size: 14px; }
.name { color: var(--medai-primary); font-weight: 600; text-align: left; background: none; border: 0; padding: 0; cursor: pointer; overflow-wrap: anywhere; }
.ready { display: inline-block; padding: 2px 8px; color: var(--medai-success); background: var(--medai-success-bg); border-radius: 999px; font-size: 12px; }
@media (max-width: 920px) {
  .entry { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .entry > div:first-child { grid-column: 1 / -1; }
  .entry .el-button { justify-self: end; }
  .quota, .intro, .panel { padding: 12px; }
}
</style>
