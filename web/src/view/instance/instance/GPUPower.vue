<template>
  <el-dialog v-model="visible" :title="'确认' + action" append-to-body destroy-on-close
    width="min(460px, 94vw)" @close="finish(null)">
    <template v-if="row">
      <p>{{ row.name }} · 申请 {{ row.spec.gpuCount }} 张显卡</p>
      <p v-if="plan.publicGPUs || plan.borrowedGPUs">公共卡 {{ plan.publicGPUs }} 张 · 借用贡献卡 {{ plan.borrowedGPUs }} 张</p>
      <template v-if="row.containerStatus === 'running'">
        <p>重启会中断正在运行的任务。</p>
        <SwitchSpec :row="row" keep-spec @refresh="changed" />
        <BorrowConsent v-if="plan.borrowedGPUs" v-model="allowBorrow" :count="plan.borrowedGPUs" :pool="{ managed: true }" />
      </template>
      <GPUChooser v-else v-model="choices" v-model:allow-borrow="allowBorrow" :instance-id="row.ID"
        :count="row.spec.gpuCount" :borrow-count="plan.borrowedGPUs" />
    </template>
    <template #footer>
      <el-button @click="finish(null)">取消</el-button>
      <el-button type="primary" :disabled="choices && choices.length !== row.spec.gpuCount" @click="confirm">确认{{ action }}</el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { onBeforeUnmount, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { restartContainer, startContainer } from '@/api/instance/instance'
import BorrowConsent from './BorrowConsent.vue'
import GPUChooser from './GPUChooser.vue'
import SwitchSpec from './SwitchSpec.vue'

const emit = defineEmits(['refresh'])
const visible = ref(false)
const row = ref()
const action = ref('')
const choices = ref()
const allowBorrow = ref(false)
const plan = ref({})
let resolve
async function open(target, label) {
  if (resolve) return null
  const request = label === '启动' ? startContainer : restartContainer
  const preview = await request({ ID: target.ID, preview: true })
  if (preview.code !== 0) {
    ElMessage.warning(preview.msg)
    return null
  }
  if (resolve) return null
  row.value = target
  action.value = label
  plan.value = preview.data
  choices.value = undefined
  allowBorrow.value = false
  visible.value = true
  return new Promise(done => { resolve = done })
}
function finish(params) {
  resolve?.(params)
  resolve = undefined
  visible.value = false
}
function changed() {
  finish(null)
  emit('refresh', row.value)
}
function confirm() {
  finish({
    allowBorrow: allowBorrow.value,
    borrowToken: allowBorrow.value ? plan.value.borrowToken : undefined,
    gpuChoices: choices.value ? JSON.stringify(choices.value) : undefined
  })
}
onBeforeUnmount(() => finish(null))
defineExpose({ open })
</script>
