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
    <slot name="details" />
    <el-button v-if="owned" :disabled="!row.hasWorkspace" @click="$emit('files', row)">文件</el-button>
    <template v-if="owned && user.isSelfServiceMember">
      <el-button type="primary" :disabled="!row.containerId || row.containerStatus !== 'running'" @click="$emit('terminal', row)">网页终端</el-button>
      <el-button link type="primary" :disabled="!row.containerId" @click="$emit('logs', row)">日志</el-button>
      <el-button link type="primary" @click="$emit('ssh', row)">SSH连接</el-button>
      <RemoteSSH :row="row" @files="$emit('files', row)" @ssh="$emit('ssh', row)" @terminal="$emit('terminal', row)" />
      <Training v-if="user.canManageInstances && row.containerId" :row="row">{{ detail ? '训练日志' : '训练' }}</Training>
      <Jupyter v-if="user.canManageInstances && row.containerId" :row="row" />
      <slot :row="row" />
    </template>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { useUserStore } from '@/pinia'
import Training from './Training.vue'
import RemoteSSH from './RemoteSSH.vue'
import Jupyter from './Jupyter.vue'

const props = defineProps({ row: { type: Object, required: true }, detail: Boolean })
defineEmits(['files', 'terminal', 'logs', 'ssh'])
const user = useUserStore()
const owned = computed(() => !!props.row.userId && props.row.userId === user.userInfo.ID)
const stopped = computed(() => ['exited', 'stopped', 'created'].includes(props.row.containerStatus))
</script>

<style scoped>
.entries { display: flex; align-items: center; gap: 6px 14px; flex-wrap: wrap; margin: 10px 0; }
.entries :deep(.el-button) { margin: 0; min-height: 36px; }
p { margin: 5px 0; font-size: 13px; color: var(--el-text-color-regular); }
a { color: var(--el-color-primary); }
</style>
