<template>
  <WorkspaceAuth>
    <template v-if="error">
      <h1 class="medai-page-title">暂时无法免登</h1>
      <p role="alert">{{ error }}</p>
      <div class="actions">
        <a v-if="pulseURL" :href="pulseURL">返回 MedAI-Pulse</a>
        <router-link :to="{ name: 'Login' }">普通登录</router-link>
      </div>
    </template>
    <template v-else>
      <h1 class="medai-page-title">正在登录算力平台</h1>
      <p role="status">正在验证 MedAI-Pulse 登录状态，请稍候。</p>
    </template>
  </WorkspaceAuth>
</template>

<script setup>
import { ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useUserStore } from '@/pinia/modules/user'
import WorkspaceAuth from '@/components/WorkspaceAuth.vue'
import { pulseURL } from '@/utils/siteConfig'

const route = useRoute()
const router = useRouter()
const user = useUserStore()
const error = ref('')

watch(() => route.query.code, async (code, previous) => {
  // Ignore the URL cleanup below, but handle a fresh link on this same page.
  if (code === undefined && previous !== undefined) return
  error.value = ''
  const usageWorkspace = route.query.usageWorkspace
  await router.replace({ name: 'SSO' })
  try {
    await user.ExchangeSSO(code)
    await router.replace(usageWorkspace ? { path: '/layout/instance', query: { usageWorkspace } } : { name: 'dashboard' })
  } catch (failure) {
    error.value = failure.message || '暂时无法完成登录，请稍后重试。'
  }
}, { immediate: true })
</script>

<style scoped>
p { margin-top: 8px; color: var(--medai-muted); line-height: 1.65; }
.actions { display: flex; flex-wrap: wrap; gap: 16px; margin-top: 22px; }
.actions a { color: var(--medai-primary); text-decoration: underline; text-underline-offset: 3px; }
</style>
