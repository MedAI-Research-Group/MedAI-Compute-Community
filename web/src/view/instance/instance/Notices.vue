<template>
  <button class="notice-trigger" type="button" aria-label="通知中心" title="通知中心" @click="open = true; load()">
    <el-icon><Bell /></el-icon>
  </button>
  <el-drawer v-model="open" title="通知中心" size="min(610px, 100%)" append-to-body @closed="stopBinding">
    <div v-loading="busy" class="inbox">
      <el-button @click="load()">刷新</el-button>
      <el-tabs v-if="data" v-model="tab">
        <el-tab-pane label="站内消息" name="inbox">
          <el-empty v-if="!data.rows.length" description="暂无通知" />
          <article v-for="item in data.rows" :key="item.id">
            <strong>{{ item.kind === 'maintenance' ? '服务器维护提醒' : kinds[item.kind] }}</strong>
            <small>{{ date(item.createdAt) }}</small>
            <p>{{ item.message }}</p>
            <span>{{ delivery(item) }}</span>
            <el-button v-if="item.kind === 'training' && item.trainingId" link type="primary"
              @click="open = false; router.push({ name: 'instance', query: { training: String(item.trainingId) } })">查看训练结果</el-button>
            <el-button v-else link type="primary" @click="open = false; router.push(notificationLink(item))">
              {{ links[item.kind] || '查看开发环境' }}
            </el-button>
          </article>
          <el-button v-if="more" @click="load(data.rows.at(-1).id)">更早消息</el-button>
        </el-tab-pane>
        <el-tab-pane label="飞书订阅" name="settings">
          <p>站内保留所有通知。飞书发送事件类别、时间和登录入口，训练通知还包含训练编号与结果，不含命令、项目路径或日志。</p>
          <p v-if="!data.enabled">管理员尚未启用飞书渠道。</p>
          <template v-if="data.bound">
            <el-button type="danger" plain @click="change({ action: 'unbind' })">解绑飞书并取消订阅</el-button>
            <el-checkbox-group v-if="data.enabled" v-model="selected" aria-label="飞书提醒类别">
              <el-checkbox v-for="(label, key) in kinds" :key="key" :value="key">{{ label }}</el-checkbox>
            </el-checkbox-group>
            <el-button v-if="data.enabled" type="primary" @click="change({ action: 'subscribe', kinds: selected })">保存订阅</el-button>
          </template>
          <el-button v-else-if="data.enabled" type="primary" :loading="waiting" @click="bind">授权绑定本人飞书</el-button>
        </el-tab-pane>
        <el-tab-pane v-if="data.admin" label="渠道与投递" name="admin">
          <p v-if="!data.ready">请在服务端配置 MEDAI_FEISHU_APP_ID、MEDAI_FEISHU_APP_SECRET 和 MEDAI_COMPUTE_URL，将平台 HTTPS 根地址（含末尾 /）登记为飞书 OAuth 回调地址。</p>
          <el-switch :model-value="data.enabled" :disabled="!data.ready" active-text="启用飞书机器人" @change="enabled => change({ action: 'channel', enabled })" />
          <p>最近 100 条投递记录。失败后最多重试两次。</p>
          <article v-for="item in data.audit" :key="item.id">
            <strong>#{{ item.id }} · {{ kinds[item.kind] }}</strong>
            <small>{{ date(item.createdAt) }}</small>
            <p>{{ delivery(item) }}</p>
          </article>
        </el-tab-pane>
      </el-tabs>
    </div>
  </el-drawer>
</template>

<script setup>
import { onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Bell } from '@element-plus/icons-vue'
import { notificationLink } from '@/view/workbench/tasks'
import { ElMessage } from 'element-plus'
import service from '@/utils/request'

const router = useRouter()
const url = '/instance/notices'
const links = { queue: '查看排队与预约', reservation: '查看排队与预约', approval: '查看我的申请', expiry: '查看多卡额度' }
const kinds = { idle: '闲置提醒', timer: '定时关机', training: '训练完成与异常', queue: '排队与到号', expiry: '到期提醒', approval: '审批进度', reservation: '预约更新' }
const status = { local: '仅站内', pending: '飞书待发送', sending: '发送中', sent: '飞书已发送', retry: '等待重试', failed: '投递失败', cancelled: '已取消投递' }
const date = value => new Date(value).toLocaleString()
const delivery = item => [
  status[item.status],
  item.reason,
  item.attempts ? '已尝试 ' + item.attempts + ' 次' : '',
  item.status === 'retry' ? '下次 ' + date(item.nextAt) : ''
].filter(Boolean).join(' · ')
const tab = ref('inbox')
const data = ref(null)
const open = ref(false)
const busy = ref(false)
const more = ref(false)
const selected = ref([])
const waiting = ref(false)

async function load(before) {
  busy.value = true
  try {
    const result = await service.get(url, { params: { before } })
    if (result.code !== 0) return
    more.value = result.data.rows.length === 50
    if (before) data.value.rows.push(...result.data.rows)
    else {
      data.value = result.data
      selected.value = [...data.value.kinds]
    }
  } finally {
    busy.value = false
  }
}

async function change(input) {
  busy.value = true
  try {
    const result = await service.post(url, input)
    if (result.code === 0) {
      ElMessage.success(input.action === 'bind' ? '绑定成功，请选择订阅类别' : '设置已保存')
      await load()
    }
  } finally {
    busy.value = false
  }
}

let popup, timer
function stopBinding() {
  clearInterval(timer)
  popup?.close()
  waiting.value = false
}
onUnmounted(stopBinding)

async function bind() {
  popup = window.open('about:blank', '_blank', 'popup,width=620,height=760')
  if (!popup) return ElMessage.warning('请允许弹窗以完成飞书授权')
  popup.opener = null
  waiting.value = true
  const result = await service.post(url, { action: 'start' })
  if (result.code !== 0 || popup.closed) return stopBinding()
  const target = new URL(result.data.authorize)
  if (new URL(target.searchParams.get('redirect_uri')).origin !== location.origin) {
    stopBinding()
    return ElMessage.warning('请从管理员配置的平台地址发起授权')
  }
  popup.location.replace(target.href)
  const deadline = Date.now() + 300000
  timer = setInterval(() => {
    if (popup.closed || Date.now() > deadline) return stopBinding()
    let callback
    try {
      callback = new URL(popup.location.href)
    } catch {
      // The Feishu consent page is cross-origin until it redirects back.
      return
    }
    if (callback.origin !== location.origin) return
    const state = callback.searchParams.get('state')
    const code = callback.searchParams.get('code')
    stopBinding()
    if (!code || !state || state !== target.searchParams.get('state')) return ElMessage.warning('飞书授权未完成')
    change({ action: 'bind', state, code })
  }, 400)
}
</script>

<style scoped>
.notice-trigger { display: grid; place-items: center; width: 32px; height: 32px; font-size: 18px; cursor: pointer;
  border: 0; background: transparent; color: var(--medai-text); border-radius: 8px; }
.notice-trigger:hover { background: var(--medai-secondary); }
.inbox { overflow-wrap: anywhere; }
article { border-bottom: 1px solid var(--el-border-color-lighter); padding: 14px 0; }
article small, article span { color: var(--el-text-color-secondary); margin-right: 12px; }
article small { display: block; margin-top: 6px; }
article p { white-space: pre-wrap; margin: 8px 0; }
.el-checkbox-group { margin: 16px 0; }
</style>
