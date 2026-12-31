
<template>
  <EnvironmentInventory v-if="inventoryOpen" :key="userStore.userInfo.ID" @back="router.replace({ path: route.path, query: { ...route.query, inventory: undefined } })" />
  <div v-show="!inventoryOpen">
    <header class="environment-header">
      <h1 class="medai-page-title">{{ personalView ? '开发环境' : '实例管理' }}</h1>
      <div>
        <el-button v-if="userStore.canUsePersonalTools" @click="router.push({ path: route.path, query: { ...route.query, inventory: '1' } })">环境管理</el-button>
        <el-button v-if="userStore.canCreateInstances" type="primary" :icon="Plus" @click="openCreateDialog">新建实例</el-button>
      </div>
    </header>
    <el-tabs class="page-tabs" v-if="userStore.isAdmin" v-model="instanceScope">
      <el-tab-pane label="我的实例" name="mine" />
      <el-tab-pane label="全部实例" name="all" />
    </el-tabs>
    <div class="environment-bar">
      <div v-if="personalView" class="status-filters">
        <small v-if="total > tableData.length">本页</small>
        <div class="medai-segments" role="group" aria-label="按运行状态筛选">
          <button v-for="item in statusOptions" :key="item.id" type="button"
            :aria-pressed="statusFilter === item.id" @click="statusFilter = item.id">
            {{ item.name }} {{ item.count }}
          </button>
        </div>
      </div>
      <ActionMenu label="资源与工具">
        <el-button v-if="personalView" @click="filters = !filters">{{ filters ? '收起筛选' : '筛选' }}</el-button>
        <el-button :icon="RefreshRight" @click="refreshUsage">刷新用量</el-button>
        <el-button v-if="personalView && userStore.canManageInstances" @click="quotaOpen = true">账号总额度</el-button>
        <ExperimentArchive v-if="userStore.canUsePersonalTools" :key="userStore.userInfo.ID" />
        <el-button v-if="userStore.canCreateInstances" @click="snapshots.list()">我的快照</el-button>
        <template v-if="userStore.canCreateInstances || userStore.canManageInstances">
          <GPUQueue ref="gpuQueue" :rows="ownInstances" @refresh="getTableData" />
          <GPUGrant ref="grant" @changed="tasks.refresh" />
          <GPUUsage />
          <MyGPUs v-if="sharing?.contributor" :report="sharing" @refresh="refreshSharing" />
        </template>
        <el-button v-if="canManageSSH" @click="sshKeysOpen = true">个人 SSH 公钥</el-button>
        <el-button v-if="personalView && userStore.isAdmin" @click="batchMode = !batchMode">
          {{ batchMode ? '退出批量选择' : '批量选择' }}
        </el-button>
      </ActionMenu>
    </div>
    <el-dialog v-if="userStore.canManageInstances && personalView" v-model="quotaOpen" title="账号总额度" width="min(680px, 94vw)">
      <section aria-label="账号总额度" class="account">
        <ComputeUsage v-if="account?.limit || (userStore.isAdmin && account)" :account="account" :has-g-p-u="true" />
        <p v-else>暂时无法核对额度，请刷新用量或联系管理员。</p>
        <p v-if="account?.available?.gpu === 0">账号暂无剩余显卡额度。可释放闲置显卡，或通过「多卡额度」申请限时授权。</p>
      </section>
    </el-dialog>
    <TrainingResult v-if="userStore.canUsePersonalTools && route.query.training" :key="userStore.userInfo.ID" />
    <IdleActivity v-if="userStore.canUsePersonalTools" :key="instanceScope" :admin="allInstances" />
    <div v-show="!personalView || filters" class="gva-search-box">
      <el-form ref="elSearchFormRef" :inline="true" :model="searchInfo" class="demo-form-inline" @keyup.enter="onSubmit">
        <el-form-item label="实例名称" prop="name">
          <el-input v-model.trim="searchInfo.name" placeholder="搜索实例名称" clearable />
        </el-form-item>
        <template v-if="userStore.isAdmin">
          <el-form-item v-if="allInstances" label="用户" prop="userId">
            <el-select v-model="searchInfo.userId" filterable clearable placeholder="请选择用户">
              <el-option v-for="item in dataSource.userId" :key="item.value" :label="item.label" :value="item.value" />
            </el-select>
          </el-form-item>
          <el-form-item label="容器状态" prop="containerStatus">
            <el-input v-model="searchInfo.containerStatus" placeholder="搜索状态" clearable />
          </el-form-item>
          <template v-if="showAllQuery">
            <el-form-item label="创建日期" prop="createdAtRange">
              <el-date-picker v-model="searchInfo.createdAtRange" type="datetimerange" range-separator="至"
                start-placeholder="开始时间（含）" end-placeholder="结束时间（不含）" />
            </el-form-item>
            <el-form-item label="镜像" prop="imageId">
              <el-select v-model="searchInfo.imageId" filterable clearable placeholder="请选择镜像">
                <el-option v-for="item in dataSource.imageId" :key="item.value" :label="item.label" :value="item.value" />
              </el-select>
            </el-form-item>
            <el-form-item label="产品规格" prop="specId">
              <el-select v-model="searchInfo.specId" filterable clearable placeholder="请选择产品规格">
                <el-option v-for="item in dataSource.specId" :key="item.value" :label="item.label" :value="item.value" />
              </el-select>
            </el-form-item>
            <el-form-item label="算力节点" prop="nodeId">
              <el-select v-model="searchInfo.nodeId" filterable clearable placeholder="请选择算力节点">
                <el-option v-for="item in searchDataSource.nodeId" :key="item.value" :label="item.label" :value="item.value" />
              </el-select>
            </el-form-item>
            <el-form-item label="容器 ID" prop="containerId">
              <el-input v-model="searchInfo.containerId" placeholder="搜索容器 ID" clearable />
            </el-form-item>
          </template>
        </template>
        <el-form-item>
          <el-button type="primary" :icon="Search" @click="onSubmit">查询</el-button>
          <el-button :icon="Refresh" @click="onReset">重置</el-button>
          <el-button v-if="userStore.isAdmin" link type="primary" :icon="showAllQuery ? ArrowUp : ArrowDown"
            @click="showAllQuery = !showAllQuery">{{ showAllQuery ? '收起' : '展开' }}</el-button>
        </el-form-item>
      </el-form>
    </div>
    <div :class="{ 'gva-table-box': !personalView }">
      <div v-if="userStore.isAdmin && (!personalView || batchMode)" class="gva-btn-list">
        <el-button :icon="Delete" :disabled="!multipleSelection.length" @click="onDelete">删除</el-button>
        <el-button v-if="personalView" @click="batchMode = false">退出批量选择</el-button>
      </div>
      <template v-if="personalView">
        <div v-if="filteredRows.length" role="table" aria-label="开发环境" class="environments">
          <article v-for="row in filteredRows" :key="row.ID" class="medai-card environment" role="row">
            <div role="cell" class="environment-body">
              <el-checkbox v-if="userStore.isAdmin && batchMode" v-model="selectedIds" :value="row.ID"
                :disabled="!canControl(row)" :aria-label="'选择 ' + row.name">选择</el-checkbox>
              <EnvironmentResources :row="row" :directory="directoryFor(row)" :limit-gi-b="workspaceLimit"
                :image="filterDataSource(dataSource.imageId, row.imageId) || '镜像待核对'"
                @details="getDetails(row)" />
              <div class="environment-actions">
                <EnvironmentTools :row="row" @refresh="getTableData" @files="workspaceInstance = $event" @terminal="openTerminalDialog"
                  @logs="openLogsDialog" @ssh="showSshConnectionInfo">
                  <template #power>
                    <template v-if="canControl(row)">
                      <el-button v-if="row.containerStatus === 'running'" @click="handleStopContainer(row)">停止</el-button>
                      <el-button v-else type="primary" :disabled="!row.containerId" :icon="VideoPlay" @click="handleStartContainer(row)">启动</el-button>
                    </template>
                  </template>
                  <template #details><el-button @click="getDetails(row)">查看</el-button></template>
                  <template v-if="canControl(row)">
                    <template v-if="row.containerId">
                      <el-button @click="grant.open(row.ID)">申请双卡</el-button>
                      <ShutdownPlan v-if="['running', 'unknown'].includes(row.containerStatus)" :row="row" />
                    </template>
                    <el-button :disabled="!row.containerId" @click="handleRestartContainer(row)">重启</el-button>
                    <el-button v-if="canSave(row)" @click="snapshots.open(row)">保存环境</el-button>
                    <el-button link type="danger" @click="deleteRow(row)">删除</el-button>
                  </template>
                </EnvironmentTools>
              </div>
            </div>
          </article>
        </div>
        <div v-else-if="listFailed" class="list-message" role="alert">
          暂时无法读取实例列表
          <el-button link type="primary" @click="getTableData">重试</el-button>
        </div>
        <el-empty v-else-if="listLoaded" :description="total ? '本页没有符合条件的实例' : '暂无实例'" />
        <p v-else class="list-message" role="status">正在读取实例…</p>
      </template>
      <el-table v-else :key="instanceScope" ref="multipleTable" style="width: 100%" tooltip-effect="dark"
        :data="tableData" row-key="ID" @selection-change="handleSelectionChange">
        <el-table-column v-if="userStore.canManageInstances" :selectable="canControl" type="selection" :width="55" />
        <el-table-column sortable align="left" label="日期" prop="CreatedAt" width="180">
            <template #default="scope">{{ formatDate(scope.row.CreatedAt) }}</template>
        </el-table-column>
        
        <el-table-column align="left" label="实例名称" prop="name" width="120" />

        <el-table-column v-if="userStore.isAdmin" align="left" label="创建用户" prop="userName" width="120">
          <template #default="scope">
            <span>{{ scope.row.userName || '-' }}</span>
          </template>
        </el-table-column>

            <el-table-column align="left" label="镜像" prop="imageId" width="180">
    <template #default="scope">
        <span>{{ filterDataSource(dataSource.imageId,scope.row.imageId) }}</span>
    </template>
</el-table-column>
            <el-table-column align="left" label="产品规格" prop="specId" min-width="170">
    <template #default="scope">
        <span>{{ scope.row.spec?.name || getSpecName(scope.row.specId) }}</span>
        <small v-if="scope.row.specMode === 'custom' && scope.row.customSpecName && scope.row.spec" class="spec-summary">
          {{ scope.row.spec.cpuCores }}核 / {{ scope.row.spec.memoryGb }}GB 内存
          <template v-if="scope.row.spec.gpuCount"> / {{ scope.row.spec.gpuModel || 'GPU' }} × {{ scope.row.spec.gpuCount }}</template>
        </small>
    </template>
</el-table-column>
            <el-table-column align="left" label="算力节点" prop="nodeId" width="120">
    <template #default="scope">
        <span>{{ filterDataSource(searchDataSource.nodeId,scope.row.nodeId) }}</span>
    </template>
</el-table-column>
            <!-- <el-table-column align="left" label="容器" prop="containerId" width="150" show-overflow-tooltip>
    <template #default="scope">
        <span class="container-id">{{ scope.row.containerId ? scope.row.containerId.substring(0, 12) : '-' }}</span>
    </template>
</el-table-column> -->



            <el-table-column align="left" label="状态" prop="containerStatus" width="100">
              <template #default="scope">
                <el-tag :type="getStatusType(scope.row.containerStatus)" size="small">
                  {{ scope.row.containerStatus || '-' }}
                </el-tag>
              </template>
            </el-table-column>

            <!-- <el-table-column align="left" label="备注" prop="remark" width="120" /> -->

        <el-table-column align="left" label="详情" :fixed="userStore.isSelfServiceMember ? false : 'right'" :min-width="userStore.isAdmin || userStore.isMember ? 208 : 124">
            <template #default="scope">
            <el-button type="primary" link class="table-button" @click="getDetails(scope.row)"><el-icon style="margin-right: 5px"><InfoFilled /></el-icon>查看</el-button>
            <el-button type="primary" link class="table-button" :disabled="!scope.row.hasWorkspace"
              :title="scope.row.hasWorkspace ? '打开 /data 工作区' : '此实例没有可访问的本地工作区'"
              @click="workspaceInstance = scope.row"><el-icon><Folder /></el-icon>文件</el-button>
            <el-button 
              type="success" 
              link 
              class="table-button" 
              v-if="canShowSshConnection(scope.row)"
              @click="showSshConnectionInfo(scope.row)"
            ><el-icon style="margin-right: 3px"><Connection /></el-icon>SSH连接</el-button>
            </template>
        </el-table-column>
        <el-table-column v-if="userStore.canManageInstances || userStore.isSelfServiceMember" align="left" label="操作" :fixed="userStore.isAdmin ? 'right' : false" :min-width="userStore.canManageInstances ? 350 : 130">
            <template #default="scope">
            <template v-if="canControl(scope.row)">
            <el-button 
              type="success" 
              link 
              class="table-button" 
              :disabled="scope.row.containerStatus === 'running' || !scope.row.containerId"
              @click="handleStartContainer(scope.row)"
            ><el-icon style="margin-right: 3px"><VideoPlay /></el-icon>启动</el-button>
            <el-button 
              type="warning" 
              link 
              class="table-button" 
              :disabled="scope.row.containerStatus !== 'running'"
              @click="handleStopContainer(scope.row)"
            ><el-icon style="margin-right: 3px"><VideoPause /></el-icon>停止</el-button>
            <el-button 
              type="primary" 
              link 
              class="table-button" 
              :disabled="!scope.row.containerId"
              @click="handleRestartContainer(scope.row)"
            ><el-icon style="margin-right: 3px"><RefreshRight /></el-icon>重启</el-button>
            </template>
            <el-button v-if="canInspectContainer(scope.row)" type="info" link class="table-button" :disabled="!scope.row.containerId" @click="openLogsDialog(scope.row)"
            ><el-icon style="margin-right: 3px"><Document /></el-icon>日志</el-button>
            <el-button 
              v-if="canInspectContainer(scope.row)"
              type="primary" 
              link 
              class="table-button" 
              :disabled="!scope.row.containerId || scope.row.containerStatus !== 'running'"
              @click="openTerminalDialog(scope.row)"
            ><el-icon style="margin-right: 3px"><Monitor /></el-icon>终端</el-button>
            <template v-if="canControl(scope.row) && scope.row.containerId">
              <SwitchSpec :row="scope.row" @refresh="getTableData" />
            </template>
            <el-button v-if="canSave(scope.row)" type="primary" link @click="snapshots.open(scope.row)">保存环境</el-button>
            <el-button v-if="canControl(scope.row)" type="danger" link :icon="Delete" @click="deleteRow(scope.row)">删除</el-button>
            </template>
        </el-table-column>
        </el-table>
        <div v-if="!personalView || total > 10" class="gva-pagination">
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

    <el-dialog :model-value="Boolean(workspaceInstance)" :title="workspaceInstance ? '文件 · ' + workspaceInstance.name : '文件'"
      width="min(1220px, 96vw)" align-center destroy-on-close :close-on-click-modal="false" :before-close="closeWorkspace">
      <FileManager v-if="workspaceInstance" ref="workspaceManager" :key="workspaceInstance.ID" :instance-id="workspaceInstance.ID" :writable="userStore.isAdmin || (userStore.isSelfServiceMember && workspaceInstance.userId === userStore.userInfo.ID)" />
    </el-dialog>

    <LaunchInstance v-if="launchRow" :row="launchRow" :queue="Boolean(canQueueLaunch)"
      :model="launchRow.spec.gpuModel || gpuNodes.find(n => n.id === launchRow.nodeId)?.model"
      @close="launchRow = null" @queue="count => gpuQueue.open(null, launchRow, count)" @refresh="refreshAfterTransition" />
    <GPUPower ref="power" @refresh="refreshAfterTransition" />
    <EnvironmentSnapshots v-if="userStore.canCreateInstances" ref="snapshots" @restore="restoreSnapshot" />
    <!-- 新建实例 -->
    <el-dialog 
      v-if="userStore.canCreateInstances"
      v-model="createDialogVisible" 
      title="新建实例"
      width="min(1200px, 96vw)"
      top="5vh"
      :close-on-click-modal="false"
      destroy-on-close
      class="create-instance-dialog"
    >
      <div class="create-instance-content">
        <el-alert v-if="restoreSource" :closable="false" :title="'来自 ' + restoreSource.source + ' 的环境快照 · 仅恢复到新实例'" />
        <!-- 步骤1: 选择镜像 -->
        <div class="step-section">
          <div class="step-header">
            <el-icon class="step-icon" :class="{ 'completed': createForm.imageId }"><CircleCheck /></el-icon>
            <span class="step-title">选择镜像</span>
          </div>
          <div class="step-content">
            <el-select 
              v-model="createForm.imageId"
              :disabled="!!restoreSource"
              placeholder="请选择镜像" 
              filterable 
              style="width: 100%"
              size="large"
              @change="onImageChange"
            >
              <el-option 
                v-for="item in (restoreSource && selectedImage ? [selectedImage] : dataSource.imageId)"
                :key="item.value" 
                :label="item.label" 
                :value="item.value" 
              />
            </el-select>
            <ImageVerification v-if="selectedImage" :image="selectedImage" />
          </div>
        </div>

        <!-- 配置规格 -->
        <div class="step-section">
          <div class="step-header">
            <el-icon class="step-icon" :class="{ completed: nodeQuery }"><CircleCheck /></el-icon>
            <span class="step-title">选择配置规格</span>
          </div>
          <div class="step-content">
            <div v-if="!createForm.imageId" class="empty-tip">
              <el-icon><Warning /></el-icon>
              <span>请先选择镜像</span>
            </div>
            <template v-else>
              <p v-if="userStore.isSelfServiceMember && !diskPolicy.configured" class="form-tip">请联系管理员配置个人系统盘额度。</p>
              <p v-if="diskPolicy.configured" class="form-tip">系统盘累计上限 {{ diskPolicy.limitGiB }} GiB，剩余 {{ diskPolicy.remainingGiB }} GiB，停止后继续预留。请选择正容量规格。</p>
              <p v-if="diskPolicy.accountReason" class="form-tip">{{ diskPolicy.accountReason }}</p>
              <p v-if="diskPolicy.reason" class="form-tip">{{ diskPolicy.reason }}</p>
              <el-radio-group v-model="specMode" class="spec-mode" @change="onSpecModeChange">
                <el-radio-button value="custom">自定义规格</el-radio-button>
                <el-radio-button value="preset">预设规格</el-radio-button>
              </el-radio-group>
              <div v-if="specMode === 'preset'" class="spec-cards">
                <div
                  v-for="spec in filteredSpecs"
                  :key="spec.value"
                  class="spec-card"
                  :class="{ 'selected': createForm.specId === spec.value }"
                  @click="selectSpec(spec)"
                >
                  <div class="spec-card-header">
                    <el-icon class="gpu-icon"><Cpu /></el-icon>
                    <span class="spec-name">{{ spec.name }}</span>
                  </div>
                  <div class="spec-card-body">
                    <div class="spec-info">
                      <span class="spec-gpu">{{ spec.gpu_count ? (spec.gpu_model || 'GPU') + ' × ' + spec.gpu_count : 'CPU' }}</span>
                    </div>
                    <div class="spec-details">
                      <span v-if="spec.cpu_cores">CPU: {{ spec.cpu_cores }}核</span>
                      <span v-if="spec.memory_gb">内存: {{ spec.memory_gb }}GB</span>
                      <span v-if="spec.memory_capacity">显存: {{ spec.memory_capacity }}GB</span>
                      <span v-if="spec.system_disk_gb">系统盘: {{ spec.system_disk_gb }}GiB</span>
                      <span v-if="spec.data_disk_gb">数据盘: {{ spec.data_disk_gb }}GB</span>
                    </div>
                    <span v-if="diskUnavailable(spec)" class="form-tip">
                      当前节点无法应用此规格的磁盘配额
                    </span>
                  </div>
                </div>
              </div>
              <ResourcePicker v-if="specMode === 'custom'" v-model:cpu="customSpec.cpuCores"
                v-model:memory="customSpec.memoryGb" v-model:cards="createCards"
                :node-id="pickerNodeId" :model="gpuNodes.find(n => n.id === pickerNodeId)?.model" :disabled="btnLoading" />
              <el-form v-if="specMode === 'custom'" label-position="top" class="custom-spec-fields">
                <template v-if="createCards.length">
                  <el-form-item label="GPU 型号">
                    <el-select v-model="customSpec.gpuModel" placeholder="任意型号" clearable>
                      <el-option v-for="model in gpuModels" :key="model" :label="model" :value="model" />
                    </el-select>
                  </el-form-item>
                  <el-form-item label="单卡显存 (GB)">
                    <el-input-number v-model="customSpec.memoryCapacity" :min="0" :precision="0" />
                  </el-form-item>
                  <el-form-item label="显存切分">
                    <el-switch v-model="customSpec.supportMemorySplit" :disabled="!selectedImage?.supportMemorySplit" aria-label="显存切分" />
                    <span v-if="!selectedImage?.supportMemorySplit" class="form-tip">所选镜像不支持显存切分</span>
                    <span v-else-if="customSpec.supportMemorySplit && !customSpec.memoryCapacity" class="form-tip">请填写单卡显存</span>
                  </el-form-item>
                </template>
                <el-form-item label="系统盘 (GiB)">
                  <el-input-number v-model="customSpec.systemDiskGb" :min="0" :precision="0" :disabled="!systemDiskQuota" />
                  <span class="form-tip">{{ diskPolicy.configured ? '系统盘与 /data 分开计量' : '0 表示未设置硬限制' }}</span>
                </el-form-item>
                <el-form-item label="数据盘">
                  <span class="form-tip">使用共享工作区空间</span>
                </el-form-item>
                <el-form-item label="规格名称（可选）">
                  <el-input v-model="customSpec.name" placeholder="按配置自动命名" maxlength="255" />
                </el-form-item>
              </el-form>
            </template>
          </div>
        </div>

        <p v-if="selectedNode && sharing?.managed && !sharing.contributor && requestedAmounts.gpu && !nodesLoading">
          公共卡 {{ selectedNode.publicGPUs }} 张 · 借用贡献卡 {{ selectedNode.borrowedGPUs }} 张
        </p>
        <GPUChooser v-if="specMode === 'preset'" v-model="createForm.gpuChoices" v-model:allow-borrow="createForm.allowBorrow"
          :node-id="createForm.nodeId" :count="requestedAmounts.gpu" :disabled="btnLoading || nodesLoading" />
        <section v-if="nodeQuery && personalQuota" class="step-section" aria-label="个人计算配额">
          <strong>本次申请与个人计算配额</strong>
          <ComputeUsage :account="personalQuota" :has-g-p-u="Boolean(gpuNodes.length)" :request="requestedAmounts" />
        </section>

        <!-- 步骤3: 选择节点 -->
        <div class="step-section">
          <div class="step-header">
            <el-icon class="step-icon" :class="{ 'completed': createForm.nodeId }"><CircleCheck /></el-icon>
            <span class="step-title">{{ !nodesLoading && availableNodes.length > 1 ? '选择主机' : '运行主机' }}</span>
            <el-button 
              v-if="nodeQuery"
              size="small" 
              @click="refreshNodes" 
              :loading="nodesLoading"
              style="margin-left: auto;"
            >
              刷新
            </el-button>
          </div>
          <div class="step-content">
            <div v-if="!nodeQuery" class="empty-tip">
              <el-icon><Warning /></el-icon>
              <span>{{ specMode === 'custom' ? '请完成自定义规格' : '请先选择预设规格' }}</span>
            </div>
            <div v-else-if="nodesLoading" class="loading-tip">
              <el-icon class="is-loading"><Loading /></el-icon>
              <span>正在查询可用节点...</span>
            </div>
            <div v-else-if="availableNodes.length === 0" class="empty-tip">
              <el-icon><Warning /></el-icon>
              <span>{{ nodesError || '暂无满足条件的可用节点，请调整规格或释放资源后刷新' }}</span>
            </div>
            <div v-else-if="onlyNode" class="space-y-2">
              <div class="flex flex-wrap items-center gap-2">
                <el-tag type="success">已自动选择</el-tag>
                <strong class="break-all">{{ onlyNode.name }}</strong>
                <span v-if="onlyNode.region">{{ onlyNode.region }}</span>
              </div>
              <p class="text-sm leading-relaxed">
                可分配资源 · CPU {{ onlyNode.availableCpu }} 核 · 内存 {{ onlyNode.availableMemory }} GiB
                <template v-if="onlyNode.gpuName"> · {{ onlyNode.gpuName }} × {{ onlyNode.availableGpu }} · 单卡显存 {{ onlyNode.memoryCapacity }} GB</template>
                · 系统盘 {{ onlyNode.availableSystemDisk }} GiB
                <template v-if="onlyNode.availableDataDisk"> · 数据盘 {{ onlyNode.availableDataDisk }} GB</template>
              </p>
            </div>
            <el-table
              v-else
              :data="availableNodes" 
              style="width: 100%"
              highlight-current-row
              @current-change="selectNode"
              :row-class-name="getRowClassName"
            >
              <el-table-column prop="name" label="节点可分配量" width="120" />
              <el-table-column v-if="gpuNodes.length" prop="gpuName" label="GPU型号" width="120" />
              <el-table-column v-if="gpuNodes.length" label="GPU数量" width="120">
                <template #default="scope">
                  <span class="available-count">{{ scope.row.availableGpu }}</span>
                </template>
              </el-table-column>
              <el-table-column label="CPU" width="110">
                <template #default="scope">
                  {{ scope.row.availableCpu }} 核
                </template>
              </el-table-column>
              <el-table-column label="内存" width="100">
                <template #default="scope">
                  {{ scope.row.availableMemory }} GiB
                </template>
              </el-table-column>
              <el-table-column v-if="gpuNodes.length" label="单卡可用显存" width="120">
                <template #default="scope">
                  {{ scope.row.memoryCapacity || 0 }}GB
                </template>
              </el-table-column>
              <el-table-column label="系统盘" width="100">
                <template #default="scope">
                  {{ scope.row.availableSystemDisk }}GiB
                </template>
              </el-table-column>

              <el-table-column label="数据盘" width="100">
                <template #default="scope">
                  {{ scope.row.availableDataDisk }}GB
                </template>
              </el-table-column>

              <el-table-column prop="region" label="区域" width="100" />
            </el-table>
          </div>
        </div>

        <div class="step-section">
          <div class="step-header"><span class="step-title">工作目录（/data）</span></div>
          <div class="step-content">
            <el-select v-model="directoryId" aria-label="工作目录" :disabled="!createForm.nodeId"
              :loading="directoriesLoading" style="width: 100%">
              <el-option :value="0" label="新建工作目录" />
              <el-option v-for="dir in idleDirectories" :key="dir.ID" :value="dir.ID"
                :label="dir.name + '（#' + dir.ID + '）'" />
            </el-select>
            <p v-if="directoryError" role="alert">无法加载闲置目录，请重新打开创建窗口或新建工作目录。</p>
            <p v-else>可复用本人在所选节点的闲置目录。停止实例仍占用目录，删除实例后才可复用。</p>
          </div>
        </div>

        <div class="step-section">
          <div class="step-header">
            <el-icon class="step-icon" :class="{ completed: createForm.mountedDatasets.length }"><CircleCheck /></el-icon>
            <span class="step-title">挂载数据集（可选）</span>
          </div>
          <div class="step-content">
            <DatasetMountPicker v-if="createDialogVisible" ref="datasetPicker" v-model="createForm.mountedDatasets" />
          </div>
        </div>

        <div class="step-section">
          <div class="step-header">
            <el-icon class="step-icon" :class="{ completed: createForm.modelVersionIds.length }"><CircleCheck /></el-icon>
            <span class="step-title">挂载模型（可选）</span>
          </div>
          <div class="step-content">
            <ModelMountPicker v-if="createDialogVisible" ref="modelPicker" v-model="createForm.modelVersionIds" />
          </div>
        </div>

        <!-- 实例信息 -->
        <div class="step-section">
          <div class="step-header">
            <el-icon class="step-icon" :class="{ 'completed': createForm.name }"><CircleCheck /></el-icon>
            <span class="step-title">实例信息</span>
          </div>
          <div class="step-content">
            <el-form :model="createForm" :rules="createFormRules" ref="createFormRef" label-width="80px">
              <el-form-item label="实例名称" prop="name" required>
                <el-input 
                  v-model="createForm.name" 
                  placeholder="请输入实例名称（不支持中文）" 
                  @input="handleNameInput"
                  maxlength="50"
                />
                <div class="form-tip">提示：实例名称仅支持字母、数字、横线和下划线，不支持中文</div>
              </el-form-item>
              <el-form-item label="备注">
                <el-input v-model="createForm.remark" type="textarea" placeholder="请输入备注" :rows="2" />
              </el-form-item>
              <el-form-item v-if="createForm.sshAuthMode !== 'key'" label="容器 SSH 密码" prop="sshPassword">
                <SshPasswordField v-model="createForm.sshPassword" />
              </el-form-item>
              <el-form-item>
                <SshAuthMode v-model="createForm.sshAuthMode">
                  <SshKeys v-if="canManageSSH && createForm.sshAuthMode !== 'password'" class="border-t pt-3" />
                </SshAuthMode>
              </el-form-item>
            </el-form>
          </div>
        </div>
      </div>

      <template #footer>
        <p v-if="creationError" role="alert" class="creation-error">{{ creationError }}</p>
        <div class="dialog-footer">
          <div class="actions">
            <el-button @click="createDialogVisible = false">取消</el-button>
            <el-button 
              type="primary" 
              @click="submitCreate" 
              :loading="btnLoading"
              :disabled="!canSubmit"
            >
              {{ specMode === 'custom' && createForm.allowBorrow ? '同意借用并创建实例' : '创建实例' }}
            </el-button>
          </div>
        </div>
      </template>
    </el-dialog>

    <template v-if="canManageSSH">
      <el-dialog v-model="sshKeysOpen" title="管理 SSH 公钥" destroy-on-close width="min(560px, 94vw)">
        <SshKeys />
      </el-dialog>
      <el-dialog destroy-on-close v-model="sshConnectionOpen" title="SSH连接" width="min(560px, 94vw)" top="6vh">
        <template v-if="sshConnection">
          <div class="space-y-4">
            <div>
              <div class="mb-2 flex flex-wrap items-center gap-2">
                <strong>容器直连</strong>
                <el-tag>{{ authLabels[sshConnection.mode] }}</el-tag>
                <RemoteSSH :row="sshConnection.row" @files="workspaceInstance = sshConnection.row"
                  @terminal="openTerminalDialog(sshConnection.row)" />
              </div>
              <el-input :model-value="sshConnection.command" aria-label="容器直连 SSH 命令" readonly>
                <template #append><el-button @click="copySshValue(sshConnection.command, 'SSH 命令')">复制命令</el-button></template>
              </el-input>
              <p v-if="sshConnection.row.containerStatus !== 'running'" class="mt-2 text-sm">请先启动实例。</p>
              <p v-if="!sshConnection.enabled" class="mt-2 text-sm text-gray-500">SSH 跳板机当前未启用。</p>
            </div>
            <div v-if="sshConnection.mode !== 'key'">
              <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
                <strong>容器 SSH 密码</strong>
                <el-button link type="primary" :disabled="sshModeBusy" @click="openSshReset()">
                  {{ sshConnection.hasSshPassword ? '重置容器密码' : '设置容器密码' }}
                </el-button>
              </div>
              <el-input v-if="sshConnection.canRevealSshPassword" :model-value="revealedPassword || '••••••••••••'"
                aria-label="容器 SSH 密码" readonly autocomplete="off" spellcheck="false">
                <template #suffix>
                  <el-button link type="primary" :disabled="sshConnection.revealing || sshModeBusy" @click="readSshPassword('toggle')">
                    {{ revealedPassword ? '隐藏密码' : '显示密码' }}
                  </el-button>
                </template>
                <template #append>
                  <el-button :disabled="sshConnection.revealing || sshModeBusy" @click="readSshPassword('password')">复制密码</el-button>
                </template>
              </el-input>
              <p v-else class="m-0 text-sm text-gray-500">
                {{ sshConnection.hasSshPassword ? '当前密码无法查看。如已忘记，请重置容器密码。' : '请先设置容器密码。' }}
              </p>
              <p v-if="sshConnection.hasSshPassword" class="mt-1 text-sm text-gray-500">
                旧版自定义密码超过 72 个 UTF-8 字节时，升级后请重置一次容器密码。
              </p>
              <el-button v-if="sshConnection.canRevealSshPassword" type="primary" class="mt-3 w-full"
                :disabled="sshConnection.revealing || sshModeBusy" @click="readSshPassword('both')">
                复制命令和密码
              </el-button>
            </div>
            <SshAuthMode v-model="sshModeDraft" :saved-mode="sshConnection.mode" :disabled="sshModeBusy" class="border-t pt-4">
              <template v-if="sshModeDraft !== sshConnection.mode">
                <p class="my-2 text-sm">切换后已有 SSH 连接会断开，请同步更新 VS Code 配置。</p>
                <el-button v-if="sshModeDraft !== 'key' && !sshConnection.hasSshPassword"
                  type="primary" @click="openSshReset(sshModeDraft)">设置密码并切换</el-button>
                <el-button v-else type="primary" :loading="sshModeBusy" @click="saveSshMode">保存认证方式</el-button>
              </template>
              <SshKeys v-if="sshModeDraft !== 'password' || sshConnection.mode !== 'password'" class="border-t pt-4" />
            </SshAuthMode>
          </div>
        </template>
      </el-dialog>

      <el-dialog v-model="sshResetOpen" title="设置 / 重置容器密码" width="min(500px, 94vw)"
        :close-on-click-modal="!sshResetBusy" :close-on-press-escape="!sshResetBusy" :show-close="!sshResetBusy">
        <el-form label-position="top" @submit.prevent="submitSshReset">
          <p v-if="sshConnection?.hasSshPassword" class="mb-3 text-sm">保存后原密码立即失效，已有 SSH 连接也会断开。</p>
          <el-form-item label="新容器 SSH 密码">
            <SshPasswordField v-model="sshResetPassword" :disabled="sshResetBusy" />
          </el-form-item>
          <div class="flex justify-end gap-2">
            <el-button :disabled="sshResetBusy" @click="sshResetOpen = false">取消</el-button>
            <el-button type="primary" native-type="submit" :loading="sshResetBusy"
              :disabled="!isValidSshPassword(sshResetPassword)">保存密码</el-button>
          </div>
        </el-form>
      </el-dialog>

      <el-dialog :model-value="Boolean(sshCredentials)" title="容器 SSH 凭据" width="min(560px, 94vw)"
        @update:model-value="(open) => { if (!open) sshCredentials = null }">
        <el-form v-if="sshCredentials" label-position="top">
          <p class="mb-3">{{ authHints[sshCredentials.sshAuthMode || 'both'] }}</p>
          <el-alert v-if="sshCredentials.sshAuthMode !== 'key'" class="mb-4" :type="sshCredentials.canRevealSshPassword ? 'info' : 'warning'" :closable="false" show-icon
            :title="sshCredentials.canRevealSshPassword ? '以后可在「SSH连接」中点击「显示密码」查看。' : '密码仅显示一次，请立即复制。'" />
          <el-form-item label="直连 SSH 命令">
            <el-input :model-value="sshCredentials.sshCommand" readonly>
              <template #append><el-button @click="copySshValue(sshCredentials.sshCommand, 'SSH 命令')">复制命令</el-button></template>
            </el-input>
          </el-form-item>
          <el-form-item v-if="sshCredentials.sshAuthMode !== 'key'" label="容器 SSH 密码">
            <el-input type="password" show-password :model-value="sshCredentials.initialSshPassword" readonly autocomplete="off">
              <template #append><el-button @click="copySshValue(sshCredentials.initialSshPassword, '容器密码')">复制密码</el-button></template>
            </el-input>
          </el-form-item>
        </el-form>
        <template #footer><el-button type="primary" @click="sshCredentials = null">完成</el-button></template>
      </el-dialog>
    </template>

    <el-drawer destroy-on-close :size="appStore.drawerSize" v-model="detailShow" :show-close="true" :before-close="closeDetailShow" title="查看">
            <EnvironmentResources v-if="personalView" detail :limit-gi-b="workspaceLimit" :row="detailForm" :directory="directoryFor(detailForm)" />
            <EnvironmentTools v-if="personalView" detail :row="detailForm" @files="workspaceInstance = $event"
              @terminal="openTerminalDialog" @logs="openLogsDialog" @ssh="showSshConnectionInfo" />
            <el-descriptions :column="1" border>
              <el-descriptions-item label="镜像">{{ filterDataSource(dataSource.imageId,detailForm.imageId) }}</el-descriptions-item>
              <el-descriptions-item label="配置规格">
                <template v-if="detailForm.spec">
                  <strong>{{ detailForm.spec.name }}</strong>
                  <div class="spec-summary">{{ detailForm.spec.cpuCores }}核 / {{ detailForm.spec.memoryGb }}GB 内存</div>
                  <div v-if="detailForm.spec.gpuCount" class="spec-summary">
                    {{ detailForm.spec.gpuModel || 'GPU' }} × {{ detailForm.spec.gpuCount }}
                    <template v-if="detailForm.spec.memoryCapacity"> · {{ detailForm.spec.memoryCapacity }}GB/卡</template>
                    <template v-if="detailForm.spec.supportMemorySplit"> · 显存切分</template>
                  </div>
                  <div v-if="detailForm.spec.systemDiskGb" class="spec-summary">系统盘 {{ detailForm.spec.systemDiskGb }}GiB</div>
                  <div v-if="detailForm.spec.dataDiskGb" class="spec-summary">数据盘 {{ detailForm.spec.dataDiskGb }}GB</div>
                </template>
                <span v-else>{{ getSpecName(detailForm.specId) }}</span>
              </el-descriptions-item>
              <el-descriptions-item v-if="detailDatasets.length" label="挂载数据集">
                <div v-for="binding in detailDatasets" :key="binding.reference" class="dataset-path">
                  <code>{{ binding.target || '挂载路径未知' }}</code> · {{ binding.version || '版本未知' }} · 只读
                </div>
              </el-descriptions-item>
              <el-descriptions-item label="算力节点">{{ filterDataSource(searchDataSource.nodeId,detailForm.nodeId) }}</el-descriptions-item>
                    <el-descriptions-item label="容器ID">
    {{ detailForm.containerId || '-' }}
</el-descriptions-item>
                    <el-descriptions-item label="容器名称">
    {{ detailForm.containerName || '-' }}
</el-descriptions-item>
                    <el-descriptions-item label="实例名称">
    {{ detailForm.name }}
    </el-descriptions-item>
                    <el-descriptions-item label="创建用户">
    {{ detailForm.userName || '-' }}
    </el-descriptions-item>
                    <el-descriptions-item label="容器状态">
    {{ detailForm.containerStatus }} <span v-if="detailForm.recoveryReason">{{ detailForm.recoveryReason }}</span>
    </el-descriptions-item>
                    <el-descriptions-item label="资源使用率" v-if="!personalView && detailForm.containerId && detailForm.containerStatus === 'running'">
    <div class="stats-container">
      <div class="stats-item">
        <div class="stats-label">
          <span>CPU使用率</span>
          <span class="stats-value">{{ (detailForm.cpuUsagePercent ?? 0).toFixed(2) }}%</span>
        </div>
        <el-progress 
          :percentage="Number(((detailForm.cpuUsagePercent ?? 0).toFixed(2)))" 
          :color="getProgressColor(detailForm.cpuUsagePercent)"
          :stroke-width="12"
        />
      </div>
      <div class="stats-item" style="margin-top: 16px;">
        <div class="stats-label">
          <span>内存使用率</span>
          <span class="stats-value">{{ (detailForm.memoryUsagePercent ?? 0).toFixed(2) }}%</span>
        </div>
        <el-progress 
          :percentage="Number(((detailForm.memoryUsagePercent ?? 0).toFixed(2)))" 
          :color="getProgressColor(detailForm.memoryUsagePercent)"
          :stroke-width="12"
        />
      </div>
      
      <!-- GPU 显存 -->
      <div class="stats-item" style="margin-top: 16px;" v-if="shouldShowGpuStats">
        <div class="stats-label">
          <span>显存使用率</span>
          <span class="stats-value">{{ (detailForm.gpuMemoryUsageRate ?? 0).toFixed(2) }}%</span>
        </div>
        <el-progress 
          :percentage="Number(((detailForm.gpuMemoryUsageRate ?? 0).toFixed(2)))" 
          :color="getProgressColor(detailForm.gpuMemoryUsageRate)"
          :stroke-width="12"
        />
      </div>

      <el-button 
        size="small" 
        @click="refreshDetail" 
        :loading="statsLoading"
        style="margin-top: 12px;"
      >
        <el-icon><RefreshRight /></el-icon>刷新
      </el-button>
    </div>
    </el-descriptions-item>
                    <el-descriptions-item label="备注">
    {{ detailForm.remark }}
</el-descriptions-item>
            </el-descriptions>
            <template v-if="canControl(detailForm)" #footer>
              <el-button v-if="detailForm.containerStatus === 'running'" @click="handleStopContainer(detailForm)">停止</el-button>
              <el-button v-else :disabled="!detailForm.containerId" @click="handleStartContainer(detailForm)">启动</el-button>
              <el-button :disabled="!detailForm.containerId" @click="handleRestartContainer(detailForm)">重启</el-button>
              <el-button v-if="canSave(detailForm)" @click="snapshots.open(detailForm)">保存环境</el-button>
              <el-button type="danger" plain @click="deleteRow(detailForm)">删除</el-button>
            </template>
        </el-drawer>

    <!-- 日志弹窗 -->
    <el-dialog 
      v-model="logsDialogVisible" 
      title="容器日志" 
      width="min(900px, 96vw)"
      destroy-on-close
      class="logs-dialog"
      @close="stopLogsAutoRefresh"
    >
      <div class="logs-toolbar">
        <el-select v-model="logsTail" size="small" style="width: 120px" @change="refreshLogs">
          <el-option label="最近50行" value="50" />
          <el-option label="最近100行" value="100" />
          <el-option label="最近500行" value="500" />
          <el-option label="最近1000行" value="1000" />
        </el-select>
        <el-switch 
          v-model="logsAutoRefresh" 
          size="small"
          active-text="自动刷新" 
          inactive-text=""
          @change="toggleLogsAutoRefresh"
          style="margin-left: 12px;"
        />
        <el-button size="small" @click="refreshLogs" :loading="logsLoading" style="margin-left: 12px;">
          <el-icon><RefreshRight /></el-icon>手动刷新
        </el-button>
      </div>
      <small v-if="logsUpdatedAt">上次更新 {{ logsUpdatedAt }}</small>
      <el-alert v-if="logsError" :title="logsError" type="error" :closable="false" />
      <div class="logs-content" ref="logsContainer">
        <pre v-if="logsContent">{{ logsContent }}</pre>
        <el-empty v-else-if="!logsLoading && !logsError" description="暂无日志" />
        <div v-if="logsLoading && !logsContent" class="logs-loading">
          <el-icon class="is-loading"><Loading /></el-icon>
          <span>加载中...</span>
        </div>
      </div>
    </el-dialog>

    <!-- 终端弹窗 -->
    <el-dialog 
      v-model="terminalDialogVisible" 
      title="容器终端" 
      width="min(900px, 96vw)"
      destroy-on-close
      class="terminal-dialog"
      :close-on-click-modal="true"
      :close-on-press-escape="true"
      @close="handleTerminalClose"
    >
      <div class="terminal-toolbar">
        <div class="toolbar-left">
          <div class="shell-select-wrapper">
            <el-icon class="toolbar-icon"><Monitor /></el-icon>
            <span class="toolbar-label">Shell类型</span>
            <el-select 
              v-model="terminalShell" 
              size="default" 
              class="shell-select"
              @change="reconnectTerminal" 
              :disabled="terminalConnected"
              placeholder="选择Shell"
            >
              <el-option label="/bin/bash" value="bash">
                <div class="shell-option">
                  <el-icon class="shell-icon"><Monitor /></el-icon>
                  <span class="shell-name">/bin/bash</span>
                  <span class="shell-desc">Bash Shell</span>
                </div>
              </el-option>
              <el-option label="/bin/sh" value="sh">
                <div class="shell-option">
                  <el-icon class="shell-icon"><Monitor /></el-icon>
                  <span class="shell-name">/bin/sh</span>
                  <span class="shell-desc">POSIX Shell</span>
                </div>
              </el-option>
            </el-select>
          </div>
        </div>
        <div class="toolbar-right">
          <el-tag 
            :type="terminalConnected ? 'success' : 'info'" 
            size="small"
            effect="plain"
          >
            <el-icon style="margin-right: 4px;">
              <component :is="terminalConnected ? CircleCheck : Loading" />
            </el-icon>
            {{ terminalConnected ? '已连接' : '未连接' }}
          </el-tag>
        </div>
      </div>
      <div class="terminal-container" ref="terminalContainer"></div>
    </el-dialog>

  </div>
</template>

<script setup>
import service from '@/utils/request'
import ActionMenu from './ActionMenu.vue'
import GPUQueue from './GPUQueue.vue'
import GPUGrant from './GPUGrant.vue'
import GPUChooser from './GPUChooser.vue'
import ResourcePicker from './ResourcePicker.vue'
import LaunchInstance from './LaunchInstance.vue'
import GPUPower from './GPUPower.vue'
import MyGPUs from './MyGPUs.vue'
import { getSharing } from '@/api/instance/gpuSharing'
import GPUUsage from './GPUUsage.vue'
import TrainingResult from './TrainingResult.vue'
import ExperimentArchive from './ExperimentArchive.vue'
import SwitchSpec from './SwitchSpec.vue'
import ShutdownPlan from './ShutdownPlan.vue'
import ImageVerification from '@/view/imageregistry/imageRegistry/ImageVerification.vue'
import EnvironmentSnapshots from './EnvironmentSnapshots.vue'
import { getWorkDirectories } from '@/api/workDirectories'
import IdleActivity from './IdleActivity.vue'
import {
  getInstanceDataSource,
  createInstance,
  newCreationRequestId,
  resetInstancePassword,
  revealInstancePassword,
  deleteInstance,
  deleteInstanceByIds,
  findInstance,
  getInstanceList,
  getAvailableNodes,
  startContainer,
  stopContainer,
  restartContainer,
  getContainerLogs,
  getTerminalWsUrl
} from '@/api/instance/instance'
import { getJumpboxConfig } from '@/api/system'
import RemoteSSH from './RemoteSSH.vue'
import SshAuthMode from './SshAuthMode.vue'
import { authHints, authLabels } from './sshAuth'
import SshKeys from './sshKeys.vue'
import SshPasswordField, { isValidSshPassword, passwordHint } from './sshPasswordField.vue'
import ComputeUsage from '@/components/ComputeUsage.vue'
import EnvironmentResources from './EnvironmentResources.vue'
import EnvironmentTools from './EnvironmentTools.vue'
import { getQuota } from '@/api/instance/computeQuota'
import DatasetMountPicker from './datasetMountPicker.vue'
import ModelMountPicker from '@/view/models/ModelMountPicker.vue'
import { datasetMountPath } from '@/utils/datasetMount'

import { formatDate, filterDataSource } from '@/utils/format'
import { ElMessage, ElMessageBox } from 'element-plus'
import { inject, provide, defineAsyncComponent, ref, reactive, computed, watch, onMounted, onDeactivated, onUnmounted, nextTick } from 'vue'
import { taskContext } from '@/view/workbench/useTasks'
import { useAppStore, useUserStore } from "@/pinia"
import { useRoute, useRouter } from "vue-router"
import { copyText } from "@/utils/copyText"
import { CircleCheck, Cpu, Warning, Loading, ArrowDown, VideoPlay, VideoPause, RefreshRight, Document, Monitor, Connection, ArrowUp, Delete, Plus, Refresh, Search } from '@element-plus/icons-vue'



defineOptions({
    name: 'Instance'
})

// 提交按钮loading
const btnLoading = ref(false)
const appStore = useAppStore()
const userStore = useUserStore()
const tasks = inject(taskContext)
const instanceScope = ref('mine')
const EnvironmentInventory = defineAsyncComponent(() => import('./EnvironmentInventory.vue'))
const inventoryOpen = computed(() => userStore.canUsePersonalTools && route.query.inventory === '1')
const allInstances = computed(() => userStore.isAdmin && instanceScope.value === 'all')
const personalView = computed(() => !allInstances.value)
const personalParams = () => userStore.isAdmin ? { mine: true } : undefined
const sharing = ref(null)
provide('gpuSharing', sharing)
let sharingRevision = 0
async function refreshSharing() {
  const revision = ++sharingRevision
  const result = await getSharing()
  if (revision !== sharingRevision) return
  if (result.code === 0) sharing.value = result.data
  else ElMessage.error(result.msg || '无法刷新显卡归属')
}
watch(() => userStore.userInfo.ID, id => {
  sharing.value = null
  if (id && (userStore.canManageInstances || userStore.canCreateInstances)) refreshSharing()
}, { immediate: true })
const route = useRoute()
const router = useRouter()

// 控制更多查询条件显示/隐藏状态
const showAllQuery = ref(false)
const filters = ref(Boolean(route.query.name))

  const dataSource = ref({
    imageId: [],
    specId: [],
    nodeId: [],
    userId: []
  })
  // 搜索用的数据源（包含所有节点）
  const searchDataSource = ref({
    nodeId: []
  })
  
  const getDataSourceFunc = async()=>{
    const res = await getInstanceDataSource()
    if (res.code === 0) {
      dataSource.value = res.data
      // 搜索用的节点数据从数据源中获取
      if (res.data.allNodes) {
        searchDataSource.value.nodeId = res.data.allNodes
      }
    }
  }
  
  getDataSourceFunc()
  
  // 获取产品规格名称（只显示名称，不显示详细信息）
  const getSpecName = (specId) => {
    if (!specId || !dataSource.value.specId) return '-'
    const spec = dataSource.value.specId.find(item => item.value === specId)
    return spec ? spec.name : '-'
  }



const elSearchFormRef = ref()

// =========== 表格控制部分 ===========
const page = ref(1)
const total = ref(0)
const pageSize = ref(10)
const tableData = ref([])
const quotaOpen = ref(false)
const batchMode = ref(false)
const selectedIds = ref([])
const listLoaded = ref(false)
const listFailed = ref(false)
const statusFilter = ref('all')
const workspaceLimit = ref()
let limitRequest
// The storage report measures every account for administrators. Reuse the limit
// across pagination and power changes until the user explicitly refreshes.
async function loadWorkspaceLimit(owner) {
  if (limitRequest?.owner === owner) return
  const controller = new AbortController()
  limitRequest = { owner, controller }
  try {
    const report = await service.get('/instance/storageQuota', { quiet: true, signal: controller.signal })
    if (controller.signal.aborted || owner !== userStore.userInfo.ID) return
    workspaceLimit.value = report.code === 0
      ? report.data?.accounts?.find(item => item.ownerId === owner)?.workspace?.limitGiB
      : undefined
  } catch {
    if (!controller.signal.aborted) workspaceLimit.value = undefined
  } finally {
    if (limitRequest?.controller === controller) limitRequest = undefined
  }
}
function resetWorkspaceLimit() {
  limitRequest?.controller.abort()
  limitRequest = undefined
  workspaceLimit.value = undefined
}
function refreshUsage() {
  resetWorkspaceLimit()
  getTableData()
}

const running = row => row.containerStatus === 'running'
const stopped = row => ['stopped', 'exited'].includes(row.containerStatus)
// The API paginates before returning live statuses. Only count and filter the displayed page.
const statusOptions = computed(() => [
  { id: 'all', name: '全部', count: tableData.value.length },
  { id: 'running', name: '运行中', count: tableData.value.filter(running).length },
  { id: 'stopped', name: '已停机', count: tableData.value.filter(stopped).length }
])
const filteredRows = computed(() => statusFilter.value === 'all' ? tableData.value :
  tableData.value.filter(statusFilter.value === 'running' ? running : stopped))
watch([batchMode, statusFilter, tableData], () => { selectedIds.value = [] }, { flush: 'sync' })
const ownInstances = computed(() => tableData.value.filter(row => row.userId === userStore.userInfo.ID))
const searchInfo = ref(typeof route.query.name === "string" ? { name: route.query.name } : {})
// 重置
const onReset = () => {
  statusFilter.value = 'all'
  if (route.query.name) router.replace({ name: "instance" })
  searchInfo.value = {}
  page.value = 1
  getTableData()
}

// 搜索
const onSubmit = () => {
  elSearchFormRef.value?.validate(async(valid) => {
    if (!valid) return
    page.value = 1
    getTableData()
  })
}

// 分页
const handleSizeChange = (val) => {
  page.value = 1
  pageSize.value = val
  getTableData()
}

// 修改页面容量
const handleCurrentChange = (val) => {
  page.value = val
  getTableData()
}

// 查询
const account = ref()
const grant = ref()
const directories = ref([])
const directoryFor = row => directories.value.find(dir => dir.ownerId === userStore.userInfo.ID &&
  row.userId === dir.ownerId && dir.instances?.some(instance => instance.id === row.ID))
let revision = 0
const getTableData = async() => {
  const current = ++revision
  const owner = userStore.userInfo.ID
  if (!owner) return
  const mine = userStore.isAdmin && personalView.value
  const params = { page: page.value, pageSize: pageSize.value, ...searchInfo.value }
  if (mine) params.mine = true
  listFailed.value = false
  const table = await getInstanceList(params)
  if (current !== revision || owner !== userStore.userInfo.ID) return
  if (table.code !== 0) {
    listFailed.value = true
    return
  }
  listLoaded.value = true
  const rows = table.data.list || []
  tableData.value = mine ? rows.filter(row => row.userId === owner) : rows
  total.value = table.data.total ?? tableData.value.length
  page.value = table.data.page ?? params.page
  pageSize.value = table.data.pageSize ?? params.pageSize
  if (!personalView.value) return
  const hasDirectory = tableData.value.some(row => row.userId === owner && row.hasWorkspace)
  if (hasDirectory && workspaceLimit.value == null) loadWorkspaceLimit(owner)
  const [quota, storage] = await Promise.allSettled([
    userStore.canManageInstances ? getQuota() : null,
    hasDirectory ? getWorkDirectories(personalParams()) : null
  ])
  if (current !== revision || owner !== userStore.userInfo.ID) return
  account.value = quota.value?.code === 0 ? quota.value.data.accounts?.find(item => item.ownerId === owner) : undefined
  directories.value = storage.value?.code === 0 ? storage.value.data.directories || [] : []
}

// ============== 表格控制部分结束 ===============

// 多选数据
const adminSelection = ref([])
const multipleSelection = computed(() => personalView.value
  ? filteredRows.value.filter(row => selectedIds.value.includes(row.ID) && canControl(row))
  : adminSelection.value)
// 多选
const handleSelectionChange = (val) => {
    adminSelection.value = val
}

watch([instanceScope, () => userStore.userInfo.ID], ([scope, owner], [, lastOwner]) => {
  if (owner !== lastOwner) resetWorkspaceLimit()
  if (owner !== lastOwner && scope !== 'mine') {
    instanceScope.value = 'mine'
    return
  }
  tableData.value = []
  total.value = 0
  adminSelection.value = []
  statusFilter.value = 'all'
  quotaOpen.value = false
  batchMode.value = false
  listLoaded.value = false
  account.value = undefined
  directories.value = []
  filters.value = false
  showAllQuery.value = false
  onReset()
}, { flush: 'sync' })
getTableData()

const canControl = row => allInstances.value || (userStore.canManageInstances && row.userId === userStore.userInfo.ID)
const snapshots = ref(null)
const restoreSource = ref(null)
const canSave = row => userStore.canCreateInstances && row.userId === userStore.userInfo.ID && row.containerId
function restoreSnapshot(item) {
  if (!dataSource.value.imageId?.some(image => image.value === item.imageId) && !/^sha256:[a-f0-9]{64}$/.test(item.digest || '')) {
    ElMessage.warning('原镜像不可用，请联系管理员核对上架状态')
    return
  }
  openCreateDialog()
  restoreSource.value = item
  createForm.value.imageId = item.imageId
  createForm.value.snapshotId = item.id
  setDefaultDisk()
}

const deletionWarning = '删除前可在「保存环境」导出依赖清单或保存环境快照，重要文件请另做独立备份。删除后将释放算力和端口。容器可写层中的环境变更和未保存到工作目录的文件将永久丢失。工作目录（/data）及其文件和挂载的数据集会保留。'

// 删除行
const deleteRow = (row) => {
    ElMessageBox.confirm(deletionWarning, '删除实例', {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning'
    }).then(() => {
            deleteInstanceFunc(row)
        }).catch(() => {})
    }

// 多选删除
const onDelete = async() => {
  if (!userStore.isAdmin) return
  ElMessageBox.confirm(deletionWarning, '批量删除实例', {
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
      const res = await deleteInstanceByIds({ IDs })
      if (res.code === 0) {
        ElMessage({
          type: 'success',
          message: '删除成功'
        })
        if (tableData.value.length === IDs.length && page.value > 1) {
          page.value--
        }
      }
      getTableData()
      }).catch(() => {})
    }

// 删除行
const deleteInstanceFunc = async (row) => {
    const res = await deleteInstance({ ID: row.ID })
    if (res.code === 0) {
        ElMessage({
                type: 'success',
                message: '删除成功'
            })
            if (detailShow.value && detailForm.value.ID === row.ID) closeDetailShow()
            if (tableData.value.length === 1 && page.value > 1) {
            page.value--
        }
        getTableData()
    }
}

const detailForm = ref({})
const detailDatasets = computed(() => {
  const bindings = new Map((detailForm.value.datasetBindings || []).map(item => [item.reference, item]))
  return (detailForm.value.mountedDatasets || []).map(reference =>
    bindings.get(reference) || { reference, target: datasetMountPath(reference) })
})

// 查看详情控制标记
const detailShow = ref(false)

// 详情刷新状态与定时器（每30秒拉一次实例详情，读取表中指标）
const statsLoading = ref(false)
let statsTimer = null

// 打开详情弹窗
const openDetailShow = () => {
  detailShow.value = true
  // 如果容器正在运行，定时刷新实例详情（30秒）
  if (detailForm.value.containerId && detailForm.value.containerStatus === 'running') {
    refreshDetail()
    statsTimer = setInterval(() => {
      refreshDetail()
    }, 30000)
  }
}

// 打开详情
const getDetails = async (row) => {
  const current = revision
  const res = await findInstance({ ID: row.ID })
  if (res.code === 0 && current === revision && (!personalView.value || res.data?.userId === userStore.userInfo.ID)) {
    detailForm.value = res.data
    openDetailShow()
  }
}

// 刷新实例详情（从表里拉取指标字段）
const refreshDetail = async () => {
  if (!detailForm.value.ID) return
  statsLoading.value = true
  try {
    const res = await findInstance({ ID: detailForm.value.ID })
    if (res.code === 0 && res.data) {
      detailForm.value = res.data
    }
  } finally {
    statsLoading.value = false
  }
}

// 获取进度条颜色
const getProgressColor = (percentage) => {
  if (!percentage) return '#909399'
  if (percentage < 50) return '#67c23a'
  if (percentage < 80) return '#e6a23c'
  return '#f56c6c'
}

// 是否展示GPU显存（当规格有显卡且容器运行中）
const shouldShowGpuStats = computed(() => {
  return detailForm.value?.spec?.gpuCount > 0 && detailForm.value?.containerStatus === 'running'
})

// 关闭详情弹窗
const closeDetailShow = () => {
  // 清除定时器
  if (statsTimer) {
    clearInterval(statsTimer)
    statsTimer = null
  }
  detailShow.value = false
  detailForm.value = {}
}

// ============== 新建实例弹窗相关 ==============
const createDialogVisible = ref(false)
const modelPicker = ref()
const datasetPicker = ref()
const FileManager = defineAsyncComponent(() => import('@/components/fileManager/index.vue'))
const workspaceInstance = ref(null)
const workspaceManager = ref(null)

async function closeWorkspace(done) {
  if (workspaceManager.value && !await workspaceManager.value.confirmDiscard()) return
  done()
  workspaceInstance.value = null
}
const emptyCreateForm = () => ({
  creationRequestId: newCreationRequestId(),
  allowBorrow: false,
  imageId: undefined,
  specId: undefined,
  nodeId: undefined,
  name: '',
  remark: '',
  sshAuthMode: 'password',
  sshPassword: '',
  mountedDatasets: [],
  modelVersionIds: []
})
const createForm = ref(emptyCreateForm())
const specMode = ref('custom')
const createCards = ref([])
const emptyCustomSpec = () => ({
  name: '', cpuCores: 4, memoryGb: 8, gpuModel: '',
  memoryCapacity: 0, supportMemorySplit: false, systemDiskGb: 0, dataDiskGb: 0
})
const customSpec = ref(emptyCustomSpec())
const gpuNodes = computed(() => dataSource.value.gpuNodes || [])
const gpuModels = computed(() => [...new Set(gpuNodes.value.map((node) => node.model).filter(Boolean))])
const canManageSSH = computed(() => userStore.isAdmin || userStore.isSelfServiceMember)
const sshKeysOpen = ref(false)
const sshConnectionOpen = ref(false)
const sshConnection = ref(null)
const sshModeDraft = ref('')
const sshModeBusy = ref(false)
const sshResetMode = ref()
const revealedPassword = ref('')
const sshResetOpen = ref(false)
const sshResetBusy = ref(false)
const sshResetPassword = ref('')
const sshCredentials = ref(null)
const availableNodes = ref([])
const selectedNode = computed(() => availableNodes.value.find(node => node.id === createForm.value.nodeId))
const onlyNode = computed(() => availableNodes.value.length === 1 ? availableNodes.value[0] : null)
const nodesLoading = ref(false)
const nodesError = ref('')
const creationError = ref('')
let nodeRequest
let nodeTimer
const selectedSpec = computed(() => dataSource.value.specId?.find((spec) => spec.value === createForm.value.specId))
const diskPolicy = computed(() => dataSource.value.systemDiskQuota?.[0] || {})
const systemDiskQuota = computed(() => Boolean(diskPolicy.value.supported))
const diskUnavailable = spec => Boolean((userStore.isSelfServiceMember && !diskPolicy.value.configured) || spec.data_disk_gb || (spec.system_disk_gb && !systemDiskQuota.value) ||
  (diskPolicy.value.configured && (!spec.system_disk_gb || spec.system_disk_gb > diskPolicy.value.remainingGiB)))
const createFormRef = ref(null)

// 实例名称输入处理：过滤中文
const handleNameInput = (value) => {
  // 只保留字母、数字、横线和下划线
  createForm.value.name = value.replace(/[^a-zA-Z0-9_-]/g, '')
}

// 实例名称校验规则
const createFormRules = reactive({
  sshPassword: [{
    validator: (_rule, value, done) => done(isValidSshPassword(value) ? undefined : new Error(passwordHint)),
    trigger: ['change', 'blur']
  }],
  name: [
    {
      required: true,
      message: '请输入实例名称',
      trigger: ['input', 'blur'],
    },
    {
      pattern: /^[a-zA-Z0-9_-]+$/,
      message: '实例名称仅支持字母、数字、横线和下划线，不支持中文',
      trigger: ['input', 'blur'],
    },
  ],
})

// 打开新建实例弹窗
const directoryId = ref(0)
const idleDirectories = ref([])
const directoriesLoading = ref(false)
const directoryError = ref(false)
watch(() => createForm.value.nodeId, async (nodeId, _, onCleanup) => {
  directoryId.value = 0
  idleDirectories.value = []
  directoryError.value = false
  directoriesLoading.value = Boolean(nodeId)
  if (!nodeId) return
  let stale = false
  onCleanup(() => { stale = true })
  try {
    const res = await getWorkDirectories(personalParams())
    if (stale) return
    if (res.code !== 0) directoryError.value = true
    else idleDirectories.value = res.data.directories.filter(dir => dir.reusable && dir.nodeId === nodeId)
  } catch {
    if (!stale) directoryError.value = true
  } finally {
    if (!stale) directoriesLoading.value = false
  }
})

const openCreateDialog = () => {
  if (!userStore.canCreateInstances) return
  creationError.value = ''
  restoreSource.value = null
  createForm.value = emptyCreateForm()
  specMode.value = 'custom'
  createCards.value = []
  customSpec.value = emptyCustomSpec()
  availableNodes.value = []
  createDialogVisible.value = true
}

// 获取当前选择的镜像信息
const selectedImage = computed(() => {
  if (!createForm.value.imageId || !dataSource.value.imageId) return null
  return dataSource.value.imageId.find(item => item.value === createForm.value.imageId) ||
    (restoreSource.value ? { label: restoreSource.value.digest, value: restoreSource.value.imageId } : null)
})

// 根据镜像的显存分割支持情况过滤显卡规格
const filteredSpecs = computed(() => {
  if (!selectedImage.value || !dataSource.value.specId) {
    return []
  }
  const imageSupportMemorySplit = selectedImage.value.supportMemorySplit || false
  
  return dataSource.value.specId.filter(spec => {
    if (spec.gpu_count > 0 && !gpuNodes.value.length) return false
    const specSupportMemorySplit = spec.supportMemorySplit || false
    // 如果镜像不支持显存分割，只显示不支持显存分割的规格
    // 如果镜像支持显存分割，显示所有规格
    if (!imageSupportMemorySplit) {
      return !specSupportMemorySplit
    } else {
      return true // 显示所有规格
    }
  })
})

// 镜像变更处理
function setDefaultDisk() {
  if (!systemDiskQuota.value || !diskPolicy.value.configured || customSpec.value.systemDiskGb) return
  const disk = filteredSpecs.value.find(s => s.system_disk_gb && !diskUnavailable(s))
  customSpec.value.systemDiskGb = disk?.system_disk_gb || Math.min(20, diskPolicy.value.remainingGiB || 0)
}
const onImageChange = () => {
  setDefaultDisk()
  resetCreateCards()
  createForm.value.specId = undefined
  createForm.value.nodeId = undefined
  if (!selectedImage.value?.supportMemorySplit) customSpec.value.supportMemorySplit = false
}

const selectSpec = (spec) => {
  if (diskUnavailable(spec)) {
    ElMessage.warning('当前节点无法应用此规格的磁盘配额，请选择其他预设或自定义规格')
    return
  }
  createForm.value.specId = spec.value
}

// The GPU list must stay reachable even when the current size has no matching host.
const pickerNodeId = computed(() => {
  const verified = selectedImage.value?.verification?.nodeId
  if (verified) return gpuNodes.value.find(node => node.id === verified)?.id
  return gpuNodes.value.length === 1 ? gpuNodes.value[0].id : gpuNodes.value.find(node => node.id === createForm.value.nodeId)?.id
})
function resetCreateCards() {
  createCards.value = []
  createForm.value.gpuChoices = undefined
  createForm.value.allowBorrow = false
}
watch(createCards, cards => {
  if (specMode.value !== 'custom') return
  createForm.value.gpuChoices = cards.length ? cards.map(({ index, key }) => ({ index, key })) : undefined
  createForm.value.allowBorrow = cards.some(card => card.kind === 'borrow')
}, { flush: 'sync' })

function onSpecModeChange(mode) {
  resetCreateCards()
  if (mode !== 'custom' || !selectedSpec.value) return
  const preset = selectedSpec.value
  const gpuCount = gpuNodes.value.length ? (preset.gpu_count || 0) : 0
  customSpec.value = {
    name: '',
    cpuCores: preset.cpu_cores || 1,
    memoryGb: preset.memory_gb || 1,
    gpuModel: gpuCount ? (preset.gpu_model || '') : '',
    memoryCapacity: gpuCount ? Math.ceil((preset.memory_capacity || 0) / gpuCount) : 0,
    supportMemorySplit: Boolean(gpuCount && preset.supportMemorySplit && selectedImage.value?.supportMemorySplit),
    systemDiskGb: systemDiskQuota.value ? (preset.system_disk_gb || 0) : 0,
    dataDiskGb: 0
  }
}

const nodeQuery = computed(() => {
  const allowBorrow = createForm.value.allowBorrow || undefined
  if (!createDialogVisible.value || !selectedImage.value) return null
  if (specMode.value === 'preset') {
    return selectedSpec.value ? { specId: selectedSpec.value.value, allowBorrow } : null
  }
  const { cpuCores, memoryGb, systemDiskGb, dataDiskGb } = customSpec.value
  if (!Number.isInteger(cpuCores) || !Number.isInteger(memoryGb) || cpuCores < 1 || memoryGb < 1) return null
  const gpuCount = createCards.value.length
  const memoryCapacity = gpuCount ? (customSpec.value.memoryCapacity || 0) : 0
  const supportMemorySplit = Boolean(gpuCount && customSpec.value.supportMemorySplit && selectedImage.value.supportMemorySplit)
  if (supportMemorySplit && !memoryCapacity) return null
  return {
    mode: 'custom', allowBorrow, cpuCores, memoryGb, gpuCount, memoryCapacity, supportMemorySplit,
    gpuModel: gpuCount ? customSpec.value.gpuModel : '',
    systemDiskGb: systemDiskGb || 0, dataDiskGb: dataDiskGb || 0
  }
})

const personalQuota = ref()
const requestedAmounts = computed(() => ({
  instances: 1, running: 1,
  cpu: nodeQuery.value?.cpuCores ?? selectedSpec.value?.cpu_cores ?? 0,
  memoryGiB: nodeQuery.value?.memoryGb ?? selectedSpec.value?.memory_gb ?? 0,
  gpu: nodeQuery.value?.gpuCount ?? selectedSpec.value?.gpu_count ?? 0
}))

async function fetchAvailableNodes(query) {
  nodeRequest?.abort()
  const controller = new AbortController()
  nodeRequest = controller
  nodesLoading.value = true
  nodesError.value = ''
  try {
    const [res, quota] = await Promise.all([
      getAvailableNodes(query, controller.signal),
      getQuota(controller.signal)
    ])
    if (controller.signal.aborted) return
    if (quota.code !== 0 || !quota.data?.accounts?.length) throw new Error('无法查询个人配额')
    personalQuota.value = quota.data.accounts[0]
    const verifiedNode = selectedImage.value?.verification?.nodeId
    const wasAutoSelected = Boolean(onlyNode.value)
    availableNodes.value = res.code === 0 ? (res.data || []).filter(node => !verifiedNode || node.id === verifiedNode) : []
    if (res.code !== 0) nodesError.value = res.msg || '无法查询可用节点'
    if (onlyNode.value) {
      createForm.value.nodeId = onlyNode.value.id
    } else if (wasAutoSelected || !availableNodes.value.some((node) => node.id === createForm.value.nodeId)) {
      createForm.value.nodeId = undefined
    }
  } catch (error) {
    if (!controller.signal.aborted) {
      availableNodes.value = []
      createForm.value.nodeId = undefined
      nodesError.value = '无法查询个人配额或可用节点，请刷新重试'
    }
  } finally {
    if (!controller.signal.aborted) nodesLoading.value = false
  }
}

watch(nodeQuery, (query) => {
  clearTimeout(nodeTimer)
  nodeRequest?.abort()
  personalQuota.value = null
  nodesLoading.value = Boolean(query)
  if (!query) {
    availableNodes.value = []
    createForm.value.nodeId = undefined
    return
  }
  nodeTimer = setTimeout(() => fetchAvailableNodes(query), query.mode === 'custom' ? 300 : 0)
})

function refreshNodes() {
  if (!nodeQuery.value) return
  clearTimeout(nodeTimer)
  fetchAvailableNodes(nodeQuery.value)
}

// 选择节点
const selectNode = (row) => {
  if (row) {
    createForm.value.nodeId = row.id
  }
}

// 获取行样式
const getRowClassName = ({ row }) => {
  return createForm.value.nodeId === row.id ? 'selected-row' : ''
}

// 是否可以提交
const canSubmit = computed(() => {
  return userStore.canCreateInstances && !btnLoading.value && !nodesLoading.value && nodeQuery.value &&
         (specMode.value !== 'custom' || !createCards.value.length || createForm.value.nodeId === pickerNodeId.value) &&
         (!createForm.value.gpuChoices || createForm.value.gpuChoices.length === requestedAmounts.value.gpu) &&
         (!createForm.value.modelVersionIds.length || modelPicker.value?.valid) &&
         (!createForm.value.mountedDatasets.length || datasetPicker.value?.valid) &&
         (!userStore.isSelfServiceMember || (systemDiskQuota.value && diskPolicy.value.configured && personalQuota.value?.available)) &&
         availableNodes.value.some((node) => node.id === createForm.value.nodeId) &&
         createForm.value.name &&
         (createForm.value.sshAuthMode === 'key' || isValidSshPassword(createForm.value.sshPassword))
})

// 提交创建
const submitCreate = async () => {
  if (!canSubmit.value) {
    ElMessage.warning('请完善所有必填信息')
    return
  }
  
  // 表单校验
  if (!createFormRef.value) {
    return
  }
  
  try {
    await createFormRef.value.validate()
  } catch (error) {
    ElMessage.warning('请检查实例名称和 SSH 密码')
    return
  }
  
  btnLoading.value = true
  try {
    creationError.value = ''
    const payload = { ...createForm.value, specMode: specMode.value }
    if (payload.allowBorrow) payload.borrowToken = selectedNode.value?.borrowToken
    if (payload.sshAuthMode === 'key') delete payload.sshPassword
    if (directoryId.value) payload.workDirectoryId = directoryId.value
    if (specMode.value === 'custom') {
      const spec = nodeQuery.value
      Object.assign(payload, {
        specId: undefined,
        customSpecName: customSpec.value.name,
        customCpuCores: spec.cpuCores,
        customMemoryGb: spec.memoryGb,
        customGpuModel: spec.gpuModel,
        customGpuCount: spec.gpuCount,
        customMemoryCapacity: spec.memoryCapacity,
        customSupportMemorySplit: spec.supportMemorySplit,
        customSystemDiskGb: spec.systemDiskGb,
        customDataDiskGb: spec.dataDiskGb
      })
    }
    const res = await createInstance(payload)
    if (res.code === 0) {
      ElMessage.success('创建成功')
      createDialogVisible.value = false
      sshCredentials.value = { sshAuthMode: payload.sshAuthMode, ...res.data }
      getTableData()
      getDataSourceFunc()
    } else {
      creationError.value = res.msg || '创建失败，请刷新节点后重试'
      refreshNodes()
    }
  } finally {
    btnLoading.value = false
  }
}

// 监听对话框关闭，重置表单
watch(createDialogVisible, (newVal) => {
  if (!newVal) {
    // 关闭时重置表单和校验状态
    restoreSource.value = null
    createForm.value = emptyCreateForm()
    availableNodes.value = []
    if (createFormRef.value) {
      createFormRef.value.clearValidate()
    }
  }
})

// ============== 容器操作相关 ==============

// 获取状态标签类型
const getStatusType = (status) => {
  const statusMap = {
    'running': 'success',
    'exited': 'danger',
    'created': 'info',
    'paused': 'warning',
    'restarting': 'warning',
    'removing': 'danger',
    'dead': 'danger',
    'creating': 'info',
    'failed': 'danger',
    'unknown': 'info'
  }
  return statusMap[status] || 'info'
}

// 启动容器
const refreshAfterTransition = (row) => {
  getTableData()
  if (detailShow.value && detailForm.value.ID === row.ID) refreshDetail()
}

const power = ref()
const gpuQueue = ref()
const launchRow = ref(null)
const canQueueLaunch = computed(() => gpuQueue.value && !gpuQueue.value.busy &&
  ownInstances.value.some(item => item.ID === launchRow.value?.ID))
function handleStartContainer(row) {
  if (row.spec?.cpuCores && row.spec.memoryGb && ['exited', 'stopped', 'created'].includes(row.containerStatus) &&
      (userStore.isAdmin || userStore.isSelfServiceMember)) {
    launchRow.value = row
    return
  }
  return requestPower(row, '启动')
}
const handleRestartContainer = row => requestPower(row, '重启')
async function requestPower(row, action) {
  const request = action === '启动' ? startContainer : restartContainer
  try {
    const canQueue = gpuQueue.value && !gpuQueue.value.busy && ownInstances.value.some(item => item.ID === row.ID) &&
      ['exited', 'stopped', 'created'].includes(row.containerStatus) && [1, 2].includes(row.spec?.gpuCount)
    const params = row.spec?.gpuCount ? await power.value.open(row, action, canQueue) : {}
    if (!params) return
    if (params.queue) {
      gpuQueue.value.open(null, row)
      return
    }
    const res = await request({ ID: row.ID, ...params })
    if (res.code === 0) {
      ElMessage.success(action + '成功')
    } else {
      await ElMessageBox.alert(res.msg, action + '失败').catch(() => {})
    }
    refreshAfterTransition(row)
  } catch (e) {
    ElMessage.error(action + '失败')
  }
}

// 停止容器
const handleStopContainer = async (row) => {
  ElMessageBox.confirm('停止会中断当前任务，保留容器环境和工作目录。确认停止后释放算力，再次启动时需重新申请。', '提示', {
    confirmButtonText: '确定',
    cancelButtonText: '取消',
    type: 'warning'
  }).then(async () => {
    try {
      const res = await stopContainer({ ID: row.ID })
      if (res.code === 0) {
        ElMessage.success('停止成功')
        refreshAfterTransition(row)
      } else {
        await ElMessageBox.alert(res.msg, '停止失败').catch(() => {})
      }
    } catch (e) {
      ElMessage.error('停止失败')
    }
  }).catch(() => {})
}


// ============== 日志相关 ==============
const logsDialogVisible = ref(false)
const logsContent = ref('')
const logsLoading = ref(false)
const logsTail = ref('100')
const currentLogsInstance = ref(null)
const logsContainer = ref(null)
const logsAutoRefresh = ref(true) // 默认开启自动刷新
const logsError = ref('')
const logsUpdatedAt = ref('')
let logsRefreshTimer
let logsGeneration = 0

const stopLogsAutoRefresh = () => {
  clearTimeout(logsRefreshTimer)
  logsGeneration++
  logsLoading.value = false
}

const openLogsDialog = (row) => {
  logsContent.value = logsError.value = logsUpdatedAt.value = ''
  currentLogsInstance.value = row
  logsDialogVisible.value = logsAutoRefresh.value = true
  refreshLogs()
}

const refreshLogs = async () => {
  if (!logsDialogVisible.value || !currentLogsInstance.value) return
  clearTimeout(logsRefreshTimer)
  const generation = ++logsGeneration
  logsLoading.value = true
  try {
    const res = await getContainerLogs({ ID: currentLogsInstance.value.ID, tail: logsTail.value })
    if (generation !== logsGeneration) return
    if (res.code !== 0) throw new Error(res.msg || '日志读取失败')
    logsError.value = ''
    logsUpdatedAt.value = new Date().toLocaleTimeString()
    logsContent.value = res.data || ''
    await nextTick()
    if (generation === logsGeneration && logsContainer.value) {
      logsContainer.value.scrollTop = logsContainer.value.scrollHeight
    }
  } catch (error) {
    if (generation !== logsGeneration) return
    logsAutoRefresh.value = false
    logsError.value = (error.message || '日志读取失败') + '，请手动刷新或重新开启自动刷新。'
  } finally {
    if (generation === logsGeneration) {
      logsLoading.value = false
      if (logsAutoRefresh.value) logsRefreshTimer = setTimeout(refreshLogs, 1000)
    }
  }
}

const toggleLogsAutoRefresh = (enabled) => {
  if (enabled) refreshLogs()
  else clearTimeout(logsRefreshTimer)
}

// ============== 终端相关 ==============
const terminalDialogVisible = ref(false)
const terminalContainer = ref(null)
const currentTerminalInstance = ref(null)
const terminalShell = ref('bash') // 默认使用bash
const terminalConnected = ref(false) // 响应式连接状态
let terminal = null
let terminalWs = null
let fitAddon = null
let resizeHandler = null

const openTerminalDialog = async (row) => {
  currentTerminalInstance.value = row
  terminalShell.value = 'bash' // 重置为默认值
  terminalDialogVisible.value = true
  
  await nextTick()
  initTerminal()
}

function canInspectContainer(row) {
  if (userStore.isSelfServiceMember) return row.userId === userStore.userInfo.ID
  return userStore.isAdmin && ((!row.hasPrivateDatasets && !row.hasPrivateModels) || row.userId === userStore.userInfo.ID)
}

function canShowSshConnection(row) {
  return canManageSSH.value && row.userId === userStore.userInfo.ID
}

const showSshConnectionInfo = async (row) => {
  if (!canShowSshConnection(row)) return
  const response = await getJumpboxConfig()
  if (response.code !== 0 || !canShowSshConnection(row)) return
  const { enabled, host, port } = response.data
  const target = host || window.location.hostname
  const username = 'inst-' + row.ID
  sshModeDraft.value = row.sshAuthMode || 'both'
  sshConnection.value = {
    id: row.ID,
    row,
    mode: sshModeDraft.value,
    hasSshPassword: row.hasSshPassword,
    canRevealSshPassword: row.canRevealSshPassword,
    revealing: false,
    command: 'ssh -p ' + (port || 2026) + ' ' + username + '@' + target,
    enabled,
  }
  sshConnectionOpen.value = true
}

watch([sshConnectionOpen, sshConnection], () => { revealedPassword.value = '' }, { flush: 'sync' })

function closeSshDialogs() {
  sshConnectionOpen.value = false
  sshResetOpen.value = false
  sshCredentials.value = null
}
watch([() => userStore.userInfo.ID, canManageSSH], closeSshDialogs, { flush: 'sync' })
onDeactivated(closeSshDialogs)

async function saveSshMode() {
  const connection = sshConnection.value
  if (sshModeBusy.value || !canShowSshConnection(connection.row)) return
  const sshAuthMode = sshModeDraft.value
  sshModeBusy.value = true
  try {
    const res = await resetInstancePassword({ ID: connection.id, sshAuthMode, modeOnly: true })
    if (res.code !== 0 || !canShowSshConnection(connection.row)) return
    if (res.data?.sshAuthMode !== sshAuthMode) {
      ElMessage.warning('请刷新实例列表核对认证方式')
      getTableData()
      return
    }
    connection.mode = sshAuthMode
    connection.row.sshAuthMode = sshAuthMode
    revealedPassword.value = ''
    ElMessage.success('认证方式已更新，原密码未更改')
    getTableData()
  } finally {
    sshModeBusy.value = false
  }
}

const readSshPassword = async (action) => {
  const connection = sshConnection.value
  if (!connection?.canRevealSshPassword || connection.revealing || sshModeBusy.value ||
      !sshConnectionOpen.value || connection.mode === 'key' || !canShowSshConnection(connection.row)) return
  if (action === 'toggle' && revealedPassword.value) {
    revealedPassword.value = ''
    return
  }
  connection.revealing = true
  try {
    let password = revealedPassword.value
    if (!password) {
      const res = await revealInstancePassword(connection.id)
      if (res.code !== 0 || !sshConnectionOpen.value || sshConnection.value !== connection ||
          connection.mode === 'key' || sshModeBusy.value || !canShowSshConnection(connection.row)) return
      password = res.data?.sshPassword
      if (!password) return ElMessage.error('未能获取容器密码')
    }
    if (action === 'both') {
      await copySshValue(`SSH 命令：${connection.command}\n密码：${password}`, 'SSH 命令和密码')
    } else if (action === 'password') {
      await copySshValue(password, '容器密码')
    } else {
      revealedPassword.value = password
    }
  } finally {
    connection.revealing = false
  }
}

const openSshReset = (mode) => {
  sshResetMode.value = mode
  sshResetPassword.value = ''
  sshConnectionOpen.value = false
  sshResetOpen.value = true
}

watch(sshResetOpen, (open) => {
  if (!open) sshResetPassword.value = ''
})

const submitSshReset = async () => {
  if (sshResetBusy.value || !canManageSSH.value || !isValidSshPassword(sshResetPassword.value)) return
  sshResetBusy.value = true
  try {
    const connection = sshConnection.value
    const res = await resetInstancePassword({ id: connection.id, sshPassword: sshResetPassword.value, sshAuthMode: sshResetMode.value })
    if (res.code === 0 && sshResetOpen.value && connection === sshConnection.value && canShowSshConnection(connection.row)) {
      sshResetOpen.value = false
      sshCredentials.value = { sshAuthMode: sshResetMode.value || connection.mode, ...res.data }
      getTableData()
    }
  } finally {
    sshResetBusy.value = false
  }
}

const copySshValue = async (value, label) => {
  try {
    await copyText(value)
    ElMessage.success('已复制' + label)
  } catch {
    ElMessage.error('复制失败，请手动复制')
  }
}

const initTerminal = async () => {
  if (!terminalContainer.value || !currentTerminalInstance.value) return
  
  // 如果终端已存在，先清理
  if (terminal) {
    terminal.dispose()
    terminal = null
  }
  
  const target = currentTerminalInstance.value
  // 动态导入xterm
  const { Terminal } = await import('@xterm/xterm')
  const { FitAddon } = await import('@xterm/addon-fit')
  await import('@xterm/xterm/css/xterm.css')
  if (!terminalContainer.value || currentTerminalInstance.value !== target) return
  
  terminal = new Terminal({
    cursorBlink: true,
    fontSize: 14,
    fontFamily: 'Menlo, Monaco, "Courier New", monospace',
    theme: {
      background: '#1e1e1e',
      foreground: '#d4d4d4',
      cursor: '#d4d4d4'
    }
  })
  
  fitAddon = new FitAddon()
  terminal.loadAddon(fitAddon)
  terminal.open(terminalContainer.value)
  fitAddon.fit()
  
  // 连接WebSocket
  connectTerminal()
  
  // 处理输入
  terminal.onData((data) => {
    if (terminalWs && terminalConnected.value) {
      const msg = JSON.stringify({
        type: 'input',
        data: data
      })
      terminalWs.send(msg)
    }
  })
  
  // 处理大小变化
  terminal.onResize(({ cols, rows }) => {
    if (terminalWs && terminalConnected.value) {
      const msg = JSON.stringify({
        type: 'resize',
        cols: cols,
        rows: rows
      })
      terminalWs.send(msg)
    }
  })
  
  // 窗口大小变化时调整终端大小
  resizeHandler = () => {
    if (fitAddon) {
      fitAddon.fit()
      // 同步发送大小变化
      if (terminalWs && terminalConnected.value && terminal) {
        const msg = JSON.stringify({
          type: 'resize',
          cols: terminal.cols,
          rows: terminal.rows
        })
        terminalWs.send(msg)
      }
    }
  }
  window.addEventListener('resize', resizeHandler)
}

const connectTerminal = () => {
  // 如果已有连接，先关闭
  if (terminalWs) {
    terminalWs.close()
    terminalWs = null
  }
  
  // 重置连接状态
  terminalConnected.value = false
  
  if (!currentTerminalInstance.value) return
  
  // 连接WebSocket
  const wsUrl = getTerminalWsUrl(currentTerminalInstance.value.ID, terminalShell.value)
  const socket = new WebSocket(wsUrl)
  socket.binaryType = 'arraybuffer'
  terminalWs = socket
  
  socket.onopen = () => {
    if (terminalWs !== socket) return
    // 更新连接状态
    terminalConnected.value = true
    if (terminal) {
      terminal.writeln(`\r\n连接成功，使用 ${terminalShell.value === 'bash' ? '/bin/bash' : '/bin/sh'}`)
      // 发送初始大小
      if (terminal.cols && terminal.rows) {
        const msg = JSON.stringify({
          type: 'resize',
          cols: terminal.cols,
          rows: terminal.rows
        })
        terminalWs.send(msg)
      }
    }
  }
  
  socket.onmessage = (event) => {
    if (terminalWs !== socket) return
    if (terminal) {
      if (typeof event.data === 'string') {
        // 如果是文本消息，可能是错误信息
        try {
          const data = JSON.parse(event.data)
          if (data.type === 'error') {
            terminal.writeln('\r\n错误: ' + data.message)
          }
        } catch (e) {
          // 不是JSON，直接写入
          terminal.write(event.data)
        }
      } else {
        terminal.write(new Uint8Array(event.data))
      }
    }
  }
  
  socket.onerror = (error) => {
    if (terminalWs !== socket) return
    // 更新连接状态
    terminalConnected.value = false
    if (terminal) {
      terminal.writeln('\r\n连接错误: ' + (error.message || '未知错误'))
    }
  }
  
  socket.onclose = () => {
    if (terminalWs !== socket) return
    // 更新连接状态
    terminalConnected.value = false
    if (terminal) {
      terminal.writeln('\r\n连接已关闭')
    }
    terminalWs = null
  }
}

// 重新连接终端（切换shell时）
const reconnectTerminal = () => {
  if (terminal) {
    terminal.writeln(`\r\n正在切换到 ${terminalShell.value === 'bash' ? '/bin/bash' : '/bin/sh'}...`)
  }
  connectTerminal()
}

// 处理终端对话框关闭（在对话框完全关闭后触发）
const handleTerminalClose = () => {
  // 清理所有资源
  closeTerminal()
}

const closeTerminal = () => {
  // 重置连接状态
  terminalConnected.value = false
  // 清理WebSocket连接
  if (terminalWs) {
    try {
      terminalWs.close()
    } catch (e) {
      console.error('关闭WebSocket失败:', e)
    }
    terminalWs = null
  }
  // 清理终端实例
  if (terminal) {
    try {
      terminal.dispose()
    } catch (e) {
      console.error('清理终端失败:', e)
    }
    terminal = null
  }
  // 清理窗口大小监听
  if (resizeHandler) {
    window.removeEventListener('resize', resizeHandler)
    resizeHandler = null
  }
  fitAddon = null
  currentTerminalInstance.value = null
}

// 组件卸载时清理
onMounted(() => {
  const { create, modelVersionId, datasetReference, ...query } = route.query
  if (create === '1') {
    openCreateDialog()
    if (datasetReference !== undefined) {
      createForm.value.mountedDatasets = [typeof datasetReference === 'string' ? datasetReference : '']
    }
    if (modelVersionId !== undefined) {
      const ids = Array.isArray(modelVersionId) ? modelVersionId : [modelVersionId]
      // Keep a removable invalid selection instead of silently creating without a requested mount.
      createForm.value.modelVersionIds = [...new Set(ids.map(id =>
        /^[1-9]\d*$/.test(id) && Number.isSafeInteger(Number(id)) ? Number(id) : 0
      ))]
    }
    router.replace({ name: 'instance', query })
  }
})

onUnmounted(() => {
  revision++
  resetWorkspaceLimit()
  clearInterval(statsTimer)
  clearTimeout(nodeTimer)
  nodeRequest?.abort()
  closeTerminal()
  stopLogsAutoRefresh()
})

</script>

<style scoped>
.environment-header, .environment-bar, .status-filters {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.environment-header, .environment-bar { justify-content: space-between; margin-bottom: 16px; }
.environment-header :deep(.el-button) { height: 36px; font-size: 13px; }
.environment-bar :deep(.menu-trigger) { margin-left: auto; background: transparent; border: 0; color: var(--medai-muted); padding: 0; font-size: 13px; }
.status-filters small { color: var(--medai-muted); }
.list-message { text-align: center; padding: 32px 0; color: var(--medai-muted); }
.environments { display: grid; gap: 16px; grid-template-columns: repeat(auto-fit, minmax(min(100%, 445px), 1fr)); }
.environment { display: grid; padding: 22px 24px; container-type: inline-size; }
.environment:has(.menu-trigger[aria-expanded="true"]) { position: relative; z-index: 1; }
.environment-body { display: flex; flex-direction: column; min-width: 0; }
.environment-actions { margin-top: auto; }
@media (max-width: 900px) {
  .environment { padding: 18px; }
  .environments { gap: 12px; }
}
@media (max-width: 600px) {
  .environment { padding: 15px; }
  .environment-bar { gap: 6px; }
}
.account :deep(.usage) { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 190px), 1fr)); gap: 8px; }
.account :deep(.dimension) { padding: 12px; border: 1px solid var(--medai-border); border-radius: 14px; background: var(--medai-surface); }
.account :deep(.dimension strong) { width: 100%; }
@media (max-width: 600px) {
  .account :deep(.dimension) { gap: 3px 8px; }
  .account :deep(.dimension > *) { min-width: 0; }
  .gva-search-box :deep(.el-form-item) { display: flex; margin-right: 0; }
  .gva-search-box :deep(.el-date-editor) { max-width: 100%; }
}
.account { margin-bottom: 16px; font-size: 14px; }
.create-instance-dialog :deep(.el-dialog__body) {
  padding: 0;
}

.create-instance-content {
  max-height: 70vh;
  overflow-y: auto;
  padding: 20px;
}

.step-section {
  margin-bottom: 24px;
  border: 1px solid var(--medai-border);
  border-radius: 16px;
  overflow: hidden;
}

.step-header {
  display: flex;
  align-items: center;
  padding: 12px 16px;
  background: var(--medai-secondary);
  border-bottom: 1px solid var(--medai-border);
}

.step-icon {
  font-size: 20px;
  margin-right: 8px;
  color: var(--medai-muted);
}

.step-icon.completed {
  color: var(--medai-success);
}

.step-title {
  font-size: 16px;
  font-weight: 500;
  color: var(--medai-text);
}

.step-content {
  padding: 16px;
}

.spec-mode { margin-bottom: 14px; }
.custom-spec-fields {
  margin-top: 16px;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 0 16px;
}
.spec-summary { display: block; color: var(--el-text-color-secondary); font-size: 12px; }
.dataset-path { overflow-wrap: anywhere; }

/* 规格卡片样式 */
.spec-cards {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 16px;
}

.spec-card {
  border: 2px solid var(--medai-border);
  border-radius: 16px;
  padding: 16px;
  cursor: pointer;
  transition: all 0.3s;
}

.spec-card:hover {
  border-color: var(--medai-primary);
  box-shadow: var(--medai-shadow);
}

.spec-card.selected {
  border-color: var(--medai-success);
  background: var(--medai-success-bg);
}

.spec-card-header {
  display: flex;
  align-items: center;
  margin-bottom: 12px;
}

.gpu-icon {
  font-size: 24px;
  color: var(--medai-success);
  margin-right: 8px;
}

.spec-name {
  font-size: 16px;
  font-weight: 600;
  color: var(--medai-text);
}

.spec-card-body {
  font-size: 13px;
}

.spec-info {
  margin-bottom: 8px;
}

.spec-gpu {
  color: var(--medai-primary);
  font-weight: 500;
}

.spec-details {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  color: var(--medai-muted);
  margin-bottom: 8px;
}

.spec-details span {
  background: var(--medai-secondary);
  padding: 2px 8px;
  border-radius: 4px;
  font-size: 12px;
}

/* 空提示 */
.empty-tip,
.loading-tip {
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 40px;
  color: var(--medai-muted);
}

.empty-tip .el-icon,
.loading-tip .el-icon {
  margin-right: 8px;
  font-size: 20px;
}

/* 可用数量高亮 */
.available-count {
  color: var(--medai-success);
  font-weight: 600;
}

/* 选中行样式 */
:deep(.selected-row) {
  background-color: var(--medai-soft) !important;
}

:deep(.el-table__body tr.current-row > td) {
  background-color: var(--medai-soft) !important;
}

/* 底部 */
.dialog-footer {
  display: flex;
  justify-content: flex-end;
  align-items: center;
  padding: 16px 20px;
  border-top: 1px solid var(--medai-border);
}


.actions {
  display: flex;
  gap: 12px;
}

.creation-error { color: var(--el-color-danger); overflow-wrap: anywhere; }
@media (max-width: 600px) {
  .create-instance-content { padding: 4px; max-height: 64dvh; }
  .step-content { padding: 10px; }
  .dialog-footer { padding: 8px 0; flex-wrap: wrap; gap: 6px; }
  .dialog-footer .actions { margin-left: auto; }
}

/* 容器ID样式 */
.container-id {
  font-family: 'Courier New', monospace;
  font-size: 12px;
  color: var(--medai-muted);
}

/* 日志弹窗样式 */
.logs-dialog :deep(.el-dialog__body) {
  padding: 0;
}

.logs-toolbar, .terminal-toolbar, .toolbar-left {
  flex-wrap: wrap;
}

.logs-toolbar {
  display: flex;
  gap: 12px;
  padding: 12px 20px;
  border-bottom: 1px solid var(--medai-border);
  background: var(--medai-secondary);
}

.logs-content {
  height: 500px;
  overflow-y: auto;
  padding: 16px;
  background: #1e1e1e;
}

.logs-content pre {
  margin: 0;
  font-family: 'Courier New', monospace;
  font-size: 13px;
  line-height: 1.5;
  color: #d4d4d4;
  white-space: pre-wrap;
  word-break: break-all;
}

.logs-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 100%;
  color: #d4d4d4;
}

.logs-loading .el-icon {
  margin-right: 8px;
}

/* 终端弹窗样式 */
.terminal-dialog :deep(.el-dialog__body) {
  padding: 0;
}

.terminal-toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 12px 16px;
  background: var(--medai-surface);
  border-bottom: 1px solid var(--medai-border);
}

.toolbar-left {
  display: flex;
  align-items: center;
  gap: 12px;
}

.shell-select-wrapper {
  display: flex;
  align-items: center;
  gap: 8px;
  background: var(--medai-secondary);
  padding: 6px 12px;
  border-radius: 8px;
  backdrop-filter: blur(10px);
}

.toolbar-icon {
  font-size: 18px;
  color: var(--medai-text);
}

.toolbar-label {
  font-size: 14px;
  font-weight: 500;
  color: var(--medai-text);
  white-space: nowrap;
}

.shell-select {
  min-width: 200px;
}

.shell-select :deep(.el-input__wrapper) {
  background: var(--medai-surface);
  box-shadow: var(--medai-shadow);
  border-radius: 6px;
}

.shell-select :deep(.el-input__inner) {
  color: var(--medai-text);
  font-weight: 500;
}

.shell-select :deep(.el-input__suffix) {
  color: var(--medai-primary);
}

.shell-select :deep(.el-input.is-disabled .el-input__wrapper) {
  background: var(--medai-secondary);
  cursor: not-allowed;
}

.shell-select :deep(.el-input.is-disabled .el-input__inner) {
  color: var(--medai-muted);
}

/* Shell选项样式 */
.shell-option {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 4px 0;
}

.shell-icon {
  font-size: 16px;
  color: var(--medai-primary);
  flex-shrink: 0;
}

.shell-name {
  font-weight: 600;
  color: var(--medai-text);
  font-size: 14px;
  min-width: 90px;
}

.shell-desc {
  font-size: 12px;
  color: var(--medai-muted);
  margin-left: auto;
}

/* 下拉选项样式 */
.shell-select :deep(.el-select-dropdown__item) {
  padding: 10px 16px;
  height: auto;
}

.shell-select :deep(.el-select-dropdown__item:hover) {
  background: var(--medai-secondary);
}

.shell-select :deep(.el-select-dropdown__item.is-selected) {
  background: var(--medai-soft);
  color: var(--medai-primary);
}

.shell-select :deep(.el-select-dropdown__item.is-selected .shell-name) {
  color: var(--medai-primary);
}

.toolbar-right {
  display: flex;
  align-items: center;
  gap: 8px;
}

.terminal-container {
  height: 500px;
  background: #1e1e1e;
  border-radius: 0 0 4px 4px;
}

/* 容器统计信息样式 */
.stats-container {
  padding: 8px 0;
}

.stats-item {
  margin-bottom: 8px;
}

.stats-label {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
  font-size: 14px;
  color: var(--medai-muted);
}

.stats-value {
  font-weight: 600;
  color: var(--medai-text);
  font-size: 14px;
}

.stats-detail {
  margin-top: 4px;
  font-size: 12px;
  color: var(--medai-muted);
}
.form-tip {
  font-size: 12px;
  color: var(--medai-muted);
  margin-top: 4px;
  line-height: 1.5;
}
</style>
