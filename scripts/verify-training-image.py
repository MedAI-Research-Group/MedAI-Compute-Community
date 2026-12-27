"""Run a non-root compatibility probe on a dedicated local test daemon."""
import argparse
import datetime
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

PROBE = """
import json, os, platform, shutil, sys
assert os.getuid() == os.getgid() == 21001
assert os.getcwd() == os.environ['HOME'] == '/data'
assert all(shutil.which(x) for x in ('bash', 'tar', 'gzip', 'curl'))
import pip, venv
import torch, monai
from monai.transforms import ScaleIntensity
assert torch.version.cuda
assert (torch.tensor([2,3]) @ torch.tensor([4,5])).item() == 23
x = torch.arange(8, dtype=torch.float32).reshape(1,2,2,2)
y = ScaleIntensity()(x)
assert y.shape == x.shape and torch.allclose(y, x/7)
print(json.dumps(dict(python=platform.python_version(), cuda=torch.version.cuda,
                      pytorch=torch.__version__, monai=monai.__version__)))
"""


def publish(directory, report):
    report["checkedAt"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    with tempfile.NamedTemporaryFile(dir=directory, mode="w", delete=False) as tmp:
        json.dump(report, tmp)
    os.replace(tmp.name, directory / (report["digest"][7:] + ".json"))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--socket", type=Path, required=True)
    parser.add_argument("--node", type=int, required=True)
    parser.add_argument("--image", required=True)
    parser.add_argument("--reports", type=Path, required=True)
    args = parser.parse_args()
    if args.socket.name == "docker.sock" or args.socket.resolve() == Path("/run/docker.sock"):
        parser.error("supply a dedicated test daemon socket")
    if not args.socket.is_absolute() or not re.fullmatch("sha256:[a-f0-9]{64}", args.image) or args.node <= 0:
        parser.error("expected absolute socket, full Docker image ID and positive node ID")

    def docker(*command):
        env = {k: v for k, v in os.environ.items() if not k.startswith("DOCKER_")}
        return subprocess.run(["docker", "--host", "unix://" + str(args.socket), *command],
                              env=env, timeout=180, check=True, stdout=subprocess.PIPE, text=True).stdout

    report = dict(digest=args.image, nodeId=args.node, status="failed", reason="验证未完成")
    publish(args.reports, report)
    stage = "独立测试引擎不可用或未标记 medai.image-test=true"
    try:
        if "medai.image-test=true" not in (json.loads(docker("info", "--format", "{{json .Labels}}")) or []):
            raise ValueError(stage)
        stage = "镜像不存在、摘要不匹配或声明了额外卷"
        image = json.loads(docker("image", "inspect", args.image))[0]
        if image["Id"] != args.image or set(image["Config"].get("Volumes") or {}) - {"/data"}:
            raise ValueError(stage)
        stage = "非 root 运行、依赖导入、CUDA 构建、基础计算或 MONAI 合成数据预处理未通过"
        output = docker("run", "--rm", "--pull=never", "--network=none", "--cap-drop=ALL",
                        "--security-opt=no-new-privileges", "--user=21001:21001", "-e", "HOME=/data",
                        "--tmpfs=/data:uid=21001,gid=21001,mode=0700", "-w", "/data",
                        "--entrypoint=python3", args.image, "-I", "-c", PROBE)
        versions = json.loads(output.strip().splitlines()[-1])
        for key in ("python", "cuda", "pytorch", "monai"):
            if not isinstance(versions[key], str) or not versions[key]:
                raise ValueError(stage)
            report[key] = versions[key]
    except (OSError, subprocess.SubprocessError, ValueError, IndexError, KeyError, TypeError) as error:
        report.update(reason=stage)
        publish(args.reports, report)
        raise SystemExit(f"{stage}: {error}") from error
    report.update(status="passed", reason="")
    publish(args.reports, report)
    print(json.dumps(report))


if __name__ == "__main__":
    main()
