<template>
  <section class="file-manager medai-card" aria-label="在线文件管理器" @dragover.prevent="dragOver" @dragleave="dragLeave" @drop.prevent="drop">
    <header class="file-toolbar">
      <div class="navigation">
        <el-button size="small" :disabled="atRoot || loading" @click="navigate(parentPath)"><el-icon><ArrowUp /></el-icon>上一级</el-button>
        <el-button size="small" :loading="loading" @click="refresh"><el-icon><RefreshRight /></el-icon>刷新</el-button>
        <nav class="breadcrumbs" aria-label="当前目录">
          <template v-for="(crumb, index) in crumbs" :key="crumb.path">
            <span v-if="index" aria-hidden="true">/</span>
            <button type="button" :aria-current="index === crumbs.length - 1 ? 'location' : undefined" @click="navigate(crumb.path)">{{ crumb.label }}</button>
          </template>
        </nav>
      </div>
      <div v-if="host" class="location">
        <form @submit.prevent="navigate(address)">
          <el-input v-model="address" placeholder="宿主机绝对路径" aria-label="宿主机绝对路径" size="small">
            <template #append><el-button native-type="submit">前往</el-button></template>
          </el-input>
        </form>
        <div class="quick-paths">
          <button v-for="bookmark in bookmarks" :key="bookmark.path" type="button" @click="navigate(bookmark.path)">{{ bookmark.label }}</button>
        </div>
      </div>
      <div class="file-actions">
        <el-input v-model="filter" clearable placeholder="过滤文件名" aria-label="过滤文件名" size="small" class="filter" />
        <el-checkbox v-if="!datasets" v-model="showHidden" @change="refresh">显示隐藏文件</el-checkbox>
        <div v-if="canWrite" class="actions">
          <el-button size="small" @click="create(false)">新建文件</el-button>
          <el-button size="small" @click="create(true)">新建文件夹</el-button>
          <el-button v-if="workspace" size="small" :disabled="uploading" :loading="openingTransfer" @click="openTransfer()">大文件或文件夹</el-button>
          <el-button size="small" type="primary" :loading="uploading" @click="uploadInput?.click()"><el-icon><Upload /></el-icon>上传</el-button>
          <input ref="uploadInput" type="file" multiple hidden @change="picked">
        </div>
        <span v-else-if="listing && !loading && !currentDirectoryFailed" class="access-note">{{ writable ? '当前目录只读' : '只读权限' }}</span>
        <span v-if="uploading" role="status" class="access-note">上传中 {{ uploadProgress }} · 每个请求上限 100 MiB</span>
      </div>
    </header>

    <div class="file-split" :class="{ 'file-dragging': dragging && canWrite }">
      <div class="file-list">
        <div v-if="listError" class="directory-error" role="alert">
          <strong>{{ listError.directory || rootLabel }}</strong>
          <span>{{ listError.message }}</span>
        </div>
        <div v-if="loading && !listing" class="file-empty" role="status">正在读取目录…</div>
        <div v-else-if="listing && !currentDirectoryFailed && !visibleEntries.length" class="file-empty">
          <span>{{ filter ? '没有匹配的文件' : '目录为空' }}</span>
          <small v-if="canWrite && !filter">拖拽文件到此处上传</small>
        </div>
        <table v-else-if="listing && !currentDirectoryFailed">
          <thead><tr><th>名称</th><th>大小</th><th v-if="canWrite">操作</th></tr></thead>
          <tbody>
            <tr v-for="row in visibleEntries" :key="row.path" :class="{ selected: selected?.path === row.path }">
              <td>
                <button type="button" class="file-name" :title="row.name" @click="choose(row)">
                  <el-icon :class="{ folder: row.isDir }"><Folder v-if="row.isDir" /><Document v-else /></el-icon>
                  <span>{{ row.name }}</span>
                  <small v-if="row.readable === false" class="restricted">权限受限</small>
                </button>
              </td>
              <td>{{ row.isDir ? '—' : displayBytes(row.size) }}</td>
              <td v-if="canWrite">
                <el-dropdown trigger="click" @command="(action) => fileAction(action, row)">
                  <button type="button" class="row-actions" :aria-label="row.name + ' 操作'"><el-icon><MoreFilled /></el-icon></button>
                  <template #dropdown>
                    <el-dropdown-menu>
                      <el-dropdown-item command="rename">重命名 / 移动</el-dropdown-item>
                      <el-dropdown-item v-if="!row.isDir" command="download">下载</el-dropdown-item>
                      <el-dropdown-item v-if="workspace && row.readable !== false" command="transfer">作为来源导入</el-dropdown-item>
                      <el-dropdown-item command="delete" divided>删除</el-dropdown-item>
                    </el-dropdown-menu>
                  </template>
                </el-dropdown>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <FilePreview ref="preview" :entry="selected" :client="client" :writable="canWrite" :review-only="!!reviewId" @saved="patchEntry" />
    </div>
  </section>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { onBeforeRouteLeave, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { fileManagerClient, uploadLimit } from '@/api/fileManager'
import { getWorkDirectories } from '@/api/workDirectories'
import { displayBytes } from '@/utils/hostFormat'
import FilePreview from './filePreview.vue'

const props = defineProps({
  instanceId: Number,
  workDirectoryId: Number,
  datasets: Boolean,
  datasetVisibility: String,
  versionId: Number,
  reviewId: Number,
  versionLabel: String,
  writable: Boolean,
  initialPath: { type: String, default: '' },
  bookmarks: { type: Array, default: () => [] }
})
const host = props.instanceId == null && props.workDirectoryId == null && !props.datasets
const workspace = !host && !props.datasets
const router = useRouter()
const openingTransfer = ref(false)
const client = fileManagerClient(props)
const listing = shallowRef()
const selected = shallowRef()
const path = ref(props.initialPath || (host ? '/' : ''))
const address = ref(path.value)
const filter = ref('')
const listError = shallowRef()
const showHidden = ref(false)
const loading = ref(false)
const dragging = ref(false)
const uploading = ref(false)
const uploadProgress = ref('')
const uploadInput = ref()
const preview = ref()
let request
let uploadRequest

const rootPath = host ? '/' : ''
const rootLabel = props.versionLabel || (props.datasets ? ['/datasets', props.datasetVisibility].filter(Boolean).join('/') : host ? '/' : '/data')
const atRoot = computed(() => path.value === rootPath)
const parentPath = computed(() => listing.value?.parent ?? (path.value.split('/').slice(0, -1).join('/') || rootPath))
const currentDirectoryFailed = computed(() => listError.value?.directory === path.value)
const canWrite = computed(() => props.writable && listing.value?.writable && !currentDirectoryFailed.value && !loading.value)
const visibleEntries = computed(() => {
  const query = filter.value.trim().toLowerCase()
  return (listing.value?.entries || []).filter((entry) => !query || entry.name.toLowerCase().includes(query))
})
const crumbs = computed(() => {
  const result = [{ label: rootLabel, path: rootPath }]
  let prefix = ''
  for (const part of path.value.split('/').filter(Boolean)) {
    prefix = prefix ? prefix + '/' + part : part
    result.push({ label: part, path: host ? '/' + prefix : prefix })
  }
  return result
})

async function list(directory = path.value) {
  request?.abort()
  request = new AbortController()
  const { signal } = request
  loading.value = true
  listError.value = undefined
  try {
    const result = await client.list(directory, showHidden.value, signal)
    if (signal.aborted) return
    if (result.code !== 0) {
      listError.value = { directory, message: result.msg || '无法读取目录' }
      return
    }
    if (result.data.path !== path.value) {
      selected.value = undefined
      filter.value = ''
    }
    listing.value = result.data
    path.value = result.data.path
    address.value = path.value
  } catch {
    if (!signal.aborted) listError.value = { directory, message: '无法读取目录' }
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

async function navigate(directory) {
  if (directory !== path.value && !await confirmDiscard()) return
  await list(directory)
}

async function refresh() {
  await list()
}

async function choose(row) {
  if (row.isDir) return navigate(row.path)
  if (selected.value?.path !== row.path && await confirmDiscard()) selected.value = row
}

function patchEntry(updated) {
  listing.value = { ...listing.value, entries: listing.value.entries.map((row) => row.path === updated.path ? updated : row) }
  if (selected.value?.path === updated.path) selected.value = updated
}

function childPath(name) {
  return path.value === rootPath ? rootPath + name : path.value + '/' + name
}

async function prompt(message, title, options) {
  try {
    return (await ElMessageBox.prompt(message, title, options)).value
  } catch {
    return null
  }
}

async function create(directory) {
  const title = directory ? '新建文件夹' : '新建文件'
  const name = await prompt('请输入名称', title, {
    inputValidator: (value) => !!value && !/[\\/\0]/.test(value) && !['.', '..'].includes(value) || '请输入有效的文件名'
  })
  if (name == null) return
  const result = await client.create(childPath(name), directory)
  if (result.code === 0) await refresh()
}

async function fileAction(action, row) {
  if (action === 'transfer') return openTransfer(row)
  if (action === 'download') {
    window.location.assign(client.rawURL(row.path, true))
    return
  }
  const affected = selected.value?.path === row.path
  if (affected && !await confirmDiscard()) return
  if (action === 'rename') {
    const target = await prompt(host ? '输入目标绝对路径' : '输入相对于 /data 的目标路径', '重命名 / 移动', {
      inputValue: row.path, inputValidator: (value) => !!value || '请输入目标路径'
    })
    if (target == null || target === row.path) return
    const result = await client.rename(row.path, target)
    if (result.code !== 0) return
  } else if (action === 'delete') {
    try {
      const details = row.isDir ? '及其全部内容' : ''
      await ElMessageBox.confirm('确定删除「' + row.name + '」' + details + '？', '删除确认', { type: 'warning' })
    } catch {
      return
    }
    const result = await client.remove(row.path)
    if (result.code !== 0) return
  }
  if (affected) selected.value = undefined
  await refresh()
}

function dragOver(event) {
  if (canWrite.value && event.dataTransfer?.types.includes('Files')) {
    event.dataTransfer.dropEffect = 'copy'
    dragging.value = true
  }
}

function dragLeave(event) {
  if (!event.currentTarget.contains(event.relatedTarget)) dragging.value = false
}

async function openTransfer(source, file) {
  if (!canWrite.value || openingTransfer.value) return
  openingTransfer.value = true
  const parent = path.value
  const query = source
    ? { kind: 'dataset', source: 'workspace', sourcePath: source.path, name: source.name }
    : { kind: 'workspace', parent }
  if (file) Object.assign(query, { name: file.name, destination: childPath(file.name) })
  try {
    let directoryId = props.workDirectoryId
    if (!directoryId) {
      const result = await getWorkDirectories().catch(() => null)
      directoryId = result?.data?.directories?.find(row =>
        row.instances?.some(instance => (instance.id ?? instance.ID) === props.instanceId))?.ID
      if (!preview.value || path.value !== parent) return
    }
    if (directoryId) query[source ? 'sourceId' : 'directoryId'] = directoryId
    else ElMessage.warning('未找到实例关联的工作目录，请在传输中心选择目录')
    await router.push({ path: '/layout/transfers', query })
  } finally {
    openingTransfer.value = false
  }
}

function drop(event) {
  dragging.value = false
  const files = event.dataTransfer?.files
  if (!canWrite.value || !files?.length) return
  if (workspace && Array.from(event.dataTransfer.items || []).some(item => item.webkitGetAsEntry?.()?.isDirectory)) {
    ElMessage.info('请在传输中心选择文件夹，无需审批')
    return openTransfer()
  }
  upload(Array.from(files))
}

function picked(event) {
  upload(Array.from(event.target.files))
  event.target.value = ''
}

async function upload(files) {
  if (!canWrite.value || uploading.value || !files.length) return
  if (workspace && files.length === 1 && files[0].size > uploadLimit) {
    ElMessage.info('超过 100 MiB，请在传输中心重新选择文件进行分片上传，无需审批')
    return openTransfer(null, files[0])
  }
  uploading.value = true
  uploadRequest = new AbortController()
  const { signal } = uploadRequest
  const destination = path.value
  let uploaded = 0
  try {
    for (const [index, file] of files.entries()) {
      if (signal.aborted) return
      uploadProgress.value = (index + 1) + ' / ' + files.length
      if (file.size > uploadLimit) {
        ElMessage.error(file.name + (workspace ? ' 超过 100 MiB，请使用“大文件或文件夹”上传' : ' 超出 100 MiB 上传请求限制'))
        continue
      }
      if ((await client.upload(destination, file, signal)).code === 0) uploaded++
    }
    if (uploaded) {
      ElMessage.success('已上传 ' + uploaded + ' 个文件')
      if (path.value === destination) await refresh()
    }
  } catch {
    if (!signal.aborted) ElMessage.error('上传中断')
  } finally {
    uploading.value = false
  }
}

async function confirmDiscard() {
  return preview.value ? preview.value.confirmDiscard() : true
}

onMounted(refresh)
onBeforeRouteLeave(confirmDiscard)
onBeforeUnmount(() => {
  request?.abort()
  uploadRequest?.abort()
})
defineExpose({ confirmDiscard })
</script>

<style scoped>
.file-manager { display: flex; flex-direction: column; min-height: min(620px, 72vh); overflow: hidden; }
.file-toolbar { display: grid; gap: 12px; padding: 16px; background: var(--medai-surface); border-bottom: 1px solid var(--medai-border); }
.navigation, .file-actions, .location, .quick-paths, .actions { display: flex; align-items: center; flex-wrap: wrap; column-gap: 8px; row-gap: 6px; }
.navigation :deep(.el-button + .el-button), .actions :deep(.el-button + .el-button) { margin-left: 0; }
.navigation :deep(.el-icon), .actions :deep(.el-icon) { margin-right: 5px; }
.location > form { display: flex; flex: 1 1 230px; }
.quick-paths button, .breadcrumbs button { border: 0; border-radius: 999px; background: var(--medai-secondary); color: var(--medai-text); cursor: pointer; padding: 4px 8px; font-size: 12px; overflow-wrap: anywhere; }
.quick-paths button:hover, .breadcrumbs button:hover { background: var(--medai-soft); }
.breadcrumbs { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; color: var(--medai-muted); }
.breadcrumbs [aria-current] { color: var(--medai-text); font-weight: 650; }
.filter { width: min(176px, 100%); }
.access-note { color: var(--medai-muted); font-size: 12px; }
.file-split { display: grid; grid-template-columns: minmax(235px, 37%) minmax(0, 1fr); min-height: 0; flex: 1; height: min(575px, 62vh); }
.file-dragging { outline: 2px dashed var(--medai-primary); outline-offset: -3px; }
.file-list { overflow: auto; border-right: 1px solid var(--medai-border); min-height: 0; }
.file-list table { width: 100%; border-collapse: collapse; table-layout: fixed; }
.file-list th, .file-list td { padding: 7px 8px; border-bottom: 1px solid var(--medai-border); text-align: left; font-size: 12px; }
.file-list th { position: sticky; z-index: 1; top: 0; background: var(--el-fill-color-lighter); color: var(--medai-muted); font-weight: 650; }
.file-list td:nth-child(2), .file-list th:nth-child(2) { width: 67px; white-space: nowrap; }
.file-list td:nth-child(3), .file-list th:nth-child(3) { width: 43px; text-align: center; }
.file-list :is(tr:hover, .selected) td { background: var(--medai-secondary); }
.file-name, .row-actions { display: flex; align-items: center; gap: 7px; border: 0; background: none; color: var(--medai-text); cursor: pointer; padding: 0; text-align: left; }
.file-name { width: 100%; }
.file-name span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.restricted { flex: none; padding: 2px 4px; border-radius: 4px; color: var(--medai-warning); background: var(--medai-warning-bg); }
.file-name :deep(.el-icon) { flex: none; color: var(--medai-muted); font-size: 16px; }
.file-name :deep(.folder) { color: var(--medai-primary); }
.row-actions { color: var(--medai-muted); padding: 3px; }
.file-empty { display: grid; gap: 7px; padding: 28px 16px; text-align: center; color: var(--medai-muted); }
.directory-error { display: grid; gap: 4px; padding: 10px 12px; border-bottom: 1px solid var(--medai-border); background: var(--medai-danger-bg); color: var(--medai-danger); overflow-wrap: anywhere; }
@media (max-width: 720px) {
  .file-split { grid-template-columns: minmax(0, 1fr); grid-template-rows: minmax(130px, 34%) minmax(250px, 1fr); height: min(670px, 80vh); }
  .file-list { border-right: 0; border-bottom: 1px solid var(--medai-border); }
}
</style>
