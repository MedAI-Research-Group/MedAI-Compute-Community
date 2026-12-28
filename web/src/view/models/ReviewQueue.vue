<template>
  <el-drawer v-model="visible" title="审核公开申请" size="min(650px, 100vw)" append-to-body @open="load">
    <el-button :loading="loading" :disabled="!!busyId" @click="load">刷新申请</el-button>
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <el-empty v-else-if="!loading && !reviews.length" description="暂无公开申请" />
    <article v-for="item in reviews" :key="item.id">
      <h3>{{ item.name }} · {{ item.version }} <ReviewStatus :status="item.status" /></h3>
      <p v-if="item.source">来源&emsp;{{ item.source }}</p>
      <p v-if="item.license">许可证或授权依据&emsp;{{ item.license }}</p>
      <p v-if="item.purpose">用途&emsp;{{ item.purpose }}</p>
      <p v-if="item.restrictions">限制&emsp;{{ item.restrictions }}</p>
      <p v-if="item.reason">原因&emsp;{{ item.reason }}</p>
      <ModelFiles :files="item.files" :size="item.size" :review-id="item.status === 'pending' && busyId !== item.id ? item.id : undefined" />
      <p v-if="busyId === item.id" role="status">{{ progress }}</p>
      <template v-else-if="item.status === 'pending'">
        <p>展开清单可下载核验文件，审核结束后访问权限收回。</p>
        <el-button type="primary" :disabled="!!busyId || loading" @click="decide(item, 'approve')">批准公开</el-button>
        <el-button :disabled="!!busyId || loading" @click="decide(item, 'reject')">驳回</el-button>
      </template>
      <template v-else-if="['failed', 'publishing'].includes(item.status)">
        <el-button type="primary" :disabled="!!busyId || loading" @click="decide(item, 'retry')">重试发布</el-button>
        <el-button :disabled="!!busyId || loading" @click="decide(item, 'terminate')">终止发布</el-button>
      </template>
    </article>
  </el-drawer>
</template>

<script setup>
import { ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { decideModelReview, listModelReviews } from '@/api/modelLibrary'
import ModelFiles from './ModelFiles.vue'
import ReviewStatus from './ReviewStatus.vue'

const visible = defineModel({ type: Boolean })
const emit = defineEmits(['change'])
const reviews = ref([])
const loading = ref(false)
const error = ref('')
const busyId = ref()
const progress = ref('')

async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  reviews.value = []
  try {
    const res = await listModelReviews()
    if (res.code === 0) reviews.value = res.data || []
    else error.value = res.msg || '读取申请失败'
  } finally {
    loading.value = false
  }
}

async function decide(item, action) {
  const target = item.name + ' · ' + item.version
  let reason = ''
  if (action === 'reject' || action === 'terminate') {
    const title = action === 'reject' ? '驳回申请' : '终止发布'
    const input = await ElMessageBox.prompt(target, title, {
      inputPlaceholder: '填写原因', inputType: 'textarea', inputPattern: /\S/, inputErrorMessage: '请填写原因',
      confirmButtonText: title, cancelButtonText: '取消'
    }).catch(() => null)
    if (!input) return
    reason = input.value.trim()
  } else {
    const ok = await ElMessageBox.confirm('将独立发布「' + target + '」供全体成员使用，并计入公开库配额。', '确认发布', {
      confirmButtonText: '确认发布', cancelButtonText: '取消'
    }).catch(() => false)
    if (!ok) return
  }
  busyId.value = item.id
  progress.value = action === 'approve' || action === 'retry' ? '正在发布公开副本，文件较大时请耐心等待。' : '正在保存审核结果…'
  try {
    const res = await decideModelReview({ id: item.id, action, reason })
    if (res.code === 0) ElMessage.success('审核操作已提交')
    await load()
    emit('change')
  } finally {
    busyId.value = undefined
  }
}
</script>

<style scoped>
article { margin-top: 16px; padding: 16px; overflow-wrap: anywhere; border: 1px solid var(--el-border-color-light); border-radius: 12px; }
h3 { margin: 0 0 12px; }
p { margin: 6px 0; line-height: 1.6; white-space: pre-wrap; }
</style>
