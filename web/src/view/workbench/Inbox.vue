<template>
  <section class="tasks" :class="{ compact }" aria-label="工作待办">
    <header v-if="!compact" class="line">
      <div><h1 class="medai-page-title">待办中心</h1><p>按提交时间处理申请，跟进需要你继续操作的任务。</p></div>
      <el-button :icon="RefreshRight" :loading="tasks.busy" @click="tasks.refresh">刷新</el-button>
    </header>
    <div class="medai-card board">
      <div v-if="compact" class="line heading">
        <h2>{{ user.isAdmin ? '今日待办' : '我的待办' }} <span v-if="tasks.count">{{ tasks.count }}</span></h2>
        <router-link :to="{ name: 'inbox' }">全部待办 →</router-link>
      </div>
      <div v-else class="line filters">
        <div class="medai-segments" role="group" aria-label="待办分类">
          <button v-for="(label, key) in availableTabs" :key="key" :aria-pressed="tab === key"
            @click="select(key)">{{ label }} <span>{{ counts[key] }}</span></button>
        </div>
        <select v-model="kind" aria-label="按事项类型筛选">
          <option value="">全部类型</option>
          <option v-for="(label, key) in kinds" :key="key" :value="key">{{ label }}</option>
        </select>
      </div>
      <div v-if="tasks.errors.length" class="warning">
        {{ tasks.errors.join('、') }}暂不可用，已显示其他来源。
        <button @click="tasks.refresh">重试</button>
      </div>
      <div v-for="item in visible" :key="taskKey(item)" class="task-row">
        <span class="tile" :class="item.kind"><el-icon><component :is="icons[item.kind]" /></el-icon></span>
        <div class="identity">
          <strong :title="item.name">{{ item.name }} <small v-if="item.version">{{ item.version }}</small></strong>
          <p>{{ kinds[item.kind] }} · {{ item.owner }} · #{{ item.id }}</p>
        </div>
        <time v-if="item.submitted" :datetime="item.submitted">{{ localDateTime(item.submitted) }}</time>
        <span class="status" :class="{ danger: item.status === 'failed', mine: item.group === 'mine' }">{{ item.state }}</span>
        <button class="act" :aria-label="item.action + ' ' + item.name" @click="inspect(item)">{{ item.action }} <span>→</span></button>
      </div>
      <p v-if="!visible.length && !tasks.errors.length" class="empty">
        {{ tasks.busy ? '正在读取待办…' : compact ? '暂无需要处理的事项' : tab === 'mine' ? '暂无符合条件的申请' : '暂无符合条件的待办' }}
      </p>
      <button v-if="!compact && filtered.length > limit" class="load" @click="limit += 30">加载更多</button>
      <div v-if="compact && !tasks.count && !tasks.busy" class="quick">
        <router-link v-if="user.isAdmin" :to="{ name: 'inbox', query: { tab: 'review' } }">查看审批</router-link>
        <router-link :to="{ name: 'inbox', query: { tab: 'mine' } }">我的申请</router-link>
        <router-link :to="{ name: 'capacity' }">查看算力与配额</router-link>
      </div>
    </div>
    <ResourceApprovals v-if="user.isAdmin" ref="resources" headless @changed="tasks.refresh" />
    <GPUGrant ref="grant" headless @changed="tasks.refresh" />
  </section>
</template>

<script setup>
import { computed, inject, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Box, Coin, Cpu, RefreshRight, Upload } from '@element-plus/icons-vue'
import { useUserStore } from '@/pinia/modules/user'
import { localDateTime } from '@/utils/hostFormat'
import GPUGrant from '../instance/instance/GPUGrant.vue'
import ResourceApprovals from '../resources/ResourceApprovals.vue'
import { taskContext } from './useTasks'
import { kinds, tabs, taskKey } from './tasks'

const props = defineProps({ compact: Boolean })
const user = useUserStore()
const tasks = inject(taskContext)
const route = useRoute()
const router = useRouter()
const resources = ref()
const grant = ref()
const kind = ref('')
const limit = ref(30)
const icons = { dataset: Coin, model: Box, transfer: Upload, grant: Cpu }
const counts = computed(() => Object.fromEntries(Object.keys(tabs).map(key => [key, tasks.items.filter(item => item.group === key).length])))
const availableTabs = computed(() => user.isAdmin || counts.value.review ? tabs : { action: tabs.action, mine: tabs.mine })
const tab = computed(() => Object.hasOwn(availableTabs.value, route.query.tab) ? route.query.tab
  : counts.value.review ? 'review' : counts.value.action ? 'action' : user.isAdmin ? 'review' : 'mine')
const filtered = computed(() => tasks.items.filter(item => props.compact ? item.group !== 'mine'
  : item.group === tab.value && (!kind.value || kind.value === item.kind)))
const visible = computed(() => filtered.value.slice(0, props.compact ? 3 : limit.value))
watch([tab, kind], () => { limit.value = 30 })
function select(key) {
  kind.value = ''
  router.replace({ name: 'inbox', query: { tab: key } })
}
function inspect(item) {
  if (item.kind === 'grant') return grant.value.open(0, item.id)
  if (item.kind === 'transfer') {
    return router.push({ name: 'transfers', query: { id: item.id, from: 'inbox', tab: item.group } })
  }
  if (item.group === 'mine') {
    return router.push({ name: item.kind === 'dataset' ? 'datasets' : 'models', query: { versionId: item.versionId } })
  }
  return resources.value.inspect(item)
}
</script>

<style scoped>
.tasks { display: grid; gap: 20px; grid-template-columns: minmax(0, 1fr); color: var(--medai-text); }
.line, .quick, .task-row { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; }
.line { justify-content: space-between; }
.board { padding: 18px 22px; }
h2 { font-size: 16px; margin: 0; }
h2 span { margin-left: 4px; font-size: 12px; padding: 2px 7px; border-radius: 10px; background: var(--medai-soft); color: var(--medai-primary); }
p, time, small { margin: 4px 0 0; font-size: 12px; color: var(--medai-muted); font-weight: 400; }
a, .warning button, .load { font-size: 13px; color: var(--medai-primary); }
select, .act { background: var(--medai-surface); border: 1px solid var(--medai-input); padding: 7px 11px; border-radius: 8px; font-size: 13px; color: inherit; cursor: pointer; }
.heading, .filters { margin-bottom: 12px; }
.task-row { padding: 13px 0; border-top: 1px solid var(--medai-rule); gap: 16px; flex-wrap: nowrap; }
.task-row:last-child { padding-bottom: 0; }
.tile { width: 35px; height: 35px; background: var(--medai-soft); color: var(--medai-primary); border-radius: 10px; flex: none; display: grid; place-items: center; font-size: 18px; }
.grant { color: var(--medai-success); background: var(--medai-success-bg); }
.model { background: #f2ecff; color: #7443cc; }
.transfer { background: var(--medai-secondary); color: var(--medai-muted); }
.identity { flex: 1; min-width: 0; }
.identity strong, .identity p { display: block; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.identity strong { font-size: 14px; font-weight: 600; }
time { font-variant-numeric: tabular-nums; margin: 0; }
.status { background: var(--medai-warning-bg); color: var(--medai-warning); font-size: 12px; padding: 3px 8px; border-radius: 6px; }
.status.mine { color: var(--medai-muted); background: var(--medai-secondary); }
.danger { background: var(--medai-danger-bg); color: var(--medai-danger); }
.act { min-width: 90px; font-weight: 550; }
.act span { margin-left: 6px; }
.act:hover { color: var(--medai-primary); border-color: currentColor; }
.empty { padding: 36px 0; text-align: center; }
.compact .empty { text-align: left; padding: 0; }
.quick { margin-top: 12px; gap: 20px; }
.warning { color: var(--medai-warning); padding: 10px; font-size: 13px; background: var(--medai-warning-bg); border-radius: 6px; }
.warning button, .load { border: 0; background: none; cursor: pointer; }
@media(max-width: 1000px) { time { display: none; } }
@media(max-width: 740px) {
  .board { padding: 14px; }
  .task-row { gap: 8px; display: grid; grid-template-columns: 31px minmax(0,1fr) auto; }
  .tile { width: 31px; height: 31px; }
  .status { grid-column: 2; justify-self: start; }
  .act { grid-area: 1 / 3 / 3 / 4; min-width: 0; }
  .act span { display: none; }
}
</style>
