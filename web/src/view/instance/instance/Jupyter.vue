<template>
  <el-button v-if="allowed" type="primary" link :disabled="row.containerStatus !== 'running'" @click="visible = true">JupyterLab</el-button>
  <el-dialog v-model="visible" append-to-body width="min(94%, 480px)" :title="'JupyterLab · ' + row.name">
    <p>需要 Python 3.11 或更新版本。首次使用请在实例终端运行 <code>python3 -m pip install --user 'jupyterlab&gt;=4,&lt;5'</code>。请选择 /data 中已有的目录。</p>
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
const allowed = computed(() => user.isSelfServiceMember && user.userInfo.ID === props.row.userId)
const visible = ref(false)
const { busy, message, connect } = useTool('Jupyter')
const directory = ref('/data')

async function change(op) {
  if (busy.value || !allowed.value) return
  const ID = props.row.ID
  if (op === 'stop' && !await ElMessageBox.confirm('将关闭此实例的所有 Jupyter 内核，未保存内容可能丢失。', '停止 JupyterLab', { confirmButtonText: '确定' }).catch(() => false)) return
  await connect(op, { ID, directory: directory.value }, () => allowed.value && ID === props.row.ID)
}
</script>

<style scoped>
p { margin: 12px 0; overflow-wrap: anywhere; }
input { display: block; width: 100%; padding: 6px; border: 1px solid var(--el-border-color); }
</style>
