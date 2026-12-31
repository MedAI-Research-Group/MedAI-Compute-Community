<template>
  <el-button v-if="!headless" @click="open()">存储配额</el-button>
  <el-drawer v-model="visible" title="持久存储配额" size="min(780px, 100vw)" append-to-body>
    <div v-loading="busy" class="quota">
      <div class="controls">
        <el-select v-if="user.isAdmin && !headless" v-model="accountId" filterable placeholder="选择账号" aria-label="查看账号" style="width: 240px">
          <el-option v-for="a in report?.accounts" :key="a.ownerId" :label="a.username + ' · #' + a.ownerId" :value="a.ownerId" />
        </el-select>
        <el-button @click="refresh">刷新用量</el-button>
      </div>
      <p>删除实例会保留工作目录。闲置目录、持久副本与活动目录共用个人上限。只读挂载不重复占用配额。</p>
      <el-alert v-if="failed" type="error" title="无法读取配额，请稍后重试" :closable="false" />
      <p v-if="headless && report && !account" role="status">该账号暂无可管理的存储配额。</p>
      <template v-if="report && account">
        <strong v-if="headless">{{ account.username }} · #{{ accountId }}</strong>
        <section v-for="row in rows" :key="row.kind">
          <h3>{{ row.title }} · {{ row.data.unlimited ? '不设固定上限' : row.data.limitGiB ? row.data.limitGiB + ' GiB' : '未配置' }}
            <el-tag v-if="!row.data.unlimited" :type="row.data.enforced ? 'success' : 'warning'">{{ row.data.enforced ? '硬配额生效' : '仅统计' }}</el-tag>
          </h3>
          <p v-if="row.data.reason" class="warning">{{ row.data.reason }}</p>
          <p v-if="row.data.unknown">部分目录无法统计，分项数据可能不完整。</p>
          <p>已用 {{ displayBytes(row.data.usedBytes) }}
            <template v-if="row.data.unlimited"> · 数据集和模型共用磁盘可用空间</template>
            <template v-else-if="row.data.enforced"> · 剩余 {{ displayBytes(row.data.remainingBytes) }}</template>
            <template v-if="row.kind === 'workspace'"> · 活动 {{ displayBytes(row.data.activeBytes) }} · 闲置 {{ displayBytes(row.data.idleBytes) }}</template>
          </p>
          <el-alert v-if="!row.data.unlimited && row.data.enforced && !row.data.remainingBytes" type="warning" title="已达上限，请下载备份并删除不再需要的文件。" :closable="false" />
          <template v-if="user.isAdmin && !row.data.unlimited">
            <div v-if="!headless" class="controls">
              <span>{{ row.kind === 'public' ? '全平台' : '默认' }}（GiB）</span>
              <el-input-number v-model="defaults[row.kind]" :min="1" :max="4194304" :precision="0" :aria-label="row.title + '默认额度'" />
              <el-button :disabled="!defaults[row.kind]" @click="save(row.kind, 0, defaults[row.kind])">保存</el-button>
            </div>
            <div v-if="row.kind !== 'public'" class="controls">
              <span>{{ row.data.override ? '个人覆盖' : '沿用默认' }}</span>
              <el-input-number v-model="row.data.draft" :min="1" :max="4194304" :precision="0" :aria-label="row.title + '个人额度'" />
              <el-button type="primary" :disabled="!row.data.draft" @click="save(row.kind, accountId, row.data.draft)">保存个人额度</el-button>
              <el-button v-if="row.data.override" link @click="save(row.kind, accountId, null)">恢复默认</el-button>
            </div>
          </template>
        </section>
      </template>
    </div>
  </el-drawer>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useUserStore } from '@/pinia/modules/user'
import { displayBytes } from '@/utils/hostFormat'
import service from '@/utils/request'

const url = '/instance/storageQuota'
const props = defineProps({ headless: Boolean })
const emit = defineEmits(['changed'])
defineExpose({ open })
const user = useUserStore()
const visible = ref(false)
const busy = ref(false)
const failed = ref(false)
const report = ref()
const accountId = ref()
const defaults = ref({})
const account = computed(() => report.value?.accounts.find(a => a.ownerId === accountId.value))
const rows = computed(() => [
  { kind: 'workspace', title: '工作目录', data: account.value.workspace },
  { kind: 'private', title: '私有资源库', data: account.value.private },
  { kind: 'public', title: '公开资源库', data: report.value.public }
].filter(row => !props.headless || row.kind !== 'public'))

function open(ownerId) {
  if (props.headless && !(ownerId > 0)) return
  if (props.headless) accountId.value = ownerId
  visible.value = true
  refresh()
}

async function refresh() {
  busy.value = true
  failed.value = false
  report.value = null
  try {
    const { code, data } = await service.get(url)
    if (code !== 0) return
    defaults.value = { workspace: data.defaults.workspace || undefined, private: data.defaults.private || undefined, public: data.public.limitGiB || undefined }
    for (const a of data.accounts) {
      a.workspace.draft = a.workspace.limitGiB || undefined
      a.private.draft = a.private.limitGiB || undefined
    }
    if (!props.headless && !data.accounts.some(a => a.ownerId === accountId.value)) accountId.value = data.accounts[0]?.ownerId
    report.value = data
  } finally {
    failed.value = !report.value
    busy.value = false
  }
}

async function save(kind, ownerId, limitGiB) {
  busy.value = true
  try {
    const { code } = await service.put(url, { kind, ownerId, limitGiB })
    if (code === 0) {
      ElMessage.success('已保存配额配置，生效情况请查看各项状态')
      emit('changed')
      await refresh()
    }
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.quota { min-height: 120px; line-height: 1.6; }
section { border-top: 1px solid var(--el-border-color); padding: 14px 0; }
.controls, h3 { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.controls, p { margin: 10px 0; }
.warning { color: var(--el-color-warning-dark-2); overflow-wrap: anywhere; }
</style>
