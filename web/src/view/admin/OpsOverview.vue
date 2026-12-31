<template>
  <AdminPage title="运维总览" :stats="stats" :loading="loading" :updated="updated" :errors="errors" @refresh="refresh">
    <section v-if="host" class="medai-card panel">
      <div class="line">
        <h2>{{ host.host?.hostname || '当前宿主机' }}</h2>
        <router-link :to="{ name: 'hostMonitor' }">指标历史 →</router-link>
      </div>
      <p>{{ host.host?.os }} · {{ host.host?.arch }} · {{ host.host?.kernel }}</p>
      <div v-for="item in warnings" :key="item.title" class="line issue">
        <span><strong>{{ item.title }}</strong> · {{ item.text }}</span>
        <router-link v-if="allowed(item.name)" :to="{ name: item.name }">查看详情 →</router-link>
      </div>
      <p v-if="!warnings.length">本次采样未触发占用提醒。CPU、内存或磁盘达到 90% 时提示。</p>
      <div v-for="disk in disks" :key="disk.mount" class="disk">
        <div class="line"><b>{{ disk.mount }}</b>
          <span v-if="disk.unavailable">不可用</span>
          <span v-else>{{ disk.allocation ? '实际已用' : '主机已用' }} {{ displayBytes(disk.used) }} / {{ displayBytes(disk.totalBytes) }} · {{ percent(disk.percent) }}</span>
        </div>
        <p v-if="disk.allocation">含预留 {{ displayBytes(disk.usedBytes) }} · {{ percent(disk.usedPercent) }}</p>
        <el-progress v-if="Number.isFinite(disk.percent)" :percentage="Math.min(100, disk.percent)" :show-text="false"
          :status="disk.percent >= 90 ? 'warning' : undefined" />
      </div>
    </section>
    <nav aria-label="运维工具">
      <router-link v-for="[name, title, description, icon] in tools" :key="name" class="medai-card entry" :to="{ name }">
        <el-icon><component :is="icon" /></el-icon>
        <div><strong>{{ title }}</strong><p>{{ description }}</p></div>
        <span>→</span>
      </router-link>
    </nav>
    <section v-if="reports.audit" class="medai-card panel">
      <div class="line"><h2>最近操作</h2><router-link :to="{ name: 'hostAudit' }">全部审计 →</router-link></div>
      <div v-for="(row, i) in reports.audit.list?.slice(0, 5)" :key="i" class="line event">
        <div><b>{{ actions[row.action] || row.action }}</b> · {{ row.target }}<p>{{ localDateTime(row.time) }} · 操作者 {{ row.actorId ? '#' + row.actorId : '系统或未核验' }}</p></div>
        <el-tag :type="row.result === 'success' ? 'success' : 'warning'">{{ results[row.result] || row.result }}</el-tag>
        <router-link v-if="row.requestId" :to="{ name:'hostAudit', query:{ requestId:row.requestId } }">关联事件 →</router-link>
      </div>
      <p v-if="!reports.audit.list?.length">暂无审计记录</p>
    </section>
  </AdminPage>
</template>

<script setup>
import { computed } from 'vue'
import { Coin, Connection, DataLine, Document, FolderOpened, List, Switch } from '@element-plus/icons-vue'
import { getHostMetrics } from '@/api/hostMetrics'
import { listComputeAudit } from '@/api/hostSystem'
import { localDateTime, displayBytes } from '@/utils/hostFormat'
import { actions, results } from '../hostSystem/auditLabels'
import { useAccess, useReports } from './useReports'
import { diskUsage, hostWarnings } from './management'
import AdminPage from './AdminPage.vue'

const allowed = useAccess()
const sources = { host: ['主机指标', getHostMetrics] }
if (allowed('hostAudit')) sources.audit = ['操作审计', signal => listComputeAudit({ page: 1 }, signal)]
const { reports, loading, errors, updated, refresh } = useReports(sources)
const host = computed(() => reports.host)
const disks = computed(() => (host.value?.disks || []).map(disk => diskUsage(disk)))
const warnings = computed(() => hostWarnings(host.value))
const percent = n => Number.isFinite(n) ? n.toFixed(1) + '%' : '—'
const stats = computed(() => [
  ['CPU 使用率', percent(host.value?.cpu?.usedPercent)], ['内存使用率', percent(host.value?.memory?.usedPercent)],
  ['GPU 采样数量', host.value?.gpus?.length ?? '—'],
  ['运行实例', host.value?.instances ? host.value.instances.runningCount + ' / ' + host.value.instances.totalCount : '—']
])
const tools = computed(() => [
  ['hostMonitor', '主机监控', '负载趋势、开发组件与网络策略', DataLine],
  ['hostProcesses', '进程管理', '按 CPU 和内存排查进程', List],
  ['hostDisk', '存储管理', '磁盘占用与空间清理', Coin],
  ['hostFiles', '主机文件', '浏览宿主机目录', FolderOpened],
  ['hostSsh', 'SSH 管理', '连接信息与主机账号', Connection],
  ['portForward', '网络与端口', '实例网络策略与转发规则', Switch],
  ['hostAudit', '操作审计', '追踪账号、实例与请求', Document]
].filter(([name]) => allowed(name)))
</script>
<style scoped>
.panel,.entry { padding:18px 20px; font-size:13px; overflow-wrap:anywhere; }
.line,.entry { display:flex; gap:12px; align-items:center; }
.line { justify-content:space-between; flex-wrap:wrap; }
h2 { margin:0; font-size:16px; }
p { margin:5px 0 0; color:var(--medai-muted); font-size:12px; }
.disk { margin-top:16px; }
.disk .line { margin-bottom:6px; }
.issue,.event { margin-top:12px; padding-top:12px; border-top:1px solid var(--medai-rule); }
.issue { color:var(--medai-warning); }
nav { display:grid; gap:12px; grid-template-columns:repeat(auto-fit,minmax(min(100%,240px),1fr)); }
.entry { color:var(--medai-text); }
.entry:hover { border-color:var(--medai-primary); }
.entry span { margin-left:auto; }
.entry .el-icon { color:var(--medai-primary); font-size:21px; }
.event div { flex:1; }
</style>
