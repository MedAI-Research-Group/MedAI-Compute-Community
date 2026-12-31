<template>
  <el-radio-group v-model="visibility" class="dataset-categories" aria-label="数据集类别">
    <el-radio-button v-for="category in datasetCategories" :key="category.value" :value="category.value">
      {{ category.label }}
    </el-radio-button>
  </el-radio-group>
  <p v-if="libraryError[visibility]" role="alert">
    无法读取数据集版本
    <el-button size="small" @click="loadVersions(visibility)">重试</el-button>
  </p>
  <p v-else-if="!libraries[visibility]" role="status">正在读取数据集版本…</p>
  <div v-else-if="libraries[visibility].length" class="versions">
    <label v-for="version in libraries[visibility]" :key="version.reference">
      <input type="checkbox" :checked="model.includes(version.reference)"
        :aria-label="'挂载 ' + version.name + ' v' + version.number"
        @change="select(version.reference, $event.target.checked)">
      {{ version.name }} · v{{ version.number }}
    </label>
  </div>
  <p class="status">目录挂载 · 版本未知</p>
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
      <template v-if="versions.has(path)">
        {{ versions.get(path).name }} · v{{ versions.get(path).number }}
        <code>{{ versions.get(path).target }}</code> · 只读
      </template>
      <template v-else-if="legacy.has(path)">
        <code>{{ datasetMountPath(path) }}</code> · 版本未知 · 只读
      </template>
      <span v-else-if="libraries[datasetCategory(path)] || !datasetCategory(path)" role="alert">预选数据集版本不可用，请移除后重新选择。</span>
      <span v-else>预选数据集版本尚未核验</span>
      <el-button link @click="select(path, false)">移除</el-button>
    </li>
  </ul>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getDatasetFolders } from '@/api/fileManager'
import { getDatasetLibrary } from '@/api/instance/datasetLibrary'
import { datasetCategories, datasetCategory, datasetMountPath } from '@/utils/datasetMount'

const model = defineModel({ type: Array, required: true })
const visibility = ref(datasetCategory(model.value[0] || '') || 'public')
const libraries = ref({})
const libraryError = ref({})
const legacy = ref(new Set())
const versions = computed(() => new Map(Object.values(libraries.value).flat().map(v => [v.reference, v])))
const valid = computed(() => model.value.every(path => versions.value.has(path) || legacy.value.has(path)))
defineExpose({ valid })

async function loadVersions(category) {
  if (libraries.value[category]) return
  libraryError.value[category] = false
  try {
    const result = await getDatasetLibrary(category)
    if (result.code !== 0) throw new Error(result.msg)
    libraries.value[category] = (result.data.datasets || []).filter(dataset => !dataset.otherOwner).flatMap(dataset =>
      (dataset.versions || []).map(version => ({ ...version, name: dataset.name })))
  } catch {
    libraryError.value[category] = true
  }
}
watch(visibility, loadVersions, { immediate: true })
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

const inherited = path => model.value.some(selected => legacy.value.has(selected) && path.startsWith(selected + '/'))

function referenceFor(path) {
  return visibility.value + ':' + path
}

function selected(path) {
  const reference = referenceFor(path)
  return model.value.includes(reference) || inherited(reference)
}

function select(path, checked) {
  const folder = !versions.value.has(path)
  const references = model.value.filter(item => item !== path && !(checked && folder && legacy.value.has(item) && item.startsWith(path + '/')))
  if (checked && (!folder || !inherited(path))) {
    if (folder) legacy.value.add(path)
    references.push(path)
  }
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
.versions { max-height: 210px; overflow-y: auto; margin-bottom: 12px; }
.versions label { display: flex; align-items: center; gap: 8px; min-height: 36px; cursor: pointer; overflow-wrap: anywhere; }
.versions input { flex: none; accent-color: var(--el-color-primary); }
.dataset-path { display: flex; gap: 8px; }
.dataset-search { margin-top: 8px; }
.dataset-folders { max-height: 210px; overflow-y: auto; list-style: none; margin: 4px 0; padding: 0; }
.dataset-folders li { display: flex; align-items: center; gap: 8px; min-height: 30px; }
.dataset-folders li :deep(.el-button) { white-space: normal; text-align: left; overflow-wrap: anywhere; }
.status, small { color: var(--el-text-color-secondary); }
.status { margin: 6px 0; }
.mount-preview { font-size: 13px; margin: 8px 0 0; padding-inline-start: 20px; overflow-wrap: anywhere; }
</style>
