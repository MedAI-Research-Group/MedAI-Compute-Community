#!/usr/bin/env bash
set -euo pipefail

if (( $# > 2 )); then
  echo "Usage: $0 [git-ref] [output-directory]" >&2
  exit 2
fi

repo=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
revision=$(git -C "$repo" rev-parse --verify --end-of-options "${1:-HEAD}^{commit}")
output=${2:-"$repo/dist/medai-tianqi"}
work=$(mktemp -d)
artifact=
trap 'if [[ -n "$artifact" ]]; then rm -f -- "$artifact"; fi; rm -rf -- "$work"' EXIT

mkdir -p "$work/source" "$work/release" "$output"
git -C "$repo" archive "$revision" -- server web LICENSE LICENSE-Pulse |
  tar -xf - -C "$work/source"
tar -czf "$work/release/source.tar.gz" -C "$work" source

(
  cd "$work/source/server"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$work/release/server" .
)
if [[ -n "${MEDAI_VERIFIED_WEB:-}" ]]; then
  # The release job only sets this for a verified, unconfigured web build.
  # Keep the current commit's sources and binary even on a frontend cache hit.
  test -s "$MEDAI_VERIFIED_WEB/index.html"
  test ! -e "$MEDAI_VERIFIED_WEB/.retained-assets"
  if grep -Fq 'name="medai-site"' "$MEDAI_VERIFIED_WEB/index.html" ||
     [[ -n "$(find "$MEDAI_VERIFIED_WEB" ! -type d ! -type f -print -quit)" ]]; then
    echo 'Expected a clean web build with regular files only.' >&2
    exit 1
  fi
  cp -R -- "$MEDAI_VERIFIED_WEB" "$work/release/web"
else
  npm ci --prefix "$work/source/web" --include=dev --no-audit --no-fund
  npm run build --prefix "$work/source/web"
  mv "$work/source/web/dist" "$work/release/web"
fi
printf '%s\n' "$revision" >"$work/release/REVISION"
(
  cd "$work/release"
  find REVISION server source.tar.gz web -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum >SHA256SUMS
)

artifact=$(mktemp "$output/.medai-tianqi-$revision.XXXXXXXX")
tar -czf "$artifact" -C "$work/release" REVISION SHA256SUMS server source.tar.gz web
mv -f -- "$artifact" "$output/medai-tianqi-$revision.tar.gz"
printf '%s\n' "$output/medai-tianqi-$revision.tar.gz"
