<template>
  <el-popover ref="popover" trigger="click" :placement="placement" :width="216" persistent
    :teleported="false" :show-arrow="false" popper-class="environment-popover"
    @show="expanded = true" @hide="expanded = false">
    <template #reference>
      <el-button :type="primary ? 'primary' : 'default'" :icon="icon" :aria-label="label"
        :aria-expanded="expanded" :title="label" class="menu-trigger">
        <template v-if="!iconOnly">{{ label }}<el-icon class="caret"><ArrowDown /></el-icon></template>
      </el-button>
    </template>
    <div class="options" role="group" :aria-label="label" @click="choose" @keydown.esc="popover.hide()">
      <slot />
    </div>
  </el-popover>
</template>

<script setup>
import { ref } from 'vue'
import { ArrowDown } from '@element-plus/icons-vue'

defineProps({
  label: { type: String, required: true },
  icon: Object, primary: Boolean, iconOnly: Boolean,
  placement: { type: String, default: 'bottom-end' }
})
const popover = ref()
const expanded = ref(false)
function choose(event) {
  // The dialogs opened by these actions are mounted under body and outlive the menu.
  if (event.target.closest('button:not(:disabled, [data-keep-open])')) popover.value.hide()
}
</script>

<style scoped>
.caret { margin-left: 6px; font-size: 12px; }
.options { max-height: min(60dvh, 470px); overflow-y: auto; display: grid; gap: 2px; }
.options :deep(.el-button) {
  width: 100%;
  justify-content: flex-start;
  padding: 8px 10px;
  height: auto;
  min-height: 34px;
  margin: 0;
  border: 0;
  border-radius: 6px;
  font-size: 13px;
  background: transparent;
}
.options :deep(.el-button:not(.el-button--danger, .is-disabled)) { color: var(--medai-text); }
.options :deep(.el-button:not(.is-disabled):hover) { background: var(--medai-secondary); }
.options :deep(small) { padding: 4px; white-space: normal; }
</style>
