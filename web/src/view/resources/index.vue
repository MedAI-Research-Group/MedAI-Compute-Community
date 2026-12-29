<template>
  <section aria-label="资源库" class="resources">
    <div class="bar">
      <h1 class="medai-page-title">资源库</h1>
      <router-link v-if="allowed.has('transfers') && (user.isSelfServiceMember || user.isAdmin)"
        class="import" :to="{ name: 'transfers', query: { kind: kind === 'models' || !allowed.has('datasets') ? 'model' : 'dataset', visibility } }">
        <el-icon><Plus /></el-icon>导入资源
      </router-link>
    </div>
    <div class="bar">
      <div class="categories">
        <div class="medai-segments" role="group" aria-label="资源类型">
          <button v-for="option in types" :key="option.id" type="button" :aria-pressed="kind === option.id"
            @click="kind = option.id">{{ option.label }}</button>
        </div>
        <router-link v-if="category" class="manage"
          :to="{ name: category.id, query: { visibility: visibility || undefined } }">
          {{ user.isReadOnly ? '浏览' : '管理' }}{{ category.label }} <span aria-hidden="true">→</span>
        </router-link>
      </div>
      <div class="filters">
        <el-select v-model="visibility" aria-label="可见范围" placeholder="全部范围">
          <el-option label="全部范围" value="" />
          <el-option label="公开" value="public" />
          <el-option label="私有" value="private" />
        </el-select>
        <el-input v-model.trim="search" :prefix-icon="Search" clearable placeholder="搜索资源" aria-label="搜索资源" />
        <el-button class="refresh" :icon="RefreshRight" :loading="loading" aria-label="刷新资源" title="刷新资源" @click="load" />
      </div>
    </div>
    <div v-if="errors.length" class="notice medai-card" role="alert">
      {{ errors.join('、') }}读取失败
      <el-button :loading="loading" @click="load">重试</el-button>
    </div>
    <div v-if="filtered.length" class="resource-grid">
      <article v-for="card in filtered" :key="card.key" class="medai-card resource" :aria-label="card.name">
        <header>
          <span class="medai-tile" :class="{ violet: card.kind === 'models' }" aria-hidden="true">
            <el-icon><Coin v-if="card.kind === 'datasets'" /><Box v-else /></el-icon>
          </span>
          <div class="identity">
            <h2><router-link :to="card.details" :title="card.name">{{ card.name }}</router-link></h2>
            <span>{{ card.label }} · {{ card.visibility === 'public' ? '公开' : '私有' }} · {{ card.version }}</span>
          </div>
          <span class="size">{{ displayBytes(card.size) }}</span>
        </header>
        <p>{{ card.description || '暂无简介' }}</p>
        <footer>
          <span>{{ card.files }} 个文件 · {{ card.mounts }} 挂载</span>
          <router-link class="mount" :to="canCreate && card.mount ? card.mount : card.details">
            {{ canCreate && card.mount ? '挂载创建' : '查看详情' }} <span aria-hidden="true">→</span>
          </router-link>
        </footer>
      </article>
    </div>
    <p v-else-if="loading" class="notice medai-card" role="status">正在读取资源…</p>
    <p v-else-if="!errors.length" class="notice medai-card" role="status">
      {{ search || visibility ? '没有符合筛选条件的资源' : '暂无就绪版本' }}
    </p>
  </section>
</template>

<script setup>
import { Box, Coin, Plus, RefreshRight, Search } from '@element-plus/icons-vue'
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { getDatasetLibrary } from '@/api/instance/datasetLibrary'
import { listModels } from '@/api/modelLibrary'
import { useUserStore } from '@/pinia/modules/user'
import { flattenMenu } from '@/router/menu'
import { displayBytes } from '@/utils/hostFormat'
import { resourceCards } from './cards'

const user = useUserStore()
const allowed = computed(() => new Set(flattenMenu(user.menu).map(item => item.name)))
const canCreate = computed(() => user.canCreateInstances && allowed.value.has('instance'))
const cards = shallowRef([])
const kind = ref('')
const visibility = ref('')
const search = ref('')
const types = computed(() => [
  { id: '', label: '全部' }, { id: 'datasets', label: '数据集' }, { id: 'models', label: '模型' }
].filter(option => !option.id || allowed.value.has(option.id)))
const category = computed(() => types.value.find(option => option.id && option.id === kind.value))
const filtered = computed(() => cards.value.filter(card =>
  (!kind.value || card.kind === kind.value) &&
  (!visibility.value || card.visibility === visibility.value) &&
  card.name.toLowerCase().includes(search.value.toLowerCase())))
const errors = ref([])
const loading = ref(false)
const controller = new AbortController()
const { signal } = controller

async function load() {
  if (loading.value) return
  loading.value = true
  const sources = []
  if (allowed.value.has('datasets')) {
    for (const visibility of ['public', 'private']) {
      sources.push({
        name: visibility === 'public' ? '公开数据集' : '私有数据集',
        kind: 'datasets', visibility, request: getDatasetLibrary(visibility, signal)
      })
    }
  }
  if (allowed.value.has('models')) sources.push({ name: '模型库', kind: 'models', request: listModels(signal) })
  const results = await Promise.allSettled(sources.map(source => source.request))
  if (signal.aborted) return
  errors.value = []
  cards.value = results.flatMap((result, index) => {
    const source = sources[index]
    if (result.status !== 'fulfilled' || result.value?.code !== 0) {
      errors.value.push(source.name)
      return []
    }
    return resourceCards(source.kind, result.value.data, source.visibility)
  })
  loading.value = false
}

onMounted(load)
onBeforeUnmount(() => controller.abort())
</script>

<style scoped>
.resources { display: grid; gap: 18px; color: var(--medai-muted); }
.resource-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 18px; }
.resource {
  display: flex;
  flex-direction: column;
  gap: 13px;
  padding: clamp(18px, 2.45vw, 26px);
  font-size: 13px;
}
header, footer, .categories, .notice { display: flex; align-items: center; gap: 11px; }
.notice { padding: 18px; }
.categories { flex-wrap: wrap; }
.manage { font-size: 13px; color: var(--medai-muted); white-space: nowrap; }
.bar, .filters, .import, .mount { display: flex; align-items: center; gap: 8px; }
.bar { justify-content: space-between; flex-wrap: wrap; }
.filters { min-width: 0; }
.filters .el-select { width: 116px; flex: none; }
.filters .el-input { width: 170px; max-width: 100%; min-width: 0; }
.filters .refresh { flex: none; width: 32px; padding: 0; }
.bar .import, .mount { border-radius: 8px; padding: 8px 14px; font-size: 13px; }
.bar .import { color: var(--medai-action-text); background: var(--medai-action); }
footer { margin-top: auto; padding-top: 12px; border-top: 1px solid var(--medai-border); }
.identity { min-width: 0; flex: 1; }
.identity > span, h2 a { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
h2 { margin: 0; font-size: 17px; line-height: 1.5; }
a { color: var(--medai-text); }
.size { color: var(--medai-muted); font: 13px ui-monospace, Consolas, monospace; white-space: nowrap; }
p { margin: 0; font-size: 14px; line-height: 1.6; overflow-wrap: anywhere; }
.resource p { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
footer { justify-content: space-between; margin-top: auto; flex-wrap: wrap; }
footer a { border: 1px solid var(--medai-input); font-weight: 550; }
footer a:hover { background: var(--medai-secondary); }
a:hover { color: var(--medai-primary); }
@media (max-width: 700px) {
  .filters { width: 100%; }
  .filters .el-input { flex: 1; }
  .resource-grid { grid-template-columns: minmax(0, 1fr); gap: 12px; }
  .resource { gap: 11px; }
  .size { font-size: 12px; }
  footer a { padding: 7px 12px; }
}
</style>
