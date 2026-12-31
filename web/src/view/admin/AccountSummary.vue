<template>
  <p v-if="loading">正在读取账号额度与授权…</p>
  <p v-if="errors.length" role="alert">{{ errors.join('、') }}读取失败</p>
  <div v-if="account" class="usage">
    <QuotaUsage :account="account" :fields="quotaFields(reports.compute?.hasGPU ?? true)" :storage="allowed('workDirectories')" />
  </div>
  <template v-if="reports.grants">
    <p>审批教师 · {{ names('memberId', 'teacherId') }}</p>
    <p>可审批成员 · {{ names('teacherId', 'memberId') }}</p>
  </template>
</template>
<script setup>
import { computed } from 'vue'
import service from '@/utils/request'
import { quotaFields } from '@/api/instance/computeQuota'
import { quotaSources, useAccess, useReports } from './useReports'
import { quotaRows } from './management'
import QuotaUsage from './QuotaUsage.vue'

const props = defineProps({ ownerId: { type: Number, required: true } })
const allowed = useAccess()
const sources = quotaSources(allowed)
if (allowed('instance')) {
  // The administrator's grant report already includes the compute quota snapshot.
  delete sources.compute
  sources.grants = ['计算配额与教师授权', signal => service.get('/instance/gpuGrant', { signal, quiet: true })]
}
const { reports, loading, errors } = useReports(sources)
const accounts = computed(() => quotaRows(reports.grants || reports.compute, reports.storage, reports.system))
const account = computed(() => accounts.value.find(a => a.id === props.ownerId))
function names(from, to) {
  const ids = (reports.grants.reviewers || []).filter(pair => pair[from] === props.ownerId).map(pair => pair[to])
  return ids.map(id => accounts.value.find(a => a.id === id)?.username || '#' + id).join('、') || '无'
}
</script>
<style scoped>
.usage { display:grid; grid-template-columns:repeat(auto-fit,minmax(134px,1fr)); gap:12px; font-size:13px; }
</style>
