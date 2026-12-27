<template>
  <section class="best">
    <h4>最佳模型 · {{ metrics[metric] }}</h4>
    <label>指标划分
      <select v-model="split"><option value="val">验证集</option><option value="train">训练集</option></select>
    </label>
    <label>优化方向
      <select v-model="direction"><option value="min">最小化</option><option value="max">最大化</option></select>
    </label>
    <label>模型来源 <input v-model.trim="source" maxlength="48" placeholder="如 weights"></label>
    <p>从本次运行的 MEDAI_EVENT_DIR 读取 {{ source || '来源' }}-步数.safetensors 和同名 .sha256 完成标记。每次保存会重新读取全部事件，成功后更新本次运行的最佳索引。旧副本仍占用配额。</p>
    <el-button :disabled="busy || !valid" @click="load(true)">校验并保存最佳模型</el-button>
    <el-button :disabled="busy" @click="load(false)">复核已存副本</el-button>
    <p v-if="busy" role="status">正在核对，请稍候…</p>
    <p v-if="failed" role="alert">无法确认保存状态，请核对权限并复核已存副本。</p>
    <template v-if="result">
      <p v-if="result.duplicates">发现重复事件，已按同一步的最新记录合并。</p>
      <p v-if="result.warning" role="alert">{{ result.warning }}</p>
      <p v-if="!best">尚无已保存的最佳副本。</p>
      <template v-else>
        <p>{{ result.verified ? '已校验副本' : '副本不可用，仅保留索引' }} · {{ best.source }} · {{ best.split }} / {{ metrics[best.metric] }} {{ best.direction }} = {{ best.value }} · 第 {{ best.step }} 步 · 轮次 {{ best.epoch ?? '未知' }}</p>
        <p>工作目录 /data/{{ best.path }}<br>SHA-256 {{ best.sha256 }}</p>
        <template v-if="result.verified">
          <el-button :disabled="busy" @click="download">下载最佳模型</el-button>
          <el-button :disabled="busy" type="primary" @click="saveToLibrary">保存到模型库</el-button>
        </template>
        <p v-else>文件已清理、发生变化或无权读取时，下载失效。请复核已存副本。</p>
      </template>
    </template>
  </section>
</template>

<script setup>
import { computed, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import service from '@/utils/request'
import { metrics } from './series.mjs'
import { downloadBlob } from './trainingDownload.mjs'

const props = defineProps({ run: { type: String, required: true }, metric: { type: String, required: true } })
const split = ref('val')
const direction = ref('min')
const source = ref('weights')
const valid = computed(() => /^[a-zA-Z0-9_-]{1,48}$/.test(source.value))
const result = ref(null)
const best = computed(() => result.value?.best)
const busy = ref(false)
const failed = ref(false)
const controller = new AbortController()
onUnmounted(() => controller.abort())

const router = useRouter()
function saveToLibrary() {
  const { run, directoryId, indexHash } = result.value
  router.push({
    name: 'transfers',
    query: {
      kind: 'model', visibility: 'private', source: 'workspace', sourceId: directoryId,
      run, digest: best.value.sha256, indexHash, name: best.value.source, version: 'step-' + best.value.step
    }
  })
}

async function download() {
  busy.value = true
  try {
    const blob = await service.get('/instance/training', {
      params: { artifact: props.run, sha256: best.value.sha256 },
      responseType: 'blob', timeout: 600000, signal: controller.signal, quiet: true
    })
    if (!(blob instanceof Blob) || blob.type !== 'application/octet-stream' ||
      (best.value.size != null && blob.size !== best.value.size)) throw new Error()
    if (!controller.signal.aborted) downloadBlob(blob, 'best-' + props.run + '.safetensors')
  } catch {
    result.value.verified = false
  } finally {
    busy.value = false
  }
}

async function load(save) {
  busy.value = true
  failed.value = false
  result.value = null
  try {
    const response = await service({
      url: '/instance/training',
      method: save ? 'post' : 'get',
      params: { best: props.run },
      timeout: 600000,
      data: save ? { metric: props.metric, direction: direction.value, split: split.value, source: source.value } : undefined
    })
    if (response?.code !== 0 || response.data.run !== props.run) throw new Error()
    result.value = response.data
  } catch {
    failed.value = true
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.best { overflow-wrap: anywhere; }
.best label, .best button { display: inline-block; margin: 0 8px 8px 0; }
.best input { max-width: 10em; }
</style>
