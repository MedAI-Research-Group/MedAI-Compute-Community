# GPU 自检与维护

此部署适用于 medai 上的 5 张 L20、Ubuntu 24.04 generic 内核和 620-server-open 驱动。其他节点缺省沿用原有的 GPU 校验。平台发布不会自动安装 root 服务。

## 故障处理

守护服务每 30 秒核对设备 UUID、驱动版本、温度、ECC、采集文件及复验服务。采样丢失会触发重新采集，同一服务两次主动恢复至少间隔 120 秒。复验进行中不会被中断。内核与 NVML 不一致时停止已失败服务的重试循环。数量、身份或硬件异常交给管理员核实。启用后缺少自检记录、记录超过 90 秒或自检异常会阻止新 GPU 分配，原有容器、手工隔离和逐卡证明保留各自的校验规则。

管理员从仪表盘 GPU 状态查看最近 30 条事件、手动检测、安排或暂停维护。普通成员看到故障原因和等待窗口。告警位置为仪表盘和宿主机日志。

- 驱动库和已加载模块版本冲突时自动等待维护。已有匹配启动目标时只申请重启，不再安装其他包。
- 正常状态下安排一次维护会检查指定的配套软件包，按 APT 当前软件源的候选版本升级。更新使用固定包名，禁止移除包。升级后重新确认空闲和启动条件。未执行的维护延到下一窗口。
- 默认北京时间 03:00–05:00，可选 02:00–04:00 或 04:00–06:00。窗口最后 5 分钟不启动新的维护操作。升级完成时间取决于下载和系统安装速度。
- 两套 Docker 引擎、平台作业和预留、网页活动、登录会话、用户进程、GPU 用量和设备句柄都参与检查。仪表盘轮询也算网页活动。采样间隔超过 50 秒、检测失败或出现占用，连续空闲 30 分钟计时重新开始。进入维护后再次检查才执行。系统不主动停止现有容器。
- 重启前持久化启动 ID。未切换启动 ID 或新启动自检失败时禁止再次自动重启。恢复自检后仍由平台执行原有的逐卡复验。升级失败时保留锁定标记，先检查软件包和启动项，禁止反复尝试重启。

## 管理员立即重启

在仪表盘的 GPU 状态区域点击“立即重启”，输入“确认重启”并再次确认。这个操作会重启整台宿主机，连接将中断。仅跳过维护窗口和连续空闲 30 分钟的要求，不执行软件包升级。请事先确认成员已保存工作并退出。

手动请求只在当前管理员提交的请求仍有效时生效，有效期 25 秒。核查时允许当前请求及同一账号的仪表盘轮询，其他账号最近 45 秒的访问、进行中的其他操作、活动容器、SSH、GPU 占用和未结束的平台任务仍会阻止重启。宿主机核对两次，失败即取消，不将手动操作排队。自动维护策略独立保留。如连接提前中断，先核对开机时间和故障记录，避免重复提交。

## 宿主机配置与排查

将 scripts/gpu_guardian.py 和 scripts/medai-gpu-upgrade.sh 由 root 安装为 /usr/local/libexec/medai-gpu-guardian.py 和 /usr/local/libexec/medai-gpu-upgrade。安装 deploy/medai-tianqi 下同名的两个 systemd 服务，只有 medai-gpu-guardian.service 随系统启动。将 52medai-gpu-maintenance 安装至 /etc/apt/apt.conf.d/，保留普通安全更新并将内核和驱动更新安排在同一窗口。管理员需定期安排更新，特别是内核或驱动发布安全修复时。

在 /etc/medai-tianqi/gpu-guardian.enabled 登记经核实的 5 个 GPU UUID，每行一个。登记文件和所有可执行文件均由 root 独占写权限。驱动升级脚本将当前版本的 NVML 留在 /usr/local/lib/medai-gpu-guardian/对应版本/libnvidia-ml.so.1。首次接管已冲突的主机时从可信的旧版发行包提取匹配库。它仅供降权诊断进程检查空闲，不修改系统链接，不作为平台可调度证明。无法核实则顺延。

```sh
systemctl status medai-gpu-guardian medai-gpu-metrics medai-gpu-verifier
journalctl -u medai-gpu-guardian -u medai-gpu-upgrade -n 60
cat /run/medai-gpu-guardian/status.json
apt-config dump | grep 'Unattended-Upgrade::Package-Blacklist'
```

紧急暂停可停止 medai-gpu-guardian.service 并保留登记文件，平台会在报告失效后停止新 GPU 分配。已经启动的软件包管理事务应等待完成。修复失败的包管理事务后，需由管理员在服务停止时备份并核对 /var/lib/medai-gpu-guardian/state.json，确认内核、驱动和启动目标安全后再解除 failed 标志。不要删除重启尝试记录。
