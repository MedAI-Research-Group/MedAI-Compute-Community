<template>
  <el-button @click="open">实验档案</el-button>
  <el-drawer v-model="visible" title="实验档案" append-to-body destroy-on-close
    size="min(100%, 600px)" @close="reset">
    <label>筛选实验
      <select v-model="selected" :disabled="exporting" @change="batch = 1">
        <option value="">全部实验</option>
        <option v-for="name in names" :key="name">{{ name }}</option>
      </select>
    </label>
    <section v-if="filtered.length">
      <p>已加载并匹配 {{ filtered.length }} 次运行。导出副本保存在本批最新运行的工作目录，计入硬配额。</p>
      <label v-if="filtered.length > 100">导出范围
        <select v-model="batch" :disabled="exporting">
          <option v-for="n in Math.ceil(filtered.length / 100)" :key="n" :value="n">第 {{ (n - 1) * 100 + 1 }}–{{ Math.min(n * 100, filtered.length) }} 条</option>
        </select>
      </label>
      <div class="exports">
        <el-button :disabled="busy || exporting" @click="save('csv')">导出 CSV 指标</el-button>
        <el-button :disabled="busy || exporting" @click="save('json')">导出 JSON 档案</el-button>
      </div>
      <p v-if="exporting" role="status">正在核对运行并导出…</p>
      <p v-if="exportFailed" role="alert">导出失败，请检查工作目录权限和硬配额，或缩小范围。</p>
    </section>
    <RunComparison v-if="compared.length" :runs="compared" @clear="compared = []" />
    <p v-if="error" role="alert">暂时无法读取档案，请重新打开。</p>
    <p v-else-if="busy">正在读取…</p>
    <p v-else-if="!rows.length">还没有训练记录</p>
    <article v-for="r in filtered" :key="r.run">
      <strong>{{ r.experiment || '历史登记' }} · #{{ r.id }} · {{ states[r.status] || '待核对' }}</strong>
      <label><input v-model="compared" type="checkbox" :value="r"> 对比批次 #{{ r.id }}</label>
      <p>{{ r.source === 'submit' ? '平台提交' : '手工登记' }} · 账号 #{{ r.accountId }} · 方向 {{ r.metadata?.direction || '未归类' }}</p>
      <p>批次 {{ r.run }} · 实例 #{{ r.instanceId }} · {{ r.project }}</p>
      <p>{{ r.startedAt ? '开始' : '登记' }}于 {{ time(r.startedAt || r.createdAt) }}
        <span v-if="r.finishedAt"> · 结束于 {{ time(r.finishedAt) }}</span> {{ r.result }}</p>
      <p>GPU {{ r.metadata?.gpuCount ?? r.cards ?? '未知' }} 张 · CPU {{ r.metadata?.cpu ?? '未知' }} 核 · 内存 {{ r.metadata?.memory ?? '未知' }} GiB</p>
      <p>镜像 {{ r.image || '未知' }}</p>
      <p>Git（容器采集）{{ r.metadata?.commit || '版本未知' }} · {{ r.metadata?.dirty == null ? '修改状态未知' : r.metadata.dirty ? '有未提交修改' : '工作区干净' }}</p>
      <p v-if="r.metadata?.parameters">自填参数
        <span v-for="(v, k) in r.metadata.parameters" :key="k">{{ k }} = {{ v }} </span>
      </p>
      <p v-if="!r.metadata?.datasets">数据集挂载未知</p>
      <p v-else-if="!r.metadata.datasets.length">未挂载数据集</p>
      <p v-for="d in r.metadata?.datasets" :key="d.reference">
        {{ visibility[d.visibility] || '范围未知' }} · {{ d.reference }} · {{ d.version || '版本未知' }}
      </p>
      <TensorBoard :row="r" />
      <RunSeries :run="r.run" />
    </article>
    <el-button v-if="more" :disabled="busy || exporting" @click="load">加载较早记录</el-button>
  </el-drawer>
</template>

<script setup>
import { archiveStates as states } from './trainingStates'
import TensorBoard from './TensorBoard.vue'
import { computed, ref } from 'vue'
import RunSeries from './RunSeries.vue'
import RunComparison from './RunComparison.vue'
import service from '@/utils/request'
import { downloadBlob } from './trainingDownload.mjs'


const visibility = { public: '公开', private: '私有' }
const time = t => t ? new Date(t).toLocaleString() : '未知'
const visible = ref(false)
const selected = ref('')
const rows = ref([])
const filtered = computed(() => rows.value.filter(item => !selected.value || item.experiment === selected.value))
const exporting = ref(false)
const exportFailed = ref(false)
const batch = ref(1)
const compared = ref([])
const names = computed(() => [...new Set(rows.value.map(r => r.experiment).filter(Boolean))])
const busy = ref(false)
const more = ref(false)
const error = ref(false)
let generation = 0
function reset() {
  generation++
  batch.value = 1
  exporting.value = exportFailed.value = false
  selected.value = ''
  rows.value = []
  compared.value = []
  busy.value = error.value = more.value = false
}
async function save(format) {
  const current = generation
  const runs = filtered.value.slice((batch.value - 1) * 100, batch.value * 100).map(r => r.run)
  exporting.value = true
  exportFailed.value = false
  try {
    const blob = await service.post('/instance/training', runs, {
      params: { export: format }, responseType: 'blob', timeout: 600000, quiet: true
    })
    if (!(blob instanceof Blob) || (format === 'csv'
      ? !blob.type.startsWith('text/csv')
      : !blob.type.startsWith('application/json') || await blob.slice(0, 1).text() !== '[')) throw new Error()
    if (current === generation) downloadBlob(blob, 'experiments.' + format)
  } catch {
    if (current === generation) exportFailed.value = true
  } finally {
    if (current === generation) exporting.value = false
  }
}
function open() {
  reset()
  visible.value = true
  load()
}
async function load() {
  const current = generation
  busy.value = true
  error.value = false
  try {
    const params = { archive: 1, before: rows.value.at(-1)?.id }
    const res = await service({ url: '/instance/training', method: 'get', params })
    if (current !== generation) return
    if (res?.code !== 0) throw new Error()
    rows.value.push(...res.data)
    more.value = res.data.length === 100
  } catch {
    if (current === generation) error.value = true
  } finally {
    if (current === generation) busy.value = false
  }
}
</script>

<style scoped>
.exports { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
.exports button { margin: 0; }
article { overflow-wrap: anywhere; line-height: 1.6; border-top: 1px solid var(--el-border-color); padding: 16px 0; }
article p { margin: 4px 0; }
article label { display: inline-block; margin-inline-start: 8px; cursor: pointer; }
select { max-width: 100%; padding: 6px; margin-bottom: 12px; color: inherit; background: var(--el-bg-color); }
</style>
