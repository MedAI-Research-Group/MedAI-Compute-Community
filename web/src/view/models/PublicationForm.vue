<template>
  <el-dialog v-model="visible" title="申请公开" width="min(500px, 94vw)" append-to-body
    :show-close="!busy" :close-on-click-modal="!busy" :close-on-press-escape="!busy" @closed="emit('closed')">
    <strong>{{ name }} · {{ version.version }}</strong>
    <p>管理员可核验所选版本的文件。审核通过后，公开副本可供全体成员只读挂载，私有原件和训练记录保持私有。</p>
    <el-select v-if="versions.length > 1" v-model="versionId" aria-label="申请公开的版本" :disabled="busy">
      <el-option v-for="v in versions" :key="v.id" :value="v.id" :label="v.version" />
    </el-select>
    <ModelFiles :key="version.id" :files="version.files" :size="version.size" />
    <template #footer>
      <el-button :disabled="busy" @click="visible = false">取消</el-button>
      <el-button type="primary" :loading="busy" @click="emit('submit', version)">{{ busy ? '提交中…' : '提交审核' }}</el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import ModelFiles from './ModelFiles.vue'

const visible = ref(true)
const props = defineProps({ name: String, versions: Array, busy: Boolean })
const emit = defineEmits(['closed', 'submit'])
const versionId = ref(props.versions[0].id)
const version = computed(() => props.versions.find(v => v.id === versionId.value))
</script>

<style scoped>
strong { overflow-wrap: anywhere; }
p { line-height: 1.6; margin: 10px 0 16px; }
</style>
