<template>
  <section>
    <header><h1>数据集库</h1><StorageQuota /></header>
    <el-tabs v-model="visibility" :before-leave="confirmCategoryChange">
      <el-tab-pane v-for="category in datasetCategories" :key="category.value" :label="category.label" :name="category.value" />
    </el-tabs>
    <FileManager :key="visibility" ref="manager" datasets :dataset-visibility="visibility"
      :writable="visibility === 'private' || user.isAdmin" />
  </section>
</template>

<script setup>
import StorageQuota from '../workDirectories/StorageQuota.vue'
import { ref } from 'vue'
import FileManager from '@/components/fileManager/index.vue'
import { useUserStore } from '@/pinia/modules/user'
import { datasetCategories } from '@/utils/datasetMount'

const user = useUserStore()
const visibility = ref('public')
const manager = ref()

function confirmCategoryChange() {
  return manager.value?.confirmDiscard() ?? true
}
</script>

<style scoped>
header { display: flex; justify-content: space-between; gap: 12px; }
h1 { font-size: var(--medai-title-size); margin: 0 0 12px; letter-spacing: -.04em; }
</style>
