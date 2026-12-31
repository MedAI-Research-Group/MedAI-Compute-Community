<template>
  <el-dropdown trigger="click" placement="bottom-end" :show-arrow="false" :persistent="false" @command="open">
    <button type="button" class="more" :aria-label="card.name + ' 更多操作'">
      <el-icon><MoreFilled /></el-icon>更多
    </button>
    <template #dropdown>
      <el-dropdown-menu class="resource-menu">
        <el-dropdown-item command="details" :icon="Document">查看详情</el-dropdown-item>
        <el-dropdown-item command="versions" :icon="Files">
          {{ options.manage ? '版本管理' : '查看版本' }}<span class="count">{{ card.versions.length }}</span>
        </el-dropdown-item>
        <template v-if="options.manage">
          <el-dropdown-item command="edit" :icon="EditPen" divided :disabled="card.moving">编辑信息</el-dropdown-item>
          <el-dropdown-item v-if="isPublic" command="private" :icon="Lock" :disabled="!!options.blocked">
            转为私有
          </el-dropdown-item>
          <el-dropdown-item v-else command="publish" :icon="View">申请公开</el-dropdown-item>
          <el-dropdown-item command="remove" :icon="Delete" divided class="remove" :disabled="!!options.blocked">
            删除{{ label }}
          </el-dropdown-item>
        </template>
      </el-dropdown-menu>
      <div v-if="options.manage && options.blocked" class="reason">
        {{ options.blocked }}，不能{{ isPublic ? '转为私有或' : '' }}删除。
      </div>
    </template>
  </el-dropdown>

  <el-dialog v-if="panel" :model-value="true" :title="title" append-to-body align-center width="min(440px, 94%)"
    :show-close="!busy" :close-on-press-escape="!busy" :close-on-click-modal="false" @closed="panel = ''">
    <div class="content">
      <strong>{{ card.name }}</strong>
      <template v-if="panel === 'versions' || panel === 'publish'">
        <p v-if="card.otherOwner">归属账号 {{ card.ownerLabel }} · 仅可查看版本基本信息。</p>
        <p v-else>{{ panel === 'publish' ? '选择版本，在详情中提交公开申请。' : '选择版本，查看文件和挂载实例。' }}</p>
        <div class="versions">
          <router-link v-for="version in card.versions" :key="version.id"
            :to="{ name: card.kind, query: { versionId: version.id } }">
            <b>{{ version.label }}</b>
            <span>{{ displayBytes(version.size) }} · {{ card.otherOwner ? version.fileCount + ' 个文件' : version.mounts + ' 挂载' }}</span>
            <el-icon><ArrowRight /></el-icon>
          </router-link>
        </div>
      </template>
      <template v-else-if="panel === 'edit'">
        <label>{{ label }}名称<el-input v-model="name" maxlength="160" :disabled="busy" /></label>
        <label>简介<el-input v-model="description" maxlength="4000" type="textarea" :rows="3" :disabled="busy" placeholder="填写资源简介" /></label>
        <p>修改适用于全部版本，已有挂载路径保持不变。</p>
      </template>
      <template v-else-if="panel === 'private'">
        <p>全部 {{ card.versions.length }} 个版本（{{ totalSize }}）将转入所选账号的私有库。完成后，仅接收账号可挂载此{{ label }}。{{ dataset ? '管理员仍可查看数据集基本信息。' : '' }}</p>
        <label>接收账号
          <el-select v-model="ownerId" aria-label="接收账号" filterable clearable :disabled="busy" :loading="loadingOwners"
            placeholder="搜索姓名或用户名" no-data-text="没有可用账号">
            <el-option v-for="owner in owners" :key="owner.id" :value="owner.id"
              :label="owner.nickName + ' · ' + owner.username + ' (#' + owner.id + ')'" />
          </el-select>
        </label>
        <p>后台复制和校验期间资源仍然公开。若出现新挂载或版本变化，转换会停止。</p>
      </template>
      <template v-else-if="panel === 'remove'">
        <template v-if="impact">
          <p>将永久删除全部 {{ impact.versions }} 个版本，共 {{ displayBytes(impact.size) }}。此操作无法撤销。</p>
          <p v-if="isPublic">所有成员将无法再使用此{{ label }}，删除后不会恢复私有原件。</p>
          <p v-if="protectedResource" role="alert">
            暂时无法删除。实例挂载 {{ impact.mounts }} · 进行中的传输 {{ impact.transfers }} · 公开申请 {{ impact.reviews }}
          </p>
        </template>
        <p v-else-if="!error" role="status">正在检查删除影响…</p>
      </template>
      <p v-if="error" role="alert">{{ error }}</p>
    </div>
    <template #footer>
      <el-button :disabled="busy" @click="panel = ''">取消</el-button>
      <el-button v-if="panel === 'remove'" type="danger" :loading="busy" :disabled="!canRemove" @click="remove">永久删除</el-button>
      <el-button v-else-if="panel === 'edit' || panel === 'private'" type="primary" :loading="busy" :disabled="!canSave" @click="save">
        {{ panel === 'edit' ? '保存修改' : '确认转为私有' }}
      </el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, ref, shallowRef } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { ArrowRight, Delete, Document, EditPen, Files, Lock, MoreFilled, View } from '@element-plus/icons-vue'
import { getDatasetImpact, deleteDataset } from '@/api/instance/datasetLibrary'
import { deleteModel } from '@/api/modelLibrary'
import { getResourceOwners, updateResource } from '@/api/resources'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes } from '@/utils/hostFormat'
import { managementOptions, resourceChange } from './cards'

const props = defineProps({ card: { type: Object, required: true } })
const emit = defineEmits(['changed'])
const user = useUserStore()
const router = useRouter()
const options = computed(() => managementOptions(props.card, user))
const isPublic = computed(() => props.card.visibility === 'public')
const dataset = computed(() => props.card.kind === 'datasets')
const label = computed(() => dataset.value ? '数据集' : '模型')
const panel = ref('')
const title = computed(() => ({
  versions: options.value.manage ? '版本管理' : '查看版本', edit: '编辑信息',
  publish: '申请公开', private: '转为私有', remove: '删除' + label.value
})[panel.value])
const name = ref('')
const description = ref('')
const impact = shallowRef()
const error = ref('')
const busy = ref(false)
const owners = shallowRef([])
const ownerId = ref()
const loadingOwners = ref(false)
const original = shallowRef()
const totalSize = computed(() => displayBytes(props.card.versions.reduce((sum, v) => sum + v.size, 0)))
const canSave = computed(() => {
  if (!options.value.manage || props.card.moving || !original.value) return false
  if (panel.value === 'private') return isPublic.value && !options.value.blocked && !!ownerId.value
  return panel.value === 'edit' && !!name.value.trim() &&
    (name.value.trim() !== original.value.name || description.value.trim() !== (original.value.description || ''))
})
const protectedResource = computed(() => impact.value?.mounts || impact.value?.transfers || impact.value?.reviews)
const canRemove = computed(() => options.value.manage && !options.value.blocked && !protectedResource.value &&
  !error.value && !!impact.value && (!dataset.value || !!impact.value.confirmation))

async function open(action) {
  const card = props.card
  if (action === 'details') return router.push(card.details)
  if (action !== 'versions' && !options.value.manage) return
  if (options.value.blocked && (action === 'private' || action === 'remove')) return
  original.value = card
  error.value = ''
  panel.value = action
  if (action === 'private') {
    ownerId.value = undefined
    owners.value = []
    loadingOwners.value = true
    try {
      const result = await getResourceOwners()
      if (result.code === 0) owners.value = result.data
      else error.value = result.msg || '无法加载接收账号，请重新打开。'
    } finally {
      loadingOwners.value = false
    }
    return
  }
  if (action === 'edit') {
    name.value = card.name
    description.value = card.description || ''
  }
  if (action !== 'remove') return
  impact.value = undefined
  if (!dataset.value) {
    impact.value = { versions: card.versions.length, size: card.versions.reduce((sum, v) => sum + v.size, 0),
      ids: card.versions.map(v => v.id) }
    return
  }
  busy.value = true
  try {
    const result = await getDatasetImpact({ datasetId: card.resourceId })
    if (result.code === 0 && result.data?.confirmation) impact.value = result.data
    else error.value = result.msg || '无法确认删除影响，请刷新后重试。'
  } catch {
    error.value = '无法确认删除影响，请刷新后重试。'
  } finally {
    busy.value = false
  }
}

async function save() {
  if (!canSave.value || busy.value) return
  const data = resourceChange(original.value, panel.value, { name: name.value, description: description.value, ownerId: ownerId.value })
  busy.value = true
  error.value = ''
  try {
    const result = await updateResource(props.card.kind, data)
    if (result.code !== 0) {
      error.value = result.msg || '提交失败，请稍后重试。'
      return
    }
    ElMessage.success(panel.value === 'edit' ? '资源信息已保存' : '已提交转私有任务，可关闭页面')
    panel.value = ''
    emit('changed')
  } finally {
    busy.value = false
  }
}

async function remove() {
  if (!canRemove.value || busy.value) return
  busy.value = true
  try {
    const id = Number(props.card.resourceId)
    const result = dataset.value
      ? await deleteDataset({ datasetId: id, confirmation: impact.value.confirmation })
      : await deleteModel(id, undefined, impact.value.ids)
    if (result.code === 0) {
      panel.value = ''
      ElMessage.success('已删除' + label.value)
      emit('changed')
    } else error.value = result.msg || '删除失败，请刷新后重试。'
  } catch {
    error.value = '未能确认删除结果，请刷新资源库。'
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.more {
  display: inline-flex; gap: 5px; align-items: center; padding: 9px 8px; border-radius: 8px; border: 0;
  color: var(--medai-muted); background: transparent; font-size: 13px; cursor: pointer;
}
.more:hover, .more[aria-expanded=true] { background: var(--medai-secondary); color: var(--medai-text); }
.resource-menu { min-width: 198px; padding: 5px; }
.resource-menu :deep(.el-dropdown-menu__item) { padding: 7px 11px; border-radius: 6px; gap: 5px; }
.resource-menu :deep(.el-dropdown-menu__item:not(.is-disabled):focus) { background: var(--medai-secondary); }
.resource-menu :deep(.remove:not(.is-disabled)) { color: var(--medai-danger); }
.resource-menu :deep(.remove:not(.is-disabled):focus) { background: var(--medai-danger-bg); }
.count { font-size: 12px; margin-left: auto; color: var(--medai-muted); }
.reason { width: 205px; color: var(--medai-muted); line-height: 1.6; font-size: 12px; padding: 0 16px 12px; }
.content, label, .versions { display: grid; gap: 12px; overflow-wrap: anywhere; }
.content { padding: 4px 0; }
.content p { margin: 0; line-height: 1.65; color: var(--medai-muted); }
.content [role=alert] { color: var(--medai-danger); }
label, .versions { gap: 6px; }
.versions { max-height: 320px; overflow-y: auto; }
.versions a { display: flex; align-items: center; gap: 10px; color: var(--medai-text); padding: 12px; border: 1px solid var(--medai-border); border-radius: 8px; }
.versions a:hover { background: var(--medai-secondary); }
.versions span { margin-left: auto; font-size: 13px; color: var(--medai-muted); }
</style>
