# 实验档案与运行快照（#75）

成员在「我的开发环境」打开「训练」，选择已有实验，或填写新名称。第一次登记或提交时创建分组。手工登记留空归入「手工登记」，从 /data 运行 train.sh。打开「实验档案」可以跨实例筛选，加载更早记录后筛选范围随之扩大。实例删除后仍可读摘要。工作目录和文件访问遵循 ADR-0001。

## 本人接口

- GET /instance/training?ID=7&preview=1 的 experiments 是本人可选名称列表。
- POST /instance/training 的 submit 和 register 均支持 experiment 与可选 parameters。沿用 [单卡提交约定](training-submission.md)。名称去首尾空白、最多 128 字符，区分大小写。不要在名称或目录中填写个人信息或凭据。
- 参数是成员自填的说明，不改变命令。仅接受 learningRate（大于 0，最多 100）、epochs 和 batchSize（1 至 1000000 的整数）、seed（0 至 4294967295 的整数）。参数参与提交幂等摘要。同 key 重发返回原批次，主动重试换 key 和 run，保留原记录。

```json
{"ID":7,"op":"register","experiment":"肝脏分割","action":"keep","parameters":{"learningRate":0.001,"epochs":20,"batchSize":8,"seed":0}}
```

- GET /instance/training?archive=1 返回本人运行数组，按 id 降序，每页至多 100 条。下一页加 before 等于上页最后一条 id。跨实例查询不依赖实例存活，也不授予日志访问权。
- 每条保留 TrainingRun 的成员可见字段，并包含 accountId、experimentId 和 source（manual 或 submit）。以 run UUID 标识一次运行，id 为本库展示编号。service/instance.ExperimentID 按本地 OwnerID 的十进制字符串、一个零字节和规范化实验名计算 SHA-256 小写十六进制。重名即同组。标识符本身不代表授权。
- metadata.parameters、cpu（核）、memory（GiB）、gpuCount、workspaceId、directionId、direction、commit 和 dirty 均可缺省。缺失代表未知，dirty=false 才表示探测时未见修改。datasets 为 null 表示挂载未知，空数组表示无挂载。数组只含 reference、visibility 和可选 version。现有数据集库没有可信版本号，保留挂载引用并显示版本未知，不推测内容版本。

## 启动与后续工单

- #70、#72 在创建新批次时保存 OwnerSubject、Experiment 和 Metadata.Parameters。到号后沿用 checkSubmission 的实际启动路径，或在授权、设备、挂载复核后调用 CaptureTrainingMetadata，再由 startTrainingExec 将快照与启动声明一起提交。#73、#74 只更新生命周期字段。重连或结束时不得从当前实例重算历史版本。
- 镜像为 Docker inspect 的不可变镜像 ID。Git 探测限于个人容器身份和项目目录，最多等待 1.5 秒，只接收 40 或 64 位十六进制提交号和修改标记。成员控制容器与仓库，此信息仅供追溯。无 Git、探测失败或无事件文件时仍可训练。修改状态忽略子模块和平台日志、启动及取消标记。没有收集环境变量、命令、文件列表、原始样本或宿主路径。
- #76 使用 TrainingRun.Run、DirectoryID、Project、NodeID、LaunchDevices 和 StartedAt / FinishedAt 关联事件和设备采样。LaunchDevices 只供服务端使用，device 数量以 metadata.gpuCount 为准。读取工作目录前复核本人权限。
- #81 在受认证的 Pulse 同步中核实 ExternalSub、工作区和当前授权 UUID 后，写入 ResearchBinding。主键 OwnerUUID 对应当前授权，WorkspaceID、DirectionID 和 Direction 为单个主方向的快照来源。登记和提交时记录初始归属，启动前再次 POST /api/internal/compute-sso/status，携带 X-MedAI-SSO-Secret、sub 和 research=true。应答 workspace_id 为正整数，存为十进制字符串。direction_id 与 direction 同时缺失时归入未归类。每次使用本次应答替换绑定并写入批次，核验失败禁止启动，不读取旧绑定。先升级 Pulse 再升级 Compute。
- GET /instance/gpuUsage 在报表授权范围内提供 training.total、groups、runs。direction 精确筛选主方向（含未归类），仅作用于训练统计和相应 CSV 行。成员与节点、设备、日期沿用报表参数。按唯一 run 统计，重试另计。运行中和待核对取当前状态，终态按 FinishedAt 归期。批次训练卡时按运行区间与查询窗口交集乘以匹配设备数估算，与实际分配账目分列。待核对或缺少时间、设备的批次列为卡时未知。Pulse 导师须同时满足报表授权、当前工作区成员、稳定账号和历史工作区一致；无历史工作区的旧批次不跨端展示。
- #84、#85 按 OwnerSubject 与当前授权工作区核对身份和范围，再按 run 去重或关联 experimentId。OwnerUUID 会随授权轮换。无可靠工作区映射时拒绝跨端关联。成员档案接口仅供本人，跨端与导师视图各自重新授权并挑选必要字段，不转发整行、私有挂载、目录、日志或模型。

## 迁移与回退

备份后由 RegisterTables 的 AutoMigrate 增加 training_runs.owner_subject、metadata 和 research_bindings 表。旧行不回填当前版本或方向。旧行用原 OwnerUUID 和 OwnerID 验证，新行同时核对 OwnerID 与稳定的 OwnerSubject。旧行的授权 UUID 已变化时无法自动恢复归属。回退前停止新增提交并完成启动中批次核对，保留新增列、表和工作目录。旧版本不展示快照。

在隔离环境运行 go test -p 1 ./integration -run TestExperiment 和 web 的 experiments、training、workbench Playwright 用例。模拟 Docker 回执仅验证采集边界。真实 Git、镜像和挂载的隔离节点验收另行执行。

查看[训练指标、逐卡显存和事件接入约定](training-series.md)。
