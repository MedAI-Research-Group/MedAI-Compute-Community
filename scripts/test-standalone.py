"""Exercise the packaged server with a disposable SQLite database and no Pulse."""
import json
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time
from urllib.request import Request, urlopen
from contextlib import contextmanager


@contextmanager
def running():
    process = subprocess.Popen([binary, "-c", "config.yaml"], cwd=work, env=env)
    try:
        for _ in range(120):
            if process.poll() is not None:
                raise RuntimeError("compute exited before readiness")
            try:
                with urlopen(url + "/health", timeout=1) as resp:
                    if resp.status == 200:
                        break
            except OSError:
                time.sleep(.25)
        else:
            raise TimeoutError("health check failed")
        yield
    finally:
        process.terminate()
        process.wait(timeout=20)


def request(path, data=None, token=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["x-token"] = token
    req = Request(url + path, data=json.dumps(data).encode() if data else None, headers=headers)
    with urlopen(req, timeout=10) as response:
        result = json.load(response)
    if result["code"] != 0:
        raise RuntimeError((path, result.get("msg")))
    return result["data"]


binary = str(Path(sys.argv[1]).resolve())
env = {key: value for key, value in os.environ.items() if not key.startswith("MEDAI_")}
env["GIN_MODE"] = "release"
with tempfile.TemporaryDirectory() as tmp:
    work = Path(tmp)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    url = f"http://127.0.0.1:{port}"
    config = Path("deploy/medai-tianqi/config.example.yaml").read_text()
    config = config.replace('signing-key: ""', 'signing-key: "' + secrets.token_hex(32) + '"')
    (work / "config.yaml").write_text(config.replace("addr: 18880", f"addr: {port}"))
    passwords = {name: secrets.token_hex(12) for name in ("admin", "member1")}
    # Pass the one-use bootstrap data over a pipe. Never persist credentials.
    subprocess.run([binary, "-c", "config.yaml"], env=dict(env, MEDAI_BOOTSTRAP_FILE="/dev/stdin"),
                   input=json.dumps(passwords).encode(), cwd=work, check=True, timeout=45)
    for _ in range(2):
        with running():
            for name, password in passwords.items():
                data = request("/base/login", {"username": name, "password": password})
                assert data["user"]["authorityId"] == (888 if name == "admin" else 9001)
                request("/instance/getInstanceList", token=data["token"])
    print("Verified standalone bootstrap, local login, authorized API and restart")

    if os.getenv("PLAYWRIGHT_WEB_ROOT"):
        # Only the optional identity provider is simulated here. Real Pulse is
        # covered by the separate cross-repository HTTP integration test.
        identity = dict(sub="medai-pulse:user:401", user_id=401, username="offline-test",
                        name="Offline Test", compute_role="member", session_version=1, active=True)
        env["MEDAI_PULSE_SSO_SECRET"] = secrets.token_hex(32)
        password = secrets.token_hex(15)

        class Issuer(BaseHTTPRequestHandler):
            def do_POST(self):
                payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                if self.headers.get("X-MedAI-SSO-Secret") != env["MEDAI_PULSE_SSO_SECRET"]:
                    return self.send_error(403)
                if self.path == "/verify":
                    if self.server.code is None or payload.get("code") != self.server.code:
                        return self.send_error(401)
                    self.server.code = None
                elif self.path != "/status" or payload.get("sub") != identity["sub"]:
                    return self.send_error(401)
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps(identity).encode())

        def browser_login(code, owner, role="member"):
            message = dict(origin=url, code=code, password=password, owner=owner, role=role)
            with running():
                result = subprocess.check_output(["node", "web/tests/packaged-login.mjs"],
                                                 input=json.dumps(message).encode(), timeout=60)
                return json.loads(result)

        def sso_login(owner=None, role="member"):
            with HTTPServer(("127.0.0.1", 0), Issuer) as issuer:
                env["MEDAI_PULSE_SSO_VERIFY_URL"] = f"http://127.0.0.1:{issuer.server_port}/verify"
                issuer.code = secrets.token_urlsafe(32)
                thread = threading.Thread(target=issuer.serve_forever, daemon=True)
                thread.start()
                try:
                    return browser_login(issuer.code, owner, role)
                finally:
                    issuer.shutdown()
                    thread.join()

        owner = sso_login()
        # The verification endpoint is now offline. Start a fresh process and
        # browser for password login, then reconnect and verify the same ID.
        browser_login(None, owner)
        with running():
            admin = request("/base/login", {"username": "admin", "password": passwords["admin"]})
            request("/user/setUserAuthorities", {"ID": owner, "authorityIds": [888]}, admin["token"])
        # Both login methods must retain the appointment after another restart,
        # even though the issuer still identifies the owner as a member.
        browser_login(None, owner, "admin")
        sso_login(owner, "admin")
        print("Verified linked password login, local appointment, restart and SSO recovery")
