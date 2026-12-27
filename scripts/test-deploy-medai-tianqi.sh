#!/usr/bin/env bash
set -euo pipefail
umask 077

if (( EUID != 0 || $# != 2 )); then
  echo "Usage: sudo bash $0 release.tar.gz deploy-medai-tianqi.sh" >&2
  exit 2
fi

release=$(realpath -- "$1")
deploy=$(realpath -- "$2")
test -f "$release"
test -f "$deploy"
test -d /data
test ! -L /data

sandbox=$(mktemp -d)
trap 'rm -rf -- "$sandbox"' EXIT
install -d -m 0755 "$sandbox/data"
mkdir "$sandbox/bin"

unshare --mount --net --pid --fork --mount-proc --propagation private \
  bash -s -- "$sandbox" "$release" "$deploy" <<'TEST'
set -euo pipefail
sandbox=$1
export sandbox
release=$2
deploy=$3
mount --bind "$sandbox/data" /data
mount -t tmpfs -o mode=0755 tmpfs /run
mkdir -m 1777 /run/lock
ip link set lo up

root=/data/medai-tianqi
export ROLLBACK_APP_ROOT=$root
# A release must carry no host settings. Invalid site settings must leave it unchanged.
tar -xOf "$release" web/index.html > "$sandbox/clean.html"
if grep -q 'name="medai-site"' "$sandbox/clean.html"; then exit 1; fi
cp "$sandbox/clean.html" "$sandbox/test.html"
for invalid in '{"pulseUrl":"https://name@pulse.test"}' '{"sshTarget":"host;command"}' '{"secret":"unexpected"}'; do
  printf '%s\n' "$invalid" > "$sandbox/bad.json"
  if bash "$deploy" --configure-web "$sandbox/test.html" "$sandbox/bad.json"; then exit 1; fi
  cmp "$sandbox/clean.html" "$sandbox/test.html"
done
mkdir -p "$root/bin" "$root/web" "$root/data"
install -d -m 0777 /data/datasets
printf '#!/bin/sh\n# previous server\n' > "$root/bin/server"
chmod 0755 "$root/bin/server"
printf 'previous web\n' > "$root/web/index.html"
mkdir "$root/web/assets"
printf 'previous route\n' > "$root/web/assets/route-abcdefgh.js"
printf 'previous style\n' > "$root/web/assets/style-1234_x-y.css"
printf 'expired\n' > "$root/web/assets/route-expired1.js"
printf 'route-expired1.js\n' > "$root/web/.retained-assets"
ln -s ../index.html "$root/web/assets/link-abcdefgh.js"
touch "$root/web/assets/unversioned.js"
printf '%040d\n' 0 > "$root/REVISION"
printf 'test database contents\n' > "$root/data/fixture.txt"
tar -czf "$root/source.tar.gz" -C "$root" web/index.html
cp "$root/bin/server" "$sandbox/previous-server"
tar -xOf "$release" server > "$sandbox/candidate-server"
if cmp -s "$sandbox/previous-server" "$sandbox/candidate-server"; then
  echo 'The candidate and previous binaries must differ' >&2
  exit 1
fi

cat > "$sandbox/bin/systemctl" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  'is-active --quiet medai-tianqi') test -f "$sandbox/status" ;;
  'stop medai-tianqi')
    rm -f -- "$sandbox/status"
    echo stop >> "$sandbox/lifecycle"
    ;;
  'start medai-tianqi')
    if cmp -s "$ROLLBACK_APP_ROOT/bin/server" "$sandbox/previous-server"; then
      echo previous >> "$sandbox/lifecycle"
      echo 200 > "$sandbox/status"
    else
      cmp "$ROLLBACK_APP_ROOT/bin/server" "$sandbox/candidate-server"
      grep -q 'compute-example' "$ROLLBACK_APP_ROOT/web/index.html"
      web=$ROLLBACK_APP_ROOT/web
      grep -qx 'previous route' "$web/assets/route-abcdefgh.js"
      grep -qx 'previous style' "$web/assets/style-1234_x-y.css"
      grep -Fxq 'route-abcdefgh.js' "$web/.retained-assets"
      test ! -e "$web/assets/route-expired1.js"
      test ! -e "$web/assets/link-abcdefgh.js"
      test ! -e "$web/assets/unversioned.js"
      echo candidate >> "$sandbox/lifecycle"
      echo 503 > "$sandbox/status"
    fi
    ;;
  *) exit 2 ;;
esac
SH

cat > "$sandbox/bin/runuser" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1" == -u && ( "$2" == dataset-operator || "$2" == medai-tianqi ) && "$3" == -- ]]
shift 3
exec /usr/sbin/runuser -u nobody -- "$@"
SH
chmod 0700 "$sandbox/bin/systemctl" "$sandbox/bin/runuser"
export PATH="$sandbox/bin:$PATH"
export MEDAI_DATASET_ADMIN=dataset-operator
printf '%s\n' '{"sshTarget":"compute-example"}' > "$root/web-config.json"
export EVAL_DATASETS_ROOT=/data/datasets
export NO_PROXY=127.0.0.1

systemctl start medai-tianqi
python3 - "$sandbox" <<'PY' &
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import sys

state = Path(sys.argv[1]) / "status"

class HealthHandler(BaseHTTPRequestHandler):
    def do_GET(self):
        status = 404
        if self.path == "/health":
            status = int(state.read_text()) if state.exists() else 503
        self.send_response_only(status)
        self.end_headers()

HTTPServer(("127.0.0.1", 18880), HealthHandler).serve_forever()
PY
health=http://127.0.0.1:18880/health
curl -fsS --retry 4 --retry-connrefused --retry-delay 1 -o /dev/null "$health"

(cd "$root" && sha256sum bin/server web/index.html source.tar.gz REVISION data/fixture.txt) > "$sandbox/previous.sha256"
if bash "$deploy" "$release" > "$sandbox/deployment.log" 2>&1; then
  echo 'Expected deployment failure after the candidate returned HTTP 503' >&2
  exit 1
fi
cat "$sandbox/deployment.log"
grep -Fq 'returned error: 503' "$sandbox/deployment.log"
backup=$(sed -n 's/^Deployment failed\. Backup: //p' "$sandbox/deployment.log")
test -s "$backup"
tar -xOf "$backup" data/fixture.txt | cmp "$root/data/fixture.txt" -
diff -u <(printf 'previous\nstop\ncandidate\nstop\nprevious\n') "$sandbox/lifecycle"
(cd "$root" && sha256sum -c "$sandbox/previous.sha256")
test -f "$root/web/assets/route-expired1.js"
grep -Fxq 'route-expired1.js' "$root/web/.retained-assets"
test -z "$(find "$root" -maxdepth 1 -name '.release.*' -print -quit)"
systemctl is-active --quiet medai-tianqi
curl -fsS -o /dev/null "$health"
printf 'HTTP 503 caused rollback, and the previous service passed its health check.\n'
TEST
