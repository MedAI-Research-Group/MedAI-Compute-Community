<template>
  <WorkspaceAuth>
    <h1 class="medai-page-title">登录算力工作空间</h1>
    <p v-if="liveReview" class="hint">本地审阅 · 使用已有账号查看线上数据，业务写入已禁用。平台当前使用 HTTP，请仅在可信校园网内登录。</p>
    <p v-if="user.restoreFailed" class="hint" role="alert">
      暂时无法恢复会话，请检查网络后重试。
      <el-button link type="primary" :disabled="busy" @click="retrySession">重试恢复</el-button>
    </p>
    <div v-if="pulseLogin" class="login-source" role="group" aria-label="登录方式">
      <button v-for="option in methods" :key="option.value" type="button"
              :aria-pressed="method === option.value" :disabled="busy" @click="choose(option.value)">
        {{ option.label }}
      </button>
    </div>
    <p v-if="pulseLogin" class="hint">{{ weekly ? '使用周报管理系统的账号和密码，无需另设密码。' : '使用算力平台的登录名和独立密码。' }}</p>
    <el-form :key="method" class="login-form" label-position="top" @submit.prevent="submit">
      <el-form-item label="账号" for="login-username">
        <el-input id="login-username" v-model.trim="username" name="username" autocomplete="username" :placeholder="weekly ? '输入周报账号' : '输入登录账号'" required />
      </el-form-item>
      <el-form-item label="密码" for="login-password">
        <el-input id="login-password" v-model="password" name="password" type="password" autocomplete="current-password" :placeholder="weekly ? '输入周报密码' : '输入密码'" show-password required />
      </el-form-item>
      <p v-if="error" role="alert" class="error">{{ error }}</p>
      <el-button type="primary" native-type="submit" :loading="busy" class="submit">
        登录工作台 <el-icon v-if="!busy" class="submit-icon"><ArrowRight /></el-icon>
      </el-button>
    </el-form>
  </WorkspaceAuth>
</template>

<script setup>
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useUserStore } from '@/pinia/modules/user'
import WorkspaceAuth from '@/components/WorkspaceAuth.vue'
import { computeOrigin, pulseURL } from '@/utils/siteConfig'

// A standalone installation must never submit its credentials to a different deployment.
function configuredLogin() {
  if (computeOrigin !== window.location.origin) return null
  try {
    const url = new URL(pulseURL)
    if (url.username || url.password || url.search || url.hash) return null
    if (url.protocol !== 'https:' && !(url.protocol === 'http:' && location.protocol === 'http:')) return null
    return new URL('/api/compute-platform/login', url).href
  } catch {
    return null
  }
}

const liveReview = import.meta.env.DEV && import.meta.env.MODE === 'review'
const pulseLogin = configuredLogin()
const methods = [{ value: 'pulse', label: '周报账号' }, { value: 'local', label: '独立账号' }]
const method = ref(pulseLogin ? 'pulse' : 'local')
const weekly = computed(() => method.value === 'pulse')
const error = ref('')
const user = useUserStore()
const router = useRouter()
const username = ref('')
const password = ref('')
const busy = ref(false)

function choose(value) {
  if (busy.value || method.value === value) return
  username.value = password.value = error.value = ''
  method.value = value
}

async function loginWithPulse(credentials) {
  let response
  try {
    response = await fetch(pulseLogin, {
      method: 'POST', credentials: 'omit', redirect: 'error', cache: 'no-store',
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(credentials),
      signal: AbortSignal.timeout(12000)
    })
  } catch {
    throw new Error('暂时无法连接周报系统，请稍后重试或选择独立账号。')
  }
  const result = await response.json().catch(() => null)
  if (!response.ok || typeof result?.code !== 'string') {
    if (result?.code === 'force_password_required') throw new Error('请先在周报管理系统修改临时密码。')
    if (response.status === 401) throw new Error('周报账号或密码错误，或账号已停用。')
    if (response.status === 429) throw new Error('登录尝试过多，请稍后再试。')
    throw new Error('周报登录暂不可用，请稍后重试或选择独立账号。')
  }
  await user.ExchangeSSO(result.code)
  return true
}

async function retrySession() {
  busy.value = true
  try {
    if (await user.restore()) await router.replace(user.takeTarget())
  } finally {
    busy.value = false
  }
}

async function submit() {
  if (busy.value || !username.value || !password.value) return
  busy.value = true
  error.value = ''
  try {
    const credentials = { username: username.value, password: password.value }
    const ok = weekly.value ? await loginWithPulse(credentials) : await user.LoginIn(credentials)
    if (ok) await router.replace(user.takeTarget())
  } catch (failure) {
    error.value = failure.message || '登录失败，请稍后重试。'
  } finally {
    password.value = ''
    busy.value = false
  }
}
</script>

<style scoped>
.login-source { display: flex; gap: 4px; margin-top: 24px; padding: 4px; border-radius: 999px; background: var(--el-fill-color-light); }
.login-source button { flex: 1; color: var(--el-text-color-regular); background: transparent; border: 0; border-radius: 999px; padding: 9px 0; font: inherit; font-size: 14px; cursor: pointer; }
.login-source [aria-pressed="true"] { background: var(--el-bg-color); color: var(--el-text-color-primary); font-weight: 600; box-shadow: 0 1px 4px #10182718; }
.hint, .error { font-size: 13px; line-height: 1.6; color: var(--medai-muted); margin: 12px 0 0; }
.error { color: var(--el-color-danger); margin: 0 0 12px; }
.login-form { display: grid; gap: 18px; margin-top: 28px; }
.login-form :deep(.el-form-item) { margin-bottom: 0; }
.submit { width: 100%; }
.submit-icon { margin-left: 6px; }
</style>

