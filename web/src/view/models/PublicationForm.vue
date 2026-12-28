<template>
  <el-dialog v-model="visible" title="申请公开" width="min(500px, 94vw)" append-to-body
    :show-close="!busy" :close-on-click-modal="!busy" :close-on-press-escape="!busy" @closed="emit('closed')">
    <strong>{{ name }} · {{ version.version }}</strong>
    <p>管理员审核通过后，仅所选版本的文件会复制到公开模型库，供全体成员只读挂载。原件、其他私有版本和训练记录仍仅自己可见。</p>
    <el-select v-if="versions.length > 1" v-model="versionId" aria-label="申请公开的版本" :disabled="busy">
      <el-option v-for="v in versions" :key="v.id" :value="v.id" :label="v.version" />
    </el-select>
    <ModelFiles :key="version.id" :files="version.files" :size="version.size" />
    <el-form label-position="top" @submit.prevent="submit">
      <el-form-item v-for="(label, key) in fields" :key="key" :label="label" required>
        <el-input v-model="form[key]" :disabled="busy" :aria-label="label" :type="key === 'source' ? 'text' : 'textarea'"
          :placeholder="key === 'restrictions' ? '如无限制，请填写“无”' : ''" />
      </el-form-item>
      <el-button :disabled="busy" @click="visible = false">取消</el-button>
      <el-button type="primary" native-type="submit" :loading="busy" :disabled="!complete">{{ busy ? '提交中…' : '提交审核' }}</el-button>
    </el-form>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { applyForPublication } from '@/api/modelLibrary'
import ModelFiles from './ModelFiles.vue'

const visible = ref(true)
const props = defineProps({ name: String, versions: Array })
const emit = defineEmits(['closed', 'submitted'])
const versionId = ref(props.versions[0].id)
const version = computed(() => props.versions.find(v => v.id === versionId.value))
const fields = { source: '模型来源', license: '许可证或授权依据', purpose: '用途', restrictions: '使用限制' }
const form = ref({ source: '', license: '', purpose: '', restrictions: '' })
const busy = ref(false)
const complete = computed(() => Object.keys(fields).every(key => form.value[key]?.trim()))
async function submit() {
  if (!complete.value || busy.value) return
  busy.value = true
  try {
    const res = await applyForPublication({ versionId: versionId.value, ...form.value })
    if (res.code !== 0) return
    visible.value = false
    ElMessage.success(props.name + ' · ' + version.value.version + ' 的公开申请已提交，等待管理员审核')
    emit('submitted', version.value)
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
strong { overflow-wrap: anywhere; }
p { line-height: 1.6; margin: 10px 0 16px; }
</style>
