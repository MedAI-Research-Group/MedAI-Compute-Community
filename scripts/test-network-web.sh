#!/usr/bin/env bash
# All namespaces, including the simulated public Internet, are disconnected.
set -euo pipefail
guard=$(realpath -- "$1")
helper=$(realpath -- "$(dirname "$0")/../deploy/medai-tianqi/medai-web-egress")
test -x "$guard"
unshare --mount --net --pid --fork --mount-proc --propagation private \
  bash -seu -o pipefail -- "$guard" "$helper" <<'LAB'
test "$(ip -o link show | wc -l)" = 1
test -z "$(ip route)"
mount -t tmpfs -o mode=0755 tmpfs /run
mount -t tmpfs -o mode=0755 tmpfs /var/lib
mkdir -m 0700 /var/lib/medai-network
ip link set lo up
echo 1 >/proc/sys/net/ipv4/ip_forward
for ns in engine a b wan; do
  ip netns add "$ns"
  ip -n "$ns" link set lo up
done
ip link add uplink type veth peer name eth0 netns wan
ip addr add 198.51.100.1/24 dev uplink
ip addr add 93.184.216.35/32 dev lo
ip link set uplink up
ip -n wan addr add 198.51.100.2/24 dev eth0
ip -n wan link set eth0 up
ip route add default via 198.51.100.2
for address in 93.184.216.34 10.4.3.2 202.201.244.37 169.254.169.254 114.114.114.114; do
  ip -n wan addr add "$address/32" dev lo
done
iptables -N DOCKER-USER
iptables -A FORWARD -j DOCKER-USER
iptables -P FORWARD DROP
in_engine() { ip netns exec engine "$@"; }
in_engine sysctl -q -w net.ipv4.ip_forward=1
ip -n engine link add br-medai17 type bridge
ip -n engine addr add 172.30.17.1/24 dev br-medai17
ip -n engine link set br-medai17 up
for name in a b; do
  ip link add "v-$name" type veth peer name eth0 netns "$name"
  ip link set "v-$name" netns engine
  ip -n engine link set "v-$name" master br-medai17
  ip -n engine link set "v-$name" up
  ip -n "$name" link set eth0 up
  n=2
  if [[ "$name" = b ]]; then n=3; fi
  ip -n "$name" addr add "172.30.17.$n/24" dev eth0
  ip -n "$name" route add default via 172.30.17.1
done
in_engine iptables -t nat -A POSTROUTING -s 172.30.17.0/24 ! -o br-medai17 -j MASQUERADE
in_engine systemd-socket-activate -l /run/guard.sock "$1" -dns 192.0.2.53 -mirror 192.0.2.80 -public-web &
for _ in {1..50}; do [[ -S /run/guard.sock ]] && break; sleep 0.05; done
check_guard() {
  curl -fsS --noproxy '*' -m 10 --unix-socket /run/guard.sock http://localhost/ |
    python3 -c 'import json,sys; s=json.load(sys.stdin); assert s["ready"] and s["publicWeb"]'
}
check_guard
pid=$(ip netns pids engine | head -1)
test -n "$pid"
cat >/run/echo.py <<'PY'
import socket, sys, threading
def serve(port):
    with socket.create_server(("0.0.0.0", port)) as s:
        while True:
            c, _ = s.accept()
            with c:
                c.sendall(b"web")
for port in map(int,sys.argv[1:]):
    threading.Thread(target=serve,args=(port,),daemon=True).start()
if 53 not in map(int,sys.argv[1:]):
    threading.Event().wait()
with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as s:
    # A wildcard UDP listener replies from the simulated router's primary
    # address, which does not match the resolver's conntrack tuple.
    s.bind(("114.114.114.114",53))
    while True:
        _, client = s.recvfrom(128)
        s.sendto(b"web",client)
PY
ip netns exec wan python3 /run/echo.py 80 443 8443 53 &
ip netns exec b python3 /run/echo.py 443 &
in_engine python3 /run/echo.py 443 &
python3 /run/echo.py 443 &
sleep 0.3
bash "$2" start "$pid"
check_guard
ip netns exec a python3 - <<'PY'
import socket
def check(address,port,allow,udp=False):
    print("Checking", address, port, "UDP" if udp else "TCP", "allow" if allow else "deny", flush=True)
    with socket.socket(socket.AF_INET,socket.SOCK_DGRAM if udp else socket.SOCK_STREAM) as s:
        s.settimeout(1)
        try:
            s.connect((address,port))
            if udp: s.send(b"dns")
            result=s.recv(3)
        except TimeoutError:
            if allow: raise
        else:
            assert allow and result==b"web", (address,port,result)
for port in [80,443]:
    check("93.184.216.34",port,True)
for udp in [False,True]:
    check("192.0.2.53",53,True,udp)
check("93.184.216.34",8443,False)
check("114.114.114.114",53,False,True)
for host in ["10.4.3.2","202.201.244.37","169.254.169.254","93.184.216.35","198.51.100.1","172.30.17.1","172.30.17.3"]:
    check(host,443,False)
print("HTTP, HTTPS, TCP/UDP DNS and host, peer, private, metadata and campus isolation verified")
PY
bash "$2" stop
test -z "$(ip -n engine route show default)"
test -z "$(iptables -S DOCKER-USER | grep m17 || true)"
bash "$2" start "$pid"
check_guard
bash "$2" stop
echo 'Web egress stop and restart verified'
LAB
