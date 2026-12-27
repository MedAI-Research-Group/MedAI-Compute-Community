# 从本人实例打开 JupyterLab

在个人运行身份和网络隔离已启用的实例中，检查 `python3 --version` 为 3.11 或更高，个人 HOME 可写。优先使用管理员预装 JupyterLab 4 和 ipykernel 的镜像。若实例可以访问批准的软件源，请在网页终端运行以下命令。

```sh
python3 -m pip install --user 'jupyterlab>=4,<5' ipykernel
python3 -P -c 'from jupyterlab.labapp import LabApp; import ipykernel'
mkdir -p /data/notebooks
```

在本人运行中的实例卡片或详情选择「打开 JupyterLab」，允许控制台弹出窗口。默认根目录为 `/data`。在「JupyterLab 设置」可指定已有的真实目录，例如 `/data/notebooks`，再点击「打开或重连」。重连时填写相同目录，若要切换目录，请先在原目录下停止服务。目录决定文件浏览器的根位置，内核和终端仍具有本人在实例内的文件权限。只运行可信笔记本。

服务使用实例回环端口 18888。端口冲突时先在实例终端检查占用程序，确认属于本人并保存工作后再释放端口。平台不会接管已有监听器。启动失败时检查安装、目录和可用空间后重试。页面刷新可继续使用同一入口，入口失效后从实例页重新连接。关闭标签页会保留服务和内核。停止服务前请保存文件，停止不会删除工作目录。仅打开页面不算持续活动，存在内核、保存请求、其他进程或探测不完整时会保护实例。请主动关闭不再使用的内核。

## 管理员配置

### 可信网络内的 HTTP 模式

HTTP 会明文传输票据、会话和笔记本内容，能监听或篡改网络流量的人可能取得实例内执行代码的权限。请限制网络访问，涉及敏感数据时使用 HTTPS 或 SSH。仅在控制台通过标准 HTTP 端口和 IPv4 地址访问时可显式开启此模式。工具域名需独立于其他受信站点，配置泛域 DNS 指向反向代理。使用第三方泛域 DNS 还会依赖该服务的解析和可用性。

```ini
MEDAI_COMPUTE_ORIGIN=http://192.0.2.5
MEDAI_TOOLS_DOMAIN=tools.example.net
MEDAI_TOOLS_ALLOW_HTTP=1
```

替换示例地址和域名，安装 [Nginx 工具站点](../deploy/medai-tianqi/nginx-tools-http.conf.example)，与控制台放在同一 Nginx 实例。使用独立的虚拟主机，保留 WebSocket 支持，关闭工具访问日志。工具网关只绑定宿主机回环地址，不发布容器端口。开启 `MEDAI_WEB_HTTPS_ONLY=1` 时 HTTP 配置无效。未配置工具域名时关闭工具入口。

可选的 `MEDAI_TOOLS_BUNDLE_DIR` 指向管理员维护、后端只读的离线依赖目录。按目标镜像的 Python 3.11、3.12 分别准备 `311.tar.gz`、`312.tar.gz`。用匹配的解释器和平台将 JupyterLab 4、ipykernel、TensorBoard 2 及其依赖用 pip 的 `--target` 安装到空目录，检查导入及依赖，再从该目录根打包，保留 share 和 etc 子目录。实例首次打开时用本人运行身份解压到系统盘的 `/tmp/medai-webtools-v1-<版本>`，需约 350 MiB 空间。仅工具和其子进程使用此环境。更新包时请在停止工具后清理对应的实例内缓存。未配置时继续使用镜像和成员已有的依赖。

### HTTPS 模式

仅支持单个 Compute 后端进程。为工具单独准备注册域、泛域 DNS 和泛域 TLS 证书，不要与控制台、Pulse 或任何受信站点共用注册域。下例的域名需替换。后端环境变量如下。

```ini
MEDAI_WEB_HTTPS_ONLY=1
MEDAI_COMPUTE_ORIGIN=https://compute.example.org
MEDAI_TOOLS_DOMAIN=tools.example.net
```

控制台必须使用标准 HTTPS 端口，允许表单提交至 `https://*.tools.example.net`。如果未设置工具域名，入口保持禁用。独立监听器只绑定宿主机 127.0.0.1:18767。仅由本机反向代理转发工具域名，禁止把工具域名指向控制台，也禁止在控制台路径下提供工具页面。不要对公网映射容器端口。以下 Nginx 示例复用部署配置中的 `$medai_connection_upgrade` 映射。

```nginx
server {
    listen 443 ssl;
    server_name *.tools.example.net;
    ssl_certificate /etc/nginx/tls/tools-fullchain.pem;
    ssl_certificate_key /etc/nginx/tls/tools-key.pem;
    access_log off;
    client_max_body_size 64m;
    location / {
        proxy_pass http://127.0.0.1:18767;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $medai_connection_upgrade;
        proxy_buffering off;
        proxy_read_timeout 3600s;
        proxy_ignore_headers X-Accel-Redirect;
    }
}
```

每次进入生成独立随机主机名，控制台通过表单 POST 交付一次性票据，有效期一分钟。工具会话 Cookie 为 Secure、HttpOnly、SameSite=Strict，仅对该主机生效，最多八小时。禁止记录请求体、响应体、凭据和 Cookie。每次请求重验控制台登录、权限、实例归属、容器启动时间、工作目录和挂载。长连接每五秒复核，校验超时四秒。服务退出后撤销入口。工具服务不设置额外登录密码，依赖实例单用户隔离、回环监听与代理鉴权。后端重启时控制流断开会关闭服务和内核，升级前请通知成员保存文件并停止服务。回退时先停服务，再禁用工具虚拟主机和环境变量。

## 隔离验收清单

### #87 自动化证据范围

按本次提交的 GitHub Actions 运行链接、SHA 和各步骤结果登记证据。以下是检查内容，尚未运行、跳过或失败的步骤均不能记为通过。

| 入口 | 通过时可确认的行为 |
| --- | --- |
| `development-tools` | 一次性 CPU 容器以普通用户运行，断开外网，仅挂载四个只读脚本。记录 UTC、镜像 ID、Python、Chromium 和包版本。Chromium 打开合成笔记本，执行得到 42，保存后从磁盘核对执行计数及输出，刷新后在同一内核再次执行得到 56。关闭控制流后检查服务退出且端口关闭。 |
| 同一任务的 `scripts/check-tensorboard.py` | 另行生成两组事件，重复读取第 7 步的 loss 0.25 和 0.75，排除嵌套目录的 0.99，检查空目录与损坏文件。两项工具检查均直连回环，未经过平台授权代理。 |
| `compute` | Go 套件检查闲置规则和会话边界。专用 Docker 步骤配置 SSH 和文件归属，另用缩短窗口、回填时间的样本复核两个真实 CPU 容器，一个保持空闲并停止，一个新增 sleep 进程后跳过。 |
| `release` | 打包网页的工作台、JupyterLab 和 TensorBoard 用例使用合成站点及模拟接口，核对桌面和手机只读边界、操作提示及重连入口。 |

仅在支持 XFS 项目配额、独立 Docker 守护进程和隔离网络的专用一次性节点运行 `scripts/test-docker-medai-tianqi.sh` 的 `supported` 路径，核对 `member OpenSSH and web terminal`、SFTP/SCP 内容及撤权断连子测试结果。常规 CI 的 SSH 配置检查不能证明这些客户端已连接。

### 本次仍需实机补证

记录客户端和镜像版本、UTC 起止时间、匿名实例标识、文件摘要和断连结果。使用临时账号，结束后撤销密钥、关闭服务、清理本次专用资源，核对删除实例后工作目录仍可复用。不要上传凭据、Cookie、笔记本或成员目录。

1. 在隔离环境分别用桌面和手机检查登录、只读及跨账号拒绝，无卡开发、只读挂载、依赖和快照、定时撤销及规格切换。用网页终端和桌面 VS Code Remote-SSH 编辑、执行并重连，和 OpenSSH、SFTP、SCP 核对同一文件摘要。原卡被占后用真实设备验证换卡及旧连接失效。
2. 按真实时间记录约 30 分钟提醒和 60 分钟复核。空编辑器与继续使用、管理员豁免、低利用率加载、活跃内核、检查点写入、缺样及批次变化分别留证。确认活动或状态不明时不会误停。本轮无真实训练或 GPU 观测。

用两个成员账号确认另一账号无法通过复制链接、替换实例 ID 或重放票据访问笔记本。并发打开同一目录应只启动一个服务。测试端口冲突、目录越界、符号链接和安装缺失。真实客户端验收需要在隔离实例中新建笔记本、执行简单算术单元、保存、刷新和重连，并确认停止、撤权、停机、换卡或重建后旧 WebSocket 断开、旧链接失效。检查空页面、执行中内核、保存中和探测失败时的闲置判断。模拟测试不能代替这组实机验收。
