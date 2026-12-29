#!/usr/bin/python3 -IS
"""Collect independent usage snapshots for the designated SSH accounts."""
import csv
import ipaddress
import json
import os
import pwd
import re
import subprocess
import tempfile
import time
from pathlib import Path

STATE = Path("/var/lib/medai-host-account/status.json")
ACCOUNTS = {"scj": 1001, "ddf": 1002}
ERRORS = (OSError, ValueError, KeyError, IndexError, subprocess.SubprocessError)


def read(*args, timeout=4):
    return subprocess.run(args, check=True, timeout=timeout, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                          text=True, env={"LC_ALL": "C", "PATH": "/usr/bin:/bin"}).stdout


def sessions(uid, account):
    active = []
    for row in read("/usr/bin/loginctl", "list-sessions", "--no-legend", "--no-pager").splitlines():
        fields = row.split()
        if len(fields) < 3 or fields[1:3] != [str(uid), account]:
            continue
        info = read("/usr/bin/loginctl", "show-session", fields[0],
                    "-p", "Service", "-p", "RemoteHost", "-p", "State")
        props = dict(line.split("=", 1) for line in info.splitlines())
        if props["Service"] == "sshd" and props["State"] != "closing":
            active.append(props.get("RemoteHost", "")[:128] or "未知来源")
    return active


def resources(uid, now, state):
    group = Path(f"/sys/fs/cgroup/user.slice/user-{uid}.slice")
    if not group.exists():
        return dict(cpu=0, memory=0)
    stats = dict(line.split() for line in (group / "cpu.stat").read_text().splitlines())
    ticks = int(stats["usage_usec"])
    group_id = group.stat().st_ino
    delta = now - state.get("at", now)
    cpu = None
    if group_id == state.get("group") and 0 < delta <= 45 and ticks >= state["ticks"]:
        cpu = round((ticks - state["ticks"]) / delta / 1e6, 2)
    return dict(cpu=cpu, memory=int((group / "memory.current").read_text()),
                group=group_id, ticks=ticks)


def gpu_jobs(uid):
    def query(fields):
        return csv.reader(read("/usr/bin/nvidia-smi", "--query-" + fields,
                               "--format=csv,noheader,nounits").splitlines(), skipinitialspace=True)
    cards = {uuid: int(index) for index, uuid in query("gpu=index,uuid")}
    if not cards:
        raise ValueError("GPU inventory missing")
    jobs = {}
    for uuid, pid, memory in query("compute-apps=gpu_uuid,pid,used_memory"):
        proc = Path("/proc") / str(int(pid))
        try:
            if proc.stat().st_uid != uid:
                continue
            start = int((proc / "stat").read_bytes().rsplit(b")", 1)[1].split()[19])
        except (FileNotFoundError, ProcessLookupError):
            continue
        jobs[f"{uuid}/{pid}/{start}"] = dict(card=cards[uuid], pid=int(pid),
                                            mib=int(memory) if memory.isdigit() else None)
    return cards, jobs


def observe(state, jobs, now):
    previous = state.get("jobs", {})
    elapsed = now - state.get("gpuAt", now)
    continuous = 0 < elapsed <= 45
    events, occupied = [], set()
    for key, job in jobs.items():
        old = previous.get(key) if continuous else None
        job["since"] = old["since"] if old else now
        if old:
            occupied.add(job["card"])
        else:
            events.append(dict(at=now, kind="start", pid=job["pid"], cards=str(job["card"])))
    if continuous:
        for key, job in previous.items():
            if key not in jobs:
                events.append(dict(at=now, kind="end", pid=job["pid"], cards=str(job["card"]),
                                   duration=now - job["since"]))
    state["gpuSeconds"] += len(occupied) * elapsed
    state["history"] = (state.get("history", []) + events)[-300:]
    state.update(jobs=jobs, gpuAt=now)


def parse_event(item, account="scj"):
    msg, tag = item.get("MESSAGE"), item.get("SYSLOG_IDENTIFIER")
    if item.get("_UID") != "0" or not isinstance(msg, str):
        return
    at = int(item["__REALTIME_TIMESTAMP"]) // 1000000
    if tag == "sshd":
        match = re.match(rf"Accepted \S+ for {account} from (\S+) port \d+", msg)
        if match:
            return dict(kind="login", at=at, ip=str(ipaddress.ip_address(match[1])))
        if msg == f"pam_unix(sshd:session): session closed for user {account}":
            return dict(kind="logout", at=at)
    if tag == "medai-gpu-task":
        match = re.fullmatch(rf"{account} (stop|kill) pid=(\d+) uid=(\d+) gpu=(\d+(?:,\d+)*)", msg)
        if match:
            kind, pid, uid, cards = match.groups()
            return dict(kind=kind, at=at, pid=int(pid), uid=int(uid), cards=cards)
        match = re.fullmatch(rf"denied {account} (?:stop|kill) pid=(\d+)", msg)
        if match:
            return dict(kind="denied", at=at, pid=int(match[1]))


def journal(state, now, account):
    last = state.get("logAt", now - 7 * 86400)
    try:
        lines = read("/usr/bin/journalctl", "-t", "sshd", "-t", "medai-gpu-task", "_UID=0",
                     "--since", f"@{last - 1}", "--no-pager", "-o", "json", "-n", "400",
                     "--output-fields=MESSAGE,SYSLOG_IDENTIFIER,_UID",
                     f"--grep=for (user )?{account}( |$)|^{account} |^denied {account} ")
    except subprocess.CalledProcessError as exc:
        # journalctl --grep exits with 1 when no entries match.
        if exc.returncode != 1 or exc.stderr or exc.stdout:
            raise
        lines = ""
    events = {e["id"]: e for e in state.get("journal", [])}
    for line in lines.splitlines():
        item = json.loads(line)
        event = parse_event(item, account)
        if event:
            event["id"] = item["__CURSOR"]
            events[event["id"]] = event
    state["journal"] = sorted(events.values(), key=lambda e: e["at"])[-300:]
    login = next((e for e in reversed(state["journal"]) if e["kind"] == "login"), None)
    if login:
        state["login"] = login
    state["logAt"] = now


def collect(account):
    user = pwd.getpwnam(account)
    path = STATE if account == "scj" else STATE.with_name("ddf.json")
    uid = user.pw_uid
    now = int(time.time())
    state = json.loads(path.read_bytes()) if path.exists() else dict(uid=uid, since=now, gpuSeconds=0)
    if uid != state["uid"] or user.pw_dir != f"/home/{account}" or uid != ACCOUNTS[account]:
        raise ValueError("unexpected account identity")
    issues = []
    try:
        state["sessions"] = sessions(uid, account)
    except ERRORS:
        issues.append("SSH 会话")
        state["sessions"] = None
    try:
        counters = resources(uid, now, state)
    except ERRORS:
        issues.append("CPU 与内存")
        counters = dict(cpu=None, memory=None)
    state.pop("group", None)
    state.update(counters)
    try:
        cards, jobs = gpu_jobs(uid)
        observe(state, jobs, now)
        state["cards"] = cards
    except ERRORS:
        issues.append("GPU")
    try:
        journal(state, now, account)
    except ERRORS:
        issues.append("操作日志")
    if now - state.get("diskAttempt", 0) >= 900:
        state["diskAttempt"] = now
        try:
            state["disk"] = int(read("/usr/bin/du", "-sx", "-B1", "--", user.pw_dir,
                                     timeout=8).split()[0])
            state["diskAt"] = now
        except ERRORS:
            pass
    if state.get("diskAt") != state.get("diskAttempt"):
        issues.append("家目录用量")
    state.update(at=now, issues=issues)
    with tempfile.NamedTemporaryFile(dir=STATE.parent, mode="w", delete=False) as f:
        json.dump(state, f, separators=(",", ":"))
        f.flush()
        os.fchmod(f.fileno(), 0o640)
    os.replace(f.name, path)


if __name__ == "__main__":
    failed = []
    for account in ACCOUNTS:
        try:
            collect(account)
        except ERRORS:
            failed.append(account)
    if failed:
        raise SystemExit("Failed to sample " + ", ".join(failed))
