<template>
  <el-dialog v-model="visible" title="申请公开" width="min(500px, 94vw)" append-to-body @open="reset">
    <strong>{{ name }} · {{ version.version }}</strong>
    <p>审核通过后，仅此版本的文件会复制到公开库，供全体成员只读挂载。私有原件及训练记录保持私有。</p>
    <el-form label-position="top" @submit.prevent="submit">
      <el-form-item v-for="(label, key) in fields" :key="key" :label="label" required>
        <el-input v-model="form[key]" :aria-label="label" :type="key === 'source' ? 'text' : 'textarea'"
          :placeholder="key === 'restrictions' ? '如无限制，请填写“无”' : ''" />
      </el-form-item>
      <el-button @click="visible = false">取消</el-button>
      <el-button type="primary" native-type="submit" :loading="busy" :disabled="!complete">提交审核</el-button>
    </el-form>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { applyForPublication } from '@/api/modelLibrary'

const visible = defineModel({ type: Boolean })
const props = defineProps({ name: String, version: Object })
const emit = defineEmits(['change'])
const fields = { source: '模型来源', license: '许可证或授权依据', purpose: '用途', restrictions: '使用限制' }
const form = ref({})
const busy = ref(false)
const complete = computed(() => Object.keys(fields).every(key => form.value[key]?.trim()))
function reset() {
  form.value = { source: '', license: '', purpose: '', restrictions: '' }
}
async function submit() {
  if (!complete.value || busy.value) return
  busy.value = true
  try {
    const res = await applyForPublication({ versionId: props.version.id, ...form.value })
    if (res.code !== 0) return
    visible.value = false
    ElMessage.success('公开申请已提交')
    emit('change')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
strong { overflow-wrap: anywhere; }
p { line-height: 1.6; margin: 10px 0 16px; }
</style>
