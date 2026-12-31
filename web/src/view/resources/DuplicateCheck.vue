<template>
  <el-dialog :model-value="true" title="重复数据检测" width="min(800px, 95vw)" top="7vh" append-to-body
    :close-on-click-modal="false" @close="emit('close')">
    <section class="check">
      <header>
        <div>
          <strong>每周日 03:00 自动检测 · 北京时间</strong>
          <p>只生成报告，清理需逐项确认。关闭窗口后任务继续运行。</p>
        </div>
        <el-button type="primary" :icon="Search" :loading="busy" :disabled="!!selected || !report" @click="submit('scan')">立即检测</el-button>
      </header>
      <div v-if="error" role="alert">{{ error }} <el-button @click="refresh">重新读取</el-button></div>
      <p v-else-if="!report" role="status">正在读取检测记录…</p>
      <template v-if="report">
        <el-alert v-if="report.running" type="info" :closable="false"
          :title="report.running === 'clean' ? '正在重新核对引用和文件内容，校验通过后清理…' : '检测中，已检查 ' + report.progress + ' 项…'" />
        <el-alert v-else-if="report.failure || report.notice" :type="report.failure ? 'warning' : 'success'" :closable="false" :title="report.failure || report.notice" />
        <p>下次检测 {{ date(report.next) }} <span v-if="report.scannedAt"> · 上次完成 {{ date(report.scannedAt) }}</span></p>
        <template v-if="report.scannedAt">
          <div class="stats">
            <div>重复占用<strong>{{ displayBytes(report.duplicateBytes) }}</strong></div>
            <div>预计可释放<strong>{{ displayBytes(report.reclaimable) }}</strong></div>
            <div>待确认<strong>{{ actionable }} 项</strong></div>
          </div>
          <p>检查 {{ report.checked }} 项 · 跳过 {{ report.skipped }} 项 · {{ report.history ? '已检查历史目录' : '历史目录未接入或不可用' }}</p>
          <p>空间按已校验副本的磁盘块估算。私有清单匹配、未匹配的历史目录和跳过项不计入。</p>
          <div v-if="!items.length" class="empty">本次检查范围内未发现重复数据。</div>
          <div v-else class="results">
            <article v-for="item in items" :key="item.id">
              <div class="line">
                <div>
                  <small>{{ kinds[item.kind] }} · {{ disk(item.disk) }}</small>
                  <strong>{{ item.name }}</strong>
                </div>
                <div class="amount">{{ displayBytes(item.allocated || item.size) }}
                  <p>{{ item.allocated ? '磁盘占用' : '文件大小' }} · {{ item.files.toLocaleString() }} 个文件</p>
                </div>
              </div>
              <div class="line">
                <div>
                  <p v-if="item.keep">{{ item.kind === 'private' ? '清单匹配' : '保留' }} · {{ disk(item.keepDisk) }} · {{ item.keep }}</p>
                  <p v-if="item.blocked">{{ item.blocked }}</p>
                </div>
                <el-button v-if="!item.blocked && selected !== item.id" :disabled="busy || !!selected || !!error" @click="select(item.id)">核对清理</el-button>
              </div>
              <div v-if="selected === item.id" class="confirm">
                <strong>将永久删除 {{ item.name }}（{{ disk(item.disk) }}）</strong>
                <p v-if="item.lastVersion">这是该数据集的最后一个版本，资源卡片也会被移除。</p>
                <p>保留 {{ item.keep }}（{{ disk(item.keepDisk) }}）。如文件或引用发生变化，清理会停止。</p>
                <label v-if="item.kind === 'history'" class="consent">
                  <input v-model="offline" type="checkbox">已确认平台外没有程序使用或写入此目录
                </label>
                <el-input v-model="confirmation" aria-label="输入待清理名称" :placeholder="'请输入完整名称 ' + item.name" autocomplete="off" />
                <footer>
                  <el-button :disabled="sending" @click="select('')">取消</el-button>
                  <el-button type="danger" :disabled="busy || !!error || confirmation !== item.name || (item.kind === 'history' && !offline)"
                    @click="submit('clean')">确认永久清理</el-button>
                </footer>
              </div>
            </article>
          </div>
        </template>
        <div v-else-if="!report.running" class="empty">暂无检测报告，可立即检测或等待定时任务。</div>
      </template>
    </section>
  </el-dialog>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { Search } from '@element-plus/icons-vue'
import { getDuplicateReport, requestDuplicateTask } from '@/api/resources'
import { displayBytes } from '@/utils/hostFormat'

const emit = defineEmits(['close', 'changed'])
const report = shallowRef(null)
const error = ref('')
const selected = ref('')
const confirmation = ref('')
const offline = ref(false)
const sending = ref(false)
const busy = computed(() => sending.value || !!report.value?.running)
const items = computed(() => report.value?.candidates || [])
const actionable = computed(() => items.value.filter(item => !item.blocked).length)
const kinds = { history: '历史目录', public: '公开版本', private: '私有版本' }
const disk = value => value === 'ssd' ? 'SSD' : 'HDD'
const date = value => new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false })
const controller = new AbortController()
let timer
let cleaning = false

function select(id) {
  selected.value = id
  confirmation.value = ''
  offline.value = false
}
async function refresh() {
  clearTimeout(timer)
  error.value = ''
  try {
    const res = await getDuplicateReport(controller.signal)
    if (controller.signal.aborted) return
    if (res.code !== 0) throw new Error(res.msg || '读取检测报告失败')
    report.value = res.data
    if (res.data.running === 'clean') cleaning = true
    if (res.data.running) timer = setTimeout(refresh, 4000)
    else if (cleaning) {
      cleaning = false
      emit('changed')
    }
  } catch (e) {
    error.value = e?.message || '读取检测报告失败'
  }
}
async function submit(action) {
  if (busy.value) return
  sending.value = true
  try {
    const res = await requestDuplicateTask(action === 'scan' ? { action } : {
      action, id: selected.value, confirmation: confirmation.value, offline: offline.value
    })
    if (res.code !== 0) throw new Error(res.msg || '操作失败，请重新读取')
    cleaning = action === 'clean'
    select('')
    if (!controller.signal.aborted) await refresh()
  } catch (e) {
    select('')
    error.value = e?.message || '提交结果未知，请重新读取'
  } finally {
    sending.value = false
  }
}
onMounted(refresh)
onBeforeUnmount(() => {
  clearTimeout(timer)
  controller.abort()
})
</script>

<style scoped>
.check { max-height: 74vh; overflow-y: auto; padding: 0 5px; color: var(--medai-text); line-height: 1.6; overflow-wrap: anywhere; }
header, .line, footer { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
p, small { margin: 3px 0; color: var(--medai-muted); font-size: 13px; }
strong { display: block; }
.stats { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; margin: 14px 0 10px; }
.stats div, .empty { padding: 14px; background: var(--medai-soft, var(--el-fill-color-light)); border-radius: 10px; }
.stats strong { font-size: clamp(15px, 3vw, 22px); font-variant-numeric: tabular-nums; }
.stats div:nth-child(2) strong { color: var(--medai-primary); }
.empty { text-align: center; margin-top: 16px; }
article { margin-top: 12px; padding: 12px 16px; border: 1px solid var(--medai-border); border-radius: 10px; }
.line + .line { margin-top: 6px; }
.amount { text-align: right; flex-shrink: 0; font-weight: 600; }
.amount p { font-weight: 400; }
.confirm { background: var(--el-color-danger-light-9); border-radius: 8px; padding: 12px; margin-top: 8px; }
.confirm strong, [role=alert] { color: var(--el-color-danger); }
.consent { display: flex; align-items: center; gap: 8px; cursor: pointer; padding-block: 8px; }
.consent input { width: 16px; height: 16px; flex-shrink: 0; accent-color: var(--medai-primary); }
footer { margin-top: 10px; justify-content: flex-end; }
@media(max-width: 540px) {
  header, .line { flex-wrap: wrap; gap: 4px; }
  .stats div { padding: 8px; font-size: 12px; }
  .amount { text-align: left; }
}
</style>
