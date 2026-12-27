"""Unprivileged SSH endpoint. Accept one ciphertext for the current request."""

import hashlib
import os
from pathlib import Path
import re
import sys
import tempfile


ROOT = Path("/var/lib/medai-relay")
LIMIT = 95 * 1024 * 1024


def requested():
    try:
        digest = (ROOT / "request").read_text(encoding="ascii").strip()
    except FileNotFoundError:
        return ""
    if not re.fullmatch("[a-f0-9]{64}", digest):
        raise ValueError("Invalid request")
    return digest


def receive(stream):
    digest = requested()
    if not digest:
        raise ValueError("No pending request")
    inbox = ROOT / "inbox"
    checksum = hashlib.sha256()
    size = 0
    with tempfile.TemporaryDirectory(dir=inbox) as tmp:
        staged = Path(tmp) / "partial"
        with staged.open("xb") as output:
            while chunk := stream.read(256 * 1024):
                size += len(chunk)
                if size > LIMIT:
                    raise ValueError("Encrypted release too large")
                checksum.update(chunk)
                output.write(chunk)
        if not size or checksum.hexdigest() != digest or requested() != digest:
            raise ValueError("Release does not match the current request")
        staged.replace(inbox / "payload.bin")
    return digest


if __name__ == "__main__":
    os.umask(0o077)
    if sys.argv[1:] == ["request"]:
        print(requested())
    elif sys.argv[1:] == ["receive"]:
        print(receive(sys.stdin.buffer))
    else:
        sys.exit("Expected request or receive")
