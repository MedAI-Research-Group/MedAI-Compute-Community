<template>
  <el-button link type="primary" :loading="busy" @click="open()">VS Code</el-button>
  <el-dialog v-model="visible" append-to-body destroy-on-close title="VS Code Remote-SSH" width="min(500px,94vw)" top="8vh">
    <section class="remote">
      <div class="target">
        <el-icon :size="20"><Monitor /></el-icon>
        <strong>{{ row.name || '实例 #' + row.ID }}</strong>
        <code v-if="row.hasWorkspace">/data</code>
      </div>
      <p v-if="info?.reason" role="alert">{{ info.reason }}</p>
      <p v-else-if="mobile">请在电脑上打开 VS Code。手机可使用网页文件和终端。</p>
      <p v-else-if="!launch" role="alert">连接信息不完整，请核对实例状态和工作目录。</p>
      <p v-else-if="changed" role="alert">连接配置已变化。请核对网关指纹后重新打开。</p>
      <div v-else class="instructions">
        <strong>{{ loginPrompt[mode] }}</strong>
        <p>浏览器询问时，请允许打开 VS Code。首次选择远程平台时选 Linux，连接后会自动打开 /data。</p>
        <p v-if="info.componentCache">首次连接或升级后，平台会尝试准备匹配的组件，请保留连接窗口。</p>
      </div>
      <el-button v-if="launch" type="primary" :icon="TopRight" :loading="busy" @click="open(true)">重新打开 VS Code</el-button>
      <div v-if="info?.fingerprint" class="fingerprint">
        <span>首次连接请核对网关指纹</span>
        <code>{{ info.fingerprint }}</code>
      </div>
      <details :open="mobile || !gatewayAddress(info)">
        <summary>{{ launch ? '打不开 VS Code？' : '手动连接信息' }}</summary>
        <p>电脑需安装桌面版 VS Code、Remote - SSH 和 OpenSSH。</p>
        <p v-if="gatewayAddress(info)">实例网关 <code>{{ gatewayAddress(info) }}</code>。若提示密码错误，请先核对 Remote-SSH 输出中的连接端口。</p>
        <p v-if="info?.componentCache">若下载失败，请核对工作目录剩余额度，并将「帮助 → 关于」中的提交 ID 发给管理员核对缓存。仅支持 Linux x64 稳定版。</p>
        <p v-else>若提示「未能下载 VS Code 服务器」，请检查微软更新站点的网络连接，或联系管理员预装匹配版本。</p>
        <p>{{ authHints[mode] }}</p>
        <p v-if="config">将下方内容加入 ~/.ssh/config<span v-if="mode !== 'password'">，按需修改私钥路径</span>。在 Remote-SSH 中选择该别名并打开 /data。</p>
        <textarea v-if="config" aria-label="SSH 配置" readonly rows="8" :value="config" @focus="$event.target.select()" />
        <textarea v-else aria-label="连接信息" readonly rows="2" :value="summary" @focus="$event.target.select()" />
        <el-button @click="copy">{{ config ? '复制配置' : '复制连接信息' }}</el-button>
      </details>
      <footer>
        <el-button link :icon="Key" @click="visible = false; $emit('ssh')">管理 SSH 认证</el-button>
        <el-button link :icon="FolderOpened" :disabled="!row.hasWorkspace" @click="visible = false; $emit('files')">网页文件</el-button>
        <el-button link :icon="Platform" :disabled="row.containerStatus !== 'running'" @click="visible = false; $emit('terminal')">网页终端</el-button>
      </footer>
    </section>
  </el-dialog>
</template>

<script setup>
import { computed, ref, watch, onBeforeUnmount } from 'vue'
import { FolderOpened, Key, Monitor, Platform, TopRight } from '@element-plus/icons-vue'
import { authHints } from './sshAuth'
import { gatewayAddress, validTarget, vscodeURI } from './remoteSSH.js'
import service from '@/utils/request'
import { useMediaQuery } from '@vueuse/core'
import { ElMessage } from 'element-plus'
import { copyText } from '@/utils/copyText'

const props = defineProps({ row: { type: Object, required: true } })
defineEmits(['files', 'ssh', 'terminal'])
const busy = ref(false)
const visible = ref(false)
const info = ref()
const mode = computed(() => info.value?.sshAuthMode || props.row.sshAuthMode || 'both')
const loginPrompt = {
  password: '请在 VS Code 中输入实例密码',
  key: '请在 VS Code 中使用本机 SSH 密钥登录',
  both: '请在 VS Code 中使用 SSH 密钥并输入实例密码'
}
const changed = ref(false)
const mobile = useMediaQuery('(max-width: 800px), (pointer: coarse)')
const summary = computed(() =>
  `SSH 网关 ${gatewayAddress(info.value) || '地址无效，请联系管理员'} · 实例 #${props.row.ID} · /data`)
async function copy() {
  try {
    await copyText(config.value || summary.value)
    ElMessage.success('已复制')
  } catch {
    ElMessage.warning('请选中连接信息手动复制')
  }
}
let revision = 0
function invalidate() {
  revision++
  visible.value = false
  info.value = null
  busy.value = false
}
onBeforeUnmount(invalidate)
watch([() => props.row.ID, () => props.row.userId, () => props.row.containerId,
  () => props.row.containerStatus, () => props.row.hasWorkspace, () => props.row.sshAuthMode], invalidate, { flush: 'sync' })
const config = computed(() => {
  const t = info.value
  if (!validTarget(props.row, t)) return ''
  return [
    'Host medai-' + t.username, '    HostName ' + t.host, '    Port ' + t.port, '    User ' + t.username,
    ...(mode.value === 'password'
      ? ['    PubkeyAuthentication no', '    PreferredAuthentications password']
      : ['    IdentityFile ~/.ssh/id_ed25519', '    IdentitiesOnly yes',
        '    PreferredAuthentications ' + (mode.value === 'key' ? 'publickey' : 'publickey,password')]),
    '    ForwardAgent no', '    ControlMaster no'
  ].join('\n')
})
const launch = computed(() => vscodeURI(props.row, info.value, mobile.value))

const signature = computed(() => JSON.stringify([info.value?.username, info.value?.host, info.value?.port, info.value?.fingerprint, mode.value]))
async function open(retry = false) {
  if (busy.value) return
  const current = ++revision
  const previous = signature.value
  busy.value = true
  changed.value = false
  try {
    const { code, data } = await service({ url: '/instance/remoteSSH', method: 'get', params: { ID: props.row.ID } })
    if (current !== revision || (retry && !visible.value)) return
    if (code !== 0 || data?.ownerId !== props.row.userId || data?.instanceId !== props.row.ID) {
      invalidate()
      return
    }
    info.value = data
    visible.value = true
    changed.value = retry && previous !== signature.value
    if (launch.value && !changed.value) {
      const link = document.createElement('a')
      link.href = launch.value
      try { link.click() } catch { ElMessage.warning('请手动打开 Remote-SSH') }
    }
  } catch {
    if (current === revision) invalidate()
  } finally {
    if (current === revision) busy.value = false
  }
}
</script>

<style scoped>
.remote { display: grid; grid-template-columns: minmax(0, 1fr); gap: 16px; overflow-wrap: anywhere; line-height: 1.6; }
.remote p { margin: 0; }
.target { display: flex; align-items: center; gap: 10px; padding: 12px; border-radius: 10px; background: var(--medai-secondary); }
.target .el-icon { flex-shrink: 0; color: var(--medai-primary); }
.target code { margin-left: auto; flex-shrink: 0; }
.instructions strong { font-size: 16px; }
.instructions p, details p { margin-top: 6px; color: var(--medai-muted); }
.remote > .el-button { height: 40px; }
.fingerprint { display: grid; gap: 3px; font-size: 12px; color: var(--medai-muted); }
.fingerprint code { user-select: all; }
summary { color: var(--medai-primary); cursor: pointer; }
textarea { box-sizing: border-box; width: 100%; font: 12px/1.5 monospace; padding: 8px; margin: 10px 0; border: 1px solid var(--medai-border); border-radius: 8px; color: inherit; background: var(--medai-secondary); }
footer { display: flex; justify-content: space-between; flex-wrap: wrap; gap: 8px; padding-top: 12px; border-top: 1px solid var(--medai-border); }
footer .el-button { margin: 0; font-size: 13px; }
</style>
