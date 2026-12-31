<template>
  <section v-if="version" class="detail">
    <header class="actions">
      <h2>{{ item.name }}</h2>
      <select v-model="versionId" aria-label="选择版本">
        <option v-for="v in item.versions" :key="v.id" :value="v.id">v{{ v.number }}</option>
      </select>
      <span>已就绪 · {{ item.otherOwner ? '仅可查看基本信息' : '只读' }}</span>
      <el-tag v-if="version.inPlace" size="small">原地登记</el-tag>
    </header>
    <p v-if="item.ownerLabel">归属账号 {{ item.ownerLabel }}</p>
    <p v-if="item.description">{{ item.description }}</p>
    <div>{{ displayBytes(version.size) }} · {{ version.fileCount }} 个文件 · {{ localDateTime(version.readyAt) }} 就绪</div>
    <p v-if="!item.otherOwner && version.digest">摘要 {{ version.digest }}</p>
    <div v-if="!item.otherOwner" class="actions">
      <strong>实例内挂载路径</strong>
      <code>{{ version.target }}</code>
      <el-button @click="copy">复制路径</el-button>
      <el-button v-if="user.canCreateInstances" type="primary"
        @click="router.push({ name: 'instance', query: { create: '1', datasetReference: version.reference } })">创建实例</el-button>
    </div>
    <div v-if="!item.otherOwner" class="actions">
      <strong>挂载实例（{{ version.mounts?.length || 0 }}）</strong>
      <el-tag v-for="mount in version.mounts" :key="mount.id">{{ mount.name }} · {{ statuses[mount.status] || mount.status }}</el-tag>
    </div>
    <div v-if="manage" class="actions">
      <el-button @click="$emit('append', version)">上传新版本</el-button>
      <el-button v-if="item.visibility === 'private'" :disabled="!!publication" @click="apply">
        {{ publication?.status === 'approved' ? '已公开' : publication ? '公开申请处理中' : '申请公开' }}
      </el-button>
      <el-button type="danger" plain :disabled="busy" @click="inspect(version.id)">删除此版本</el-button>
      <el-button type="danger" plain :disabled="busy" @click="inspect()">删除数据集</el-button>
    </div>
    <FileManager v-if="!item.otherOwner" :key="version.id" datasets :dataset-visibility="item.visibility" :version-id="version.id"
      :version-label="item.name + ' v' + version.number" :writable="false" />
    <el-dialog v-model="applying" title="申请公开" append-to-body width="min(480px, 94vw)">
      <p>「{{ item.name }}」v{{ version.number }} 将转为公开，所有已登录成员均可只读挂载。</p>
      <p><strong>发布成功后会移除该版本的私有原件。</strong>其他版本不受影响。发布失败时保留原件。</p>
      <p v-if="version.mounts?.length">此版本仍有实例挂载，请在发布前解除挂载。</p>
      <el-form label-position="top" @submit.prevent="submit">
        <el-form-item v-for="(label, field) in fields" :key="field" :label="label">
          <el-input v-model="form[field]" type="textarea" />
        </el-form-item>
        <el-button type="primary" native-type="submit" :disabled="!complete" :loading="busy">提交申请</el-button>
      </el-form>
    </el-dialog>
    <el-dialog v-if="impact" v-model="confirming" title="确认删除" append-to-body width="min(480px, 94vw)">
      <strong>「{{ item.name }}」{{ impact.versionId ? 'v' + version.number : '全部版本' }}</strong>
      <p>将永久删除 {{ impact.versions }} 个版本，共 {{ displayBytes(impact.size) }}。{{ item.visibility === 'public' ? '删除后不会恢复私有原件。' : '已发布的公开版本不受影响。' }}</p>
      <p>挂载实例 {{ impact.mounts }} · 进行中的传输 {{ impact.transfers }} · 公开申请 {{ impact.reviews }}</p>
      <p v-if="protectedResource">仍有引用，暂时无法删除。已停止的实例也会保留引用。</p>
      <template #footer>
        <el-button @click="confirming = false">取消</el-button>
        <el-button type="danger" :disabled="protectedResource" :loading="busy" @click="remove">永久删除</el-button>
      </template>
    </el-dialog>
  </section>
</template>

<script setup>
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes, localDateTime } from '@/utils/hostFormat'
import { getDatasetImpact, deleteDataset, requestPublication } from '@/api/instance/datasetLibrary'
import FileManager from '@/components/fileManager/index.vue'

const props = defineProps({ item: Object, initialVersion: Number, manage: Boolean, reviews: Array })
const emit = defineEmits(['append', 'deleted', 'changed'])
const router = useRouter()
const user = useUserStore()
const statuses = { running: '运行中', stopped: '已停止', exited: '已停止', paused: '已暂停' }
const versionId = ref(props.initialVersion)
const version = computed(() => props.item.versions.find(v => v.id === versionId.value))
const publication = computed(() => props.reviews.find(r => r.versionId === versionId.value && ['pending', 'publishing', 'failed', 'approved'].includes(r.status)))
const fields = { source: '数据来源', license: '使用授权', purpose: '公开用途', restrictions: '使用限制' }
const form = ref({})
const complete = computed(() => Object.keys(fields).every(key => form.value[key]?.trim()))
const applying = ref(false)
const busy = ref(false)
const impact = ref()
const confirming = ref(false)
const protectedResource = computed(() => !!(impact.value.mounts || impact.value.transfers || impact.value.reviews))

async function copy() {
  try {
    await navigator.clipboard.writeText(version.value.target)
    ElMessage.success('已复制挂载路径')
  } catch {
    ElMessage.warning('无法访问剪贴板，请手动复制挂载路径')
  }
}

function apply() {
  const previous = props.reviews.find(r => r.versionId === versionId.value && r.status === 'rejected')
  form.value = Object.fromEntries(Object.keys(fields).map(key => [key, previous?.[key] || '']))
  applying.value = true
}
async function submit() {
  if (!complete.value || busy.value) return
  busy.value = true
  try {
    const result = await requestPublication({ versionId: versionId.value, ...form.value })
    if (result.code === 0) {
      applying.value = false
      ElMessage.success('公开申请已提交')
      emit('changed')
    }
  } finally {
    busy.value = false
  }
}
async function inspect(id) {
  busy.value = true
  try {
    const result = await getDatasetImpact({ datasetId: props.item.id, versionId: id })
    if (result.code === 0 && (!id || id === versionId.value)) {
      impact.value = { ...result.data, versionId: id }
      confirming.value = true
    }
  } finally {
    busy.value = false
  }
}
async function remove() {
  if (protectedResource.value || busy.value) return
  busy.value = true
  try {
    const { versionId, confirmation } = impact.value
    const result = await deleteDataset({ datasetId: props.item.id, versionId, confirmation })
    confirming.value = false
    if (result.code === 0) {
      ElMessage.success('已删除')
      emit('deleted')
    } else emit('changed')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.detail { display: grid; grid-template-columns: minmax(0, 1fr); gap: 14px; overflow-wrap: anywhere; }
h2, p { margin: 0; }
p { color: var(--medai-muted); overflow-wrap: anywhere; }
.actions { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.actions .el-button { margin: 0; }
select, code { background: var(--medai-secondary); border: 0; color: inherit; border-radius: 6px; padding: 6px 10px; }
</style>
