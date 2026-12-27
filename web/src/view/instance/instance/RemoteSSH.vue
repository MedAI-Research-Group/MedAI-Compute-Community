<template>
  <el-button link type="primary" :loading="busy" @click="open()">VS Code</el-button>
  <el-dialog v-model="visible" append-to-body destroy-on-close title="VS Code Remote-SSH" width="min(540px,94vw)" top="5vh">
    <section class="remote">
      <p>安装桌面版 VS Code、Remote - SSH 和 OpenSSH。{{ authHints[mode] }}</p>
      <p v-if="config">将下方内容加入 ~/.ssh/config<span v-if="mode !== 'password'">，按需修改私钥路径</span>。连接时核对网关指纹。</p>
      <p v-else>在电脑上重新打开此入口获取最新配置。请勿分享登录凭据。</p>
      <p>{{ info?.fingerprint }}</p>
      <textarea v-if="config" aria-label="SSH 配置" readonly rows="8" :value="config" @focus="$event.target.select()" />
      <textarea v-else aria-label="连接信息" readonly rows="2" :value="summary" @focus="$event.target.select()" />
      <el-button @click="copy">{{ config ? '复制配置' : '复制连接信息' }}</el-button>
      <p v-if="info?.reason">{{ info.reason }}</p>
      <p v-if="changed" role="alert">配置已变化，请更新本机配置并重新核对指纹。</p>
      <label v-if="config && !mobile">
        <input type="checkbox" :checked="remembered" @change="remember($event.target.checked)">
        此电脑已配置，下次点击直接打开
      </label>
      <a v-if="launch" :href="launch" @click.prevent="open(true)">打开 VS Code</a>
      <p v-if="mobile">手机请使用网页入口，或复制配置到电脑。</p>
      <p v-else>若未唤起，请在 Remote-SSH 中选择配置的主机并打开 /data，或直接使用网页入口。</p>
      <div>
        <el-button @click="visible = false; $emit('ssh')">管理 SSH 认证</el-button>
        <el-button :disabled="!row.hasWorkspace" @click="visible = false; $emit('files')">网页文件</el-button>
        <el-button :disabled="row.containerStatus !== 'running'" @click="visible = false; $emit('terminal')">网页终端</el-button>
      </div>
    </section>
  </el-dialog>
</template>

<script setup>
import { computed, ref, watch, onBeforeUnmount } from 'vue'
import { authHints } from './sshAuth'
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
const changed = ref(false)
const mobile = useMediaQuery('(max-width: 800px), (pointer: coarse)')
const gateway = computed(() => {
  const t = info.value
  if (!t || typeof t.host !== 'string' || !/^[a-zA-Z0-9:][a-zA-Z0-9.:-]*$/.test(t.host) ||
    !Number.isInteger(t.port) || t.port < 1 || t.port > 65535) return ''
  return t.host + ':' + t.port
})
const summary = computed(() =>
  `SSH 网关 ${gateway.value || '地址无效，请联系管理员'} · 实例 #${props.row.ID} · /data`)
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
  if (!gateway.value || !/^inst-[1-9]\d*-[a-f0-9]{32}$/.test(t.username) ||
    !t.username.startsWith('inst-' + props.row.ID + '-')) return ''
  return [
    'Host medai-' + t.username, '    HostName ' + t.host, '    Port ' + t.port, '    User ' + t.username,
    ...(mode.value === 'password'
      ? ['    PubkeyAuthentication no', '    PreferredAuthentications password']
      : ['    IdentityFile ~/.ssh/id_ed25519', '    IdentitiesOnly yes',
        '    PreferredAuthentications ' + (mode.value === 'key' ? 'publickey' : 'publickey,password')]),
    '    ForwardAgent no', '    ControlMaster no'
  ].join('\n')
})
const launch = computed(() => !mobile.value && config.value && info.value.ready && info.value.fingerprint &&
  props.row.containerStatus === 'running' && props.row.hasWorkspace
  ? 'vscode://vscode-remote/ssh-remote+medai-' + info.value.username + '/data' : '')

const signature = computed(() => JSON.stringify([info.value?.username, info.value?.host, info.value?.port, info.value?.fingerprint, mode.value]))
const preference = computed(() => 'remote-ssh:' + props.row.userId + ':' + props.row.ID)
const remembered = ref(false)
function remember(enabled) {
  try {
    if (enabled) localStorage.setItem(preference.value, signature.value)
    else localStorage.removeItem(preference.value)
    remembered.value = enabled
  } catch {
    remembered.value = false
    ElMessage.warning('浏览器未允许保存设置，请手动打开')
  }
}
async function open(confirm = false) {
  if (busy.value) return
  const current = ++revision
  const previous = signature.value
  busy.value = true
  changed.value = false
  try {
    const { code, data } = await service({ url: '/instance/remoteSSH', method: 'get', params: { ID: props.row.ID } })
    if (current !== revision || (confirm && !visible.value)) return
    if (code !== 0 || data?.ownerId !== props.row.userId || data?.instanceId !== props.row.ID) {
      invalidate()
      return
    }
    info.value = data
    visible.value = true
    let saved
    try { saved = localStorage.getItem(preference.value) } catch { /* Manual launch still works. */ }
    remembered.value = saved === signature.value
    changed.value = confirm ? previous !== signature.value : Boolean(saved && config.value && !remembered.value)
    if (launch.value && !changed.value && (confirm || remembered.value)) {
      try { window.location.assign(launch.value) } catch { ElMessage.warning('请手动打开 Remote-SSH') }
    }
  } catch {
    if (current === revision) invalidate()
  } finally {
    if (current === revision) busy.value = false
  }
}
</script>

<style scoped>
.remote { display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; overflow-wrap: anywhere; line-height: 1.6; }
textarea { box-sizing: border-box; width: 100%; font: 13px/1.5 monospace; padding: 6px; }
a { color: var(--el-color-primary); text-decoration: underline; }
.remote div { display: flex; flex-wrap: wrap; gap: 8px; }
.remote div :deep(button) { margin: 0; }
</style>
