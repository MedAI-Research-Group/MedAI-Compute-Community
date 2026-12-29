<template>
  <p v-if="!owned">非本人实例，仅可查看实例信息。</p>
  <template v-else>
    <p v-if="user.isReadOnly">历史账号只读。如需开发权限，请联系管理员。</p>
    <p v-else-if="!row.containerId">容器尚未就绪，请刷新状态或联系管理员。</p>
    <p v-else-if="row.containerStatus !== 'running'">
      {{ stopped ? '启动后可使用网页终端。' : '运行状态待核对，请刷新用量。' }}
      <template v-if="!user.canManageInstances">请联系管理员启动实例。</template>
    </p>
    <p v-if="!row.hasWorkspace">工作目录不可用，请在<router-link to="/layout/workDirectories">工作目录</router-link>核对挂载或联系管理员。</p>
  </template>
  <div class="entries">
    <slot v-if="!running" name="power" />
    <ActionMenu v-if="owned && user.canUsePersonalTools" label="连接" :icon="Connection" :primary="running" placement="bottom-start">
      <RemoteSSH :row="row" @files="$emit('files', row)" @ssh="$emit('ssh', row)" @terminal="$emit('terminal', row)" />
      <el-button :disabled="!row.containerId || !running" @click="$emit('terminal', row)">网页终端</el-button>
      <Jupyter v-if="user.canManageInstances && row.containerId" :row="row" />
      <el-button @click="$emit('ssh', row)">SSH连接</el-button>
    </ActionMenu>
    <el-button v-if="owned" :icon="FolderOpened" :disabled="!row.hasWorkspace" @click="$emit('files', row)">文件</el-button>
    <SwitchSpec v-if="!detail && owned && user.canManageInstances && row.containerId"
      :row="row" card @refresh="$emit('refresh')" />
    <slot v-if="running" name="power" />
    <div v-if="!detail || (owned && user.canUsePersonalTools)" class="more">
      <ActionMenu label="更多操作" :icon="MoreFilled" icon-only>
        <slot name="details" />
        <template v-if="owned && user.canUsePersonalTools">
          <el-button :disabled="!row.containerId" @click="$emit('logs', row)">日志</el-button>
          <Training v-if="user.canManageInstances && row.containerId" :row="row">{{ detail ? '训练日志' : '训练' }}</Training>
        </template>
        <slot />
      </ActionMenu>
    </div>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { Connection, FolderOpened, MoreFilled } from '@element-plus/icons-vue'
import ActionMenu from './ActionMenu.vue'
import SwitchSpec from './SwitchSpec.vue'
import { useUserStore } from '@/pinia'
import Training from './Training.vue'
import RemoteSSH from './RemoteSSH.vue'
import Jupyter from './Jupyter.vue'

const props = defineProps({ row: { type: Object, required: true }, detail: Boolean })
defineEmits(['files', 'terminal', 'logs', 'ssh', 'refresh'])
const user = useUserStore()
const owned = computed(() => !!props.row.userId && props.row.userId === user.userInfo.ID)
const running = computed(() => props.row.containerStatus === 'running')
const stopped = computed(() => ['exited', 'stopped', 'created'].includes(props.row.containerStatus))
</script>

<style scoped>
.entries { display: flex; align-items: center; gap: 9px; flex-wrap: wrap; }
.more { margin-left: auto; }
.entries > :deep(.el-button), .more :deep(.menu-trigger) { margin: 0; height: 36px; font-size: 13px; }
.more :deep(.menu-trigger) { padding-inline: 11px; }
@container (max-width: 420px) {
  .entries { gap: 5px; }
  .entries > :deep(.el-button), .more :deep(.menu-trigger) { padding-inline: 8px; font-size: 12px; height: 34px; }
}
@container (max-width: 315px) {
  .entries > :deep(.el-button), .more :deep(.menu-trigger) { padding-inline: 5px; }
  .entries > :deep(.el-button > .el-icon:first-child) { display: none; }
  .entries > :deep(.el-button > span) { margin-left: 0; }
}
p { margin: 5px 0; font-size: 13px; color: var(--el-text-color-regular); }
a { color: var(--el-color-primary); }
</style>
