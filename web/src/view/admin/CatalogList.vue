<template>
  <div>
    <slot :inspect="inspect" :checkNodes="checkNodes" :canInspect="allowed('instance')">
      <div class="catalog" role="table" :aria-label="types[kind].title">
        <div class="bar">
          <small>本页 {{ rows.length }} 项 · 上架 {{ published }} 项<span v-if="kind === 'node'"> · 引擎连接失败 {{ failed }} 项</span>
            <span v-if="kind === 'image'"> · 基础验证通过 {{ verified }} 项</span></small>
        </div>
        <article v-for="row in rows" :key="row.ID" role="row">
          <div class="identity" role="cell">
            <span class="medai-tile"><el-icon><component :is="types[kind].icon" /></el-icon></span>
            <div>
              <button class="name" @click="$emit('details', row)">{{ row.name }}</button>
              <small>#{{ row.ID }} · {{ kind === 'image' ? imageVersion(row.address) : kind === 'node' ? row.region || '未设置区域' : row.gpuCount ? 'GPU 规格' : '无卡开发' }}</small>
            </div>
          </div>
          <div class="facts" role="cell">
            <template v-if="kind === 'node'">
              <strong>{{ row.gpuName || '无卡' }} × {{ row.gpuCount ?? '—' }}</strong>
              <small>{{ row.cpu ?? '—' }} 核 · 内存 {{ row.memory ?? '—' }} GB · 数据盘 {{ row.dataDisk ?? '—' }} GB</small>
              <el-tag size="small" :type="row.dockerStatus === 'connected' ? 'success' : row.dockerStatus === 'failed' ? 'danger' : 'info'">
                {{ row.dockerStatus === 'connected' ? '引擎已连接' : row.dockerStatus === 'failed' ? '引擎连接失败' : '引擎状态未知' }}
              </el-tag>
            </template>
            <template v-else-if="kind === 'spec'">
              <strong>{{ row.gpuCount ? (row.gpuModel || 'GPU') + ' × ' + row.gpuCount + ' · ' : '' }}{{ row.cpuCores }} 核 · {{ row.memoryGb }} GB 内存</strong>
              <small>系统盘 {{ row.systemDiskGb }} GB · 数据盘 {{ row.dataDiskGb }} GB</small>
              <small v-if="row.supportMemorySplit">支持显存分割</small>
            </template>
            <template v-else>
              <ImageVerification v-if="row.verification" :image="row" />
              <template v-else><el-tag type="info" size="small">暂无验证结果</el-tag><small>{{ row.address }}</small></template>
              <small v-if="row.description">{{ row.description }}</small>
            </template>
          </div>
          <el-tag role="cell" :type="row.isOnShelf ? 'success' : 'info'">{{ row.isOnShelf ? '已上架' : '未上架' }}</el-tag>
          <div class="actions" role="cell">
            <el-button v-if="allowed('instance')" link type="primary" @click="related.inspect(row)">关联实例</el-button>
            <el-button v-if="kind === 'spec'" link type="primary" @click="$emit('copy', row)">复制为新规格</el-button>
            <el-button v-if="kind === 'spec' && allowed('instance')" link @click="checkNodes(row)">可用性检查</el-button>
            <el-button v-if="kind === 'image'" link type="primary" @click="$emit('copy', row)">登记新版本</el-button>
            <el-button link @click="$emit('details', row)">查看</el-button>
            <el-button link @click="$emit('edit', row)">编辑</el-button>
            <el-button type="danger" link @click="$emit('remove', row)">删除</el-button>
          </div>
        </article>
        <el-empty v-if="!rows.length" description="暂无符合条件的记录" />
      </div>
    </slot>
    <el-dialog v-model="checking" title="规格可用性检查" append-to-body width="min(610px,94vw)" @closed="request?.abort()">
      <b>{{ selected?.name }}</b>
      <p v-if="message" role="status">{{ message }}</p>
      <div v-for="node in nodes" :key="node.id" class="node-capacity">
        <strong>{{ node.name || '节点' }} · #{{ node.id }}</strong>
        <el-tag v-if="node.inventoryOnly" type="info">仅 GPU 清单</el-tag>
        <el-tag v-else-if="!node.reason" type="success">容量满足</el-tag>
        <p v-else class="shortfall">{{ node.reason }}</p>
        <p v-if="node.inventoryOnly">可分配 GPU {{ node.available }} / {{ node.count }} 张 {{ node.reason }}</p>
        <p v-else>剩余 GPU {{ node.availableGpu }} / {{ node.gpuCount }} 张 · CPU {{ node.availableCpu }} 核 · 内存 {{ node.availableMemory }} GiB · 系统盘 {{ node.availableSystemDisk }} GiB</p>
      </div>
      <small v-if="!liveReview">仅核对已上架本地节点的容量，不预留资源。创建时还需核对账号配额、显卡归属、镜像和实时余量。</small>
    </el-dialog>
    <RelatedInstances ref="related" :field="types[kind].field">
      <template #default="{ target }"><ImageVerification v-if="kind === 'image'" :image="target" /></template>
    </RelatedInstances>
  </div>
</template>
<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import { getSpecCapacity } from '@/api/instance/instance'
import service from '@/utils/request'
import { Box, Cpu, Grid } from '@element-plus/icons-vue'
import ImageVerification from '../imageregistry/imageRegistry/ImageVerification.vue'
import RelatedInstances from './RelatedInstances.vue'
import { useAccess } from './useReports'
import { imageVersion } from './management'

const props = defineProps({ kind: { type: String, required: true }, rows: { type: Array, required: true } })
defineEmits(['details', 'edit', 'remove', 'copy'])
const types = {
  node: { field: 'nodeId', icon: Cpu, title: '算力节点' },
  spec: { field: 'specId', icon: Grid, title: '产品规格' },
  image: { field: 'imageId', icon: Box, title: '镜像库' }
}
const allowed = useAccess()
const liveReview = import.meta.env.DEV && import.meta.env.MODE === 'review'
const related = ref()
const inspect = row => related.value.inspect(row)
const selected = ref()
const checking = ref(false)
const nodes = ref([])
const message = ref('')
let request
async function checkNodes(row) {
  request?.abort()
  request = new AbortController()
  const { signal } = request
  selected.value = row
  nodes.value = []
  checking.value = true
  if (!row.isOnShelf) {
    message.value = '该规格未上架，暂不可用于新建实例。'
    return
  }
  message.value = '正在查询可用节点…'
  try {
    const result = liveReview
      ? await service.get('/instance/gpuInventory', { signal, quiet: true })
      : await getSpecCapacity(row.ID, signal)
    if (signal.aborted) return
    if (result.code !== 0) {
      message.value = result.msg || '暂时无法检查规格'
      return
    }
    if (liveReview) {
      nodes.value = (result.data || []).map(node => ({ ...node, inventoryOnly: true }))
      message.value = '线上版本仅提供本地 GPU 清单。CPU、内存和系统盘余量暂不可查，无法判断规格是否满足。'
      return
    }
    nodes.value = result.data || []
    message.value = nodes.value.length ? '节点容量' : '暂无已上架的本地节点'
  } catch {
    if (!signal.aborted) message.value = '查询失败，请稍后重试。'
  }
}
onBeforeUnmount(() => request?.abort())
const published = computed(() => props.rows.filter(r => r.isOnShelf).length)
const failed = computed(() => props.rows.filter(r => r.dockerStatus === 'failed').length)
const verified = computed(() => props.rows.filter(r => r.verification?.status === 'passed').length)
</script>
<style scoped>
.node-capacity { padding:12px 0; border-top:1px solid var(--medai-rule); overflow-wrap:anywhere; }
.shortfall { color:var(--medai-warning); }
.node-capacity strong { margin-right:12px; }
.catalog { container-type:inline-size; }
.bar,.identity,.actions { display:flex; gap:10px; align-items:center; }
.bar { justify-content:space-between; flex-wrap:wrap; padding-bottom:12px; font-size:13px; }
article { display:grid; grid-template-columns:minmax(150px,1fr) minmax(0,1.7fr) auto minmax(150px,.85fr); gap:18px; align-items:center; padding:18px 0; border-top:1px solid var(--medai-rule); overflow-wrap:anywhere; }
small { display:block; font-size:12px; color:var(--medai-muted); margin:4px 0; }
.name { text-align:left; color:var(--medai-text); font-weight:650; background:none; cursor:pointer; padding:0; border:none; overflow-wrap:anywhere; }
.name:hover { color:var(--medai-primary); }
.actions { justify-content:flex-end; flex-wrap:wrap; }
.actions .el-button { margin:0; }
@container(max-width:760px){
 article { grid-template-columns:minmax(0,1fr) auto; gap:10px; }
 .facts,.actions { grid-column:1/-1; }
 .actions { justify-content:flex-start; }
 article > .el-tag { grid-area:1/2; }
}
</style>
