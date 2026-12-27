# 算力操作审计（#18）

管理员在「系统 → 操作审计」查询。GET /api/hostSystem/audit 经过 JWT、Casbin、管理员角色检查。可传 account（操作者或所有者的数字 ID）、instanceId、action、result、requestId、start 和 end（RFC3339，含边界）、page（从 1 开始）。每页 30 条，按写入顺序倒序。返回 data.list、total、pageSize。安装升级使用已有 RegisterTables 自动迁移。旧记录未验证归因，不回填或暴露原始载荷。

系统盘限额归入 `quota.update`，目标以 `storage/system-disk/` 开头。网络例外使用 `network.allow` 和 `network.revoke`，统一审计仅保存目标指纹，管理员可在网络策略页核对具体地址。工作目录绑定可按 `directory.bind` 和创建请求号查询。需要与业务操作一起提交的系统事件使用 `audit.RecordSystemTx`。

## 事件约定

- 在 system.ComputeEvent 中使用 actorKind（member、admin、system、anonymous）、actorId、ownerId、instanceId、action、target、result、reason、policy 和 requestId。时间由数据库模型记录。ID 为 0 表示未知或不适用。管理员与所有者不同且所有者已知时显示代操作。
- result 取 success、failure、denied。reason 使用服务端固定代码。HTTP 200 的业务错误也记为失败或拒绝。文件和数据集使用路径指纹，避免暴露路径。严禁传入请求或响应正文、错误原文、用户提供的标识串、凭据、令牌、样本、终端和文件内容。
- HTTP 请求在 middleware.ComputeAudit 生成 UUID，响应头为 X-Request-ID。同一请求每个动作和目标记一次。别名复用同一动作名。批量按目标分别记录，创建和各数据集挂载共用请求 ID。挂载事件表示创建请求中的挂载意图，结果随创建，失败不表示曾实际挂载。终端连接以 Docker attach 成功为准。
- 新增 HTTP 动作时扩展 middleware/compute_audit.go 的路由映射与目标解析，以及 web/src/view/hostSystem/audit.vue 的动作名称。JSON 绑定后用 c.Set("auditID", id) 提供 uint 类型的业务 ID。调用 response.NoPermission 表示拒绝，普通失败使用 response.FailWithMessage，可用 c.Set("auditReason", "quota_exceeded") 指定固定原因码。不要另写操作记录。
- 非 HTTP 策略调用 service/audit.RecordSystem(system.ComputeEvent{Action: "idle.stop", Policy: "idle.v1", Target: "instance/42", InstanceID: 42, OwnerID: 27, Result: "success"}) 并处理返回错误。必填策略，自动设定系统身份。可传同次任务的 UUID，否则自动生成。策略、动作和原因用小写英文代码，目标用资源类型和数字 ID。
- 后续动作建议使用 quota.update、migration.apply、ssh.connect、transfer.upload、transfer.download、snapshot.restore、idle.stop。个人远程会话需要验证实际账号，不能按实例名推断身份或记作系统操作。新增入口用真实请求验证管理员查询、成员拒绝、关联及脱敏。

HTTP 审计写入失败时记录请求 ID 并写入错误日志，已完成的资源操作不会回滚。历史操作表原有正文不在本次迁移清理范围内。
