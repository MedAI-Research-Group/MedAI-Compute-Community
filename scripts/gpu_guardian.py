"""Host-only NVIDIA watchdog. No user-provided command, device or package names."""
import csv
import datetime as dt
import http.client
import json
import math
import os
from pathlib import Path
import re
import socket
import subprocess
import time

RUN = Path("/run/medai-gpu-guardian")
STATE = Path("/var/lib/medai-gpu-guardian/state.json")
CARDS = Path("/etc/medai-tianqi/gpu-guardian.enabled")
BOOT = Path("/proc/sys/kernel/random/boot_id")
LIB = Path("/usr/lib/x86_64-linux-gnu/libnvidia-ml.so.1")
COMPAT = Path("/usr/local/lib/medai-gpu-guardian")
ZONE = dt.timezone(dt.timedelta(hours=8))
METRICS = "medai-gpu-metrics.service"
VERIFIER = "medai-gpu-verifier.service"
UPGRADE = "medai-gpu-upgrade.service"
PERIOD = 30
MAX_GAP = 50
MIN_IDLE = 1800
VERSION = r"[0-9]+(?:\.[0-9]+){2}"


def run(*args, timeout=6):
    return subprocess.run(args, capture_output=True, check=True, text=True,
                          timeout=timeout, stdin=subprocess.DEVNULL).stdout.strip()


def atomic(path, data):
    tmp = path.with_suffix(".tmp")
    with tmp.open("w") as f:
        json.dump(data, f, ensure_ascii=False)
        f.flush()
        os.fsync(f.fileno())
    tmp.replace(path)
    fd = os.open(path.parent, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def event(state, message):
    history = state.setdefault("history", [])
    history.insert(0, dict(at=int(time.time()), message=message))
    del history[30:]
    print(message, flush=True)


def devices():
    ids = set()
    for path in Path("/proc/driver/nvidia/gpus").glob("*/information"):
        found = re.search(r"^GPU UUID:\s+(GPU-[a-fA-F0-9-]{36})$", path.read_text(), re.M)
        if not found or found[1] in ids:
            raise ValueError("GPU identity")
        ids.add(found[1])
    return ids


def version():
    loaded = Path("/sys/module/nvidia/version").read_text().strip()
    installed = LIB.resolve(strict=True).name.removeprefix("libnvidia-ml.so.")
    if not all(re.fullmatch(VERSION, v) for v in (loaded, installed)):
        raise ValueError("driver")
    return loaded, installed


def next_kernel(target):
    path = Path("/boot/vmlinuz").resolve(strict=True)
    kernel = path.name.removeprefix("vmlinuz-")
    grub = Path("/boot/grub/grub.cfg").read_text()
    entry = re.search(r"^\s*linux\s+(\S+)", grub, re.M)
    if (not entry or entry[1] != str(path) or
            not re.fullmatch(r"\d+\.\d+\.\d+-\d+-generic", kernel) or
            not Path("/boot/initrd.img-" + kernel).is_file() or
            run("modinfo", "-k", kernel, "-F", "version", "nvidia") != target or
            run("dpkg", "--audit")):
        raise ValueError("incomplete boot target")
    return kernel


def sample(compat=""):
    # The fallback is a private, root-installed copy, used only by an
    # unprivileged diagnostic process. Never publish it as scheduler proof.
    cmd = ["setpriv", "--reuid=nobody", "--regid=nogroup", "--clear-groups", "--no-new-privs"]
    if compat:
        cmd += ["env", "LD_LIBRARY_PATH=" + str(COMPAT / compat)]
    text = run(*cmd, "/usr/bin/nvidia-smi",
               "--query-gpu=uuid,memory.used,utilization.gpu,temperature.gpu,ecc.errors.uncorrected.volatile.total",
               "--format=csv,noheader,nounits")
    rows = {}
    for row in csv.reader(text.splitlines(), skipinitialspace=True):
        uuid, used, util, temp, ecc = row
        values = (int(used), int(util), float(temp), int(ecc))
        if not math.isfinite(values[2]) or min(values) < 0 or uuid in rows or int(util) > 100:
            raise ValueError("invalid GPU sample")
        rows[uuid] = values
    return rows


def properties(unit, prop):
    return run("systemctl", "show", unit, "-p", prop, "--value")


def fresh(path, seconds):
    try:
        info = Path(path).stat()
        return info.st_size > 0 and 0 <= time.time() - info.st_mtime <= seconds
    except OSError:
        return False


def collector_ready(expected):
    base = Path("/run/medai-gpu-metrics")
    if not all(fresh(base / name, 16) for name in ("inventory.csv", "gpus.csv")):
        return False
    with (base / "inventory.csv").open() as f:
        rows = list(csv.reader(f, skipinitialspace=True))
    return (len(rows) == len(expected) and all(len(row) == 8 for row in rows)
            and {r[1] for r in rows} == expected)


def repair(unit, state):
    now = int(time.time())
    if now - state.get(unit, 0) < 120:
        return
    if unit == VERIFIER and properties(unit, "ActiveState") == "active":
        return  # Never interrupt a verification in flight.
    state[unit] = now
    run("systemctl", "--no-block", "restart", unit)
    event(state, "已请求恢复 GPU " + ("采集服务" if unit == METRICS else "验证服务"))


def diagnose(expected, state, report):
    detected = devices()
    report["count"] = len(detected)
    if detected != expected:
        return "hardware", "显卡数量或身份异常，请管理员检查硬件"
    driver, library = version()
    report.update(driver=driver, library=library)
    if driver != library:
        # Stop only already-failed retry loops. A healthy probe is never killed.
        for unit in (METRICS, VERIFIER):
            if properties(unit, "SubState") == "auto-restart":
                run("systemctl", "--no-block", "stop", unit)
        return "mismatch", "GPU 驱动版本不匹配"
    rows = sample()
    if rows.keys() != expected:
        return "hardware", "GPU 驱动识别的设备与登记清单不符"
    if any(temp >= 85 or ecc for _, _, temp, ecc in rows.values()):
        return "hardware", "GPU 温度过高或出现不可纠正的 ECC 错误"
    if not collector_ready(expected):
        repair(METRICS, state)
        return "collector", "GPU 采样中断，正在恢复采集"
    if not (Path("/run/medai-verifier/control.sock").is_socket()
            and fresh("/run/medai-verifier/proof.json.environment", 86400)
            and fresh("/run/medai-verifier/proof.json", 86400)):
        repair(VERIFIER, state)
        return "verifier", "正在等待 GPU 验证服务就绪"
    return "healthy", "GPU 自检正常"


def platform_idle(probe="idle"):
    conn = http.client.HTTPConnection("127.0.0.1", 18880, timeout=3)
    try:
        conn.request("GET", "/health", headers={"X-MedAI-Probe": probe})
        resp = conn.getresponse()
        return resp.status == 200 and resp.getheader("X-MedAI-Idle") == "yes" and resp.read(16) == b'"ok"'
    finally:
        conn.close()


def blocker(expected, report, probe="idle"):
    containers = []
    for engine, path in (("host", "/run/docker.sock"), ("platform", "/run/medai-engine/docker.sock")):
        output = run("docker", "-H", "unix://" + path, "ps", "-a", "--no-trunc",
                     "--format", "{{.ID}} {{.State}}", "--filter", "status=running",
                     "--filter", "status=paused", "--filter", "status=restarting", "--filter", "status=removing")
        for line in output.splitlines():
            cid, status = line.split()
            if not re.fullmatch("[a-f0-9]{64}", cid):
                raise ValueError("incomplete container identity")
            containers.append(dict(id=cid, engine=engine, status=status))
    report["activeContainers"] = containers
    if containers:
        return f"等待 {len(containers)} 个活动容器退出"
    if run("loginctl", "list-sessions", "--no-legend", "--no-pager") or run("who"):
        return "等待宿主机登录会话结束"
    if not platform_idle(probe):
        return "等待平台任务、网页会话或预留结束"
    if run("ss", "-Hnt", "state", "established", "sport", "=", ":22"):
        return "等待 SSH 连接关闭"
    # Catch detached user work, root training and package manager operations.
    # The lab's persistent user service is not itself a login session.
    for line in run("ps", "-eo", "uid=,comm:32=,cgroup=").splitlines():
        uid, name, group = line.strip().split(maxsplit=2)
        if (1000 <= int(uid) < 60000 and name not in ("systemd", "(sd-pam)") and
                not group.endswith("/app.slice/medai-platform.service")):
            return "等待宿主机用户进程结束"
        if int(uid) == 0 and re.match(r"python|torchrun|accelerate|apt|dpkg|unattended-upgr", name):
            if not any(s in group for s in ("/medai-gpu-guardian.service", "/medai-gpu-verifier.service",
                                             "/unattended-upgrades.service", "/networkd-dispatcher.service")):
                return "等待宿主机任务或软件更新结束"
    if Path("/var/lib/medai-verifier/pending.json").exists():
        return "等待 GPU 复验结束"
    if version() != (report["driver"], report["library"]) or devices() != expected:
        return "设备或驱动正在变化"
    rows = sample(report["driver"] if report["driver"] != report["library"] else "")
    if rows.keys() != expected or any(used or util or ecc or temp >= 85 for used, util, temp, ecc in rows.values()):
        return "无法确认所有 GPU 均空闲且健康"
    # A process holding a device with zero reported memory still vetoes reboot.
    paths = [str(p) for p in Path("/dev").glob("nvidia[0-9]*") if p.is_char_device()]
    if len(paths) != len(expected):
        return "设备节点数量异常"
    result = subprocess.run(["fuser", *paths], capture_output=True, timeout=5)
    if result.returncode != 1 or result.stdout or result.stderr:
        return "存在 GPU 设备占用或检测失败"
    return ""


def window(hour):
    now = dt.datetime.now(ZONE)
    return hour <= now.hour < hour + 2 and (now.hour != hour + 1 or now.minute < 55)


class Idle:
    def __init__(self):
        self.start = self.last = None

    def observe(self, now, free):
        if not free or self.last is None or not 0 <= now - self.last <= MAX_GAP:
            self.start = now if free else None
        if free and self.start is None:
            self.start = now
        self.last = now
        return int(now - self.start) if free else 0


class Guardian:
    def __init__(self, expected, state, boot):
        self.expected = expected
        self.state = state
        self.boot = boot
        self.idle = Idle()
        self.preparing = None

    def tick(self, action=""):
        s = self.state
        manual = action if re.fullmatch(r"now:[0-9a-f]{32}", action) else ""
        if manual:
            action = ""
        report = dict(at=int(time.time()), count=0, expected=len(self.expected), idle=0, blocker="")
        try:
            status, reason = diagnose(self.expected, s, report)
        except Exception as exc:
            print("GPU inspection failed:", type(exc).__name__, flush=True)
            status, reason = "unknown", "无法确认 GPU 或驱动状态，请管理员检查"
        if action == "check":
            event(s, "手动检测：" + reason)
        if status != s.get("status"):
            event(s, reason)
            s["status"] = status
        if s.get("attempt"):
            if s["attempt"] != self.boot and status == "healthy":
                s.pop("attempt")
                s.pop("paused", None)
                event(s, "重启后 GPU 核验通过，恢复常规调度检查")
            else:
                status, reason = "locked", "已尝试一次重启，等待核验或人工处理，不再自动重启"
        if s.get("updating"):
            phase = properties(UPGRADE, "ActiveState")
            if phase in ("active", "activating", "deactivating"):
                status, reason = "maintenance", "正在更新配套内核和显卡驱动"
            else:
                s.pop("updating")
                if phase != "inactive" or properties(UPGRADE, "Result") != "success" or not RUN.joinpath("updated").exists():
                    s["failed"] = True
                    event(s, "驱动更新未完成，请检查维护日志")
                else:
                    s["updated"] = True
                    event(s, "配套更新已完成，正在核对启动配置")
        if s.get("failed"):
            status, reason = "locked", "维护中断，请管理员核对软件包和启动配置"
        if status in ("healthy", "mismatch"):
            options = ("update2", "update3", "update4") if status == "healthy" and not s.get("updated") else ("schedule2", "schedule3", "schedule4")
            if action in options:
                s.update(hour=int(action[-1]), paused=False, plan=status == "healthy" and not s.get("updated"))
                event(s, f"已安排北京时间 0{s['hour']}:00 开始的维护窗口")
            elif action == "pause":
                s.update(paused=True, plan=False)
                event(s, "管理员暂停了自动维护")
            elif action and action != "check":
                event(s, "状态已变化，未安排维护，请重新核对")
        need = status == "mismatch" or s.get("updated", False)
        if s.get("updated") and status == "healthy" and Path("/boot/vmlinuz").resolve().name == "vmlinuz-" + os.uname().release:
            s.pop("updated")
            need = False
            event(s, "无需重启，已结束维护")
        if status == "healthy" and not need and not s.get("plan"):
            s["paused"] = False
        hour = s.get("hour", 3)
        scheduled = bool((need or s.get("plan")) and not s.get("paused") and status in ("healthy", "mismatch"))
        report.update(state=status, reason=reason, scheduled=scheduled, hour=hour, paused=bool(s.get("paused")), rebootOnly=need)
        if manual:
            return self.restart_now(manual, report)
        if scheduled:
            try:
                if need:
                    next_kernel(report["library"])
                report["blocker"] = blocker(self.expected, report)
            except Exception as exc:
                report["blocker"] = "启动配置或空闲状态无法确认，维护已顺延"
                print("Preflight failed:", type(exc).__name__, flush=True)
        now = time.monotonic()
        report["idle"] = self.idle.observe(now, scheduled and not report["blocker"])
        job = "reboot" if need else "upgrade"
        execute = False
        if scheduled and report["idle"] >= MIN_IDLE and window(hour):
            report.update(state="maintenance", reason="已连续空闲 30 分钟，正在复核维护条件")
            execute = self.preparing == (job, report.get("library"), hour)
            self.preparing = (job, report.get("library"), hour)
        else:
            self.preparing = None
        if report["blocker"] != s.get("blocker", ""):
            s["blocker"] = report["blocker"]
            if report["blocker"]:
                event(s, report["blocker"])
        if scheduled and not report["blocker"] and not window(hour):
            report["blocker"] = "等待维护窗口，最后 5 分钟不启动新维护"
        if status == "healthy" and scheduled and not execute and not self.preparing:
            report["reason"] = "已安排驱动维护" if not need else "更新已就绪，等待重启"
        self.publish(report)
        if execute:
            self.execute(job, report)
        return report

    def publish(self, report):
        atomic(STATE, self.state)
        atomic(RUN / "status.json", dict(report, history=self.state.get("history", [])))

    def restart_now(self, probe, report):
        # A one-shot request is never queued for later. Both probes must match
        # a live admin request in the platform. No path here installs packages.
        self.idle = Idle()
        self.preparing = None
        s = self.state

        def reject(reason):
            event(s, "立即重启已取消：" + reason)
            report["blocker"] = reason
            self.publish(report)
            atomic(RUN / "result.json", dict(probe=probe, accepted=False, reason=reason))
            return report

        if report["state"] not in ("mismatch", "healthy") or s.get("attempt") or s.get("updating"):
            return reject("自检状态已变化，请核对维护记录")
        if s.get("plan") and not report["rebootOnly"]:
            return reject("已有驱动更新计划，请先暂停计划")
        original = report.copy()
        try:
            for _ in range(2):
                next_kernel(report["library"])
                reason = blocker(self.expected, report, probe)
                if reason:
                    report.update(state=original["state"], reason=original["reason"])
                    return reject(reason)
                report.update(state="maintenance", reason="管理员已确认重启，正在复核任务和会话")
                self.publish(report)
            if not platform_idle(probe):
                report.update(original)
                return reject("请求已过期或出现新任务、会话")
        except Exception as exc:
            print("Manual preflight failed:", type(exc).__name__, flush=True)
            report.update(original)
            return reject("无法核实启动配置、任务或 GPU 状态")

        s["attempt"] = self.boot
        s["plan"] = False
        s.pop("updated", None)
        event(s, "管理员立即重启已通过两次核查，提交一次系统重启")
        report["reason"] = "已提交系统重启，连接将暂时中断"
        self.publish(report)
        try:
            run("systemctl", "reboot")
        except Exception:
            report.update(state="locked", reason="重启结果未确认，已锁定重复重启")
            return reject("系统未确认重启，请检查主机状态")
        atomic(RUN / "result.json", dict(probe=probe, accepted=True))
        return report

    def execute(self, job, report):
        self.preparing = None
        self.idle = Idle()
        if job == "reboot":
            next_kernel(report["library"])
        if blocker(self.expected, report) or not window(report["hour"]):
            return
        s = self.state
        s["plan"] = False
        s.pop("updated", None)
        if job == "upgrade":
            (RUN / "updated").unlink(missing_ok=True)
            s["updating"] = True
            event(s, "开始安装已安排的配套更新")
            self.publish(report)
            run("systemctl", "--no-block", "start", UPGRADE)
        else:
            s["attempt"] = self.boot
            event(s, "已通过二次核查，提交一次系统重启")
            self.publish(report)
            run("systemctl", "reboot")


def serve():
    expected = set(CARDS.read_text().splitlines())
    if len(expected) != 5 or not all(re.fullmatch(r"GPU-[a-fA-F0-9-]{36}", v) for v in expected):
        raise ValueError("expected five enrolled GPUs")
    state = json.loads(STATE.read_text()) if STATE.exists() else {}
    guardian = Guardian(expected, state, BOOT.read_text().strip())
    address = RUN / "request.sock"
    address.unlink(missing_ok=True)
    with socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM) as sock:
        sock.bind(str(address))
        address.chmod(0o660)
        action = ""
        while True:
            start = time.monotonic()
            try:
                guardian.tick(action)
            except Exception as exc:
                print("Host guard failed:", type(exc).__name__, flush=True)
                guardian.idle = Idle()
                guardian.preparing = None
                (RUN / "status.json").unlink(missing_ok=True)
            sock.settimeout(max(0.1, PERIOD - (time.monotonic() - start)))
            try:
                action = sock.recv(64).decode("ascii", errors="replace")
                time.sleep(max(0, 2 - (time.monotonic() - start)))
            except TimeoutError:
                action = ""


if __name__ == "__main__":
    serve()
