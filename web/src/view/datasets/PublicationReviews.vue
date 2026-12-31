<template>
  <section v-if="!dialogOnly" class="reviews medai-card">
    <h2>{{ admin ? '公开审核' : '我的公开申请' }}</h2>
    <article v-for="review in reviews" :key="review.id">
      <strong>{{ review.name }} v{{ review.number }}</strong> · {{ labels[review.status] || review.status }}
      <p v-if="review.reason">{{ review.reason }}</p>
      <el-button v-if="admin && review.status !== 'publishing'" link type="primary" @click="open(review)">{{ review.status === 'failed' ? '处理发布失败' : '核验申请' }}</el-button>
    </article>
  </section>
  <el-dialog v-if="selected" v-model="show" title="公开审核" width="min(1060px, 96vw)" append-to-body destroy-on-close>
    <strong>{{ selected.name }} v{{ selected.number }}</strong>
    <p>来源 · {{ selected.source }}</p>
    <p>授权 · {{ selected.license }}</p>
    <p>用途 · {{ selected.purpose }}</p>
    <p>限制 · {{ selected.restrictions }}</p>
    <p v-if="selected.reason">{{ selected.reason }}</p>
    <p v-if="selected.moveOnPublish === false">旧申请约定保留私有原件，请驳回或终止后通知申请人重新提交。</p>
    <p v-else>发布成功后仅保留公开版本，移除所选版本的私有原件。发布前须解除该版本的实例挂载。</p>
    <FileManager v-if="selected.status === 'pending'" :key="selected.id" datasets dataset-visibility="private" :version-id="selected.versionId"
      :review-id="selected.id" :version-label="selected.name + ' v' + selected.number" :writable="false" />
    <template #footer>
      <el-input v-model="reason" aria-label="处理原因" placeholder="驳回或终止时请填写原因" />
      <div class="actions">
        <el-button type="danger" plain :disabled="!reason.trim() || busy" @click="decide(failed ? 'cancel' : 'reject')">
          {{ failed ? '终止发布' : '驳回' }}
        </el-button>
        <el-button type="primary" :disabled="selected.moveOnPublish === false" :loading="busy" @click="decide(failed ? 'retry' : 'approve')">
          {{ failed ? '重试发布' : '批准并发布' }}
        </el-button>
      </div>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { decidePublication } from '@/api/instance/datasetLibrary'
import FileManager from '@/components/fileManager/index.vue'

const props = defineProps({ reviews: Array, admin: Boolean, dialogOnly: Boolean })
const emit = defineEmits(['changed'])
const labels = { pending: '待审核', publishing: '后台发布中，可关闭页面', failed: '发布失败', approved: '已公开', rejected: '已驳回', cancelled: '已终止', removed: '公开副本已删除' }
const show = ref(false)
const busy = ref(false)
const reason = ref('')
const reviewId = ref()
const selected = computed(() => props.reviews.find(r => r.id === reviewId.value))
const failed = computed(() => selected.value.status === 'failed')

function open(review) {
  if (!props.admin || !['pending', 'failed'].includes(review.status)) return
  reviewId.value = review.id
  reason.value = ''
  show.value = true
}
defineExpose({ open })
async function decide(action) {
  if (busy.value) return
  busy.value = true
  try {
    const result = await decidePublication({ id: selected.value.id, action, reason: reason.value.trim(), background: ['approve', 'retry'].includes(action) || undefined })
    if (result.code === 0) ElMessage.success(result.data?.status === 'publishing' ? '已提交后台发布，可关闭页面' : '已处理公开申请')
    show.value = false
    emit('changed')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.reviews { padding: 16px 18px; overflow-wrap: anywhere; }
h2 { font-size: 16px; margin: 0 0 10px; }
article + article { border-top: 1px solid var(--medai-border); padding-top: 10px; margin-top: 10px; }
p { color: var(--medai-muted); overflow-wrap: anywhere; }
.actions { margin-top: 10px; }
</style>
