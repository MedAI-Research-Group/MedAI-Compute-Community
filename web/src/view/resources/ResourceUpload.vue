<template>
  <el-dialog :model-value="true" :title="publicAppend ? '向公开' + label + '追加文件' : (card ? '更新' : '上传') + label" width="min(470px, 94%)" align-center
    :close-on-click-modal="false" :close-on-press-escape="!saving" :show-close="!saving" @closed="emit('close')">
    <form @submit.prevent="submit">
      <fieldset :disabled="saving">
        <div class="row">
          <div v-if="!initial.kind && types.length > 1" class="medai-segments" role="group" aria-label="上传类型">
            <button v-for="type in types" :key="type.id" type="button" :aria-pressed="type.id === kind"
              @click="changeType(type.id)">{{ type.label }}</button>
          </div>
          <strong v-else><el-icon><Coin v-if="dataset" /><Box v-else /></el-icon> {{ label }}</strong>
          <span v-if="card"><el-icon><View v-if="isPublic" /><Lock v-else /></el-icon> {{ isPublic ? '公开' : '私有' }}</span>
          <div v-else class="medai-segments" role="group" aria-label="上传范围">
            <button v-for="option in ranges" :key="option.id" type="button" :aria-pressed="visibility === option.id"
              @click="visibility = option.id; confirmed = false">{{ option.label }}</button>
          </div>
        </div>
        <div v-if="card && !isPublic" class="medai-segments mode" role="group" aria-label="更新方式">
          <button type="button" :aria-pressed="append" @click="append = true; confirmed = false">追加文件</button>
          <button type="button" :aria-pressed="!append" @click="append = false; confirmed = false">上传完整新版</button>
        </div>
        <p class="info" v-if="publicAppend">仅上传新增文件，保留 {{ card.version }} 的 {{ card.files.toLocaleString() }} 个原文件，不覆盖同名文件。{{ direct ? '上传并校验后' : '管理员批准、上传并校验后' }}，全体成员可见，已挂载的 {{ card.mounts }} 个实例自动同步。</p>
        <p class="info" v-else-if="append">保留 {{ card.version }} 的 {{ card.files.toLocaleString() }} 个文件，只选新增文件。审核通过并交付后，挂载此版本的实例会在原目录自动看到新增文件，无需重启。同路径文件请先改名。</p>
        <p class="info" v-else-if="card">新版只包含本次选择的文件，请上传完整内容。旧版本和已有挂载不变。</p>
        <p class="info" v-else-if="isPublic">直接申请上传到公开库。管理员批准并完成入库后，全体成员可见。</p>
        <p class="info" v-else-if="dataset">入库后管理员可查看数据集基本信息，仅你可以挂载。以后可以申请公开。</p>
        <p class="info" v-else>入库后仅自己可见，以后也可以申请公开。</p>
        <div v-if="dataset" class="storage-choice">
          <strong>存储位置</strong>
          <div class="medai-segments" role="group" aria-label="存储位置">
            <button type="button" :aria-pressed="disk === 'hdd'" :disabled="append" @click="storage = 'hdd'; confirmed = false">HDD 机械</button>
            <button type="button" :aria-pressed="disk === 'ssd'" :disabled="append || !initial.ssd" @click="storage = 'ssd'; confirmed = false">SSD 固态</button>
          </div>
          <p v-if="!initial.ssd">SSD 暂不可用</p>
          <p v-else-if="append">追加文件保存在原版本所在硬盘。</p>
          <p v-else-if="disk === 'ssd'">可用 {{ displayBytes(available) }} · 全组共享 1 TiB{{ isPublic ? '' : '，个人私有上限 512 GiB' }}</p>
          <p v-else>适合长期保存。频繁训练、读取小文件时可选 SSD。</p>
          <p v-if="tooLarge" role="alert">SSD 可用容量不足，请减少文件或改选机械盘。</p>
        </div>
        <div class="pair">
          <label>{{ label }}名称<input v-model.trim="name" :readonly="!!card" maxlength="100" required :placeholder="'填写' + label + '名称'"></label>
          <label>版本<input v-model.trim="version" required maxlength="80" :readonly="dataset || publicAppend" placeholder="例如 v2"></label>
        </div>
        <div class="drop" :class="{ dragging }" @dragover.prevent="dragging = true" @dragleave="dragging = false"
          @drop.prevent="dragging = false; choose($event.dataTransfer.files)">
          <el-icon :size="23"><Upload /></el-icon>
          <span v-if="scanning" role="status">正在计算摘要 · {{ displayBytes(bytes) }}</span>
          <span v-else-if="selection">{{ append ? '新增' : '已选' }} {{ selection.files.length }} 个文件 · {{ displayBytes(bytes) }}</span>
          <span v-else>{{ append ? '将新增文件拖到这里' : '将文件拖到这里' }}</span>
          <div class="choices">
            <button type="button" @click="files.click()">选择文件</button>
            <button type="button" @click="folder.click()">选择文件夹</button>
          </div>
          <input ref="files" hidden type="file" multiple @change="choose(files.files); files.value = ''">
          <input ref="folder" hidden type="file" webkitdirectory multiple @change="choose(folder.files); folder.value = ''">
        </div>
        <details v-if="selection"><summary>查看文件清单 · {{ publicAppend ? '追加后' : '新版' }}共 {{ total }} 个文件，约 {{ displayBytes(bytes + (append ? card.size : 0)) }}</summary>
          <p v-for="file in selection.files.slice(0, 50)" :key="file.path">{{ file.path }} · {{ displayBytes(file.size) }}</p>
          <p v-if="selection.files.length > 50">仅显示前 50 项</p>
        </details>
        <label>申请用途<textarea v-model.trim="reason" rows="2" required maxlength="600" placeholder="简述研究用途和授权范围" /></label>
        <label class="consent"><input v-model="confirmed" type="checkbox" required>我已取得{{ isPublic ? '公开共享' : '使用' }}授权，并按要求完成脱敏</label>
        <p v-if="error" role="alert">{{ error }}</p>
        <p v-else-if="direct">管理员可直接追加。请保持传输中心页面打开，直到上传完成。</p>
        <p v-else>审批前仅提交清单，获批后在传输中心开始上传。</p>
        <footer>
          <button type="button" @click="emit('close')">取消</button>
          <button class="submit" :disabled="tooLarge || !selection || !confirmed || scanning || !name || !reason || !version">
            {{ saving ? '提交中…' : direct ? '直接追加并上传' : publicAppend ? '申请追加文件' : isPublic ? '申请公开上传' : '提交申请' }}
          </button>
        </footer>
      </fieldset>
    </form>
  </el-dialog>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { useRouter } from 'vue-router'
import { Box, Coin, Lock, Upload, View } from '@element-plus/icons-vue'
import { ElMessage } from 'element-plus'
import { displayBytes } from '@/utils/hostFormat'
import { request, scan, handOffSelection } from '../transfers/transfer'

const props = defineProps({ initial: { type: Object, required: true }, types: { type: Array, required: true } })
const emit = defineEmits(['close'])
const router = useRouter()
const { card } = props.initial
const ranges = [{ id: 'public', label: '公开' }, { id: 'private', label: '私有' }]
const kind = ref(props.initial.kind || props.types[0].id)
const dataset = computed(() => kind.value === 'datasets')
const label = computed(() => dataset.value ? '数据集' : '模型')
const visibility = ref(props.initial.visibility)
const isPublic = computed(() => visibility.value === 'public')
const append = ref(!!card)
const publicAppend = !!card && card.visibility === 'public'
const direct = publicAppend && props.initial.admin
const version = ref(publicAppend ? card.version : card ? card.nextVersion : 'v1')
const name = ref(card?.name || '')
const reason = ref('')
const confirmed = ref(false)
const dragging = ref(false)
const saving = ref(false)
const error = ref('')
const files = ref()
const folder = ref()
const bytes = ref(0)
const storage = ref(card?.storage || 'hdd')
const disk = computed(() => append.value ? card.storage : storage.value)
const available = computed(() => (isPublic.value ? props.initial.ssd?.available : props.initial.ssd?.private) ?? 0)
const tooLarge = computed(() => dataset.value && disk.value === 'ssd' &&
  (!props.initial.ssd || bytes.value + (append.value && !isPublic.value ? card.size : 0) > available.value))
const selection = shallowRef()
const total = computed(() => (selection.value?.files.length || 0) + (append.value ? card.files : 0))
const scanning = ref(false)
let controller
let disposed = false
onBeforeUnmount(() => { disposed = true; controller?.abort() })

function changeType(id) {
  if (kind.value === id) return
  kind.value = id
  version.value = 'v1'
  confirmed.value = false
  error.value = ''
}

async function choose(input) {
  if (!input?.length || saving.value) return
  const local = Array.from(input)
  controller?.abort()
  controller = new AbortController()
  const { signal } = controller
  scanning.value = true
  selection.value = undefined
  bytes.value = 0
  confirmed.value = false
  error.value = ''
  try {
    if (local.length > 100000) throw new Error('一次最多选择 100000 个文件')
    const manifest = await scan(local, n => { if (!signal.aborted) bytes.value = n }, signal)
    if (new Set(manifest.map(f => f.path)).size !== manifest.length) throw new Error('存在同路径文件，请改名后重新选择')
    selection.value = { files: manifest, local, folder: local.length > 1 || !!local[0].webkitRelativePath }
    if (!name.value) name.value = local[0].webkitRelativePath?.split('/')[0] || local[0].name.replace(/\.[^.]+$/, '')
  } catch (e) {
    if (!signal.aborted) error.value = e.message || '无法读取文件，请重新选择'
  } finally {
    if (!signal.aborted) scanning.value = false
  }
}

async function submit() {
  if (tooLarge.value || saving.value || !confirmed.value || !selection.value || scanning.value) return
  if (!publicAppend && total.value > 100000) { error.value = '新版本最多支持 100000 个文件'; return }
  if (card && !publicAppend && version.value === card.version) { error.value = '版本号已存在，请填写新版本号'; return }
  saving.value = true
  error.value = ''
  try {
    const { files, folder } = selection.value
    const job = await request('submit', {
      kind: dataset.value ? 'dataset' : 'model', name: name.value, version: version.value,
      storage: dataset.value && disk.value === 'ssd' ? 'ssd' : undefined,
      visibility: visibility.value, publicRequest: isPublic.value, resourceId: card?.resourceId,
      baseVersionId: append.value ? card.versionId : undefined, source: 'local', files, folder,
      confirmed: confirmed.value, reason: reason.value
    })
    if (disposed) return
    handOffSelection(job, selection.value)
    emit('close')
    ElMessage.success(job.state === 'waiting' ? '已预留空间，正在进入传输中心' : '申请已提交，等待管理员审批')
    await router.push({ name: 'transfers', query: { id: job.id } })
  } catch (e) {
    error.value = e.message
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.storage-choice { display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:6px; }
.storage-choice p { width:100%; margin:0; font-size:12px; color:var(--medai-muted); }
fieldset { margin: 0; padding: 0; border: 0; min-width: 0; display: grid; gap: 13px; font-size: 13px; color: var(--medai-text); }
.row, .choices, footer, .consent, strong { display: flex; align-items: center; gap: 8px; }
.row { justify-content: space-between; flex-wrap: wrap; }
.mode button { flex: 1; }
p { margin: 0; line-height: 1.6; color: var(--medai-muted); }
.info { background: color-mix(in srgb, var(--medai-primary) 8%, transparent); color: var(--medai-primary); border-radius: 9px; padding: 10px; }
.pair { display: grid; grid-template-columns: minmax(0, 1fr) 100px; gap: 10px; }
label:not(.consent) { display: grid; gap: 6px; }
input:not([type=checkbox]), textarea, footer button { width: 100%; padding: 8px 10px; border-radius: 8px; color: inherit; border: 1px solid var(--medai-input); background: var(--medai-surface); font: inherit; box-sizing: border-box; }
input:read-only:not([type=checkbox]) { background: var(--medai-secondary); }
.drop { border: 1px dashed var(--medai-primary); border-radius: 10px; display: grid; justify-items: center; gap: 7px; padding: 14px 6px; }
.drop .el-icon, .choices button { color: var(--medai-primary); }
.drop.dragging { background: var(--medai-secondary); }
.choices button { border: 0; background: transparent; }
button, summary { cursor: pointer; }
details { max-height: 135px; overflow: auto; overflow-wrap: anywhere; }
footer { justify-content: flex-end; }
footer button { width: auto; }
footer .submit { color: white; background: #2365d9; border-color: transparent; }
button:disabled { cursor: not-allowed; opacity: 0.6; }
[role=alert] { color: var(--el-color-danger); }
</style>
