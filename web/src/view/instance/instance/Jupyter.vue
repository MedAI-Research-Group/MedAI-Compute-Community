<template>
  <template v-if="allowed">
    <el-button type="primary" link data-keep-open :loading="busy" :disabled="disabled" @click="quickLab">打开 JupyterLab</el-button>
    <el-button type="primary" link data-keep-open :loading="board.busy.value" :disabled="disabled" @click="quickBoard">打开 TensorBoard</el-button>
    <el-button link :disabled="disabled" @click="visible = true">JupyterLab 设置</el-button>
    <small v-if="plain && !disabled" class="notice">HTTP 明文连接，仅限可信网络使用</small>
    <span v-if="!visible && feedback" role="status" class="feedback">{{ feedback }}</span>
  </template>
  <el-dialog v-model="visible" append-to-body width="min(94%, 480px)" :title="'JupyterLab · ' + row.name">
    <p>请选择 /data 中已有的目录。快捷入口默认打开 /data。</p>
    <label>笔记本目录<input v-model="directory" :disabled="busy" /></label>
    <p>重连会复用当前服务。更换目录前请保存笔记本并停止服务。关闭标签页不会关闭内核。</p>
    <p role="status">{{ message }}</p>
    <el-button type="primary" :disabled="busy" @click="change('open')">打开或重连</el-button>
    <el-button :disabled="busy" @click="change('stop')">停止服务</el-button>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ElMessageBox } from 'element-plus'
import { useUserStore } from '@/pinia'
import { useTool } from './useTool'

const props = defineProps({ row: { type: Object, required: true } })
const user = useUserStore()
const allowed = computed(() => user.canUsePersonalTools && user.userInfo.ID === props.row.userId)
const visible = ref(false)
const { busy, message, connect } = useTool('Jupyter')
const board = useTool('TensorBoard')
const plain = location.protocol === 'http:'
const disabled = computed(() => props.row.containerStatus !== 'running')
const last = ref('')
const feedback = computed(() => last.value === 'board' ? board.message.value : message.value)
const directory = ref('/data')

function quickLab() {
  last.value = 'lab'
  const ID = props.row.ID
  connect('open', { ID, directory: '/data' }, () => allowed.value && ID === props.row.ID && !disabled.value)
}

function quickBoard() {
  last.value = 'board'
  const ID = props.row.ID
  board.connect('open', { ID, run: 'latest' }, () => allowed.value && ID === props.row.ID && !disabled.value)
}

async function change(op) {
  last.value = 'lab'
  if (busy.value || !allowed.value) return
  const ID = props.row.ID
  if (op === 'stop' && !await ElMessageBox.confirm('将关闭此实例的所有 Jupyter 内核，未保存内容可能丢失。', '停止 JupyterLab', { confirmButtonText: '确定' }).catch(() => false)) return
  await connect(op, { ID, directory: directory.value }, () => allowed.value && ID === props.row.ID)
}
</script>

<style scoped>
.notice { color: var(--el-color-warning-dark-2); }
.feedback { flex-basis: 100%; font-size: 13px; overflow-wrap: anywhere; }
p { margin: 12px 0; overflow-wrap: anywhere; }
input { display: block; width: 100%; padding: 6px; border: 1px solid var(--el-border-color); }
</style>
