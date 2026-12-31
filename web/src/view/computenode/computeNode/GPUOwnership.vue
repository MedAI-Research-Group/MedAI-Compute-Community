<template>
  <el-button @click="open">显卡归属</el-button>
  <el-drawer v-model="visible" title="显卡归属" size="min(960px, 100vw)" append-to-body
    :before-close="done => !busy && done()">
    <p>按节点和 GPU UUID 保存归属。贡献卡空闲时可借用，修改配置不会自动关机。</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="report">
      <label>算力节点
        <select v-model="nodeId" :disabled="busy" @change="reset">
          <option v-for="id in nodes" :key="id" :value="id">节点 #{{ id }}</option>
        </select>
      </label>
      <el-button :disabled="busy" @click="open">刷新</el-button>
      <template v-if="devices.length">
        <div class="actions">
          <label>批量设置归属
            <select v-model="owner" :disabled="busy || !!token">
              <option :value="0">公共卡</option>
              <option v-for="account in report.accounts" :key="account.id" :value="account.id">{{ account.name }} (#{{ account.id }})</option>
            </select>
          </label>
          <el-button :disabled="busy || !!token || !selected.length" @click="apply">应用到所选</el-button>
        </div>
        <el-table :data="devices" row-key="uuid">
          <el-table-column label="编号" width="85">
            <template #default="{ row }">
              <input v-model="selected" type="checkbox" :value="row.uuid" :aria-label="'选择 ' + row.index + ' 号卡'" :disabled="busy || !!token" />
              {{ row.index }}
            </template>
          </el-table-column>
          <el-table-column prop="uuid" label="GPU UUID" min-width="210" />
          <el-table-column label="归属 → 待生效" min-width="155">
            <template #default="{ row }">
              {{ ownerName(row.ownerId, row.ownerName) }}
              <strong v-if="draft[row.uuid] !== row.ownerId"> → {{ ownerName(draft[row.uuid]) }}</strong>
            </template>
          </el-table-column>
          <el-table-column label="当前使用人" min-width="140">
            <template #default="{ row }">{{ row.borrowerName || (row.state === 'self' ? ownerName(row.ownerId, row.ownerName) : '—') }} {{ row.instanceId ? ' · 实例 #' + row.instanceId : '' }}</template>
          </el-table-column>
          <el-table-column label="状态" min-width="130">
            <template #default="{ row }">{{ cardStates[row.state] || row.state }}</template>
          </el-table-column>
        </el-table>
        <p v-for="message in conflicts" :key="message" role="alert">{{ message }}</p>
        <div class="actions">
          <el-button :disabled="busy" @click="reset">撤销修改</el-button>
          <el-button type="primary" :loading="busy" @click="submit">{{ token ? '确认生效' : '检查配置' }}</el-button>
        </div>
      </template>
      <p v-else>暂无可配置的显卡。</p>
      <h3>显卡操作记录</h3>
      <el-table :data="report.events || []">
        <el-table-column prop="createdAt" label="时间" min-width="155" />
        <el-table-column prop="actor" label="操作者" />
        <el-table-column prop="nodeId" label="节点" />
        <el-table-column prop="uuid" label="GPU UUID" min-width="170" />
        <el-table-column prop="instanceId" label="实例" />
        <el-table-column label="操作" min-width="110">
          <template #default="{ row }">{{ actions[row.action] || row.action }}</template>
        </el-table-column>
        <el-table-column label="结果" min-width="120">
          <template #default="{ row }">{{ row.result === 'success' ? '成功' : row.result }}</template>
        </el-table-column>
      </el-table>
    </template>
  </el-drawer>
</template>

<script setup>
const emit = defineEmits(['changed'])
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { cardStates, getSharing, updateSharing } from '@/api/instance/gpuSharing'

const visible = ref(false)
const busy = ref(false)
const report = ref()
const nodeId = ref()
const nodes = computed(() => [...new Set((report.value?.cards || []).map(card => card.nodeId))])
const devices = computed(() => (report.value?.cards || []).filter(card => card.nodeId === nodeId.value))
const draft = ref({})
const selected = ref([])
const owner = ref(0)
const actions = {
  assign: '设置归属', remove: '移除归属', borrow: '借用', recall: '收回',
  claim: '领取预留', release: '解除预留', expire: '预留到期'
}
function ownerName(id, name) {
  if (!id) return '公共卡'
  return (name || report.value.accounts?.find(account => account.id === id)?.name || '账号') + ' (#' + id + ')'
}
const conflicts = ref([])
const token = ref('')
const error = ref('')

function reset() {
  draft.value = Object.fromEntries(devices.value.map(card => [card.uuid, card.ownerId]))
  selected.value = []
  owner.value = 0
  token.value = error.value = ''
  conflicts.value = []
}

function apply() {
  for (const uuid of selected.value) draft.value[uuid] = owner.value
  selected.value = []
  conflicts.value = []
  error.value = ''
}

async function open() {
  visible.value = busy.value = true
  report.value = null
  const result = await getSharing()
  busy.value = false
  if (!result.data?.admin) {
    error.value = result.msg || '无法读取显卡归属'
    return
  }
  report.value = result.data
  if (!nodes.value.includes(nodeId.value)) nodeId.value = nodes.value[0]
  reset()
}

async function submit() {
  busy.value = true
  error.value = ''
  const confirming = !!token.value
  const result = await updateSharing({
    action: confirming ? 'confirm' : 'preview', nodeId: nodeId.value,
    cards: devices.value.map(({ uuid }) => ({ uuid, ownerId: draft.value[uuid] })),
    token: token.value || undefined
  })
  busy.value = false
  token.value = ''
  conflicts.value = result.data?.conflicts || []
  if (result.code !== 0) error.value = result.msg || '请重新检查配置'
  else if (!conflicts.value.length && confirming) {
    ElMessage.success('显卡归属已更新')
    emit('changed')
    await open()
  } else if (!conflicts.value.length) token.value = result.data.token
}
</script>

<style scoped>
.actions { display: flex; gap: 12px; align-items: center; flex-wrap: wrap; margin: 16px 0; }
select { padding: 6px; margin-right: 12px; }
[role=alert] { color: var(--el-color-danger); }
strong { color: var(--el-color-primary); }
</style>
