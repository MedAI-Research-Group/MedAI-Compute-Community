<template>
  <section class="ssh-page">
    <header class="heading"><h1>SSH 管理</h1><el-button :loading="loading" @click="refresh">刷新</el-button></header>
    <HostAccount ref="accountPanel" />
    <div v-if="overview" class="overview">
      <article class="medai-card card">
        <h2>宿主机 SSH</h2>
        <dl class="details">
          <dt>sshd 状态</dt><dd>{{ overview.sshd.unavailable ? '暂不可用' : overview.sshd.running ? '监听中' : '未监听' }}</dd>
          <dt>端口</dt><dd>{{ overview.sshd.ports.join('、') || '—' }}</dd>
          <dt>活跃连接</dt><dd>{{ overview.sshd.sessions.length }}</dd>
        </dl>
        <el-alert v-if="overview.sshd.unavailable" :title="overview.sshd.unavailable" type="warning" :closable="false" />
        <el-table v-else-if="overview.sshd.sessions.length" :data="overview.sshd.sessions" size="small" max-height="190">
          <el-table-column prop="remote" label="远程地址" min-width="140" />
          <el-table-column prop="local" label="本地地址" min-width="140" />
        </el-table>
      </article>
      <article class="medai-card card">
        <h2>算力平台跳板机</h2>
        <dl class="details">
          <dt>状态</dt><dd>{{ overview.jumpbox.running ? '运行中' : overview.jumpbox.enabled ? '未运行' : '未启用' }}</dd>
          <dt>地址</dt><dd><code>{{ overview.jumpbox.host }}:{{ overview.jumpbox.port }}</code></dd>
          <dt>SHA-256 指纹</dt><dd><code>{{ overview.jumpbox.fingerprint || '—' }}</code></dd>
          <dt>活跃连接</dt><dd>{{ overview.jumpbox.activeConnections }}</dd>
        </dl>
      </article>
    </div>
    <article class="medai-card card">
      <h2>实例 SSH 认证</h2>
      <p>实例所有者可在「SSH连接」中更改认证方式或重置密码。</p>
      <el-table v-loading="loading" :data="overview?.instances || []" row-key="id" empty-text="暂无实例">
        <el-table-column prop="id" label="ID" width="65" />
        <el-table-column prop="name" label="实例" min-width="125" show-overflow-tooltip />
        <el-table-column prop="userName" label="所属用户" min-width="110" />
        <el-table-column label="容器状态" width="100"><template #default="{ row }">{{ labels[row.containerStatus] || row.containerStatus || '—' }}</template></el-table-column>
        <el-table-column label="认证方式" width="120">
          <template #default="{ row }">{{ authLabels[row.sshAuthMode || 'both'] }}</template>
        </el-table-column>
        <el-table-column label="密码状态" width="105">
          <template #default="{ row }"><span v-if="row.sshAuthMode === 'key'">未启用</span><el-tag v-else :type="row.hasSshPassword ? 'success' : 'info'">{{ row.hasSshPassword ? '已设置' : '未设置' }}</el-tag></template>
        </el-table-column>
        <el-table-column prop="sshCommand" label="直连命令" min-width="245" show-overflow-tooltip />
        <el-table-column label="操作" width="173" fixed="right">
          <template #default="{ row }">
            <el-button type="primary" link @click="copy(row.sshCommand, '命令')">复制命令</el-button>
            <el-button v-if="row.canReset && row.sshAuthMode !== 'key'" type="warning" link @click="prepareReset(row)">重置密码</el-button>
          </template>
        </el-table-column>
      </el-table>
    </article>

    <el-dialog v-model="resetOpen" title="重置容器 SSH 密码" width="min(500px, 94vw)" @closed="password = ''">
      <el-form label-position="top" @submit.prevent="reset">
        <el-form-item label="实例">{{ target?.name }}（inst-{{ target?.id }}）</el-form-item>
        <el-form-item label="新密码"><SshPasswordField v-model="password" :disabled="saving" /></el-form-item>
        <el-button native-type="submit" type="primary" :loading="saving" :disabled="!isValidSshPassword(password)">重置密码</el-button>
      </el-form>
    </el-dialog>
    <el-dialog :model-value="Boolean(credentials)" title="容器 SSH 凭据" width="min(530px, 94vw)" @close="credentials = null">
      <el-form v-if="credentials" label-position="top">
        <el-form-item label="直连命令">
          <el-input :model-value="credentials.sshCommand" readonly>
            <template #append><el-button @click="copy(credentials.sshCommand, '命令')">复制</el-button></template>
          </el-input>
        </el-form-item>
        <el-form-item :label="credentials.canRevealSshPassword ? '容器 SSH 密码（可在「SSH连接」中再次查看）' : '容器 SSH 密码（仅显示一次）'">
          <el-input :model-value="credentials.initialSshPassword" readonly type="password" show-password>
            <template #append><el-button @click="copy(credentials.initialSshPassword, '密码')">复制</el-button></template>
          </el-input>
        </el-form-item>
      </el-form>
    </el-dialog>
  </section>
</template>

<script setup>
import { onMounted, ref, shallowRef } from 'vue'
import { ElMessage } from 'element-plus'
import { getHostSSH } from '@/api/hostSystem'
import HostAccount from './HostAccount.vue'
import { resetInstancePassword } from '@/api/instance/instance'
import { copyText } from '@/utils/copyText'
import { authLabels } from '@/view/instance/instance/sshAuth'
import SshPasswordField, { isValidSshPassword } from '@/view/instance/instance/sshPasswordField.vue'

const labels = { running: '运行中', exited: '已停止', stopped: '已停止', paused: '已暂停', created: '已创建' }
const overview = shallowRef()
const accountPanel = ref()
const target = shallowRef()
const credentials = shallowRef()
const resetOpen = ref(false)
const loading = ref(false)
const saving = ref(false)
const password = ref('')

async function refresh() {
  accountPanel.value?.refresh()
  loading.value = true
  try {
    const result = await getHostSSH()
    if (result.code === 0) overview.value = result.data
  } finally {
    loading.value = false
  }
}

function prepareReset(row) {
  target.value = row
  password.value = ''
  resetOpen.value = true
}

async function reset() {
  if (saving.value || !target.value || !isValidSshPassword(password.value)) return
  saving.value = true
  try {
    const result = await resetInstancePassword({ id: target.value.id, sshPassword: password.value })
    if (result.code === 0) {
      resetOpen.value = false
      credentials.value = result.data
      await refresh()
    }
  } finally {
    saving.value = false
  }
}

async function copy(value, label) {
  try {
    await copyText(value)
    ElMessage.success('已复制' + label)
  } catch {
    ElMessage.error('复制失败，请选中' + label + '后复制')
  }
}

onMounted(refresh)
</script>

<style scoped>
.ssh-page { display: grid; gap: 15px; }
.heading { display: flex; align-items: center; justify-content: space-between; }
h1 { margin: 0; font-size: var(--medai-title-size); letter-spacing: -.04em; }
h2 { margin: 0 0 12px; font-size: 16px; }
.card { padding: clamp(16px, 2vw, 22px); min-width: 0; }
.overview { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 15px; }
.details { padding: 14px; border-radius: 14px; background: var(--medai-secondary); display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 9px 16px; margin: 0 0 10px; font-size: 13px; }
dt { color: var(--medai-muted); }
dd { margin: 0; overflow-wrap: anywhere; }
@media (max-width: 750px) { .overview { grid-template-columns: minmax(0, 1fr); } }
</style>
