
<template>
  <div>
    <div class="gva-search-box">
      <el-form ref="elSearchFormRef" :inline="true" :model="searchInfo" class="demo-form-inline" @keyup.enter="onSubmit">
        <CatalogFilters v-model="searchInfo" placeholder="搜索产品规格"
          @search="onSubmit" @reset="onReset">
          <el-form-item label="显卡型号" prop="gpuModel">
            <el-input v-model="searchInfo.gpuModel" clearable placeholder="显卡型号" />
          </el-form-item>
        </CatalogFilters>
      </el-form>
    </div>
    <div class="gva-table-box">
        <div class="gva-btn-list">
            <el-button  type="primary" :icon="Plus" @click="openDialog()">新增</el-button>
            <el-button v-if="tableMode" :icon="Delete" :disabled="!multipleSelection.length" @click="onDelete">删除</el-button>
            <el-button style="margin-left:auto" @click="tableMode = !tableMode; multipleSelection = []">
              {{ tableMode ? '返回概览' : '完整表格与批量操作' }}
            </el-button>
        </div>
        <CatalogList kind="spec" :rows="tableData || []" @details="getDetails"
          @edit="updateProductSpecFunc" @remove="deleteRow" @copy="copySpec">
          <template v-if="tableMode" #default="{ inspect, canInspect, checkNodes }">
        <el-table
        ref="multipleTable"
        style="width: 100%"
        tooltip-effect="dark"
        :data="tableData"
        row-key="ID"
        @selection-change="handleSelectionChange"
        >
        <el-table-column type="selection" width="55" />
        
        <el-table-column sortable align="left" label="日期" prop="CreatedAt" width="180">
            <template #default="scope">{{ formatDate(scope.row.CreatedAt) }}</template>
        </el-table-column>
        
            <el-table-column align="left" label="名称" prop="name" width="120" />

            <el-table-column align="left" label="显卡型号" prop="gpuModel" width="120" />

            <el-table-column align="left" label="显卡数量" prop="gpuCount" width="120" />

            <el-table-column align="left" label="显存容量(GB)" prop="memoryCapacity" width="140" />

            <el-table-column align="left" label="CPU核心数" prop="cpuCores" width="120" />

            <el-table-column align="left" label="内存(GB)" prop="memoryGb" width="120" />

            <el-table-column align="left" label="系统盘容量(GB)" prop="systemDiskGb" width="140" />

            <el-table-column align="left" label="数据盘容量(GB)" prop="dataDiskGb" width="140" />


            <el-table-column align="left" label="是否上架" prop="isOnShelf" width="120">
    <template #default="scope">{{ formatBoolean(scope.row.isOnShelf) }}</template>
</el-table-column>
            <el-table-column align="left" label="是否支持显存分割" prop="supportMemorySplit" width="150">
    <template #default="scope">{{ formatBoolean(scope.row.supportMemorySplit) }}</template>
</el-table-column>
            <!-- <el-table-column align="left" label="备注" prop="remark" width="120" /> -->

        <el-table-column align="left" label="操作" :fixed="appStore.compactTable ? false : 'right'" :min-width="appStore.operateMinWith">
            <template #default="scope">
            <el-button v-if="canInspect" type="primary" link @click="inspect(scope.row)">关联实例</el-button>
            <el-button type="primary" link @click="copySpec(scope.row)">复制为新规格</el-button>
            <el-button v-if="canInspect" link @click="checkNodes(scope.row)">可用性检查</el-button>
            <el-button  type="primary" link class="table-button" @click="getDetails(scope.row)"><el-icon style="margin-right: 5px"><InfoFilled /></el-icon>查看</el-button>
            <el-button  type="primary" link :icon="Edit" class="table-button" @click="updateProductSpecFunc(scope.row)">编辑</el-button>
            <el-button   type="primary" link :icon="Delete" @click="deleteRow(scope.row)">删除</el-button>
            </template>
        </el-table-column>
        </el-table>
          </template>
        </CatalogList>
        <div class="gva-pagination">
            <el-pagination
            layout="total, sizes, prev, pager, next, jumper"
            :current-page="page"
            :page-size="pageSize"
            :page-sizes="[10, 30, 50, 100]"
            :total="total"
            @current-change="handleCurrentChange"
            @size-change="handleSizeChange"
            />
        </div>
    </div>
    <el-drawer destroy-on-close :size="appStore.drawerSize" v-model="dialogFormVisible" :show-close="false" :before-close="closeDialog">
       <template #header>
              <div class="flex justify-between items-center">
                <span class="text-lg">{{type==='create'?'新增':'编辑'}}</span>
                <div>
                  <el-button :loading="btnLoading" type="primary" @click="enterDialog">确 定</el-button>
                  <el-button @click="closeDialog">取 消</el-button>
                </div>
              </div>
            </template>

          <el-form :model="formData" label-position="top" ref="elFormRef" :rules="rule" label-width="80px">
            <el-form-item label="名称:" prop="name">
    <el-input v-model="formData.name" :clearable="true" placeholder="请输入名称" />
</el-form-item>
            <el-form-item label="显卡型号:" prop="gpuModel">
    <el-input v-model="formData.gpuModel" :clearable="true" placeholder="留空表示不限型号，无卡规格无需填写" />
</el-form-item>
            <el-form-item label="显卡数量:" prop="gpuCount">
    <el-input-number v-model="formData.gpuCount" :min="0" :controls="true" style="width: min(220px, 100%)" placeholder="请输入显卡数量" />
</el-form-item>
            <el-form-item label="显存容量(GB):" prop="memoryCapacity">
    <el-input-number v-model="formData.memoryCapacity" :min="0" :controls="true" style="width: min(220px, 100%)" placeholder="请输入显存容量" />
</el-form-item>
            <el-form-item label="CPU核心数:" prop="cpuCores">
    <el-input-number v-model="formData.cpuCores" :min="0" :controls="true" style="width: min(220px, 100%)" placeholder="请输入CPU核心数" />
</el-form-item>
            <el-form-item label="内存(GB):" prop="memoryGb">
    <el-input-number v-model="formData.memoryGb" :min="0" :controls="true" style="width: min(220px, 100%)" placeholder="请输入内存(GB)" />
</el-form-item>
            <el-form-item label="系统盘容量(GB):" prop="systemDiskGb">
    <el-input-number v-model="formData.systemDiskGb" :min="0" :controls="true" style="width: min(220px, 100%)" placeholder="请输入系统盘容量(GB)" />
</el-form-item>
            <el-form-item label="数据盘容量(GB):" prop="dataDiskGb">
    <el-input-number v-model="formData.dataDiskGb" :min="0" :controls="true" style="width: min(220px, 100%)" placeholder="请输入数据盘容量(GB)" />
</el-form-item>
            <el-form-item label="是否上架:" prop="isOnShelf">
    <el-switch v-model="formData.isOnShelf" active-color="#13ce66" inactive-color="#ff4949" active-text="是" inactive-text="否" clearable ></el-switch>
</el-form-item>
            <el-form-item label="是否支持显存分割:" prop="supportMemorySplit">
    <el-switch v-model="formData.supportMemorySplit" active-color="#13ce66" inactive-color="#ff4949" active-text="是" inactive-text="否" clearable ></el-switch>
</el-form-item>
            <el-form-item label="备注:" prop="remark">
    <el-input v-model="formData.remark" :clearable="true" placeholder="请输入备注" />
</el-form-item>
          </el-form>
    </el-drawer>

    <el-drawer destroy-on-close :size="appStore.drawerSize" v-model="detailShow" :show-close="true" :before-close="closeDetailShow" title="查看">
            <el-descriptions :column="1" border>
                    <el-descriptions-item label="名称">
    {{ detailForm.name }}
</el-descriptions-item>
                    <el-descriptions-item label="显卡型号">
    {{ detailForm.gpuModel }}
</el-descriptions-item>
                    <el-descriptions-item label="显卡数量">
    {{ detailForm.gpuCount }}
</el-descriptions-item>
                    <el-descriptions-item label="显存容量(GB)">
    {{ detailForm.memoryCapacity }}
</el-descriptions-item>
                    <el-descriptions-item label="CPU核心数">
    {{ detailForm.cpuCores }}
</el-descriptions-item>
                    <el-descriptions-item label="内存(GB)">
    {{ detailForm.memoryGb }}
</el-descriptions-item>
                    <el-descriptions-item label="系统盘容量(GB)">
    {{ detailForm.systemDiskGb }}
</el-descriptions-item>
                    <el-descriptions-item label="数据盘容量(GB)">
    {{ detailForm.dataDiskGb }}
</el-descriptions-item>
                    <el-descriptions-item label="是否上架">
    {{ formatBoolean(detailForm.isOnShelf) }}
</el-descriptions-item>
                    <el-descriptions-item label="是否支持显存分割">
    {{ formatBoolean(detailForm.supportMemorySplit) }}
</el-descriptions-item>
                    <el-descriptions-item label="备注">
    {{ detailForm.remark }}
</el-descriptions-item>
            </el-descriptions>
        </el-drawer>

  </div>
</template>

<script setup>
import CatalogList from '@/view/admin/CatalogList.vue'
import { specDraft } from '@/view/admin/management'

function copySpec(row) {
  formData.value = specDraft(row)
  openDialog()
}
const tableMode = ref(false)
import CatalogFilters from '@/components/CatalogFilters.vue'
import { Delete, Edit, Plus } from '@element-plus/icons-vue'
import {
  createProductSpec,
  deleteProductSpec,
  deleteProductSpecByIds,
  updateProductSpec,
  findProductSpec,
  getProductSpecList
} from '@/api/product/productSpec'

import { formatDate, formatBoolean } from '@/utils/format'
import { ElMessage, ElMessageBox } from 'element-plus'
import { ref, reactive } from 'vue'
import { useAppStore } from "@/pinia"



defineOptions({
    name: 'ProductSpec'
})

// 提交按钮loading
const btnLoading = ref(false)
const appStore = useAppStore()



// 自动化生成的字典（可能为空）以及字段
const formData = ref({
            name: '',
            gpuModel: '',
            gpuCount: 0,
            memoryCapacity: 0,
            cpuCores: 0,
            memoryGb: 0,
            systemDiskGb: 0,
            dataDiskGb: 0,
            isOnShelf: false,
            supportMemorySplit: false,
            remark: '',
        })



// 验证规则
const rule = reactive({
               name : [{
                   required: true,
                   message: '请输入名称',
                   trigger: ['input','blur'],
               },
               {
                   whitespace: true,
                   message: '不能只输入空格',
                   trigger: ['input', 'blur'],
              }
              ],
               isOnShelf : [{
                   required: true,
                   message: '',
                   trigger: ['input','blur'],
               },
              ],
               supportMemorySplit : [{
                   required: true,
                   message: '',
                   trigger: ['input','blur'],
               },
              ],
})

const elFormRef = ref()
const elSearchFormRef = ref()

// =========== 表格控制部分 ===========
const page = ref(1)
const total = ref(0)
const pageSize = ref(10)
const tableData = ref([])
const searchInfo = ref({})
// 重置
const onReset = () => {
  searchInfo.value = {}
  getTableData()
}

// 搜索
const onSubmit = () => {
  elSearchFormRef.value?.validate(async(valid) => {
    if (!valid) return
    page.value = 1
    if (searchInfo.value.isOnShelf === ""){
        searchInfo.value.isOnShelf=null
    }
    getTableData()
  })
}

// 分页
const handleSizeChange = (val) => {
  pageSize.value = val
  getTableData()
}

// 修改页面容量
const handleCurrentChange = (val) => {
  page.value = val
  getTableData()
}

// 查询
const getTableData = async() => {
  const table = await getProductSpecList({ page: page.value, pageSize: pageSize.value, ...searchInfo.value })
  if (table.code === 0) {
    tableData.value = table.data.list
    total.value = table.data.total
    page.value = table.data.page
    pageSize.value = table.data.pageSize
  }
}

getTableData()

// ============== 表格控制部分结束 ===============

// 获取需要的字典 可能为空 按需保留
const setOptions = async () =>{
}

// 获取需要的字典 可能为空 按需保留
setOptions()


// 多选数据
const multipleSelection = ref([])
// 多选
const handleSelectionChange = (val) => {
    multipleSelection.value = val
}

// 删除行
const deleteRow = (row) => {
    ElMessageBox.confirm('确定要删除吗?', '提示', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
    }).then(() => {
            deleteProductSpecFunc(row)
        })
    }

// 多选删除
const onDelete = async() => {
  ElMessageBox.confirm('确定要删除吗?', '提示', {
    confirmButtonText: '确定',
    cancelButtonText: '取消',
    type: 'warning'
  }).then(async() => {
      const IDs = []
      if (multipleSelection.value.length === 0) {
        ElMessage({
          type: 'warning',
          message: '请选择要删除的数据'
        })
        return
      }
      multipleSelection.value &&
        multipleSelection.value.map(item => {
          IDs.push(item.ID)
        })
      const res = await deleteProductSpecByIds({ IDs })
      if (res.code === 0) {
        ElMessage({
          type: 'success',
          message: '删除成功'
        })
        if (tableData.value.length === IDs.length && page.value > 1) {
          page.value--
        }
        getTableData()
      }
      })
    }

// 行为控制标记（弹窗内部需要增还是改）
const type = ref('')

// 更新行
const updateProductSpecFunc = async(row) => {
    const res = await findProductSpec({ ID: row.ID })
    type.value = 'update'
    if (res.code === 0) {
        formData.value = res.data
        dialogFormVisible.value = true
    }
}


// 删除行
const deleteProductSpecFunc = async (row) => {
    const res = await deleteProductSpec({ ID: row.ID })
    if (res.code === 0) {
        ElMessage({
                type: 'success',
                message: '删除成功'
            })
            if (tableData.value.length === 1 && page.value > 1) {
            page.value--
        }
        getTableData()
    }
}

// 弹窗控制标记
const dialogFormVisible = ref(false)

// 打开弹窗
const openDialog = () => {
    type.value = 'create'
    dialogFormVisible.value = true
}

// 关闭弹窗
const closeDialog = () => {
    dialogFormVisible.value = false
    formData.value = {
        name: '',
        gpuModel: '',
        gpuCount: 0,
        memoryCapacity: 0,
        cpuCores: 0,
        memoryGb: 0,
        systemDiskGb: 0,
        dataDiskGb: 0,
        isOnShelf: false,
        supportMemorySplit: false,
        remark: '',
        }
}
// 弹窗确定
const enterDialog = async () => {
     btnLoading.value = true
     elFormRef.value?.validate( async (valid) => {
             if (!valid) return btnLoading.value = false
              let res
              switch (type.value) {
                case 'create':
                  res = await createProductSpec(formData.value)
                  break
                case 'update':
                  res = await updateProductSpec(formData.value)
                  break
                default:
                  res = await createProductSpec(formData.value)
                  break
              }
              btnLoading.value = false
              if (res.code === 0) {
                ElMessage({
                  type: 'success',
                  message: '创建/更改成功'
                })
                closeDialog()
                getTableData()
              }
      })
}

const detailForm = ref({})

// 查看详情控制标记
const detailShow = ref(false)


// 打开详情弹窗
const openDetailShow = () => {
  detailShow.value = true
}


// 打开详情
const getDetails = async (row) => {
  // 打开弹窗
  const res = await findProductSpec({ ID: row.ID })
  if (res.code === 0) {
    detailForm.value = res.data
    openDetailShow()
  }
}


// 关闭详情弹窗
const closeDetailShow = () => {
  detailShow.value = false
  detailForm.value = {}
}


</script>

<style>

</style>
