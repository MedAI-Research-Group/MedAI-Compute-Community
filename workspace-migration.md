# 存量工作目录和实例离线迁移（#22）

仅供本地 Linux Docker、SQLite 单节点的维护人员使用。工具没有 HTTP 入口。先在一次性环境用合成数据完成下列演练。不要直接对生产数据试跑。运行中实例只报告，不会被停机、重启、提交镜像或改写权限。

## 迁移前检查

1. 按 [runtime-identity.md](runtime-identity.md) 和 [storage-quota.md](storage-quota.md) 保留 UID/GID、数据集 ACL 读组和项目号。核实 LDAP、宿主机账号、旧服务数字身份、备份节点和 Docker 用户映射。确认工作区根由维护方独占，没有继承 ACL、子挂载或外部写入。需要项目强制执行、statx、O_TMPFILE、linkat、RENAME_EXCHANGE 和修改数字属主的能力。暂存需要足够的物理空间和个人项目剩余额度。
2. 独立备份一致的 SQLite 数据库（包含未检查点的 WAL 数据）、服务版本与配置、账号主键、免登主体、角色、实例/目录/挂载登记、身份映射、配额、审计、全部工作目录及数据集。按数字属主保留模式、硬链接、ACL、扩展属性和项目配置。单独保存旧容器的镜像、可写层和检查结果。先在隔离副本验证恢复。不得把工作区、数据集、凭据或管理接口打入用于替换的环境镜像。
3. 使用当前版本数据库结构，先完成旧目录登记和账号核对。检查账号启用状态、未复用的主体和本地 UUID。已关联账号的 Account 为稳定主体派生值。历史角色 9001 不会升权。禁止手工替换 Owner 或直接更新 runtime_id。为每个账号设置工作区和系统盘限额并读回内核项目上限。检查网络守护、系统盘探测镜像、节点容量、原规格和 GPU 设备。确认停止状态、禁用旧容器自动重启，核实没有进行中的复制、SSH、定时任务或其他打开目录的进程。
4. 以独立维护进程在与服务和 Docker 相同的路径命名空间中执行。停止平台写入和调度后再次生成最终清单。保持停写直到核验完成。目录锁只互斥迁移工具，不会关闭应用、宿主机进程或 Docker。不要在未隔离的在线目录树上扫描。清单含账号、路径、镜像关联和私有挂载信息，使用受限文件保管。

## 只读预览与逐项核准

从 server 目录构建。以下变量指向恢复演练使用的绝对路径和本地配置。预览以 SQLite mode=ro 打开，不初始化表、不创建容器、不设置项目或额度。输出每行一条 JSON。

```bash
umask 077
CGO_ENABLED=0 go build -o "$OUT/workspace-migrate" ./cmd/workspace-migrate
export EVAL_WORKSPACE_ROOT="$LAB/work" EVAL_DATASETS_ROOT="$LAB/datasets"
export MEDAI_PROJECT_QUOTA=1 MEDAI_NETWORK_SOCKET MEDAI_SYSTEM_DISK_PROBE_IMAGE
tool="$OUT/workspace-migrate"
db="$LAB/platform.db"
"$tool" -db "$db" > "$OUT/before.jsonl"
jq -c 'select(.Reason != "")' "$OUT/before.jsonl"
```

- 对照 Directory、Instance（0 表示闲置）、Node、Owner、Role、Account、Username、Container、User、RecordedState 和 State。只有旧共享 UID 和 GID 与独立记录一致的条目才能核准。核对每个目录的 Bytes、RecordedBytes、Project、Target、LimitGiB、Enforced。ProjectBytes 是同一账号整个项目的内核用量，不得按行相加。Digest 包含相对名称、子项模式、文件内容和内部硬链接关系。根权限迁移后为 0700。审查者需单独比对独立备份中的权限和文件清单。
- 逐项确认 References、Mounts、Resolved 的来源、可见性、目标及原有只读授权。无分类挂载继续按原始相对路径解析，字面名称带 public: 或 private: 也不会变更可见性。工具不会授予数据集 ACL。必须独立核验只读授权、数据集内容、读组有效权限和私有库归属。不能证明来源时不要核准。
- 仅首次 Reason 为空的条目可迁移。running 等待安全停机，already_personal 复核现状。unknown_owner、association_conflict、missing_directory、unregistered、mount_conflict、unknown_container、unsafe_state 等交管理员；混合属主、跨根硬链接、特殊文件、软链接、ACL、能力和子挂载按 unsafe_files 隔离。工具只复制普通文件和目录，不保留时间戳、用户扩展属性或稀疏布局。依赖这些属性的目录应另行处理。quota_unverified 时先核查挂载、强制执行和上限。禁止放宽目录权限或用新账号覆盖旧账号。
- 保存原始 Approval 并把审批人、旧 UID/GID、核准镜像完整 sha256 ID、系统盘大小和备份编号另记入维护记录。Approval 是内容比对值，不是认证令牌。对已停止实例传入经过独立验证的原环境快照，镜像来源及可写层完整性由维护人员负责。不能核实镜像、规格、挂载或其他系统盘额度时保持隔离。

```bash
# ID 为清单中的工作目录 ID
approval=$(jq -er --argjson id "$ID" 'select(.Directory==$id and .Reason=="") | .Approval' "$OUT/before.jsonl")
args=(-db "$db" -offline -directory "$ID" -approve "$approval")
# 已停止实例
"$tool" "${args[@]}" -action apply -image "$IMAGE_ID" -disk-gib "$DISK_GIB"
# 闲置目录使用自己的 ID、approval 和 args，省略镜像与系统盘参数
"$tool" "${args[@]}" -action apply
"$tool" -db "$db" > "$OUT/after.jsonl"
```

每个目标单独执行并留存结果。工具按目录保存 workspace_migrations 日志，核对本地 Docker 其他挂载，在同一文件系统的 Stage 内复制并核对项目、继承、UID/GID 和摘要。已停止实例以相同的实例主键和工作目录绑定新容器，状态为 created。旧容器保留，禁止手动启动。成功为 applied，重复执行为 unchanged，运行中跳过为 skipped_running。失败非零退出。通过管理员审计查询 migration.apply 和 migration.rollback，按 workspace/目录ID、账号、实例和原因核对。审计写入失败时也要重新预览确认实际状态。

## 中断恢复和回退（#34 合约）

1. 保持两个容器均未启动。保留原始清单、数据库中的 workspace_migrations、runtime_identities、instance.migrated_legacy、work_directories.runtime_id、工作目录原路径及同级 .medai-migration-目录ID 两侧的全部内容、旧容器和替代容器。日志固定源路径、审批值、系统盘、镜像和容器 ID。跨 Docker 主机重建导致 ID 改变时，先从迁移前独立备份恢复并重新核准，禁止伪造日志。
2. 中断后使用**原** Approval 和原参数重试。工具依据两侧摘要、项目和身份判断交换是否完成，补齐数据库事务。回退执行 `"$tool" "${args[@]}" -action rollback`，结果为 rolled_back 或 unchanged。对比原登记、旧 UID/GID、目录内容、角色、原容器和挂载。已保留的运行身份不回收。回退后的个人副本仍保留在 Stage 并由内核计量，再次升级复用同一副本。旧目录仍受启动限制。工具不删除任一副本或容器。
3. 只有在替代容器首次启动及开放写入**之前**才能原地回退。摘要、权限、归属、状态或映射发生变化时暂停操作，独立备份两侧，核对新增文件后在空环境恢复。先还原外部文件、数字身份、项目和 ACL，再还原匹配的数据库、容器及策略，最后重新预览。确认审批值、目录关联、项目累计量及两账号权限符合预期再开放入口。不要单独回滚数据库或清除项目上限。
4. 普通 Linux 执行 `CGO_ENABLED=0 go test ./integration -run 'TestWorkspaceFiles/(legacy_activation|migration_preview)' -count=1 -v`。真实演练使用 runtime-identity.md 的隔离脚本，检查 supported 模式中的 `isolated_Docker_system_disk/legacy_migration`。此子测试创建历史账号、只读旧挂载、已停止实例和闲置目录，检查摘要、跨账号读写拒绝、项目计量、重复执行、交换后中断、回退及再次升级。unsupported 模式用于验证配额能力缺失。同一脚本的 supported 模式还会在新建 XFS 上运行 [#34 独立恢复演练](independent-recovery.md)，请单独核对两轮恢复记录。
