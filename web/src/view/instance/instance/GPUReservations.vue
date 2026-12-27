<template>
  <section aria-label="未来七天预约" class="reservations">
    <header>
      <h3>未来七天预约</h3>
      <el-button :disabled="disabled" @click="$emit('refresh')">刷新预约</el-button>
    </header>
    <p>上海时间 · 更新于 {{ format(schedule.from) }} · 截至 {{ format(schedule.to) }}</p>
    <p v-if="schedule.reason" role="status">{{ schedule.reason }}</p>
    <template v-if="schedule.slots?.length">
      <p>按当前可调度资源估算，候补不扣卡。总数包含匿名需求，仅列出筛选范围内有权查看的成员。</p>
      <ol>
        <li v-for="slot in schedule.slots" :key="slot.nodeId + '/' + slot.from">
          <strong>节点 #{{ slot.nodeId }} · {{ format(slot.from) }} 至 {{ format(slot.to) }}</strong>
          <div class="counts">
            <span>已确认 {{ slot.confirmed }} 卡</span>
            <span>候补 {{ slot.waiting }} 卡</span>
            <b>{{ slot.available == null ? '可用未知' : '可用 ' + slot.available + ' 卡' }}</b>
          </div>
          <div v-if="slot.reason">{{ slot.reason }}</div>
          <div v-for="(member, index) in slot.members" :key="index">
            成员 #{{ member.ownerId }} · {{ member.waiting ? '候补' : '已确认' }} {{ member.cards }} 卡
          </div>
        </li>
      </ol>
    </template>
  </section>
</template>

<script setup>
defineProps({ schedule: { type: Object, required: true }, disabled: Boolean })
defineEmits(['refresh'])
const clock = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'
})
const format = value => clock.format(new Date(value))
</script>

<style scoped>
.reservations { margin-block: 20px; font-size: 14px; line-height: 1.6; }
header, .counts { display: flex; flex-wrap: wrap; gap: 4px 14px; align-items: center; }
header { justify-content: space-between; }
h3 { font-size: 16px; }
p { color: var(--el-text-color-regular); }
ol { padding: 0; max-height: 360px; overflow: auto; list-style: none; }
li { padding: 10px; border-bottom: 1px solid var(--el-border-color); }
li:nth-child(odd) { background: var(--el-fill-color-light); }
b { color: var(--el-color-primary); }
</style>
