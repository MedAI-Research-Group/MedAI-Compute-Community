#!/usr/bin/python3
"""Publish or install an authenticated release through an untrusted static cache."""

import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import time

from cryptography.fernet import Fernet


SITE = "https://medai-research-group.github.io/MedAI-Compute-Community"
ROOT = Path("/data/medai-tianqi")
CONFIG = Path("/etc/medai-tianqi/delivery")
STATE = Path("/var/lib/medai-delivery")
LIMIT = 95 * 1024 * 1024


def publish(package, site):
    cipher = Fernet(os.environ["DELIVERY_KEY"].strip().encode())
    sha = os.environ["GITHUB_SHA"]
    run = int(os.environ["GITHUB_RUN_NUMBER"])
    attempt = int(os.environ["GITHUB_RUN_ATTEMPT"])
    archive = package / f"medai-tianqi-{sha}.tar.gz"
    subprocess.run(["sha256sum", "--check", "--strict", "SHA256SUMS"], cwd=package, check=True)
    payload = cipher.encrypt(archive.read_bytes())
    if len(payload) > LIMIT:
        raise ValueError("Release exceeds the delivery size limit")
    digest = hashlib.sha256(payload).hexdigest()
    site.mkdir()
    (site / f"{digest}.bin").write_bytes(payload)
    (site / "release.txt").write_bytes(cipher.encrypt(f"v1 {run} {attempt} {sha} {digest}".encode()))


def fetch(name, limit):
    return subprocess.check_output([
        "curl", "--fail", "--silent", "--show-error", "--connect-timeout", "10",
        "--max-time", "180", "--retry", "2", "--retry-all-errors",
        "--max-filesize", str(limit), f"{SITE}/{name}",
    ])


def pull():
    cipher = Fernet((CONFIG / "key").read_bytes().strip())
    # One cache key per minute. Payload names are immutable even across reruns.
    manifest = cipher.decrypt(fetch(f"release.txt?t={int(time.time()) // 60}", 2048)).decode()
    match = re.fullmatch(r"v1 (\d+) (\d+) ([a-f0-9]{40}) ([a-f0-9]{64})", manifest)
    if not match:
        raise ValueError("Invalid release manifest")
    run, attempt, sha, digest = match.groups()
    marker = STATE / "attempted"
    if marker.exists():
        last_run, last_attempt = marker.read_text().split()
        if (int(run), int(attempt)) <= (int(last_run), int(last_attempt)):
            return

    with tempfile.TemporaryDirectory(dir=STATE) as temp:
        stage = Path(temp)
        current = (ROOT / "REVISION").read_text().strip()
        archive = stage / "release.tar.gz"
        if sha != current:
            payload = fetch(f"{digest}.bin", LIMIT)
            if hashlib.sha256(payload).hexdigest() != digest:
                raise ValueError("Wrong release digest")
            archive.write_bytes(cipher.decrypt(payload))
            with tarfile.open(archive, "r:gz") as contents:
                if contents.extractfile("REVISION").read(42) != (sha + "\n").encode():
                    raise ValueError("Wrong release revision")

        # Retry transport failures, but never loop on a failed service restart.
        record = stage / "attempted"
        record.write_text(f"{run} {attempt}\n")
        record.replace(marker)
        if sha != current:
            print(f"Installing {sha} from run {run}, attempt {attempt}", flush=True)
            subprocess.run(["bash", CONFIG / "deploy.sh", archive], check=True)


if __name__ == "__main__":
    if sys.argv[1:] == ["pull"]:
        pull()
    elif len(sys.argv) == 4 and sys.argv[1] == "publish":
        publish(Path(sys.argv[2]), Path(sys.argv[3]))
    else:
        sys.exit("Usage: delivery.py pull | publish PACKAGE SITE")
