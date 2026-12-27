# 账号计算配额（#19）

管理员在「算力节点 → 计算配额」设置默认额度、个人覆盖或恢复默认值。首次安装和升级不写入示例数值。成员没有有效配置时不能新增占用。未配置额度的管理员本人和无所有者的存量容器保留原有节点准入检查。管理员代操作有归属的实例时，采用所有者的额度。设置为零可禁止某一维度新增占用。下调不会强制停止或删除实例。

## 接口

- GET /api/instance/computeQuota?mine=true 查询本人。管理员省略 mine 可看全部账号及 default，成员只能看到本人。返回 data.hasGPU 和 data.accounts，各行包含 ownerId、username、override、limit、used、reserved、available 和 unverified。limit 为 null 表示未配置，available 为 null 表示未配置或无法核实规格。hasGPU 为 false 时隐藏 GPU 申请和编辑项。
- PUT /api/instance/computeQuota 仅管理员可调用。ownerId 为 0 表示默认值，其他值为平台用户 ID。limit 传完整五维对象，个人恢复默认传 null。以下仅为验收示例。

```json
{"ownerId":0,"limit":{"instances":5,"running":2,"cpu":16,"memoryGiB":32,"gpu":0}}
```

- GET /api/instance/getAvailableNodes 继续使用原预设或自定义参数。可附加 explain=true，在没有合适节点时返回各节点的资源缺口。个人超限返回业务码 7。创建页在请求节点时刷新本人配额，提交仍以服务端检查为准。
- 审计动作 quota.update 使用目标 quota/账号ID/变更内容，恢复时以 reset 结尾。计算额度和节点容量拒绝原因分别为 quota_exceeded、node_capacity。

## 创建重试与中断恢复

成员提交创建或快照恢复时必须携带 `creationRequestId`。使用 1 至 64 个英文字母、数字、下划线或连字符。一次操作生成一个新标识，网络重试沿用原标识。收到重复提示时刷新实例列表核对结果，初始密码不会再次返回。

创建前先登记唯一容器名。服务恢复时核对 Docker 标识、标签、运行身份与工作目录挂载。已运行且核验通过的任务补齐目录关联，不重启任务。确认没有容器或已安全移除未运行容器后释放临时额度，保留已写文件。归属不明、状态不明或节点失联时继续预留并显示待核实原因。管理员应先比对登记与实际容器，避免直接删除记录或重复分配。

沿用 CreateInstance、StartContainer 和 RestartContainer 服务及其现有 provisionMu。后台恢复也必须从这些入口申请，不能直接启动 Docker。Docker 自动重启策略由现有对账逻辑禁用。当前部署只支持单个调度进程。扣减以未删除实例、已保存的规格和 Docker 对账为准，不另存易漂移的计数。确认停止释放算力，删除后才释放实例名额。状态未确认仍预留，规格无法核实时禁止新增。运行中重启扣除自身后重新检查。

权限开关与自助创建的开放由 #23 集成。开放前应配置计算、系统盘和其他必要额度。登录用户 ID 必须由会话确定。浏览器可复用 getQuota、ComputeUsage 和现有创建页的节点查询。
