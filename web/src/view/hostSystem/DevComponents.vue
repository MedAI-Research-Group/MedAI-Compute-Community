<template>
  <el-button @click="open = true">开发环境组件</el-button>
  <el-dialog v-model="open" title="开发环境组件" width="min(680px, 94vw)" append-to-body
    @open="change('get')" @closed="stop">
    <section class="components">
      <header>
        <div>
          <strong>VS Code Server</strong>
          <p>Linux x64 · Stable</p>
        </div>
        <el-button :loading="busy" @click="change('get')">刷新</el-button>
      </header>
      <el-alert v-if="error" type="error" :closable="false" :title="error" />
      <el-alert v-if="state && !state.enabled" type="info" :closable="false" title="此节点尚未启用组件缓存" />
      <template v-if="state?.enabled">
        <div class="overview">
          <span>已缓存 <b>{{ ready.length }} / {{ state.limit }}</b></span>
          <span>安装包共 <b>{{ displayBytes(total) }}</b></span>
        </div>
        <p>首次连接自动匹配版本。安装后的程序、插件和配置占用个人工作目录额度。超过上限时优先清理最久未使用的安装包，闲置 60 天自动清理。</p>
        <form @submit.prevent="change('post', commit)">
          <el-input v-model.trim="commit" aria-label="VS Code 提交 ID" placeholder="粘贴 VS Code「帮助 → 关于」中的 40 位提交 ID" />
          <el-button type="primary" native-type="submit" :disabled="busy || !valid">预缓存</el-button>
        </form>
        <p v-if="!state.versions.length">暂无缓存，首次使用时将从微软官方下载。</p>
        <article v-for="item in state.versions" :key="item.commit">
          <header>
            <strong>{{ item.version || 'VS Code Server' }}</strong>
            <el-tag :type="tags[item.state]">{{ labels[item.state] }}</el-tag>
            <el-button v-if="item.state === 'failed'" link type="primary" :disabled="busy" @click="change('post', item.commit)">重试</el-button>
            <el-popconfirm title="只清理此安装包，保留个人工作目录中的程序和配置。" confirm-button-text="清理" cancel-button-text="取消"
              @confirm="change('delete', item.commit)">
              <template #reference>
                <el-button link type="danger" :disabled="busy || item.active > 0 || item.state === 'downloading'">清理缓存</el-button>
              </template>
            </el-popconfirm>
          </header>
          <code>{{ item.commit }}</code>
          <p>{{ displayBytes(item.bytes) }} · {{ item.users }} 人使用 · 最近活动 {{ localDateTime(item.lastUsed) }}</p>
          <p v-if="item.state === 'failed'">请检查提交 ID、服务器到微软官方下载站的网络及缓存目录空间。</p>
        </article>
      </template>
    </section>
  </el-dialog>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { displayBytes, localDateTime } from '@/utils/hostFormat'
import service from '@/utils/request'

const open = ref(false)
const busy = ref(false)
const state = ref()
const error = ref('')
const commit = ref('')
const valid = computed(() => /^[0-9a-f]{40}$/.test(commit.value))
const ready = computed(() => state.value?.versions.filter(item => item.state === 'ready') || [])
const total = computed(() => ready.value.reduce((sum, item) => sum + item.bytes, 0))
const labels = { ready: '已缓存', downloading: '下载中', failed: '失败' }
const tags = { ready: 'success', downloading: 'primary', failed: 'danger' }
let timer
function stop() {
  clearTimeout(timer)
}
onBeforeUnmount(() => {
  open.value = false
  stop()
})

async function change(method, id) {
  if (busy.value || !open.value || (method === 'post' && !/^[0-9a-f]{40}$/.test(id))) return
  stop()
  busy.value = true
  error.value = ''
  try {
    const result = await service({ method, url: '/hostSystem/devComponents', data: id ? { commit: id } : undefined })
    if (result.code !== 0) {
      error.value = result.msg || '无法更新组件缓存'
      return
    }
    state.value = result.data
    if (method === 'post' && id === commit.value) commit.value = ''
    if (open.value && state.value.versions.some(item => item.state === 'downloading')) {
      timer = setTimeout(() => change('get'), 4000)
    }
  } catch {
    error.value = '暂时无法连接组件服务'
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.components, article { display: grid; gap: 12px; min-width: 0; }
header, form, .overview { display: flex; align-items: center; gap: 10px; }
header strong { font-size: 15px; }
header > :last-child { margin-left: auto; }
.overview { padding: 12px; background: var(--medai-secondary); border-radius: 10px; justify-content: space-between; flex-wrap: wrap; }
article { border-top: 1px solid var(--medai-border); padding-top: 14px; gap: 6px; }
article header { flex-wrap: wrap; }
p { color: var(--medai-muted); margin: 0; font-size: 13px; line-height: 1.6; }
code { overflow-wrap: anywhere; user-select: all; font-size: 12px; }
</style>
