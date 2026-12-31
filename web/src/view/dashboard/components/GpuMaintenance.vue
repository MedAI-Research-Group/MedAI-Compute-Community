<template>
  <div v-if="admin || blocked || guard.scheduled" class="guard" :class="{ warning: blocked }">
    <div v-if="blocked || guard.scheduled" :role="blocked ? 'alert' : 'status'">
      <strong>{{ guard.reason }}</strong>
      <div v-if="guard.expected" class="facts">
        <span>已识别 {{ guard.count }} / {{ guard.expected }} 张 GPU</span>
        <span v-if="guard.driver">内核驱动 {{ guard.driver }}</span>
        <span v-if="guard.library">驱动库 {{ guard.library }}</span>
      </div>
      <p v-if="guard.paused">自动维护已暂停，等待管理员重新安排。</p>
      <p v-else-if="guard.scheduled && guard.state !== 'maintenance'">
        北京时间 0{{ guard.hour }}:00–0{{ guard.hour + 2 }}:00 · 需连续空闲 30 分钟，当前 {{ Math.floor(guard.idle / 60) }} 分钟
      </p>
      <p v-if="admin && guard.blocker">{{ guard.blocker }}</p>
    </div>
    <template v-if="admin && guard.containers?.length">
      <div class="occupancy" tabindex="0">
        <table aria-label="影响维护的活动容器">
          <thead><tr><th>归属成员</th><th>实例</th><th>容器状态</th><th>平台会话</th><th>未结束训练</th><th>已分配 GPU</th><th>CPU 用量</th></tr></thead>
          <tbody>
            <tr v-for="item in guard.containers" :key="item.instanceId || item.name">
              <th scope="row">{{ item.owner }}</th>
              <td>
                <router-link v-if="item.instanceId" :to="{name:'instance',query:{name:item.name}}">{{ item.name || '#' + item.instanceId }} ↗</router-link>
                <span v-else>{{ item.name }}</span>
              </td>
              <td>{{ states[item.status] || '待核实' }}</td>
              <template v-if="item.instanceId">
                <td :class="{ engaged:item.sessions }">{{ item.sessions }} 个</td>
                <td :class="{ engaged:item.training }">{{ item.training }} 个</td>
                <td>{{ item.assigned }} 张</td>
                <td :title="item.usage ? '采样于 ' + date(new Date(item.usage.sampledAt).getTime()/1000) : ''">
                  {{ cpu(item.usage?.cpuCores) }}
                </td>
              </template>
              <td v-else colspan="4">未关联平台实例，无法核实活动</td>
            </tr>
          </tbody>
        </table>
      </div>
      <small class="note">点击实例名查看详情。会话和训练只统计平台记录，手动启动的程序可能仍在运行。已分配 GPU 数量不代表实际用量。</small>
    </template>
    <MaintenanceVisitors v-if="admin && !restarting && (blocked || guard.scheduled) && guard.visitors?.length"
      :visitors="guard.visitors" :disabled="disabled" />
    <div v-if="admin" class="tools">
      <small v-if="guard.at">最近自检 {{ date(guard.at) }}</small>
      <el-button link type="primary" :disabled="disabled" @click="send('check')">立即检测</el-button>
      <el-button link type="primary" :disabled="disabled || !['healthy','mismatch'].includes(guard.state)" @click="hour = guard.hour || 3; planning = true">安排维护</el-button>
      <el-button link type="primary" @click="history = true">故障记录</el-button>
      <el-button class="restart" link type="danger" :disabled="restartDisabled" @click="openRestart">立即重启</el-button>
    </div>
    <el-dialog v-if="admin" v-model="restarting" append-to-body title="立即重启整台服务器" width="min(460px, 94vw)"
      :show-close="!busy" :close-on-click-modal="false" :close-on-press-escape="!busy">
      <p>这会中断整台服务器的连接，未保存的工作可能丢失。请先确认所有成员已保存工作。</p>
      <p>本次跳过维护窗口和 30 分钟等待。仍会检查两套 Docker、任务、预留、其他用户的访问及 GPU 状态。检查不通过会取消本次请求。</p>
      <el-alert v-if="guard.containers?.length" type="warning" :closable="false" title="仍有活动容器。请先联系归属成员保存工作并停止实例。" />
      <el-alert v-if="failure" type="error" :closable="false" :title="failure" role="alert" />
      <MaintenanceVisitors v-if="restarting && visitors?.length" :visitors="visitors" :disabled="disabled" />
      <label for="gpu-reboot-confirm">请输入“确认重启”</label>
      <el-input id="gpu-reboot-confirm" v-model="confirmation" :disabled="busy" autocomplete="off" />
      <template #footer>
        <el-button :disabled="busy" @click="restarting = false">取消</el-button>
        <el-button type="danger" :loading="busy" :disabled="restartDisabled || !!guard.containers?.length || confirmation !== '确认重启'" @click="restart">确认重启服务器</el-button>
      </template>
    </el-dialog>
    <el-dialog v-if="admin" v-model="planning" append-to-body title="安排 GPU 维护" width="min(440px, 94vw)">
      <p>仅在以下北京时间窗口内执行本次维护。连续空闲 30 分钟后，{{ rebootOnly ? '将重启服务器以加载已安装的驱动' : '将检查并更新配套内核和 NVIDIA 驱动，必要时重启服务器' }}。</p>
      <el-radio-group v-model="hour" aria-label="维护窗口">
        <el-radio v-for="n in [2,3,4]" :key="n" :value="n">0{{ n }}:00–0{{ n+2 }}:00</el-radio>
      </el-radio-group>
      <p>有容器、任务、登录会话或无法确认空闲时自动顺延。保持平台网页打开也可能阻止维护。不会强制停止实例。</p>
      <template #footer>
        <el-button v-if="guard.scheduled" :disabled="disabled" @click="send('pause')">暂停维护</el-button>
        <el-button type="primary" :disabled="disabled" @click="send((rebootOnly ? 'schedule' : 'update') + hour)">确认安排</el-button>
      </template>
    </el-dialog>
    <el-dialog v-if="admin" v-model="history" append-to-body title="GPU 故障与恢复记录" width="min(540px, 94vw)">
      <p v-if="!guard.history?.length">暂无记录</p>
      <p v-for="(item,i) in guard.history" :key="i"><small>{{ date(item.at) }}</small>　{{ item.message }}</p>
    </el-dialog>
  </div>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import service from '@/utils/request'
import MaintenanceVisitors from './MaintenanceVisitors.vue'
const props = defineProps({ guard: { type: Object, required:true }, admin:Boolean, offline:Boolean })
const history = ref(false)
const planning = ref(false)
const hour = ref(3)
const busy = ref(false)
const restarting = ref(false)
const confirmation = ref('')
const failure = ref('')
const failedVisitors = ref(null)
const visitors = computed(() => failedVisitors.value ?? props.guard.visitors)
watch(() => props.guard, () => { failedVisitors.value = null })
const submitted = ref(false)
const blocked = computed(() => props.guard.state !== 'healthy')
const rebootOnly = computed(() => props.guard.rebootOnly || props.guard.state === 'mismatch')
const disabled = computed(() => busy.value || props.offline || props.guard.state === 'maintenance')
const restartDisabled = computed(() => disabled.value || submitted.value || !['healthy','mismatch'].includes(props.guard.state))
function openRestart() {
  failedVisitors.value = null
  confirmation.value = failure.value = ''
  restarting.value = true
}
async function restart() {
  if (!props.admin || restartDisabled.value || props.guard.containers?.length || confirmation.value !== '确认重启') return
  busy.value = true
  failure.value = ''
  const uncertain = '连接中断，重启结果暂未确认。请先核对服务器状态和故障记录，勿重复提交。'
  try {
    const res = await service({url:'/hostSystem/gpuMaintenance', method:'post', quiet:true,
      data:{action:'restartNow', confirmation:confirmation.value}})
    if (res.code !== 0) {
      failedVisitors.value = res.data?.visitors
      failure.value = !res.msg || res.msg === '请求失败，请重试' ? uncertain : res.msg
      return
    }
    submitted.value = true
    restarting.value = false
    ElMessage.success('已提交系统重启，连接将暂时中断')
  } catch {
    failure.value = uncertain
  } finally {
    confirmation.value = ''
    busy.value = false
  }
}
const date = at => new Date(at * 1000).toLocaleString('zh-CN', {hour12:false})
const states = {running:'运行中',paused:'已暂停',restarting:'重启中',removing:'移除中'}
function cpu(cores) {
  if (!Number.isFinite(cores)) return '—'
  return cores > 0 && cores < 0.01 ? '< 0.01 核' : cores.toFixed(2) + ' 核'
}
async function send(action) {
  if (!props.admin || disabled.value) return
  busy.value = true
  try {
    const res = await service({ url:'/hostSystem/gpuMaintenance', method:'post', data:{action}, quiet:true })
    if (res.code) return ElMessage.error(res.msg || '请求失败')
    planning.value = false
    ElMessage.success('已提交，等待宿主机确认')
  } catch {
    ElMessage.error('无法联系维护服务')
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.guard { margin-top:10px; font-size:13px; line-height:1.7; }
.warning { background:var(--medai-warning-bg); color:var(--medai-warning); padding:14px 16px; border-radius:10px; }
strong { font-size:15px; }
p { margin:6px 0; }
.occupancy { overflow:auto; max-height:260px; border:1px solid var(--medai-border); border-radius:8px; margin-top:10px; background:var(--medai-surface); color:var(--medai-text); }
table { width:100%; border-spacing:0; text-align:left; font-variant-numeric:tabular-nums; }
th,td { padding:7px 12px; white-space:nowrap; }
thead th { position:sticky; top:0; color:var(--medai-muted); background:var(--medai-secondary); font-weight:500; }
tbody tr+tr > * { border-top:1px solid var(--medai-rule); }
.engaged { font-weight:600; color:var(--medai-success); }
.note { display:block; margin-top:6px; font-size:12px; color:var(--medai-muted); }
.tools,.facts { display:flex; gap:6px 16px; flex-wrap:wrap; align-items:center; margin-top:6px; }
.tools small { color:var(--medai-muted); margin-right:auto; }
.tools .el-button { margin:0; color:var(--medai-primary); }
.tools .restart { color:var(--medai-danger); }
label { display:block; margin:16px 0 6px; font-weight:600; }
.tools .el-button:disabled { color:var(--medai-muted); }
</style>
