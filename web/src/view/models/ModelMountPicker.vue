<template>
  <div class="picker">
    <el-input v-model="search" clearable placeholder="搜索我的模型和公开模型" aria-label="搜索挂载模型" />
    <p v-if="loading" role="status">正在读取模型…</p>
    <p v-else-if="error" role="alert">{{ error }} <el-button size="small" @click="load">重试</el-button></p>
    <p v-else-if="!matches.length">没有匹配的就绪模型</p>
    <div v-else class="choices">
      <div v-for="item in matches" :key="item.id" class="choice">
        <el-checkbox :model-value="selected.includes(current(item))" @change="toggle(current(item), $event)">
          {{ item.name }} · {{ item.visibility === 'public' ? '公开' : '私有' }}
        </el-checkbox>
        <el-select :aria-label="item.name + ' 挂载版本'" :model-value="current(item)" @change="switchVersion(item, $event)">
          <el-option v-for="v in item.versions" :key="v.id" :value="v.id" :label="v.version + ' · ' + displayBytes(v.size)" />
        </el-select>
      </div>
    </div>
    <p>模型只读挂载，训练结果请写入工作目录 /data。</p>
    <div v-for="id in selected" :key="id" class="preview">
      <template v-if="versions.has(id)">
        <b>{{ versions.get(id).name }} · {{ versions.get(id).version }}</b>
        <code>{{ versions.get(id).mountPath }}</code> · 只读
      </template>
      <span v-else-if="!loading" role="alert">模型版本 #{{ id }} 无法核验，请移除或重新选择。</span>
      <el-button link type="primary" @click="toggle(id, false)">移除</el-button>
    </div>
  </div>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue'
import { listModels } from '@/api/modelLibrary'
import { displayBytes } from '@/utils/hostFormat'

const selected = defineModel({ type: Array, required: true })
const models = ref([])
const search = ref('')
const loading = ref(true)
const error = ref('')
const choices = ref({})
const matches = computed(() => models.value.filter(m => m.name.toLowerCase().includes(search.value.trim().toLowerCase())))
const versions = computed(() => new Map(models.value.flatMap(m =>
  m.versions.map(v => [v.id, { name: m.name, version: v.version, mountPath: v.mountPath }]))))
const valid = computed(() => selected.value.every(id => versions.value.has(id)))
defineExpose({ valid })

function current(item) {
  return choices.value[item.id] ?? item.versions.find(v => selected.value.includes(v.id))?.id ?? item.versions[0].id
}

function toggle(id, checked) {
  selected.value = checked ? [...selected.value, id] : selected.value.filter(value => value !== id)
}

function switchVersion(item, id) {
  const previous = current(item)
  choices.value[item.id] = id
  if (selected.value.includes(previous)) {
    selected.value = [...new Set(selected.value.map(value => value === previous ? id : value))]
  }
}

async function load() {
  error.value = ''
  loading.value = true
  try {
    const res = await listModels()
    if (res.code === 0) models.value = res.data?.filter(m => m.versions?.length) || []
    else error.value = res.msg || '无法读取模型'
  } finally {
    loading.value = false
  }
}
onMounted(load)
</script>

<style scoped>
.picker { min-width: 0; overflow-wrap: anywhere; }
.choices { max-height: 225px; overflow-y: auto; }
.choice { display: grid; grid-template-columns: minmax(0, 1fr) minmax(120px, 40%); align-items: center; gap: 8px; margin: 8px 0; }
.choice :deep(.el-checkbox) { height: auto; min-height: 32px; white-space: normal; margin: 0; }
.preview { padding: 8px 0; border-top: 1px solid var(--el-border-color-lighter); }
.preview b { display: block; }
p { color: var(--el-text-color-secondary); margin: 8px 0; }
@media (max-width: 560px) { .choice { grid-template-columns: 1fr; gap: 0; } }
</style>
