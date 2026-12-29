#!/usr/bin/python3 -IS
import csv
import os
import re
import signal
import subprocess
import sys
import syslog
import json
import pwd
import socket
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path

ALLOWED = set(Path("/etc/medai-gpu-task.cards").read_text().split())
ACCOUNTS = {"scj": 1001, "ddf": 1002}
OPERATORS = {u.pw_uid: u.pw_name for u in pwd.getpwall() if ACCOUNTS.get(u.pw_name) == u.pw_uid}
SOCKET = "/data/medai-tianqi/data/host-gpu.sock"
QUEUE = Path("/var/lib/medai-gpu-task")
SIGNALS = {"stop": signal.SIGTERM, "kill": signal.SIGKILL}

def query(fields):
    data = subprocess.run(
        ["/usr/bin/nvidia-smi", "--query-" + fields, "--format=csv,noheader,nounits"],
        stdin=subprocess.DEVNULL, capture_output=True, timeout=8, check=True,
        env={"LC_ALL": "C", "PATH": "/usr/bin:/bin"}, cwd="/", text=True,
    )
    return csv.reader(data.stdout.splitlines(), skipinitialspace=True)

def jobs():
    indices = {uuid: int(i) for i, uuid in query("gpu=index,uuid") if uuid in ALLOWED}
    active = {}
    for uuid, pid, mem in query("compute-apps=gpu_uuid,pid,used_memory"):
        active.setdefault(int(pid), []).append((indices.get(uuid), mem if mem.isdigit() else "?"))
    return {p: rows for p, rows in active.items() if p > 1 and all(i is not None for i, _ in rows)}

def owner(pid):
    try:
        with open("/proc/%d/status" % pid, encoding="ascii", errors="replace") as f:
            ids = next(line.split()[1:] for line in f if line.startswith("Uid:"))
        if len(ids) != 4 or len(set(ids)) != 1:
            return None
        uid = int(ids[0])
        if 1001 <= uid < 60000 and uid != 31001:
            return uid
        if uid >= 1000000:
            with open("/proc/%d/cgroup" % pid) as f:
                if re.fullmatch(r"0::/docker/[0-9a-f]{64}(?:/.*)?\n?", f.read()):
                    return uid
    except (OSError, StopIteration, ValueError):
        pass
    return None

def control(action, **kwargs):
    with socket.socket(socket.AF_UNIX) as client:
        client.settimeout(180 if action == "sample" else 30)
        client.connect(SOCKET)
        client.sendall(json.dumps(dict(Action=action, **kwargs)).encode() + b"\n")
        reply = json.loads(client.makefile("rb").readline(32768))
    if not reply.get("OK"):
        raise ValueError("platform rejected request")
    return reply["Holds"] or []


def indices():
    return {int(i): uuid for i, uuid in query("gpu=index,uuid") if uuid in ALLOWED}


def show(holds):
    cards = {uuid: i for i, uuid in indices().items()}
    if not holds:
        print("当前没有预留显卡。")
    for h in holds:
        left = ""
        if h["Phase"] in ("waiting", "idle"):
            until = datetime.fromisoformat(h["Until"])
            left = f" · 剩余 {max(0, int((until-datetime.now(timezone.utc)).total_seconds()))} 秒"
        print(f"GPU {cards.get(h['UUID'], '?')} · {h.get('Account', '待核实')} · {h['Reason']}{left}")


def process_start(pid):
    # /proc/pid/stat field 22, after the final parenthesis of comm.
    return Path(f"/proc/{pid}/stat").read_bytes().rsplit(b")", 1)[1].split()[19].decode()


def queue_exit(event):
    with tempfile.NamedTemporaryFile(mode="w", dir=QUEUE, delete=False) as f:
        json.dump(event, f)
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, f.name + ".json")


def submit_exits():
    for path in QUEUE.glob("*.json"):
        event = json.loads(path.read_bytes())
        if time.time() * 1000 - event["Before"] > 295000:
            syslog.syslog(syslog.LOG_WARNING, "unconfirmed or stale GPU exit dropped")
            path.unlink()
            continue
        pid, start = event.pop("pid"), event.pop("start")
        try:
            if process_start(pid) == start:
                continue
        except (ProcessLookupError, FileNotFoundError):
            pass
        try:
            control("claim", **event)
        except (OSError, ValueError):
            syslog.syslog(syslog.LOG_WARNING, "GPU return not confirmed, retrying")
            continue
        path.unlink()


def monitor():
    submit_exits()
    holders = {h["UUID"]: h.get("Account") for h in control("status")}
    if not holders:
        return
    at = time.time_ns() // 1000000
    samples = {}
    for uuid, used, util in query("gpu=uuid,memory.used,utilization.gpu"):
        if uuid in ALLOWED and used.isdigit() and util.isdigit():
            samples[uuid] = "free" if int(used) == int(util) == 0 else "busy"
    for uuid, pid in query("compute-apps=gpu_uuid,pid"):
        if uuid in samples and not samples[uuid].startswith("active:"):
            account = OPERATORS.get(owner(int(pid)))
            samples[uuid] = "active:" + account if account and account == holders.get(uuid) else "busy"
    control("sample", Before=at, Samples=samples)


def main(args):
    if os.geteuid() != 0:
        return 1
    os.chdir("/")
    if args == ["monitor"] and not os.getenv("SUDO_USER"):
        monitor()
        return 0
    actor = os.getenv("SUDO_USER")
    actor_uid = ACCOUNTS.get(actor)
    if actor_uid not in OPERATORS or os.getenv("SUDO_UID") != str(actor_uid):
        return 1
    if args == ["status"]:
        show(control("status"))
        if any(QUEUE.glob("*.json")):
            print("还有退出请求正在确认，请稍后重查。")
        return 0
    if len(args) == 2 and args[0] == "release" and re.fullmatch("[0-9]{1,2}", args[1]):
        card = indices().get(int(args[1]))
        if not card:
            return 2
        if not any(h["UUID"] == card and h.get("Account") == actor for h in control("status")):
            print("只能释放本人预留的显卡。", file=sys.stderr)
            return 1
        show(control("release", Account=actor, Devices=[card]))
        print("已取消这张卡的预留。正在运行的程序不会被终止。")
        return 0
    syslog.openlog("medai-gpu-task", syslog.LOG_PID, syslog.LOG_AUTHPRIV)
    if args == ["list"]:
        print("GPU\tPID\tUID\tMiB")
        for pid, rows in sorted(jobs().items()):
            uid = owner(pid)
            if uid is not None:
                for i, mem in rows:
                    print(i, pid, uid, mem, sep="\t")
        return 0
    if len(args) != 2 or args[0] not in SIGNALS or not re.fullmatch("[1-9][0-9]{0,6}", args[1]):
        return 2
    action, pid = args[0], int(args[1])
    if pid <= 1 or pid > 4194304:
        return 2
    fd = os.pidfd_open(pid)
    try:
        before = time.time_ns() // 1000000
        start = process_start(pid)
        devices = indices()
        uid = owner(pid)
        rows = jobs().get(pid)
        if uid is None or not rows or owner(pid) != uid:
            syslog.syslog(syslog.LOG_WARNING, f"denied {actor} {action} pid={pid}")
            print("拒绝操作，目标不属于当前可管理的 GPU 计算任务。", file=sys.stderr)
            return 1
        cards = ",".join(str(i) for i, _ in rows)
        event = None
        if uid != actor_uid:
            group = Path(f"/proc/{pid}/cgroup").read_text()
            match = re.fullmatch(r"0::/docker/([0-9a-f]{64})(?:/.*)?\n?", group)
            event = dict(pid=pid, start=start, Before=before, Account=actor,
                         Devices=[devices[i] for i, _ in rows],
                         Container=match[1] if match else "")
            control("status")
            if process_start(pid) != start or owner(pid) != uid or {i for i, _ in jobs().get(pid, [])} != {i for i, _ in rows}:
                return 1
        signal.pidfd_send_signal(fd, SIGNALS[action])
        if event:
            queue_exit(event)
            print("进程退出后将自动复核，运行 gpu-task status 查看归还及预留状态。")
        syslog.syslog(syslog.LOG_NOTICE, f"{actor} {action} pid={pid} uid={uid} gpu={cards}")
        print(f"已发送 {SIGNALS[action].name} 给 PID {pid}，请用 gpu-task list 确认。")
        return 0
    finally:
        os.close(fd)

try:
    sys.exit(main(sys.argv[1:]))
except (OSError, subprocess.SubprocessError, ValueError, KeyError, IndexError, csv.Error):
    sys.exit("无法确认任务或预留状态，请用 gpu-task list 和 gpu-task status 核实。")
