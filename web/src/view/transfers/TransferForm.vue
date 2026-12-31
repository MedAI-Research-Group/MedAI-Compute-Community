<template>
  <form class="panel" @submit.prevent="submit">
    <header class="row"><h2>{{ draft.priorId ? '修改并重新申请' : '新建传输' }}</h2>
      <button type="button" :disabled="saving" @click="$emit('close')">返回</button>
    </header>
    <div class="form-grid" :inert="saving">
      <section>
        <h3>01&emsp;选择来源</h3>
        <label>传输来源
          <select v-model="draft.source" :disabled="!!draft.run || !!draft.baseVersionId" @change="changeSource">
            <option v-for="(name, key) in sources" :key="key" :value="key" :disabled="key === 'ssh' && fixedModel">{{ name }}</option>
          </select>
        </label>
        <p v-if="!fixedModel && !draft.run && !draft.baseVersionId && ['local', 'remote'].includes(draft.source)" class="hint">
          数据在另一台 Linux 服务器上？
          <button type="button" @click="draft.source = 'ssh'; changeSource()">使用 SSH 直传</button>
          无需创建实例或配置远程来源。
        </p>
        <div v-if="ssh" class="picked">
          <b>从另一台 Linux 服务器上传数据集</b>
          <p>无需创建实例，也无需管理员配置远程服务器。创建任务后，将命令复制到源服务器运行，按提示选择文件或目录。</p>
          <p>先提交清单，管理员批准后自动上传。保留原文件和目录结构，压缩包不解压。</p>
          <p v-if="!overview.ssh?.running" role="alert">SSH 直传服务暂不可用，请稍后重试或联系管理员。</p>
        </div>
        <LocalFiles v-else-if="draft.source === 'local'" :multiple="!workspace" @select="select" />
        <template v-else>
          <template v-if="draft.run">
            <p>历史训练模型，提交时将重新核对训练索引。</p>
            <p>实验批次&emsp;{{ draft.run }}</p>
            <p v-if="selection?.training">
              {{ selection.training.split }} / {{ selection.training.metric }}&emsp;{{ selection.training.value }}
              · 步数 {{ selection.training.step }} · {{ displayBytes(selection.training.size) }}
            </p>
          </template>
          <template v-else>
            <label>来源范围
              <select v-model.number="draft.sourceId" required @change="resetSource">
                <option value="">请选择可读取的目录</option>
                <option v-for="item in roots" :key="item.id" :value="item.id">{{ item.name || item.label }}</option>
              </select>
            </label>
            <p v-if="!roots.length" class="hint">{{ draft.source === 'workspace' ? '没有可用的个人工作目录' : '暂无已授权的来源，请联系管理员登记目录和账号' }}</p>
            <div class="row">
              <button type="button" :disabled="!draft.sourceId || loading" @click="browse('')">浏览目录</button>
              <button v-if="folder" type="button" @click="browse(folder.split('/').slice(0, -1).join('/'))">上一级</button>
            </div>
            <div v-if="entries" class="entries">
              <button v-for="entry in entries" :key="entry.name" type="button" :aria-label="entry.name"
                :class="{ picked: join(entry.name) === draft.sourcePath }" @click="choose(entry)">
                <span>{{ entry.name }}</span><small>{{ entry.isDir ? '进入目录 ›' : displayBytes(entry.size) }}</small>
              </button>
              <span v-if="!entries.length">此目录为空</span>
            </div>
            <p v-if="draft.sourceId">已选 {{ draft.sourcePath || '当前授权根目录' }}</p>
          </template>
          <button type="button" :disabled="!draft.sourceId || loading" @click="inspect">{{ loading ? '正在读取…' : '核对清单' }}</button>
          <p class="hint">{{ selfService ? '创建任务' : '获批' }}后由服务器自动复制，关闭网页不影响传输，原件会保留。</p>
        </template>
        <details v-if="selection">
          <summary>{{ selection.files.length }} 个文件 · {{ displayBytes(size) }}</summary>
          <p v-for="f in selection.files.slice(offset, offset + pageSize)" :key="f.path">{{ f.path }}&emsp;{{ displayBytes(f.size) }}</p>
          <div v-if="selection.files.length > pageSize" class="row">
            <button type="button" :disabled="offset === 0" @click="offset -= pageSize">上一页</button>
            <span>{{ offset + 1 }}–{{ Math.min(offset + pageSize, selection.files.length) }} / {{ selection.files.length }}</span>
            <button type="button" :disabled="offset + pageSize >= selection.files.length" @click="offset += pageSize">下一页</button>
          </div>
        </details>
        <template v-if="archive">
          <label><input v-model="draft.extract" type="checkbox">解压入库</label>
          <label v-if="draft.extract">解压上限（字节）<input v-model.number="draft.expandedSize" type="number" min="1" step="1" required></label>
        </template>
      </section>
      <section>
        <h3>02&emsp;确认目标</h3>
        <label>目标类型
          <select v-model="draft.kind" :disabled="ssh || !!draft.resourceId || !!draft.run">
            <option v-for="(name, key) in kinds" :key="key" :value="key">{{ name }}</option>
          </select>
        </label>
        <template v-if="workspace">
          <label>目标工作目录
            <select v-model.number="draft.directoryId" required>
              <option value="">请选择本人目录</option>
              <option v-for="item in overview.directories" :key="item.id" :value="item.id">{{ item.name }}</option>
            </select>
          </label>
          <label>相对落点<input v-model.trim="draft.destination" required placeholder="例如 results/best.pt"></label>
          <p class="hint">填写新文件名或新文件夹的完整相对路径，已有内容不会被覆盖。</p>
        </template>
        <label v-else-if="user.isAdmin || canRequestPublic">存储范围
          <select v-model="draft.visibility" @change="draft.confirmed = false" :disabled="!!draft.resourceId || !!draft.run"><option value="private">私有</option><option value="public">公开</option></select>
        </label>
        <label v-if="draft.kind === 'dataset' && !draft.baseVersionId">存储位置
          <select v-model="draft.storage" @change="draft.confirmed = false">
            <option value="hdd">HDD 机械 · 大容量存储</option>
            <option value="ssd" :disabled="!(overview.space?.['ssd-' + draft.visibility] >= 0)">SSD 固态 · 全组 1 TiB</option>
          </select>
        </label>
        <label>{{ workspace ? '任务名称' : '资源名称' }}<input v-model.trim="draft.name" :readonly="!!draft.resourceId" required maxlength="100"></label>
        <template v-if="!workspace">
          <p v-if="newDataset" class="hint"><b>平台版本 1</b> · 新数据集自动从 1 开始。来源版本和发布日期可填在简介中。</p>
          <template v-else>
            <label>拟用版本<input v-model.trim="draft.version" required maxlength="80" :readonly="!!draft.baseVersionId && draft.visibility === 'public'" :aria-invalid="invalidDatasetVersion"></label>
            <p v-if="invalidDatasetVersion" role="alert">数据集平台版本须为 1 到 2147483647 的整数，例如 2 或 v2。</p>
          </template>
          <label>简介<input v-model.trim="draft.description"></label>
          <p v-if="draft.visibility === 'private'" class="hint">{{ draft.kind === 'dataset' ? '管理员可查看数据集基本信息，仅你可以挂载。' : '仅本人可见。' }}公开共享需在入库后另行申请。</p>
          <p v-else class="hint">请确认具备公开共享授权。管理员批准并完成入库后，全体成员可见。</p>
          <p v-if="draft.baseVersionId" class="hint">保留原版 #{{ draft.baseVersionId }} 的文件。交付后，新增文件会自动同步到挂载该版本的实例。</p>
        </template>
        <p class="estimate"><span v-if="ssh">提交清单后核算用量</span><span v-else>预计峰值 <b>{{ displayBytes(peak) }}</b></span>&emsp;可用 <b>{{ space >= 0 ? displayBytes(space) : '未核实' }}</b></p>
        <p v-if="space === -1 || space < peak" role="alert">{{ space === -1 ? spaceMessage(overview, pool) : '空间不足，请减少文件或清理存储' }}</p>
      </section>
    </div>
    <template v-if="!selfService">
      <h3>03&emsp;用途与授权</h3>
      <label>申请用途<textarea v-model.trim="draft.reason" :disabled="saving" required maxlength="600" placeholder="描述研究用途及数据授权范围" /></label>
      <label><input v-model="draft.confirmed" :disabled="saving" type="checkbox" required> 我已取得授权，并按要求完成脱敏</label>
    </template>
    <p v-if="error" role="alert">{{ error }}</p>
    <footer class="row">
      <span v-if="selfService" class="hint" role="status">{{ saving ? '正在预留空间…' : '传入本人工作目录无需审批。' }}</span>
      <span v-else-if="saving" class="hint" role="status">{{ ssh ? '正在创建 SSH 任务…' : '正在提交申请，请勿重复提交。' }}</span>
      <span v-else class="hint">{{ ssh ? '创建后获取命令和临时上传码，提交清单后进入审批。' : '审批前只登记清单，获批后才能传输。' }}</span>
      <button class="primary" :disabled="!canSubmit">
        {{ saving ? (ssh || selfService ? '创建中…' : '提交中…') : (ssh ? '创建 SSH 任务' : selfService ? '创建传输' : '提交申请') }}
      </button>
    </footer>
  </form>
</template>

<script setup>
import { computed, reactive, ref, shallowRef } from 'vue'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes } from '@/utils/hostFormat'
import LocalFiles from './LocalFiles.vue'
import { request, kinds, sources, spaceMessage } from './transfer'

const props = defineProps({ initial: Object, overview: Object })
const emit = defineEmits(['close', 'submitted'])
const user = useUserStore()
const init = props.initial || {}
const draft = reactive({
  kind: Object.hasOwn(kinds, init.kind) ? init.kind : 'dataset',
  baseVersionId: Number(init.baseVersionId) || undefined,
  storage: init.storage === 'ssd' ? 'ssd' : 'hdd',
  visibility: (user.isAdmin || init.publicRequest === true) && init.visibility === 'public' ? 'public' : 'private',
  source: Object.hasOwn(sources, init.source) ? init.source : 'local',
  sourceId: Number(init.sourceId) || '', sourcePath: init.sourcePath || '',
  run: init.run || '', digest: init.digest || '', indexHash: init.indexHash || '',
  directoryId: Number(init.directoryId) || '', destination: init.destination || '',
  resourceId: String(init.resourceId || ''), priorId: init.priorId || 0,
  name: init.name || '', version: String(init.version || '1'), description: init.description || '',
  reason: init.reason || '', confirmed: false, extract: !!init.extract, expandedSize: Number(init.expandedSize) || 0
})
const fixedModel = !!draft.resourceId && draft.kind === 'model'
const ssh = computed(() => draft.source === 'ssh')
const workspace = computed(() => draft.kind === 'workspace')
const canRequestPublic = computed(() => draft.source === 'local' && (!draft.resourceId || draft.baseVersionId) && !draft.run && !workspace.value)
const newDataset = computed(() => draft.kind === 'dataset' && !draft.resourceId)
const invalidDatasetVersion = computed(() => {
  if (draft.kind !== 'dataset' || newDataset.value) return false
  const number = draft.version.replace(/^v/, '')
  return !/^\d+$/.test(number) || Number(number) < 1 || Number(number) > 2147483647
})
const selfService = computed(() => workspace.value && ['local', 'workspace'].includes(draft.source))
const roots = computed(() => draft.source === 'workspace' ? props.overview.directories || []
  : (props.overview.sources || []).filter(s => s.source === draft.source && s.ownerId === user.userInfo.ID))
const selection = shallowRef()
const ready = computed(() => ssh.value ? props.overview.ssh?.running : selection.value?.files.length)
const pageSize = 50
const offset = ref(0)
const error = ref('')
const saving = ref(false)
const loading = ref(false)
const folder = ref('')
const entries = shallowRef()
const join = name => [folder.value, name].filter(Boolean).join('/')
const size = computed(() => selection.value?.files.reduce((n, f) => n + f.size, 0) || 0)
const archive = computed(() => draft.kind === 'dataset' && !draft.baseVersionId && (user.isAdmin || draft.visibility === 'private') && !selection.value?.folder && /\.(zip|tar\.gz)$/i.test(selection.value?.files[0]?.path || ''))
const peak = computed(() => size.value + (draft.baseVersionId && draft.visibility === 'private' ? Number(init.baseSize) || 0 : 0) + (archive.value && draft.extract ? Number(draft.expandedSize) : 0))
const pool = computed(() => workspace.value ? 'workspace' : draft.kind === 'dataset' && draft.storage === 'ssd' ? 'ssd-' + draft.visibility : draft.visibility)
const space = computed(() => props.overview.space?.[pool.value] ?? -1)
const canSubmit = computed(() => ready.value && !saving.value && !loading.value && !invalidDatasetVersion.value && space.value >= peak.value &&
  (selfService.value || (draft.confirmed && !!draft.reason)))
let revision = 0
function resetSource() {
  revision++
  loading.value = false
  draft.sourcePath = folder.value = ''
  entries.value = selection.value = undefined
  error.value = ''
}
function changeSource() {
  if (!user.isAdmin) draft.visibility = 'private'
  if (ssh.value) draft.kind = 'dataset'
  draft.sourceId = ''
  resetSource()
}
function select(item) {
  offset.value = 0
  selection.value = item
  const file = item?.files[0]
  if (!file) return
  if (!draft.name) draft.name = file.path.split('/').pop()
  if (workspace.value && !draft.destination) draft.destination = [init.parent, item.folder ? draft.name : file.path].filter(Boolean).join('/')
}
async function read(action, path) {
  const key = ++revision
  loading.value = true
  error.value = ''
  selection.value = null
  try {
    const data = await request(action, { source: draft.source, sourceId: draft.sourceId, sourcePath: path,
      run: draft.run, digest: draft.digest, indexHash: draft.indexHash })
    if (key !== revision) return
    if (action === 'inspect') select(data)
    else {
      entries.value = data.entries
      draft.sourcePath = folder.value = path
    }
  } catch (e) {
    if (key === revision) error.value = e.message
  } finally {
    if (key === revision) loading.value = false
  }
}
const browse = path => read('browse', path)
const inspect = () => read('inspect', draft.sourcePath)
if (ssh.value && (fixedModel || draft.run)) draft.source = draft.run ? 'workspace' : 'local'
if (ssh.value) changeSource()
if (draft.run) inspect()
function choose(entry) {
  if (loading.value) return
  if (entry.isDir) return browse(join(entry.name))
  draft.sourcePath = join(entry.name)
  selection.value = null
}
async function submit() {
  if (!canSubmit.value) return
  saving.value = true
  error.value = ''
  try {
    const selected = ssh.value ? { files: [], folder: false } : selection.value
    const { files, folder } = selected
    const job = await request('submit', { ...draft, files, folder, sourceId: Number(draft.sourceId),
      storage: draft.kind === 'dataset' && draft.storage === 'ssd' ? 'ssd' : undefined,
      publicRequest: !!((!user.isAdmin || draft.baseVersionId) && canRequestPublic.value && draft.visibility === 'public'),
      version: newDataset.value ? '1' : draft.version,
      reason: selfService.value ? '' : draft.reason, confirmed: !selfService.value && draft.confirmed,
      directoryId: workspace.value ? Number(draft.directoryId) : 0, visibility: workspace.value ? 'private' : draft.visibility,
      destination: workspace.value ? draft.destination : '',
      extract: archive.value && draft.extract, expandedSize: archive.value && draft.extract ? Number(draft.expandedSize) : 0 })
    emit('submitted', job, selected)
  } catch (e) {
    error.value = e.message
  } finally {
    saving.value = false
  }
}
</script>
