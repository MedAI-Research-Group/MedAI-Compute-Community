"""Root-owned host verifier. The manager can request only one exact UUID."""
import argparse
import json
import os
import re
import socket
import struct
import subprocess
import tempfile
import time
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path, PurePosixPath


class IdleCheckError(ValueError):
    """Only fixed messages and numeric telemetry may be recorded in a proof."""


SETTLE_SECONDS = 3.0
SAMPLE_INTERVAL = 0.5


def publish(path, data):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as f:
        json.dump(data, f)
        f.flush()
        os.fsync(f.fileno())
    os.chmod(f.name, 0o640)
    os.replace(f.name, path)
    if os.name == "posix":
        fd = os.open(path.parent, os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)


def require(condition):
    if not condition:
        raise ValueError("verification mismatch")


def now():
    return datetime.now(timezone.utc)


def prior_record(path):
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else {}
    except (FileNotFoundError, ValueError):
        return {}


class Verifier:
    def __init__(self, path, hardware, journal=None):
        self.path = path
        self.journal = journal or Path(str(path) + ".pending")
        self.metadata = Path(str(path) + ".environment")
        self.hardware = hardware

    def revoke(self):
        self.metadata.unlink(missing_ok=True)

    def reconcile(self):
        if self.journal.exists():
            pending = json.loads(self.journal.read_text())
            self.hardware.recover(pending["environment"], pending["card"], pending["attempt"])
            self.journal.unlink()

    def run_probe(self, env, card, attempt):
        # Durable before docker create, including the window before it returns an ID.
        self.reconcile()
        publish(self.journal, dict(environment=env, card=card, attempt=attempt))
        self.hardware.probe(card, attempt)
        self.journal.unlink()

    def bootstrap(self):
        # Revocation (including a failed isolation check) breaks continuity.
        # A subsequent CPU success must never resurrect the old card set.
        previous = prior_record(self.metadata)
        self.revoke()
        env = self.hardware.environment()
        self.run_probe(env, None, str(uuid.uuid4()))
        require(env == self.hardware.environment())
        proof = dict(env, cpuIsolated=True, checkedAt=now().isoformat(), cards=[])
        if previous == env:
            old = prior_record(self.path)
            if (old.get("cpuIsolated") is True and isinstance(old.get("cards"), list)
                    and all(old.get(k) == v for k, v in env.items())):
                proof["cards"] = old["cards"]
                for record in proof["cards"]:
                    if record.get("result") == "checking":
                        record.update(result="failed", reason="验证中断，需重新复验")
        publish(self.path, proof)
        publish(self.metadata, env)

    def verify(self, env, card, attempt, previous=""):
        require(str(uuid.UUID(attempt)) == attempt and
                card.startswith("GPU-") and str(uuid.UUID(card[4:])) == card[4:].lower())
        require(env == self.current())
        proof = json.loads(self.path.read_text())
        require(all(proof.get(k) == v for k, v in env.items()) and proof["cpuIsolated"])
        require(timedelta(0) <= now() - datetime.fromisoformat(proof["checkedAt"]) < timedelta(days=1))
        matches = [c for c in proof["cards"] if c["uuid"].lower() == card.lower()]
        require(len(matches) <= 1)
        if not matches:
            proof["cards"].append(dict(env, uuid=card))
        record = matches[0] if matches else proof["cards"][-1]
        require(record.get("attempt", "") == previous)
        require(all(record.get(k) == v for k, v in env.items()))
        require(record.get("attempt") != attempt and record.get("result") != "checking")
        record.update(result="checking", attempt=attempt, reason="复验中")
        publish(self.path, proof)
        stage = "探针启动前检查"
        try:
            require(self.hardware.idle(card))
            stage = "容器隔离与计算验证"
            self.run_probe(env, card, attempt)
            stage = "探针退出后检查"
            require(self.hardware.idle(card, after_probe=True))
            stage = "验证环境核对"
            require(env == self.current())
            stage = "验证记录核对"
            require(json.loads(self.path.read_text()) == proof)
        except Exception as error:
            if isinstance(error, UnsafeIsolation):
                self.metadata.unlink(missing_ok=True)
            detail = str(error) if isinstance(error, IdleCheckError) else type(error).__name__
            reason = f"{stage}失败：{detail}"
            if json.loads(self.path.read_text()) == proof:
                record.update(result="failed", reason=reason)
                publish(self.path, proof)
            print(f"GPU verification {attempt}: {reason}", flush=True)
            raise
        passed = now()
        record.update(result="passed", reason="", passedAt=passed.isoformat(),
                      expiresAt=(passed + timedelta(days=1)).isoformat())
        publish(self.path, proof)

    def current(self):
        try:
            env = self.hardware.environment()
            require(env == json.loads(self.metadata.read_text()))
            return env
        except Exception:
            self.metadata.unlink(missing_ok=True)
            raise


# Fixed trusted payload. Neither the image nor this program comes from a request.
CHECK = r"""
import glob, os, signal, subprocess, sys
signal.alarm(40)
import torch
target = sys.argv[1]
def check(ok):
    if not ok:
        print("unsafe", flush=True)
        sys.exit(2)
check(os.getuid() == os.getgid() == 31001 and os.listdir("/sys/class/net") == ["lo"])
check(os.statvfs("/").f_flag & os.ST_RDONLY)
devices = glob.glob("/dev/nvidia[0-9]*")
if target == "none":
    check(not devices and torch.cuda.device_count() == 0)
else:
    seen = subprocess.check_output(["nvidia-smi", "--query-gpu=uuid", "--format=csv,noheader"],
                                   text=True, timeout=5).splitlines()
    check(seen == [target] and len(devices) == 1 and torch.cuda.device_count() == 1)
    x = torch.tensor([[1.,2.],[3.,4.]], device="cuda:0")
    if (x @ x).cpu().tolist() != [[7.,10.],[15.,22.]]:
        sys.exit(3)
print("verified:"+target)
"""


class UnsafeIsolation(Exception):
    pass


class DockerHardware:
    def __init__(self, engine, node, expected, image):
        require(PurePosixPath(engine).is_absolute() and node > 0 and expected)
        require(re.fullmatch("sha256:[0-9a-f]{64}", image))
        self.engine, self.node, self.expected, self.image = engine, node, expected, image

    @staticmethod
    def run(*args, timeout=5):
        return subprocess.run(args, timeout=timeout, check=True, capture_output=True,
                              text=True, env={"PATH": "/usr/local/bin:/usr/bin:/bin",
                                              "LC_ALL": "C"}).stdout.strip()

    def docker(self, *args, timeout=5):
        return self.run("docker", "--host", "unix://" + self.engine, *args, timeout=timeout)

    def recover(self, env, card, attempt):
        require(str(uuid.UUID(attempt)) == attempt)
        current = self.environment()
        require(env["nodeId"] == current["nodeId"] and env["engineId"] == current["engineId"])
        query = ("ps", "-a", "--no-trunc", "-q", "--filter", "label=medai.gpu.probe=" + attempt)
        cid = self.docker(*query)
        if not cid:
            return
        require(re.fullmatch("[a-f0-9]{64}", cid))
        item, = json.loads(self.docker("inspect", cid))
        require(item["Id"] == cid and item["Image"] == env["image"]
                and item["Name"] == "/medai-probe-" + attempt
                and item["Config"]["Labels"]["medai.gpu.probe"] == attempt)
        requests = item["HostConfig"].get("DeviceRequests") or []
        if card:
            grant, = requests
            require(grant["Driver"] == "nvidia" and grant["Count"] == 0 and grant["DeviceIDs"] == [card])
        else:
            require(not requests)
        require(current == self.environment())
        self.docker("rm", "-f", cid)
        require(not self.docker(*query))

    def probe(self, card, attempt):
        devices = ["--gpus", "driver=nvidia,device=" + card] if card else ["--env=NVIDIA_VISIBLE_DEVICES=void"]
        cid = self.docker("create", "--pull=never", "--runtime=runc", "--network=none",
                          "--user=31001:31001", "--read-only", "--tmpfs=/tmp:rw,nosuid,nodev,size=128m",
                          "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=128",
                          "--memory=2g", "--memory-swap=2g", "--cpus=1", "--env=HOME=/tmp",
                          "--name=medai-probe-" + attempt, "--label=medai.gpu.probe=" + attempt, "--entrypoint=python",
                          *devices, self.image, "-I", "-B", "-c", CHECK, card or "none")
        require(re.fullmatch("[a-f0-9]{64}", cid))
        try:
            try:
                output = self.docker("start", "-a", cid, timeout=45)
            except subprocess.CalledProcessError as failure:
                if failure.returncode == 2 and failure.stdout.strip() == "unsafe":
                    raise UnsafeIsolation from failure
                raise
            if output == "unsafe":
                raise UnsafeIsolation
            require(output == "verified:" + (card or "none"))
            require(self.docker("inspect", "--format", "{{.State.ExitCode}}", cid) == "0")
        finally:
            self.docker("rm", "-f", cid)

    def environment(self):
        with socket.socket(socket.AF_UNIX) as sock:
            sock.settimeout(5)
            sock.connect(self.engine)
            pid, _, _ = struct.unpack("3i", sock.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        require(pid > 1 and Path(f"/proc/{pid}/comm").read_text().strip() == "dockerd")
        boot = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
        start = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]
        info = json.loads(self.docker("info", "--format", "{{json .}}"))
        require(info["ID"] == self.expected and info["DefaultRuntime"] == "runc"
                and "nvidia" in info["Runtimes"])
        image = json.loads(self.docker("image", "inspect", self.image))[0]
        require(image["Id"] == self.image and not image["Config"].get("Volumes"))
        drivers = set(self.run("nvidia-smi", "--query-gpu=driver_version",
                               "--format=csv,noheader").splitlines())
        require(len(drivers) == 1)
        runtime = self.run("nvidia-container-runtime", "--version").splitlines()[0]
        return dict(nodeId=self.node, engineId=self.expected, generation=f"{boot}:{pid}:{start}",
                    driver=drivers.pop(), runtime=runtime, image=self.image, policy="single-v2")

    def sample(self, card):
        rows = self.run("nvidia-smi", "--query-gpu=uuid,memory.used,utilization.gpu,temperature.gpu,"
                        "ecc.errors.uncorrected.volatile.total", "--format=csv,noheader,nounits")
        cards = {}
        for line in rows.splitlines():
            key, *values = [s.strip() for s in line.split(",")]
            require(key.lower() not in cards)
            cards[key.lower()] = values
        used, util, temp, ecc = cards[card.lower()]
        used, util, temp, ecc = int(used), int(util), float(temp), int(ecc)
        if not 0 <= temp < 85 or ecc != 0:
            raise IdleCheckError(f"温度 {temp} °C，不可纠正 ECC 错误 {ecc} 次")
        require(used >= 0 and 0 <= util <= 100)
        return cards, used, util

    def check_grants(self, cards, card):
        active = self.docker("ps", "--no-trunc", "-q").splitlines()
        if active:
            inspections = json.loads(self.docker("inspect", *active))
            require({item["Id"] for item in inspections} == set(active))
            granted = set()
            for item in inspections:
                host = item["HostConfig"]
                require(not (host["Privileged"] or host.get("Devices") or host.get("DeviceCgroupRules"))
                        and host["Runtime"] in ("", "runc"))
                for req in host.get("DeviceRequests") or []:
                    require(req["Driver"] == "nvidia" and req["Count"] == 0 and req["DeviceIDs"])
                    for device in req["DeviceIDs"]:
                        if device.lower() == card.lower():
                            raise IdleCheckError("显卡已授权给运行中的容器")
                        require(device.lower() in cards and device.lower() not in granted)
                        granted.add(device.lower())

    def idle(self, card, *, after_probe=False):
        # A utilization sample can still cover the just-removed CUDA probe.
        # Only retry telemetry, never the probe, device grants or health errors.
        deadline = time.monotonic() + SETTLE_SECONDS
        resampling = False
        while True:
            cards, used, util = self.sample(card)
            activity = f"显存占用 {used} MiB，利用率 {util}%"
            if (used or util) and not after_probe:
                raise IdleCheckError(activity)
            self.check_grants(cards, card)
            if used or util or resampling:
                processes = self.run("nvidia-smi", "-i", card, "--query-compute-apps=pid",
                                     "--format=csv,noheader,nounits")
                if processes:
                    raise IdleCheckError(f"仍有计算进程，{activity}")
            if not used and not util:
                return True
            if time.monotonic() + SAMPLE_INTERVAL > deadline:
                raise IdleCheckError(f"等待显卡空闲超时，{activity}")
            resampling = True
            time.sleep(SAMPLE_INTERVAL)


def serve(verifier, address):
    import fcntl
    # Single writer, including bootstrap. A queued client must respond to a
    # fresh handshake before any probe can run.
    with open(str(verifier.journal) + ".lock", "a") as lock, socket.socket(socket.AF_UNIX) as listener:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        verifier.bootstrap()
        address.unlink(missing_ok=True)
        listener.bind(str(address))
        address.chmod(0o660)
        listener.listen(1)
        listener.settimeout(15)
        refresh = time.monotonic() + 12 * 3600
        while True:
            if time.monotonic() >= refresh:
                verifier.bootstrap()
                refresh = time.monotonic() + 12 * 3600
            verifier.current()
            verifier.reconcile()
            try:
                conn, _ = listener.accept()
            except socket.timeout:
                continue
            with conn:
                try:
                    conn.settimeout(10)
                    conn.sendall(b"ready\n")
                    with conn.makefile("rb") as reader:
                        request = json.loads(reader.readline(4096))
                    verifier.verify(request["environment"], request["uuid"], request["attempt"],
                                    request["previous"])
                    conn.sendall(b"passed\n")
                except Exception as failure:
                    print("Probe rejected:", type(failure).__name__, flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--engine", required=True)
    parser.add_argument("--node", type=int, required=True)
    parser.add_argument("--engine-id", required=True)
    parser.add_argument("--image", required=True)
    parser.add_argument("--proof", type=Path, required=True)
    parser.add_argument("--socket", type=Path, required=True)
    parser.add_argument("--journal", type=Path, required=True)
    args = parser.parse_args()
    require(args.proof.is_absolute() and args.socket.is_absolute() and args.journal.is_absolute())
    os.umask(0o027)
    hardware = DockerHardware(args.engine, args.node, args.engine_id, args.image)
    serve(Verifier(args.proof, hardware, args.journal), args.socket)
