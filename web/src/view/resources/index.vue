<template>
  <section aria-label="资源库" class="resources">
    <div class="bar">
      <h1 class="medai-page-title">资源库</h1>
      <div v-if="canUpload" class="tools">
        <router-link :to="{ name: 'transfers' }"><el-icon><Sort /></el-icon>传输中心</router-link>
        <button class="primary" @click="openUpload()"><el-icon><Upload /></el-icon>上传{{ category?.label || '资源' }}</button>
      </div>
    </div>
    <div class="bar">
      <div class="medai-segments" role="group" aria-label="资源类型">
        <button v-for="option in types" :key="option.id" type="button" :aria-pressed="kind === option.id"
          @click="kind = option.id">{{ option.label }}</button>
      </div>
      <div class="filters">
        <el-input v-model.trim="search" :prefix-icon="Search" clearable :placeholder="user.isAdmin && kind !== 'models' ? '搜索名称或归属账号' : '搜索' + (category?.label || '资源') + '名称'" aria-label="搜索资源" />
        <el-button class="refresh" :icon="RefreshRight" :loading="loading" aria-label="刷新资源" title="刷新资源" @click="load" />
      </div>
    </div>
    <div class="bar scopes">
      <div class="scope-list" role="group" aria-label="可见范围">
        <button v-for="option in scopes" :key="option.id" :aria-pressed="visibility === option.id" @click="visibility = option.id">
          <el-icon v-if="option.id"><Lock v-if="option.id === 'private'" /><Globe v-else /></el-icon>
          {{ option.label }}<span aria-hidden="true">{{ counts[option.id] }}</span>
        </button>
      </div>
      <select v-model="order" aria-label="排序">
        <option value="recent">最近更新</option><option value="size">容量优先</option><option value="name">名称排序</option>
      </select>
    </div>
    <ResourceUpload v-if="upload && canUpload" :initial="upload" :types="types.filter(t => t.id)" @close="upload = null" />
    <div v-if="moveError" class="notice medai-card" role="alert">{{ moveError }}<el-button @click="load">重试</el-button></div>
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
            <span><span class="badge" :class="card.visibility"><el-icon><Globe v-if="card.visibility === 'public'" /><Lock v-else /></el-icon>{{ card.visibility === 'public' ? '公开' : '私有' }}</span> {{ card.label }} · {{ card.version }}</span>
          </div>
          <span class="size">{{ displayBytes(card.size) }}</span>
        </header>
        <p v-if="card.ownerLabel">归属账号 {{ card.ownerLabel }}{{ card.otherOwner ? ' · 仅可查看基本信息' : '（我）' }}</p>
        <p>{{ card.description || '暂无简介' }}</p>
        <p v-if="card.moveError" class="move-error" role="alert">转私有失败 · {{ card.moveError }}</p>
        <p v-else-if="card.moving" role="status">正在转为私有，完成后将自动刷新。</p>
        <footer>
          <span>{{ card.files.toLocaleString('en-US') }} 个文件 · {{ card.otherOwner ? card.versions.length + ' 个版本' : card.mounts + ' 挂载' }}</span>
          <div class="tools">
            <ResourceActions :card="card" @changed="load" />
            <button v-if="canUpload && !card.moving && !card.otherOwner" class="append" @click="openUpload(card)"><el-icon aria-hidden="true"><Plus /></el-icon>追加文件</button>
            <router-link class="mount" :to="canCreate && card.mount && !card.moving ? card.mount : card.details">
              {{ canCreate && card.mount && !card.moving ? '挂载创建' : '查看详情' }} <span aria-hidden="true">→</span>
            </router-link>
          </div>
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
import { Box, Coin, Lock, Plus, RefreshRight, Search, Sort, Upload, View as Globe } from '@element-plus/icons-vue'
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { getDatasetLibrary } from '@/api/instance/datasetLibrary'
import { listModels } from '@/api/modelLibrary'
import { getResourceMoves } from '@/api/resources'
import { useUserStore } from '@/pinia/modules/user'
import { flattenMenu } from '@/router/menu'
import { displayBytes } from '@/utils/hostFormat'
import { resourceCards, withMoveStatus } from './cards'
import ResourceActions from './ResourceActions.vue'
import ResourceUpload from './ResourceUpload.vue'

const user = useUserStore()
const allowed = computed(() => new Set(flattenMenu(user.menu).map(item => item.name)))
const canCreate = computed(() => user.canCreateInstances && allowed.value.has('instance'))
const canUpload = computed(() => allowed.value.has('transfers') && (user.isSelfServiceMember || user.isAdmin))
const upload = shallowRef(null)
function openUpload(card) {
  upload.value = { card, kind: card?.kind || kind.value, visibility: card?.visibility || visibility.value || 'private', admin: user.isAdmin }
}
const catalog = shallowRef([])
const moves = shallowRef([])
const moveError = ref('')
const cards = computed(() => withMoveStatus(catalog.value, moves.value))
const kind = ref('')
const visibility = ref('')
const search = ref('')
const types = computed(() => [
  { id: '', label: '全部' }, { id: 'datasets', label: '数据集' }, { id: 'models', label: '模型' }
].filter(option => !option.id || allowed.value.has(option.id)))
const category = computed(() => types.value.find(option => option.id && option.id === kind.value))
const order = ref('recent')
const scopes = [{ id: '', label: '全部' }, { id: 'public', label: '公开' }, { id: 'private', label: '私有' }]
const matches = computed(() => cards.value.filter(card =>
  (!kind.value || card.kind === kind.value) &&
  [card.name, card.ownerLabel].some(value => value?.toLowerCase().includes(search.value.toLowerCase()))))
const counts = computed(() => Object.fromEntries(scopes.map(({ id }) =>
  [id, matches.value.filter(card => !id || card.visibility === id).length])))
const filtered = computed(() => matches.value.filter(card => !visibility.value || card.visibility === visibility.value)
  .sort((a, b) => order.value === 'name' ? a.name.localeCompare(b.name, 'zh-CN')
    : order.value === 'size' ? b.size - a.size : b.readyAt - a.readyAt))
const errors = ref([])
const loading = ref(false)
const controller = new AbortController()
const { signal } = controller
let timer
let moveRequest = 0
let reload = false

async function checkMoves(poll = false) {
  if (!user.isAdmin || signal.aborted) return
  const current = ++moveRequest
  clearTimeout(timer)
  try {
    const result = await getResourceMoves(signal)
    if (current !== moveRequest || signal.aborted) return
    if (result.code !== 0 || !Array.isArray(result.data)) {
      moveError.value = '无法读取转私有任务状态'
      return
    }
    moveError.value = ''
    const previous = moves.value
    moves.value = result.data
    if (poll && previous.some(job => job.status !== 'failed' &&
      !moves.value.some(next => next.id === job.id && next.status === job.status))) {
      return load()
    }
    if (moves.value.some(job => job.status !== 'failed')) timer = setTimeout(() => checkMoves(true), 5000)
  } catch {
    if (!signal.aborted && current === moveRequest) moveError.value = '无法读取转私有任务状态'
  }
}

async function load() {
  if (loading.value) {
    reload = true
    return
  }
  loading.value = true
  await checkMoves()
  if (signal.aborted) return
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
  catalog.value = results.flatMap((result, index) => {
    const source = sources[index]
    if (result.status !== 'fulfilled' || result.value?.code !== 0) {
      errors.value.push(source.name)
      return []
    }
    return resourceCards(source.kind, result.value.data, source.visibility)
  })
  loading.value = false
  if (reload) {
    reload = false
    return load()
  }
}

onMounted(load)
onBeforeUnmount(() => {
  clearTimeout(timer)
  controller.abort()
})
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
header, footer, .notice { display: flex; align-items: center; gap: 11px; }
.notice { padding: 18px; }
.bar, .filters, .mount, .tools, .scope-list, .tools a, .tools button, .scope-list button, .badge {
  display: flex; align-items: center; gap: 7px;
}
.bar { justify-content: space-between; flex-wrap: wrap; }
.tools { gap: 12px; font-size: 13px; }
.tools a:not(.mount) { color: var(--medai-muted); }
.tools button, .scope-list button, select { padding: 0; cursor: pointer; background: transparent; border: 0; color: inherit; }
.tools .primary { background: #2365d9; color: white; border-radius: 8px; padding: 8px 14px; }
.tools .append { color: var(--medai-primary); font-weight: 550; padding: 8px 12px; border-radius: 8px; border: 1px solid color-mix(in srgb, currentColor 35%, transparent); background: color-mix(in srgb, currentColor 6%, transparent); }
.tools .append:hover { border-color: currentColor; background: color-mix(in srgb, currentColor 11%, transparent); }
.scope-list button:hover { color: var(--medai-primary); }
.scopes { border-bottom: 1px solid var(--medai-border); margin-top: -8px; font-size: 13px; }
.scope-list { gap: 20px; }
.scope-list button { padding: 9px 0; border-bottom: 2px solid transparent; }
.scope-list button[aria-pressed=true] { color: var(--medai-primary); border-color: currentColor; font-weight: 600; }
.scope-list span, .badge { background: var(--medai-secondary); padding: 1px 6px; border-radius: 5px; font-size: 11px; }
.scope-list button[aria-pressed=true] span { background: color-mix(in srgb, var(--medai-primary) 11%, transparent); }
.badge { display: inline-flex; gap: 3px; margin-right: 3px; }
.badge.public { color: #14765e; background: #e4f7f0; }
select { background: var(--medai-surface); }
.filters { min-width: 0; }
.filters .el-input { width: 170px; max-width: 100%; min-width: 0; }
.filters .refresh { flex: none; width: 32px; padding: 0; }
.mount { border-radius: 8px; padding: 8px 14px; font-size: 13px; }
footer { margin-top: auto; padding-top: 12px; border-top: 1px solid var(--medai-border); }
.identity { min-width: 0; flex: 1; }
.identity > span, h2 a { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
h2 { margin: 0; font-size: 17px; line-height: 1.5; }
a { color: var(--medai-text); }
.size { color: var(--medai-muted); font: 13px ui-monospace, Consolas, monospace; white-space: nowrap; }
p { margin: 0; font-size: 14px; line-height: 1.6; overflow-wrap: anywhere; }
.resource p { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.resource .move-error { color: var(--medai-danger); }
footer { justify-content: space-between; margin-top: auto; flex-wrap: wrap; }
footer .tools { margin-left: auto; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
footer a { border: 1px solid var(--medai-input); font-weight: 550; }
footer a:hover { background: var(--medai-secondary); }
a:hover { color: var(--medai-primary); }
@media (max-width: 835px) {
  .resource-grid { grid-template-columns: minmax(0, 1fr); gap: 12px; }
}
@media (max-width: 700px) {
  .filters { width: 100%; }
  .tools { gap: 8px; font-size: 12px; }
  .scope-list { gap: 12px; }
  .scope-list button { gap: 4px; }
  .tools .primary { padding: 7px 10px; }
  .scope-list .el-icon { display: none; }
  .filters .el-input { flex: 1; }
  .resource { gap: 11px; }
  .size { font-size: 12px; }
  footer a { padding: 7px 12px; }
}
</style>
