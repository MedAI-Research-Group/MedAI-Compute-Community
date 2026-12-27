<template>
  <section class="space-y-2">
    <strong>个人 SSH 公钥</strong>
    <p class="text-sm leading-relaxed">公钥适用于本人启用公钥认证的实例。只粘贴 .pub 文件的一行内容，切勿上传私钥。撤销后，使用该密钥的连接将在下次复核时关闭。</p>
    <div v-for="key in keys" :key="key.id" class="flex items-center gap-2">
      <code class="min-w-0 flex-1 break-all text-xs">{{ key.fingerprint }}</code>
      <el-popconfirm title="撤销这把公钥并断开相关连接？" confirm-button-text="撤销" cancel-button-text="取消" @confirm="change(key.id)">
        <template #reference><el-button type="danger" link :disabled="busy">撤销</el-button></template>
      </el-popconfirm>
    </div>
    <el-input v-model="publicKey" type="textarea" :rows="2" maxlength="8192" aria-label="OpenSSH 公钥" placeholder="ssh-ed25519 AAAA…" />
    <el-button :disabled="busy || !publicKey.trim()" @click="change()">登记公钥</el-button>
  </section>
</template>

<script setup>
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { listSSHKeys, registerSSHKey, revokeSSHKey } from '@/api/instance/instance'

const publicKey = ref('')
const keys = ref([])
const busy = ref(false)

async function refresh() {
  const result = await listSSHKeys()
  if (result.code === 0) keys.value = result.data
}

async function change(id) {
  if (busy.value) return
  busy.value = true
  try {
    const result = await (id ? revokeSSHKey(id) : registerSSHKey(publicKey.value.trim()))
    if (result.code === 0) {
      publicKey.value = ''
      ElMessage.success(id ? '已撤销公钥' : '已登记公钥')
      await refresh()
    }
  } finally {
    busy.value = false
  }
}

onMounted(refresh)
</script>
