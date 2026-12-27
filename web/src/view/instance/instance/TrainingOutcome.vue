<template>
  <div class="outcome">
    <div v-if="item.actionOutcome">结束动作 · {{ outcomes[item.actionOutcome] || '待核对' }}</div>
    <div v-if="item.delivery">
      {{ deliveries[item.delivery] || '通知状态待核对' }}
      <span v-if="item.attempts">（已尝试 {{ item.attempts }} 次）</span>
      <span v-if="item.delivery === 'local' && item.notification === 'feishu'"> · 请检查飞书渠道、绑定和订阅</span>
    </div>
    <div v-if="item.finishedAt && item.startedAt">日志与已写入的检查点保留在工作目录。GPU 用量计至实际归还。</div>
  </div>
</template>

<script setup>
defineProps({ item: { type: Object, required: true } })
const outcomes = {
  retained: '未变更资源', skipped: '已跳过', cpu: '已转无卡', stop: '已关机',
  unverified: '未确认，请核对实例与 GPU 分配', processing: '正在核对'
}
const deliveries = {
  waiting: '等待站内通知', unavailable: '未投递，请检查授权', local: '仅站内通知',
  pending: '已发站内通知 · 飞书待发送', sending: '已发站内通知 · 飞书发送中',
  retry: '已发站内通知 · 飞书待重试', sent: '已发站内通知 · 飞书已发送',
  failed: '已发站内通知 · 飞书投递失败', cancelled: '已发站内通知 · 飞书投递已取消'
}
</script>

<style scoped>
.outcome { overflow-wrap: anywhere; line-height: 1.65; }
</style>
