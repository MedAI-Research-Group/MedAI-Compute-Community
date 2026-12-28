<template>
  <div v-if="sharing?.managed && count" class="borrow">
    <p v-if="sharing.contributor">仅可使用自己的贡献卡。可排队等待或在「我的显卡」收回借出的卡。</p>
    <template v-else>
      <label>
        <input v-model="allowBorrow" type="checkbox" :disabled="disabled" />
        公共卡不足时，同意借用最多 {{ count }} 张贡献卡
      </label>
      <p>不勾选只用公共卡。贡献者可随时收回显卡，整台实例会立即关机，未保存的训练进度可能丢失。请定期将检查点写入 /data。</p>
    </template>
  </div>
</template>

<script setup>
import { computed, inject, watch } from 'vue'

const defaultSharing = inject('gpuSharing', null)
const props = defineProps({ count: { type: Number, required: true }, disabled: Boolean, pool: Object })
const sharing = computed(() => props.pool ?? defaultSharing?.value)
const allowBorrow = defineModel({ type: Boolean, default: false })
watch(() => props.count, () => { allowBorrow.value = false })
</script>

<style scoped>
.borrow { margin: 12px 0; line-height: 1.6; color: var(--el-text-color-primary); }
.borrow p { margin: 4px 0; font-size: 13px; color: var(--el-text-color-regular); }
input { accent-color: var(--el-color-primary); }
</style>
