<template>
  <button v-if="!headless" class="inbox" type="button" @click="open()">
    <el-icon><Checked /></el-icon>资源审批
    <span v-if="error" title="审批列表读取失败">!</span>
    <span v-else-if="items.length" :aria-label="items.length + ' 项待处理'">{{ items.length }}</span>
  </button>
  <el-drawer v-model="visible" title="资源审批" size="min(620px, 100vw)" append-to-body>
    <div class="toolbar">
      <div class="medai-segments" role="group" aria-label="审批类型">
        <button v-for="(label, key) in types" :key="key" type="button" :aria-pressed="kind === key"
          @click="kind = key">{{ label }}</button>
      </div>
      <el-button :icon="RefreshRight" :loading="loading" aria-label="刷新审批" @click="refresh" />
    </div>
    <p v-if="error" role="alert">审批列表读取失败，请刷新重试。</p>
    <p v-else-if="loading && !items.length" role="status">正在读取申请…</p>
    <div v-else-if="!filtered.length" class="empty">
      <el-icon><CircleCheck /></el-icon>
      <strong>暂无待处理的申请</strong>
      <p>成员提交公开申请或需要审批的传输任务后，会显示在这里。</p>
    </div>
    <article v-for="item in filtered" v-else :key="item.kind + ':' + item.id">
      <div>
        <small>{{ types[item.kind] }} · {{ item.status === 'failed' ? '发布失败' : '待审批' }}</small>
        <h3>{{ item.name }} <span>{{ item.version }}</span></h3>
        <p>{{ item.owner }} · {{ localDateTime(item.submitted) }}</p>
      </div>
      <el-button type="primary" plain :disabled="loading || opening" @click="inspect(item)">
        {{ item.status === 'failed' ? '处理失败' : '去审批' }}
      </el-button>
    </article>
  </el-drawer>
  <PublicationReviews ref="datasetDialog" admin dialog-only :reviews="reviews" @changed="changed" />
  <ReviewQueue v-if="modelId" v-model="modelOpen" :review-id="modelId" @change="changed" />
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Checked, CircleCheck, RefreshRight } from '@element-plus/icons-vue'
import { ElMessage } from 'element-plus'
import { getResourceApprovals } from '@/api/resources'
import { getDatasetLibrary } from '@/api/instance/datasetLibrary'
import { localDateTime } from '@/utils/hostFormat'
import PublicationReviews from '../datasets/PublicationReviews.vue'
import ReviewQueue from '../models/ReviewQueue.vue'

const types = { '': '全部', dataset: '数据集公开', model: '模型公开', transfer: '上传与传输' }
const route = useRoute()
const router = useRouter()
const emit = defineEmits(['changed'])
const props = defineProps({ headless: Boolean })
const visible = ref(!props.headless && route.query.approvals === '1')
const items = defineModel('items', { type: Array, default: () => [] })
const kind = ref('')
const filtered = computed(() => items.value.filter(item => !kind.value || item.kind === kind.value))
const loading = ref(false)
const error = ref(false)
const opening = ref(false)
const datasetDialog = ref()
const reviews = shallowRef([])
const modelOpen = ref(false)
const modelId = ref()
const controller = new AbortController()
const { signal } = controller

async function refresh() {
  if (props.headless) return
  if (loading.value) return
  loading.value = true
  try {
    const result = await getResourceApprovals(signal)
    if (result.code !== 0 || !Array.isArray(result.data)) throw new Error()
    items.value = result.data
    error.value = false
  } catch {
    if (!signal.aborted) {
      items.value = []
      error.value = true
    }
  } finally {
    loading.value = false
  }
}
function open(type = '') {
  kind.value = type
  visible.value = true
  refresh()
}
function changed() {
  refresh()
  emit('changed')
}
async function inspect(item) {
  if (opening.value) return
  if (item.kind === 'transfer') {
    return router.push({ name: 'transfers', query: { id: item.id, from: 'approvals' } })
  }
  if (item.kind === 'model') {
    modelId.value = item.id
    await nextTick()
    modelOpen.value = true
    return
  }
  opening.value = true
  try {
    const result = await getDatasetLibrary('public', signal)
    if (result.code !== 0) throw new Error()
    const review = result.data.reviews?.find(r => r.id === item.id && ['pending', 'failed'].includes(r.status))
    if (!review) {
      ElMessage.info('该申请已处理或不存在')
      changed()
      return
    }
    reviews.value = [review]
    await nextTick()
    datasetDialog.value?.open(review)
  } catch {
    if (!signal.aborted) ElMessage.error('读取公开申请失败，请刷新重试')
  } finally {
    opening.value = false
  }
}
watch(modelOpen, value => { if (!value) modelId.value = undefined })
watch(visible, value => {
  if (!value && route.query.approvals) router.replace({ name: 'resources' })
})
onMounted(refresh)
onBeforeUnmount(() => controller.abort())
defineExpose({ inspect, refresh })
</script>

<style scoped>
.inbox { display: inline-flex; align-items: center; gap: 7px; padding: 8px 12px; cursor: pointer; border-radius: 8px;
  font-weight: 600; color: var(--medai-primary); background: var(--medai-surface); border: 1px solid var(--medai-input); }
.inbox:hover { background: var(--medai-secondary); }
.inbox span { border-radius: 10px; padding: 1px 6px; background: #c32d3b; color: white; font-size: 12px; }
.toolbar, article { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.toolbar, .medai-segments { flex-wrap: wrap; }
.toolbar { padding-bottom: 16px; }
article { border-top: 1px solid var(--medai-border); padding: 18px 0; overflow-wrap: anywhere; }
h3 { margin: 7px 0; font-size: 16px; }
small { color: var(--medai-primary); font-weight: 600; }
h3 span, p { margin: 0; color: var(--medai-muted); font-size: 13px; font-weight: 400; }
.empty { display: grid; justify-items: center; gap: 10px; padding: 54px 12px; text-align: center; }
.empty .el-icon { font-size: 32px; color: var(--medai-success); }
</style>
