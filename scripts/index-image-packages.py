"""Build a read-only inventory sidecar for one administrator-approved image.

Stream docker image save from a local engine. No container runs and no
archive member is extracted. The sidecar grants no permission to use an image.
"""
import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile


def inspect_layer(stream):
    added, removed = set(), set()
    with tarfile.open(fileobj=stream, mode="r|*") as layer:
        for entry in layer:
            name = entry.name.removeprefix("./")
            parent, _, leaf = name.rpartition("/")
            if leaf.startswith(".wh."):
                removed.add(parent if leaf == ".wh..wh..opq" else (parent + "/" + leaf[4:]).lstrip("/"))
            elif (entry.isfile() or entry.islnk()) and name.endswith(".dist-info/METADATA"):
                added.add(name)
    return added, removed


def inventory(stream, digest):
    layers = {}
    manifest = None
    with tarfile.open(fileobj=stream, mode="r|") as archive:
        for entry in archive:
            name = entry.name.removeprefix("./")
            if not entry.isfile():
                continue
            data = archive.extractfile(entry)
            if name == "manifest.json":
                manifest = json.load(data)
            elif name.endswith("/layer.tar") or name.startswith("blobs/sha256/"):
                try:
                    layers[name] = inspect_layer(data)
                except tarfile.ReadError:
                    # OCI also stores config and manifest JSON as blobs.
                    continue
    if not manifest or len(manifest) != 1 or Path(manifest[0]["Config"]).stem != digest[7:]:
        raise ValueError("image ID mismatch")
    files = set()
    for layer in manifest[0]["Layers"]:
        added, removed = layers[layer]
        files = {f for f in files if not any(not p or f == p or f.startswith(p + "/") for p in removed)}
        files.update(added)
    entries = sorted({Path(f).parent.name for f in files
                      if re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.]{0,199}-[a-zA-Z0-9][a-zA-Z0-9_.!+\-]{0,199}\.dist-info", Path(f).parent.name)})
    return {"digest": digest, "entries": entries}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--socket", required=True, type=Path)
    parser.add_argument("--reports", required=True, type=Path)
    parser.add_argument("--image", required=True)
    args = parser.parse_args()
    if not args.socket.is_absolute() or not args.reports.is_absolute() or not re.fullmatch("sha256:[0-9a-f]{64}", args.image):
        parser.error("expected absolute paths and an immutable image ID")
    with subprocess.Popen(["docker", "--host", "unix://" + str(args.socket), "image", "save", args.image],
                          stdout=subprocess.PIPE) as proc:
        result = inventory(proc.stdout, args.image)
        while proc.stdout.read(65536):
            pass
        proc.stdout.close()
        if proc.wait():
            raise SystemExit("docker image save failed")
    dest = args.reports / (args.image[7:] + ".packages.json")
    with tempfile.NamedTemporaryFile(dir=args.reports, mode="w", delete=False) as tmp:
        json.dump(result, tmp)
    os.chmod(tmp.name, 0o644)
    os.replace(tmp.name, dest)
    print(args.image, len(result["entries"]), "packages")


if __name__ == "__main__":
    main()
