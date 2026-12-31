<template>
  <section :class="catalogDetail ? 'overlay' : 'library'">
    <template v-if="!catalogDetail">
    <header class="row">
      <div class="actions"><router-link :to="{ name: 'resources' }">返回资源库</router-link><h1>模型库</h1></div>
      <div class="actions">
        <el-button v-if="user.isAdmin" @click="reviewing = true">审核公开申请</el-button>
        <el-button v-if="user.isAdmin || user.isSelfServiceMember" @click="router.push({ name: 'transfers' })">传输中心</el-button>
        <el-button v-if="canManage" type="primary" :icon="Plus" @click="transfer('local')">
          {{ visibility === 'public' ? '上传公开模型' : '上传模型' }}
        </el-button>
      </div>
    </header>
    <el-tabs class="page-tabs" v-model="visibility" @tab-change="search = ''">
      <el-tab-pane label="公开模型" name="public" />
      <el-tab-pane label="私有模型" name="private" />
    </el-tabs>
    <div class="row summary medai-card">
      <div class="usage">
        <div class="amounts">
          <span>{{ visibility === 'public' ? '公开库' : '私有库' }}</span>
          <template v-if="quota">
            <strong>模型文件 {{ displayBytes(quota.modelUsed) }}</strong>
            <span>数据集文件 {{ displayBytes(quota.datasetUsed) }}</span>
          </template>
          <span v-else-if="!loading">配额暂不可用</span>
        </div>
        <template v-if="quota">
          <div class="amounts">
            <span>共享磁盘已用 {{ displayBytes(quota.used) }}</span>
            <span v-if="!quota.unlimited">上限 {{ quota.limit ? displayBytes(quota.limit) : '未配置' }}</span>
            <span>预留 {{ displayBytes(quota.reserved) }}</span>
            <span v-if="!quota.unlimited">剩余 {{ quota.limit ? displayBytes(Math.max(0, quota.limit - quota.used - quota.reserved)) : '—' }}</span>
          </div>
          <el-progress v-if="!quota.unlimited && quota.limit" :percentage="Math.min(100, 100 * (quota.used + quota.reserved) / quota.limit)"
            :show-text="false" :stroke-width="5" />
          <p v-if="quota.enforced === false">磁盘用量为估算值。{{ quota.reason }}</p>
          <p v-if="quota.unlimited">资源库不设固定上限，上传受磁盘可用空间限制。文件大小包含历史版本。</p>
          <p v-else>文件大小包含历史版本。模型和数据集共用配额，磁盘占用还包括目录和临时文件。</p>
        </template>
        <p>{{ visibility === 'public' ? '全体成员可只读挂载，不占用个人配额。' : '上传和导入须经管理员批准。所选版本转为公开后，私有库不再保留该版本。训练记录不会公开。' }}</p>
      </div>
      <el-button v-if="canManage" @click="transfer('workspace')">从工作目录导入</el-button>
    </div>
    <div class="tools">
      <el-input v-model="search" clearable :prefix-icon="Search" placeholder="搜索模型名称" aria-label="搜索模型名称" />
      <el-select v-model="sort" aria-label="模型排序">
        <el-option value="date" label="最近更新" />
        <el-option value="size" label="容量优先" />
        <el-option value="name" label="名称排序" />
      </el-select>
      <el-button :loading="loading" :disabled="!!applyingId" :icon="Refresh" @click="load">刷新</el-button>
    </div>
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <el-skeleton v-else-if="loading && !models.length" animated :rows="4" />
    <el-empty v-else-if="!matches.length" :description="search ? '没有匹配的模型' : '暂无就绪模型'" />
    <div v-else class="cards">
      <article class="medai-card" v-for="item in matches" :key="item.id">
        <div class="title">
          <el-icon><Box /></el-icon>
          <div>
            <h2>{{ item.name }}</h2>
            <p>{{ item.versions[0].version }} · {{ item.versions.length }} 个版本</p>
          </div>
        </div>
        <p class="description">{{ item.description || '暂无简介' }}</p>
        <div>{{ displayBytes(item.versions[0].size) }} · {{ item.versions[0].files?.length || 0 }} 个文件 · {{ item.versions[0].instances?.length || 0 }} 个挂载实例</div>
        <p>{{ sourceLabel(item.versions[0].source) }} · {{ localDateTime(item.versions[0].readyAt) }}</p>
        <footer class="row">
          <ReviewStatus v-if="item.versions[0].reviewStatus" :status="item.versions[0].reviewStatus" />
          <el-tag v-else type="success">已就绪</el-tag>
          <div class="actions">
            <el-button link type="primary" @click="showVersion(item.versions[0].id)">查看详情</el-button>
            <el-button v-if="canManage && item.visibility === 'private' && item.versions.some(canPublish)"
              :disabled="loading || !!applyingId" :loading="applyingId === item.versions[0].id" @click="apply(item)">
              {{ canPublish(item.versions[0]) ? '申请公开' : '申请公开其他版本' }}
            </el-button>
            <el-button v-if="user.canCreateInstances" @click="create(item.versions[0].id)">挂载</el-button>
          </div>
        </footer>
      </article>
    </div>
    <ReviewQueue v-if="user.isAdmin" v-model="reviewing" @change="afterReview" />
    </template>
    <el-drawer :model-value="!!version" title="模型详情" size="min(960px, 100vw)" append-to-body
      @update:model-value="!$event && showVersion()">
      <div v-if="version" class="detail">
        <h2>{{ model.name }}</h2>
        <p>{{ model.description || '暂无简介' }}</p>
        <div class="row">
          <el-select :model-value="version.id" aria-label="切换版本" @change="showVersion">
            <el-option v-for="v in model.versions" :key="v.id" :value="v.id" :label="v.version" />
          </el-select>
          <el-tag type="success">已就绪</el-tag>
          <ReviewStatus v-if="version.reviewStatus" :status="version.reviewStatus" />
        </div>
        <p v-if="version.reviewReason">审核说明&emsp;{{ version.reviewReason }}</p>
        <p>来源&emsp;{{ sourceLabel(version.source) }}</p>
        <p>就绪时间&emsp;{{ localDateTime(version.readyAt) }}</p>
        <template v-if="version.training && model.visibility === 'private'">
          <h3>训练来源</h3>
          <p>实验批次&emsp;{{ version.training.run }}</p>
          <p>指标&emsp;{{ version.training.split }} / {{ version.training.metric }}&emsp;{{ version.training.value }}</p>
          <p>步数&emsp;{{ version.training.step }} <span v-if="version.training.epoch != null"> · 轮次 {{ version.training.epoch }}</span></p>
          <p>模型来源&emsp;{{ version.training.source }}</p>
        </template>
        <ModelFiles :key="version.id" :files="version.files" :size="version.size" />
        <h3>实例内路径 · 只读</h3>
        <div class="path">
          <code>{{ version.mountPath }}</code>
          <el-button link type="primary" @click="copyPath">复制路径</el-button>
        </div>
        <p>挂载实例&emsp;{{ version.instances?.map(i => i.name || '#' + i.id).join('、') || '未挂载' }}</p>
        <div class="actions">
          <el-button v-if="user.canCreateInstances" type="primary" @click="create(version.id)">创建实例</el-button>
          <el-button v-if="canManage" @click="transfer('local', model)">上传新版本</el-button>
          <el-button v-if="canManage" @click="transfer('workspace', model)">从工作目录导入</el-button>
          <el-button v-if="canManage && model.visibility === 'private' && canPublish(version)"
            :disabled="loading || busy || !!applyingId" :loading="applyingId === version.id"
            @click="apply(model, version)">申请公开</el-button>
        </div>
        <template v-if="canManage">
          <el-divider />
          <p v-if="model.versions.some(protectedVersion)">仍有实例引用或公开审核、发布尚未结束，受保护版本及整个模型暂不可删除。</p>
          <div class="actions">
            <el-button type="danger" plain :disabled="busy || !!applyingId || protectedVersion(version)" @click="remove(false)">删除此版本</el-button>
            <el-button type="danger" plain :disabled="busy || !!applyingId || model.versions.some(protectedVersion)" @click="remove(true)">删除整个模型</el-button>
          </div>
        </template>
      </div>
    </el-drawer>
    <PublicationForm v-if="application" :name="application.name" :versions="application.versions"
      :busy="!!applyingId" @closed="application = undefined" @submit="submitApplication(application.name, $event)" />
  </section>
</template>

<script setup>
import { taskContext } from '../workbench/useTasks'
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Box, Plus, Refresh, Search } from '@element-plus/icons-vue'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes, localDateTime } from '@/utils/hostFormat'
import { copyText } from '@/utils/copyText'
import { listModels, getModelQuota, deleteModel, applyForPublication } from '@/api/modelLibrary'
import ModelFiles from './ModelFiles.vue'
import ReviewQueue from './ReviewQueue.vue'
import ReviewStatus from './ReviewStatus.vue'
import PublicationForm from './PublicationForm.vue'

const props = defineProps({ catalogDetail: Boolean })
const user = useUserStore()
const router = useRouter()
const inbox = inject(taskContext, null)
function afterReview() {
  inbox?.refresh()
  load()
}
const route = useRoute()
const visibility = ref(route.query.visibility === 'private' ? 'private' : 'public')
const search = ref('')
const sort = ref('date')
const models = ref([])
const quotas = ref()
const loading = ref(false)
const error = ref('')
const busy = ref(false)
const reviewing = ref(false)
const application = ref()
const applyingId = ref()
const canPublish = v => !v.reviewActive && v.reviewStatus !== 'published'
const sourceLabel = source => ({ local: '本地上传', workspace: '工作目录', remote: '远程服务器', server: '服务器目录' }[source] || source || '未记录')
const protectedVersion = v => v.reviewActive || !!v.instances?.length
const canManage = computed(() => user.isAdmin || (user.isSelfServiceMember && visibility.value === 'private'))
const quota = computed(() => quotas.value?.[visibility.value])
const versionId = computed(() => Number(route.query.versionId))
const model = computed(() => models.value.find(m => m.versions.some(v => v.id === versionId.value)))
const version = computed(() => model.value?.versions.find(v => v.id === versionId.value))
const matches = computed(() => models.value
  .filter(m => m.visibility === visibility.value && m.name.toLowerCase().includes(search.value.trim().toLowerCase()))
  .sort((a, b) => {
    if (sort.value === 'size') return b.versions[0].size - a.versions[0].size
    if (sort.value === 'name') return a.name.localeCompare(b.name, 'zh-CN')
    return Date.parse(b.versions[0].readyAt) - Date.parse(a.versions[0].readyAt)
  }))

watch(model, item => { if (item) visibility.value = item.visibility })
watch(versionId, () => { application.value = undefined })

function apply(item, selected) {
  application.value = { name: item.name, versions: selected ? [selected] : item.versions.filter(canPublish) }
}
async function submitApplication(name, target) {
  if (applyingId.value || !canPublish(target)) return
  applyingId.value = target.id
  try {
    const res = await applyForPublication({ versionId: target.id })
    if (res.code !== 0) return
    target.reviewStatus = 'pending'
    target.reviewActive = true
    target.reviewReason = ''
    application.value = undefined
    ElMessage.success(name + ' · ' + target.version + ' 的公开申请已提交，等待管理员审核')
  } finally {
    applyingId.value = undefined
  }
}

async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const [list, space] = await Promise.all([listModels(), getModelQuota()])
    quotas.value = space.code === 0 ? space.data : null
    if (list.code !== 0) {
      error.value = list.msg || '读取模型失败'
      return
    }
    models.value = list.data?.filter(m => m.versions?.length) || []
    if (route.query.versionId !== undefined && !version.value) {
      ElMessage.warning('该模型版本已不可用或没有查看权限')
      showVersion()
    }
  } catch {
    error.value = '读取模型失败，请刷新重试'
  } finally {
    loading.value = false
    if (props.catalogDetail && route.name === 'models' && error.value && !version.value) {
      ElMessage.warning(error.value)
      router.back()
    }
  }
}
onMounted(load)

function showVersion(id) {
  if (!id && props.catalogDetail) return router.back()
  return router.replace({ name: 'models', query: { ...route.query, versionId: id } })
}
function transfer(source, item) {
  const query = { kind: 'model', source, visibility: visibility.value }
  if (item) Object.assign(query, { resourceId: item.id, name: item.name })
  router.push({ name: 'transfers', query })
}
function create(modelVersionId) {
  router.push({ name: 'instance', query: { create: '1', modelVersionId } })
}
async function copyPath() {
  try {
    await copyText(version.value.mountPath)
    ElMessage.success('已复制挂载路径')
  } catch {
    ElMessage.warning('复制失败，请手动复制路径')
  }
}
async function remove(all) {
  const item = model.value
  const target = version.value
  const scope = all ? item.name + ' 的全部 ' + item.versions.length + ' 个版本' : item.name + ' · ' + target.version
  const size = all ? item.versions.reduce((sum, v) => sum + v.size, 0) : target.size
  const impact = item.visibility === 'public' ? '删除后所有成员都无法再挂载所删内容，也不会恢复私有原件。' : '已发布的公开版本不受影响。'
  const ok = await ElMessageBox.confirm('将永久删除「' + scope + '」（' + displayBytes(size) + '）。' + impact, '确认删除', {
    type: 'warning', confirmButtonText: '确认删除', cancelButtonText: '取消'
  }).catch(() => false)
  if (!ok) return
  busy.value = true
  try {
    const res = await deleteModel(item.id, all ? undefined : target.id, all ? item.versions.map(v => v.id) : undefined)
    if (res.code === 0) {
      await showVersion()
      ElMessage.success('删除成功')
      if (props.catalogDetail) return
    }
    await load()
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.overlay { display: contents; }
.library, .detail { color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.row, .actions, .title, .tools { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.row { justify-content: space-between; }
.actions :deep(.el-button) { margin: 0; }
h1, h2, h3 { margin: 0; }
h1 { font-size: var(--medai-title-size); letter-spacing: -.04em; }
h2 { font-size: 17px; }
h3 { font-size: 15px; margin: 16px 0 8px; }
header { margin-bottom: 10px; }
header a { color: var(--medai-primary); font-size: 13px; }
p { margin: 5px 0; color: var(--el-text-color-regular); line-height: 1.6; }
.summary, article { padding: 20px; }
.summary { font-size: 13px; }
.usage { flex: 1 1 480px; min-width: 0; overflow-wrap: anywhere; }
.amounts { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px 18px; }
.amounts strong { font-size: 16px; }
.amounts + .amounts { margin-top: 10px; }
.summary p { margin-bottom: 0; }
.el-progress { margin-top: 8px; }
.tools { margin: 18px 0; }
.tools .el-input { max-width: 380px; margin-right: auto; flex: 1; }
.tools .el-select { width: 140px; }
.cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 310px), 1fr)); gap: 16px; }
article { display: flex; flex-direction: column; gap: 6px; min-width: 0; font-size: 13px; }
.title { flex-wrap: nowrap; }
.title .el-icon { flex: none; padding: 10px; box-sizing: content-box; border-radius: 14px; font-size: 22px; color: #6d28d9; background: linear-gradient(135deg, #ede9fe, #ddd6fe); }
.title p { margin: 2px 0 0; }
.description { white-space: pre-line; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
footer { margin-top: auto; border-top: 1px solid var(--el-border-color-lighter); padding-top: 12px; }
.detail .row { margin: 16px 0; justify-content: flex-start; }
.detail .el-select { width: min(100%, 220px); }
.detail .actions { margin-top: 16px; }
.path { background: var(--el-fill-color-light); border-radius: 8px; padding: 12px; }
.path code { margin-right: 10px; }
@media (max-width: 620px) {
  .tools .el-input { flex: 1 0 100%; max-width: none; }
  .tools .el-select { flex: 1; }
  .actions { gap: 8px; }
  .summary, article { padding: 12px; }
}
</style>
