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
    <div v-if="admin" class="tools">
      <small v-if="guard.at">最近自检 {{ date(guard.at) }}</small>
      <el-button link type="primary" :disabled="disabled" @click="send('check')">立即检测</el-button>
      <el-button link type="primary" :disabled="disabled || !['healthy','mismatch'].includes(guard.state)" @click="hour = guard.hour || 3; planning = true">安排维护</el-button>
      <el-button link type="primary" @click="history = true">故障记录</el-button>
    </div>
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
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import service from '@/utils/request'
const props = defineProps({ guard: { type: Object, required:true }, admin:Boolean, offline:Boolean })
const history = ref(false)
const planning = ref(false)
const hour = ref(3)
const busy = ref(false)
const blocked = computed(() => props.guard.state !== 'healthy')
const rebootOnly = computed(() => props.guard.rebootOnly || props.guard.state === 'mismatch')
const disabled = computed(() => busy.value || props.offline || props.guard.state === 'maintenance')
const date = at => new Date(at * 1000).toLocaleString('zh-CN', {hour12:false})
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
.tools,.facts { display:flex; gap:6px 16px; flex-wrap:wrap; align-items:center; margin-top:6px; }
.tools small { color:var(--medai-muted); margin-right:auto; }
.tools .el-button { margin:0; color:var(--medai-primary); }
.tools .el-button:disabled { color:var(--medai-muted); }
</style>
