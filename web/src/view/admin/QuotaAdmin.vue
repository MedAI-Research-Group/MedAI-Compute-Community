<template>
  <AdminPage title="配额管理" :stats="stats" :errors="errors" :loading="loading" :updated="updated" @refresh="refresh">
    <template #tools>
      <ComputeQuotaPanel ref="defaults" @changed="refresh" />
      <StorageQuota v-if="allowed('workDirectories')" @changed="refresh" />
      <SystemDiskPanel @changed="refresh" />
      <GPUGrant v-if="allowed('instance')" @changed="updatedGrant">多卡额度与教师授权</GPUGrant>
    </template>
    <section class="medai-card limits">
      <div class="line">
        <strong>默认计算额度</strong>
        <el-button type="primary" link @click="defaults.editDefault()">修改默认额度</el-button>
        <router-link v-if="allowed('inbox')" :to="{ name: 'inbox', query: { tab: 'review' } }">待我审批 →</router-link>
      </div>
      <div v-if="reports.compute?.default" class="defaults">
        <span v-for="[key, label] in fields" :key="key">{{ label }} <b>{{ reports.compute.default[key] ?? '—' }}</b></span>
      </div>
      <p v-else>{{ reports.compute ? '尚未配置默认额度' : '默认额度暂不可用' }}</p>
      <small>计算资源显示已用 / 上限。预留也会占用可用额度。工作目录与私有资源库分别统计。</small>
    </section>
    <div class="line">
      <div class="medai-segments" role="group" aria-label="配额筛选">
        <button v-for="(label, key) in options" :key="key" :aria-pressed="filter === key" @click="filter = key">{{ label }}</button>
      </div>
      <el-input v-model="query" placeholder="搜索账号、昵称或 ID" aria-label="搜索账号" clearable />
    </div>
    <section class="medai-card accounts">
      <div v-for="a in visible" :key="a.id" class="account">
        <div><strong>{{ a.nickName || a.username }}</strong><small>{{ a.nickName ? a.username : '' }} #{{ a.id }} · {{ a.override ? '个人覆盖' : a.compute ? '沿用默认' : '无计算记录' }}</small>
          <small v-if="a.attention" class="warning">存在未核实用量或空间不足</small>
        </div>
        <QuotaUsage :account="a" :fields="fields" :storage="allowed('workDirectories')" />
        <div class="actions">
          <el-button v-if="a.compute" link type="primary" @click="compute.open(a.id)">计算</el-button>
          <el-button v-if="a.storage" link type="primary" @click="storage.open(a.id)">存储</el-button>
        </div>
      </div>
      <el-empty v-if="!loading && !visible.length && (reports.compute || reports.storage || reports.system)" description="没有符合条件的账号" />
      <el-button v-if="filtered.length > limit" class="more" @click="limit += 30">加载更多</el-button>
    </section>
    <ComputeQuotaPanel ref="compute" headless @changed="refresh" />
    <StorageQuota ref="storage" headless @changed="refresh" />
  </AdminPage>
</template>

<script setup>
import { computed, inject, ref, watch } from 'vue'
import { quotaFields } from '@/api/instance/computeQuota'
import QuotaUsage from './QuotaUsage.vue'
import ComputeQuotaPanel from '../computenode/computeNode/ComputeQuotaPanel.vue'
import SystemDiskPanel from '../computenode/computeNode/SystemDiskPanel.vue'
import StorageQuota from '../workDirectories/StorageQuota.vue'
import GPUGrant from '../instance/instance/GPUGrant.vue'
import { taskContext } from '../workbench/useTasks'
import { quotaSources, useAccess, useReports } from './useReports'
import { matches, quotaRows } from './management'
import AdminPage from './AdminPage.vue'

const allowed = useAccess()
const tasks = inject(taskContext)
const sources = quotaSources(allowed)
const defaults = ref()
const { reports, loading, errors, updated, refresh } = useReports(sources)
const compute = ref()
const storage = ref()
const query = ref('')
const filter = ref('all')
const limit = ref(30)
const options = { all: '全部账号', override: '个人覆盖', attention: '需核对' }
const accounts = computed(() => quotaRows(reports.compute, reports.storage, reports.system))
const fields = computed(() => quotaFields(reports.compute?.hasGPU))
const filtered = computed(() => accounts.value.filter(a => (filter.value === 'all' || a[filter.value]) && matches(query.value, a.username, a.nickName, a.id)))
const visible = computed(() => filtered.value.slice(0, limit.value))
const stats = computed(() => [
  ['计算账号', reports.compute?.accounts?.length], ['存储账号', reports.storage?.accounts?.length],
  ['个人覆盖', reports.compute || reports.storage || reports.system ? accounts.value.filter(a => a.override).length : null],
  ['需核对', reports.compute || reports.storage || reports.system ? accounts.value.filter(a => a.attention).length : null]
])
watch([query, filter], () => { limit.value = 30 })
function updatedGrant() {
  tasks.refresh()
  refresh()
}
</script>
<style scoped>
.line, .defaults, .account { display:flex; flex-wrap:wrap; align-items:center; justify-content:space-between; gap:12px; font-size:13px; }
.line .el-input { max-width:260px; }
.limits { padding:18px 20px; }
strong { font-size:15px; }
.defaults { margin:14px 0; justify-content:flex-start; gap:10px 32px; }
.defaults b { margin-left:5px; font-size:16px; }
small { color:var(--medai-muted); display:block; font-size:12px; margin:3px 0; }
.account { padding:16px 20px; font-variant-numeric:tabular-nums; }
.account > div:first-child { width:145px; overflow-wrap:anywhere; }
.account + .account { border-top:1px solid var(--medai-rule); }
.warning { color:var(--medai-warning); }
.more { display:block; margin:14px auto; }
@media(max-width:1120px){
 .account { display:grid; grid-template-columns:repeat(auto-fit,minmax(110px,1fr)); }
 .account > div:first-child { grid-column:1/-1; width:auto; }
}
</style>
