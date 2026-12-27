<template>
  <el-radio-group v-model="visibility" class="dataset-categories" aria-label="数据集类别">
    <el-radio-button v-for="category in datasetCategories" :key="category.value" :value="category.value">
      {{ category.label }}
    </el-radio-button>
  </el-radio-group>
  <div class="dataset-path">
    <el-button :disabled="!directory || loading" @click="open(parent)">上一级</el-button>
    <el-input
      v-model="address"
      placeholder="数据集库"
      aria-label="库内相对路径"
      @keyup.enter="open(address)"
    >
      <template #append><el-button :disabled="loading" @click="open(address)">打开</el-button></template>
    </el-input>
  </div>
  <el-checkbox
    v-if="directory && !loading && !error"
    :model-value="selected(directory)"
    :disabled="inherited(referenceFor(directory))"
    @change="select(referenceFor(directory), $event)"
  >挂载当前目录</el-checkbox>
  <el-input
    v-model="search"
    class="dataset-search"
    placeholder="搜索当前目录，按回车查询"
    aria-label="搜索当前数据集目录"
    clearable
    @keyup.enter="load(directory)"
    @clear="load(directory)"
  />
  <ul class="dataset-folders" aria-label="数据集目录">
    <li v-for="folder in folders" :key="folder.path">
      <el-checkbox
        :model-value="selected(folder.path)"
        :disabled="inherited(referenceFor(folder.path)) || loading"
        :aria-label="'挂载 ' + folder.name"
        @change="select(referenceFor(folder.path), $event)"
      />
      <el-button link type="primary" @click="open(folder.path)">{{ folder.name }}</el-button>
      <small v-if="inherited(referenceFor(folder.path))">已随父目录挂载</small>
    </li>
  </ul>
  <p v-if="loading" class="status" role="status">正在读取数据集目录…</p>
  <p v-else-if="error" class="status" role="alert">
    {{ error }}
    <el-button size="small" @click="retry()">重试</el-button>
  </p>
  <p v-else-if="!folders.length && nextOffset === null" class="status">当前目录没有匹配的子目录</p>
  <el-button v-if="nextOffset !== null && !error" size="small" :loading="loading" @click="load(directory, nextOffset, appliedSearch)">
    加载更多
  </el-button>
  <ul v-if="model.length" class="mount-preview" aria-label="容器挂载路径">
    <li v-for="path in model" :key="path">
      <code>{{ datasetMountPath(path) }}</code> · 只读
      <el-button link @click="select(path, false)">移除</el-button>
    </li>
  </ul>
</template>

<script setup>
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getDatasetFolders } from '@/api/fileManager'
import { datasetCategories, datasetMountPath } from '@/utils/datasetMount'

const model = defineModel({ type: Array, required: true })
const visibility = ref('public')
const directory = ref('')
const parent = ref('')
const address = ref('')
const search = ref('')
const appliedSearch = ref('')
const folders = ref([])
const nextOffset = ref(null)
const loading = ref(true)
const error = ref('')
let request
let retry = () => load(directory.value)

const inherited = (path) => model.value.some((selected) => path.startsWith(selected + '/'))

function referenceFor(path) {
  return visibility.value + ':' + path
}

function selected(path) {
  const reference = referenceFor(path)
  return model.value.includes(reference) || inherited(reference)
}

function select(path, checked) {
  const references = model.value.filter((item) => item !== path && !(checked && item.startsWith(path + '/')))
  if (checked && !inherited(path)) references.push(path)
  model.value = references.sort()
}

function open(path) {
  search.value = ''
  return load(path.trim())
}

async function load(path, offset = 0, query = search.value.trim()) {
  request?.abort()
  const controller = new AbortController()
  request = controller
  retry = () => load(path, offset, query)
  loading.value = true
  error.value = ''
  try {
    const result = await getDatasetFolders(visibility.value, path, query, offset, controller.signal)
    if (controller.signal.aborted) return
    if (result.code !== 0) {
      error.value = result.msg || '无法读取数据集目录'
      return
    }
    const page = result.data
    directory.value = address.value = page.path
    parent.value = page.parent
    appliedSearch.value = query
    folders.value = (offset ? [...folders.value, ...page.folders] : page.folders)
      .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
    nextOffset.value = page.nextOffset
  } catch {
    if (!controller.signal.aborted) error.value = '无法读取数据集目录'
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

watch(visibility, () => {
  directory.value = parent.value = address.value = ''
  folders.value = []
  nextOffset.value = null
  open('')
})
onMounted(() => load(''))
onBeforeUnmount(() => request?.abort())
</script>

<style scoped>
.dataset-categories { margin-bottom: 8px; }
.dataset-path { display: flex; gap: 8px; }
.dataset-search { margin-top: 8px; }
.dataset-folders { max-height: 210px; overflow-y: auto; list-style: none; margin: 4px 0; padding: 0; }
.dataset-folders li { display: flex; align-items: center; gap: 8px; min-height: 30px; }
.dataset-folders li :deep(.el-button) { white-space: normal; text-align: left; overflow-wrap: anywhere; }
.status, small { color: var(--el-text-color-secondary); }
.status { margin: 6px 0; }
.mount-preview { font-size: 13px; margin: 8px 0 0; padding-inline-start: 20px; overflow-wrap: anywhere; }
</style>
