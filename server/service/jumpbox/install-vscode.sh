#!/bin/sh
# Executed only inside the instance as its verified workspace user.
set -eu
umask 077
test "$(id -u)" != 0
test "$(uname -m)" = x86_64
test "$(uname -s)" = Linux
getconf GNU_LIBC_VERSION >/dev/null 2>&1
for dep in tar gzip bash python3 mktemp; do command -v "$dep" >/dev/null; done
id=$1
mode=$2
part=$3
root="$HOME/.vscode-server"
cli="$root/code-$id"
if [ "$mode" = exec ]; then
  dest="$root/cli/servers/Stable-$id/server"
else
  dest="$root/bin/$id"
fi
if [ "$part" = probe ]; then
  if [ "$mode" = exec ] && [ ! -x "$cli" ]; then exit 42; fi
  if [ ! -x "$dest/bin/code-server" ]; then exit 42; fi
  exit 0
fi
mkdir -p "$root"
tmp=$(mktemp -d "$root/.medai-install.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
if [ "$part" = cli ]; then
  if [ -x "$cli" ]; then cat >/dev/null; exit 0; fi
  tar -xzf - --no-same-owner -C "$tmp"
  test -x "$tmp/code"
  mv -Tn "$tmp/code" "$cli"
  test -x "$cli"
else
  if [ -x "$dest/bin/code-server" ]; then cat >/dev/null; exit 0; fi
  mkdir -p "$(dirname "$dest")"
  tar -xzf - --no-same-owner -C "$tmp"
  test -x "$tmp/vscode-server-linux-x64/bin/code-server"
  test -x "$tmp/vscode-server-linux-x64/node"
  mv -Tn "$tmp/vscode-server-linux-x64" "$dest"
  test -x "$dest/bin/code-server"
fi
