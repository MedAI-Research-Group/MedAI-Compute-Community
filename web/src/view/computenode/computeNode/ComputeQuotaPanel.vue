<template>
  <el-button v-if="!headless" @click="open()">计算配额</el-button>
  <el-drawer v-model="visible" title="账号计算配额" size="min(820px, 100vw)" append-to-body>
    <div v-loading="busy">
      <p>停止后释放运行名额和算力，删除后释放实例名额。下调额度不会停止已有训练。0 表示禁用该项，恢复默认后跟随默认额度。</p>
      <div class="actions">
        <el-button :disabled="busy" @click="refresh">刷新用量</el-button>
        <el-button v-if="report && !owner" @click="edit()">设置默认额度</el-button>
      </div>
      <template v-if="report">
        <p v-if="report.default">默认额度 · {{ fields.map(([key, label]) => label + ' ' + report.default[key]).join(' / ') }}</p>
        <p v-else>尚未配置默认额度，成员需先获得额度。</p>
        <section v-if="draft" ref="editor">
          <h3>{{ target ? `${accountName(target)} #${target.ownerId} 的个人额度` : '默认额度' }}</h3>
          <div class="actions">
            <label v-for="[key, label] in fields" :key="key">
              {{ label }}
              <el-input-number v-model="draft[key]" :aria-label="label" :min="0" :max="2147483647" :precision="0" controls-position="right" />
            </label>
          </div>
          <div class="actions">
            <el-button type="primary" :disabled="busy || fields.some(([key]) => draft[key] == null)" @click="save(target?.ownerId || 0, draft)">
              {{ target ? '保存个人额度' : '保存默认额度' }}
            </el-button>
            <el-button @click="draft = null">取消</el-button>
          </div>
        </section>
        <el-input v-if="!owner" v-model="search" clearable placeholder="按昵称、账号或 ID 筛选" />
        <p v-else-if="!filtered.length" role="status">该账号暂无可管理的计算配额。</p>
        <section v-for="a in filtered" :key="a.ownerId">
          <div class="actions">
            <strong :title="a.username">{{ accountName(a) }}</strong>
            <span>#{{ a.ownerId }} · {{ a.override ? '个人额度' : '沿用默认' }}</span>
            <el-button link type="primary" @click="edit(a)">设置个人额度</el-button>
            <el-button v-if="a.override" link :disabled="busy" @click="save(a.ownerId, null)">恢复默认</el-button>
          </div>
          <ComputeUsage :account="a" :has-g-p-u="report.hasGPU" />
        </section>
      </template>
    </div>
  </el-drawer>
</template>

<script setup>
import { computed, nextTick, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { listQuotas, quotaFields, updateQuota } from '@/api/instance/computeQuota'
import ComputeUsage from '@/components/ComputeUsage.vue'

const props = defineProps({ headless: Boolean })
const emit = defineEmits(['changed'])
defineExpose({ open, editDefault })
const owner = ref()
const visible = ref(false)
const busy = ref(false)
const report = ref()
const search = ref('')
const target = ref()
const draft = ref()
const editor = ref()
const fields = computed(() => quotaFields(report.value?.hasGPU))
const filtered = computed(() => {
  if (owner.value) return report.value.accounts.filter(account => account.ownerId === owner.value)
  const query = search.value.trim().toLowerCase()
  return report.value.accounts.filter(a =>
    [a.nickName, a.username, a.ownerId].some(value => String(value ?? '').toLowerCase().includes(query))
  )
})

function accountName(account) {
  return account.nickName?.trim() || account.username
}

function open(ownerId) {
  if (props.headless && !(ownerId > 0)) return
  owner.value = ownerId
  visible.value = true
  search.value = ''
  return refresh()
}

async function editDefault() {
  if (props.headless) return
  await open()
  if (visible.value && report.value && !owner.value) await edit()
}

async function refresh() {
  busy.value = true
  draft.value = null
  report.value = null
  try {
    const { code, data } = await listQuotas()
    if (code === 0) report.value = data
  } finally {
    busy.value = false
  }
}

async function edit(account) {
  target.value = account
  draft.value = { gpu: 0, ...(account ? account.limit : report.value.default) }
  await nextTick()
  editor.value?.scrollIntoView({ block: 'nearest' })
}

async function save(ownerId, limit) {
  busy.value = true
  try {
    const { code } = await updateQuota(ownerId, limit)
    if (code !== 0) return
    ElMessage.success('计算配额已更新')
    emit('changed')
    await refresh()
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin: 10px 0; overflow-wrap: anywhere; }
label { display: grid; gap: 5px; font-size: 13px; }
label .el-input-number { width: 132px; }
section { margin: 16px 0; padding: 12px; border: 1px solid var(--el-border-color); border-radius: 8px; }
</style>
