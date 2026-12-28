<template>
  <el-button v-if="user.canUsePersonalTools && row.userId === user.userInfo.ID && ['running', 'unknown'].includes(row.containerStatus)" link type="primary" @click="load">定时关机</el-button>
  <el-dialog v-model="open" title="本次运行的定时关机" width="min(480px, 94vw)" append-to-body destroy-on-close>
    <p>{{ row.name }} #{{ row.ID }} · {{ zone }}</p>
    <div v-if="plan" class="plan">
      <p v-if="pending" role="status">当前计划 {{ date(plan.at) }} · {{ plan.interrupt ? '已允许中断' : '有活动则延期' }}</p>
      <p v-else>本次运行暂无生效计划</p>
      <p v-if="plan.reason">{{ plan.reason }}</p>
      <el-form label-position="top" :disabled="busy">
        <el-form-item label="关机时间">
          <el-date-picker v-model="at" type="datetime" placeholder="选择本地日期和时间" :clearable="false" />
        </el-form-item>
        <p v-if="locked">短任务最晚于 {{ date(plan.hardDeadline) }} 强制关机，只能提前，不能取消。</p>
        <el-checkbox v-model="interrupt" :disabled="locked">即使有活跃任务，也允许到点中断并关机</el-checkbox>
      </el-form>
      <el-alert :type="interrupt ? 'warning' : 'info'" :closable="false"
        :title="interrupt ? '未保存的进度可能丢失，请先保存检查点。' : '检测到活动或缺样时延期 10 分钟，并发送站内消息。'" />
      <p>到点前 5 分钟内提醒。{{ locked ? '短任务期间不能直接重启。' : '重启后计划失效。' }}停机保留环境和工作目录。</p>
    </div>
    <p v-else>{{ busy ? '正在核实本次运行…' : '无法读取计划，请关闭后重试。' }}</p>
    <template #footer>
      <el-button v-if="pending && !locked" :disabled="busy" type="danger" plain @click="save(true)">取消计划</el-button>
      <el-button type="primary" :disabled="busy || !plan || !at" @click="save(false)">{{ pending ? '修改计划' : '设置计划' }}</el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import service from '@/utils/request'
import { useUserStore } from '@/pinia/modules/user'

const user = useUserStore()

const props = defineProps({ row: { type: Object, required: true } })
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
const date = value => new Date(value).toLocaleString()
const open = ref(false)
const plan = ref(null)
const pending = computed(() => plan.value?.status === 'pending')
const locked = computed(() => pending.value && !!plan.value.hardDeadline)
const at = ref(null)
const interrupt = ref(false)
const busy = ref(false)
const request = (id, data) => service({
  url: '/instance/shutdownPlan', params: { ID: id }, method: data ? 'post' : 'get', data
})
watch(() => props.row.ID, () => { open.value = false })

async function load() {
  if (busy.value) return
  const id = props.row.ID
  plan.value = null
  open.value = busy.value = true
  try {
    const res = await request(id)
    if (res?.code !== 0 || id !== props.row.ID) return
    plan.value = res.data
    at.value = pending.value ? new Date(plan.value.at) : new Date(Date.now() + 3600000)
    interrupt.value = pending.value && plan.value.interrupt
  } catch {
    ElMessage.error('无法核实计划，请重试')
  } finally {
    busy.value = false
  }
}

async function save(cancel) {
  const id = props.row.ID
  const { runKey, revision } = plan.value
  if (locked.value && (cancel || !interrupt.value || at.value > new Date(plan.value.hardDeadline))) return ElMessage.warning('短任务只能提前关机')
  if (!cancel && at.value <= new Date()) return ElMessage.warning('请选择未来的时间')
  const data = { runKey, revision, cancel, interrupt: interrupt.value, at: at.value }
  busy.value = true
  try {
    if (!cancel && data.interrupt) {
      await ElMessageBox.confirm('将在 ' + date(data.at) + ' 停止实例，可能丢失未保存进度。', '确认中断任务', { type: 'warning' })
    }
    if (id !== props.row.ID) return
    const res = await request(id, data)
    if (res?.code === 0) {
      ElMessage.success(cancel ? '已取消计划' : '已设置定时关机')
      open.value = false
    }
  } catch (err) {
    if (err !== 'cancel' && err !== 'close') ElMessage.error('请重新打开并核对生效计划')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.plan { display: grid; gap: 12px; margin-top: 12px; }
.plan :deep(.el-checkbox__label) { white-space: normal; }
</style>
