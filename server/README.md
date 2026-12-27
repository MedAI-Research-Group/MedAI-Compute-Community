# Docker GPU Manage（服务端）说明

本项目基于 tianqi，提供面向 GPU 工作负载的 Docker 实例生命周期管理与监控能力，支持远程 Docker 主机（含 TLS 双向认证）、GPU 分配、显存分割（HAMi）、系统/数据盘配置、容器日志与运行指标采集等。

后端核心容器管理逻辑位于：backend/service/instance/docker.go

- 关键结构体与服务
  - DockerService：容器连接、创建、启停、删除、日志与指标采集
  - ContainerConfig：创建容器时的规格描述（CPU/内存/磁盘/GPU/显存分割等）

## 功能特性

- 远程 Docker 连接
  - 支持 DOCKER_HOST=unix:///var/run/docker.sock 或 tcp://host:port
  - 支持 TLS 双向认证：CA、Client Cert、Client Key 通过数据库字段内联存储与加载
  - 提供 TestDockerConnection 用于连通性自检（cli.Ping）

- 容器生命周期管理
  - CreateContainer：根据镜像与产品规格创建并启动容器
  - StartContainer/StopContainer/RestartContainer：启停与重启
  - DeleteContainer：删除容器并清理其命名数据卷（/data 挂载的卷）

- 资源与规格配置
  - CPU：--cpus（通过 HostConfig.NanoCPUs 实现）
  - 内存：--memory=NGB
  - 系统盘按 GiB 设置 Docker StorageOpt.size。探测、配置或检查失败时拒绝创建。
  - 数据盘：创建命名卷 <name>-data 并挂载到 /data
  - GPU：--gpus N（通过 DeviceRequests，nvidia 驱动）

- 显存分割（HAMi）
  - 支持在产品规格开启 SupportMemorySplit 时，自动挂载 HAMi 库目录并设置环境变量：
    - LD_PRELOAD=/libvgpu/build/libvgpu.so
    - CUDA_DEVICE_MEMORY_LIMIT=<显存容量>g
    - CUDA_DEVICE_SM_LIMIT=<显存容量/单卡总容量>
  - HamiCore 路径默认 /root/HAMi-core/build，可在计算节点上通过字段配置覆盖

- 运行状态与日志
  - GetContainerStatus：读取容器状态（running/exited/…）
  - SyncContainerStatus：将状态同步回数据库字段 container_status
  - GetContainerLogs：获取容器标准输出/错误日志，支持 tail 与 timestamps

- 指标采集（CPU/内存/PIDs/GPU）
  - 优先通过 docker stats --no-stream --format {{json .}} 获取 CPU/内存/PIDs
    - 远程 TLS 模式会自动临时写入 ca.pem/cert.pem/key.pem 并设置 DOCKER_HOST、DOCKER_CERT_PATH、DOCKER_TLS_VERIFY
  - 额外采集 GPU 显存大小与利用率：
    - 首选容器内 nvidia-smi（兼容多 GPU、多行、带/不带单位）
    - 若容器内不可用，尝试宿主机 nvidia-smi + 环境变量 NVIDIA_VISIBLE_DEVICES 兜底
    - 再兜底读取 CUDA_DEVICE_MEMORY_LIMIT 环境变量，仅返回总显存大小
  - 指标结果缓存 30 秒（减少系统开销）

## 关键数据模型字段（节选）

- 计算节点 computenode.ComputeNode
  - DockerAddress：Docker 连接地址（如 tcp://10.0.0.5:2376）
  - UseTls：是否启用 TLS
  - CaCert / ClientCert / ClientKey：TLS 所需证书内容（PEM）
  - HamiCore：HAMi 核心库目录（默认 /root/HAMi-core/build）
  - MemoryCapacity / GpuCount：用于计算单卡显存容量（用于 CUDA_DEVICE_SM_LIMIT）

- 镜像 imageregistry.ImageRegistry
  - Address：镜像地址（如 registry.example.com/ns/image:tag）

- 规格 product.ProductSpec
  - CpuCores / MemoryGb / SystemDiskGb / DataDiskGb / GpuCount
  - SupportMemorySplit / MemoryCapacity（显存分割相关）

## 使用示例（伪代码）

```go
svc := &instance.DockerService{}
ctx := context.TODO()

// 1) 测试 Docker 连接
ok, msg := svc.TestDockerConnection(ctx, &computenode.ComputeNode{
    DockerAddress: ptr("tcp://10.0.0.5:2376"),
    UseTls:        ptr(true),
    CaCert:        ptr(caPEM),
    ClientCert:    ptr(cliCertPEM),
    ClientKey:     ptr(cliKeyPEM),
})
if !ok { log.Fatal(msg) }

// 2) 由镜像与产品规格构建容器配置
cfg := svc.BuildContainerConfig(image, spec, node, svc.GenerateInstanceName("demo", 123))

// 3) 创建并启动容器
id, err := svc.CreateContainer(ctx, node, cfg)
if err != nil { log.Fatal(err) }

// 4) 获取日志与指标
logs, _ := svc.GetContainerLogs(ctx, node, id, "100")
stats, _ := svc.GetContainerStats(ctx, node, id)

// 5) 删除容器（并清理命名数据卷）
_ = svc.DeleteContainer(ctx, node, id, cfg.Name)
```

提示：GetContainerLogs 的 tail 参数可设置为 "100"、"200" 等；指标采集需要本机可执行 docker（CLI），以及容器或宿主具备 nvidia-smi。

## 注意事项

- 启用系统盘硬限制前需完成下方的写入验证。
- GPU 指标采集需满足以下至少一项：
  - 容器内已安装 nvidia-smi；或
  - 服务与 Docker 宿主同机且宿主安装 nvidia-smi；并且容器配置了 NVIDIA_VISIBLE_DEVICES
- 启用 TLS 时需确保证书正确匹配目标 Docker 守护进程
- 删除容器会尝试清理挂载的命名卷，请谨慎操作

## server 项目结构

```shell
├── api
│   └── v1
├── config
├── core
├── docs
├── global
├── initialize
│   └── internal
├── middleware
├── model
│   ├── request
│   └── response
├── packfile
├── resource
│   ├── excel
│   ├── page
│   └── template
├── router
├── service
├── source
└── utils
    ├── timer
    └── upload
```

- 目录说明
  - api：接口层
  - config：配置结构体，与 config.yaml 对应
  - core：核心组件初始化（zap、viper、server）
  - docs：swagger 文档
  - global：全局对象
  - initialize：router、redis、gorm、validator、timer 等初始化
    - internal：仅供 initialize 调用的内部实现（如 gorm logger）
  - middleware：gin 中间件
  - model：数据库模型
    - request/response：请求与响应结构体
  - packfile：静态文件打包
  - resource：静态资源（excel、page、template）
  - router：路由
  - service：业务逻辑（本 README 重点的 DockerService 位于 backend/service/instance/docker.go）
  - source：初始化数据
  - utils：工具封装（timer、upload 等）

---

如需进一步完善文档（部署步骤、前后端联调、配置样例等），请告知具体需求。
## 实例系统盘硬限制

在“算力节点 → 系统盘配额”查看本地 Docker 探测结果、预留量、实际可写层用量（SizeRw）及未核实实例。停止仍保留系统盘，删除成功才释放。/data、数据集和镜像不计入可写层。统计值只供查看，Docker 存储驱动执行硬限制。

服务进程的 MEDAI_SYSTEM_DISK_PROBE_IMAGE 需指向管理员核验过、已在本机的 BusyBox 镜像完整 ID（sha256 加冒号和 64 位小写十六进制值）。不会拉取镜像。探测在无网络、无挂载的非特权临时容器中设置 16 MiB 上限，使用 /bin/busybox stat 核实可写层容量，写入 12 MiB 后继续写入，直到剩余不足 1 MiB 且收到 EDQUOT 或 ENOSPC，清理后重新写入，再删除探测容器。失败时先检查服务连接、镜像和存储项目配额。清理异常时核对 medai-system-disk-probe=true 标签。不要直接更换在用存储驱动或调整运行中的容器。

首次设置默认额度前，仅管理员保留不申请硬限制的创建方式。配置后，预设和自定义规格都必须申请正容量。账号额度为 0 时禁止新建，个人覆盖可恢复默认。下调不改写已有实例。成员使用未核实的存量实例前须先迁移。GET /instance/systemDisk 和 PUT /instance/systemDisk 仅管理员可用，ownerId 为 0 表示默认额度，正数表示个人，个人 limitGiB 传 null 恢复默认。

在专用隔离测试节点准备本地测试镜像、medai-tianqi 测试网络、至少 2 GiB 空闲空间和可写临时工作目录。指定 MEDAI_TEST_SSH_DOCKER_IMAGE 为常驻且包含 sh、dd、wc、stat 的测试镜像，并设置上述探测镜像。分别在支持和不支持配额的测试节点设置 MEDAI_TEST_SYSTEM_DISK 为 supported 或 unsupported，运行以下测试。默认跳过真实 Docker 场景。

```sh
go test ./integration -count=1 -run 'TestWorkspaceFiles/isolated_Docker_system_disk' -v
```
