<template>
  <el-button @click="open = true">实例网络策略</el-button>
  <el-dialog v-model="open" title="实例网络策略" width="min(540px, 94vw)" append-to-body @open="refresh">
    <section v-loading="busy" class="policy">
      <el-alert v-if="!policy?.ready" type="warning" :closable="false"
        :title="policy?.reason || '尚未确认网络隔离状态'" />
      <template v-else>
        <div v-if="policy.publicWeb">公网访问策略 · HTTP / HTTPS · DNS {{ policy.dns }}</div>
        <div v-else>DNS {{ policy.dns }} · 依赖镜像 {{ policy.mirror }}</div>
        <p v-if="policy.publicWeb">出口仍拦截宿主机、内网和其他实例。策略就绪不代表外部站点可达。</p>
        <p>例外适用于此节点上的全部隔离实例。只添加经批准的单个科研服务，撤回将中断相关连接。</p>
        <form @submit.prevent="add">
          <el-input v-model.trim="ip" aria-label="服务 IPv4" placeholder="服务 IPv4" :disabled="busy" />
          <el-input-number v-model="port" :min="1" :max="65535" :precision="0" :controls="false"
            aria-label="TCP 端口" placeholder="TCP 端口" :disabled="busy" />
          <el-button type="primary" native-type="submit" :disabled="!valid || busy">添加例外</el-button>
        </form>
        <div v-if="!policy.exceptions?.length">暂无科研服务例外</div>
        <div v-for="target in policy.exceptions" :key="target.ip + ':' + target.port" class="entry">
          <code>{{ target.ip }}:{{ target.port }}</code>
          <el-button type="danger" plain size="small" :disabled="busy" @click="change('delete', target)">撤回</el-button>
        </div>
      </template>
      <el-button class="reload" :disabled="busy" @click="refresh">重新核对</el-button>
    </section>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import service from '@/utils/request'

const open = ref(false)
const busy = ref(false)
const policy = ref(null)
const ip = ref('')
const port = ref()
const valid = computed(() => {
  const parts = ip.value.split('.')
  return parts.length === 4 && parts.every(part => /^(0|[1-9]\d{0,2})$/.test(part) && Number(part) <= 255) &&
    Number.isInteger(port.value) && port.value > 0 && port.value <= 65535
})

function refresh() {
  if (busy.value) return
  policy.value = null
  return change('get')
}

async function change(method, data) {
  if (busy.value) return
  busy.value = true
  try {
    const result = await service({ url: '/hostSystem/networkPolicy', method, data })
    policy.value = result.code === 0 ? result.data : { reason: result.msg }
    if (method === 'post' && result.code === 0) {
      ip.value = ''
      port.value = undefined
    }
  } finally {
    busy.value = false
  }
}

function add() {
  if (valid.value) return change('post', { ip: ip.value, port: port.value })
}
</script>

<style scoped>
.policy { display: grid; gap: 14px; }
p { margin: 0; color: var(--medai-muted); line-height: 1.6; }
form, .entry { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
form > .el-input { flex: 1; min-width: 145px; }
form > .el-input-number { width: 110px; }
.entry { justify-content: space-between; }
.reload { justify-self: end; }
</style>
