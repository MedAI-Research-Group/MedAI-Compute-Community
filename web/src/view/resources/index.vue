<template>
  <section aria-label="资源库" class="resources">
    <div class="bar">
      <h1 class="medai-page-title">资源库</h1>
      <div v-if="canUpload || user.isAdmin" class="tools top-actions">
        <router-link v-if="canUpload" :to="{ name: 'transfers' }"><el-icon><Sort /></el-icon>传输中心</router-link>
        <button v-if="user.isAdmin" type="button" @click="duplicates = true"><el-icon><Files /></el-icon>重复数据检测</button>
        <ResourceApprovals v-if="user.isAdmin" ref="inbox" v-model:items="approvals" @changed="afterApproval" />
        <button v-if="canUpload" class="primary" @click="openUpload()"><el-icon><Upload /></el-icon>上传{{ category?.label || '资源' }}</button>
      </div>
    </div>
    <div class="bar scopes">
      <div class="medai-segments" role="group" aria-label="资源类型">
        <button v-for="option in types" :key="option.id" type="button" :aria-pressed="kind === option.id"
          @click="kind = option.id">{{ option.label }}</button>
      </div>
      <div class="scope-list" role="group" aria-label="可见范围">
        <button v-for="option in scopes" :key="option.id" :aria-pressed="visibility === option.id" @click="visibility = option.id">
          <el-icon v-if="option.id"><Lock v-if="option.id === 'private'" /><Globe v-else /></el-icon>
          {{ option.label }}<span aria-hidden="true">{{ counts[option.id] }}</span>
        </button>
      </div>
      <div class="filters">
        <el-input v-model.trim="search" :prefix-icon="Search" clearable :placeholder="user.isAdmin && kind !== 'models' ? '搜索名称或归属账号' : '搜索' + (category?.label || '资源') + '名称'" aria-label="搜索资源" />
        <select v-model="order" aria-label="排序">
          <option value="recent">最近更新</option><option value="size">容量优先</option><option value="name">名称排序</option>
        </select>
        <el-button class="refresh" :icon="RefreshRight" :loading="loading" aria-label="刷新资源" title="刷新资源" @click="refresh" />
      </div>
    </div>
    <div v-if="ssd && kind !== 'models'" class="ssd-meter">
      <el-icon><Coin /></el-icon> 全组高速存储
      <progress :max="ssd.total" :value="ssd.total - ssd.available" aria-label="SSD 已用及预留容量" />
      <span>SSD 可用 {{ displayBytes(ssd.available) }} / 1 TiB</span>
    </div>
    <ResourceUpload v-if="upload && canUpload" :initial="upload" :types="types.filter(t => t.id)" @close="upload = null" />
    <DuplicateCheck v-if="duplicates && user.isAdmin" @close="duplicates = false" @changed="load" />
    <StorageMove v-if="selected && user.isAdmin" :card="selected" :ssd="ssd" @close="selection = ''" @changed="load" />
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
        <div v-if="card.kind === 'datasets'" class="drive-line">
          <span class="drive" :class="{ fast: card.storage === 'ssd' }"><el-icon><Coin /></el-icon>{{ card.storage === 'ssd' ? 'SSD 固态' : 'HDD 机械' }}</span>
          <span v-if="card.relocating" role="status">{{ moveStatus(card) }}</span>
          <span v-else-if="card.versions.some(v => v.storageError)" class="move-error">上次移动未完成</span>
          <button v-if="user.isAdmin" type="button" class="move-drive" @click="selection = card.key">{{ card.relocating ? '查看进度' : '移动存储' }} <span aria-hidden="true">⇄</span></button>
        </div>
        <div v-if="card.ownerLabel" class="owner">归属账号 {{ card.ownerLabel }}{{ card.otherOwner ? '' : '（我）' }}
          <span v-if="card.otherOwner && !card.approval" title="仅可查看基本信息">仅查看</span>
        </div>
        <p>{{ card.description || '暂无简介' }}</p>
        <p v-if="card.moveError" class="move-error" role="alert">转私有失败 · {{ card.moveError }}</p>
        <p v-else-if="card.moving" role="status">正在转为私有，完成后将自动刷新。</p>
        <footer>
          <span>{{ card.files.toLocaleString('en-US') }} 个文件 · {{ card.otherOwner ? card.versions.length + ' 个版本' : card.mounts + ' 挂载' }}</span>
          <div class="tools">
            <ResourceActions v-if="!card.otherOwner && !card.relocating" :card="card" @changed="load" />
            <button v-if="card.approval" class="primary" @click="inbox.inspect(card.approval)">
              {{ card.approval.status === 'failed' ? '处理发布失败' : '审批公开' }} {{ card.approval.version }}
            </button>
            <button v-if="canUpload && !card.moving && !card.otherOwner && !card.relocating" class="append" @click="openUpload(card)"><el-icon aria-hidden="true"><Plus /></el-icon>追加文件</button>
            <router-link class="mount" :to="canCreate && card.mount && !card.moving && !card.relocating ? card.mount : card.details">
              {{ canCreate && card.mount && !card.moving && !card.relocating ? '挂载创建' : '查看详情' }} <span aria-hidden="true">→</span>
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
import { Box, Coin, Files, Lock, Plus, RefreshRight, Search, Sort, Upload, View as Globe } from '@element-plus/icons-vue'
import { computed, inject, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { taskContext } from '../workbench/useTasks'
import { getDatasetLibrary } from '@/api/instance/datasetLibrary'
import { listModels } from '@/api/modelLibrary'
import { getResourceMoves } from '@/api/resources'
import { useUserStore } from '@/pinia/modules/user'
import { flattenMenu } from '@/router/menu'
import { displayBytes } from '@/utils/hostFormat'
import { resourceCards, withApprovals, withMoveStatus } from './cards'
import ResourceActions from './ResourceActions.vue'
import ResourceApprovals from './ResourceApprovals.vue'
import ResourceUpload from './ResourceUpload.vue'
import StorageMove from './StorageMove.vue'
import DuplicateCheck from './DuplicateCheck.vue'

const user = useUserStore()
const tasks = inject(taskContext, null)
function afterApproval() {
  tasks?.refresh()
  load()
}
defineExpose({ refresh })
const allowed = computed(() => new Set(flattenMenu(user.menu).map(item => item.name)))
const canCreate = computed(() => user.canCreateInstances && allowed.value.has('instance'))
const canUpload = computed(() => allowed.value.has('transfers') && (user.isSelfServiceMember || user.isAdmin))
const upload = shallowRef(null)
const ssd = shallowRef(null)
const selection = ref('')
const duplicates = ref(false)
const selected = computed(() => cards.value.find(c => c.key === selection.value))
let storageTimer
function moveStatus(card) {
  const v = card.versions.find(v => v.storageMove)
  return v.label + ' · ' + ({ queued: '等待移动', copying: '复制校验中 ' + displayBytes(v.copied), cleanup: '清理原盘中', discard: '回收暂存中' }[v.storageMove] || '移动中')
}
function openUpload(card) {
  upload.value = { card, ssd: ssd.value, kind: card?.kind || kind.value, visibility: card?.visibility || visibility.value || 'private', admin: user.isAdmin }
}
const catalog = shallowRef([])
const moves = shallowRef([])
const moveError = ref('')
const inbox = ref()
const approvals = shallowRef([])
const cards = computed(() => withApprovals(withMoveStatus(catalog.value, moves.value), approvals.value))
function refresh() {
  inbox.value?.refresh()
  load()
}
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
  ssd.value = null
  catalog.value = results.flatMap((result, index) => {
    const source = sources[index]
    if (result.status !== 'fulfilled' || result.value?.code !== 0) {
      errors.value.push(source.name)
      return []
    }
    if (source.kind === 'datasets' && result.value.data?.ssd) ssd.value = result.value.data.ssd
    return resourceCards(source.kind, result.value.data, source.visibility)
  })
  clearTimeout(storageTimer)
  if (catalog.value.some(c => c.relocating)) storageTimer = setTimeout(load, 5000)
  loading.value = false
  if (reload) {
    reload = false
    return load()
  }
}

onMounted(load)
onBeforeUnmount(() => {
  clearTimeout(storageTimer)
  clearTimeout(timer)
  controller.abort()
})
</script>

<style scoped>
.ssd-meter, .drive-line, .drive { display:flex; align-items:center; gap:7px; flex-wrap:wrap; font-size:13px; }
.ssd-meter { gap:10px; }
.ssd-meter progress { accent-color:var(--medai-primary); height:7px; width:130px; }
.drive { background:var(--medai-secondary); border-radius:5px; padding:3px 7px; gap:4px; }
.drive.fast { background:var(--medai-success-bg); color:var(--medai-success); }
.drive-line .move-drive { color:var(--medai-primary); background:transparent; border:none; cursor:pointer; margin-left:auto; padding:4px 0; font-size:13px; }
.resources { display: grid; grid-template-columns: minmax(0, 1fr); gap: 18px; color: var(--medai-muted); }
.resource-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 18px; }
.resource {
  display: flex;
  flex-direction: column;
  gap: 11px;
  padding: clamp(16px, 2vw, 21px);
  font-size: 13px;
}
header, footer, .notice { display: flex; align-items: center; gap: 11px; }
.notice { padding: 18px; }
.bar, .filters, .mount, .tools, .scope-list, .tools a, .tools button, .scope-list button, .badge {
  display: flex; align-items: center; gap: 7px;
}
.bar { justify-content: space-between; flex-wrap: wrap; }
.tools { gap: 12px; font-size: 13px; }
.top-actions { flex-wrap: wrap; }
.tools a:not(.mount) { color: var(--medai-muted); }
.tools button:not(.inbox), .scope-list button, select { padding: 0; cursor: pointer; background: transparent; border: 0; color: inherit; }
.tools button.primary { background: var(--medai-action); color: var(--medai-action-text); border-radius: 8px; padding: 8px 14px; }
.tools button.append { color: var(--medai-primary); font-weight: 550; padding: 8px 12px; border-radius: 8px; border: 1px solid color-mix(in srgb, currentColor 35%, transparent); background: color-mix(in srgb, currentColor 6%, transparent); }
.tools .append:hover { border-color: currentColor; background: color-mix(in srgb, currentColor 11%, transparent); }
.scope-list button:hover { color: var(--medai-primary); }
.scopes { justify-content: flex-start; gap: 10px 24px; font-size: 13px; }
.scope-list { gap: 16px; }
.scope-list button { padding: 9px 0; border-bottom: 2px solid transparent; }
.scope-list button[aria-pressed=true] { color: var(--medai-primary); border-color: currentColor; font-weight: 600; }
.scope-list span, .badge { background: var(--medai-secondary); padding: 1px 6px; border-radius: 5px; font-size: 11px; }
.scope-list button[aria-pressed=true] span { background: color-mix(in srgb, var(--medai-primary) 11%, transparent); }
.badge { display: inline-flex; gap: 3px; margin-right: 3px; }
.badge.public { color: #14765e; background: #e4f7f0; }
select { background: var(--medai-surface); }
.filters { min-width: 0; margin-left: auto; gap: 12px; }
.filters .el-input { width: 226px; max-width: 100%; min-width: 0; }
.filters .refresh { flex: none; width: 32px; padding: 0; }
.mount { border-radius: 8px; padding: 8px 14px; font-size: 13px; }
footer { margin-top: auto; padding-top: 12px; border-top: 1px solid var(--medai-border); }
.identity { min-width: 0; flex: 1; }
.owner { display: flex; align-items: center; gap: 8px; font-size: 13px; overflow-wrap: anywhere; }
.owner span { border-radius: 5px; background: var(--medai-secondary); padding: 2px 6px; white-space: nowrap; font-size: 12px; }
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
@media (max-width: 1100px) {
  .filters { width: 100%; }
  .filters .el-input { flex: 1; }
}
@media (max-width: 835px) {
  .resource-grid { grid-template-columns: minmax(0, 1fr); gap: 12px; }
}
@media (max-width: 700px) {
  .filters { gap: 8px; }
  .tools { gap: 8px; font-size: 12px; }
  .scope-list { gap: 12px; }
  .scope-list button { gap: 4px; }
  .top-actions { flex-wrap: wrap; }
  .tools button.primary { padding: 7px 10px; }
  .scope-list .el-icon { display: none; }
  .resource { gap: 11px; }
  .size { font-size: 12px; }
  footer a { padding: 7px 12px; }
}
</style>
