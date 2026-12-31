<template>
  <el-button @click="open()">GPU 核验</el-button>
  <el-drawer v-model="visible" title="本地 GPU 核验" size="min(1160px, 100vw)" append-to-body>
    <el-button :loading="busy" @click="refresh">重新核对</el-button>
    <p>按 UUID 独占分配。编号随驱动重排，单卡过期只影响该卡。节点暂停时，运行中的任务继续保留。</p>
    <el-alert v-if="failed" title="核对失败，请检查引擎连接后重试" type="error" :closable="false" />
    <el-empty v-else-if="!busy && !shown.length" :description="selected ? '设备已不在本次清单中，请刷新' : '暂无本地节点'" />
    <section v-for="node in shown" :key="node.id">
      <h3>{{ node.name }} · 可分配 {{ node.available }} / {{ node.count }} 张</h3>
      <el-alert v-if="node.reason" :title="node.reason" type="warning" :closable="false" />
      <el-table :data="node.cards || []" row-key="uuid" empty-text="暂无设备采样">
        <el-table-column prop="index" label="编号" width="64" />
        <el-table-column prop="name" label="型号" min-width="120" />
        <el-table-column prop="uuid" label="UUID" min-width="225" />
        <el-table-column label="显存 MiB" min-width="115">
          <template #default="{ row }">{{ row.usedMiB }} / {{ row.totalMiB }}</template>
        </el-table-column>
        <el-table-column prop="health" label="健康" width="70" />
        <el-table-column label="逐卡复验" min-width="240">
          <template #default="{ row }">
            <strong>{{ labels[row.probe || row.verification] || '待核' }}</strong>
            <div v-if="row.isolated">已隔离 · {{ row.isolationReason }}</div>
            <div v-else>{{ row.nextCheckAt ? '下次检查 ' + row.nextCheckAt : '自动复验未启用' }}</div>
            <div>连续失败 {{ row.consecutiveFailures ?? 0 }} 次</div>
            <div v-if="row.probeFailure">{{ row.probeFailure }}</div>
            <template v-if="row.proof">
              <div>最近通过 {{ row.proof.passedAt || '暂无' }}</div>
              <div>到期 {{ row.proof.expiresAt || '暂无' }}</div>
              <div v-if="row.proof.reason">{{ row.proof.reason }}</div>
              <details>
                <summary>验证依据</summary>
                <div>引擎 {{ row.proof.engineId }} · 代次 {{ row.proof.generation }}</div>
                <div>驱动 {{ row.proof.driver }} · 运行时 {{ row.proof.runtime }}</div>
                <div>策略 {{ row.proof.policy }} · 镜像 {{ row.proof.image }}</div>
              </details>
            </template>
          </template>
        </el-table-column>
        <el-table-column label="分配状态" width="106">
          <template #default="{ row }">
            <el-tag :type="row.state === 'available' ? 'success' : 'info'">{{ labels[row.state] }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="reason" label="原因" min-width="160" />
        <el-table-column label="操作" width="126" fixed="right">
          <template #default="{ row }">
            <el-button v-if="!row.isolated" link type="danger" :disabled="busy" @click="select(node, row, 'isolate')">隔离设备</el-button>
            <el-button v-else link type="warning" :disabled="busy || !!node.reason || !row.canRelease || row.state !== 'isolated'" @click="select(node, row, 'release')">解除隔离</el-button>
            <div>
              <el-button link type="primary" :disabled="busy || !!node.reason || row.probe === 'checking' || ['allocated', 'external', 'unhealthy', 'reserved', 'unknown', 'checking'].includes(row.state)" @click="select(node, row, 'verify')">单卡复验</el-button>
            </div>
          </template>
        </el-table-column>
      </el-table>
    </section>
  </el-drawer>
  <el-dialog v-model="confirming" :title="titles[operation.action]" width="min(440px, 95vw)" append-to-body>
    <p style="overflow-wrap: anywhere">{{ operation.uuid }}</p>
    <p>{{ hints[operation.action] }}</p>
    <el-input v-model="reason" aria-label="操作原因" placeholder="请填写操作原因" maxlength="150" />
    <template #footer>
      <el-button @click="confirming = false">取消</el-button>
      <el-button type="primary" :disabled="!reason.trim() || busy" @click="submit">确认</el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import service from '@/utils/request'
import { gpuStates as labels } from '@/view/admin/management'

const titles = { isolate: '隔离设备', verify: '单卡复验', release: '解除隔离' }
const hints = {
  isolate: '停止新增分配，保留运行中的任务。解除隔离前需重新复验。',
  verify: '独占空闲设备进行验证，可能需要两分钟。复验通过后仍需手动解除隔离。',
  release: '确认设备维修完成并已通过复验，允许重新分配。'
}
const operation = ref({})
const confirming = ref(false)
const reason = ref('')
const visible = ref(false)
const busy = ref(false)
const failed = ref(false)
const nodes = ref([])
const selected = ref()
const emit = defineEmits(['changed'])
defineExpose({ open })
const shown = computed(() => selected.value ? nodes.value.filter(node => node.id === selected.value.nodeId)
  .map(node => ({ ...node, cards: node.cards?.filter(c => c.uuid === selected.value.uuid) }))
  .filter(node => node.cards?.length) : nodes.value)

function select(node, card, action) {
  reason.value = ''
  operation.value = { nodeId: node.id, uuid: card.uuid, action }
  confirming.value = true
}

async function submit() {
  if (!reason.value.trim() || busy.value) return
  confirming.value = false
  busy.value = true
  try {
    await service({
      url: '/instance/gpuInventory', method: 'post', timeout: 150_000,
      data: { ...operation.value, reason: reason.value.trim(), confirm: operation.value.action === 'release' }
    })
  } finally {
    busy.value = false
    emit('changed')
    await refresh()
  }
}

function open(card) {
  selected.value = card
  visible.value = true
  refresh()
}

async function refresh() {
  if (busy.value) return
  busy.value = true
  failed.value = false
  nodes.value = []
  try {
    const { code, data } = await service({ url: '/instance/gpuInventory', method: 'get' })
    if (code === 0 && Array.isArray(data)) nodes.value = data
    else failed.value = true
  } catch {
    failed.value = true
  } finally {
    busy.value = false
  }
}
</script>
