<template>
  <section class="admin-page">
    <header class="heading">
      <div><h1 class="medai-page-title">{{ title }}</h1><small v-if="updated">最近读取 {{ updated }}</small></div>
      <div class="controls"><slot name="tools" /><el-button :loading="loading" :icon="RefreshRight" @click="$emit('refresh')">刷新</el-button></div>
    </header>
    <el-alert v-if="errors?.length" type="warning" :closable="false" show-icon :title="errors.join('、') + '暂不可用，请刷新重试。'" />
    <div class="summary">
      <article v-for="[label, value, note] in stats" :key="label" class="medai-card">
        <small>{{ label }}</small><strong>{{ value ?? '—' }}</strong><small v-if="note">{{ note }}</small>
      </article>
    </div>
    <slot />
  </section>
</template>
<script setup>
import { RefreshRight } from '@element-plus/icons-vue'
defineProps({ title: String, stats: Array, errors: Array, updated: String, loading: Boolean })
defineEmits(['refresh'])
</script>
<style scoped>
.admin-page { display: grid; gap: 18px; grid-template-columns: minmax(0,1fr); color: var(--medai-text); }
.heading, .controls { display:flex; align-items:center; gap:8px; flex-wrap:wrap; }
.heading { justify-content:space-between; }
.controls :deep(.el-button) { margin:0; }
.summary { display:grid; gap:14px; grid-template-columns:repeat(4,minmax(0,1fr)); }
.summary article { padding:16px 19px; }
small { font-size:12px; color:var(--medai-muted); }
strong { display:block; font-size:24px; line-height:1.4; margin:3px 0; }
@media(max-width:800px){.summary{grid-template-columns:repeat(2,minmax(0,1fr));gap:10px}.summary article{padding:12px}.admin-page{gap:12px}}
</style>
