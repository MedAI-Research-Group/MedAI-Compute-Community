<template>
  <section class="host-files">
    <header class="host-files-heading">
      <h1>宿主机文件</h1>
      <el-button v-if="user.isAdmin && sshTarget" @click="adminFilesOpen = true">整机文件管理</el-button>
    </header>
    <FileManager :writable="user.isAdmin" :bookmarks="bookmarks" initial-path="/data" />

    <el-dialog v-if="user.isAdmin && sshTarget" v-model="adminFilesOpen" title="整机文件管理" width="min(600px, 92vw)">
      <p>在本机终端运行 SSH 命令，输入服务器密码后保持终端打开。</p>
      <el-input :model-value="sshCommand" readonly aria-label="SSH 连接命令">
        <template #append>
          <el-button @click="copyCommand">复制</el-button>
        </template>
      </el-input>
      <p>打开文件管理后，使用服务器管理员账号登录并启用「管理访问」。</p>
      <template #footer>
        <el-button tag="a" type="primary" href="http://127.0.0.1:19090/files" target="_blank" rel="noopener noreferrer">
          打开整机文件
        </el-button>
      </template>
    </el-dialog>
  </section>
</template>

<script setup>
import { ref } from 'vue'
import { ElMessage } from 'element-plus'
import FileManager from '@/components/fileManager/index.vue'
import { useUserStore } from '@/pinia/modules/user'
import { copyText } from '@/utils/copyText'
import { sshTarget } from '@/utils/siteConfig'

const user = useUserStore()
const adminFilesOpen = ref(false)
const sshCommand = `ssh -N -o BatchMode=no -o PreferredAuthentications=password -o ExitOnForwardFailure=yes -L 127.0.0.1:19090:127.0.0.1:9090 ${sshTarget}`
const bookmarks = [
  { label: '实例工作区', path: '/data/medai-tianqi/data/workspaces' },
  { label: '数据集库', path: '/data/datasets' },
  { label: '/data', path: '/data' },
  { label: '/', path: '/' }
]

async function copyCommand() {
  try {
    await copyText(sshCommand)
    ElMessage.success('已复制 SSH 命令')
  } catch {
    ElMessage.warning('请手动复制 SSH 命令')
  }
}
</script>

<style scoped>
.host-files-heading { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; margin-bottom: 24px; }
h1 { font-size: var(--medai-title-size); margin: 0; letter-spacing: -.04em; }
</style>
