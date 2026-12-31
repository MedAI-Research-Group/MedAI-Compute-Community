<template>
  <el-button @click="open">系统盘配额</el-button>
  <el-drawer v-model="visible" title="实例系统盘硬配额" size="min(960px, 100vw)" append-to-body>
    <div v-loading="busy">
      <el-button :disabled="busy" @click="refresh">重新探测</el-button>
      <p>系统盘是容器可写层。停止后保留预留量，删除后释放。持久工作目录 /data 和数据集单独计量。</p>
      <template v-if="report">
        <el-alert :type="report.supported ? 'success' : 'warning'" show-icon :closable="false"
          :title="report.supported ? '本地 Docker 已通过写满拒绝与清理恢复测试' : report.reason" />
        <h3>节点容量（GiB）</h3>
        <el-table :data="report.nodes">
          <el-table-column label="节点" prop="name" min-width="120" />
          <el-table-column label="硬限制" min-width="112">
            <template #default="{ row }">{{ !row.local ? '非本地，禁用' : report.supported ? '支持' : '未通过' }}</template>
          </el-table-column>
          <el-table-column label="上限" prop="capacityGiB" />
          <el-table-column label="预留" prop="reservedGiB" />
          <el-table-column label="实际用量"><template #default="{ row }">{{ usage(row) }}</template></el-table-column>
          <el-table-column label="未核实实例" prop="unverified" min-width="108" />
        </el-table>
        <h3>每人累计额度（GiB）</h3>
        <p>启用后只允许正容量规格。额度为 0 时禁止新建。下调不会修改已有容器，未核实的旧实例需先迁移。</p>
        <div class="controls">
          <span>默认额度{{ report.configured ? '' : '（未配置）' }}</span>
          <el-input-number v-model="defaultLimit" :min="0" :precision="0" />
          <el-button type="primary" :disabled="defaultLimit == null" @click="save(0, defaultLimit)">保存默认额度</el-button>
        </div>
        <el-table :data="report.accounts" max-height="390">
          <el-table-column label="账号" prop="username" min-width="130" />
          <el-table-column label="实际用量"><template #default="{ row }">{{ usage(row) }}</template></el-table-column>
          <el-table-column label="预留" prop="reservedGiB" />
          <el-table-column label="未核实实例" prop="unverified" min-width="104" />
          <el-table-column label="可再预留" min-width="100">
            <template #default="{ row }">
              <span v-if="!report.configured && !row.override">未配置</span>
              <el-tag v-else-if="row.reservedGiB > row.limitGiB" type="danger">超额</el-tag>
              <span v-else>{{ row.limitGiB - row.reservedGiB }}</span>
            </template>
          </el-table-column>
          <el-table-column label="个人上限" min-width="270">
            <template #default="{ row }">
              <div class="controls">
                <el-input-number v-model="row.draft" size="small" :min="0" :precision="0" />
                <el-button link type="primary" :disabled="row.draft == null" @click="save(row.ownerId, row.draft)">保存</el-button>
                <el-button v-if="row.override" link @click="save(row.ownerId, null)">恢复默认</el-button>
                <span v-else>默认</span>
              </div>
            </template>
          </el-table-column>
        </el-table>
        <h3>最近变更与拒绝记录</h3>
        <p v-for="(event, i) in report.events" :key="i">
          {{ new Date(event.at).toLocaleString() }} · 操作人 #{{ event.actor }} · {{ event.message.replace(/^system-disk: /, '') }}
        </p>
      </template>
    </div>
  </el-drawer>
</template>

<script setup>
import { ref } from 'vue'
import service from '@/utils/request'
import { ElMessage } from 'element-plus'

const emit = defineEmits(['changed'])
const url = '/instance/systemDisk'
const visible = ref(false)
const busy = ref(false)
const report = ref()
const defaultLimit = ref()
const usage = row => row.usedBytes == null ? '未知' : (row.usedBytes / 2 ** 30).toFixed(2)

function open() {
  visible.value = true
  refresh()
}

async function refresh() {
  busy.value = true
  report.value = null
  try {
    const { code, data } = await service({ url, method: 'get' })
    if (code !== 0) return
    defaultLimit.value = data.configured ? data.defaultGiB : undefined
    report.value = { ...data, accounts: data.accounts.map(a => ({ ...a, draft: a.limitGiB })) }
  } finally {
    busy.value = false
  }
}

async function save(ownerId, limitGiB) {
  busy.value = true
  try {
    const { code } = await service({ url, method: 'put', data: { ownerId, limitGiB } })
    if (code !== 0) return
    ElMessage.success('已更新系统盘额度')
    emit('changed')
    await refresh()
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.controls { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 8px 0; }
h3 { margin: 22px 0 10px; }
p { margin: 12px 0; line-height: 1.6; overflow-wrap: anywhere; }
</style>
