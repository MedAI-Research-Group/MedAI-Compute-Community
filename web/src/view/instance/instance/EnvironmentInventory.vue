<template>
  <section class="inventory" aria-label="环境管理">
    <header class="line">
      <div class="line">
        <el-button link @click="$emit('back')">‹ 返回开发环境</el-button>
        <h1 class="medai-page-title">环境管理</h1>
      </div>
      <div class="line">
        <small v-if="view === 'list' && kind === 'tools'">宿主机 · 共享安装包</small>
        <small v-else-if="image && (view === 'compare' || (view === 'list' && isImage))">{{ image.name }} · {{ group.length }} 个可见实例引用</small>
        <small v-else-if="instance">{{ instance.name }} · {{ instance.running ? '运行中' : '已停止' }}</small>
        <el-button :loading="loading" @click="reload">刷新</el-button>
      </div>
    </header>
    <el-tabs v-model="view" class="inventory-tabs">
      <el-tab-pane v-for="tab in tabs" :key="tab.name" :name="tab.name">
        <template #label><InventoryIcon :name="tab.icon" />{{ tab.label }}</template>
      </el-tab-pane>
    </el-tabs>
    <div v-if="view === 'list'" class="medai-segments" role="group" aria-label="清单分类">
      <button :aria-pressed="kind === 'image'" @click="selectLibrary"><InventoryIcon name="layers" />公共环境库 {{ published.length }}</button>
      <button :aria-pressed="kind === 'instance'" @click="kind = 'instance'"><InventoryIcon name="box" />实例环境 {{ instances.length }}</button>
      <button v-if="user.isAdmin" :aria-pressed="kind === 'tools'" @click="kind = 'tools'"><InventoryIcon name="server" />工具缓存 {{ cache?.enabled ? ready.length : '' }}</button>
    </div>
    <section v-if="view === 'list' && kind === 'tools' && user.isAdmin" class="panel">
      <div class="identity">
        <span class="logo"><InventoryIcon name="server" /></span>
        <div><h2>VS Code Server</h2><small>Linux x64 · Stable</small></div>
      </div>
      <p v-if="cacheError" role="alert">{{ cacheError }}</p>
      <p v-else-if="!cache">正在读取组件缓存…</p>
      <p v-else-if="!cache.enabled">此节点尚未启用组件缓存。</p>
      <template v-else>
        <div class="line summary"><b>已缓存 {{ ready.length }} / {{ cache.limit }} 个版本</b><b>安装包共 {{ displayBytes(ready.reduce((sum, item) => sum + item.bytes, 0)) }}</b></div>
        <div class="slots" aria-hidden="true"><span v-for="n in cache.limit" :key="n" :class="{filled:n <= ready.length}" /></div>
        <div class="scroll"><table>
          <thead><tr><th>版本</th><th>状态</th><th>安装包</th><th>安装账号</th><th>最近活动</th></tr></thead>
          <tbody><tr v-for="item in cache.versions" :key="item.commit">
            <td>{{ item.version || '—' }}<small :title="item.commit">{{ item.commit.slice(0, 8) }}</small></td>
            <td><span class="tag" :class="item.state">{{ { ready:'已缓存', downloading:'下载中', failed:'失败' }[item.state] || '未知' }}</span></td>
            <td>{{ displayBytes(item.bytes) }}</td><td>{{ item.users }} 人</td><td>{{ localDateTime(item.lastUsed) }}</td>
          </tr></tbody>
        </table></div>
        <p>每个版本按成功安装过的账号去重。宿主机共享安装包，安装后的程序、插件和配置占用个人工作目录额度。</p>
        <p>缓存闲置 60 天自动清理。预缓存和清理操作仍在「宿主机监控 → 开发环境组件」。</p>
      </template>
    </section>
    <p v-else-if="loading" role="status">正在核对镜像和实例…</p>
    <el-alert v-else-if="error" :title="error" type="error" :closable="false" />
    <template v-else>
      <p v-if="unavailable">{{ unavailable }} 项无法在本机核对，已从列表中略过。</p>
      <div :class="{layout:hasList}">
        <template v-if="hasList">
          <aside>
            <small>{{ isImage ? '全组共享镜像' : '选择实例' }}</small>
            <button v-for="x in choices" :key="x.id || x.digest" :aria-pressed="isImage ? image === x : instance === x" @click="choose(x)">
              <InventoryIcon v-if="isImage" name="layers" />
              <i v-else class="dot" :class="{running:x.running}" aria-hidden="true" />
              <span><b>{{ x.name }}</b><small>{{ isImage ? references(x).length + ' 个可见实例引用' : x.running ? '运行中' : '已停止' }}</small></span>
            </button>
          </aside>
          <select class="mobile" aria-label="选择环境" :value="choices.indexOf(isImage ? image : instance)" @change="choose(choices[$event.target.value])">
            <option v-for="(x,n) in choices" :key="x.id || x.digest" :value="n">{{ x.name }}</option>
          </select>
        </template>
        <div :class="{panel:hasList}">
          <template v-if="hasList">
            <div class="line">
              <div class="identity">
                <span class="logo"><InventoryIcon :name="isImage ? 'layers' : 'box'" /></span>
                <div><h2>{{ isImage ? image.name : instance.name }}</h2>
                  <small v-if="!isImage">{{ image.name }}</small>
                  <small :title="image.digest">{{ image.digest.slice(0,19) }}</small>
                </div>
              </div>
              <div class="size"><b>{{ displayBytes(isImage ? image.bytes : report?.writable) }}</b><small>{{ isImage ? '镜像大小' : '容器可写层' }}</small></div>
            </div>
            <div class="versions"><div v-for="(v,label) in versions" :key="label"><small>{{ label }}</small><b>{{ v || '—' }}</b></div></div>
            <div class="chips" v-if="isImage">
              <small>引用实例</small>
              <button v-for="x in group" :key="x.id" :title="x.running ? '运行中' : '已停止'" @click="openInstance(x)">
                <i class="dot" :class="{running:x.running}" aria-hidden="true" />{{ x.name }}
              </button>
              <small v-if="!group.length">暂无可见实例</small>
            </div>
            <div class="chips" v-else>
              <button v-if="image.published" @click="selectLibrary">查看基础镜像</button>
              <small>工作目录中的 Python 包 {{ displayBytes(report?.personal) }}</small>
              <small v-if="report">采样于 {{ localDateTime(report.checkedAt) }}</small>
            </div>
          </template>
          <el-empty v-else-if="view === 'list'" :description="isImage ? '暂无上架的公共镜像' : '暂无可查看的本机实例'" />
          <div class="line controls" v-if="view === 'compare' && images.length">
            <h2>按基础镜像对照</h2>
            <select aria-label="选择基准镜像" :value="image?.digest" @change="selectBase($event.target.value)">
              <option v-for="item in images" :key="item.digest" :value="item.digest">{{ item.name }}</option>
            </select>
          </div>
          <div class="line controls" v-if="view === 'storage' && instance">
            <h2>实例空间明细</h2>
            <select aria-label="选择实例" :value="instance.id" @change="selectInstance(instances.find(x => x.id === Number($event.target.value)))">
              <option v-for="x in instances" :key="x.id" :value="x.id">{{ x.name }}</option>
            </select>
          </div>
          <p v-if="pending.length" role="status">正在读取环境，剩余 {{ pending.length }} 个实例。可继续切换查看。</p>
          <div v-for="x in failed" :key="x.id" class="chips" role="alert">{{ x.name }} · {{ failures[x.id] }} <el-button link type="primary" @click="retry(x)">重试</el-button></div>
          <p v-if="targets.some(x => reports[x.id]?.partial)">部分安装目录不可读或超过扫描范围，清单可能不完整。</p>
          <p v-if="image && !image.indexed && (view !== 'list' || choices.length)">该镜像尚无完整包索引，仅展示已知信息。缺失项无法判断是否安装。</p>
          <section v-if="hasList || (image && view === 'compare')" :class="{panel:view === 'compare'}">
            <div v-if="view === 'compare'" class="chips">
              <span v-for="(label,key) in origins" :class="key" class="tag" :key="key">{{ label }}</span>
            </div>
            <div class="line controls">
              <el-input v-model="query" clearable placeholder="搜索包名或版本" aria-label="搜索包名或版本">
                <template #prefix><InventoryIcon name="search" /></template>
              </el-input>
              <select v-if="view === 'compare' || !isImage" v-model="filter" aria-label="筛选软件包">
                <option v-for="(text,key) in filters" :key="key" :value="key">{{ text }}</option>
              </select>
              <small>{{ rows.length }} 条</small>
            </div>
            <div class="scroll" tabindex="0">
              <table v-if="view === 'list'">
                <thead><tr><th>包名</th><th>版本</th><th>来源</th><th v-if="!isImage">与镜像对照</th></tr></thead>
                <tbody><tr v-for="(p,n) in rows" :key="n">
                  <td>{{ p.name }}</td><td>{{ p.version }}</td>
                  <td><span class="tag" :class="p.source">{{ origins[p.source] }}</span><small v-if="p.location">{{ p.location }}</small></td>
                  <td v-if="!isImage">{{ p.status === 'different' ? '镜像 ' + p.baseline : { extra:'新增', same:'同版本', unknown:'未核实' }[p.status] || '—' }}</td>
                </tr></tbody>
              </table>
              <table v-else class="matrix">
                <thead><tr><th>包名</th><th>基础镜像</th><th v-for="x in group" :key="x.id" :class="{ current:x === instance }"><button @click="openInstance(x)">{{ x.name }}</button></th></tr></thead>
                <tbody><tr v-for="row in rows" :key="row.name">
                  <td>{{ row.name }}</td><td>{{ row.base.map(p => p.version).join(' / ') || '—' }}</td>
                  <td v-for="x in group" :key="x.id" :class="{current:x === instance}">
                    <small v-if="!reports[x.id]">{{ failures[x.id] ? '未核实' : '读取中' }}</small>
                    <template v-else-if="row.cells.has(x.id)">
                      <span v-for="(p,n) in row.cells.get(x.id)" :key="n" :class="p.source" class="tag" :title="p.location || origins[p.source]">{{ p.version }}</span>
                    </template>
                    <template v-else>—</template>
                  </td>
                </tr></tbody>
              </table>
              <p v-if="!rows.length && !pending.length">暂无符合条件的包记录。<el-button v-if="query || filter" link type="primary" @click="resetFilter">清空筛选</el-button></p>
            </div>
            <p v-if="view === 'compare'">点击实例名查看清单。重复版本只统计镜像和单独安装记录，多个实例继承同一镜像只计一次。</p>
            <p v-else>顶部为基础镜像版本。清单按 Python 安装元数据识别，当前解释器实际加载的版本可能不同。</p>
          </section>
        </div>
      </div>
      <template v-if="view === 'storage'">
        <el-empty v-if="!instance" description="暂无可查看的实例" />
        <div v-else class="space">
          <section class="panel">
            <div class="line"><h2>{{ instance.name }} 使用的环境</h2><el-button link type="primary" @click="openInstance(instance)">查看包清单 ›</el-button></div>
            <div class="bar" v-if="parts.every(p => Number.isFinite(p.size))"><span v-for="p in parts" :key="p.source" :class="p.source" :style="{flex:p.size}"></span></div>
            <div class="chips"><span v-for="p in parts" :key="p.source" class="tag" :class="p.source">{{ p.name }} {{ displayBytes(p.size) }}</span></div>
            <p>镜像由 {{ group.length }} 个可见实例引用。图中为逻辑大小，容器可写层包含其他文件。个人环境仅统计常见路径的 site-packages。</p>
            <h3>与镜像同名同版本 · {{ report ? matches.length : '—' }} 项</h3>
            <div class="scroll matches"><div class="line" v-for="(p,n) in matches" :key="n"><b>{{ p.name }} {{ p.version }}</b><small>{{ p.location || origins[p.source] }}</small></div></div>
            <p>同版本可能通过链接共享，无法据此推算可释放空间。</p>
          </section>
          <section class="panel">
            <h2>各实例的独立占用</h2>
            <div class="scroll"><table>
              <thead><tr><th>实例</th><th>容器可写层</th><th>个人环境</th><th>合计</th></tr></thead>
              <tbody><tr v-for="x in ranked" :key="x.id" :class="{ current:x === instance }">
                <td><button @click="openInstance(x)">{{ x.name }}</button></td>
                <td>{{ displayBytes(reports[x.id]?.writable) }}</td><td>{{ displayBytes(reports[x.id]?.personal) }}</td><td>{{ displayBytes(ownSize(reports[x.id])) }}</td>
              </tr></tbody>
            </table></div>
            <p>合计不含共享镜像和工具缓存。未核实的大小显示为「—」。</p>
          </section>
        </div>
      </template>
    </template>
  </section>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useUserStore } from '@/pinia'
import service from '@/utils/request'
import { displayBytes, localDateTime } from '@/utils/hostFormat'
import { compareRows, origins, ownSize, packageRows } from './environmentInventory.js'
import InventoryIcon from './InventoryIcon.vue'

defineEmits(['back'])
const user = useUserStore()
const url = '/instance/environmentInventory'
const tabs = [
  { name:'list', icon:'list', label:'环境清单' },
  { name:'compare', icon:'compare', label:'版本对照' },
  { name:'storage', icon:'drive', label:'存储空间' }
]
const view = ref('list')
const kind = ref('image')
const query = ref('')
const filter = ref('')
const images = ref([])
const instances = ref([])
const unavailable = ref(0)
const digest = ref('')
const instanceID = ref()
const reports = ref({})
const failures = ref({})
const error = ref('')
const loading = ref(false)
const cache = ref()
const cacheError = ref('')
const ready = computed(() => cache.value?.versions?.filter(x => x.state === 'ready') || [])
const image = computed(() => images.value.find(x => x.digest === digest.value))
const instance = computed(() => instances.value.find(x => x.id === instanceID.value))
const published = computed(() => images.value.filter(x => x.published))
const isImage = computed(() => kind.value === 'image')
const choices = computed(() => isImage.value ? published.value : instances.value)
const hasList = computed(() => view.value === 'list' && choices.value.length > 0 && !!image.value)
const report = computed(() => reports.value[instanceID.value])
const references = item => instances.value.filter(x => x.digest === item.digest)
const group = computed(() => image.value ? references(image.value).sort((a,b) => Number(b === instance.value) - Number(a === instance.value)) : [])
const ranked = computed(() => [...instances.value].sort((a,b) => (ownSize(reports.value[b.id]) ?? -1) - (ownSize(reports.value[a.id]) ?? -1)))
const versions = computed(() => {
  const version = name => image.value.packages.find(p => p.name === name)?.version
  return { Python:image.value.python, PyTorch:version('torch'), 'CUDA 运行库':image.value.cuda || version('nvidia-cuda-runtime-cu12'), MONAI:version('monai') }
})
const parts = computed(() => [
  {name:'镜像',source:'image',size:image.value?.bytes},
  {name:'可写层',source:'layer',size:report.value?.writable},
  {name:'个人环境',source:'workspace',size:report.value?.personal}
])
const matches = computed(() => packageRows(image.value, report.value).filter(x => x.status === 'same'))
const filters = computed(() => view.value === 'compare'
  ? {'':'全部包',personal:'仅看个人安装',repeat:'仅看同名同版本',different:'仅看版本差异'}
  : {'':'全部来源',...origins,same:'与镜像同版本',different:'与镜像版本不同'})
const rows = computed(() => {
  const q = query.value.trim().toLowerCase()
  const f = filter.value
  if (!image.value) return []
  if (view.value === 'compare') {
    return compareRows(image.value, group.value, reports.value).filter(x =>
      (!f || x[f]) && [x.name,...x.versions].some(s => s.toLowerCase().includes(q)))
  }
  if (!isImage.value && !report.value) return []
  return packageRows(image.value, isImage.value ? null : report.value).filter(x =>
    (!f || x.source === f || x.status === f) && (x.name + ' ' + x.version).toLowerCase().includes(q))
})
function selectBase(id) {
  digest.value = id
  if (instance.value?.digest !== id) instanceID.value = instances.value.find(x => x.digest === id)?.id
}
function selectLibrary() {
  if (!image.value?.published) selectBase(published.value[0]?.digest)
  kind.value = 'image'
}
function selectInstance(item) {
  if (!item) return
  instanceID.value = item.id
  digest.value = item.digest
  kind.value = 'instance'
}
function openInstance(x) {
  selectInstance(x)
  view.value = 'list'
}
function choose(x) {
  if (isImage.value) selectBase(x.digest)
  else selectInstance(x)
}
function resetFilter() {
  query.value = ''
  filter.value = ''
}
watch([view,kind,digest,instanceID], resetFilter)
watch(kind, value => {
  if (value === 'instance' && !instance.value) selectInstance(instances.value[0])
})
watch(view, value => {
  if (value === 'storage' && !instance.value) selectInstance(instances.value[0])
  if (value === 'compare' && !image.value) selectBase(images.value[0]?.digest)
  if (value === 'list' && isImage.value && !image.value?.published) selectLibrary()
})
const targets = computed(() => {
  if (loading.value || error.value) return []
  if (view.value === 'storage') return instances.value
  if (view.value === 'compare') return group.value
  return kind.value === 'instance' && instance.value ? [instance.value] : []
})
const pending = computed(() => targets.value.filter(x => !reports.value[x.id] && !failures.value[x.id]))
const failed = computed(() => targets.value.filter(x => failures.value[x.id]))
// One on-demand inspection at a time. Re-evaluate the visible set between reads.
let controller
let inspecting = false
async function inspectNext() {
  const x = pending.value[0]
  if (!x || inspecting) return
  const signal = controller.signal
  inspecting = true
  try {
    const r = await service.get(url, {params:{ID:x.id}, signal, quiet:true, timeout:75000})
    if (signal.aborted) return
    if (!r.code && r.data.digest === x.digest) reports.value[x.id] = r.data
    else failures.value[x.id] = r.msg || '镜像已变化，请刷新'
  } catch {
    if (!signal.aborted) failures.value[x.id] = '读取中断'
  } finally {
    if (!signal.aborted) {
      inspecting = false
      inspectNext()
    }
  }
}
watch(targets, inspectNext)
function retry(x) {
  delete failures.value[x.id]
  inspectNext()
}
async function readCache(signal) {
  try {
    const result = await service.get('/hostSystem/devComponents', {quiet:true,signal})
    if (signal.aborted) return
    if (!result.code) cache.value = result.data
    else cacheError.value = result.msg || '缓存状态不可用'
  } catch {
    if (!signal.aborted) cacheError.value = '读取缓存失败'
  }
}
async function reload() {
  controller?.abort()
  controller = new AbortController()
  const signal = controller.signal
  loading.value = true
  inspecting = false
  error.value = cacheError.value = ''
  reports.value = {}
  failures.value = {}
  cache.value = null
  if (user.isAdmin) readCache(signal)
  try {
    const result = await service.get(url, {signal,quiet:true})
    if (signal.aborted) return
    if (result.code) {
      error.value = result.msg || '读取环境失败'
      return
    }
    images.value = result.data.images
    instances.value = result.data.instances
    unavailable.value = result.data.unavailable
    if (view.value === 'storage' || kind.value === 'instance') selectInstance(instance.value || instances.value[0])
    if (view.value === 'list' && isImage.value) selectLibrary()
    else if (!image.value) selectBase(images.value[0]?.digest)
    if (!instance.value && image.value) selectBase(image.value.digest)
  } catch {
    if (!signal.aborted) error.value = '环境清单读取失败，请刷新'
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
onBeforeUnmount(() => controller?.abort())
reload()
</script>

<style scoped>
.inventory {
  --el-color-primary:var(--medai-primary);
  --el-color-primary-light-9:var(--medai-soft);
  --el-color-primary-light-7:color-mix(in srgb, var(--medai-primary) 28%, var(--medai-surface));
  --soft:color-mix(in srgb, var(--medai-primary) 4%, var(--medai-secondary));
  --teal:color-mix(in srgb, var(--medai-success) 78%, var(--medai-primary));
  --violet:color-mix(in srgb, #9854eb 75%, var(--medai-text));
  max-width:1080px; margin:auto; color:var(--medai-text); font-size:14px; overflow-wrap:anywhere;
  font-variant-numeric:tabular-nums;
}
.inventory-tabs :deep(.el-tabs__item) { gap:6px; font-size:15px; font-weight:600; height:48px; color:var(--medai-muted); }
.inventory-tabs :deep(.el-tabs__item:is(.is-active,:hover)) { color:var(--medai-primary); }
.inventory-tabs :deep(.el-tabs__active-bar) { background:var(--medai-primary); }
.inventory svg { flex:none; font-size:17px; }
.line, .chips { display:flex; align-items:center; flex-wrap:wrap; gap:10px; }
.identity { display:flex; align-items:center; gap:10px; min-width:0; }
.logo { display:grid; place-items:center; flex:none; width:38px; height:38px; border-radius:10px; color:var(--medai-primary); background:var(--soft); }
.logo svg { font-size:23px; }
.line { justify-content:space-between; }
header { margin-bottom:16px; }
h2,h3,p { margin:0; }
h2 { font-size:17px; }
h3 { font-size:15px; margin-block:18px 8px; }
p,small { color:var(--el-text-color-secondary); font-size:13px; line-height:1.65; }
small { display:block; }
p { margin-top:12px; }
.inventory :where(button:not(.el-button)), select { font:inherit; cursor:pointer; color:var(--el-color-primary); border:0; background:transparent; }
.inventory .medai-segments { gap:4px; padding:4px; margin-bottom:16px; background:var(--soft); }
.inventory .medai-segments button { display:inline-flex; align-items:center; gap:6px; color:var(--medai-muted); font-size:13px; font-weight:500; }
.medai-segments svg { font-size:15px; }
.inventory .medai-segments button:hover { color:var(--medai-primary); }
.inventory .medai-segments [aria-pressed=true] { color:var(--medai-primary); background:var(--medai-surface); box-shadow:0 1px 4px rgb(0 0 0 / 10%); }
.inventory button:focus-visible,select:focus-visible { outline:2px solid var(--el-color-primary); }
.panel { min-width:0; padding:20px; border:1px solid var(--el-border-color-lighter); border-radius:14px; background:var(--el-bg-color); }
.layout { display:grid; grid-template-columns:clamp(164px,23%,225px) minmax(0,1fr); gap:18px; align-items:start; }
aside { display:flex; flex-direction:column; gap:6px; max-height:560px; overflow:auto; }
aside > small { margin:4px 0 3px 11px; }
.inventory aside button { display:flex; align-items:center; gap:10px; text-align:left; color:inherit; border:1px solid transparent; padding:11px; border-radius:8px; }
aside svg { font-size:19px; }
.inventory aside button[aria-pressed=true],.current { background:var(--el-color-primary-light-9); border-color:var(--el-color-primary-light-7); color:var(--el-color-primary); }
.inventory aside button:hover,.inventory .chips button:hover,tr:hover td { background:var(--el-fill-color-light); }
.size { text-align:right; font-size:18px; }
.versions { display:grid; grid-template-columns:repeat(4,1fr); gap:10px; margin:20px 0; }
.versions div+div { padding-left:12px; border-left:1px solid var(--el-border-color); }
.chips { margin-top:10px; gap:6px; }
.inventory .chips button { display:inline-flex; align-items:center; gap:6px; padding:4px 8px; background:var(--soft); font-size:13px; border-radius:6px; }
.inventory .chips button[title] { color:var(--medai-text); }
.dot { flex:none; width:7px; height:7px; border-radius:50%; background:var(--medai-muted); }
.dot.running { background:var(--teal); }
.summary { margin:16px 0 8px; }
.slots { display:flex; gap:5px; margin-bottom:18px; }
.slots span { height:8px; flex:1; border-radius:3px; background:var(--soft); }
.slots .filled { background:var(--medai-primary); }
.controls { margin:12px 0; }
.controls .el-input { width:300px; max-width:100%; }
select { color:inherit; padding:6px 9px; border:1px solid var(--el-border-color); background:var(--el-bg-color); border-radius:7px; max-width:100%; font-size:13px; }
.mobile { display:none; }
.scroll { max-height:400px; overflow:auto; scrollbar-width:thin; }
table { width:100%; font-size:13px; text-align:left; white-space:nowrap; border-spacing:0; }
th,td { padding:10px; border-bottom:1px solid var(--el-border-color-lighter); }
th { font-weight:500; background:var(--soft); color:var(--medai-muted); position:sticky; top:0; z-index:1; }
.layout tr > :last-child { text-align:right; }
td:first-child { font-weight:600; }
td small { max-width:280px; white-space:normal; }
.matrix tr>:first-child { min-width:105px; max-width:155px; position:sticky; left:0; background:var(--el-bg-color); z-index:1; white-space:normal; border-right:1px solid var(--el-border-color-light); }
.matrix tr>th:first-child { z-index:2; background:var(--el-fill-color-light); }
.image,.downloading { color:var(--medai-primary); }
.workspace,.ready { color:var(--teal); }
.layer { color:var(--violet); }
.failed { color:var(--medai-danger); }
.tag { display:block; font-size:12px; font-weight:500; white-space:nowrap; }
.tag::before { content:''; display:inline-block; background:currentColor; width:6px; height:6px; border-radius:2px; margin-right:5px; vertical-align:middle; }
.space { display:grid; grid-template-columns:minmax(0,2fr) minmax(0,3fr); gap:16px; }
.space h2 { margin-bottom:8px; }
.bar { display:flex; height:16px; margin-block:16px; gap:2px; border-radius:5px; overflow:hidden; }
.bar span { background:currentColor; }
.matches { max-height:180px; }
@media(max-width:980px) {
  .space { grid-template-columns:minmax(0,1fr); }
  .layout { grid-template-columns:165px minmax(0,1fr); }
  .versions { grid-template-columns:1fr 1fr; }
  .versions div:nth-child(odd) { padding:0; border:0; }
}
@media(max-width:700px) {
  .layout { display:block; }
  aside { display:none; }
  .mobile { display:block; width:100%; margin-bottom:10px; }
  .panel { padding:12px; }
  .controls .el-input { flex:1; min-width:120px; }
  th,td { padding:8px 6px; }
  .inventory-tabs :deep(.el-tabs__item) { font-size:13px; gap:4px; padding-inline:8px; }
  .inventory-tabs svg { font-size:15px; }
  .inventory .medai-segments { gap:1px; width:100%; }
  .inventory .medai-segments button { flex:auto; justify-content:center; gap:3px; font-size:12px; padding-inline:2px; }
  .medai-segments svg { font-size:13px; }
  .layout table { font-size:12px; white-space:normal; }
  .layout .tag { font-size:11px; }
  .layout td small { max-width:110px; }
  .matrix tr>:first-child { min-width:82px; max-width:95px; }
}
</style>
