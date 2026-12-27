#!/usr/bin/python3
"""Publish or install an authenticated release through an untrusted static cache."""

from concurrent.futures import ThreadPoolExecutor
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


def request(name, limit, byte_range=None):
    # curl can truncate a file before a retry, but cannot retract partial stdout.
    with tempfile.TemporaryDirectory(dir=STATE) as temp:
        target = Path(temp) / "download"
        headers = subprocess.check_output([
            "curl", "--fail", "--silent", "--show-error", "--connect-timeout", "10",
            "--max-time", "100", "--speed-limit", "1024", "--speed-time", "25",
            "--retry", "3", "--retry-all-errors",
            "--write-out", "%header{content-range}",
            *(["--range", byte_range] if byte_range else []),
            "--max-filesize", str(limit), "--output", target, f"{SITE}/{name}",
        ])
        return target.read_bytes(), headers.decode().strip()


def fetch(name, limit):
    # Long single transfers to campus stall. Retry bounded ranges independently
    # and verify the assembled ciphertext in pull() before decryption.
    chunk = 128 * 1024
    if limit <= chunk:
        return request(name, limit)[0]
    first, header = request(name, chunk, f"0-{chunk - 1}")
    match = re.fullmatch(r"bytes 0-(\d+)/(\d+)", header)
    if not match or not 0 < int(match[2]) <= limit:
        raise ValueError("Invalid release size")
    total = int(match[2])
    if len(first) != min(total, chunk) or int(match[1]) != len(first) - 1:
        raise ValueError("Invalid first range")

    def part(start):
        stop = min(start + chunk, total)
        span = f"{start}-{stop - 1}"
        data, received = request(name, stop - start, span)
        if received != f"bytes {span}/{total}" or len(data) != stop - start:
            raise ValueError("Invalid release range")
        return data

    with ThreadPoolExecutor(max_workers=16) as pool:
        return first + b"".join(pool.map(part, range(chunk, total, chunk)))


def installed(contents, sha):
    if (ROOT / "REVISION").read_text().strip() != sha:
        return False
    # A manual build can have the same revision but different files. The host
    # customizes index.html and retains extra assets from the previous version.
    checksums = {}
    for line in contents.extractfile("SHA256SUMS").read().decode().splitlines():
        digest, name = line.split("  ", 1)
        checksums[name] = digest
    if not {"server", "source.tar.gz"} <= checksums.keys():
        raise ValueError("Incomplete release manifest")
    for name, digest in checksums.items():
        if name == "web/index.html":
            continue
        if name not in ("server", "REVISION", "source.tar.gz") and not name.startswith("web/"):
            raise ValueError("Unexpected release file")
        if ".." in Path(name).parts:
            raise ValueError("Invalid release path")
        path = ROOT / ("bin/server" if name == "server" else name)
        if not path.is_file():
            return False
        with path.open("rb") as src:
            if hashlib.file_digest(src, "sha256").hexdigest() != digest:
                return False
    return True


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
        archive = stage / "release.tar.gz"
        payload = fetch(f"{digest}.bin", LIMIT)
        if hashlib.sha256(payload).hexdigest() != digest:
            raise ValueError("Wrong release digest")
        archive.write_bytes(cipher.decrypt(payload))
        with tarfile.open(archive, "r:gz") as contents:
            if contents.extractfile("REVISION").read(42) != (sha + "\n").encode():
                raise ValueError("Wrong release revision")
            matches = installed(contents, sha)

        # Retry transport failures, but never loop on a failed service restart.
        record = stage / "attempted"
        record.write_text(f"{run} {attempt}\n")
        record.replace(marker)
        if not matches:
            print(f"Installing {sha} from run {run}, attempt {attempt}", flush=True)
            subprocess.run(["bash", CONFIG / "deploy.sh", archive], check=True)


if __name__ == "__main__":
    if sys.argv[1:] == ["pull"]:
        pull()
    elif len(sys.argv) == 4 and sys.argv[1] == "publish":
        publish(Path(sys.argv[2]), Path(sys.argv[3]))
    else:
        sys.exit("Usage: delivery.py pull | publish PACKAGE SITE")
