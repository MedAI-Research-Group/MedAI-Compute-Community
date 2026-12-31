<template>
  <el-dialog :model-value="true" title="移动数据集" width="min(470px, 94vw)" append-to-body :close-on-click-modal="false"
    :show-close="!busy" :close-on-press-escape="!busy" @close="emit('close')">
    <section class="storage">
      <strong>{{ card.name }}</strong>
      <label v-if="card.versions.length > 1">选择版本
        <select v-model="id" :disabled="busy">
          <option v-for="v in card.versions" :key="v.id" :value="v.id">{{ v.label }} · {{ v.storage.toUpperCase() }} · {{ displayBytes(v.size) }}</option>
        </select>
      </label>
      <div v-else>{{ version.label }} · {{ displayBytes(version.size) }}</div>
      <div class="route" v-if="!version.storageMove">
        <span>{{ version.storage.toUpperCase() }}<small>当前硬盘</small></span>
        <span aria-hidden="true">→</span>
        <span>{{ target.toUpperCase() }}<small>目标硬盘</small></span>
      </div>
      <p v-if="version.storageMove" role="status">{{ status }}<span v-if="version.storageMove === 'copying'"> · {{ displayBytes(version.copied) }} / {{ displayBytes(version.size) }}</span></p>
      <p v-else-if="target === 'ssd' && ssd">全组 SSD 可用 {{ displayBytes(ssd.available) }} / 1 TiB{{ card.visibility === 'private' ? '，个人私有上限 512 GiB' : '' }}</p>
      <div v-if="version.bindings.length">
        <b>引用实例 · {{ version.bindings.length }}</b>
        <div v-for="item in version.bindings" :key="item.id" class="binding">
          <router-link :to="{ name: 'instance', query: { name: item.name } }">{{ item.name }}</router-link>
          <span>{{ states[item.status] || item.status || '状态待核实' }}</span>
        </div>
      </div>
      <p v-else>暂无实例引用。校验通过后切换硬盘并清理原件，版本、可见范围和容器内路径保持不变。</p>
      <el-alert v-if="blocked || error || version.storageError" :title="error || blocked || version.storageError" type="warning" :closable="false" />
    </section>
    <template #footer>
      <el-button :disabled="busy" @click="emit('close')">关闭</el-button>
      <el-button v-if="!version.storageMove" type="primary" :disabled="!!blocked || busy" :loading="busy" @click="submit">确认移至 {{ target.toUpperCase() }}</el-button>
    </template>
  </el-dialog>
</template>
<script setup>
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { displayBytes } from '@/utils/hostFormat'
import { updateResource } from '@/api/resources'
const props = defineProps({ card: { type: Object, required: true }, ssd: Object })
const emit = defineEmits(['changed', 'close'])
const id = ref(props.card.versions.find(v => v.storageMove)?.id || props.card.versionId)
const version = computed(() => props.card.versions.find(v => v.id === id.value) || props.card.versions[0])
const target = computed(() => version.value.storage === 'ssd' ? 'hdd' : 'ssd')
const states = { running: '运行中', stopped: '已停止', exited: '已停止', paused: '已暂停' }
const status = computed(() => ({ queued: '等待移动', copying: '复制与校验中', cleanup: '已切换，正在清理原盘', discard: '正在清理暂存文件' }[version.value.storageMove]))
const busy = ref(false)
const error = ref('')
watch(id, () => { error.value = '' })
const blocked = computed(() => {
  const v = version.value
  if (v.bindings.length) return '请先解除以上实例的挂载。已停止的实例也会保留绑定。'
  if (v.reviewing || props.card.moving) return '请先完成审批或转私有任务。'
  if (!props.ssd) return 'SSD 暂不可用，请稍后重试。'
  if (target.value === 'ssd' && !v.storageMove) {
    if (v.size > props.ssd.available) return 'SSD 剩余容量不足，无法移入此版本。'
    if (props.card.visibility === 'private' && v.size > 512 * 2 ** 30) return '该版本超过个人 SSD 私有额度。'
  }
  return ''
})
async function submit() {
  if (busy.value || blocked.value || version.value.storageMove) return
  busy.value = true
  error.value = ''
  try {
    const res = await updateResource('datasets', { action: 'storage', id: Number(props.card.resourceId), versionId: version.value.id, storage: target.value })
    if (res.code !== 0) { error.value = res.msg || '提交失败，请刷新后重试'; return }
    ElMessage.success('移动已提交，可在资源卡片查看进度')
    emit('close')
    emit('changed')
  } catch {
    error.value = '暂时无法确认结果，请刷新资源库核对进度。'
  } finally { busy.value = false }
}
</script>
<style scoped>
.storage { display:grid; gap:12px; line-height:1.6; overflow-wrap:anywhere; }
.storage p { margin:0; }
.storage strong { font-size:16px; color:var(--medai-text); }
.route,.binding { display:flex; align-items:center; justify-content:space-between; }
.route { background:var(--medai-secondary); padding:14px 24px; border-radius:10px; font-size:18px; text-align:center; color:var(--medai-text); }
small { display:block; font-size:12px; color:var(--medai-muted); }
.binding { padding:6px 0; border-bottom:1px solid var(--medai-rule); }
.binding a { color:var(--medai-primary); }
select { margin-left:8px; padding:6px; border-radius:6px; border:1px solid var(--medai-border); color:var(--medai-text); background:var(--medai-surface); }
</style>
