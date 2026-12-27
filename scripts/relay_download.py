"""Download a release using the ciphertext digest from an authenticated manifest."""

from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time


SITE = "https://medai-research-group.github.io/MedAI-Compute-Community"
LIMIT = 95 * 1024 * 1024
CHUNK = 512 * 1024
CURL = str(Path(os.environ["SystemRoot"]) / "System32" / "curl.exe") if os.name == "nt" else "curl"


def _request(url, start, stop, target):
    # Keep response bodies out of stdout, including on failed transfers.
    result = subprocess.run([
        CURL, "--disable", "--silent", "--fail", "--proto", "=https",
        "--connect-timeout", "10", "--max-time", "45",
        "--range", f"{start}-{stop - 1}", "--max-filesize", str(stop - start),
        "--output", str(target), "--write-out", "%{response_code}\n%{header_json}", url,
    ], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        timeout=50, check=True, creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
    status, _, headers = result.stdout.partition(b"\n")
    if status.rstrip(b"\r") != b"206":
        raise ValueError("Expected HTTP partial content")
    ranges = json.loads(headers).get("content-range")
    if not isinstance(ranges, list) or len(ranges) != 1:
        raise ValueError("Expected one Content-Range header")
    with target.open("rb") as body:
        return body.read(stop - start + 1), ranges[0]


def _part(url, directory, start, deadline, total=None):
    stop = min(start + CHUNK, total) if total is not None else CHUNK
    target = directory / str(start)
    for attempt in range(3):
        if time.monotonic() >= deadline:
            raise TimeoutError("Release download exceeded the relay window")
        try:
            data, header = _request(url, start, stop, target)
            match = re.fullmatch(r"bytes ([0-9]+)-([0-9]+)/([1-9][0-9]{0,7})", header)
            if not match:
                raise ValueError("Invalid Content-Range")
            size = int(match[3])
            end = min(stop, size)
            if (size > LIMIT or (total is not None and size != total)
                    or header != f"bytes {start}-{end - 1}/{size}" or len(data) != end - start):
                raise ValueError("Invalid release range or length")
            return data, size
        except (subprocess.SubprocessError, ValueError):
            if attempt == 2:
                raise ValueError(f"Release download failed at offset {start}") from None
            time.sleep(2 ** attempt)
        finally:
            target.unlink(missing_ok=True)


def download(digest: str, destination: Path) -> None:
    """Atomically create destination after verifying the complete ciphertext."""
    if not isinstance(digest, str) or not re.fullmatch(r"[0-9a-f]{64}", digest):
        raise ValueError("Invalid SHA256 digest")
    if os.path.lexists(destination):
        raise FileExistsError(destination)
    url = f"{SITE}/{digest}.bin"
    with tempfile.TemporaryDirectory(dir=destination.parent) as temp:
        directory = Path(temp)
        staged = directory / "release.bin"
        # Stop starting new requests before the server's fallback deadline.
        # Leave time for the last in-flight curl, SSH and temporary file cleanup.
        deadline = time.monotonic() + 75
        first, total = _part(url, directory, 0, deadline)
        checksum = hashlib.sha256(first)

        def fetch(start):
            return _part(url, directory, start, deadline, total)[0]

        with staged.open("xb") as output, ThreadPoolExecutor(max_workers=10) as pool:
            output.write(first)
            for data in pool.map(fetch, range(CHUNK, total, CHUNK)):
                output.write(data)
                checksum.update(data)
        if staged.stat().st_size != total or checksum.hexdigest() != digest:
            raise ValueError("Release size or SHA256 mismatch")
        # A concurrent writer must never be overwritten.
        os.link(staged, destination)
