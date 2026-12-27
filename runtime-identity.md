# 新实例的个人运行身份

新建实例前完成以下检查。升级不会重建旧容器，也不会递归修改已有工作目录、数据集或模型。保留原访问策略，成员自助授权由其他任务控制。

## 部署检查

1. 在本机、目录服务、共享存储、容器映射和所有恢复节点统一保留 UID 和 GID 1000001–1999999。两者均为 1000000 加算力端账号主键（1–999999）。另保留 GID 999999 专供容器只读访问获准挂载的数据集和模型版本，禁止授予登录账号、服务进程或其他宿主资源。静态 Go 构建只查询本地用户和组文件，部署人员还须核对 LDAP、SSSD、subuid/subgid 及未登记的已有文件属主。发现冲突时先暂停创建并核对映射，禁止重编账号或放宽目录权限。
2. 使用本地 Linux Docker，确认宿主和容器看到相同的数字身份。未适配 rootless、userns-remap、会重映射身份的挂载或 root squash。创建隔离的 `medai-tianqi` 网络并验证容器间直连受限。审核镜像能以任意数字 UID/GID 启动，禁止声明 `/data` 外的卷。Python 镜像应包含 python3、venv 和 pip。新实例使用 `HOME=/data`，缓存和虚拟环境可放在该目录。显存切分依赖额外宿主机库挂载，个人实例请选择整卡。
3. 将 `EVAL_WORKSPACE_ROOT` 指向专用、受信任、服务可管理的绝对目录。根目录和上级路径禁止成员写入或替换，成员不能在宿主机遍历该根目录。与数据集库和模型库分离，禁用共享默认 ACL 和继承的 setgid。工作目录支持 Unix 属主、权限、硬链接及安全的文件描述符操作。新目录初始权限为 0700，网页新文件为 0600。服务需要切换新文件属主和访问私有文件的能力（Linux 的 CAP_CHOWN、CAP_DAC_OVERRIDE、CAP_FOWNER）。仅在隔离受控的服务环境中按最小范围提供，审查宿主机文件接口和可见挂载，勿把能力授予容器或通过全局放宽权限解决。缺少能力时停止开通。
4. 仅当实例挂载数据集或模型版本时，为容器增加附属组 999999。两者同时挂载时只增加一次。逐项核验账号对资源和版本的访问权限，仅将获准的目录以只读、非递归 bind 挂载。通过 POSIX ACL 或文件属组让该组对挂载目录及子目录仅有 r-x，对普通文件仅有 r--。使用 ACL 时核对有效权限和 mask，并仅在挂载目录内为新增内容设置相应默认 ACL。保留服务原有权限。库根、分类、版本存储和私有账号的父目录继续由服务独占，禁止该组沿宿主路径遍历或访问工作目录。先用合成数据验证读写边界，禁止直接改写存量训练数据。
5. 启用正常表迁移或预先应用等价结构。随数据库共同备份 `runtime_identities`（账号、UUID、Unix 编号各自唯一）和 `work_directories.runtime_id`，文件备份保留数字 UID/GID 和 ACL。删除实例、工作目录或账号不回收身份。拒绝无 UUID、停用、映射冲突或超范围账号。个人目录不能仅修改数据库归属转给其他人。旧目录的运行编号为空，维持原处理路径，另行核对迁移。恢复时先在隔离环境检查目录属主和账号映射。回滚旧服务前暂停新建和个人目录写入，避免旧代码写入共享属主文件。

关联课题组平台的账号以稳定的免登主体生成 UUIDv5，作为运行身份的账号标识。本地账号沿用其账号 UUID。身份绑定仍同时校验本地账号编号和 Unix 编号。角色变化或停用时会话 UUID 会轮换，重新授权后原账号仍能打开自己的工作目录。恢复时保留免登主体，出现绑定冲突须先核对来源。

## 隔离验收

仅在具备上述权限的专用测试节点运行。测试使用临时目录和两个有创建权限的合成账号。镜像需保持运行并提供 sh、id、grep、stat、python3、venv 和 pip。测试会在临时目录内使用数字属组模拟数据集读权限。核对日志中真实 Docker 和 offline Python 子测试均已执行。后者用本地生成的 wheel 离线安装测试依赖。

```bash
cd server
MEDAI_TEST_SSH_DOCKER_IMAGE='local-python-test:latest' CGO_ENABLED=0 \
  go test ./integration -run TestWorkspaceFiles/dataset_container_provisioning -count=1 -v
```

### 双账号网络和系统盘联合验收

在专用 Linux 测试机上，从仓库根目录执行下列命令。测试机需要 Docker Engine 的 overlay2 支持、静态 BusyBox、XFS 和 ext4 工具、loop 设备、nftables、iproute2、systemd-socket-activate、curl 和 Python 3。预先准备上文的常驻 Python 测试镜像。仅运行已审查的测试代码和镜像。

```bash
out=$(mktemp -d)
(cd server && CGO_ENABLED=0 go test -c -o "$out/integration.test" ./integration &&
  CGO_ENABLED=0 go build -o "$out/networkguard" ./cmd/networkguard)
for mode in supported unsupported; do
  sudo bash scripts/test-docker-medai-tianqi.sh "$out/integration.test" "$out/networkguard" local-python-test:latest "$mode" || exit 1
done
```

脚本从本机只读导出指定镜像，在独立的挂载、进程和网络命名空间中启动临时 Docker，使用新建的稀疏文件分别模拟启用项目配额的 XFS 和不支持该限额的 ext4。验收使用合成账号，通过平台接口创建实例，并从两个不同属主的容器检查隔离、受控域名解析、依赖源端口和管理员例外撤回。域名和端口均指向本地测试服务。另用 `scripts/test-network-medai-tianqi.sh` 验证隔离服务重启后保留例外。

支持配额的场景还需要测试机提供 OpenSSH 客户端和 ssh-keygen。测试在独立网络内的回环地址启动临时跳板机，以临时密钥和平台生成的密码登录未挂数据集的成员实例。核对 SSH 用户编号、网页终端读取同一工作文件、密码重置后旧密码及原网页会话失效、公钥撤销后新旧 SSH 连接均失效，以及实例仍在运行。测试结束时随隔离环境清理密钥和账号。
