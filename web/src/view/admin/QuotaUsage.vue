<template>
  <div v-for="[key, label] in fields" :key="key">
    <small>{{ label }} · 已用 / 上限</small>{{ account.compute?.used?.[key] ?? '—' }} / {{ account.compute?.limit?.[key] ?? '—' }}
    <small v-if="account.compute?.reserved?.[key]">预留 {{ account.compute.reserved[key] }}</small>
  </div>
  <div>
    <small>系统盘 · 预留 / 上限</small>
    <template v-if="account.system">{{ account.system.reservedGiB }} GiB / {{ account.systemLimit == null ? '未配置' : account.systemLimit + ' GiB' }}</template>
    <template v-else>—</template>
  </div>
  <div v-if="storage">
    <div v-for="[key, label] in volumes" :key="key">
      <small>{{ label }} · 已用 / 上限</small>{{ usage(account.storage?.[key]) }}
    </div>
  </div>
</template>
<script setup>
import { displayBytes } from '@/utils/hostFormat'

defineProps({ account: { type: Object, required: true }, fields: { type: Array, required: true }, storage: Boolean })
const volumes = [['workspace', '工作目录'], ['private', '私有库']]
function usage(volume) {
  if (!volume) return '—'
  const used = volume.unknown || volume.usedBytes == null ? '未知' : displayBytes(volume.usedBytes)
  const limit = volume.unlimited ? '无上限' : volume.limitGiB ? volume.limitGiB + ' GiB' : '未配置'
  return used + ' / ' + limit + (volume.enforced || volume.unlimited ? '' : '（仅统计）')
}
</script>
<style scoped>
small { color:var(--medai-muted); display:block; font-size:12px; margin:3px 0; }
</style>
