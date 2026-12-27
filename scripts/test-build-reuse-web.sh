#!/usr/bin/env bash
set -euo pipefail

unset MEDAI_VERIFIED_WEB GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
sandbox=$(mktemp -d)
trap 'rm -rf -- "$sandbox"' EXIT
mkdir -p "$sandbox"/{bin,repo/scripts,verified/assets}
cp "$(dirname "$0")/build-medai-tianqi.sh" "$sandbox/repo/scripts/"
export PATH="$sandbox/bin:$PATH" calls="$sandbox/calls"

cat > "$sandbox/bin/go" <<'GO'
#!/usr/bin/env bash
set -eu
echo go >> "$calls"
while [[ $1 != -o ]]; do shift; done
cp main.go "$2"
GO
cat > "$sandbox/bin/npm" <<'NPM'
#!/usr/bin/env bash
set -eu
echo "npm $1" >> "$calls"
[[ $1 == ci ]] && exit 0
[[ $1 == run && $2 == build ]]
while [[ $1 != --prefix ]]; do shift; done
mkdir -p "$2/dist"
cp "$2/input" "$2/dist/index.html"
NPM
chmod +x "$sandbox/bin/"{go,npm}

cd "$sandbox/repo"
git init -q
git config user.name Test
git config user.email test@example.invalid
mkdir server web
touch LICENSE LICENSE-Pulse
echo first > server/main.go
echo frontend > web/input
git add server web LICENSE LICENSE-Pulse
git commit -qm first
echo second > server/main.go
git commit -qam second
echo dirty > server/main.go
echo dirty > web/input

check_build() {
  local ref=$1 out="$sandbox/$2" revision
  revision=$(git rev-parse "$ref")
  bash scripts/build-medai-tianqi.sh "$ref" "$out"
  mkdir "$out/expected"
  git archive "$revision" | tar -xf - -C "$out/expected"
  (
    cd "$out"
    tar -xzf "medai-tianqi-$revision.tar.gz"
    [[ $(cat REVISION) == "$revision" ]]
    tar -xzf source.tar.gz
    diff -r expected source
    cmp source/server/main.go server
    sha256sum -c SHA256SUMS
    find REVISION server source.tar.gz web -type f | LC_ALL=C sort > files
    cut -c 67- SHA256SUMS | LC_ALL=C sort | diff - files
  )
}

check_build HEAD~1 full
cmp "$sandbox/full/source/web/input" "$sandbox/full/web/index.html"
printf 'go\nnpm ci\nnpm run\n' | diff - "$calls"

export MEDAI_VERIFIED_WEB="$sandbox/verified"
echo verified > "$MEDAI_VERIFIED_WEB/index.html"
echo asset > "$MEDAI_VERIFIED_WEB/assets/app.js"
: > "$calls"
check_build HEAD reused
diff -r "$MEDAI_VERIFIED_WEB" "$sandbox/reused/web"
echo go | diff - "$calls"

mkdir "$sandbox/incomplete"
if MEDAI_VERIFIED_WEB="$sandbox/incomplete" bash scripts/build-medai-tianqi.sh HEAD "$sandbox/invalid"; then
  echo 'Build accepted a frontend without index.html' >&2
  exit 1
fi
echo 'Frontend reuse tests passed'
