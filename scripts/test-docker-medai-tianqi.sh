#!/usr/bin/env bash
# Run only trusted test binaries on a disposable Linux runner. Read a local
# image once. The tests use a separate Docker daemon with no external route.
set -euo pipefail
if (( EUID != 0 || $# != 4 )) || [[ "$4" != supported && "$4" != unsupported && "$4" != supported-clients && "$4" != supported-recovery ]]; then
  echo 'Usage: sudo bash test-docker-medai-tianqi.sh /path/to/integration.test /path/to/networkguard python-image supported|unsupported|supported-clients|supported-recovery' >&2
  exit 2
fi
sandbox=$(mktemp -d /tmp/medai-docker.XXXXXXXX)
trap 'rm -rf -- "$sandbox"' EXIT
install -m 0700 "$1" "$sandbox/integration.test"
install -m 0700 "$2" "$sandbox/guard"
docker image save -o "$sandbox/python.tar" -- "$3"
unshare --mount --net --pid --fork --mount-proc --propagation private \
  bash -seu -o pipefail -- "$sandbox" "$3" "${4%-*}" "$4" <<'LAB'
cd "$1"
test "$(ip -o link show | wc -l)" = 1
test -z "$(ip route)"
ip link set lo up
for path in /run /var/lib /etc/docker /home /root /data; do
  if [[ -d "$path" ]]; then mount -t tmpfs -o mode=0755 tmpfs "$path"; fi
done
# The private /run hides the caller's XDG runtime directory. Give runc a
# private directory for exec process files before dockerd inherits the env.
export XDG_RUNTIME_DIR=/run/medai-runtime
mkdir -m 700 "$XDG_RUNTIME_DIR" /var/lib/medai-network "$1/tmp" "$1/data"
export TMPDIR="$1/tmp" DOCKER_CONFIG="$1/.docker" DOCKER_HOST=unix:///var/run/docker.sock
mkdir "$DOCKER_CONFIG"
if [[ "$3" == supported ]]; then
  truncate -s 5G "$1/test.xfs"
  mkfs.xfs -q "$1/test.xfs"
  mount -t xfs -o loop,prjquota "$1/test.xfs" "$1/data"
else
  truncate -s 5G "$1/test.ext4"
  mkfs.ext4 -q "$1/test.ext4"
  mount -t ext4 -o loop "$1/test.ext4" "$1/data"
fi
echo '{"features":{"containerd-snapshotter":false}}' >daemon.json
dockerd --config-file "$1/daemon.json" --storage-driver=overlay2 --data-root "$1/data" \
  --exec-root /run/docker --exec-opt native.cgroupdriver=cgroupfs --pidfile /run/docker.pid \
  -H "$DOCKER_HOST" >daemon.log 2>&1 &
daemon=$!
trap 'kill -TERM "$daemon" 2>/dev/null || true; wait "$daemon" || true' EXIT
for _ in {1..100}; do docker info >/dev/null 2>&1 && break; sleep .1; done
test "$(docker info --format '{{.DockerRootDir}}')" = "$1/data" || { tail -25 daemon.log; exit 1; }
docker load -i python.tar
# Check exec before any user sessions exist. The canary contains no
# credentials and is removed even if starting its second process fails.
canary=$(docker run --pull=never --network none --init --cap-drop ALL -d "$2" sleep 60)
if ! docker exec "$canary" /bin/true >exec-check.log 2>&1; then
  head -c 800 exec-check.log | tr '\n' ' ' | sed 's/^/client canary: /'
  echo
fi
docker rm -f "$canary" >/dev/null
mkdir -p rootfs/bin rootfs/tmp
chmod 1777 rootfs/tmp
cp "$(command -v busybox)" rootfs/bin
for app in sh dd wc rm sleep; do ln -s busybox "rootfs/bin/$app"; done
MEDAI_SYSTEM_DISK_PROBE_IMAGE=$(tar -C rootfs -c . | docker import - medai/local-probe:test)
export MEDAI_SYSTEM_DISK_PROBE_IMAGE MEDAI_TEST_SSH_DOCKER_IMAGE="$2" MEDAI_TEST_SYSTEM_DISK="$3"
docker network create --opt com.docker.network.bridge.enable_icc=false medai-tianqi
docker network create --label medai.fixture=offline --subnet 172.30.17.0/24 \
  --opt com.docker.network.bridge.name=br-medai17 --opt com.docker.network.bridge.enable_icc=false medai-isolated

# A simulated campus on an isolated veth, with one DNS record and two TCP services.
ip netns add service
ip link add v-service type veth peer name eth0 netns service
ip addr add 192.0.2.1/24 dev v-service
ip link set v-service up
ip -n service link set eth0 up
for n in 10 53 80; do ip -n service addr add "192.0.2.$n/24" dev eth0; done
ip -n service route add default via 192.0.2.1
cat > listen.py <<'PY'
from socket import create_server
import sys
with create_server((sys.argv[1], int(sys.argv[2]))) as listener:
    while True:
        client, _ = listener.accept()
        with client:
            client.sendall(b"fixture")
PY
python3 listen.py 172.30.17.1 18443 &
ip netns exec service python3 listen.py 192.0.2.10 8443 &
ip netns exec service python3 listen.py 192.0.2.80 443 &
ip netns exec service python3 - <<'PY' &
import socket
with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as dns:
    dns.bind(("192.0.2.53", 53))
    question = b"\x06mirror\x04test\x00"
    while True:
        request, addr = dns.recvfrom(512)
        if not request[12:].lower().startswith(question):
            continue
        q = request[12:12+len(question)+4]
        answer = bytes.fromhex("c00c 0001 0001 00000000 0004 c0000250") if q[-4:-2] == b"\x00\x01" else b""
        dns.sendto(request[:2] + bytes.fromhex("8180 0001") + bytes([0, bool(answer)]) + bytes(4) + q + answer, addr)
PY
mkdir -m 700 "$1/data/medai-quota-test"
export MEDAI_TEST_PROJECT_ROOT="$1/data/medai-quota-test"
export MEDAI_NETWORK_SOCKET=/run/guard.sock MEDAI_TEST_ISOLATED_NETWORK=1
systemd-socket-activate -l "$MEDAI_NETWORK_SOCKET" "$1/guard" -dns 192.0.2.53 -mirror 192.0.2.80 &
for _ in {1..50}; do [[ -S "$MEDAI_NETWORK_SOCKET" ]] && break; sleep .05; done
curl -fsS --noproxy '*' --max-time 10 --unix-socket "$MEDAI_NETWORK_SOCKET" http://localhost/ >/dev/null
test "$(timeout 2 bash -c 'cat </dev/tcp/172.30.17.1/18443')" = fixture
test "$(timeout 2 bash -c 'cat </dev/tcp/192.0.2.10/8443')" = fixture
if [[ "$4" != supported-recovery ]]; then
  verbose=-test.v
  if [[ "$4" == supported-clients ]]; then verbose=-test.v=test2json; fi
  # Separate processes keep routers, sessions and DBs independent.
  dispatch_status=0
  if [[ "$3" == supported ]]; then
    # The idle sampler recognizes sleep infinity as a keepalive. Preserve
    # the original fixture for the other suites and use a local image only.
    idle_base=$(docker create --pull=never --network none "$2" sleep infinity)
    docker commit "$idle_base" medai/idle-demand:ci >/dev/null
    docker rm "$idle_base" >/dev/null
    MEDAI_TEST_SSH_DOCKER_IMAGE=medai/idle-demand:ci ./integration.test -test.run '^TestIdleDemandDocker$' -test.timeout=180s "$verbose" || dispatch_status=$?
    test -z "$(docker ps -aq)"
    ./integration.test -test.run '^TestGPUDispatch$' -test.timeout=90s "$verbose" || dispatch_status=$?
    ./integration.test -test.run '^TestDatasetProjectQuota$' -test.timeout=120s "$verbose" || dispatch_status=$?
    ./integration.test -test.run '^TestModelProjectQuota$' -test.timeout=120s "$verbose" || dispatch_status=$?
    ./integration.test -test.run '^TestPrivateTransferJointMounts$' -test.timeout=180s "$verbose" || dispatch_status=$?
  fi
  MEDAI_TEST_IDLE_IMAGE="$2" ./integration.test -test.run '^TestWorkspaceFiles$/(dataset_container_provisioning|isolated_Docker_system_disk|idle_Docker)$' -test.timeout=360s "$verbose"
  test -z "$(docker ps -aq)"
  if (( dispatch_status != 0 )); then exit "$dispatch_status"; fi
fi
if [[ "$4" == supported || "$4" == supported-recovery ]]; then
  mkdir -m 700 recovery recovery/backup recovery/live
  cd recovery
  for phase in save restore restore rollback; do
    if [[ "$phase" != save ]]; then sha256sum -c checksums; fi
    # Independent copies only. Discard the entire source filesystem and
    # kernel project accounting between boots, including after rollback.
    volume=$(mktemp "$1/recovery.XXXXXXXX")
    truncate -s 2G "$volume"
    mkfs.xfs -q "$volume"
    mount -t xfs -o loop,prjquota "$volume" live
    MEDAI_RECOVERY_PHASE="$phase" MEDAI_PROJECT_QUOTA=1 \
      ../integration.test -test.run '^TestIndependentRecovery$' -test.v -test.timeout=180s
    test -z "$(docker ps -aq)"
    umount live
    rm -- "$volume"
    if [[ "$phase" == save ]]; then
      sha256sum backup/* >checksums
    else
      sha256sum -c checksums
    fi
  done
fi
LAB
