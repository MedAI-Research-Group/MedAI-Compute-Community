<template>
  <section class="audit">
    <h1>操作审计</h1>
    <form class="medai-card filters" @submit.prevent="search">
      <label>账号 ID<input v-model="form.account" type="number" min="1" placeholder="操作者或所有者" /></label>
      <label>实例 ID<input v-model="form.instanceId" type="number" min="1" placeholder="全部实例" /></label>
      <label>动作<select v-model="form.action">
        <option value="">全部动作</option>
        <option v-for="(name, key) in actions" :key="key" :value="key">{{ name }}</option>
      </select></label>
      <label>结果<select v-model="form.result">
        <option value="">全部结果</option>
        <option v-for="(name, key) in results" :key="key" :value="key">{{ name }}</option>
      </select></label>
      <label>开始时间<input v-model="form.start" type="datetime-local" step="1" /></label>
      <label>结束时间<input v-model="form.end" type="datetime-local" step="1" /></label>
      <label>请求 ID<input v-model.trim="form.requestId" placeholder="关联同一次请求" /></label>
      <div>
        <el-button native-type="submit" type="primary" :loading="loading">查询</el-button>
        <el-button @click="reset">重置</el-button>
      </div>
    </form>
    <div v-loading="loading" class="medai-card records">
      <p class="hint">时间按本地时区显示。文件和数据集路径以指纹显示，可用请求 ID 关联同一次操作。</p>
      <el-alert v-if="failed" type="error" title="查询失败，请检查时间范围或重试" :closable="false" />
      <el-empty v-else-if="!rows.length && !loading" description="没有符合条件的操作" />
      <article v-for="(row, index) in rows" :key="index">
        <div>
          <strong>{{ actions[row.action] || row.action }}</strong>
          <el-tag :type="tags[row.result]">{{ results[row.result] || row.result }}</el-tag>
          <small>{{ new Date(row.time).toLocaleString() }}</small>
        </div>
        <div>
          <strong>{{ identity(row) }}</strong>
          <small>操作者 {{ row.actorId || '—' }} · 所有者 {{ row.ownerId || '—' }}</small>
          <small v-if="row.policy">策略 {{ row.policy }}</small>
        </div>
        <div>
          <span>{{ row.target }}</span>
          <small v-if="row.instanceId">实例 #{{ row.instanceId }}</small>
          <small v-if="row.reason">{{ reasons[row.reason] || row.reason }}</small>
        </div>
        <div>
          <small>请求 ID · 点击查看关联事件</small>
          <button type="button" @click="trace(row.requestId)">{{ row.requestId }}</button>
        </div>
      </article>
      <el-pagination v-if="total" small layout="total, prev, pager, next" :pager-count="5"
        :current-page="page" :page-size="size" :total="total" @current-change="load" />
    </div>
  </section>
</template>

<script setup>
import { onMounted, ref } from 'vue'
import { listComputeAudit } from '../../api/hostSystem'

const actions = {
  'environment.inspect': '查看环境清单', 'dependencies.export': '导出依赖清单', 'snapshot.save': '保存环境快照', 'snapshot.restore': '恢复环境快照', 'snapshot.delete': '删除环境快照',
  'quota.update': '变更配额', 'storage.copy': '持久副本写入', 'spec.update': '变更产品规格', 'instance.create': '创建实例', 'instance.update': '更新实例或规格', 'instance.delete': '删除实例',
  'instance.start': '启动实例', 'instance.stop': '停止实例', 'instance.restart': '重启实例',
  'credential.register': '登记公钥', 'credential.revoke': '撤销公钥',
  'transfer.connect': '文件传输连接', 'transfer.upload': '远程上传', 'transfer.download': '远程下载',
  'ssh.login': 'SSH 登录', 'ssh.disconnect': 'SSH 断开', 'ssh.shell': 'SSH 终端',
  'credential.reset': '重置密码', 'credential.reveal': '查看容器密码',
  'terminal.connect': '连接终端', 'terminal.disconnect': '断开终端', 'instance.logs': '查看日志',
  'dataset.access': '访问数据集', 'dataset.mount': '挂载数据集',
  'dataset.update': '更新数据集', 'dataset.private': '数据集转为私有',
  'model.update': '更新模型', 'model.private': '模型转为私有',
  'model.mount': '挂载模型', 'model.delete': '删除模型', 'model.apply': '申请公开模型',
  'model.verify': '核验模型文件', 'model.review': '模型公开审核',
  'dataset.delete': '删除数据集', 'dataset.review': '数据集公开审核', 'dataset.publish': '发布公开数据集',
  'file.delete': '删除文件', 'file.content': '保存文件', 'file.create': '创建文件',
  'file.mkdir': '创建目录', 'file.rename': '移动文件', 'file.upload': '上传文件', 'file.download': '读取原始文件',
  'network.allow': '添加网络例外', 'network.revoke': '撤销网络例外',
  'editor.cache': '缓存开发环境组件', 'editor.prune': '清理开发环境组件缓存', 'editor.install': '安装开发环境组件',
  'directory.bind': '绑定工作目录', 'directory.assign': '分配工作目录', 'directory.copy': '复制工作目录', 'directory.delete': '删除工作目录',
  'idle.policy': '变更闲置策略', 'idle.notify': '闲置提醒', 'idle.confirm': '确认继续使用',
  'queue.change': '变更 GPU 排队或预约', 'grant.change': '变更多卡申请或授权', 'spec.switch': '切换实例规格',
  'spec.force_switch': '强制切换实例规格',
  'training.change': '变更训练任务', 'training.stop': '训练结束后停机', 'training.cpu': '训练结束后切换 CPU',
  'shutdown.change': '变更定时关机计划', 'shutdown.execute': '执行定时关机',
  'report.authorize': '变更报表权限', 'gpu.report.grant': '报表授权', 'gpu.report.revoke': '撤销报表授权',
  'idle.release': '闲置释放 GPU', 'gpu.reclaim': '回收 GPU', 'idle.stop': '闲置停机', 'access.denied': '其他访问拒绝'
}
const results = { success: '成功', failure: '失败', denied: '拒绝' }
const tags = { success: 'success', failure: 'danger', denied: 'warning' }
const reasons = {
  invalid_credentials_or_access: '凭据或权限无效', instance_unavailable: '实例不可用',
  execution_unavailable: '执行环境未就绪', access_changed: '访问权限已失效',
  permission_denied: '没有权限', authentication_required: '登录无效', operation_failed: '操作未完成',
  stream_closed: '终端已关闭', session_revoked: '会话已失效', stream_error: '终端通信失败',
  terminal_unavailable: '无法连接终端', file_not_found: '文件不存在', invalid_password: '密码不符合要求'
}
function identity(row) {
  if (row.actorKind === 'system') return '系统执行'
  if (row.actorKind === 'anonymous') return '身份未核验'
  if (row.actorId === row.ownerId) return '本人操作'
  if (row.actorKind === 'admin') return row.ownerId ? '管理员代操作' : '管理员操作'
  return '成员操作'
}

const form = ref({})
const rows = ref([])
const loading = ref(false)
const failed = ref(false)
const page = ref(1)
const total = ref(0)
const size = ref(30)
let filters = {}
let generation = 0
async function load(next) {
  const current = ++generation
  loading.value = true
  failed.value = false
  try {
    const response = await listComputeAudit({ ...filters, page: next })
    if (current !== generation) return
    if (response.code !== 0) throw new Error()
    rows.value = response.data.list
    total.value = response.data.total
    size.value = response.data.pageSize
    page.value = next
  } catch {
    if (current !== generation) return
    failed.value = true
    rows.value = []
    total.value = 0
  } finally {
    if (current === generation) loading.value = false
  }
}
function search() {
  filters = { ...form.value }
  for (const key of ['start', 'end']) {
    if (filters[key]) filters[key] = new Date(filters[key]).toISOString()
    else delete filters[key]
  }
  load(1)
}
function trace(requestId) {
  form.value = { requestId, action: '', result: '' }
  search()
}
function reset() { trace('') }
onMounted(reset)
</script>

<style scoped>
.audit { display: grid; gap: 16px; min-width: 0; grid-template-columns: minmax(0, 1fr); }
h1 { font-size: var(--medai-title-size); letter-spacing: -.04em; margin: 0; }
.filters, article { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 16px; }
.filters { padding: 20px; align-items: end; }
label { display: grid; gap: 6px; font-size: 13px; min-width: 0; }
input, select { box-sizing: border-box; width: 100%; min-width: 0; height: 34px; border: 1px solid var(--el-border-color); background: var(--el-bg-color); color: inherit; border-radius: 11px; padding: 0 10px; }
.records { padding: 0 20px; }
article { font-size: 14px; padding: 18px 0; border-bottom: 1px solid var(--el-border-color-lighter); overflow-wrap: anywhere; }
strong { margin-right: 8px; }
.hint { font-size: 13px; color: var(--el-text-color-secondary); }
small { display: block; color: var(--el-text-color-secondary); margin: 4px 0; font-size: 13px; }
article button { color: var(--medai-primary); text-align: left; background: none; padding: 0; cursor: pointer; border: none; overflow-wrap: anywhere; }
.el-pagination { padding: 14px 0; flex-wrap: wrap; }
@media (max-width: 1050px) { .filters, article { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 580px) { .filters, article { grid-template-columns: minmax(0, 1fr); gap: 10px; } }
</style>
