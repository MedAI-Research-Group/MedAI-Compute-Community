import hashlib
import json
import math
import os
from pathlib import Path
import stat
import subprocess
import sys
import time

BLOCK = 1024 * 1024
LIMIT = 32 * BLOCK


def stamp(info):
    # Windows lstat and fstat can report different meanings for ctime.
    return (info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns,
            info.st_ctime_ns if os.name == "posix" else None)


def files(path):
    info = path.lstat()
    if stat.S_ISDIR(info.st_mode):
        with os.scandir(path) as entries:
            for entry in entries:
                yield from files(Path(entry.path))
    elif stat.S_ISREG(info.st_mode):
        yield path, info
    else:
        raise ValueError(f"不支持符号链接或特殊文件 {str(path)!r}")


def blocks(path, expected, offset):
    def check():
        if stamp(os.fstat(source.fileno())) != stamp(expected):
            raise ValueError(f"文件已变化 {str(path)!r}")

    flags = getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
    with open(path, "rb", opener=lambda name, mode: os.open(name, mode | flags)) as source:
        check()
        source.seek(offset)
        remaining = expected.st_size - offset
        while remaining:
            data = source.read(min(remaining, BLOCK))
            if not data:
                raise ValueError(f"文件已截断 {str(path)!r}")
            remaining -= len(data)
            yield data
        check()


def progress(label, total, last, force=False):
    now = time.monotonic()
    if force or now - last >= 1:
        print(f"\r{label} {total / BLOCK:.1f} MiB", end="\n" if force else "", flush=True)
        return now
    return last


def upload_progress(total, size, last, previous):
    now = time.monotonic()
    if now - last < 1 or total >= size:
        return last, previous
    speed = (total - previous) / (now - last)
    minutes, seconds = divmod(math.ceil((size - total) / speed), 60)
    hours, minutes = divmod(minutes, 60)
    rate = (f"{speed / 2**20:.1f} MiB/s" if speed >= 2**20 else
            f"{speed / 1024:.1f} KiB/s" if speed >= 1024 else f"{speed:.0f} B/s")
    print(f"\r上传进度（含断点） {total / BLOCK:.1f} / {size / BLOCK:.1f} MiB · "
          f"{rate} · 预计剩余 {hours:02}:{minutes:02}:{seconds:02}    ", end="", flush=True)
    return now, total


def scan(root):
    for parent in root.parents:
        if parent.is_symlink():
            raise ValueError("路径不能包含符号链接")
    folder = stat.S_ISDIR(root.lstat().st_mode)
    items = []
    path_bytes = 0
    for path, info in files(root):
        name = path.relative_to(root).as_posix() if folder else path.name
        path_bytes += len(name.encode("utf-8"))
        if len(items) >= 100000 or path_bytes > LIMIT:
            raise ValueError("最多上传 100000 个文件，清单不能超过 32 MiB")
        items.append((name, path, info))
    if not items:
        raise ValueError("目录中没有文件")
    items.sort()
    line = bytearray(b'{"folder":' + (b'true' if folder else b'false') + b',"files":[')
    total = last = 0
    for i, (name, path, info) in enumerate(items):
        digest = hashlib.sha256()
        for data in blocks(path, info, 0):
            digest.update(data)
            total += len(data)
            last = progress("已计算 SHA256", total, last)
        entry = dict(path=name, size=info.st_size, sha256=digest.hexdigest())
        if i:
            line.extend(b',')
        line.extend(json.dumps(entry, ensure_ascii=False, separators=(",", ":")).encode())
        if len(line) + 3 > LIMIT:
            raise ValueError("清单超过 32 MiB")
    line.extend(b']}\n')
    progress(f"已扫描 {len(items)} 个文件，共", total, last, True)
    return line, items


def reply(stream):
    line = stream.readline(LIMIT + 1)
    if len(line) > LIMIT or not line.endswith(b"\n"):
        raise ValueError("SSH 连接中断或响应过长")
    result = json.loads(line.decode())
    if not isinstance(result, dict):
        raise ValueError("无效的服务器响应")
    if result.get("status") == "error":
        raise ValueError(f"服务器拒绝上传 {str(result.get('message', ''))[:1024]!r}")
    return result


def exchange(proc, line, items):
    proc.stdin.write(line)
    proc.stdin.flush()
    response = reply(proc.stdout)
    if response.get("status") == "waiting":
        print("清单已提交，等待网页审批。请保持终端开启。", flush=True)
        while response.get("status") == "waiting":
            response = reply(proc.stdout)
    offsets = response.get("offsets")
    if (response.get("status") != "ready" or not isinstance(offsets, list)
            or len(offsets) != len(items)
            or any(type(n) is not int or not 0 <= n <= info.st_size
                   for n, (_, _, info) in zip(offsets, items))):
        raise ValueError("未收到有效的上传许可和断点")
    size = sum(info.st_size for _, _, info in items)
    total = previous = resumed = sum(offsets)
    last = time.monotonic()
    for (_, path, info), offset in zip(items, offsets):
        for data in blocks(path, info, offset):
            proc.stdin.write(data)
            total += len(data)
            last, previous = upload_progress(total, size, last, previous)
    proc.stdin.flush()
    proc.stdin.close()
    if previous > resumed:
        print()
    progress("等待服务器校验，共", total, last, True)
    if reply(proc.stdout).get("status") != "done" or proc.wait() != 0:
        raise ValueError("SSH 未正常完成上传")


def upload(root, host, port, task, fingerprint):
    line, items = scan(root)
    print(f"请核对 SSH 主机指纹 {fingerprint}，不一致请立即退出。\n"
          "在 SSH 密码提示处输入网页提供的临时上传码。", flush=True)
    command = [
        "ssh", "-T", "-F", "/dev/null", "-p", str(port), "-S", "none",
        "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ForwardX11=no",
        "-o", "PubkeyAuthentication=no", "-o", "PreferredAuthentications=password",
        "-o", "NumberOfPasswordPrompts=1", "-o", "StrictHostKeyChecking=ask",
        "-o", "ServerAliveInterval=30", f"upload-{task}@{host}", "medai-dataset-v1",
    ]
    with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        try:
            exchange(proc, line, items)
        except BaseException:
            proc.kill()
            raise
    print("上传完成。")


if __name__ == "__main__":
    try:
        print("输入文件或目录路径（无需引号）", flush=True)
        with open("/dev/tty", encoding="utf-8") as tty:
            source = tty.readline().rstrip("\n")
        if not source:
            raise ValueError("路径不能为空")
        upload(Path(source).expanduser(), *sys.argv[1:])
    except (KeyboardInterrupt, OSError, ValueError, RecursionError) as error:
        sys.exit(f"上传中断 {error}\n请查看网页任务状态，可重新执行命令选择原文件续传。")
