#!/usr/bin/env python3
"""Recover a pristine web build from the previous successful main push."""

import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import zipfile


REPOSITORY = "MedAI-Research-Group/MedAI-Compute-Community"
WORKFLOW = "medai-tianqi.yml"
SHA = re.compile("[0-9a-f]{40}")


def git(*args):
    return subprocess.check_output(["git", "--no-replace-objects", *args],
                                   stderr=subprocess.DEVNULL, timeout=15)


def eligible(base: str, head: str) -> bool:
    if not SHA.fullmatch(base) or not SHA.fullmatch(head) or base == head:
        return False
    try:
        for commit in (base, head):
            if git("cat-file", "-t", commit) != b"commit\n":
                return False
        git("merge-base", "--is-ancestor", base, head)
        web = git("ls-tree", base, "--", "web")
        if not web.startswith(b"040000 tree ") or web != git("ls-tree", head, "--", "web"):
            return False
        # Inspect both sides of moves, including mode changes and deletions.
        diff = git("diff", "--no-renames", "-z", "--raw", "--ignore-submodules=none",
                   base, head, "--")
    except (OSError, subprocess.SubprocessError):
        return False
    if not diff:
        return False
    added, deleted = set(), set()
    fields = iter(diff.split(b"\0")[:-1])
    for metadata, path in zip(fields, fields, strict=True):
        old, new, _, _, status = metadata[1:].split()
        if not {old, new} <= {b"000000", b"100644", b"100755"}:
            return False
        if not (path.startswith(b"server/service/") and path.endswith(b".go") or
                path.startswith(b"server/integration/") and path.endswith(b"_test.go")):
            return False
        if status == b"A":
            added.add(os.path.dirname(path))
        elif status == b"D":
            deleted.add(os.path.dirname(path))
    # With rename detection off, conservatively exclude possible cross-directory moves.
    return not added or not deleted or len(added | deleted) == 1


def extract_web(archive: Path, revision: str, output: Path):
    if not SHA.fullmatch(revision) or os.path.lexists(output):
        raise ValueError("Invalid revision or destination")
    seen, actual, expected = set(), {}, {}
    required = {"REVISION", "server", "source.tar.gz", "web/index.html"}
    with tempfile.TemporaryDirectory(dir=output.parent) as temp:
        web = Path(temp) / "web"
        with tarfile.open(archive, "r|gz") as release:
            for member in release:
                name = member.name
                parts = name.split("/")
                if (name in seen or "\\" in name or ":" in name or
                        {"", ".", "..", ".retained-assets"}.intersection(parts)):
                    raise ValueError("Unsafe release path")
                seen.add(name)
                if member.isdir() and parts[0] == "web":
                    (Path(temp) / name).mkdir(parents=True, exist_ok=True)
                    continue
                if member.type not in (tarfile.REGTYPE, tarfile.AREGTYPE):
                    raise ValueError("Unexpected release entry")
                with release.extractfile(member) as src:
                    if name == "SHA256SUMS":
                        for line in src.read().decode().splitlines():
                            digest, path = line.split("  ", 1)
                            if path in expected:
                                raise ValueError("Duplicate checksum")
                            expected[path] = digest
                    elif name == "REVISION":
                        data = src.read()
                        if data != (revision + "\n").encode():
                            raise ValueError("Wrong revision")
                        actual[name] = hashlib.sha256(data).hexdigest()
                    elif name in ("server", "source.tar.gz"):
                        actual[name] = hashlib.file_digest(src, "sha256").hexdigest()
                    elif name.startswith("web/"):
                        target = Path(temp) / name
                        target.parent.mkdir(parents=True, exist_ok=True)
                        with target.open("xb") as dst:
                            shutil.copyfileobj(src, dst)
                        with target.open("rb") as saved:
                            actual[name] = hashlib.file_digest(saved, "sha256").hexdigest()
                    else:
                        raise ValueError("Unexpected release file")
        if not required <= actual.keys() or actual != expected:
            raise ValueError("Incomplete or damaged release")
        index = (web / "index.html").read_text(encoding="utf-8")
        if not index.strip() or re.search(r"""\bname\s*=\s*["']?medai-site\b""", index, re.I):
            raise ValueError("Invalid or configured web build")
        web.rename(output)


def gh(path, stdout):
    return subprocess.run(
        ["gh", "api", "--hostname", "github.com", f"repos/{REPOSITORY}/actions/{path}"],
        check=True, timeout=60, stdout=stdout, stderr=subprocess.DEVNULL,
    ).stdout


def api(path: str) -> dict:
    return json.loads(gh(path, subprocess.PIPE))


def download(artifact_id: int, destination: Path):
    with destination.open("xb") as dst:
        gh(f"artifacts/{artifact_id}/zip", dst)


def find_artifact(base, number):
    query = f"branch=main&event=push&status=success&head_sha={base}&per_page=100"
    result = api(f"workflows/{WORKFLOW}/runs?{query}")
    runs = result["workflow_runs"]
    if result["total_count"] != len(runs):
        raise ValueError("Incomplete run listing")
    run, = (r for r in runs if
            r["path"] == f".github/workflows/{WORKFLOW}" and
            r["status"] == "completed" and r["conclusion"] == "success" and
            r["event"] == "push" and r["head_branch"] == "main" and
            r["head_sha"] == base and 0 < r["run_number"] < number and
            r["repository"]["full_name"] == REPOSITORY and
            r["repository"]["fork"] is False and
            r["head_repository"]["full_name"] == REPOSITORY and
            r["head_repository"]["fork"] is False)
    name = f"medai-tianqi-release-{base}"
    result = api(f"runs/{int(run['id'])}/artifacts?name={name}&per_page=100")
    if result["total_count"] != len(result["artifacts"]):
        raise ValueError("Incomplete artifact listing")
    artifact, = (a for a in result["artifacts"] if a["name"] == name and a["expired"] is False)
    if "workflow_run" in artifact and artifact["workflow_run"]["id"] != run["id"]:
        raise ValueError("Artifact run mismatch")
    if not re.fullmatch("sha256:[0-9a-f]{64}", artifact["digest"]):
        raise ValueError("Missing artifact digest")
    return artifact


def prepare(output: Path):
    base = os.getenv("PREVIOUS_SHA", "")
    if (os.getenv("GITHUB_REPOSITORY") != REPOSITORY or os.getenv("GITHUB_EVENT_NAME") != "push"
            or os.getenv("GITHUB_REF") != "refs/heads/main" or not os.getenv("GH_TOKEN")
            or not eligible(base, os.getenv("GITHUB_SHA", ""))):
        raise ValueError("Ineligible push")
    artifact = find_artifact(base, int(os.getenv("GITHUB_RUN_NUMBER", "")))
    with tempfile.TemporaryDirectory() as temp:
        bundle = Path(temp) / "release.zip"
        download(int(artifact["id"]), bundle)
        with bundle.open("rb") as src:
            if "sha256:" + hashlib.file_digest(src, "sha256").hexdigest() != artifact["digest"]:
                raise ValueError("Artifact digest mismatch")
        archive = Path(temp) / f"medai-tianqi-{base}.tar.gz"
        with zipfile.ZipFile(bundle) as package:
            entry, = (e for e in package.infolist() if e.filename == archive.name)
            if stat.S_IFMT(entry.external_attr >> 16) not in (0, stat.S_IFREG):
                raise ValueError("Unexpected archive type")
            with package.open(entry) as src, archive.open("xb") as dst:
                shutil.copyfileobj(src, dst)
        extract_web(archive, base, output)


if __name__ == "__main__":
    try:
        destination, = sys.argv[1:]
        prepare(Path(destination))
    except Exception:
        # Cache misses and malformed API responses must never expose private data.
        sys.exit(1)
    print("Reused verified web build from the previous main push.")
