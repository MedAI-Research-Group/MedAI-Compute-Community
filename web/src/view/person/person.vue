<template>
  <div class="profile">
    <section class="medai-card">
      <h1>个人信息</h1>
      <dl>
        <div><dt>用户名</dt><dd>{{ user.userInfo.userName }}</dd></div>
        <div><dt>角色</dt><dd>{{ user.userInfo.authority?.authorityName }}</dd></div>
      </dl>
      <el-form label-position="top" @submit.prevent="save">
        <el-form-item label="昵称"><el-input v-model.trim="profile.nickName" maxlength="48" required /></el-form-item>
        <el-form-item label="电子邮箱"><el-input v-model.trim="profile.email" type="email" /></el-form-item>
        <el-form-item label="电话"><el-input v-model.trim="profile.phone" /></el-form-item>
        <el-button type="primary" native-type="submit" :loading="saving">保存</el-button>
      </el-form>
    </section>
    <section class="medai-card">
      <h2>修改密码</h2>
      <el-form label-position="top" @submit.prevent="savePassword">
        <el-form-item label="当前密码"><el-input v-model="password" type="password" autocomplete="current-password" show-password required /></el-form-item>
        <el-form-item label="新密码"><el-input v-model="newPassword" type="password" autocomplete="new-password" show-password minlength="12" maxlength="72" required /></el-form-item>
        <el-button type="primary" native-type="submit" :loading="changing">更新密码</el-button>
      </el-form>
    </section>
  </div>
</template>

<script setup>
import { reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { setSelfInfo, changePassword } from '@/api/user'
import { useUserStore } from '@/pinia/modules/user'

const user = useUserStore()
const profile = reactive({
  nickName: user.userInfo.nickName || '',
  email: user.userInfo.email || '',
  phone: user.userInfo.phone || ''
})
const password = ref('')
const newPassword = ref('')
const saving = ref(false)
const changing = ref(false)

async function save() {
  saving.value = true
  try {
    const response = await setSelfInfo(profile)
    if (response.code === 0) {
      await user.GetUserInfo()
      ElMessage.success('个人信息已保存')
    }
  } finally {
    saving.value = false
  }
}

async function savePassword() {
  changing.value = true
  try {
    const response = await changePassword({ password: password.value, newPassword: newPassword.value })
    if (response.code === 0) {
      password.value = ''
      newPassword.value = ''
      ElMessage.success('密码已更新')
    }
  } finally {
    changing.value = false
  }
}
</script>

<style scoped>
.profile { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 320px), 1fr)); gap: 18px; max-width: 1000px; margin-inline: auto; align-items: start; }
section { padding: clamp(18px, 2.4vw, 30px); }
h1, h2 { margin: 0 0 18px; font-size: 18px; }
dl { padding: 14px 16px 4px; border-radius: 14px; background: var(--medai-secondary); overflow-wrap: anywhere; }
dl > div { display: flex; gap: 16px; margin-bottom: 10px; font-size: 14px; }
dt { color: var(--medai-muted); }
dd { margin: 0; }
</style>

