<template>
  <section class="panel">
    <header class="row"><h2>服务器来源授权</h2><button @click="$emit('close')">返回</button></header>
    <p class="hint">管理员先在服务端配置来源。这里只填写配置别名和允许读取的相对目录，无需输入主机密码或私钥。</p>
    <form @submit.prevent="change('grant', draft)">
      <div class="form-grid">
        <label>成员账号 ID<input v-model.number="draft.ownerId" type="number" min="1" required></label>
        <label>来源类型<select v-model="draft.source"><option value="server">服务器目录</option><option value="remote">远程服务器</option></select></label>
        <label>显示名称<input v-model.trim="draft.label" required></label>
        <label>配置别名<input v-model.trim="draft.profile" required></label>
        <label>允许的相对目录<input v-model.trim="draft.path" placeholder="留空表示配置所指的根目录"></label>
      </div>
      <button class="primary" :disabled="busy">登记来源</button>
    </form>
    <p v-if="error" role="alert">{{ error }}</p>
    <article v-for="s in sources" :key="s.id" class="row">
      <strong>{{ s.label }} · 账号 #{{ s.ownerId }}</strong><span>{{ s.profile }} / {{ s.path }}</span>
      <button :disabled="busy" @click="revoke(s)">撤销授权</button>
    </article>
  </section>
</template>
<script setup>
import { reactive, ref } from 'vue'
import { ElMessageBox } from 'element-plus'
import { request } from './transfer'

defineProps({ sources: Array })
const emit = defineEmits(['close', 'changed'])
const draft = reactive({ source: 'server', label: '', profile: '', path: '', ownerId: undefined })
const busy = ref(false)
const error = ref('')
async function change(action, fields) {
  busy.value = true
  error.value = ''
  try {
    await request(action, fields)
    emit('changed')
  } catch (e) {
    error.value = e.message
  } finally { busy.value = false }
}
async function revoke(item) {
  if (await ElMessageBox.confirm('撤销后，关联任务将无法继续读取该来源。', '撤销授权').catch(() => false)) {
    await change('revoke', { id: item.id })
  }
}
</script>
