"""Run once per minute as the logged-in Windows user. No deployment secrets."""

import logging
from logging.handlers import RotatingFileHandler
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time


HOME = Path(__file__).resolve().parent
SSH = str(Path(os.environ["SystemRoot"]) / "System32/OpenSSH/ssh.exe") if os.name == "nt" else "ssh"
ENDPOINT = "/usr/bin/python3 -I /var/lib/medai-relay/receive.py"
LOG = logging.getLogger("medai-relay")


def ssh(action, source=subprocess.DEVNULL):
    result = subprocess.run([
        SSH, "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
        "-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=2",
        "medai-campus", ENDPOINT, action,
    ], stdin=source, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        timeout=120 if action == "receive" else 15,
        creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0), check=True)
    return result.stdout.decode("ascii").strip()


def relay(download):
    digest = ssh("request")
    if not digest:
        return
    if not re.fullmatch("[a-f0-9]{64}", digest):
        raise ValueError("Invalid request")
    start = time.monotonic()
    LOG.info("Downloading %s", digest[:12])
    with tempfile.TemporaryDirectory(dir=HOME) as tmp:
        payload = Path(tmp) / "payload.bin"
        download(digest, payload)
        LOG.info("Verified %d bytes in %.1fs", payload.stat().st_size, time.monotonic() - start)
        if ssh("request") != digest:
            LOG.info("Request expired or changed, skipped upload")
            return
        with payload.open("rb") as stream:
            if ssh("receive", stream) != digest:
                raise ValueError("Missing SSH acknowledgement")
    LOG.info("Delivered %s in %.1fs", digest[:12], time.monotonic() - start)


def main():
    # The task runs with Python isolated mode, which omits the script directory.
    sys.path.insert(0, str(HOME))
    from relay_download import download
    handler = RotatingFileHandler(HOME / "relay.log", maxBytes=256 * 1024, backupCount=2, encoding="utf-8")
    handler.setFormatter(logging.Formatter("%(asctime)s %(levelname)s %(message)s"))
    LOG.addHandler(handler)
    LOG.setLevel(logging.INFO)
    try:
        relay(download)
    except (OSError, subprocess.SubprocessError, ValueError) as exc:
        LOG.error("Delivery check failed (%s). Will retry on the next check.", type(exc).__name__)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
