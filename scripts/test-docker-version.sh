#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

# No real Docker context is accessed.
docker() {
  [[ "$*" == "version --format {{.Server.Version}}" ]] || return 2
  [[ "$fixture" != offline ]] || return 1
  printf '%s\n' "$fixture"
}
export -f docker
export fixture

for fixture in 29.8.2 v29.8.2 29.8.2+vendor 29.10.0 30.0.0; do
  bash deploy-medai-tianqi.sh --check-docker >/dev/null
done
for fixture in 28.5.2 29.8.1 29.8.2-rc.1 29.9.0-beta.1 unknown "" offline; do
  if bash deploy-medai-tianqi.sh --check-docker >/dev/null 2>&1; then
    echo "unexpected success for '$fixture'" >&2
    exit 1
  fi
done
