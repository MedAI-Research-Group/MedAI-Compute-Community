"""Executed via python3 -P -c inside the member's container."""
import os
import signal
import socket
import stat
import sys
import shutil
import threading


def watch():
    os.read(0, 1)
    os.kill(os.getpid(), signal.SIGTERM)
    threading.Event().wait(10)
    os._exit(1)


def verify_events(folder):
    # Pin the selected regular files, never let the recursive logdir reader
    # wander through member-created subdirectories or links.
    found = False
    count = 0
    with os.scandir(".") as entries:
        for entry in entries:
            if not entry.name.startswith("events.out.tfevents."):
                continue
            count += 1
            if count > 256 or not entry.is_file(follow_symlinks=False):
                sys.exit(44)
            fd = os.open(entry.name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
            info = os.fstat(fd)
            if not stat.S_ISREG(info.st_mode):
                sys.exit(44)
            if not info.st_size:
                os.close(fd)
                continue
            name = os.path.join(folder, entry.name)
            os.symlink("/proc/self/fd/" + str(fd), name)
            # RawEventFileLoader can end silently on a damaged TFRecord.
            # Verify framing against the size seen before the read.
            consumed = 0
            try:
                for record in RawEventFileLoader(name).Load():
                    event = Event.FromString(record)
                    found |= bool(event.summary.value)
                    consumed += len(record) + 16
                    if consumed >= info.st_size:
                        break
            except Exception:
                sys.exit(43)
            if consumed < info.st_size:
                sys.exit(43)
    if not found:
        sys.exit(42)


threading.Thread(target=watch, daemon=True).start()
directory, port, inode, logs = sys.argv[1:]
if os.getuid() == 0 or os.getcwd() != directory or os.stat(".").st_ino != int(inode):
    sys.exit(44)
with socket.socket() as check:
    check.bind(("127.0.0.1", int(port)))
try:
    from tensorboard import program
    from tensorboard.backend.event_processing.event_file_loader import RawEventFileLoader
    from tensorboard.compat.proto.event_pb2 import Event
except ImportError:
    sys.exit(41)

signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
os.mkdir(logs, 0o700)
try:
    verify_events(logs)
    board = program.TensorBoard()
    board.configure(argv=["tensorboard", "--host=127.0.0.1", "--port=" + port,
                          "--load_fast=false", "--logdir=" + logs])
    board.launch()
    signal.pause()
finally:
    shutil.rmtree(logs, ignore_errors=True)
