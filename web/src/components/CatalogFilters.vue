<template>
  <el-form-item label="名称" prop="name">
    <el-input v-model="filters.name" clearable :placeholder="placeholder" />
  </el-form-item>
  <slot />
  <el-form-item label="上架状态" prop="isOnShelf">
    <el-select v-model="filters.isOnShelf" clearable placeholder="全部" style="width: 116px">
      <el-option label="已上架" value="true" />
      <el-option label="未上架" value="false" />
    </el-select>
  </el-form-item>
  <el-form-item>
    <el-button type="primary" :icon="Search" @click="$emit('search')">查询</el-button>
    <el-button :icon="Refresh" @click="$emit('reset')">重置</el-button>
    <el-button link :icon="expanded ? ArrowUp : ArrowDown" :aria-expanded="expanded" @click="expanded = !expanded">
      {{ expanded ? '收起' : '更多筛选' }}{{ activeCount ? ' (' + activeCount + ')' : '' }}
    </el-button>
  </el-form-item>
  <div v-show="expanded" class="more-filters">
    <el-form-item label="创建日期" prop="createdAtRange">
      <el-date-picker v-model="filters.createdAtRange" type="datetimerange" range-separator="至"
        start-placeholder="开始时间（含）" end-placeholder="结束时间（不含）" />
    </el-form-item>
    <el-form-item v-for="(label, field) in extra" :key="field" :label="label" :prop="field">
      <el-input v-model="filters[field]" clearable :placeholder="label" />
    </el-form-item>
  </div>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ArrowDown, ArrowUp, Refresh, Search } from '@element-plus/icons-vue'

const filters = defineModel({ type: Object, required: true })
const props = defineProps({ placeholder: String, extra: { type: Object, default: () => ({}) } })
defineEmits(['search', 'reset'])
const expanded = ref(false)
const activeCount = computed(() => ['createdAtRange', ...Object.keys(props.extra)].filter(key => filters.value[key]?.length).length)
</script>

<style scoped>
.more-filters {
  width: 100%;
  display: flex;
  flex-wrap: wrap;
  gap: 12px 20px;
  padding-top: 14px;
  border-top: 1px solid var(--medai-border);
}
</style>
