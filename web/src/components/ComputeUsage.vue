<template>
  <div class="usage">
    <div v-for="[key, label] in quotaFields(hasGPU)" :key="key" class="dimension">
      <strong>{{ label }}</strong>
      <span v-if="request?.[key] != null">申请 {{ request[key] }}</span>
      <span>上限 {{ account.limit?.[key] ?? '未配置' }}</span>
      <span>已用 {{ account.used[key] }}</span>
      <span>预留 {{ account.reserved[key] }}</span>
      <b>可用 {{ account.available?.[key] ?? '—' }}</b>
      <em v-if="account.available && request?.[key] > account.available[key]">缺口 {{ request[key] - account.available[key] }}</em>
      <em v-if="account.limit && account.used[key] + account.reserved[key] > account.limit[key]">超额</em>
    </div>
    <span v-if="account.baseLimit">已计入新建实例的限时授权，原额度 {{ account.baseLimit.gpu }} 张 GPU / {{ account.baseLimit.cpu }} 线程 / {{ account.baseLimit.memoryGiB }} GiB</span>
    <p v-if="account.unverified">已有实例规格无法核实，请联系管理员。</p>
  </div>
</template>

<script setup>
import { quotaFields } from '@/api/instance/computeQuota'
defineProps({ account: { type: Object, required: true }, request: Object, hasGPU: Boolean })
</script>

<style scoped>
.dimension { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 12px; padding: 7px 0; font-size: 13px; border-bottom: 1px solid var(--el-border-color-lighter); }
.dimension > * { min-width: 66px; }
.dimension strong { min-width: 84px; }
.dimension b { color: var(--el-color-primary); }
.dimension em, p { color: var(--el-color-danger); font-style: normal; }
</style>
