<template>
  <template v-if="localIcon">
    <img v-if="localIcons[localIcon]" :src="localIcons[localIcon]" alt="" aria-hidden="true" width="16" height="16" v-bind="bindAttrs" style="width: 1em; height: 1em" />
  </template>
  <template v-else-if="icon">
    <Icon :icon="icon" v-bind="bindAttrs" />
  </template>
</template>

<script setup>
import { computed, useAttrs } from 'vue';
import { Icon } from '@iconify/vue'

const files = import.meta.glob(['/src/assets/icons/**/*.svg', '/src/plugin/**/*.svg'], {
  eager: true,
  import: 'default',
  query: '?url'
})
const localIcons = Object.fromEntries(Object.entries(files).map(([path, url]) => [
  path.split('/').at(-1).slice(0, -4), url
]))

/**
 * 使用示例：
 * 本地图标（所有可用的本地图标见控制台输出）：
 * <SvgIcon localIcon="lock" class="text-red-500 text-3xl" />
 * 
 * 在线图标（相关查询网站：https://icones.js.org/ 或是：https://icon-sets.iconify.design/）：
 * <SvgIcon icon="mingcute:love-fill" class="text-red-500 text-3xl" />
 */
defineProps({
  // 通过 symbol id 使用本地注册的 svg 图标
  localIcon: {
    type: String,
    required: false,
    default: ''
  },
  // Iconify 图标名称, 例如: 'mdi:home'
  icon: {
    type: String,
    required: false,
    default: ''
  }
})
const attrs = useAttrs();

const bindAttrs = computed(() => ({
  class: (attrs.class) || '',
  style: (attrs.style) || ''
}))
</script>
