<template>
  <details>
    <summary>文件清单 · {{ files?.length || 0 }} 个文件 · {{ displayBytes(size) }}</summary>
    <ul>
      <li v-for="file in files" :key="file.path">
        <a v-if="reviewId" :href="reviewFileUrl(reviewId, file.path)" download>{{ file.path }}</a>
        <span v-else>{{ file.path }}</span>
        · {{ displayBytes(file.size) }}
        <code v-if="file.sha256">SHA-256 {{ file.sha256 }}</code>
      </li>
    </ul>
  </details>
</template>

<script setup>
import { reviewFileUrl } from '@/api/modelLibrary'
import { displayBytes } from '@/utils/hostFormat'
defineProps({ files: Array, size: Number, reviewId: Number })
</script>

<style scoped>
details { padding: 12px 0; overflow-wrap: anywhere; }
summary { cursor: pointer; color: var(--el-color-primary); }
ul { list-style: none; max-height: 320px; overflow-y: auto; margin: 8px 0 0; padding: 0; }
li { border-top: 1px solid var(--el-border-color-light); padding: 8px 0; }
code { display: block; font-size: 12px; color: var(--el-text-color-secondary); }
a { color: var(--el-color-primary); text-decoration: underline; }
</style>
