<template>
  <div v-if="admin" class="activity">
    <el-button @click="open = true; load()">使用历史与闲置提醒</el-button>
    <el-drawer v-model="open" title="使用历史与闲置提醒" size="min(760px, 100%)" append-to-body>
      <p>默认仅提醒。观察窗口结束后，连续低使用达到阈值才提醒。修改时长或自动策略会重新观察。优先归还 GPU，无法安全切换时不自动关机。</p>
      <el-form v-if="policy" label-position="top" inline>
        <el-form-item v-for="[key, label] in fields" :key="key" :label="label + '（分钟）'">
          <el-input-number v-model="policy[key]" :min="1" :max="43200" :precision="0" />
        </el-form-item>
        <el-checkbox v-model="policy.autoRelease" :disabled="busy || !!policy.autoStop">提醒期满自动归还 GPU，切回无卡</el-checkbox>
        <el-checkbox v-model="policy.autoStop" :disabled="busy || !!policy.autoRelease">提醒期满自动停机</el-checkbox>
      </el-form>
      <el-button :disabled="!policy || busy" type="primary" @click="save">保存策略</el-button>
      <el-button :disabled="busy" @click="load">刷新记录</el-button>
      <div v-if="policy">
        <el-button type="danger" plain :disabled="busy || !batch.length || dirty" @click="stop">
          复核并停止所选实例（{{ batch.length }}）
        </el-button>
        <p v-if="dirty">请先保存策略或刷新记录，再选择停机候选。</p>
        <p v-for="result in results" :key="result.instanceId" role="status">
          #{{ result.instanceId }} · {{ labels[result.status] }} · {{ result.reason }}
        </p>
      </div>
      <article v-for="item in rows" :key="item.instanceId">
        <strong>{{ item.name }} #{{ item.instanceId }} · 账号 {{ item.ownerId }}</strong>
        <p>最近有效使用 {{ date(item.lastUsed) }} · 最近成功 SSH 登录 {{ date(item.lastSSHLogin) }} · 当前会话 {{ item.sessions }}</p>
        <p>{{ item.round ? '已提醒 ' + date(item.notifiedAt) + ' · ' : '' }}{{ item.reason }}</p>
        <p v-if="item.stopAt">{{ item.release ? '预计归还 GPU' : '拟停机时间' }} {{ date(item.stopAt) }}</p>
        <el-checkbox v-if="item.round" v-model="selected" :disabled="busy || dirty" :value="item.round">选择停机候选</el-checkbox>
        <el-checkbox v-if="policy" v-model="policy.exemptIds" :disabled="busy" :value="item.instanceId">豁免此实例</el-checkbox>
        <details v-if="item.history?.length">
          <summary>查看采样</summary>
          <div class="samples">
            <table>
              <thead><tr><th>时间</th><th>CPU（单核）</th><th>GPU 使用率 / 显存</th><th>任务</th><th>累计读写 B</th></tr></thead>
              <tbody>
                <tr v-for="sample in [...item.history].reverse()" :key="sample.at">
                  <td>{{ date(sample.at) }}</td><td>{{ percent(sample.cpu) }}</td>
                  <td>{{ sample.gpuState === 'none' ? '无设备' : percent(sample.gpu) + ' / ' + percent(sample.gpuMemory) }}</td>
                  <td>{{ sample.tasks == null ? '缺样' : sample.tasks ? '有' : sample.editor ? 'VS Code 驻留' : '无' }}</td>
                  <td>{{ sample.io ?? '缺样' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </details>
        <span v-else> 暂无采样</span>
      </article>
    </el-drawer>
  </div>
  <template v-else>
    <el-alert v-for="item in rows" :key="item.round" class="activity" type="warning" :closable="false" :title="item.name + ' · 闲置提醒'">
      <p>{{ item.reason }}。{{ item.stopAt ? (item.release ? '预计复核并归还 GPU ' : '拟停机时间 ') + date(item.stopAt) : '仅提醒，不自动停机' }}。</p>
      <el-button :loading="busy" @click="confirm(item)">继续使用</el-button>
      <el-button v-if="item.hasGPU" :disabled="busy" @click="release(item, 'release')">归还 GPU，切回无卡</el-button>
      <el-button :disabled="busy" type="danger" plain @click="release(item, 'stop')">立即停机释放算力</el-button>
    </el-alert>
  </template>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import service from '@/utils/request'

const props = defineProps({ admin: Boolean })
const url = '/instance/idle'
const fields = [['windowMinutes', '观察窗口'], ['idleMinutes', '持续闲置阈值'], ['graceMinutes', '提醒期']]
const rows = ref([])
const policy = ref(null)
const open = ref(false)
const saved = ref('')
const dirty = computed(() => saved.value !== JSON.stringify(policy.value))
const selected = ref([])
const results = ref([])
const labels = { stopped: '已停止', skipped: '跳过', failed: '失败' }
const batch = computed(() => rows.value
  .filter(item => item.round && selected.value.includes(item.round))
  .map(({ instanceId, round }) => ({ instanceId, round })))

async function stop() {
  const targets = batch.value
  const ids = targets.map(item => '#' + item.instanceId).join('、')
  try {
    await ElMessageBox.confirm(
      '立即复核 ' + ids + '，无需等待提醒期结束。仍闲置的实例将停止，环境和工作目录保留。',
      '确认批量停机', { confirmButtonText: '确认停机', cancelButtonText: '取消', type: 'warning' }
    )
  } catch {
    return
  }
  busy.value = true
  results.value = []
  try {
    const res = await service({ url: '/instance/idleStop', method: 'post', data: targets, timeout: 60000 * targets.length })
    if (res?.code === 0) results.value = res.data
  } catch {
    ElMessage.error('无法确认停机结果，请刷新并查看操作审计')
  } finally {
    busy.value = false
    await load()
  }
}
const busy = ref(false)
const date = value => value ? new Date(value).toLocaleString() : '暂无记录'
const percent = value => value == null ? '缺样' : value.toFixed(2) + '%'

async function load() {
  if (busy.value) return
  busy.value = true
  try {
    const res = await service({ url, method: 'get', params: props.admin ? undefined : { mine: true }, quiet: !props.admin })
    rows.value = res?.data?.instances || []
    policy.value = res?.data?.policy
    saved.value = JSON.stringify(policy.value)
    selected.value = []
  } catch {
    rows.value = []
    policy.value = null
  } finally {
    busy.value = false
  }
}

async function update(request, message) {
  busy.value = true
  try {
    const res = await service({ url, ...request })
    if (res?.code === 0) ElMessage.success(message)
  } finally {
    busy.value = false
    await load()
  }
}
const save = () => update({ method: 'put', data: policy.value }, '已保存闲置策略')
const confirm = item => update({ method: 'post', params: { ID: item.instanceId }, data: { round: item.round } }, '已确认继续使用')

async function release(item, action) {
  const message = action === 'release' ? '复核后切回无卡开发，无法安全切换时保留原状。' : '复核后立即停止整台实例，保留环境和工作目录。'
  try {
    await ElMessageBox.confirm(message, item.name + ' · 确认释放', { type: 'warning', confirmButtonText: '确认释放' })
  } catch {
    return
  }
  busy.value = true
  try {
    const res = await service({ url, method: 'post', params: { ID: item.instanceId }, data: { round: item.round, action }, timeout: 120000 })
    if (res?.code === 0) ElMessage({ type: ['stopped', 'released'].includes(res.data.status) ? 'success' : 'warning', message: res.data.reason })
  } catch {
    ElMessage.error('请刷新核对回收结果')
  } finally {
    busy.value = false
    await load()
  }
}

let timer
onMounted(() => {
  if (props.admin) return
  load()
  timer = setInterval(load, 30000)
})
onUnmounted(() => clearInterval(timer))
</script>

<style scoped>
.activity { margin-bottom: 12px; }
article { padding: 16px 0; border-bottom: 1px solid var(--el-border-color); overflow-wrap: anywhere; }
p { margin: 6px 0; line-height: 1.6; }
summary { cursor: pointer; color: var(--el-color-primary); }
.samples { max-height: 320px; overflow: auto; }
table { width: 100%; white-space: nowrap; text-align: left; font-size: 13px; }
th, td { padding: 6px; }
</style>
