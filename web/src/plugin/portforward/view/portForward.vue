<template>
  <section class="medai-card forwards">
    <div class="heading">
      <div>
        <h1>网络与端口</h1>
        <p><code>{{ bindAddress || '—' }}</code> · TCP {{ firstPort }}–{{ lastPort }}</p>
      </div>
      <div>
        <NetworkPolicy v-if="canViewPolicy" />
        <el-button v-if="user.isAdmin" type="primary" :icon="Plus" @click="openForm()">新建规则</el-button>
      </div>
    </div>
    <el-table v-loading="loading" :data="rules" row-key="ID" empty-text="暂无端口转发规则">
      <el-table-column label="公网地址" min-width="190">
        <template #default="{ row }"><code>{{ row.sourceIP }}:{{ row.sourcePort }}</code></template>
      </el-table-column>
      <el-table-column label="目标容器" min-width="180">
        <template #default="{ row }">{{ names[row.instanceId] || ('#' + row.instanceId) }} · {{ row.targetPort }}</template>
      </el-table-column>
      <el-table-column prop="description" label="说明" min-width="120" />
      <el-table-column label="状态" width="110">
        <template #default="{ row }"><el-tag :type="running.has(row.ID) ? 'success' : 'info'">{{ running.has(row.ID) ? '运行中' : '已停用' }}</el-tag></template>
      </el-table-column>
      <el-table-column v-if="user.isAdmin" label="操作" min-width="195">
        <template #default="{ row }">
          <el-button link type="primary" @click="toggle(row)">{{ row.status ? '停用' : '启用' }}</el-button>
          <el-button link type="primary" @click="openForm(row)">编辑</el-button>
          <el-button link type="danger" @click="remove(row)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>
    <div class="gva-pagination">
      <el-pagination v-model:current-page="page" layout="total, prev, pager, next" :total="total" :page-size="10" @current-change="loadRules" />
    </div>
    <el-dialog v-if="user.isAdmin" v-model="visible" :title="model.ID ? '编辑规则' : '新建规则'" width="460">
      <el-form label-position="top" @submit.prevent="save">
        <el-form-item label="公网端口"><el-input-number v-model="model.sourcePort" :min="firstPort" :max="lastPort" /></el-form-item>
        <el-form-item label="目标容器">
          <el-select v-model="model.instanceId" placeholder="请选择运行中的容器" filterable>
            <el-option v-for="instance in available" :key="instance.ID" :label="instance.name" :value="instance.ID" />
          </el-select>
        </el-form-item>
        <el-form-item label="容器端口"><el-input-number v-model="model.targetPort" :min="1" :max="65535" /></el-form-item>
        <el-form-item label="说明"><el-input v-model.trim="model.description" maxlength="255" /></el-form-item>
        <el-form-item label="立即启用"><el-switch v-model="model.status" /></el-form-item>
        <div class="form-actions">
          <el-button @click="visible = false">取消</el-button>
          <el-button type="primary" native-type="submit" :disabled="!model.instanceId || !model.targetPort || !model.sourcePort" :loading="saving">保存</el-button>
        </div>
      </el-form>
    </el-dialog>
  </section>
</template>

<script setup>
import NetworkPolicy from '@/view/hostSystem/NetworkPolicy.vue'
import { useAccess } from '@/view/admin/useReports'
import { Plus } from '@element-plus/icons-vue'
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  createPortForward, deletePortForward, getAllForwarderStatus, getPortForwardList,
  getServerIP, updatePortForward, updatePortForwardStatus
} from '@/plugin/portforward/api/portForward'
import { getInstanceList } from '@/api/instance/instance'

import { useUserStore } from '@/pinia/modules/user'

const user = useUserStore()
const allowed = useAccess()
const canViewPolicy = computed(() => user.isAdmin && allowed('hostMonitor'))
const firstPort = 19000
const lastPort = 19049
const bindAddress = ref('')
const rules = ref([])
const instances = ref([])
const names = computed(() => Object.fromEntries(instances.value.map((item) => [item.ID, item.name])))
const running = ref(new Set())
const page = ref(1)
const total = ref(0)
const loading = ref(false)
const saving = ref(false)
const visible = ref(false)
const model = ref({})
const available = computed(() => instances.value.filter((item) => item.containerStatus === 'running'))

async function loadInstances() {
  const result = await getInstanceList({ page: 1, pageSize: 0 })
  if (result.code === 0) instances.value = result.data.list || []
}
async function loadRules() {
  loading.value = true
  try {
    const [list, status] = await Promise.all([
      getPortForwardList({ page: page.value, pageSize: 10 }),
      getAllForwarderStatus()
    ])
    if (list.code === 0) {
      rules.value = list.data.list || []
      total.value = list.data.total
    }
    if (status.code === 0) running.value = new Set(status.data.running_ids || [])
  } finally {
    loading.value = false
  }
}
async function openForm(rule) {
  await loadInstances()
  model.value = rule ? { ...rule } : { sourcePort: firstPort, targetPort: 8080, status: true, description: '' }
  visible.value = true
}
async function save() {
  saving.value = true
  try {
    const result = await (model.value.ID ? updatePortForward(model.value) : createPortForward(model.value))
    if (result.code === 0) {
      visible.value = false
      ElMessage.success('已保存转发规则')
      await loadRules()
    }
  } finally {
    saving.value = false
  }
}
async function toggle(rule) {
  const result = await updatePortForwardStatus({ ID: rule.ID, status: !rule.status })
  if (result.code === 0) await loadRules()
}
async function remove(rule) {
  try {
    await ElMessageBox.confirm('删除 ' + rule.sourceIP + ':' + rule.sourcePort + ' 的转发规则？', '删除规则', { type: 'warning' })
  } catch {
    return
  }
  const result = await deletePortForward({ ID: rule.ID })
  if (result.code === 0) {
    if (rules.value.length === 1 && page.value > 1) page.value--
    await loadRules()
  }
}
onMounted(async () => {
  const [result] = await Promise.all([getServerIP(), loadRules(), loadInstances()])
  if (result.code === 0) bindAddress.value = result.data.ips[0]
})
</script>

<style scoped>
.forwards { padding: clamp(14px, 2vw, 24px); }
.heading { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: flex-start; gap: 12px; margin-bottom: 18px; }
h1 { margin: 0; font-size: var(--medai-title-size); letter-spacing: -.04em; }
p { margin: 8px 0 0; font-size: 13px; color: var(--medai-muted); }
.form-actions { display: flex; justify-content: flex-end; }
</style>

