<template>
  <div>
    <template v-if="userStore.isAdmin">
      <ComputeQuotaPanel ref="computeQuota" headless />
      <StorageQuota ref="storageQuota" headless />
      <GPUGrant v-if="allowed('instance')" ref="grant" headless @changed="tasks.refresh" />
      <RelatedInstances ref="related" field="userId" title="账号详情">
        <template #default="{ target }">
          <div>
            <p>{{ target.nickName }} · {{ target.enable === 2 ? '已停用' : '已启用' }} · {{ roleName(target) }}</p>
            <AccountSummary :key="target.ID" :owner-id="target.ID" />
            <div class="gva-btn-list">
              <el-button @click="related.leave(() => computeQuota.open(target.ID))">计算配额</el-button>
              <el-button @click="related.leave(() => storageQuota.open(target.ID))">存储配额</el-button>
              <el-button v-if="allowed('instance') && target.authorityId === 9002 && target.localSelfService !== false && target.enable === 1" @click="related.leave(() => grant.authorize(target.ID))">教师审批授权</el-button>
              <router-link v-if="allowed('hostAudit')" :to="{ name:'hostAudit', query:{ account:target.ID } }">账号操作记录 →</router-link>
            </div>
          </div>
        </template>
      </RelatedInstances>
    </template>
    <div class="gva-search-box">
      <el-form ref="searchForm" :inline="true" :model="searchInfo">
        <el-form-item label="用户名">
          <el-input v-model="searchInfo.username" placeholder="用户名" />
        </el-form-item>
        <el-form-item label="昵称">
          <el-input v-model="searchInfo.nickname" placeholder="昵称" />
        </el-form-item>
        <el-form-item label="手机号">
          <el-input v-model="searchInfo.phone" placeholder="手机号" />
        </el-form-item>
        <el-form-item label="邮箱">
          <el-input v-model="searchInfo.email" placeholder="邮箱" />
        </el-form-item>
        <el-form-item>
          <el-button type="primary" :icon="Search" @click="onSubmit">
            查询
          </el-button>
          <el-button :icon="Refresh" @click="onReset"> 重置 </el-button>
        </el-form-item>
      </el-form>
    </div>
    <div class="gva-table-box">
      <div class="gva-btn-list">
        <el-button type="primary" :icon="Plus" @click="addUser"
          >新增用户</el-button
        >
      </div>
      <el-table :data="tableData" row-key="ID">
        <el-table-column v-if="userStore.isAdmin" label="账号" min-width="160" :fixed="appStore.compactTable ? false : 'left'">
          <template #default="{ row }">
            <el-button link type="primary" @click="related.inspect(row)">{{ row.userName }}</el-button>
            <div>{{ row.nickName }} · #{{ row.ID }}</div>
          </template>
        </el-table-column>
        <el-table-column v-if="!userStore.isAdmin" align="left" label="头像" min-width="75">
          <template #default="scope">
            <CustomPic style="margin-top: 8px" :pic-src="scope.row.headerImg" />
          </template>
        </el-table-column>
        <el-table-column v-if="!userStore.isAdmin" align="left" label="ID" min-width="50" prop="ID" />
        <el-table-column
          v-if="!userStore.isAdmin"
          align="left"
          label="用户名"
          min-width="150"
          prop="userName"
        />
        <el-table-column
          v-if="!userStore.isAdmin"
          align="left"
          label="昵称"
          min-width="150"
          prop="nickName"
        />
        <el-table-column
          align="left"
          label="手机号"
          min-width="180"
          prop="phone"
        />
        <el-table-column
          align="left"
          label="邮箱"
          min-width="180"
          prop="email"
        />
        <el-table-column align="left" label="用户角色" min-width="238">
          <template #default="scope">
            <el-select
              v-if="scope.row.pulseLinked"
              :model-value="scope.row.authorityId"
              :aria-label="scope.row.userName + ' 的算力角色'"
              :disabled="savingRoles.has(scope.row.ID)"
              @change="changeComputeRole(scope.row, $event)"
            >
              <el-option v-for="role in computeRoles" :key="role.value" v-bind="role" />
            </el-select>
            <el-cascader
              v-else
              v-model="scope.row.authorityIds"
              :disabled="savingRoles.has(scope.row.ID)"
              :options="authOptions"
              :show-all-levels="false"
              collapse-tags
              :props="{
                multiple: true,
                checkStrictly: true,
                label: 'authorityName',
                value: 'authorityId',
                disabled: 'disabled',
                emitPath: false
              }"
              :clearable="false"
              @visible-change="
                (flag) => {
                  changeAuthority(scope.row, flag, 0)
                }
              "
              @remove-tag="
                (removeAuth) => {
                  changeAuthority(scope.row, false, removeAuth)
                }
              "
            />
            <div v-if="typeof scope.row.localSelfService === 'boolean'" class="local-member-access">
              <el-tag size="small" :type="scope.row.localSelfService ? 'success' : 'info'">
                {{ scope.row.localSelfService ? '自助成员' : '当前只读' }}
              </el-tag>
              <el-button link type="primary" :loading="savingRoles.has(scope.row.ID)"
                :disabled="scope.row.enable !== 1 && !scope.row.localSelfService"
                @click="changeLocalAccess(scope.row)">
                {{ scope.row.localSelfService ? '撤销自助' : '开通自助' }}
              </el-button>
            </div>
          </template>
        </el-table-column>
        <el-table-column v-if="userStore.isAdmin" align="left" label="账号配额" min-width="140">
          <template #default="{ row }">
            <el-button link type="primary" @click="computeQuota.open(row.ID)">计算</el-button>
            <el-button link type="primary" @click="storageQuota.open(row.ID)">存储</el-button>
          </template>
        </el-table-column>
        <el-table-column align="left" label="启用" min-width="150">
          <template #default="scope">
            <el-switch
              :model-value="scope.row.enable"
              :loading="savingEnable.has(scope.row.ID)"
              inline-prompt
              :active-value="1"
              :inactive-value="2"
              @change="value => switchEnable(scope.row, value)"
            />
          </template>
        </el-table-column>

        <el-table-column label="操作" :min-width="appStore.operateMinWith" :fixed="appStore.compactTable ? false : 'right'">
          <template #default="scope">
            <el-button
              type="primary"
              link
              :icon="Delete"
              @click="deleteUserFunc(scope.row)"
              >删除</el-button
            >
            <el-button
              type="primary"
              link
              :icon="Edit"
              :disabled="savingRoles.has(scope.row.ID)"
              @click="openEdit(scope.row)"
              >编辑</el-button
            >
            <el-button
              type="primary"
              link
              :icon="MagicStick"
              @click="resetPasswordFunc(scope.row)"
              >重置密码</el-button
            >
          </template>
        </el-table-column>
      </el-table>
      <div class="gva-pagination">
        <el-pagination
          :current-page="page"
          :page-size="pageSize"
          :page-sizes="[10, 30, 50, 100]"
          :total="total"
          layout="total, sizes, prev, pager, next, jumper"
          @current-change="handleCurrentChange"
          @size-change="handleSizeChange"
        />
      </div>
    </div>
    <!-- 重置密码对话框 -->
    <el-dialog
      v-model="resetPwdDialog"
      title="重置密码"
      width="500px"
      :close-on-click-modal="false"
      :close-on-press-escape="false"
    >
      <el-form :model="resetPwdInfo" ref="resetPwdForm" label-width="100px">
        <el-form-item label="用户账号">
          <el-input v-model="resetPwdInfo.userName" disabled />
        </el-form-item>
        <el-form-item label="用户昵称">
          <el-input v-model="resetPwdInfo.nickName" disabled />
        </el-form-item>
        <el-form-item label="新密码">
          <div class="flex w-full">
            <el-input class="flex-1" v-model="resetPwdInfo.password" placeholder="请输入新密码" show-password />
            <el-button type="primary" @click="generateRandomPassword" style="margin-left: 10px">
              生成随机密码
            </el-button>
          </div>
        </el-form-item>
      </el-form>
      <template #footer>
        <div class="dialog-footer">
          <el-button @click="closeResetPwdDialog">取 消</el-button>
          <el-button type="primary" @click="confirmResetPassword">确 定</el-button>
        </div>
      </template>
    </el-dialog>

    <el-drawer
      v-model="addUserDialog"
      :size="appStore.drawerSize"
      :show-close="false"
      :close-on-press-escape="false"
      :close-on-click-modal="false"
    >
      <template #header>
        <div class="flex justify-between items-center">
          <span class="text-lg">用户</span>
          <div>
            <el-button :disabled="savingUser" @click="closeAddUserDialog">取 消</el-button>
            <el-button type="primary" :loading="savingUser" @click="enterAddUserDialog"
              >确 定</el-button
            >
          </div>
        </div>
      </template>

      <el-form
        ref="userForm"
        :rules="rules"
        :model="userInfo"
        label-width="80px"
      >
        <el-form-item
          v-if="dialogFlag === 'add'"
          label="用户名"
          prop="userName"
        >
          <el-input v-model="userInfo.userName" />
        </el-form-item>
        <el-form-item v-if="dialogFlag === 'add'" label="密码" prop="password">
          <el-input v-model="userInfo.password" />
        </el-form-item>
        <el-form-item label="昵称" prop="nickName">
          <el-input v-model="userInfo.nickName" />
        </el-form-item>
        <el-form-item label="手机号" prop="phone">
          <el-input v-model="userInfo.phone" />
        </el-form-item>
        <el-form-item label="邮箱" prop="email">
          <el-input v-model="userInfo.email" />
        </el-form-item>
        <el-form-item label="用户角色" prop="authorityId">
          <el-select v-if="userInfo.pulseLinked" v-model="userInfo.authorityId" :disabled="savingUser">
            <el-option v-for="role in computeRoles" :key="role.value" v-bind="role" />
          </el-select>
          <el-cascader
            v-else
            v-model="userInfo.authorityIds"
            style="width: 100%"
            :options="authOptions"
            :show-all-levels="false"
            :props="{
              multiple: true,
              checkStrictly: true,
              label: 'authorityName',
              value: 'authorityId',
              disabled: 'disabled',
              emitPath: false
            }"
            :clearable="false"
          />
          <small v-if="!userInfo.pulseLinked && userInfo.authorityIds?.includes(9002)">
            仅选择「本地成员」后，可在用户列表单独开通自助权限。改为其他角色或多角色会撤销自助权限。
          </small>
        </el-form-item>
        <el-form-item label="启用" prop="disabled">
          <el-switch
            v-model="userInfo.enable"
            inline-prompt
            :active-value="1"
            :inactive-value="2"
          />
        </el-form-item>
        <el-form-item label="头像" label-width="80px">
          <SelectImage v-model="userInfo.headerImg" />
        </el-form-item>
      </el-form>
    </el-drawer>
  </div>
</template>

<script setup>
  import { Delete, Edit, MagicStick, Plus, Refresh, Search } from '@element-plus/icons-vue'
  import {
    getUserList,
    setUserAuthorities,
    register,
    deleteUser
  } from '@/api/user'

  import { getAuthorityList } from '@/api/authority'
  import CustomPic from '@/components/customPic/index.vue'
  import { setUserInfo, resetPassword } from '@/api/user.js'

  import { inject, nextTick, ref, watch } from 'vue'
  import RelatedInstances from '@/view/admin/RelatedInstances.vue'
  import AccountSummary from '@/view/admin/AccountSummary.vue'
  import { useAccess } from '@/view/admin/useReports'
  import GPUGrant from '@/view/instance/instance/GPUGrant.vue'
  import { taskContext } from '@/view/workbench/useTasks'
  import { ElMessage, ElMessageBox } from 'element-plus'
  import SelectImage from '@/components/selectImage/selectImage.vue'
  import { useAppStore } from "@/pinia";
  import { useUserStore } from '@/pinia/modules/user'
  import ComputeQuotaPanel from '@/view/computenode/computeNode/ComputeQuotaPanel.vue'
  import StorageQuota from '@/view/workDirectories/StorageQuota.vue'

  defineOptions({
    name: 'User'
  })

  const appStore = useAppStore()
  const userStore = useUserStore()
  const related = ref()
  const grant = ref()
  const allowed = useAccess()
  const tasks = inject(taskContext)
  const roleName = row => row.localSelfService === false ? '当前只读' :
    computeRoles.find(role => role.value === row.authorityId)?.label || row.authority?.authorityName || '角色待核对'
  const computeQuota = ref()
  const storageQuota = ref()
  const computeRoles = [
    { value: 888, label: '管理员' },
    { value: 9002, label: '自助成员' },
    { value: 9001, label: '只读成员' }
  ]
  const savingRoles = ref(new Set())

  const searchInfo = ref({
    username: '',
    nickname: '',
    phone: '',
    email: ''
  })

  const onSubmit = () => {
    page.value = 1
    getTableData()
  }

  const onReset = () => {
    searchInfo.value = {
      username: '',
      nickname: '',
      phone: '',
      email: ''
    }
    getTableData()
  }
  // 初始化相关
  const setAuthorityOptions = (AuthorityData, optionsData) => {
    AuthorityData &&
      AuthorityData.forEach((item) => {
        const name = item.authorityId === 9002 ? '本地成员' : item.authorityName
        if (item.children && item.children.length) {
          const option = {
            authorityId: item.authorityId,
            authorityName: name,
            children: []
          }
          setAuthorityOptions(item.children, option.children)
          optionsData.push(option)
        } else {
          const option = {
            authorityId: item.authorityId,
            authorityName: name
          }
          optionsData.push(option)
        }
      })
  }

  const page = ref(1)
  const total = ref(0)
  const pageSize = ref(10)
  const tableData = ref([])
  // 分页
  const handleSizeChange = (val) => {
    pageSize.value = val
    getTableData()
  }

  const handleCurrentChange = (val) => {
    page.value = val
    getTableData()
  }

  // 查询
  let latestQuery = 0
  const getTableData = async () => {
    const query = ++latestQuery
    const table = await getUserList({
      page: page.value,
      pageSize: pageSize.value,
      ...searchInfo.value
    })
    if (query !== latestQuery) return false
    if (table.code === 0) {
      tableData.value = table.data.list
      total.value = table.data.total
      page.value = table.data.page
      pageSize.value = table.data.pageSize
    }
    return table.code === 0
  }

  const confirmRole = (id, authorityId) => {
    const current = tableData.value.find(row => row.ID === id)
    if (!current) {
      ElMessage.warning('当前列表中找不到该账号，请重新查询确认角色')
      return false
    }
    if (current.authorityId === authorityId) return true
    ElMessage.error('角色变更未生效，请核对当前角色')
    return false
  }

  const changeLocalAccess = async (row) => {
    if (savingRoles.value.has(row.ID)) return
    const enable = !row.localSelfService
    const action = enable ? '开通' : '撤销'
    const impact = enable ? '重新登录后可在配额内创建和管理自己的实例。' : '账号将恢复只读，已有实例和工作目录会保留。'
    const confirmed = await ElMessageBox.confirm(
      `为 ${row.userName}（#${row.ID}）${action}自助权限？${impact}原登录会话和已登记的 SSH 公钥将失效。`,
      action + '本地自助权限',
      { confirmButtonText: '确认' + action, cancelButtonText: '取消', type: 'warning' }
    ).catch(() => false)
    if (!confirmed) return
    savingRoles.value.add(row.ID)
    try {
      const res = await setUserAuthorities({ ID: row.ID, localSelfService: enable })
      const refreshed = await getTableData()
      if (res.code !== 0) return
      if (!refreshed || tableData.value.find(item => item.ID === row.ID)?.localSelfService !== enable) {
        ElMessage.warning('无法确认自助权限，请刷新列表核对')
        return
      }
      ElMessage.success('已' + action + '自助权限')
    } finally {
      savingRoles.value.delete(row.ID)
    }
  }

  const changeComputeRole = async (row, authorityId) => {
    if (row.authorityId === authorityId || savingRoles.value.has(row.ID)) return
    savingRoles.value.add(row.ID)
    try {
      const res = await setUserAuthorities({ ID: row.ID, authorityIds: [authorityId] })
      const refreshed = await getTableData()
      if (res.code === 0 && refreshed && confirmRole(row.ID, authorityId)) {
        ElMessage.success('角色设置成功')
      }
    } finally {
      savingRoles.value.delete(row.ID)
    }
  }

  watch(
    () => tableData.value,
    () => {
      setAuthorityIds()
    }
  )

  const authOptions = ref([])
  const setOptions = (authData) => {
    authOptions.value = []
    setAuthorityOptions(authData, authOptions.value)
  }

  const initPage = async () => {
    getTableData()
    const res = await getAuthorityList()
    setOptions(res.data)
  }

  initPage()

  // 重置密码对话框相关
  const resetPwdDialog = ref(false)
  const resetPwdForm = ref(null)
  const resetPwdInfo = ref({
    ID: '',
    userName: '',
    nickName: '',
    password: ''
  })

  // 生成随机密码
  const generateRandomPassword = () => {
    const password = Array.from(crypto.getRandomValues(new Uint8Array(18)), (byte) => String.fromCharCode(byte)).join('')
    const encodedPassword = btoa(password).replaceAll('+', '-').replaceAll('/', '_')
    resetPwdInfo.value.password = encodedPassword
    // 复制到剪贴板
    navigator.clipboard.writeText(password).then(() => {
      ElMessage({
        type: 'success',
        message: '密码已复制到剪贴板'
      })
    }).catch(() => {
      ElMessage({
        type: 'error',
        message: '复制失败，请手动复制'
      })
    })
  }

  // 打开重置密码对话框
  const resetPasswordFunc = (row) => {
    resetPwdInfo.value.ID = row.ID
    resetPwdInfo.value.userName = row.userName
    resetPwdInfo.value.nickName = row.nickName
    resetPwdInfo.value.password = ''
    resetPwdDialog.value = true
  }

  // 确认重置密码
  const confirmResetPassword = async () => {
    if (!resetPwdInfo.value.password) {
      ElMessage({
        type: 'warning',
        message: '请输入或生成密码'
      })
      return
    }

    const res = await resetPassword({
      ID: resetPwdInfo.value.ID,
      password: resetPwdInfo.value.password
    })

    if (res.code === 0) {
      ElMessage({
        type: 'success',
        message: res.msg || '密码重置成功'
      })
      resetPwdDialog.value = false
    } else {
      ElMessage({
        type: 'error',
        message: res.msg || '密码重置失败'
      })
    }
  }

  // 关闭重置密码对话框
  const closeResetPwdDialog = () => {
    resetPwdInfo.value.password = ''
    resetPwdDialog.value = false
  }
  const setAuthorityIds = () => {
    tableData.value &&
      tableData.value.forEach((user) => {
        user.authorityIds =
          user.authorities &&
          user.authorities.map((i) => {
            return i.authorityId
          })
      })
  }

  const deleteUserFunc = async (row) => {
    ElMessageBox.confirm('确定要删除吗?', '提示', {
      confirmButtonText: '确定',
      cancelButtonText: '取消',
      type: 'warning'
    }).then(async () => {
      const res = await deleteUser({ id: row.ID })
      if (res.code === 0) {
        ElMessage.success('删除成功')
        await getTableData()
      }
    })
  }

  // 弹窗相关
  const newUser = () => ({
    userName: '',
    password: '',
    nickName: '',
    headerImg: '',
    authorityId: '',
    authorityIds: [],
    enable: 1
  })
  const userInfo = ref(newUser())
  const originalRole = ref()
  const originalEnable = ref()
  const savingUser = ref(false)

  const userProfile = (user, previousEnable) => {
    if (!user.pulseLinked) return { ...user }
    const { ID, nickName, phone, email, headerImg, enable } = user
    const profile = { ID, nickName, phone, email, headerImg }
    if (enable !== previousEnable) profile.enable = enable
    return profile
  }

  const rules = ref({
    userName: [
      { required: true, message: '请输入用户名', trigger: 'blur' },
      { min: 5, message: '最低5位字符', trigger: 'blur' }
    ],
    password: [
      { required: true, message: '请输入用户密码', trigger: 'blur' },
      { min: 6, message: '最低6位字符', trigger: 'blur' }
    ],
    nickName: [{ required: true, message: '请输入用户昵称', trigger: 'blur' }],
    phone: [
      {
        pattern: /^1([38][0-9]|4[014-9]|[59][0-35-9]|6[2567]|7[0-8])\d{8}$/,
        message: '请输入合法手机号',
        trigger: 'blur'
      }
    ],
    email: [
      {
        pattern: /^([0-9A-Za-z\-_.]+)@([0-9a-z]+\.[a-z]{2,3}(\.[a-z]{2})?)$/g,
        message: '请输入正确的邮箱',
        trigger: 'blur'
      }
    ],
    authorityId: [
      { required: true, message: '请选择用户角色', trigger: 'blur' }
    ]
  })
  const userForm = ref(null)
  const enterAddUserDialog = async () => {
    if (savingUser.value) return
    const user = userInfo.value
    if (!user.pulseLinked) user.authorityId = user.authorityIds[0]
    savingUser.value = true
    try {
      if (!await userForm.value.validate().catch(() => false)) return
      const req = userProfile(user, originalEnable.value)
      if (user.pulseLinked && user.authorityId !== originalRole.value) {
        req.authorityIds = [user.authorityId]
      }
      const adding = dialogFlag.value === 'add'
      const res = adding ? await register(req) : await setUserInfo(req)
      if (res.code === 0) {
        closeAddUserDialog()
        if (!await getTableData()) return
        if (user.pulseLinked && req.authorityIds && !confirmRole(req.ID, req.authorityIds[0])) return
        ElMessage.success(adding ? '创建成功' : '编辑成功')
      } else if (user.pulseLinked) {
        user.authorityId = originalRole.value
        if (await getTableData()) {
          const current = tableData.value.find(row => row.ID === user.ID)
          if (current) {
            originalRole.value = current.authorityId
            user.authorityId = current.authorityId
          }
        }
      }
    } finally {
      savingUser.value = false
    }
  }

  const addUserDialog = ref(false)
  const closeAddUserDialog = () => {
    userForm.value.resetFields()
    userInfo.value.headerImg = ''
    userInfo.value.authorityIds = []
    addUserDialog.value = false
  }

  const dialogFlag = ref('add')

  const addUser = () => {
    dialogFlag.value = 'add'
    userInfo.value = newUser()
    addUserDialog.value = true
  }

  const tempAuth = {}
  const changeAuthority = async (row, flag, removeAuth) => {
    if (flag) {
      if (!removeAuth) {
        tempAuth[row.ID] = [...row.authorityIds]
      }
      return
    }
    await nextTick()
    const res = await setUserAuthorities({
      ID: row.ID,
      authorityIds: row.authorityIds
    })
    if (res.code === 0) {
      await getTableData()
      ElMessage({ type: 'success', message: '角色设置成功' })
    } else {
      if (!removeAuth) {
        row.authorityIds = [...tempAuth[row.ID]]
        delete tempAuth[row.ID]
      } else {
        row.authorityIds = [removeAuth, ...row.authorityIds]
      }
    }
  }

  const openEdit = (row) => {
    dialogFlag.value = 'edit'
    originalRole.value = row.authorityId
    originalEnable.value = row.enable
    userInfo.value = JSON.parse(JSON.stringify(row))
    addUserDialog.value = true
  }

  const savingEnable = ref(new Set())
  const switchEnable = async (row, enable) => {
    if (savingEnable.value.has(row.ID)) return
    savingEnable.value.add(row.ID)
    try {
      const res = await setUserInfo(userProfile({ ...row, enable }, row.enable))
      if (res.code === 0) {
        row.enable = enable
        ElMessage.success(enable === 2 ? '禁用成功' : '启用成功')
      }
      await getTableData()
    } finally {
      savingEnable.value.delete(row.ID)
    }
  }
</script>

<style lang="scss">
  .local-member-access {
    display: flex;
    align-items: center;
    gap: 12px;
    margin-top: 5px;
  }
  .header-img-box {
    @apply w-52 h-52 border border-solid border-gray-300 rounded-xl flex justify-center items-center cursor-pointer;
  }
</style>
