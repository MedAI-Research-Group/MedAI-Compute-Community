<template>
  <section class="preview" aria-label="文件预览" @keydown.capture="saveShortcut">
    <template v-if="entry">
      <header class="preview-header">
        <div class="name" :title="entry.name">
          <strong>{{ entry.name }}</strong>
          <small>{{ displayBytes(meta?.size ?? entry.size) }} · {{ localDateTime(meta?.modTime ?? entry.modTime) }}</small>
        </div>
        <div class="tools">
          <el-button v-if="meta?.writable && writable" type="primary" size="small" :disabled="!dirty" :loading="saving" @click="save">保存</el-button>
          <el-button size="small" :disabled="loading" @click="reload">重新加载</el-button>
          <a v-if="!reviewOnly" class="download" :href="client.rawURL(entry.path, true)">下载文件</a>
        </div>
      </header>

      <div v-if="loading" class="empty" role="status">正在读取文件…</div>
      <div v-else-if="error" class="empty" role="alert">{{ error }}</div>
      <template v-else-if="mediaKind">
        <div v-if="mediaKind === 'image'" class="media">
          <div class="tools image-tools">
            <el-button size="small" :disabled="zoom <= .25" @click="zoom = Math.max(.25, zoom / 1.25)">缩小</el-button>
            <el-button size="small" :disabled="zoom >= 4" @click="zoom = Math.min(4, zoom * 1.25)">放大</el-button>
            <el-button size="small" @click="zoom = 1; rotation = 0">适应窗口</el-button>
            <el-button size="small" @click="rotation = (rotation + 90) % 360">旋转</el-button>
            <span>{{ Math.round(zoom * 100) }}%</span>
          </div>
          <div class="image-stage">
            <img :src="objectURL" :alt="entry.name" :style="{ transform: 'scale(' + zoom + ') rotate(' + rotation + 'deg)' }" @error="viewerError">
          </div>
        </div>
        <video v-else-if="mediaKind === 'video'" :src="client.rawURL(entry.path)" controls preload="metadata" @error="viewerError"></video>
        <audio v-else-if="mediaKind === 'audio'" :src="client.rawURL(entry.path)" controls preload="metadata" @error="viewerError"></audio>
        <component v-else :is="office[mediaKind]" :key="objectURL" :src="objectURL" :options="officeOptions[mediaKind]"
          class="office" @error="viewerError" />
      </template>
      <dl v-else-if="meta?.binary" class="metadata">
        <dt>文件类型</dt><dd>{{ meta.mimeType || '二进制文件' }}</dd>
        <dt>文件大小</dt><dd>{{ number(meta.size) }} B</dd>
        <dt>修改时间</dt><dd>{{ localDateTime(meta.modTime) }}</dd>
        <dt>路径</dt><dd>{{ entry.path }}</dd>
      </dl>
      <template v-else-if="meta">
        <div v-if="meta.truncated || hasPreview || dirty || !meta.writable || !writable" class="preview-toolbar">
          <template v-if="meta.truncated">
            <el-radio-group :model-value="mode" size="small" @change="readText">
              <el-radio-button value="head">开头 128 KiB</el-radio-button>
              <el-radio-button value="tail">末尾 128 KiB</el-radio-button>
            </el-radio-group>
            <span>大文件预览</span>
          </template>
          <template v-else>
            <el-radio-group v-if="hasPreview" v-model="tab" size="small">
              <el-radio-button value="rendered">{{ meta.previewKind === 'markdown' ? '预览' : '表格' }}</el-radio-button>
              <el-radio-button value="source">源码</el-radio-button>
            </el-radio-group>
            <span v-if="dirty">有未保存的修改</span>
            <span v-else-if="!meta.writable || !writable">只读</span>
          </template>
        </div>
        <div v-if="hasPreview && tab === 'rendered' && meta.previewKind === 'markdown'" class="markdown" v-html="markdown"></div>
        <div v-else-if="hasPreview && tab === 'rendered'" class="table-preview">
          <p v-if="table.limited">表格预览最多显示 250 行、60 列。切换到源码可查看全部内容。</p>
          <table v-if="table.rows.length">
            <thead><tr><th v-for="i in table.columns" :key="i">{{ table.rows[0][i - 1] }}</th></tr></thead>
            <tbody>
              <tr v-for="(row, index) in table.rows.slice(1)" :key="index">
                <td v-for="i in table.columns" :key="i">{{ row[i - 1] }}</td>
              </tr>
            </tbody>
          </table>
          <p v-else>文件为空</p>
        </div>
        <VAceEditor v-else v-model:value="draft" :lang="editorLanguage" theme="textmate" :readonly="!meta.writable || !writable"
          :options="editorOptions" class="editor" aria-label="文件源码" @init="initEditor" />
        <p v-if="saveError" class="save-error" role="alert">{{ saveError }}</p>
      </template>
    </template>
    <div v-else class="empty">
      <el-icon><Document /></el-icon>
      <span>选择文件查看内容</span>
    </div>
  </section>
</template>

<script setup>
import { computed, defineAsyncComponent, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { VAceEditor } from 'vue3-ace-editor'
import 'ace-builds/src-noconflict/theme-textmate'
import 'ace-builds/src-noconflict/mode-python'
import 'ace-builds/src-noconflict/mode-sh'
import 'ace-builds/src-noconflict/mode-json'
import 'ace-builds/src-noconflict/mode-yaml'
import 'ace-builds/src-noconflict/mode-markdown'
import 'ace-builds/src-noconflict/mode-javascript'
import 'ace-builds/src-noconflict/mode-typescript'
import 'ace-builds/src-noconflict/mode-html'
import 'ace-builds/src-noconflict/mode-css'
import 'ace-builds/src-noconflict/mode-ini'
import 'ace-builds/src-noconflict/mode-xml'
import 'ace-builds/src-noconflict/mode-r'
import '@vue-office/docx/lib/index.css'
import '@vue-office/excel/lib/index.css'
import { displayBytes, localDateTime, number } from '@/utils/hostFormat'
import { parseTable, renderMarkdown } from './fileFormats'

const props = defineProps({ entry: Object, client: { type: Object, required: true }, writable: Boolean, reviewOnly: Boolean })
const emit = defineEmits(['saved'])
const office = {
  pdf: defineAsyncComponent(() => import('@vue-office/pdf')),
  docx: defineAsyncComponent(() => import('@vue-office/docx')),
  xlsx: defineAsyncComponent(() => import('@vue-office/excel'))
}
const officeOptions = {
  docx: { renderAltChunks: false },
  pdf: { isEvalSupported: false },
  xlsx: { showContextmenu: false }
}
const viewerKinds = new Set(['image', 'audio', 'video', 'pdf', 'docx', 'xlsx'])
const languages = {
  py: 'python', sh: 'sh', bash: 'sh', json: 'json', yaml: 'yaml', yml: 'yaml', md: 'markdown',
  markdown: 'markdown', js: 'javascript', mjs: 'javascript', ts: 'typescript', html: 'html',
  css: 'css', ini: 'ini', cfg: 'ini', toml: 'ini', xml: 'xml', r: 'r'
}
const editorOptions = { showLineNumbers: true, showPrintMargin: false, useWorker: false, tabSize: 2, wrap: true, fontSize: 14 }

const meta = shallowRef()
const original = ref('')
const draft = ref('')
const tab = ref('source')
const mode = ref('head')
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const saveError = ref('')
const objectURL = ref('')
const zoom = ref(1)
const rotation = ref(0)
let active

const mediaKind = computed(() => viewerKinds.has(props.entry?.previewKind) ? props.entry.previewKind : '')
const extension = computed(() => props.entry?.name.split('.').pop().toLowerCase())
const editorLanguage = computed(() => languages[extension.value] || 'text')
const hasPreview = computed(() => !meta.value?.truncated && ['table', 'markdown'].includes(meta.value?.previewKind))
const dirty = computed(() => draft.value !== original.value)
const markdown = computed(() => tab.value === 'rendered' && meta.value?.previewKind === 'markdown' ? renderMarkdown(draft.value) : '')
const table = computed(() => tab.value === 'rendered' && meta.value?.previewKind === 'table' ? parseTable(draft.value, extension.value === 'tsv' ? '\t' : ',') : null)

function revoke() {
  if (objectURL.value) URL.revokeObjectURL(objectURL.value)
  objectURL.value = ''
}

function beginLoad() {
  active?.abort()
  active = new AbortController()
  loading.value = true
  error.value = ''
  saveError.value = ''
  return active.signal
}

async function readText(preview = 'head') {
  const signal = beginLoad()
  mode.value = preview
  try {
    const result = await props.client.content(props.entry.path, preview, signal)
    if (signal.aborted) return
    if (result.code !== 0) {
      error.value = result.msg
      return
    }
    meta.value = result.data
    original.value = result.data.content
    draft.value = result.data.content
    tab.value = hasPreview.value ? 'rendered' : 'source'
  } catch {
    if (!signal.aborted) error.value = '无法读取文件'
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

async function load() {
  active?.abort()
  revoke()
  meta.value = undefined
  original.value = ''
  draft.value = ''
  error.value = ''
  saveError.value = ''
  loading.value = false
  zoom.value = 1
  rotation.value = 0
  if (!props.entry) return
  const viewer = mediaKind.value
  if (!viewer) return readText()
  if (viewer === 'audio' || viewer === 'video') return

  const signal = beginLoad()
  try {
    const res = await fetch(props.client.rawURL(props.entry.path), { credentials: 'same-origin', signal })
    if (!res.ok || !res.headers.get('Content-Security-Policy')?.includes('sandbox')) {
      const detail = await res.json().catch(() => ({}))
      throw new Error(detail.msg || '无法读取文件')
    }
    const blob = await res.blob()
    if (!signal.aborted) objectURL.value = URL.createObjectURL(blob)
  } catch (err) {
    if (!signal.aborted) error.value = err.message || '无法读取文件'
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

function viewerError() {
  error.value = props.reviewOnly ? '无法预览此文件' : '无法预览此文件，可下载后查看'
}

async function save() {
  if (!props.writable || !meta.value?.writable || !dirty.value || saving.value) return
  saving.value = true
  saveError.value = ''
  const text = draft.value
  try {
    const result = await props.client.save(props.entry.path, text, meta.value.modTime)
    if (result.code !== 0) {
      saveError.value = result.msg || '保存失败'
      return
    }
    meta.value = { ...meta.value, ...result.data }
    original.value = text
    ElMessage.success('已保存')
    emit('saved', result.data)
  } finally {
    saving.value = false
  }
}

function initEditor(editor) {
  editor.commands.addCommand({
    name: 'saveWorkspaceFile',
    bindKey: { win: 'Ctrl-S', mac: 'Command-S' },
    exec: save,
    readOnly: true
  })
}

function saveShortcut(event) {
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
    event.preventDefault()
    event.stopPropagation()
    save()
  }
}

async function confirmDiscard() {
  if (saving.value) return false
  if (!dirty.value) return true
  try {
    await ElMessageBox.confirm('当前文件有未保存的修改，确定放弃？', '放弃修改', { type: 'warning' })
    return true
  } catch {
    return false
  }
}

async function reload() {
  if (await confirmDiscard()) await load()
}

watch(() => props.entry?.path, load, { immediate: true })
onBeforeUnmount(() => {
  active?.abort()
  revoke()
})
defineExpose({ confirmDiscard })
</script>

<style scoped>
.preview { display: flex; flex-direction: column; min-height: 0; min-width: 0; background: var(--medai-surface); }
.preview-header { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 10px; padding: 12px 15px; border-bottom: 1px solid var(--medai-border); }
.name { display: grid; min-width: 0; gap: 4px; }
.name strong { overflow-wrap: anywhere; }
.name small, .preview-toolbar > span { color: var(--medai-muted); font-size: 12px; }
.tools, .preview-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.tools :deep(.el-button + .el-button) { margin-left: 0; }
.preview-toolbar { padding: 8px 12px; border-bottom: 1px solid var(--medai-border); }
.download { font-size: 12px; color: var(--medai-primary); }
.empty { display: grid; flex: 1; place-content: center; justify-items: center; gap: 8px; padding: 24px; color: var(--medai-muted); text-align: center; }
.empty > .el-icon { font-size: 30px; }
.empty[role="alert"], .save-error { color: var(--medai-danger); }
.save-error { padding: 8px 12px; margin: 0; }
.editor, .office, .markdown, .table-preview { flex: 1; min-height: 170px; overflow: auto; }
.editor { width: 100%; }
.markdown, .table-preview { padding: 14px 18px; overflow-wrap: anywhere; line-height: 1.65; }
.markdown :deep(a) { color: var(--medai-primary); text-decoration: underline; }
.markdown :deep(pre) { padding: 12px; background: var(--medai-secondary); overflow: auto; border-radius: 6px; }
.table-preview table, .markdown :deep(table) { width: max-content; min-width: 100%; border-collapse: collapse; }
.table-preview th, .table-preview td, .markdown :deep(:is(th, td)) { border: 1px solid var(--medai-border); padding: 4px 9px; white-space: pre-wrap; }
.table-preview th { background: var(--el-fill-color-lighter); text-align: left; }
.media { display: flex; flex: 1; flex-direction: column; min-height: 0; }
.image-tools { padding: 8px 12px; color: var(--medai-muted); }
.image-stage { display: grid; flex: 1; place-items: center; min-height: 0; overflow: auto; background: var(--medai-secondary); }
.image-stage img { max-width: 100%; max-height: 100%; object-fit: contain; }
.preview video, .preview audio { width: calc(100% - 24px); margin: 12px; }
.preview video { max-height: calc(100% - 92px); }
.metadata { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 8px 20px; margin: 20px; }
.metadata dt { color: var(--medai-muted); }
.metadata dd { margin: 0; overflow-wrap: anywhere; }
</style>
