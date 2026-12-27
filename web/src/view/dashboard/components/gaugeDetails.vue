<template>
  <div class="details-card">
    <h3>{{ title }}</h3>
    <p v-if="!metrics || disk?.unavailable" class="empty">{{ disk?.unavailable || '正在读取主机指标…' }}</p>
    <template v-else>
      <section v-for="section in sections" :key="section.title">
        <h4 v-if="section.title">{{ section.title }}</h4>
        <dl>
          <template v-for="[label, value] in section.fields" :key="label">
            <dt>{{ label }}</dt><dd>{{ value }}</dd>
          </template>
        </dl>
      </section>
      <div v-if="admin && ranking" class="footer">
        <table v-if="rankedProcesses.length" :aria-label="ranking === 'cpu' ? 'CPU 占用率前五进程' : '内存占用率前五进程'">
          <thead><tr><th>进程</th><th>PID</th><th>{{ ranking === 'cpu' ? 'CPU' : '内存' }}</th></tr></thead>
          <tbody>
            <tr v-for="process in rankedProcesses" :key="process.pid">
              <td :title="process.name">{{ process.name }}</td><td>{{ process.pid }}</td>
              <td>{{ ranking === 'cpu' ? percentage(process.cpuPercent) : displayBytes(process.memoryBytes) }}</td>
            </tr>
          </tbody>
        </table>
        <router-link :to="{ name: 'hostProcesses', query: { sort: ranking } }">
          {{ ranking === 'cpu' ? 'CPU 占用率 Top5 的进程信息' : '内存占用率 Top5 的进程信息' }} <span aria-hidden="true">›</span>
        </router-link>
      </div>
      <div v-if="admin && kind === 'disk'" class="footer">
        <router-link :to="{ name: 'hostDisk' }">查看磁盘管理 <span aria-hidden="true">›</span></router-link>
      </div>
    </template>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { displayBytes, number, percentage } from '@/utils/hostFormat'

const props = defineProps({
  kind: String, title: String, disk: Object, metrics: Object, loadStatus: String, admin: Boolean
})
const ranking = computed(() => props.kind === 'memory' ? 'memory' : ['cpu', 'load'].includes(props.kind) ? 'cpu' : '')
const rankedProcesses = computed(() => props.metrics?.topProcesses?.[ranking.value] || [])
const section = (title, fields) => ({ title, fields })
const loadNumber = (value) => Number.isFinite(value) ? value.toFixed(2) : '—'

const sections = computed(() => {
  if (!props.metrics) return []
  const { load, cpu, memory } = props.metrics
  switch (props.kind) {
    case 'load':
      return [section('', [
        ['1 分钟', loadNumber(load.load1)], ['5 分钟', loadNumber(load.load5)], ['15 分钟', loadNumber(load.load15)],
        ['CPU 核数', number(load.cpuCores)], ['负载状态', props.loadStatus]
      ])]
    case 'cpu':
      return [section('', [
        ['型号', cpu.modelName || '—'], ['物理核心 / 逻辑核心', number(cpu.physicalCores) + ' / ' + number(cpu.logicalCores)],
        ['频率', cpu.mhz > 0 ? Math.round(cpu.mhz) + ' MHz' : '—'],
        ['总使用率', percentage(cpu.usedPercent)], ['用户态', percentage(cpu.userPercent)],
        ['系统态', percentage(cpu.systemPercent)], ['I/O 等待', percentage(cpu.iowaitPercent)], ['空闲', percentage(cpu.idlePercent)]
      ])]
    case 'memory':
      return [
        section('系统内存', [
          ['总数', displayBytes(memory.totalBytes)], ['已用', displayBytes(memory.usedBytes)], ['空闲', displayBytes(memory.freeBytes)],
          ['可用', displayBytes(memory.availableBytes)], ['共享', displayBytes(memory.sharedBytes)], ['缓存', displayBytes(memory.cachedBytes)],
          ['缓冲区', displayBytes(memory.buffersBytes)], ['使用率', percentage(memory.usedPercent)]
        ]),
        section('Swap 分区', [
          ['总数', displayBytes(memory.swapTotalBytes)], ['已用', displayBytes(memory.swapUsedBytes)],
          ['空闲', displayBytes(memory.swapFreeBytes)], ['使用率', percentage(memory.swapUsedPercent)]
        ])
      ]
    case 'disk': {
      const disk = props.disk
      if (!disk) return []
      const allocation = disk.allocation
      return [
        section('', [['挂载点', disk.mount], ['设备', disk.device || '—'], ['文件系统', disk.fsType || '—']]),
        ...(allocation ? [
          section('实际用量（扣除平台预留中的空闲空间）', [
            ['实际已用', displayBytes(allocation.actualUsedBytes)], ['实际使用率', percentage(allocation.actualUsedPercent)]
          ]),
          section(disk.mount === '/' ? '平台预留 · 容器系统盘' : '平台预留 · 工作目录与数据集', [
            ['预留容量', displayBytes(allocation.volumeBytes)], ['平台已用', displayBytes(allocation.volumeUsedBytes)],
            ['平台可用', displayBytes(allocation.volumeAvailBytes)]
          ])
        ] : []),
        section(allocation ? '宿主机（含平台预留）' : '宿主机容量', [
          ['总容量', displayBytes(disk.totalBytes)], ['主机已用', displayBytes(disk.usedBytes)],
          ['主机可用', displayBytes(disk.availBytes)], ['主机使用率', percentage(disk.usedPercent)]
        ]),
        section('Inode', [
          ['总数', number(disk.inodesTotal)], ['已用', number(disk.inodesUsed)],
          ['空闲', number(disk.inodesFree)], ['使用率', percentage(disk.inodesUsedPercent)]
        ])
      ]
    }
    default:
      return []
  }
})
</script>

<style scoped>
.details-card { font-size: 12px; color: var(--medai-text); max-height: min(74vh, 580px); overflow: auto; }
h3 { margin: 0 0 9px; font-size: 15px; color: var(--medai-text); }
h4 { margin: 0 0 5px; font-size: 12px; color: var(--medai-text); }
section + section, .footer { border-top: 1px solid var(--medai-border); padding-top: 8px; margin-top: 8px; }
dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 12px; margin: 0; }
dt, .empty { color: var(--medai-muted); }
dd { margin: 0; text-align: right; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
a { color: var(--medai-primary); display: inline-block; margin: 5px 0 1px; font-weight: 600; }
table { width: 100%; table-layout: fixed; border-collapse: collapse; }
th, td { text-align: right; padding: 2px 4px; }
th { color: var(--medai-muted); font-weight: 550; }
:is(th, td):first-child { width: 49%; text-align: left; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
</style>
