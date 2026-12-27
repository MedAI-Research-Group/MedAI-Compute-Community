<template>
  <section aria-label="用量分布">
    <header>
      <h2>{{ admin ? '全平台用量' : '导师用量大屏' }}</h2>
      <div>
        <button v-for="name in ['按成员', '按设备']" :key="name" type="button" :aria-pressed="group === name" @click="group = name">{{ name }}</button>
      </div>
    </header>
    <p>选择一行查看明细 · 色条表示有效采样覆盖率</p>
    <div class="distribution">
      <button v-for="item in breakdown" :key="item.title" type="button" :disabled="disabled" @click="$emit('inspect', item.filter)">
        <strong>{{ item.title }}</strong>
        <b>{{ format(item.hours) }} 卡时</b>
        <span>利用率 {{ item.samples ? format(item.weight / item.samples) + '%' : '缺样' }} · 覆盖率 {{ format(100 * item.samples / item.hours) }}% · 空闲 {{ item.samples ? format(item.idle) + ' 卡时' : '未知' }}</span>
        <i><i :style="{ width: 100 * item.samples / item.hours + '%' }" /></i>
      </button>
      <p v-if="!breakdown.length">此范围内暂无分配记录</p>
    </div>
  </section>
</template>

<script setup>
import { computed, ref } from 'vue'

const props = defineProps({ rows: Array, admin: Boolean, disabled: Boolean, format: Function })
defineEmits(['inspect'])
const group = ref('按成员')
const breakdown = computed(() => {
  const totals = new Map()
  for (const row of props.rows) {
    if (row.kind !== '分配' || !row.cardHours) continue
    const byMember = group.value === '按成员'
    const title = byMember ? '成员 #' + row.ownerId : '节点 #' + row.nodeId + ' · ' + row.device
    const filter = byMember ? { ownerId: row.ownerId } : { nodeId: row.nodeId, device: row.device }
    if (!totals.has(title)) totals.set(title, { title, filter, hours: 0, samples: 0, weight: 0, idle: 0 })
    const item = totals.get(title)
    item.hours += row.cardHours
    item.samples += row.sampleHours
    item.weight += row.sampleHours * row.utilization
    item.idle += row.idleHours
  }
  return [...totals.values()].sort((a, b) => b.hours - a.hours)
})
</script>

<style scoped>
header { display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap; margin:16px 0 6px; }
h2 { font-weight:650; font-size:18px; }
button[aria-pressed=true] { color:var(--el-color-primary); background:var(--el-color-primary-light-9); }
button { cursor:pointer; color:inherit; font:inherit; padding:6px 10px; border-radius:8px; }
button:disabled { opacity:.6; cursor:default; }
.distribution { display:grid; gap:8px; max-height:320px; overflow:auto; margin:10px 0 16px; }
.distribution button { display:grid; grid-template-columns:minmax(0,1fr) auto; text-align:left; gap:8px; border:1px solid var(--el-border-color); padding:12px; font-variant-numeric:tabular-nums; }
.distribution button:hover, .distribution button:focus-visible { border-color:var(--el-color-primary); }
strong { overflow-wrap:anywhere; }
p, span, i { grid-column:1/-1; color:var(--el-text-color-regular); }
i { display:block; height:5px; background:var(--el-fill-color-dark); border-radius:6px; overflow:hidden; }
i i { background:var(--el-color-primary); }
</style>
