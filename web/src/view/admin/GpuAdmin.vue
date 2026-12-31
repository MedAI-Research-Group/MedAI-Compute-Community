<template>
  <AdminPage title="GPU 管理" :stats="stats" :loading="loading" :updated="updated" :errors="errors" @refresh="refresh">
    <template #tools>
      <GPUInventoryPanel ref="inventory" @changed="refresh" />
      <GPUOwnership @changed="refresh" />
      <GPUUsage v-if="allowed('instance')" />
    </template>
    <div class="filters">
      <div class="medai-segments" aria-label="设备状态" role="group">
        <button v-for="(s, key) in filters" :key="key" :aria-pressed="state === key" @click="state = key">{{ s }}</button>
      </div>
      <el-select v-model="nodeId" clearable placeholder="全部节点" aria-label="节点" style="width:156px">
        <el-option v-for="n in reports.nodes" :key="n.id" :label="n.name" :value="n.id" />
      </el-select>
      <el-input v-model="query" clearable placeholder="搜索型号、UUID、账号或实例" aria-label="搜索 GPU" />
      <router-link v-if="allowed('capacity')" :to="{ name: 'capacity', query: { tool: 'queue' } }">GPU 排队与预约 →</router-link>
    </div>
    <el-alert v-for="n in issues" :key="n.id" :title="n.name + ' · ' + n.reason" type="warning" :closable="false" />
    <div class="grid">
      <article v-for="c in visible" :key="c.key" class="medai-card device">
        <div class="row">
          <strong>{{ c.index }} · {{ c.name }}</strong>
          <el-tag :type="c.attention ? 'warning' : c.state === 'available' ? 'success' : 'info'">{{ gpuStates[c.state] || c.state }}</el-tag>
        </div>
        <small>{{ c.nodeName }} · {{ c.uuid }}</small>
        <div class="row usage">GPU 利用率 <b>{{ Number.isFinite(c.utilization) ? c.utilization + '%' : '—' }}</b></div>
        <div class="row">显存 <b>{{ c.usedMiB ?? '—' }} / {{ c.totalMiB ?? '—' }} MiB</b></div>
        <el-progress v-if="c.totalMiB && c.usedMiB != null" :percentage="Math.min(100, Math.round(100 * c.usedMiB / c.totalMiB))" :show-text="false" />
        <p v-if="c.notice" class="warning">{{ c.notice }}</p>
        <div class="row footer">
          <div>{{ c.ownerLabel }} <span v-if="c.owner">· {{ cardStates[c.owner.state] || c.owner.state }}</span>
            <small v-if="c.owner?.instanceId">{{ c.owner.borrowerName }} · 实例 #{{ c.owner.instanceId }}</small>
          </div>
          <el-button :disabled="!c.uuid || loading" @click="inventory.open(c)">核验与隔离</el-button>
        </div>
      </article>
    </div>
    <el-empty v-if="!loading && reports.nodes && !visible.length" description="没有符合条件的设备" />
  </AdminPage>
</template>

<script setup>
import { computed, ref } from 'vue'
import { getSharing, cardStates } from '@/api/instance/gpuSharing'
import service from '@/utils/request'
import GPUInventoryPanel from '../computenode/computeNode/GPUInventoryPanel.vue'
import GPUOwnership from '../computenode/computeNode/GPUOwnership.vue'
import GPUUsage from '../instance/instance/GPUUsage.vue'
import { useAccess, useReports } from './useReports'
import { matches, gpuRows, gpuStates } from './management'
import AdminPage from './AdminPage.vue'

const allowed = useAccess()
const { reports, loading, errors, updated, refresh } = useReports({
  nodes: ['本地设备', signal => service.get('/instance/gpuInventory', { signal, quiet: true })],
  sharing: ['显卡归属', getSharing]
})
const inventory = ref()
const state = ref('all')
const nodeId = ref()
const query = ref('')
const groups = { all: '全部', available: '可分配', allocated: '已分配', attention: '需核对' }
const cards = computed(() => gpuRows(reports.nodes || [], reports.sharing))
const filters = computed(() => {
  const options = { ...groups }
  for (const { state } of cards.value) options[state] = gpuStates[state] || state
  if (!options[state.value]) options[state.value] = gpuStates[state.value] || state.value
  return options
})
const issues = computed(() => (reports.nodes || []).filter(n => n.reason && (!nodeId.value || nodeId.value === n.id)))
const visible = computed(() => cards.value.filter(c => (!nodeId.value || nodeId.value === c.nodeId) &&
  (state.value === 'all' || (state.value === 'attention' ? c.attention : c.state === state.value)) &&
  matches(query.value, c.uuid, c.name, c.ownerLabel, c.owner?.borrowerName, c.owner?.instanceId)))
const stats = computed(() => Object.entries(groups).map(([key, label]) => [key === 'all' ? '本地设备' : label,
  reports.nodes ? cards.value.filter(c => key === 'all' || (key === 'attention' ? c.attention : c.state === key)).length : null]))
</script>

<style scoped>
.filters, .row { display:flex; align-items:center; flex-wrap:wrap; gap:10px; font-size:13px; }
.filters .el-input { flex:1; min-width:min(100%,230px); }
.medai-segments { flex-wrap:wrap; }
.grid { display:grid; grid-template-columns:repeat(auto-fit,minmax(min(100%,390px),1fr)); gap:16px; }
.device { padding:20px; display:flex; flex-direction:column; overflow-wrap:anywhere; }
.row { justify-content:space-between; }
strong { font-size:16px; }
small { display:block; margin-top:4px; color:var(--medai-muted); }
.usage { margin:20px 0 8px; }
.warning { color:var(--medai-warning); font-size:13px; margin-bottom:0; }
.footer { margin-top:auto; padding-top:18px; }
</style>
