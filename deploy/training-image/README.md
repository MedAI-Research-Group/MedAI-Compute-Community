# 公共训练镜像

仅在独立 Linux x86_64 Docker 引擎构建和验证。使用专用 socket、独立数据目录和守护进程标签 `medai.image-test=true`，不挂载业务工作目录、数据集或 Docker socket。测试引擎需要与目标节点平台一致。管理员通过 `--node` 指定已核对的适用节点 ID，一份报告只授权一个节点。此操作不探测生产节点驱动。

请先核实目标 GPU 和驱动支持 CUDA 13.2。在隔离测试引擎重新验证训练和模型加载后再上架。不要沿用旧镜像的验证报告。

## 构建和验证

从仓库根目录执行。将审核过的完整 `python:3.11-bookworm@sha256:…` 引用导出为 `PYTHON_BASE`，将目标节点 ID 导出为 `NODE_ID`。保留基础镜像引用、依赖锁、最终镜像和验证报告。锁文件包含 Linux PyTorch 2.16.0、CUDA 13.2 运行库、MONAI 1.6.2 和 NumPy 1.26.4 的依赖与哈希。升级时重新运行 `uv pip compile --python-platform x86_64-unknown-linux-gnu --python-version 3.11 --generate-hashes --no-header --no-annotate --only-binary :all: deploy/training-image/requirements.in -o deploy/training-image/requirements.txt` 并审核改动。

```sh
set -eu
socket=/run/medai-image-test.sock
engine="unix://$socket"
case "${PYTHON_BASE:?}" in *@sha256:*) ;; *) exit 1 ;; esac
docker --host "$engine" info --format '{{json .Labels}}' | grep -F '"medai.image-test=true"'
docker --host "$engine" build --platform linux/amd64 --build-arg PYTHON_BASE="$PYTHON_BASE" \
  -t medai/monai:1.4-cu124 deploy/training-image
id=$(docker --host "$engine" image inspect -f '{{.Id}}' medai/monai:1.4-cu124)
reports=$(mktemp -d)
echo "$id $reports"
python3 scripts/verify-training-image.py --socket "$socket" --image "$id" --node "${NODE_ID:?}" --reports "$reports"
MEDAI_TEST_IMAGE_ID="$id" MEDAI_TEST_IMAGE_SOCKET="$socket" python3 scripts/test-training-image.py
docker --host "$engine" save -o training-image.tar "$id"
```

脚本使用 UID/GID 21001、临时 /data、禁网和无额外能力的容器。检查额外卷、Shell 工具、Python 依赖、CUDA 构建版本、CPU 点积，以及对合成三维张量的 MONAI 强度归一化。失败时查看终端错误和报告原因。此验证未测试真实 GPU、驱动兼容性、分卡、训练吞吐或真实数据，单卡训练需另行联验。

## 发布与回退

1. 仅对通过验证的镜像，在目标节点导入归档并用 `docker image inspect -f '{{.Id}}' "$id"` 核对相同的完整 ID。此处摘要指 Docker 本地镜像配置摘要。
2. 为算力服务配置绝对路径 `MEDAI_IMAGE_REPORT_DIR`。该目录由受信任的运维账号维护，服务账号只能读取，禁止成员、容器和 Web 接口写入。报告名为去掉 `sha256:` 的 64 位十六进制值加 `.json`。在同一文件系统内先写临时文件，再原子替换。复验前先下架，复验失败也须同步失败报告，避免旧结果继续生效。
3. 管理员在镜像库新增版本，填写完整 ID 并上架。未验证时可下架保存。创建页只返回已上架且验证通过的训练版本，原有 CPU 标签继续可用。基础验证不授予显存切分能力。
4. 升级时新增版本并下架旧版本，保留原镜像、记录和报告供旧实例使用。不可覆盖地址或清理仍由实例、快照引用的镜像。重新上架前核对报告及本地镜像。
