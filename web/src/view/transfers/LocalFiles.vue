<template>
  <div>
    <label v-if="folder !== true || multiple">选择文件<input type="file" :multiple="multiple" @change="pick($event, false)"></label>
    <label v-if="folder !== false">选择文件夹<input type="file" webkitdirectory @change="pick($event, true)"></label>
    <p v-if="scanning" role="status">正在计算摘要 · {{ displayBytes(bytes) }}</p>
    <p v-if="error" role="alert">{{ error }}</p>
  </div>
</template>

<script setup>
import { onUnmounted, ref } from 'vue'
import { displayBytes } from '@/utils/hostFormat'
import { scan } from './transfer'

defineProps({ folder: { type: Boolean, default: undefined }, multiple: Boolean })
const emit = defineEmits(['select'])
const scanning = ref(false)
const bytes = ref(0)
const error = ref('')
let controller
onUnmounted(() => controller?.abort())

async function pick(event, folder) {
  controller?.abort()
  controller = new AbortController()
  const { signal } = controller
  const local = Array.from(event.target.files)
  event.target.value = ''
  emit('select', null)
  bytes.value = 0
  scanning.value = true
  error.value = ''
  try {
    const files = await scan(local, value => { bytes.value = value }, signal)
    emit('select', { local, files, folder: folder || files.length > 1 })
  } catch {
    if (!signal.aborted) error.value = '读取失败，请重新选择文件'
  } finally {
    if (!signal.aborted) scanning.value = false
  }
}
</script>
