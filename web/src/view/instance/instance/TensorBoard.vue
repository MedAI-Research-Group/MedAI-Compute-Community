<template>
  <div v-if="user.canUsePersonalTools">
    <label>事件目录<input v-model="directory" :disabled="busy" /></label>
    <p>请选择本批次独用的目录，只读取直属事件文件。切换目录或批次会停止该实例原有的 TensorBoard。</p>
    <el-button type="primary" link :disabled="busy" @click="change('open')">打开或重连 TensorBoard</el-button>
    <el-button link :disabled="busy" @click="change('stop')">停止 TensorBoard</el-button>
    <p role="status">{{ message }}</p>
  </div>
</template>

<script setup>
import { ref } from 'vue'
import { useUserStore } from '@/pinia'
import { useTool } from './useTool'

const props = defineProps({ row: { type: Object, required: true } })
const user = useUserStore()
const owner = user.userInfo.ID
const directory = ref('/data/medai-' + props.row.run + '.events')
const { busy, message, connect } = useTool('TensorBoard')
function change(op) {
  const { instanceId: ID, run } = props.row
  connect(op, { ID, run, directory: directory.value }, () =>
    user.canUsePersonalTools && owner === user.userInfo.ID && run === props.row.run)
}
</script>

<style scoped>
input { width: 100%; box-sizing: border-box; padding: 6px; color: inherit; background: var(--el-bg-color); border: 1px solid var(--el-border-color); }
</style>
