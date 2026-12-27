<template>
  <section class="picked ssh-upload" aria-label="SSH 直传">
    <h3>从 Linux 服务器直传</h3>
    <p v-if="job.state === 'preparing'">无需创建实例或配置远程来源。请在存放数据的服务器上打开终端，确保已安装 Python 3 和 OpenSSH 客户端。</p>
    <p v-else-if="job.state === 'pending'">已收到清单。请保持终端运行，管理员批准后将自动开始上传。</p>
    <p v-else-if="['paused', 'failed'].includes(job.state)">先在本页点击“继续传输”，再到源服务器重新运行命令，选择原文件或目录。</p>
    <p v-else>已获批准。请保持终端运行，上传完成后平台会自动校验并入库。</p>
    <p v-if="!command" role="alert">SSH 服务暂不可用或连接信息不完整，请刷新页面或联系管理员。</p>
    <template v-else>
      <div class="facts">
        <div><small>SSH 地址</small><code>{{ ssh.host }}</code></div>
        <div><small>端口</small>{{ ssh.port }}</div>
        <div><small>用户名</small><code>upload-{{ job.id }}</code></div>
      </div>
      <p>主机指纹　<code>{{ ssh.fingerprint }}</code></p>
      <div class="row">
        <button class="primary" @click="copy(command, '命令')">复制命令</button>
        <button v-if="code" @click="copy(code, '上传码')">复制上传码</button>
        <button :disabled="resetting" @click="reset">重置上传码</button>
      </div>
      <p v-if="feedback" role="status">{{ feedback }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <details>
        <summary>查看完整命令</summary>
        <textarea aria-label="直传命令" :value="command" readonly rows="6" @focus="$event.target.select()" />
      </details>
      <p v-if="code">临时上传码　<code class="secret">{{ code }}</code>　仅本次显示，请勿转发。</p>
      <p v-else>页面不保存上传码。若已遗失或过期，请重置后重新运行命令。</p>
      <p>上传码有效期为 24 小时<span v-if="job.sshCodeExpiresAt">，至 {{ localDateTime(job.sshCodeExpiresAt) }}</span>。</p>
      <ol>
        <li>在源服务器粘贴并运行命令，按提示输入文件或目录路径，无需引号。</li>
        <li>首次连接请核对主机指纹，不一致请停止。SSH 提示输入密码时，粘贴临时上传码。</li>
        <li>命令会提交清单并等待审批。请保持终端开启，断线后可用原路径重跑命令续传。</li>
      </ol>
    </template>
  </section>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue'
import { ElMessageBox } from 'element-plus'
import { localDateTime } from '@/utils/hostFormat'
import { copyText } from '@/utils/copyText'
import { request } from './transfer'
import { sshCommand } from './sshCommand'

const props = defineProps({ job: Object, ssh: Object, initialCode: String })
const emit = defineEmits(['consumed', 'reset'])
const code = ref(props.initialCode)
onMounted(() => emit('consumed'))
const command = computed(() => props.ssh?.running ? sshCommand(props.ssh, props.job.id) : '')
const feedback = ref('')
const error = ref('')
const resetting = ref(false)

async function copy(value, name) {
  feedback.value = error.value = ''
  try {
    await copyText(value)
    feedback.value = name + '已复制'
  } catch {
    error.value = '无法访问剪贴板，请手动选择并复制' + name + '。'
  }
}

async function reset() {
  if (!await ElMessageBox.confirm('旧上传码和现有连接将失效，需要重新运行命令。', '重置上传码').catch(() => false)) return
  resetting.value = true
  feedback.value = error.value = ''
  try {
    const result = await request('sshCode', { id: props.job.id })
    code.value = result.sshCode
    feedback.value = '上传码已重置，请使用新码重新连接。'
    emit('reset')
  } catch (e) {
    error.value = e.message
  } finally {
    resetting.value = false
  }
}
</script>

<style scoped>
.ssh-upload { margin-top: 16px; }
.ssh-upload h3 { margin: 0; }
.ssh-upload ol { list-style: decimal; padding-left: 1.5em; }
.ssh-upload textarea { width: 100%; font-family: monospace; margin-top: 8px; }
.ssh-upload code { user-select: all; }
.secret { font-weight: 600; font-size: 16px; }
</style>
