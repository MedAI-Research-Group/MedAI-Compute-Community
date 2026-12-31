# MedAI 算力平台社区版

本仓库可独立构建、部署和回退。MedAI-Pulse 仅用于可选的单点登录。详见[独立部署与原地升级](docs/standalone.md)。Go 后端在 `server/`，Vue 前端在 `web/`。

管理员升级前请阅读[存量工作目录和实例离线迁移与回退清单](workspace-migration.md)。先在隔离副本预览归属、挂载和配额，再逐项核准。运行中的旧实例只报告。

首次部署请先阅读 [安全说明](SECURITY.md)，检查 TLS、运行身份、网络隔离和磁盘配额。

在实例卡片中使用笔记本前，请阅读 [JupyterLab 安装、独立域名和验收](docs/jupyterlab.md)。

## 管理员使用自己的实例

管理员打开「实例管理」时默认进入「我的实例」。在这里可以查看个人用量、提交训练、打开 JupyterLab 和 TensorBoard、设置定时关机或查看实验档案。训练和开发工具仍需满足对应的配额、运行身份和隔离要求。

切到「全部实例」可以按创建用户筛选、管理实例和复核闲置提醒。切换视图会清空筛选条件和批量勾选。普通成员只看到自己的开发环境，历史只读账号的权限保持不变。

## 切换运行中实例的规格

在「实例管理 → 切换规格」中选择目标后，点「检查资源」核对进程。检查不会停机。手动切换时，平台会识别处于前台休眠、没有子进程且只带交互或登录参数的 Bash、Sh 和 Zsh 终端。实际切换会断开终端及 SSH 连接，请先保存文件。

发现其他进程时，页面按名称显示数量，隐藏命令行。成员需先结束任务。管理员联系使用者、确认检查点已保存后，可勾选中断确认并选择「强制切换并开机」。此操作会终止进程，审计中单独记录。预留有效期为一分钟，阻塞进程发生变化时需重新检查。登记任务尚未结束或无法核实活动时不能强制切换。自动排队和闲置巡检仍按原规则执行。

## 使用 SSH 连接本人实例

使用桌面编辑器时，请参阅 [VS Code Remote SSH 连接、故障恢复与验收](remote-ssh.md)。

1. 新建实例默认「仅密码」，复制直连命令后输入容器 SSH 密码即可。需要公钥登录时，在「新建容器 → 高级设置」选择「仅公钥」或「公钥 + 密码」。已有实例保留原认证方式，本人可在「SSH连接 → 高级设置」切换并保存，切换会使原连接失效。可在本机用 `ssh-keygen -t ed25519` 创建密钥，选择未使用的文件名并设置私钥口令。进入「实例管理 → 高级设置 → 个人 SSH 公钥」，粘贴 .pub 文件的一行内容。请保管好私钥，每人使用独立的密钥。
2. 在本人的运行实例上打开「SSH连接」，复制直连命令。非默认密钥可用 `ssh -o IdentitiesOnly=yes -i ~/.ssh/id_ed25519 -p 2026 inst-7@compute.example.org`，替换实际路径、端口、实例 ID 和地址。首次连接前向管理员核对主机指纹。
3. 「仅公钥」只需要完成个人签名。「仅密码」和「公钥 + 密码」需要按提示输入实例密码。首次设置或重置时留空可自动生成。启用密码加密保存后，在本人实例的「SSH连接」中点「显示密码」即可查看和复制，再点「隐藏密码」或关闭弹窗即可隐藏。旧版自定义实例密码若超过 72 个 UTF-8 字节，升级后请在「SSH连接 → 重置容器密码」中重设一次。旧版只保存哈希的密码无法直接查看。重置会让原密码失效并断开原连接。管理员也只能查看和重置本人的实例密码。
4. 密码验证按来源地址和实例分别限流，一分钟内累计失败达到 40 次或单个实例达到 10 次后，本窗口内暂停相应的密码验证。登录失败及认证模式变更会记录审计。无需挂载数据集。自助成员需要有效的免登授权、个人运行身份、已核实的系统盘和网络隔离。旧只读账号无法使用。权限或会话版本变更后，重新免登并撤销旧公钥，再登记当前公钥。如实例隔离未就绪，请联系管理员核对迁移状态。
5. 丢失私钥时立即撤销该公钥，泄露实例密码时重置该实例密码。新连接和新通道会重新核验，已连接会话每 15 秒复核一次。断开 SSH 不会停止实例，长任务请使用实例内的 tmux 等工具，避免前台程序因终端断开而退出。

### 部署时启用容器密码查看

服务进程的 `MEDAI_SSH_PASSWORD_KEY_FILE` 应指向独立生成、仅服务可读的 32 字节随机二进制密钥文件。可用 systemd 的 `LoadCredential` 提供，密钥需与数据库分开保管和备份。配置后，新建和重置会同时保存用于登录的密码哈希（不超过 72 字节用 bcrypt，超过时用 Argon2id）与绑定账号、实例及该哈希的 AES-256-GCM 密文。密钥丢失或被替换会导致旧密文无法读取，恢复原密钥或由本人重置后才可查看。路径已配置但文件无效时，新建和重置会失败。未配置时只保存哈希，密码仅在新建或重置成功时返回一次。

查看密码需要当前已登录的本人会话，无需再次输入账号密码。仅在点击时调用 `POST /instance/revealPassword`，返回禁止缓存，审计记录查看人、实例和结果。请通过 HTTPS 或受信任的加密隧道访问，并在离开共享设备前退出登录。

管理员可在「系统 → 操作审计」按 SSH 登录、SSH 终端或凭据变更查询。最近成功登录按 SSH 认证完成时间记录，终端是否连接成功单独记录。

## 从其他服务器直接上传数据集

在「传输中心 → 新建传输」点「使用 SSH 直传」。创建任务后，将专用命令复制到存放数据的 Linux 服务器执行，输入文件或目录路径，并在 SSH 密码提示处粘贴临时上传码。提交清单后保持终端运行，管理员批准后自动上传、校验并入库。无需启动实例。详见[操作步骤和断点续传](docs/transfer-sources.md#从另一台-linux-服务器-ssh-直传数据集)。

## 使用 SFTP 和 SCP 传输文件

用 SFTP 或 SCP 向本人实例的工作目录上传文件，无需提交传输申请。下载也无需审批。上传仍须满足工作目录的身份和硬配额要求，不能覆盖已有文件。下面两种客户端任选一种，若要都试一次，请使用不同的新文件名。将文件导入数据集或模型库仍须通过「传输中心」申请审批。

按上面的步骤登记密钥、启动实例并核对主机指纹。使用 SSH 连接页给出的实例 ID、地址和端口，按提示输入实例密码。下例使用 OpenSSH 9.6p1 客户端验证过的交互式 SFTP 和默认 SCP 模式。两者都使用 SFTP 子系统，不支持旧协议 `scp -O`。远端根目录 `/` 就是该实例的 `/data`，文件也会出现在网页工作目录中。无需挂载数据集，传输入口不开放数据集、宿主机和其他实例的目录。

```sh
sftp -P 2026 -i ~/.ssh/id_ed25519 -o IdentitiesOnly=yes inst-7@compute.example.org
# 在 sftp 提示符下依次输入
put train.py
ls
get train.py train.check.py
bye
# 退出 sftp 后在本地检查
cmp train.py train.check.py
```

```sh
scp -P 2026 -i ~/.ssh/id_ed25519 -o IdentitiesOnly=yes train.py inst-7@compute.example.org:train.py
scp -P 2026 -i ~/.ssh/id_ed25519 -o IdentitiesOnly=yes inst-7@compute.example.org:train.py train.scp.py
cmp train.py train.scp.py
```

支持列目录和整文件传输。先在网页或实例中创建所需目录，清理文件也从这两个入口操作。请勿使用追加、断点续传、远程改权限或递归模式。不支持覆盖已有目标。待交付的暂存文件占用[个人工作目录配额](storage-quota.md)。写入失败或未关闭文件就断线时，已有文件保持不变。达到上限仍可下载，清理后重新上传。管理员可按「文件传输连接」「远程上传」「远程下载」查询结果，目标按工作目录编号和路径指纹记录。

隔离验收需要测试机提供 `ssh`、`ssh-keygen`、`sftp` 和默认使用 SFTP 的 `scp`。普通 Linux 测试在 `server` 内运行 `go test ./service/jumpbox -run TestInstanceSSHLogin -count=1 -v`，核对 OpenSSHTransfers 子测试没有跳过。它使用回环地址、临时密钥、临时目录和模拟 Docker 接口。真实成员 UID/GID、容器可见性、容器预分配挤占额度后上传失败、原件下载、清理重试及管理员审计由[隔离 Docker 验收](runtime-identity.md)的 supported 模式覆盖。

## 构建与验证

在 Linux 上使用 Go 1.27.5、Node.js 24、npm 和 Python 3.12。从仓库根目录运行算力端的全量 Go 测试。

```bash
(cd server && CGO_ENABLED=0 go test ./... -count=1)
```

浏览器回归测试运行前端构建产物，使用模拟接口验证管理员、成员、数据集、容器创建和手机导航。首次运行先安装 Chromium。

```bash
(
  cd web
  npm ci
  npm exec -- playwright install --only-shell chromium
  VITE_HOST_FILES_SSH_TARGET=compute-example npm run build
  npm run test:e2e
)
```

Ubuntu 上可为 Chromium 安装命令加 `--with-deps`，同时安装系统依赖。GitHub Actions 的 `release` 作业从 Git 提交构建一次发布包，校验后解压，再用 `PLAYWRIGHT_WEB_ROOT` 指向包内的 `web` 目录验证登录。完整发布还会运行全套浏览器回归测试。`compute` 作业并行执行全量 Go 测试。

用以下命令从指定 Git 提交生成 Linux amd64 发布包。发布包不包含实际站点配置，部署时按下文配置。省略第二个参数时，发布包写到仓库根目录的 `dist/medai-tianqi/`。

```bash
bash scripts/build-medai-tianqi.sh HEAD
```

发布包包含 Go 二进制、Vue 静态资源、算力端源码归档、`REVISION` 和文件校验和。

管理员可在「用户与权限」为单个[本地成员开通或撤销自助权限](docs/standalone.md#为本地账号开通自助权限)。本地成员使用原登录账号和密码，无须绑定周报账号。历史本地账号默认保持只读。

## GPU 归属和借用

组内同时使用公共卡和成员贡献的显卡时，管理员可在「算力节点 → 显卡归属」按 UUID 配置。启用前请核对[八卡分组、个人额度和收回流程](docs/gpu-sharing.md)。借用贡献卡的实例可能随时被整机关机。

## 隔离环境中的 GPU 监控

管理员可按[贡献卡单向共享说明](docs/gpu-sharing.md)设置显卡归属。该说明也介绍了成员借用、贡献者收回和预留计时规则。

默认由服务直接运行 `nvidia-smi`。启用 `PrivateDevices=yes` 时，可在宿主机单独采集，无需向网页后台或学生容器开放显卡设备。先确认宿主机 `nvidia-smi` 能看到全部显卡，部署支持快照的后端后，在仓库根目录执行以下命令。重启管理服务会断开当前终端连接。

```bash
sudo install -m 0644 deploy/medai-tianqi/medai-gpu-metrics.service /etc/systemd/system/
sudo install -D -m 0644 deploy/medai-tianqi/gpu-metrics.conf.example /etc/systemd/system/medai-tianqi.service.d/85-gpu-metrics.conf
sudo systemctl daemon-reload
sudo systemctl restart medai-gpu-metrics.service
sudo systemctl restart medai-tianqi.service
sudo -u medai-tianqi cat /run/medai-gpu-metrics/gpus.csv
```

管理服务通过 `Wants` 随启动拉起采集服务。采集进程每隔 5 秒原子替换一次 CSV 文件，只包含编号、型号、已用和总显存、利用率及温度。配置 `MEDAI_GPU_METRICS_FILE` 后，快照缺失、格式错误或超过 15 秒未更新时返回空列表。可用 `journalctl -u medai-gpu-metrics.service` 排查采集异常。

## 服务器部署

### 主站自动发布

主仓库推送到 `main` 后，GitHub 托管机器构建一次。等 `medai-tianqi` 工作流的四个验证作业通过，`publish` 再核对分支最新提交，取出同一次运行的发布包并校验。分支推送、PR 和手动触发的验证不会发布。GitHub Pages 仅分发经过 Fernet 认证加密的清单和包。工作流成功表示分发完成，线上版本以服务器的 `REVISION` 和健康检查为准。

**后端快速通道**随 `main` 推送自动选择，无需额外命令。只有本次推送的全部改动都属于 `server/service/` 下的 Go 文件或 `server/integration/` 下的 `*_test.go` 时，才会尝试复用前端。工作流检查推送前后的完整差异、提交祖先关系和 `web` 源码树，再从推送前那个版本成功的主站工作流中取回发布包，核对产物摘要、版本和文件清单，只复用尚未注入站点配置的前端。

快速通道跳过 Vue 构建和使用模拟接口的整套浏览器回归。当前提交的后端、源码归档、版本号和校验文件仍重新生成。全量 Go 测试、容器与网络检查、真实登录与重启验证、回滚演练和线上备份照常执行。任何必需检查失败都会阻止发布。

前端、接口层、依赖或部署流程有改动，或前次构建尚未成功、产物过期、下载超时或校验失败时，自动改走完整流程。在 `release` 作业摘要中查看所选通道。要强制完整发布，在推送的最后一条提交消息中加入 `[full-release]`，或将仓库 Actions 变量 `MEDAI_FULL_RELEASE` 设为 `1`。

服务器每分钟检查一次，网络错误自动重试。安装会重启管理服务，断开平台 SSH 和网页终端连接，容器继续运行。失败回退后同一次发布不会反复重启。修复后可在 Actions 重新运行最新主分支推送的所有作业。要暂停自动安装，创建 `/etc/medai-tianqi/delivery/paused`，恢复时移除。手工回退前先暂停并确认没有正在执行的安装。

```bash
systemctl status medai-delivery.timer
sudo journalctl -u medai-delivery.service -n 40
cat /data/medai-tianqi/REVISION
curl -fsS http://127.0.0.1:18880/health
```

重建主站分发配置时，在仓库启用 Actions 模式的 Pages，将 `github-pages` 环境限定到 `main` 分支。用 `cryptography.fernet.Fernet.generate_key()` 新生成专用密钥，存入该环境的 `DELIVERY_KEY` 和服务器 `/etc/medai-tianqi/delivery/key`。密钥不得入库。服务器需安装 `python3-cryptography` 和 curl。在该 root 专属目录中放置 `scripts/delivery.py`、经审核的 `scripts/deploy-medai-tianqi.sh`（命名为 `deploy.sh`）及设置下述数据集环境变量的 `site.env`。这些文件仅由管理员更新。将 `deploy/medai-tianqi/medai-delivery.{service,timer}` 安装到 `/etc/systemd/system/` 后执行 `sudo systemctl daemon-reload` 和 `sudo systemctl enable --now medai-delivery.timer`。保留 `/var/lib/medai-delivery/attempted` 中的工作流运行序号和重试序号，以拒绝旧包。

### 通过 Windows 本机中转发布包

主站服务器仍每分钟从 Pages 读取并认证小清单。发现新版本后，服务器只把加密包的 SHA-256 写入 `/var/lib/medai-relay/request`。本机计划任务每分钟通过 SSH 检查一次请求，分段下载密文，核对摘要，再通过 SSH 发送。服务器再次核对摘要、解密并检查版本，沿用原有的备份、健康检查与回退流程。发布密钥仅保存在 GitHub 发布环境和服务器上。

服务器启用中转时，以管理员身份安装审核过的脚本。将下方的 `relay-user` 换成 SSH 账号，使用该账号独享的主组。保留原有的 `site.env`、部署脚本、定时器、密钥和发布记录。

```bash
user=relay-user
group=$(id -gn "$user")
sudo install -d -o root -g "$group" -m 2750 /var/lib/medai-relay
sudo install -d -o "$user" -g "$group" -m 0700 /var/lib/medai-relay/inbox
sudo install -o root -g "$group" -m 0640 scripts/relay_receive.py /var/lib/medai-relay/receive.py
sudo install -o root -g root -m 0700 scripts/delivery.py /etc/medai-tianqi/delivery/delivery.py
```

在 Windows 上用当前用户确认 `ssh -o BatchMode=yes medai-campus` 可免交互登录且主机密钥已核对。使用 PowerShell 7、Python 3.12、Windows OpenSSH 和系统 curl。在仓库根目录运行以下命令可安装或更新任务。

```powershell
pwsh -NoProfile -File scripts/install-delivery-relay.ps1
Get-ScheduledTaskInfo -TaskName MedAI-Compute-DeliveryRelay
Get-Content "$env:LOCALAPPDATA\MedAI-Compute-Community\DeliveryRelay\relay.log" -Tail 10
```

任务在当前 Windows 用户登录后运行，锁屏期间仍可工作。它从本机应用数据目录运行独立副本，使用普通 SSH 权限。电脑休眠、注销或断网时，服务器等待 120 秒后自行从 Pages 下载。若要永久恢复服务器直连，先禁用本机计划任务，在无发布进行时将服务器的 `/var/lib/medai-relay` 目录改名移出原路径。

在无待发布版本且定时任务空闲时，可用下列命令核对当前线上版本的中转路径。验证模式要求真实 SSH 上传成功并比对已安装文件，不会安装、重启平台或改变发布记录。

```bash
sudo /usr/bin/python3 -I /etc/medai-tianqi/delivery/delivery.py verify-relay
```

### 手动安装与回退

首次部署或升级前，请对每个计算节点运行 `bash scripts/deploy-medai-tianqi.sh --check-docker`。使用下载的发布包时，在解压目录运行 `bash deploy-medai-tianqi.sh --check-docker`。检查使用当前 Docker 上下文，专用引擎需指定对应的 DOCKER_HOST。部署命令本身不会自动检查或升级引擎。详见[引擎补丁要求](SECURITY.md#docker-engine)。

参考部署使用 `medai-tianqi` systemd 服务和 Nginx。`deploy/medai-tianqi/` 提供服务、反向代理、应用配置和 SSO 环境文件的示例。已有部署继续读取 `/data/medai-tianqi/data/config.yaml` 和 `/etc/medai-tianqi/sso.env`。在私有应用配置中设置 JWT 签名密钥，在 `0600` 环境文件中设置免登共享密钥。配置项见 [MedAI-Pulse 部署文档](docs/standalone.md)。

从 `main` 上整体通过的 `medai-tianqi` 工作流下载 `medai-tianqi-release-<提交 SHA>`。产物含发布包、同提交的部署脚本和两者的 SHA-256 校验和。CI 用测试域名验证解压副本，不向发布包写入站点配置。

```bash
gh run download "$run_id" --name "medai-tianqi-release-$revision" --dir "$release_dir"
(cd "$release_dir" && sha256sum -c SHA256SUMS)
```

将下载的文件上传到算力服务器。**从旧版升级前**，请把原有登录地址和 SSH 目标迁移到主机的 `/data/medai-tianqi/web-config.json`（root 所有，权限 0600）。部署脚本校验发布包后，将下列可选字段写入待发布的网页，未配置时通用包仅支持独立登录，不显示整机 SSH 入口。所有字段都能被浏览器读取，禁止填写密钥或密码。配置文件保留在网页目录之外。

```json
{
  "computeOrigin": "https://compute.example.org",
  "pulseUrl": "https://pulse.example.org",
  "sshTarget": "compute-example"
}
```

把 `dataset-operator` 换成已有的非 root 数据集管理账号，在发布文件所在目录校验并运行同包脚本。

```bash
sha256sum -c SHA256SUMS
sudo MEDAI_DATASET_ADMIN=dataset-operator bash deploy-medai-tianqi.sh "medai-tianqi-$revision.tar.gz"
```

脚本校验发布包，停服务后将上一版程序、网页、源码归档和运行数据备份到 `/data/medai-tianqi-backups/`，随后安装并检查本机 `/health`。健康检查通过后，在 `/data/medai-tianqi/REVISION` 写入部署提交。部署失败时恢复上一版程序、网页和源码归档。数据快照保存在该次备份中。

发布作业还会在独立的文件系统和网络命名空间中调用同一份部署脚本。测试健康端点给候选版本返回 HTTP 503，再核对旧版文件、版本记录、测试数据和恢复后的健康检查。

数据库快照包含工作目录归属和数据集挂载记录。恢复到新存储时，应用数据目录之外的工作目录和数据集文件需要从存储备份恢复到对应位置。

### 实例网络隔离

发布产物附带独立的 `networkguard` 和校验和。常规应用升级不会安装或启用它。网络策略只适用于专用网桥，原有训练实例需要单独迁移。管理员在「系统 → 监控 → 实例网络策略」核对服务状态、添加或撤回单个 IPv4 与 TCP 端口例外。例外适用于节点上的全部隔离实例，撤回会影响已有连接。

1. 在隔离测试机上核对 `br-medai17`、子网 `172.30.17.0/24` 和 nftables 的 inet、bridge 两张 `medai17` 表均未被其他服务占用。检查内核和 nft 命令支持两种表。预先核实 DNS 和依赖镜像由管理员控制，且不开放代理或管理接口。
2. 在发布包目录校验 `sha256sum -c SHA256SUMS`，将 `networkguard` 安装为 root 所有、权限 0755 的 `/usr/local/libexec/medai-networkguard`。在 `/etc/medai-tianqi/network.env` 分别设置 `MEDAI_NETWORK_DNS` 和 `MEDAI_NETWORK_MIRROR` 为批准的 IPv4 地址。默认仅放行指定解析器的 TCP/UDP 53 和镜像的 TCP 443。
3. 单独建立名为 `medai-isolated` 的 Docker bridge 网络，使用上述子网，指定 `com.docker.network.bridge.name=br-medai17` 和 `com.docker.network.bridge.enable_icc=false`，关闭 IPv6。仅允许受管实例接入。将部署示例的 `medai-network.socket` 与 `medai-network.service` 安装到 systemd，重载单元并启用这两个单元。仅给网络服务授予网络管理能力。
4. 确认隔离服务可用后，给算力服务配置 `MEDAI_NETWORK_SOCKET=/run/medai-network.sock`。重启算力服务前完成存量迁移检查。策略就绪仅说明规则匹配，创建、启动及连接还需检查 Docker 网络和实际实例配置。
5. 在仓库根目录执行 `sudo bash scripts/test-network-medai-tianqi.sh /usr/local/libexec/medai-networkguard`，用无外网路由的临时命名空间验证防火墙。另按 `server/cmd/networkguard/verify_fixture.py` 说明，在专用离线 Docker 测试机用两个实例验证授权前后、重启和撤回。两项结果分开记录。

回退时先关闭自助入口，排空隔离实例，备份策略与审计记录，停用服务与套接字。仅清理本服务独占的网桥和规则表。恢复上一个管理员配置，禁止清空宿主机规则或将运行中的训练实例直接切换到旧网络。

#### 专用引擎的可选公网出口

课题组节点使用独立网络命名空间，`medai-network.service` 与 `medai-engine.service` 共用网络。默认策略不变。启用 `-public-web` 后，实例可通过专用链路访问公网 IPv4 的 HTTP 和 HTTPS（TCP 80、443）。实例原有的 DNS 地址 `192.0.2.53` 由宿主机转发至 `114.114.114.114`（TCP/UDP 53）。宿主机、其他实例、私网、链路本地和本校网段 `202.201.0.0/16` 仍受限制。科研服务例外也受宿主机出口过滤。仅向外发起连接，不发布容器端口。下载软件时注意数据外发风险，禁止上传未获授权的研究数据。

1. 仅用于上述专用节点。确认引擎无默认路由，宿主机有单一上行接口，双方已启用 IPv4 转发，宿主机已有 Docker 的 `DOCKER-USER` 链。核对本站 DNS、内网范围和 `169.254.217.0/30` 地址段，其他站点部署前应调整出口规则和测试。
2. 选用通过 `scripts/test-network-web.sh` 的发布包，核对校验和并备份旧版守护程序。将包内 `networkguard` 和同一提交的 `deploy/medai-tianqi/medai-web-egress` 分别安装到 `/usr/local/libexec/medai-networkguard` 和 `/usr/local/libexec/medai-web-egress`，均由 root 持有，权限 0755。将同目录的 `public-web.conf` 安装到 `/etc/systemd/system/medai-network.service.d/`，将 `medai-web-egress.service` 安装到 `/etc/systemd/system/`。
3. 执行 `systemctl daemon-reload`、`systemctl restart medai-network.service`、`systemctl enable --now medai-web-egress.service` 和 `systemctl start medai-tianqi.service`。无需重启 Docker。核对网络策略、实例 DNS 和 HTTPS、平台健康检查。策略就绪仅表示规则加载成功，外部站点仍取决于上游网络。
4. 单独回退出口时，先执行 `systemctl disable --now medai-web-egress.service`，移除上述 `public-web.conf`，恢复备份的守护程序，重载 systemd，重启网络策略并启动平台服务。出口服务只清理自己的虚拟链路、两条 Docker 转发规则和 `inet medai_web` 表。保留原隔离网桥与实例。

### 整机文件管理

整机文件管理通过 SSH 隧道连接 Cockpit Files。Linux 管理员可以启用「管理访问」，浏览 `/`、编辑文本文件、重命名和删除文件。Ubuntu 24.04 首次安装时，先配置回环监听，再安装并启用 Cockpit。

```bash
sudo install -D -m 0644 deploy/medai-tianqi/cockpit-listen.conf /etc/systemd/system/cockpit.socket.d/medai-loopback.conf
sudo systemctl daemon-reload
sudo apt-get install -t noble-backports --no-install-recommends cockpit-ws cockpit-bridge cockpit-system cockpit-files
sudo systemctl enable --now cockpit.socket
```

在主机的 `web-config.json` 中设置 `sshTarget`，例如 `compute-example`。管理员可以在「系统 → 文件 → 整机文件管理」复制本机 SSH 命令并打开文件管理。登录和提权使用服务器账号的 Linux 权限。

### 个人运行身份

创建新实例前请按[运行身份部署与验收说明](runtime-identity.md)预留 UID/GID，核对工作目录权限和数据集 ACL。

### 工作目录文件

自助成员可从「实例管理 → 文件」打开本人的 /data，或在「工作目录」点击目录名。停机后仍可操作，删除实例后可从工作目录页打开闲置目录。支持预览、下载、上传、新建、编辑文本、在同一工作目录内移动和删除。更改归属和永久删除整个工作目录仅限管理员。历史只读账号和未迁移个人运行身份的目录保留只读访问。

上传到本人工作目录无需审批。单个文件不超过 100 MiB 时，可点「上传」或直接拖入文件。更大的文件或整个文件夹请点「大文件或文件夹」，在传输中心选择文件并创建传输，再点「开始上传」。从工作目录导入数据集或模型库仍须审批，详见[传输中心的审批和存储规则](docs/transfer-sources.md)。

新增写入前需启用[存储硬配额](storage-quota.md)。达到上限时请先下载需要保留的文件，删除不再需要的产物，关闭仍占用已删文件的进程后重试。网页保存需要暂存空间。若提示硬配额未生效，请联系管理员核查目录迁移和项目配额。

### 数据集库

systemd 服务从 `EVAL_DATASETS_ROOT` 读取共享数据集库位置，默认使用 `/data/datasets`。首次部署时脚本使用 `setfacl` 初始化该目录。目录使用 `medai-tianqi:medai-tianqi` 和 setgid，默认 ACL 授予 `MEDAI_DATASET_ADMIN` 指定的账号和服务组读写及目录遍历权限。请在更改位置时使用真实的绝对目录，并让部署命令与 systemd 单元使用相同的 `EVAL_DATASETS_ROOT`。

更新已有安装时，将 systemd 示例中的 `EVAL_DATASETS_ROOT` 和 Nginx 的上传配置合并到现有配置。执行 `systemctl daemon-reload` 和 `nginx -t`，再部署发布包并重载 Nginx。单个文件上限为 100 MiB，代理允许 101 MiB 请求体以容纳表单头。

「数据集」提供公开数据集和私有数据集。所有已登录成员可浏览公开数据集，由管理员维护。每个账号可管理自己的私有数据集。管理员还可在资源库和数据集库按名称或归属账号查找其他账号的私有数据集，查看简介、版本、文件数和大小。管理员仅在审核公开申请时可预览相应版本的文件。管理员和已获授权的自助成员都能从仪表盘或实例页新建容器。可以不挂载数据集，也可以组合挂载公开数据集和本人的私有数据集。成员新建时仅接受带 public: 或 private: 前缀的库内引用。

成员须有个人运行身份、可用的隔离网络、计算配额、工作目录硬配额和系统盘额度。请先核对 [运行身份](runtime-identity.md)、[计算配额](COMPUTE_QUOTA.md) 和 [持久存储](storage-quota.md)。选择已上架的本机镜像和预设规格，或在额度内自定义规格。只有一台符合条件的主机时，平台自动选中它。有多台时，请手动选择。提交时平台重新核对可用资源，建立独立的 /data 目录。请在创建成功时保存实例密码，遗失后可在 SSH 连接窗口重置。

前端同时检查会话中的自助角色和 canCreateInstances。POST /api/instance/createInstance 从会话确定所有者，拒绝成员提供的查询参数、身份、设备和宿主机路径等额外字段。同一所有者重复提交已完成的 creationRequestId 时，请先刷新实例列表。服务端不会再次返回初始密码。

新挂载按类别只读接入 `/datasets/public/<相对路径>` 或 `/datasets/private/<相对路径>`。存量挂载沿用 `/datasets/<相对路径>`。将计算产物写入实例的 `/data` 工作目录，保留已挂载数据集的来源目录供容器重启使用。

在「资源库」中选择数据集或模型，可按公开、私有筛选。自助成员可直接申请将本机文件上传为新的公开资源，需确认公开共享授权和脱敏。管理员批准后，在传输中心开始上传，校验入库后全体成员可见。已有私有资源仍可通过详情页另行申请公开。

在资源库卡片右下角选择「追加文件」。公开数据集和模型保留当前版本号，成员提交清单后由管理员审批，管理员可直接上传。每次最多新增 10 万个文件，按新增大小预留空间。原地登记的大型公开数据集无需重传、扫描或复制原文件。通过校验后，所有挂载该版本的实例都会在原只读目录看到新增文件，无需重启。请确认新增内容已脱敏并取得公开共享授权。与已有文件或目录冲突时请先改名。

私有数据集和模型的「追加文件」以当前显示的版本为基础，只需上传新增文件。审核、校验和入库完成后，挂载该版本的实例会在原只读目录看到新增文件，连续追加也会同步，无需重启。「上传完整新版」只收录本次提交的文件，不会改变已有挂载。两种方式都生成独立版本，资源库保留旧版清单，存储按完整新版预留。文件夹上传保留所选目录内的相对路径。

在 VS Code 或实例终端打开 `/data` 时，已挂载的数据集和模型分别通过 `datasets` 和 `models` 软链接访问。它们指向容器内的 `/datasets` 和 `/models`，保留原有只读权限，不复制文件。遇到同名文件或目录时，平台改用 `datasets-mounted` 或 `models-mounted`。两个名字都被占用时保留原内容，请直接使用容器内的挂载路径。网页工作目录和 SFTP 仍限制在工作目录内。

私有资源挂载通过硬链接共用已校验的文件，挂载本身只增加目录和记录的开销。VS Code 未显示新增文件时可刷新资源管理器。已经缓存文件清单的程序需自行重新扫描目录。升级前直接绑定到旧版目录的容器保持原绑定。

系统盘配额由 Docker 存储驱动执行，配置配额失败时容器创建会终止。工作目录使用宿主机存储，个人硬配额覆盖该账号的活动和闲置工作目录。使用有数据盘容量要求的预设前，需将该预设调整为使用共享空间。
