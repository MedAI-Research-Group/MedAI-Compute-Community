"""Dedicated offline Docker lab only. Never creates networks or changes policy.

Prepare a disposable VM with no external route. Tag both the dedicated
medai-isolated bridge and the simulated campus bridge medai17-lab with
medai.fixture=17. Attach only the two platform instances to medai-isolated.
On medai17-lab use a control container medai17-control and fixed synthetic
services 192.0.2.53 (DNS mirror.test), .80 (dependency server), .10 (research).
Each instance, the host gateway, and both HTTP services must answer the
fixture challenge below. Use Python 3 throughout. No real management service
or campus address is contacted. Run with instance names A B and each phase:
  denied    before grant
  granted   after an admin adds 192.0.2.10 TCP 8443
  restarted after restarting guard, API and both instances
  revoked   after the admin deletes the exception
"""
import argparse
import json
import os
import subprocess
import sys

DOCKER = ["docker", "--host", "unix:///var/run/docker.sock"]
CHECK = """
import socket, sys
host, port, expected = sys.argv[1:]
try:
    conn = socket.create_connection((host, int(port)), timeout=2)
except TimeoutError:
    if expected != "deny":
        raise
else:
    with conn:
        if expected != "allow":
            raise SystemExit("unexpected access to " + host)
        conn.sendall(b"medai17?\\n")
        if conn.makefile("rb").readline(32) != b"medai17-ok\\n":
            raise SystemExit("unexpected fixture response")
"""


def network(name):
    data = json.loads(subprocess.check_output(DOCKER + ["network", "inspect", name]))[0]
    if data["Labels"].get("medai.fixture") != "17" or data["Driver"] != "bridge":
        raise SystemExit("unmarked test network")
    return {entry["Name"]: entry["IPv4Address"].split("/")[0]
            for entry in data["Containers"].values()}


def check(container, address, port, mode="allow"):
    command = DOCKER + ["exec", container, "python3"] if container else [sys.executable]
    subprocess.run(command + ["-c", CHECK, address, str(port), mode], check=True, timeout=6)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("a")
    parser.add_argument("b")
    parser.add_argument("phase", choices=["denied", "granted", "restarted", "revoked"])
    args = parser.parse_args()
    if os.environ.get("MEDAI_DISPOSABLE_LAB") != "17" or sys.platform != "linux":
        raise SystemExit("requires dedicated disposable Linux lab")
    peers = network("medai-isolated")
    services = network("medai17-lab")
    if len(peers) != 2 or set(peers) != {args.a, args.b}:
        raise SystemExit("two dedicated instances required")
    if "medai17-control" not in services or not {"192.0.2.10", "192.0.2.53", "192.0.2.80"} <= set(services.values()):
        raise SystemExit("missing controlled services")
    verdict = "allow" if args.phase in ("granted", "restarted") else "deny"
    check("medai17-control", "192.0.2.10", 8443)
    check(None, "172.30.17.1", 18443)
    for src, dst in [(args.a, args.b), (args.b, args.a)]:
        check(dst, peers[dst], 18443)
        check(src, peers[dst], 18443, "deny")
        check(src, "172.30.17.1", 18443, "deny")
        check(src, "mirror.test", 443)
        check(src, "192.0.2.10", 8443, verdict)
    print("PASS", args.phase)


if __name__ == "__main__":
    main()
