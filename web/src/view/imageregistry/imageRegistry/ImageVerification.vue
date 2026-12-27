<template>
  <section v-if="report" class="image-verification" aria-label="镜像验证">
    <div>
      <el-tag size="small" :type="tag.type">{{ tag.text }}</el-tag>
      <span v-if="report.nodeId"> 节点 #{{ report.nodeId }}</span>
      <span v-if="report.checkedAt"> · {{ formatDate(report.checkedAt) }}</span>
    </div>
    <template v-if="report.status === 'passed'">
      <div>Python {{ report.python }} · CUDA {{ report.cuda }} · PyTorch {{ report.pytorch }} · MONAI {{ report.monai }}</div>
      <div>非 root 导入、CPU 计算与合成数据预处理通过，未覆盖分卡训练。</div>
    </template>
    <div v-else>{{ report.reason }}</div>
    <code v-if="report.digest || image.address">{{ report.digest || image.address }}</code>
  </section>
</template>

<script setup>
import { computed } from 'vue'
import { formatDate } from '@/utils/format'

const props = defineProps({ image: { type: Object, required: true } })
const report = computed(() => props.image.verification)
const tag = computed(() => ({
  passed: { type: 'success', text: '基础验证通过' },
  failed: { type: 'danger', text: '验证失败' },
  legacy: { type: 'info', text: '基础镜像' }
})[report.value?.status] || { type: 'warning', text: '未验证' })
</script>

<style scoped>
.image-verification {
  margin: 6px 0;
  font-size: 13px;
  line-height: 1.7;
  overflow-wrap: anywhere;
}
code {
  color: var(--el-text-color-secondary);
  user-select: all;
}
</style>
