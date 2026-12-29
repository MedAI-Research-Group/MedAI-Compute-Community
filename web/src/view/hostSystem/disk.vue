<template>
  <section class="disk-page" v-loading="loading">
    <header class="heading"><h1>磁盘管理</h1><el-button :loading="loading" @click="refresh">刷新</el-button></header>
    <article class="card medai-card">
      <h2>挂载点与分区</h2>
      <el-table :data="overview?.mounts || []" max-height="390" empty-text="暂无挂载点">
        <el-table-column prop="mount" label="挂载点" min-width="160" show-overflow-tooltip />
        <el-table-column prop="device" label="设备" min-width="145" show-overflow-tooltip />
        <el-table-column prop="fsType" label="文件系统" width="120" />
        <el-table-column label="实际已用 / 使用率" min-width="158">
          <template #default="{ row }">{{ row.allocation ? displayBytes(row.allocation.actualUsedBytes) + ' / ' + percentage(row.allocation.actualUsedPercent) : '—' }}</template>
        </el-table-column>
        <el-table-column label="容量 / 已用（含预留）/ 可用" min-width="225">
          <template #default="{ row }">{{ row.unavailable || [row.totalBytes, row.usedBytes, row.availBytes].map((value) => displayBytes(value)).join(' / ') }}</template>
        </el-table-column>
        <el-table-column label="含预留使用率" width="122"><template #default="{ row }">{{ row.unavailable ? '—' : percentage(row.usedPercent) }}</template></el-table-column>
        <el-table-column label="Inode 总量 / 已用 / 空闲" min-width="235">
          <template #default="{ row }">{{ row.unavailable ? '—' : [row.inodesTotal, row.inodesUsed, row.inodesFree].map(number).join(' / ') }}</template>
        </el-table-column>
        <el-table-column label="Inode 使用率" width="118"><template #default="{ row }">{{ row.unavailable ? '—' : percentage(row.inodesUsedPercent) }}</template></el-table-column>
      </el-table>
    </article>
    <article class="card medai-card">
      <h2>物理磁盘</h2>
      <el-table :data="overview?.blockDevices || []" empty-text="暂无可读取的物理磁盘">
        <el-table-column prop="name" label="设备" min-width="110" />
        <el-table-column prop="vendor" label="厂商" min-width="120" />
        <el-table-column prop="model" label="型号" min-width="135" show-overflow-tooltip />
        <el-table-column label="容量" min-width="110"><template #default="{ row }">{{ displayBytes(row.totalBytes) }}</template></el-table-column>
        <el-table-column label="逻辑块大小" min-width="110"><template #default="{ row }">{{ number(row.logicalBlockBytes) }} B</template></el-table-column>
        <el-table-column label="介质" min-width="130"><template #default="{ row }">{{ row.rotational ? '旋转' : '非旋转' }}{{ row.removable ? ' · 可移除' : '' }}</template></el-table-column>
      </el-table>
    </article>
    <article class="card medai-card">
      <div class="heading">
        <h2>Docker 空间占用</h2>
        <el-button type="danger" plain :disabled="!overview || Boolean(overview.docker.unavailable)" :loading="pruning" @click="prune">清理悬空镜像与构建缓存</el-button>
      </div>
      <el-alert v-if="overview?.docker.unavailable" :title="overview.docker.unavailable" type="warning" :closable="false" />
      <div v-else-if="overview" class="docker-stats">
        <div v-for="[label, kind] in dockerKinds" :key="kind">
          <span>{{ label }} · {{ overview.docker[kind + 'Count'] }}</span>
          <strong>{{ displayBytes(overview.docker[kind + 'Bytes']) }}</strong>
        </div>
      </div>
    </article>
    <article class="card medai-card">
      <h2>实例 /data 工作区</h2>
      <el-table :data="overview?.workspaces || []" row-key="id" max-height="350" empty-text="暂无本地工作区">
        <el-table-column prop="id" label="ID" width="70" />
        <el-table-column prop="name" label="实例" min-width="145" show-overflow-tooltip />
        <el-table-column prop="path" label="宿主机路径" min-width="250" show-overflow-tooltip />
        <el-table-column label="文件大小" min-width="125"><template #default="{ row }">{{ row.unavailable ? '—' : displayBytes(row.bytes) }}</template></el-table-column>
        <el-table-column label="占用空间" min-width="125"><template #default="{ row }">{{ row.unavailable || displayBytes(row.diskBytes) }}</template></el-table-column>
      </el-table>
    </article>
  </section>
</template>

<script setup>
import { onMounted, ref, shallowRef } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { getHostDisk, pruneHostDisk } from '@/api/hostSystem'
import { displayBytes, number, percentage } from '@/utils/hostFormat'

const dockerKinds = [['镜像', 'images'], ['容器可写层', 'containers'], ['卷', 'volumes'], ['构建缓存', 'buildCache']]
const overview = shallowRef()
const loading = ref(false)
const pruning = ref(false)

async function refresh() {
  loading.value = true
  try {
    const result = await getHostDisk()
    if (result.code === 0) overview.value = result.data
  } finally {
    loading.value = false
  }
}

async function prune() {
  try {
    await ElMessageBox.confirm('确定清理本机 Docker 的悬空镜像与未使用构建缓存？', 'Docker 清理', { type: 'warning' })
  } catch {
    return
  }
  pruning.value = true
  try {
    const result = await pruneHostDisk()
    if (result.code === 0) {
      const data = result.data
      ElMessage.success('已回收 ' + displayBytes(data.reclaimedBytes) + '，清理镜像 ' + data.imagesRemoved + ' 个，缓存 ' + data.cachesRemoved + ' 项')
    }
    await refresh()
  } finally {
    pruning.value = false
  }
}

onMounted(refresh)
</script>

<style scoped>
.disk-page { display: grid; gap: 15px; }
.heading { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; }
h1 { margin: 0; font-size: var(--medai-title-size); letter-spacing: -.04em; }
h2 { margin: 0 0 12px; font-size: 16px; }
.heading h2 { margin: 0; }
.card { min-width: 0; padding: 15px; }
.docker-stats { display: grid; grid-template-columns: repeat(auto-fit, minmax(135px, 1fr)); gap: 10px; margin-top: 12px; }
.docker-stats div { display: grid; gap: 6px; background: var(--medai-soft); padding: 14px; border-radius: 14px; font-variant-numeric: tabular-nums; }
.docker-stats span { color: var(--medai-muted); font-size: 12px; }
</style>
