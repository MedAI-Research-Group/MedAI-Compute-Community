<template>
  <el-tag :type="types[status] || 'info'">{{ labels[status] || status }}</el-tag>
</template>

<script setup>
defineProps({ status: String })
const labels = {
  pending: '公开待审核', publishing: '发布中', published: '已公开',
  rejected: '已驳回', failed: '发布失败', terminated: '已终止', removed: '公开副本已下架'
}
const types = { pending: 'warning', publishing: 'primary', published: 'success', rejected: 'danger', failed: 'danger' }
</script>
