<template>
  <el-dialog v-model="saving" title="保存环境" width="min(520px, 94vw)" append-to-body>
    <p>建议先停止写入。依赖清单列出镜像标识及容器内 Python 包和版本，可用于重新安装。</p>
    <p>环境快照保存镜像标识及本人在 /tmp、/var/tmp、/opt 和 /usr/local 新增或修改的普通文件和目录，占用工作目录额度。删除镜像文件、链接和特殊文件无法安全重放，保存时会拒绝。请先移除自行写入的密钥。</p>
    <p>两者都排除挂载数据和平台凭据。/data 下的虚拟环境与文件随工作目录保留。重要数据请另做独立备份。</p>
    <template #footer>
      <el-button :disabled="busy" @click="save('dependencies')">导出依赖清单</el-button>
      <el-button type="primary" :disabled="busy" @click="save('snapshots')">保存环境快照</el-button>
    </template>
  </el-dialog>
  <el-dialog v-model="listing" title="我的快照" width="min(610px, 94vw)" append-to-body>
    <p>恢复时使用原镜像，重新选择节点、规格和数据集，默认新建工作目录，生成新凭据。旧快照不会重放删除，原镜像文件可能重新出现。快照不替代独立备份。</p>
    <el-empty v-if="!items.length" description="暂无环境快照" />
    <article v-for="item in items" :key="item.id">
      <strong>{{ item.source }}</strong> · {{ new Date(item.created).toLocaleString() }}
      <div>{{ item.digest }} · {{ (item.bytes / 1048576).toFixed(2) }} MiB</div>
      <el-button type="primary" link @click="restore(item)">恢复为新实例</el-button>
      <el-popconfirm title="永久删除此环境快照？" @confirm="remove(item)">
        <template #reference><el-button type="danger" link>删除快照</el-button></template>
      </el-popconfirm>
    </article>
  </el-dialog>
</template>

<script setup>
import { ref } from 'vue'
import { ElMessage } from 'element-plus'
import service from '@/utils/request'

const emit = defineEmits(['restore'])
const saving = ref(false)
const listing = ref(false)
const busy = ref(false)
const items = ref([])
const source = ref()
const url = '/instance/snapshots'

function open(row) {
  source.value = row.ID
  saving.value = true
}

async function list() {
  const res = await service.get(url)
  if (!res.code) {
    items.value = res.data
    listing.value = true
  }
}

async function save(action) {
  const ID = source.value
  busy.value = true
  try {
    const res = await service.post('/instance/' + action, null, { params: { ID }, timeout: 600000 })
    if (res.code) return
    if (action === 'dependencies') {
      const a = document.createElement('a')
      a.href = URL.createObjectURL(new Blob([res.data], { type: 'text/plain' }))
      a.download = 'requirements-' + ID + '.txt'
      a.click()
      setTimeout(() => URL.revokeObjectURL(a.href), 1000)
    } else {
      ElMessage.success('环境快照已保存，可在「我的快照」中恢复')
      saving.value = false
    }
  } finally {
    busy.value = false
  }
}

async function remove(item) {
  const res = await service.delete(url, { params: { snapshotId: item.id } })
  if (!res.code) items.value = res.data
}

function restore(item) {
  listing.value = false
  emit('restore', item)
}

defineExpose({ open, list })
</script>

<style scoped>
article { padding: 12px 0; border-top: 1px solid var(--el-border-color); overflow-wrap: anywhere; }
article div { margin: 6px 0; font-size: 12px; color: var(--el-text-color-secondary); }
p { line-height: 1.6; margin-bottom: 12px; }
</style>
