<template>
  <section class="work-directories">
    <header class="heading">
      <h1>工作目录</h1>
      <div class="header-actions">
        <StorageQuota />
        <el-button v-if="user.isAdmin" @click="openHistory">复制记录</el-button>
        <el-button :loading="loading" @click="refresh()">刷新</el-button>
      </div>
    </header>

    <el-alert v-if="loadError" :title="loadError" type="error" :closable="false" />
    <div v-if="overview && user.isAdmin" class="summary">
      <article class="medai-card">
        <span><el-icon><FolderOpened /></el-icon> 可见工作目录</span>
        <strong>{{ overview.directories.length }} 个</strong>
      </article>
      <article class="medai-card">
        <span><el-icon><Coin /></el-icon> 已测磁盘占用</span>
        <strong>{{ displayBytes(overview.diskBytes) }}</strong>
        <small v-if="overview.unmeasured">{{ overview.unmeasured }} 个目录尚无可用的测量结果</small>
        <small v-if="staleCount">其中 {{ staleCount }} 个目录使用上次成功的结果</small>
      </article>
    </div>

    <template v-if="!user.isAdmin">
      <div class="filters member-filters">
        <div class="medai-segments" role="group" aria-label="关联状态">
          <button v-for="(label, key) in directoryStates" :key="key" type="button"
            :aria-pressed="stateFilter === key" @click="stateFilter = key">{{ label }}</button>
        </div>
        <el-input v-model="search" clearable placeholder="搜索目录名" aria-label="搜索目录名" class="search" />
        <el-select v-model="sortBy" clearable placeholder="最近登记" aria-label="按目录排序">
          <el-option label="占用从大到小" value="size" />
          <el-option label="闲置从久到近" value="idle" />
        </el-select>
      </div>
      <div v-loading="loading" class="medai-card directory-card" role="table" aria-label="我的工作目录">
        <div v-for="row in visibleRows" :key="row.ID" role="row" class="member-row">
          <span class="medai-tile" aria-hidden="true"><el-icon><FolderOpened /></el-icon></span>
          <div class="directory-info" role="cell">
            <button class="open-name" type="button" @click="openBrowser(row)">{{ row.name }}</button>
            <div class="linked-instance">
              {{ row.nodeName || '节点 #' + row.nodeId }} ·
              {{ isIdle(row) ? '闲置 ' + idleLabel(row) : row.instances?.map(i => i.name || '#' + i.id).join('、') || '未关联' }}
            </div>
          </div>
          <div class="usage" role="cell">
            <b>{{ usageLabel(row) }}</b>
            <div class="linked-instance">{{ localDateTime(row.measuredAt) }}</div>
            <div v-if="row.measurementError && row.diskBytes != null" class="measurement-warning">
              {{ row.measurementError }}，沿用上次结果 · 上次成功 {{ localDateTime(row.lastSuccessAt) }}
            </div>
          </div>
          <el-button @click="openBrowser(row)">打开</el-button>
        </div>
        <el-empty v-if="!loading && !visibleRows.length" :description="emptyText" />
      </div>
      <small v-if="overview" class="directory-note">
        已测磁盘占用 {{ displayBytes(overview.diskBytes) }}
        <template v-if="overview.unmeasured"> · {{ overview.unmeasured }} 个目录尚无可用的测量结果</template>
        <template v-if="staleCount"> · 其中 {{ staleCount }} 个目录使用上次成功的结果</template>
        · 删除实例后，工作目录和文件仍保留。
      </small>
    </template>
    <article v-else class="medai-card directory-card">
      <div class="filters" aria-label="工作目录筛选">
        <el-input v-model="search" clearable placeholder="搜索目录名" aria-label="搜索目录名" class="search" />
        <el-select v-if="user.isAdmin" v-model="ownerFilter" clearable placeholder="全部归属" aria-label="按归属筛选">
          <el-option label="归属未登记" :value="0" />
          <el-option v-for="owner in filterOwners" :key="owner.id" :label="owner.label" :value="owner.id" />
        </el-select>
        <el-select v-model="stateFilter" clearable placeholder="全部状态" aria-label="按关联状态筛选">
          <el-option label="已关联" value="attached" />
          <el-option label="闲置" value="idle" />
          <el-option label="闲置超过 30 天" value="longIdle" />
        </el-select>
        <el-select v-model="sortBy" clearable placeholder="最近登记" aria-label="工作目录排序">
          <el-option label="占用从大到小" value="size" />
          <el-option label="闲置从久到近" value="idle" />
        </el-select>
      </div>

      <el-table v-loading="loading" :data="visibleRows" row-key="ID" :empty-text="emptyText">
        <el-table-column label="目录名称" min-width="155">
          <template #default="{ row }">
            <el-button type="primary" link class="directory-name" :title="row.name" @click="openBrowser(row)">{{ row.name }}</el-button>
          </template>
        </el-table-column>
        <el-table-column v-if="user.isAdmin" label="归属成员" min-width="120">
          <template #default="{ row }">{{ ownerLabel(row) }}</template>
        </el-table-column>
        <el-table-column label="节点" min-width="110" show-overflow-tooltip>
          <template #default="{ row }">{{ row.nodeName || '节点 #' + row.nodeId }}</template>
        </el-table-column>
        <el-table-column label="关联实例" min-width="165">
          <template #default="{ row }">
            <el-tag v-if="isIdle(row)" type="info" size="small">闲置</el-tag>
            <template v-else>
              <el-tag size="small">已关联</el-tag>
              <div v-for="instance in row.instances" :key="instance.id" class="linked-instance">
                {{ instance.name || '实例 #' + instance.id }} · {{ instanceStatus[instance.status] || '状态未知' }}
              </div>
            </template>
          </template>
        </el-table-column>
        <el-table-column label="磁盘占用" min-width="132">
          <template #default="{ row }">
            <span :class="{ 'measurement-error': row.diskBytes == null && row.measuredAt }">{{ usageLabel(row) }}</span>
            <div v-if="row.measurementError && row.diskBytes != null" class="measurement-warning">
              {{ row.measurementError }}，沿用上次结果
            </div>
          </template>
        </el-table-column>
        <el-table-column label="闲置时长" min-width="100">
          <template #default="{ row }">{{ idleLabel(row) }}</template>
        </el-table-column>
        <el-table-column label="最近测量" min-width="155">
          <template #default="{ row }">
            {{ localDateTime(row.measuredAt) }}
            <div v-if="row.measurementError && row.lastSuccessAt" class="linked-instance">上次成功 {{ localDateTime(row.lastSuccessAt) }}</div>
          </template>
        </el-table-column>
        <el-table-column v-if="user.isAdmin" label="操作" min-width="203">
          <template #default="{ row }">
            <el-button size="small" type="primary" link @click="openEditor('owner', row)">设置归属</el-button>
            <el-button size="small" type="primary" link @click="openEditor('copy', row)">复制</el-button>
            <el-tooltip v-if="!isIdle(row) || row.copying" :content="isIdle(row) ? '复制完成后可永久删除' : '解除实例关联后可永久删除'">
              <span class="disabled-action" tabindex="0"><el-button size="small" type="danger" link disabled>永久删除</el-button></span>
            </el-tooltip>
            <el-button v-else size="small" type="danger" link :loading="deleting === row.ID"
              :disabled="deleting !== null" @click="removeDirectory(row)">永久删除</el-button>
          </template>
        </el-table-column>
      </el-table>
    </article>

    <el-dialog :model-value="Boolean(browserDirectory)" :title="browserDirectory?.name" width="min(1100px, 96vw)"
      :before-close="closeBrowser" destroy-on-close>
      <FileManager v-if="browserDirectory" :key="browserDirectory.ID + ':' + browserPath" ref="browser"
        :initial-path="browserPath" :work-directory-id="browserDirectory.ID"
        :writable="user.isAdmin || (user.isSelfServiceMember && browserDirectory.ownerId === user.userInfo.ID)" />
    </el-dialog>

    <el-dialog v-if="user.isAdmin" :model-value="Boolean(editor)" :title="editor?.kind === 'owner' ? '设置归属' : '复制工作目录'"
      width="min(430px, 94vw)" :before-close="closeEditor" destroy-on-close>
      <el-form v-if="editor" label-position="top" @submit.prevent="submitEditor">
        <p class="editor-directory">{{ editor.directory.name }}</p>
        <el-form-item v-if="editor.kind === 'owner'" label="归属成员">
          <el-select v-model="selectedOwner" filterable class="full-width" placeholder="选择成员账号">
            <el-option v-for="member in overview.members" :key="member.id" :label="memberLabel(member)" :value="member.id" />
          </el-select>
        </el-form-item>
        <el-form-item v-else label="副本名称">
          <el-input v-model="copyName" maxlength="255" />
        </el-form-item>
        <el-alert v-if="editorError" :title="editorError" type="error" :closable="false" />
      </el-form>
      <template #footer>
        <el-button :disabled="saving" @click="editor = null">取消</el-button>
        <el-button type="primary" :loading="saving" :disabled="editor?.kind === 'owner' ? !selectedOwner : !copyName.trim()"
          @click="submitEditor">{{ editor?.kind === 'owner' ? '保存' : '开始复制' }}</el-button>
      </template>
    </el-dialog>

    <el-dialog v-if="user.isAdmin" v-model="historyOpen" title="复制记录" width="min(930px, 96vw)" destroy-on-close>
      <el-alert v-if="historyError" :title="historyError" type="error" :closable="false" />
      <el-table :data="copies" row-key="ID" max-height="460" empty-text="暂无复制记录">
        <el-table-column prop="sourceName" label="源目录" min-width="140" show-overflow-tooltip />
        <el-table-column prop="destinationName" label="目标目录" min-width="140" show-overflow-tooltip />
        <el-table-column prop="requesterName" label="发起人" min-width="110" show-overflow-tooltip />
        <el-table-column label="发起时间" min-width="145">
          <template #default="{ row }">{{ localDateTime(row.CreatedAt) }}</template>
        </el-table-column>
        <el-table-column label="状态" min-width="190">
          <template #default="{ row }">
            <el-tag size="small" :type="row.status === 'completed' ? 'success' : row.status === 'failed' ? 'danger' : 'info'">
              {{ row.status === 'completed' ? '完成' : row.status === 'failed' ? '失败' : '处理中' }}
            </el-tag>
            <el-button v-if="row.status === 'failed' && directoriesById.has(row.sourceId)" size="small" type="primary" link
              @click="retryCopy(row)">重试</el-button>
            <div v-if="row.message" class="history-message">{{ row.message }}</div>
          </template>
        </el-table-column>
      </el-table>
    </el-dialog>
  </section>
</template>

<script setup>
import StorageQuota from './StorageQuota.vue'
import { computed, h, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteUpdate, useRoute } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { assignWorkDirectory, copyWorkDirectory, deleteWorkDirectory, getWorkDirectories, getWorkDirectoryCopies } from '@/api/workDirectories'
import FileManager from '@/components/fileManager/index.vue'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes, localDateTime } from '@/utils/hostFormat'

const user = useUserStore()
const overview = shallowRef()
const staleCount = computed(() => overview.value?.directories.filter(row => row.measurementError && row.diskBytes != null).length ?? 0)
const copies = shallowRef([])
const loading = ref(false)
const loadError = ref('')
const historyError = ref('')
const historyOpen = ref(false)
const browserDirectory = shallowRef()
const browserPath = ref('')
const route = useRoute()
const browser = ref()
const editor = shallowRef(null)
const selectedOwner = ref()
const copyName = ref('')
const editorError = ref('')
const saving = ref(false)
const deleting = ref(null)

const search = ref('')
const ownerFilter = ref()
const directoryStates = { '': '全部', attached: '已关联', idle: '闲置', longIdle: '闲置超过 30 天' }
const stateFilter = ref('')
const sortBy = ref('')
const now = ref(Date.now())
const hour = 60 * 60 * 1000
const day = 24 * hour
const instanceStatus = {
  running: '运行中', exited: '已停止', stopped: '已停止', paused: '已暂停',
  restarting: '重启中', creating: '创建中', created: '已创建', dead: '异常', error: '异常'
}

const directories = computed(() => overview.value?.directories || [])
const directoriesById = computed(() => new Map(directories.value.map((row) => [row.ID, row])))
const membersById = computed(() => new Map((overview.value?.members || []).map((member) => [member.id, member])))
const filterOwners = computed(() => {
  const owners = new Map((overview.value?.members || []).map((member) => [member.id, memberLabel(member)]))
  for (const row of directories.value) {
    if (row.ownerId != null && !owners.has(row.ownerId)) owners.set(row.ownerId, ownerLabel(row))
  }
  return Array.from(owners, ([id, label]) => ({ id, label }))
})
const emptyText = computed(() => directories.value.length ? '没有符合筛选条件的工作目录' : '暂无工作目录')
const visibleRows = computed(() => {
  const term = search.value.trim().toLowerCase()
  const selected = directories.value.filter((row) => {
    if (term && !row.name.toLowerCase().includes(term)) return false
    if (ownerFilter.value != null && ownerFilter.value !== '' && (row.ownerId ?? 0) !== ownerFilter.value) return false
    if (stateFilter.value === 'attached') return !isIdle(row)
    if (stateFilter.value === 'idle') return isIdle(row)
    if (stateFilter.value === 'longIdle') return idleTime(row) > 30 * day
    return true
  })
  if (sortBy.value === 'size') return selected.sort((a, b) => (b.diskBytes ?? -1) - (a.diskBytes ?? -1))
  if (sortBy.value === 'idle') return selected.sort((a, b) => idleTime(b) - idleTime(a))
  return selected
})

function memberLabel(member) {
  return member.nickName && member.nickName !== member.username ? member.nickName + ' (' + member.username + ')' : member.username
}

function ownerLabel(row) {
  if (row.ownerId == null) return '未登记'
  const member = membersById.value.get(row.ownerId)
  return member ? memberLabel(member) : row.ownerName || '账号 #' + row.ownerId
}

function isIdle(row) {
  return !!row.idleSince && !row.instances?.length
}

function idleTime(row) {
  return isIdle(row) ? Math.max(0, now.value - Date.parse(row.idleSince)) : -1
}

function idleLabel(row) {
  const elapsed = idleTime(row)
  if (elapsed < 0) return '—'
  if (elapsed < hour) return '不足 1 小时'
  if (elapsed < day) return Math.floor(elapsed / hour) + ' 小时'
  return Math.floor(elapsed / day) + ' 天'
}

function usageLabel(row) {
  if (row.diskBytes != null) return displayBytes(row.diskBytes)
  if (row.measurementError) return row.measurementError
  return row.measuredAt ? '测量失败' : '未测量'
}

let refreshing = false
let pollTimer

async function refresh(background = false) {
  if (refreshing) return
  refreshing = true
  loading.value = !background
  now.value = Date.now()
  try {
    const [list, jobs] = await Promise.all([
      getWorkDirectories(),
      user.isAdmin ? getWorkDirectoryCopies() : null
    ])
    loadError.value = list.code === 0 ? '' : list.msg || '无法读取工作目录'
    if (list.code === 0) overview.value = list.data
    if (jobs) {
      historyError.value = jobs.code === 0 ? '' : jobs.msg || '无法读取复制记录'
      if (jobs.code === 0) copies.value = jobs.data
    }
  } finally {
    loading.value = false
    refreshing = false
  }
}

function openHistory() {
  historyOpen.value = true
  void refresh(true)
}

function openBrowser(directory, path = '') {
  browserPath.value = path
  browserDirectory.value = directory
}

onBeforeRouteUpdate(async (to, from) => {
  if (to.query.directoryId !== from.query.directoryId || to.query.path !== from.query.path) {
    return browser.value?.confirmDiscard()
  }
})
watch([() => !!overview.value, () => route.query.directoryId, () => route.query.path], ([ready, id, path]) => {
  if (!ready) return
  if (id == null) return openBrowser(undefined)
  const directory = typeof id === 'string' && /^[1-9]\d*$/.test(id) && directoriesById.value.get(Number(id))
  if (!directory || (path != null && typeof path !== 'string')) {
    openBrowser(undefined)
    ElMessage.warning('无法打开传输结果，请检查工作目录和路径')
    return
  }
  openBrowser(directory, path || '')
})

async function closeBrowser(done) {
  if (browser.value && !await browser.value.confirmDiscard()) return
  browserDirectory.value = undefined
  done()
}

function openEditor(kind, directory, name = directory.name + ' 副本') {
  selectedOwner.value = directory.ownerId
  copyName.value = name
  editorError.value = ''
  editor.value = { kind, directory }
}

function closeEditor(done) {
  if (saving.value) return
  editor.value = null
  done()
}

async function submitEditor() {
  if (saving.value || !editor.value) return
  const { kind, directory } = editor.value
  if (kind === 'owner' ? !selectedOwner.value : !copyName.value.trim()) return
  saving.value = true
  editorError.value = ''
  try {
    const result = kind === 'owner'
      ? await assignWorkDirectory(directory.ID, selectedOwner.value)
      : await copyWorkDirectory(directory.ID, copyName.value)
    if (result.code !== 0) {
      editorError.value = result.msg || '操作失败'
      return
    }
    editor.value = null
    ElMessage.success(result.msg)
    if (kind === 'copy') historyOpen.value = true
    await refresh(true)
  } finally {
    saving.value = false
  }
}

function retryCopy(job) {
  const directory = directoriesById.value.get(job.sourceId)
  if (!directory) return
  historyOpen.value = false
  openEditor('copy', directory, job.destinationName)
}

async function removeDirectory(row) {
  try {
    await ElMessageBox.confirm(h('div', [
      h('p', ['工作目录 ', h('strong', row.name)]),
      h('p', '归属成员 ' + ownerLabel(row)),
      h('p', '磁盘占用 ' + usageLabel(row)),
      h('p', '此操作将永久删除目录及其中的全部文件。')
    ]), '永久删除工作目录', {
      confirmButtonText: '永久删除',
      cancelButtonText: '取消',
      confirmButtonClass: 'el-button--danger',
      type: 'warning'
    })
  } catch {
    return
  }
  deleting.value = row.ID
  try {
    const result = await deleteWorkDirectory(row.ID, row.name, row.ownerId)
    if (result.code === 0) ElMessage.success(result.msg)
    await refresh(true)
  } finally {
    deleting.value = null
  }
}

onMounted(() => {
  void refresh()
  pollTimer = setInterval(() => {
    now.value = Date.now()
    if (historyOpen.value || copies.value.some((job) => job.status === 'queued' || job.status === 'running')) void refresh(true)
  }, 5000)
})
onBeforeUnmount(() => clearInterval(pollTimer))
</script>

<style scoped>
.work-directories { display: grid; gap: 16px; }
.heading, .header-actions, .filters { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.heading { justify-content: space-between; }
h1 { margin: 0; font-size: var(--medai-title-size); letter-spacing: -.04em; }
.summary { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
.summary article { display: grid; align-content: start; gap: 6px; padding: 15px 18px; }
.summary span, .summary small, .linked-instance { color: var(--medai-muted); }
.summary strong { font-size: clamp(20px, 2.2vw, 28px); font-variant-numeric: tabular-nums; }
.summary span { display: flex; gap: 8px; align-items: center; }
.summary .el-icon { color: var(--medai-primary); }
.summary article:last-child .el-icon { color: var(--medai-success); }
.directory-card { min-width: 0; padding: 15px; }
.filters { margin-bottom: 12px; }
.member-filters { margin: 0; }
.member-filters .medai-segments { margin-right: auto; }
.member-row { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; padding: 16px 4px; }
.member-row + .member-row { border-top: 1px solid var(--medai-border); }
.directory-info { flex: 1 1 180px; min-width: 0; }
.open-name { cursor: pointer; background: none; color: var(--medai-text); padding: 0; border: none; font-weight: 600; font-size: 16px; text-align: left; overflow-wrap: anywhere; }
.open-name:hover { color: var(--medai-primary); }
.directory-note { color: var(--medai-muted); }
.usage { max-width: 100%; overflow-wrap: anywhere; margin-right: 6px; }
@media (max-width: 620px) {
  .member-row { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; }
  .member-row .usage { grid-area: 2 / 2 / 3 / 4; }
}
.filters .search { width: min(230px, 100%); }
.filters .el-select { width: 158px; }
.directory-name { display: block; width: 100%; overflow: hidden; text-overflow: ellipsis; text-align: left; }
.linked-instance, .history-message { margin-top: 4px; font-size: 12px; overflow-wrap: anywhere; }
.measurement-error { color: var(--el-color-danger); }
.measurement-warning { margin-top: 4px; font-size: 12px; color: var(--el-color-warning-dark-2); }
.disabled-action { margin-left: 12px; }
.editor-directory { margin: 0 0 12px; font-weight: 600; overflow-wrap: anywhere; }
.full-width { width: 100%; }
@media (max-width: 560px) {
  .summary article, .directory-card { padding: 12px; }
  .filters .search { width: 100%; }
}
</style>
