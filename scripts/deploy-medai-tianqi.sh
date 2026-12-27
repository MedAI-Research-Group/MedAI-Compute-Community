#!/usr/bin/env bash
set -euo pipefail
umask 077

# Apply public site settings only to an extracted, checksum-verified copy.
configure_web() {
  python3 - "$1" "$2" <<'PY'
import html
import json
from pathlib import Path
import re
import sys
from urllib.parse import urlsplit

index, source = map(Path, sys.argv[1:])
settings = json.loads(source.read_text(encoding="utf-8"))
if not isinstance(settings, dict) or settings.keys() - {"computeOrigin", "pulseUrl", "sshTarget"}:
    raise SystemExit("Unexpected web settings. Never include credentials.")
for name, value in settings.items():
    if not isinstance(value, str) or not value:
        raise SystemExit("Expected nonempty strings in web settings")
    if name == "sshTarget":
        if not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.-]*(?:@[A-Za-z0-9][A-Za-z0-9.-]*)?", value):
            raise SystemExit("Invalid SSH target")
    else:
        if not re.fullmatch(r"https?://(?:[a-zA-Z0-9.-]+|\[[0-9a-fA-F:]+\])(?::[0-9]+)?", value):
            raise SystemExit("Use an HTTP(S) site origin without a path or credentials")
        origin = urlsplit(value)
        if not origin.hostname or origin.port == 0:
            raise SystemExit("Invalid site origin")
if "computeOrigin" in settings and "pulseUrl" not in settings:
    raise SystemExit("A configured login origin requires pulseUrl")
page = index.read_text(encoding="utf-8")
if page.count("</head>") != 1 or 'name="medai-site"' in page:
    raise SystemExit("Expected an unconfigured release index")
content = html.escape(json.dumps(settings, separators=(",", ":")), quote=True)
tag = f'<meta name="medai-site" content="{content}">'
index.write_text(page.replace("</head>", tag + "</head>"), encoding="utf-8")
PY
}

# Run separately with the Docker context or socket for each compute node.
# Compare the daemon's release version, not the CLI or negotiated API version.
if [[ $# == 1 && $1 == --check-docker ]]; then
  version=$(docker version --format '{{.Server.Version}}')
  python3 - "$version" <<'PY'
import re
import sys

version = sys.argv[1].strip()
match = re.fullmatch(r"v?(\d+)\.(\d+)\.(\d+)(?:\+[a-zA-Z0-9.-]+)?", version)
if not match or tuple(map(int, match.groups())) < (29, 8, 2):
    sys.exit("Docker Engine 29.8.2+ required. Check the server version and vendor security patches.")
print(f"Docker Engine {version} meets the minimum release for the six documented advisories.")
PY
  exit
fi

if [[ $# == 3 && $1 == --configure-web ]]; then
  configure_web "$2" "$3"
  exit
fi

if (( $# != 1 )); then
  echo "Usage: $0 release.tar.gz | --check-docker" >&2
  exit 2
fi
if (( EUID != 0 )); then
  echo "Run this script as root on the compute host." >&2
  exit 1
fi

root=/data/medai-tianqi
backups=/data/medai-tianqi-backups
service=medai-tianqi
dataset_root=${EVAL_DATASETS_ROOT:-/data/datasets}
dataset_admin=${MEDAI_DATASET_ADMIN:?Set MEDAI_DATASET_ADMIN to the dataset operator account}
if [[ ! "$dataset_admin" =~ ^[a-z_][a-z0-9_-]*$ || "$dataset_admin" == "$service" || "$dataset_admin" == root ]]; then
  echo "Expected a separate, non-root dataset operator." >&2
  exit 1
fi
exec 9>/run/lock/medai-tianqi-deploy.lock
flock -n 9
systemctl is-active --quiet "$service"
test -x "$root/bin/server"
test -d "$root/web"
test -s "$root/source.tar.gz"

stage=$(mktemp -d "$root/.release.XXXXXXXX")
archive=
paused=0
backup_ready=0

finish() {
  local status=$?
  trap - EXIT
  if (( status != 0 && paused )); then
    set +e
    systemctl stop "$service"
    if (( backup_ready )); then
      tar -xzf "$archive" -C "$root" bin/server source.tar.gz
      if [[ -d "$stage/previous-web" ]]; then
        if [[ -d "$root/web" ]]; then mv "$root/web" "$stage/failed-web"; fi
        mv "$stage/previous-web" "$root/web"
      fi
      printf 'Deployment failed. Backup: %s\n' "$archive" >&2
    fi
    systemctl start "$service"
  fi
  if (( status != 0 )) && [[ -d "$stage/previous-web" ]]; then
    printf 'Previous web files are available at %s\n' "$stage/previous-web" >&2
  else
    rm -rf -- "$stage"
  fi
  exit "$status"
}
trap finish EXIT

mkdir "$stage/release"
python3 - "$1" "$stage/release" <<'PY'
import sys
import tarfile
from pathlib import PurePosixPath

with tarfile.open(sys.argv[1], "r:gz") as release:
    members = release.getmembers()
    files = {"REVISION", "SHA256SUMS", "server", "source.tar.gz"}
    seen = set()
    for member in members:
        path = PurePosixPath(member.name)
        is_payload = path.parts and path.parts[0] == "web"
        if (path.is_absolute() or ".." in path.parts or path in seen
                or not (member.isfile() or member.isdir())
                or (not is_payload and (str(path) not in files or not member.isfile()))):
            raise SystemExit("Unexpected entry in compute release archive")
        seen.add(path)
    release.extractall(sys.argv[2], members=members, filter="data")
PY
release=$stage/release
test -s "$release/web/index.html"
test -s "$release/server"
test -s "$release/source.tar.gz"
grep -Exq '[0-9a-f]{40}' "$release/REVISION"
revision=$(<"$release/REVISION")
if ! (
  cd "$release"
  find REVISION server source.tar.gz web -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | cmp -s SHA256SUMS -
); then
  echo "Compute release checksum verification failed." >&2
  exit 1
fi

if [[ -f "$root/web-config.json" ]]; then
  configure_web "$release/web/index.html" "$root/web-config.json"
fi

# Keep lazy imports working in tabs opened before the rollout. Record only
# inherited filenames so the next rollout drops them, even after a rollback.
python3 - "$root/web" "$release/web" <<'PY'
from pathlib import Path
import re
import shutil
import sys

old, new = map(Path, sys.argv[1:])
manifest = ".retained-assets"
prior = old / manifest
inherited = set(prior.read_text().splitlines()) if prior.is_file() and not prior.is_symlink() else set()
retained = []
assets = old / "assets"
if assets.is_dir() and not assets.is_symlink():
    for src in assets.iterdir():
        if src.name in inherited or src.is_symlink() or not src.is_file():
            continue
        if not re.fullmatch(r"[\w.-]+-[\w-]{8}\.(?:js|css|png|svg|webp|woff2?)", src.name):
            continue
        dest = new / "assets" / src.name
        if not dest.exists():
            dest.parent.mkdir(exist_ok=True)
            shutil.copyfile(src, dest)
            retained.append(src.name)
(new / manifest).write_text("\n".join(sorted(retained)))
PY

if [[ "$dataset_root" != /* || "$dataset_root" == / ||
      "$dataset_root" != "$(realpath -m -- "$dataset_root")" ]]; then
  echo "EVAL_DATASETS_ROOT must point to an absolute, non-symlink directory." >&2
  exit 1
fi
if [[ ! -e "$dataset_root" ]]; then
  command -v setfacl >/dev/null || { echo "Install the acl tools to initialize $dataset_root." >&2; exit 1; }
  id "$dataset_admin" >/dev/null
  install -d -m 2770 -o "$service" -g "$service" -- "$dataset_root"
  if ! setfacl -m "u:${dataset_admin}:rwx,d:u::rwx,d:u:${dataset_admin}:rwx,d:g::rwx,d:m::rwx,d:o::---" -- "$dataset_root"; then
    rmdir -- "$dataset_root"
    exit 1
  fi
fi
for account in "$service" "$dataset_admin"; do
  if ! runuser -u "$account" -- test -d "$dataset_root" ||
     ! runuser -u "$account" -- test -r "$dataset_root" ||
     ! runuser -u "$account" -- test -w "$dataset_root" ||
     ! runuser -u "$account" -- test -x "$dataset_root"; then
    echo "$account needs read, write and traverse access to $dataset_root." >&2
    exit 1
  fi
done

chmod -R a+rX "$release/web"
chmod --reference="$root/bin/server" "$release/server"
chmod --reference="$root/source.tar.gz" "$release/source.tar.gz"
chown --reference="$root/bin/server" "$release/server"
chown --reference="$root/source.tar.gz" "$release/source.tar.gz"
chmod 0644 "$release/REVISION"
install -d -m 0700 "$backups"
backup=$(mktemp -d "$backups/release-$(date -u +%Y%m%dT%H%M%SZ).XXXXXXXX")
archive=$backup/pre-deploy.tar.gz
backup_paths=(bin/server web data source.tar.gz)
if [[ -f "$root/REVISION" ]]; then backup_paths+=(REVISION); fi

paused=1
systemctl stop "$service"
tar -czf "$archive" -C "$root" "${backup_paths[@]}"
tar -tzf "$archive" >/dev/null
backup_ready=1

mv "$root/web" "$stage/previous-web"
mv "$release/web" "$root/web"
mv -f "$release/server" "$root/bin/server"
mv -f "$release/source.tar.gz" "$root/source.tar.gz"
systemctl start "$service"
curl --fail --silent --show-error --retry 8 --retry-connrefused --retry-delay 1 --max-time 3 \
  --output /dev/null http://127.0.0.1:18880/health
systemctl is-active --quiet "$service"
mv -f "$release/REVISION" "$root/REVISION"
paused=0
printf 'Deployed %s\nBackup: %s\n' "$revision" "$archive"
