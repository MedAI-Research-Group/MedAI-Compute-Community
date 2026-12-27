<template>
  <el-dialog v-model="visible" title="算力登录密码" width="min(420px, 92vw)" append-to-body destroy-on-close @close="clear">
    <p>算力登录名：<strong>{{ status.username }}</strong></p>
    <p v-if="status.hasPassword">已设置算力登录密码，可直接使用此登录名登录。</p>
    <p v-else-if="!status.canSet">请从 MedAI-Pulse 重新进入算力平台，并在 5 分钟内设置密码。</p>
    <el-form v-else label-position="top" @submit.prevent="save">
      <p>仅用于登录算力平台，不会修改实例 SSH 密码。</p>
      <el-form-item label="新密码" for="compute-password">
        <el-input id="compute-password" v-model="password" type="password" autocomplete="new-password" placeholder="至少 8 个字符，最多 72 字节" show-password />
      </el-form-item>
      <el-form-item label="确认新密码" for="compute-password-confirm">
        <el-input id="compute-password-confirm" v-model="confirmation" type="password" autocomplete="new-password" show-password />
      </el-form-item>
      <el-button type="primary" native-type="submit" :loading="saving">设置密码</el-button>
    </el-form>
  </el-dialog>
</template>

<script setup>
import { ref } from 'vue'
import { ElMessage } from 'element-plus'
import service from '@/utils/request'

const url = '/user/localPassword'
const visible = ref(false)
const status = ref({})
const password = ref('')
const confirmation = ref('')
const saving = ref(false)

function clear() {
  password.value = ''
  confirmation.value = ''
}

async function open() {
  const result = await service.get(url)
  if (result.code !== 0) return
  status.value = result.data
  visible.value = true
}

async function save() {
  if (saving.value) return
  if ([...password.value.trim()].length < 8 || new TextEncoder().encode(password.value).length > 72) {
    return ElMessage.warning('密码至少需要 8 个字符，最多 72 字节。')
  }
  if (password.value !== confirmation.value) return ElMessage.warning('两次输入的密码不一致')
  saving.value = true
  try {
    const result = await service.post(url, { username: status.value.username, password: password.value })
    if (result.code === 0) {
      visible.value = false
      ElMessage.success('算力登录密码已设置')
    }
  } finally {
    clear()
    saving.value = false
  }
}

defineExpose({ open })
</script>
