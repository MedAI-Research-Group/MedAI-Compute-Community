# 用 VS Code 打开自己的算力实例

## 连接前

- 管理员和自助成员均可通过 VS Code 连接自己的实例。先登录算力平台并启动本人实例，无需挂载数据集。新实例默认使用实例密码。仅公钥和双重认证模式需要登记个人公钥。请勿将密码、私钥内容写入配置、脚本或验收记录。
- 本机准备桌面版 VS Code、Remote - SSH 扩展和 OpenSSH 客户端。选择支持对应 VS Code Server 的 Linux 镜像，提供 sh、bash、Python 3、tar、gzip、curl 或 wget 及常用 Linux 命令。镜像须能以分配的非 root UID/GID 执行程序，允许执行工作目录中的 VS Code Server。先在实例终端执行 `id; echo "$HOME"; python3 --version`，确认 UID 非零、HOME 为 `/data`。
- 确认工作目录及系统盘额度充足，网络隔离已就绪。Server、扩展和用户缓存默认随 HOME 写入工作目录，计入本人存储。请管理员按现有策略允许实例下载对应版本的 Server。离线环境可由管理员预置匹配版本。下述步骤不依赖本地 SCP 上传。

## 课题组内部组件缓存

管理员在「系统 → 监控 → 开发环境组件」查看当前节点的 VS Code Server 缓存。支持官方 Stable、Linux x64、glibc 和默认安装目录。常用版本可以用桌面 VS Code「帮助 → 关于」中的 40 位提交 ID 预缓存。每个提交对应 CLI 和 Server 两个压缩包。人数按此缓存版本观察到的不同账号统计，清理时重置。

从平台打开的个人项目完成 SSH 认证后，网关只检查安装脚本开头最多 4 KiB 中的版本和安装模式标记，按原样转发输入，不记录脚本、令牌或密码。普通 SSH 和 SFTP 不经过组件安装。未匹配的客户端、缓存不可用、配额不足或镜像缺少依赖时，继续原生 Remote - SSH 流程。隔离实例无法自行联网时，请先检查管理员页面和工作目录剩余额度。

安装包由管理服务从微软的固定 HTTPS 下载站获取，拒绝跳转，限制大小，核对 Server 提交、稳定版标记和可执行文件。下载后记录的 SHA-256 用于发现本地文件损坏。安装前重新核对个人身份与实例运行状态，使用实例内的非 root 用户解压到 `/data/.vscode-server`，按版本分目录保留，已有程序不会被替换。个人目录占用仍计入个人配额，建议每个版本预留 1 GiB，插件另计。缓存最多保留 6 个版本，闲置 60 天自动清理，清理不涉及个人工作目录。

此功能默认关闭，供使用官方 VS Code 客户端的内部环境按需启用。请核对[微软远程开发使用范围](https://code.visualstudio.com/docs/remote/faq#_license-and-privacy)。发布包不含微软程序，平台不提供安装包下载接口。专用缓存目录应位于工作目录、Web 根目录和发布备份目录以外，仅允许管理服务账号读写。以默认部署为例，创建权限为 0700 的目录 `/data/medai-tianqi/vscode-cache`，属主为 `medai-tianqi`，在管理服务的 systemd 覆盖配置中加入以下内容。

```ini
[Service]
Environment=MEDAI_VSCODE_CACHE_DIR=/data/medai-tianqi/vscode-cache
ReadWritePaths=/data/medai-tianqi/vscode-cache
```

可选的 `MEDAI_VSCODE_WARM_COMMIT` 让服务启动时异步预缓存一个指定提交。应用配置需执行 `systemctl daemon-reload` 并在维护窗口重启管理服务。停用时移除这两项环境设置及对应目录授权再重启。镜像需具备 sh、bash、tar、gzip、mktemp、getconf、GNU coreutils 和 Python 3。新建实例复用镜像提供的依赖，无需在容器创建时下载组件或修改网络规则。

## 配置与连接

在本人实例上选择 **连接 → VS Code**，也可从「SSH连接」面板点击 **VS Code**。平台会核对当前运行身份、`/data` 工作目录、认证条件和网络隔离。就绪后，网页直接把网关地址、端口和本次运行的 SSH 用户名交给 Remote - SSH，无需编辑 `~/.ssh/config`。

允许浏览器打开桌面应用。首次询问远程平台时选择 **Linux**，按 [SSH 连接说明](README.md#使用-ssh-连接本人实例) 核对网关指纹。按提示完成认证后，VS Code 自动打开 `/data`。密码模式使用实例密码，双重认证还需要本机私钥。链接不包含密码或私钥。手机可复制配置到电脑，或使用网页文件和终端。

浏览器无法确认客户端是否安装或登录成功。未唤起时可点击「重新打开 VS Code」。如果浏览器拦截协议、私钥使用非默认路径，或需要特定的 SSH 选项，请展开「打不开 VS Code？」，把「复制配置」的内容放在本机 `~/.ssh/config` 通配规则之前，按需修改私钥路径。若网关显示回环地址，请按管理员提供的授权通道调整 HostName 与 Port。在 Remote - SSH 中选择生成的主机别名，打开 `/data`。

重新开机、换卡、重建或授权变化后，关闭旧远程窗口，再从平台点击 **VS Code** 获取本次运行的连接信息。手动连接的用户需更新旧的主机别名和配置。核对文件时，在原项目保存测试文件，重连后读取并比较文件摘要。

### 手动连接普通 SSH

以下固定别名用于手动登录当前实例，不能替代工作台生成的本次运行配置。

在本机 `~/.ssh/config` 增加独立别名。按「实例管理 → SSH连接」替换地址、端口、用户和私钥路径。

```sshconfig
Host medai-7
    HostName compute.example.org
    Port 2026
    User inst-7
    IdentityFile ~/.ssh/id_ed25519
    IdentitiesOnly yes
    ForwardAgent no
```

在 VS Code 用户设置中合并以下选项，保留其他主机已有配置。

```json
{
  "remote.SSH.remotePlatform": { "medai-7": "linux" },
  "remote.SSH.showLoginTerminal": true,
  "remote.SSH.useExecServer": false,
  "remote.SSH.localServerDownload": "never",
  "remote.SSH.remoteServerListenOnSocket": false,
  "remote.SSH.enableDynamicForwarding": true
}
```

1. 运行命令面板的 **Remote-SSH: Connect to Host...**，选择 `medai-7`，按提示完成认证。
2. 选择 **文件 → 打开文件夹**，输入 `/data`。在远程窗口保存代码并在集成终端运行 `python3 文件名.py`。项目和需要保留的结果放在 `/data`。
3. 用 **Close Remote Connection** 断开，再选同一别名重连。断开不会停机。长训练建议在实例内用 tmux 等独立运行，避免前台进程随终端退出。

支持以 `sh`、`bash` 或相应的 `/bin/` 路径从标准输入运行安装脚本。TCP 通道只接受 `127.0.0.1` 或 `localhost` 的 1024–65535 端口，始终通过目标实例内的 Python 3 连接其 IPv4 回环地址。无需发布 Docker 端口。禁止远程反向监听、Unix 套接字转发和指定内网目标。

## 故障恢复

- 在「输出 → Remote - SSH」查看连接命令。平台链接将本次用户名和网关地址一起交给 OpenSSH，端口单独传递，避免 Remote - SSH 0.128.0 匹配本机同地址的服务器配置后丢弃端口。遇到旧链接或自定义通配规则时，先从平台重新打开，核对命令中的 `-p` 端口和主机指纹。若端口或指纹不符，请取消连接，切勿继续输入密码。
- 如果输出中已有远端安装脚本的 `running`，随后出现 `LocalDownloadFailed`，说明客户端未能下载组件。检查本机访问微软更新站点的网络和代理，或请管理员按该日志的提交号、架构和安装模式预装匹配版本。重置实例密码不能解决下载失败。
- 认证失败时先用 `ssh medai-7` 核对别名、公钥和实例密码。重置后使用新密码。密钥被撤销时登记有效新公钥。权限变化后重新免登并按授权重新登记，停用账号需先由管理员恢复。实例停机或重启后关闭旧连接，待实例运行再重新认证。
- Server 安装失败时在 Remote - SSH 输出中核对镜像兼容性、下载许可、目录执行权限和剩余额度。清理本人不需要的缓存后再试。禁止关闭网络隔离或改用 root。端口失败时确认 Python 3 可用、Server 正在实例内监听 IPv4 回环高端口。不要粘贴包含令牌的完整客户端日志。

## 隔离验收与记录

2026-12-22 在集成提交 `b6bbc984` 验证了 Windows x64 版 VS Code 1.150.0、Remote - SSH 0.128.0 和 OpenSSH 9.5p2。使用临时客户端配置、固定的跳板机主机公钥、个人密钥和实例密码。测试环境通过专用通道连接隔离网络中的跳板机。未使用生产成员账号。Linux x64 的 Python 3.12 实例没有挂载数据集，工作目录采用 XFS 项目配额。预置了同版本的 VS Code Server，关闭了 `useExecServer`。未验收在线安装和其他客户端版本。

在真实编辑器打开 `/data`，新建并保存 Python 文件，集成终端执行后返回分配的非 root UID 和 `/data`。关闭客户端并再次连接后，文件内容和第二次执行结果均与首次一致。Server 目录和可执行文件归属相同 UID/GID，1 GiB 个人额度下使用量约 558 MiB。经 SSH 尝试连接受控的网关管理端口及模拟内网服务，两者均被拒绝。测试后清理了临时客户端配置、密钥、账号及实例。

仅用隔离节点、临时甲乙账号、合成文件及管理员提供的受控服务。先记录日期、提交、客户端系统、VS Code / Remote - SSH / OpenSSH 版本、镜像版本、CPU 架构及网络前提。每项填写通过、失败或未测，附脱敏原因。未实测的版本不作兼容承诺。

1. 甲无数据集实例按上文连接。在 `/data` 创建新的 `remote-check.py`，保存 `print("remote-check-30")`。终端运行 `id; pwd; python3 remote-check.py; sha256sum remote-check.py`，核对输出和个人 UID。核对 Server 进程身份、缓存归属与工作目录用量。断开并重连，再核对文件摘要、运行结果和独立后台任务。用隔离测试额度验证超限时写入失败，原文件可读，释放空间后恢复。
2. 在甲的实例终端运行 `python3 -m http.server 40123 --bind 127.0.0.1 --directory "$(mktemp -d)"`。在本机执行 `ssh -W 127.0.0.1:40123 medai-7`，输入 `GET / HTTP/1.0` 后按两次回车，确认收到甲的 HTTP 响应。停止测试服务后再试应失败。同端口的宿主机或乙服务不得响应。将目标替换为受控宿主机、乙实例及内网服务地址，均应拒绝，服务端计数不增加。另在实例终端验证已允许的下载和受控内网拒绝规则。
3. 用乙的密钥连接甲应失败。分别在连接中撤销甲的公钥、重置密码、停用账号、撤回授权、停机和快速重启。每次先恢复前置条件。核对新的未授权连接被拒，原连接不能新开通道，原会话在 15 秒复核周期及核验耗时内断开。恢复授权后重新连接。
4. 按时间、账号和实例核对操作审计中的 `ssh.login`、`ssh.exec`、`ssh.forward` 和失效时的 `ssh.disconnect`，确认结果与本次场景一致，无命令正文、凭据、文件内容或 Server 令牌。记录客户端结果时仅保留版本、结果、校验结论和必要的脱敏错误。
