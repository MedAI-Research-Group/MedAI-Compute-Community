<template>
  <el-drawer v-model="visible" title="审核公开申请" size="min(650px, 100vw)" append-to-body @open="load">
    <el-button :loading="loading" :disabled="!!busyId" @click="load">刷新申请</el-button>
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <el-empty v-else-if="!loading && !displayed.length" :description="reviewId ? '该申请已处理或不存在' : '暂无公开申请'" />
    <article v-for="item in displayed" :key="item.id">
      <h3>{{ item.name }} · {{ item.version }} <ReviewStatus :status="item.status" /></h3>
      <p v-if="item.source">来源&emsp;{{ item.source }}</p>
      <p v-if="item.license">许可证或授权依据&emsp;{{ item.license }}</p>
      <p v-if="item.purpose">用途&emsp;{{ item.purpose }}</p>
      <p v-if="item.restrictions">限制&emsp;{{ item.restrictions }}</p>
      <p v-if="item.reason">原因&emsp;{{ item.reason }}</p>
      <p v-if="['pending', 'failed'].includes(item.status)">{{ item.moveOnPublish === false
        ? '旧申请约定保留私有原件，请驳回或终止后通知申请人重新提交。'
        : '发布成功后仅保留公开版本，移除所选版本的私有原件。发布前须解除该版本的实例挂载。' }}</p>
      <ModelFiles v-if="item.status === 'pending' && item.files?.length" :files="item.files" :size="item.size"
        :review-id="busyId !== item.id ? item.id : undefined" />
      <p v-else>模型文件 · <template v-if="item.fileCount">{{ item.fileCount }} 个文件 · </template>{{ displayBytes(item.size) }}</p>
      <p v-if="busyId === item.id" role="status">{{ progress }}</p>
      <div v-else-if="item.status === 'publishing'" class="progress">
        <p role="status">{{ stages[item.stage] || '正在后台发布' }}，可以关闭页面。</p>
        <p>已复制 {{ displayBytes(item.copied || 0) }} / {{ displayBytes(item.size) }}</p>
        <el-progress :percentage="item.size ? Math.min(100, Math.floor((item.copied || 0) * 100 / item.size)) : 0"
          aria-label="模型复制进度" />
      </div>
      <template v-else-if="item.status === 'pending'">
        <p>展开清单可下载核验文件，审核结束后访问权限收回。</p>
        <el-button type="primary" :disabled="!!busyId || loading || item.moveOnPublish === false" @click="decide(item, 'approve')">批准公开</el-button>
        <el-button :disabled="!!busyId || loading" @click="decide(item, 'reject')">驳回</el-button>
      </template>
      <template v-else-if="item.status === 'failed'">
        <el-button type="primary" :disabled="!!busyId || loading || item.moveOnPublish === false" @click="decide(item, 'retry')">重试发布</el-button>
        <el-button :disabled="!!busyId || loading" @click="decide(item, 'terminate')">终止发布</el-button>
      </template>
    </article>
  </el-drawer>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { decideModelReview, listModelReviews } from '@/api/modelLibrary'
import { displayBytes } from '@/utils/hostFormat'
import ModelFiles from './ModelFiles.vue'
import ReviewStatus from './ReviewStatus.vue'

const visible = defineModel({ type: Boolean })
const props = defineProps({ reviewId: Number })
const emit = defineEmits(['change'])
const reviews = ref([])
const displayed = computed(() => props.reviewId
  ? reviews.value.filter(item => item.id === props.reviewId && ['pending', 'failed'].includes(item.status))
  : reviews.value)
const loading = ref(false)
const error = ref('')
const busyId = ref()
const progress = ref('')
const stages = {
  queued: '等待后台发布', checking: '正在检查公开库配额', source: '正在校验私有原件',
  copying: '正在复制模型', verifying: '正在校验公开副本', permissions: '正在设置只读权限', registering: '正在登记公开版本'
}

let timer
let disposed = false
onBeforeUnmount(() => {
  disposed = true
  clearTimeout(timer)
})

function scheduleRefresh() {
  clearTimeout(timer)
  if (!disposed && !props.reviewId && reviews.value.some(item => item.status === 'publishing')) {
    timer = setTimeout(load, 3000)
  }
}

async function load() {
  if (loading.value) return
  clearTimeout(timer)
  loading.value = true
  error.value = ''
  try {
    const res = await listModelReviews()
    if (res.code !== 0) {
      error.value = res.msg || '读取申请失败'
      return
    }
    const active = new Set(reviews.value.filter(item => item.status === 'publishing').map(item => item.id))
    reviews.value = res.data || []
    if (reviews.value.some(item => active.has(item.id) && item.status !== 'publishing')) emit('change')
  } catch {
    error.value = '读取申请失败，请刷新申请查看最新状态'
  } finally {
    loading.value = false
    scheduleRefresh()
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
    const ok = await ElMessageBox.confirm('将「' + target + '」转为公开供全体成员使用。发布成功后移除私有原件，仅计入公开库配额。', '确认发布', {
      confirmButtonText: '确认发布', cancelButtonText: '取消'
    }).catch(() => false)
    if (!ok) return
  }
  busyId.value = item.id
  clearTimeout(timer)
  const background = action === 'approve' || action === 'retry'
  progress.value = background ? '正在提交后台发布任务…' : '正在保存审核结果…'
  try {
    const res = await decideModelReview({ id: item.id, action, reason, background })
    if (res.code === 0) {
      ElMessage.success(background ? '已提交后台发布，可以关闭页面' : '审核操作已提交')
      item.files = undefined
      if (props.reviewId) {
        visible.value = false
        emit('change')
        return
      }
      if (background) item.status = 'publishing'
      else emit('change')
    }
  } finally {
    if (!props.reviewId || visible.value) await load()
    busyId.value = undefined
  }
}
</script>

<style scoped>
article { margin-top: 16px; padding: 16px; overflow-wrap: anywhere; border: 1px solid var(--el-border-color-light); border-radius: 12px; }
h3 { margin: 0 0 12px; }
p { margin: 6px 0; line-height: 1.6; white-space: pre-wrap; }
.progress { margin-top: 12px; color: var(--el-text-color-regular); }
</style>
