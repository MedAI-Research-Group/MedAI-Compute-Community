<template>
  <el-drawer v-model="open" @closed="onClosed" :title="title" append-to-body destroy-on-close size="min(720px, 100vw)">
    <section v-if="target" class="relations">
      <h2>{{ target.name || target.userName }} <small>#{{ target.ID }}</small></h2>
      <slot :target="target" />
      <div v-if="allowed('instance')">
        <div class="line"><strong>关联实例 {{ total ?? '' }}</strong>
          <el-button :loading="loading" @click="load(page)">刷新</el-button>
        </div>
        <p v-if="error" role="alert">无法核对关联实例，请刷新重试。</p>
        <el-empty v-else-if="!loading && !rows.length" description="暂无关联实例" />
        <article v-for="row in rows" :key="row.ID">
          <div class="line"><strong>{{ row.name }} · #{{ row.ID }}</strong>
            <el-tag :type="row.containerStatus === 'running' ? 'success' : 'info'">{{ states[row.containerStatus] || row.containerStatus || '待核对' }}</el-tag>
          </div>
          <p>账号 #{{ row.userId }} · 节点 #{{ row.nodeId }} · {{ row.spec?.gpuCount ?? '—' }} 张 GPU · {{ row.spec?.cpuCores ?? '—' }} 核 · {{ row.spec?.memoryGb ?? '—' }} GiB</p>
          <div class="line">
            <small>CPU {{ rate(row.cpuUsagePercent) }} · 内存 {{ rate(row.memoryUsagePercent) }} · 显存 {{ rate(row.gpuMemoryUsageRate) }}</small>
            <router-link v-if="allowed('hostAudit')" :to="{ name:'hostAudit', query: { instanceId: row.ID } }">操作记录 →</router-link>
          </div>
        </article>
        <el-pagination v-if="total > 10" :current-page="page" :page-size="10" :total="total" small
          layout="prev, pager, next" :pager-count="5" @current-change="load" />
      </div>
    </section>
  </el-drawer>
</template>
<script setup>
import { ref, shallowRef } from 'vue'
import { getInstanceList } from '@/api/instance/instance'
import { useAccess } from './useReports'

const props = defineProps({ field: { type: String, required: true }, title: { type: String, default: '使用情况' } })
const allowed = useAccess()
const target = shallowRef()
const open = ref(false)
const loading = ref(false)
const error = ref(false)
const rows = shallowRef([])
const page = ref(1)
const total = ref()
const states = { running: '运行中', stopped: '已停机', exited: '已停机', created: '待启动', restarting: '重启中', paused: '已暂停' }
const rate = n => Number.isFinite(n) ? n.toFixed(1) + '%' : '—'
let revision = 0
function inspect(item) {
  if (!item?.ID) return
  target.value = item
  open.value = true
  if (allowed('instance')) load(1)
}
async function load(next) {
  const current = ++revision
  const id = target.value.ID
  loading.value = true
  error.value = false
  rows.value = []
  total.value = undefined
  page.value = next
  try {
    const response = await getInstanceList({ page: next, pageSize: 10, [props.field]: id })
    if (current !== revision) return
    const list = response.data?.list || []
    if (response.code !== 0 || !response.data || list.some(row => row[props.field] !== id)) throw new Error()
    rows.value = list
    total.value = response.data.total ?? list.length
  } catch {
    if (current === revision) error.value = true
  } finally {
    if (current === revision) loading.value = false
  }
}
let nextPanel
function leave(callback) {
  nextPanel = callback
  open.value = false
}
function onClosed() {
  const callback = nextPanel
  nextPanel = undefined
  callback?.()
}
defineExpose({ inspect, leave })
</script>
<style scoped>
.relations { display:grid; gap:18px; overflow-wrap:anywhere; }
h2 { color:var(--medai-text); margin:0; font-size:18px; }
.line { display:flex; align-items:center; justify-content:space-between; gap:10px; flex-wrap:wrap; }
article { padding:16px 0; border-top:1px solid var(--medai-rule); margin-top:12px; }
small,p { font-weight:400; color:var(--medai-muted); font-size:13px; }
</style>
