"""Linux, non-root, TensorBoard 2.16+. Synthetic event files, no training."""
import json
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

from tensorboard.compat.proto.event_pb2 import Event
from tensorboard.compat.proto.summary_pb2 import Summary
from tensorboard.summary.writer.event_file_writer import EventFileWriter


launcher = (Path(__file__).resolve().parents[1] / "server/service/instance/tensorboard.py").read_text()


def write(folder, loss):
    writer = EventFileWriter(str(folder))
    writer.add_event(Event(wall_time=1234, step=7, summary=Summary(
        value=[Summary.Value(tag="loss", simple_value=loss)])))
    writer.close()


def check(folder, loss=None, exit_code=0):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    view = folder.parent / "view"
    with subprocess.Popen([sys.executable, "-P", "-c", launcher, str(folder),
                           str(port), str(folder.stat().st_ino), str(view)],
                          cwd=folder, stdin=subprocess.PIPE) as proc:
        try:
            if exit_code:
                assert proc.wait(timeout=30) == exit_code
                return
            base = f"http://127.0.0.1:{port}/data/"

            def read(endpoint):
                with urllib.request.urlopen(base + endpoint, timeout=2) as response:
                    return json.load(response)

            for _ in range(100):
                assert proc.poll() is None, proc.returncode
                try:
                    assert read("logdir")["logdir"] == str(view)
                    tags = read("plugin/scalars/tags")
                    if tags:
                        break
                except urllib.error.URLError:
                    pass
                time.sleep(0.25)
            else:
                raise AssertionError("no scalar data")
            assert list(tags) == ["."], tags
            for _ in range(2):
                points = read("plugin/scalars/scalars?run=.&tag=loss")
                assert [p[1:] for p in points] == [[7, loss]], points
        finally:
            proc.stdin.close()
            if proc.poll() is None:
                proc.wait(timeout=15)


with tempfile.TemporaryDirectory() as root:
    a, b = Path(root) / "a", Path(root) / "b"
    a.mkdir()
    check(a, exit_code=42)
    damaged = a / "events.out.tfevents.broken"
    damaged.write_bytes(b"short")
    check(a, exit_code=43)
    damaged.unlink()
    write(a, 0.25)
    write(a / "nested", 0.99)
    write(b, 0.75)
    check(a, 0.25)
    check(b, 0.75)
