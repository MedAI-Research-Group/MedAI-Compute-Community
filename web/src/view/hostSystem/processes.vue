<template>
  <section>
    <header class="heading">
      <h1>进程管理</h1>
      <el-button :loading="loading" @click="refresh">刷新</el-button>
    </header>
    <article class="medai-card process-card">
      <div class="filters">
        <el-input v-model="query" clearable aria-label="搜索进程" placeholder="按进程名称、PID 或用户搜索" />
        <el-select v-model="sortBy" aria-label="进程排序">
          <el-option label="CPU 占用率" value="cpu" />
          <el-option label="内存占用率" value="memory" />
          <el-option label="PID" value="pid" />
        </el-select>
        <el-select v-model="limit" aria-label="最大行数">
          <el-option v-for="size in [50, 100, 250, 500]" :key="size" :label="'前 ' + size + ' 条'" :value="size" />
        </el-select>
      </div>
      <el-table v-loading="loading && !rows.length" :data="rows" row-key="pid" empty-text="没有符合条件的进程" height="min(65vh, 610px)">
        <el-table-column prop="pid" label="PID" width="86" />
        <el-table-column prop="ppid" label="PPID" width="80" />
        <el-table-column prop="name" label="进程" min-width="130" show-overflow-tooltip />
        <el-table-column prop="user" label="用户" min-width="90" show-overflow-tooltip />
        <el-table-column label="状态" width="95"><template #default="{ row }">{{ status(row.state) }}</template></el-table-column>
        <el-table-column label="CPU" width="86"><template #default="{ row }">{{ percentage(row.cpuPercent) }}</template></el-table-column>
        <el-table-column label="内存 RSS / 占用率" min-width="145"><template #default="{ row }">{{ displayBytes(row.memoryBytes) }} / {{ percentage(row.memoryPercent) }}</template></el-table-column>
        <el-table-column prop="threads" label="线程" width="66" />
        <el-table-column label="启动时间" min-width="158"><template #default="{ row }">{{ localDateTime(row.startedAt) }}</template></el-table-column>
        <el-table-column prop="commandLine" label="命令行" min-width="210" show-overflow-tooltip />
        <el-table-column label="操作" width="126" fixed="right">
          <template #default="{ row }">
            <el-button type="primary" link @click="inspect(row)">详情</el-button>
            <el-button type="danger" link :disabled="row.pid === 1" @click="terminate(row)">终止</el-button>
          </template>
        </el-table-column>
      </el-table>
    </article>
    <el-dialog v-model="detailOpen" :title="detail ? detail.name + ' · PID ' + detail.pid : '进程详情'" width="min(640px, 94vw)">
      <el-descriptions v-if="detail" :column="2" border>
        <el-descriptions-item label="父进程">{{ detail.ppid }}</el-descriptions-item>
        <el-descriptions-item label="用户">{{ detail.user }} ({{ detail.uid }})</el-descriptions-item>
        <el-descriptions-item label="状态">{{ status(detail.state) }}</el-descriptions-item>
        <el-descriptions-item label="线程">{{ detail.threads }}</el-descriptions-item>
        <el-descriptions-item label="CPU 占用率">{{ percentage(detail.cpuPercent) }}</el-descriptions-item>
        <el-descriptions-item label="内存 RSS / 占用率">{{ displayBytes(detail.memoryBytes) }} / {{ percentage(detail.memoryPercent) }}</el-descriptions-item>
        <el-descriptions-item label="启动时间" :span="2">{{ localDateTime(detail.startedAt) }}</el-descriptions-item>
        <el-descriptions-item label="命令行" :span="2"><code class="command">{{ detail.commandLine || '—' }}</code></el-descriptions-item>
      </el-descriptions>
      <template v-if="detail && detail.pid !== 1" #footer><el-button type="danger" plain @click="terminate(detail)">终止进程</el-button></template>
    </el-dialog>
  </section>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { getHostProcess, killHostProcess, listHostProcesses } from '@/api/hostSystem'
import { displayBytes, localDateTime, percentage } from '@/utils/hostFormat'

const route = useRoute()
const router = useRouter()
const sortBy = computed({
  get: () => ['cpu', 'memory', 'pid'].includes(route.query.sort) ? route.query.sort : 'cpu',
  set: (sort) => router.replace({ query: { ...route.query, sort } })
})
const query = ref('')
const limit = ref(100)
const loading = ref(false)
const rows = shallowRef([])
const detail = shallowRef()
const detailOpen = ref(false)
let request
let timer
let debounce

function status(state) {
  return { R: '运行', S: '休眠', D: 'I/O 等待', T: '已停止', t: '跟踪中', Z: '僵尸', I: '空闲', X: '已退出' }[state] || state
}

async function refresh() {
  request?.abort()
  const current = new AbortController()
  request = current
  loading.value = true
  try {
    const result = await listHostProcesses({ q: query.value, sort: sortBy.value, limit: limit.value }, current.signal)
    if (result.code === 0 && !current.signal.aborted) rows.value = result.data.processes
  } catch (error) {
    if (!current.signal.aborted) ElMessage.error(error.message || '无法读取进程')
  } finally {
    if (request === current) {
      request = undefined
      loading.value = false
    }
  }
}

async function inspect(row) {
  const result = await getHostProcess(row.pid)
  if (result.code === 0) {
    detail.value = result.data
    detailOpen.value = true
  }
}

async function terminate(row) {
  try {
    await ElMessageBox.confirm('向「' + row.name + '」（PID ' + row.pid + '）发送终止信号？', '终止进程', { type: 'warning' })
  } catch {
    return
  }
  const result = await killHostProcess(row)
  if (result.code === 0) {
    ElMessage.success(result.msg)
    detailOpen.value = false
    rows.value = rows.value.filter((item) => item.pid !== row.pid)
  }
}

watch([query, sortBy, limit], () => {
  clearTimeout(debounce)
  debounce = setTimeout(refresh, 250)
})
onMounted(() => {
  refresh()
  timer = setInterval(() => { if (!loading.value) refresh() }, 5000)
})
onUnmounted(() => {
  clearTimeout(debounce)
  clearInterval(timer)
  request?.abort()
})
</script>

<style scoped>
.heading { display: flex; align-items: center; justify-content: space-between; margin-bottom: 15px; }
h1 { margin: 0; font-size: var(--medai-title-size); letter-spacing: -.04em; }
.process-card { padding: clamp(14px, 2vw, 22px); }
.filters { display: flex; flex-wrap: wrap; gap: 9px; margin-bottom: 14px; }
.filters :deep(.el-input) { width: min(275px, 100%); }
.filters :deep(.el-select) { width: min(150px, 100%); }
.command { font-family: ui-monospace, Consolas, monospace; overflow-wrap: anywhere; white-space: pre-wrap; }
</style>
