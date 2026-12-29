<template>
  <section class="task-list">
    <div class="row filters">
      <div class="medai-segments" role="group" aria-label="任务进度">
        <button v-for="(label, key) in groups" :key="key" type="button" :aria-pressed="group === key"
          @click="group = key; state = ''">{{ label }}</button>
      </div>
      <input v-model.trim="search" type="search" placeholder="搜索任务名称" aria-label="搜索任务名称">
      <select v-model="state" @change="group = ''" aria-label="按状态筛选">
        <option value="">全部状态</option>
        <option v-for="(name, key) in states" :key="key" :value="key">{{ name }}</option>
      </select>
      <select v-if="admin" v-model="view" aria-label="审批视图">
        <option value="all">全部任务</option><option value="pending">待我审批</option><option value="reviewed">已处理</option>
      </select>
    </div>
    <article v-for="item in filtered.slice(0, limit)" :key="item.id" class="row task medai-card">
      <span class="medai-tile" :class="{ mint: item.state === 'done', violet: item.state === 'pending' }" aria-hidden="true">
        <el-icon><CircleCheck v-if="item.state === 'done'" /><Clock v-else-if="item.state === 'pending'" /><Upload v-else /></el-icon>
      </span>
      <div class="summary">
        <strong>{{ item.name }}</strong>
        <div class="hint">
          <template v-if="item.publication">{{ publicationRoute(item) }} · {{ item.version }}</template>
          <template v-else>#{{ item.id }} · {{ sources[item.source] }} → {{ kinds[item.kind] }} {{ item.version }}</template>
          <span v-if="admin"> · {{ item.owner || '#' + item.ownerId }}</span>
        </div>
      </div>
      <PublicationProgress v-if="item.publication" :item="item" />
      <div v-else class="progress">
        <progress :value="progressValue(item)" max="1" />
        <small v-if="item.state === 'preparing'">{{ item.ownerId === actor ? '打开详情，复制 SSH 命令' : '等待申请人提交清单' }}</small>
        <small v-else-if="item.state === 'pending'">尚未传输</small>
        <small v-else-if="item.state === 'waiting' && item.kind === 'workspace' && !item.approvedBy">{{ item.ownerId === actor ? '打开详情开始上传' : '等待本人上传' }}</small>
        <small v-else-if="item.state === 'waiting' && item.source === 'local'">{{ item.ownerId === actor ? '已批准，打开详情开始上传' : '已批准，等待申请人上传' }}</small>
        <small v-else>{{ displayBytes(item.received || 0) }} / {{ displayBytes(item.size) }}</small>
        <small v-if="item.timing" class="timing">{{ item.timing }}</small>
      </div>
      <span class="status" :class="item.state">{{ states[item.state] }}</span>
      <button v-if="item.ownerId === actor && ['preparing', 'pending'].includes(item.state)" :disabled="busy" @click="$emit('withdraw', item)">撤回</button>
      <button @click="$emit('detail', item.id, item.publication)">详情</button>
    </article>
    <button v-if="filtered.length > limit" @click="limit += 50">加载更多任务</button>
    <div v-if="!filtered.length" class="empty">
      <h3>{{ jobs.length ? '没有符合条件的任务' : '暂无传输任务' }}</h3>
      <p class="hint">{{ jobs.length ? '请检查名称和筛选条件' : '新建传输，选择本地上传、SSH 直传、工作目录或已授权的服务器来源。' }}</p>
    </div>
  </section>
</template>
<script setup>
import { CircleCheck, Clock, Upload } from '@element-plus/icons-vue'
import { computed, ref, watch } from 'vue'
import { displayBytes } from '@/utils/hostFormat'
import { kinds, sources, states, progressValue, publicationRoute } from './transfer'
import PublicationProgress from './PublicationProgress.vue'

const props = defineProps({ jobs: Array, actor: Number, admin: Boolean, busy: Boolean })
defineEmits(['withdraw', 'detail'])
const groups = { '': '全部', active: '进行中', pending: '待审批', done: '已完成' }
const group = ref('')
const search = ref('')
const state = ref('')
const view = ref('all')
const limit = ref(50)
watch([search, state, view, group], () => { limit.value = 50 })
const filtered = computed(() => props.jobs.filter(j =>
  (!search.value || j.name.toLowerCase().includes(search.value.toLowerCase())) &&
  (!group.value || (group.value === 'active' ? ['preparing', 'waiting', 'running', 'verifying', 'paused'].includes(j.state) : j.state === group.value)) &&
  (!state.value || j.state === state.value) &&
  (view.value === 'all' || (view.value === 'pending' ? j.state === 'pending' : j.publication || j.approvedBy || j.state === 'rejected'))))
</script>
