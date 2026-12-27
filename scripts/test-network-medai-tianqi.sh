#!/usr/bin/env bash
# Local fixtures only. The host network and systemd are never reconfigured.
set -euo pipefail
if (( EUID != 0 || $# != 1 )); then
  echo 'Usage: sudo bash test-network-medai-tianqi.sh /path/to/networkguard' >&2
  exit 2
fi
guard=$(realpath -- "$1")
test -x "$guard"
unshare --mount --net --pid --fork --mount-proc --propagation private \
  bash -seu -o pipefail -- "$guard" <<'LAB'
test "$(ip -o link show | wc -l)" = 1
test -z "$(ip route)"
mount -t tmpfs -o mode=0755 tmpfs /run
mount -t tmpfs -o mode=0755 tmpfs /var/lib
mkdir -m 0700 /var/lib/medai-network
ip link set lo up
ip link add br-medai17 type bridge
ip addr add 172.30.17.1/24 dev br-medai17
ip link set br-medai17 up
echo 1 > /proc/sys/net/ipv4/ip_forward
for name in a b service; do
  ip netns add "$name"
  ip link add "v-$name" type veth peer name eth0 netns "$name"
  ip link set "v-$name" up
  ip -n "$name" link set lo up
  ip -n "$name" link set eth0 up
  if [[ "$name" == service ]]; then
    ip addr add 192.0.2.1/24 dev v-service
    for n in 10 53 80; do ip -n service addr add "192.0.2.$n/24" dev eth0; done
    ip -n service route add default via 192.0.2.1
  else
    ip link set "v-$name" master br-medai17
    n=2
    if [[ "$name" == b ]]; then n=3; fi
    ip -n "$name" addr add "172.30.17.$n/24" dev eth0
    ip -n "$name" route add default via 172.30.17.1
  fi
done

cat >/run/listen.py <<'PY'
from socket import create_server
import sys
with create_server((sys.argv[1], int(sys.argv[2]))) as listener:
    while True:
        client, _ = listener.accept()
        with client:
            client.sendall(b"fixture")
PY
cat >/run/check.py <<'PY'
from socket import create_connection
import sys
host, port, expected = sys.argv[1:]
try:
    conn = create_connection((host, int(port)), timeout=1)
except TimeoutError:
    if expected != "deny":
        raise
else:
    with conn:
        if expected != "allow" or conn.recv(32) != b"fixture":
            raise SystemExit("unexpected connection result for "+host)
PY
check() { ip netns exec a python3 /run/check.py "$@"; }
python3 /run/listen.py 172.30.17.1 18443 &
ip netns exec b python3 /run/listen.py 172.30.17.3 18443 &
ip netns exec service python3 /run/listen.py 192.0.2.10 8443 &
ip netns exec service python3 /run/listen.py 192.0.2.53 53 &
ip netns exec service python3 /run/listen.py 192.0.2.80 443 &
sleep 0.3
check 172.30.17.1 18443 allow
check 172.30.17.3 18443 allow
check 192.0.2.10 8443 allow
echo 'Control connections verified'

policy() {
  curl -fsS --noproxy '*' --max-time 10 --unix-socket /run/guard.sock -X "$1" \
    --data '{"actor":1,"target":{"ip":"192.0.2.10","port":8443}}' http://localhost/ |
    python3 -c 'import json,sys; assert json.load(sys.stdin)["ready"]'
}
start() {
  systemd-socket-activate -l /run/guard.sock "$1" -dns 192.0.2.53 -mirror 192.0.2.80 &
  pid=$!
  for _ in {1..50}; do [[ -S /run/guard.sock ]] && break; sleep 0.05; done
  policy GET
}
start "$1"
check 172.30.17.1 18443 deny
check 172.30.17.3 18443 deny
check 192.0.2.10 8443 deny
check 192.0.2.53 53 allow
check 192.0.2.80 443 allow
echo 'Default limits and approved services verified'
policy POST
check 192.0.2.10 8443 allow
kill "$pid"
wait "$pid" || true
rm -f /run/guard.sock
start "$1"
check 192.0.2.10 8443 allow
policy DELETE
check 192.0.2.10 8443 deny
check 192.0.2.80 443 allow
echo 'Grant, restart and revocation verified'
LAB
