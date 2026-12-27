<template>
  <section class="w-full">
    <div class="flex flex-wrap items-center gap-2">
      <el-button link type="primary" :icon="expanded ? ArrowUp : ArrowDown"
        :aria-expanded="expanded" @click="expanded = !expanded">高级设置</el-button>
      <span v-if="!expanded && mode !== savedMode" class="text-sm text-gray-500">
        {{ savedMode ? '未保存' : 'SSH 登录' }} · {{ authLabels[mode] }}
      </span>
    </div>
    <div v-show="expanded" class="mt-3 space-y-2">
      <strong class="block">SSH 认证方式</strong>
      <el-radio-group v-model="mode" aria-label="SSH 认证方式" :disabled="disabled">
        <el-radio v-for="(label, value) in authLabels" :key="value" :value="value">{{ label }}</el-radio>
      </el-radio-group>
      <p class="text-sm leading-relaxed">{{ authHints[mode] }}</p>
      <slot />
    </div>
  </section>
</template>

<script setup>
import { ref } from 'vue'
import { ArrowDown, ArrowUp } from '@element-plus/icons-vue'
import { authHints, authLabels } from './sshAuth'

defineProps({ disabled: Boolean, savedMode: String })
const mode = defineModel({ type: String, required: true })
const expanded = ref(false)
</script>
