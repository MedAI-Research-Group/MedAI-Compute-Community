import os, signal, socket, sys, threading, time
def watch():
    os.read(0,1)
    os.kill(os.getpid(),signal.SIGTERM)
    time.sleep(10)
    os._exit(1)
threading.Thread(target=watch,daemon=True).start()
if os.getuid()==0 or os.getcwd()!=sys.argv[1]:
    sys.exit(1)
port=sys.argv[2]
with socket.socket() as check:
    check.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    check.bind(("127.0.0.1",int(port)))
    check.listen()
from jupyterlab.labapp import LabApp
LabApp.launch_instance(argv=[
    "--no-browser","--ServerApp.ip=127.0.0.1","--ServerApp.port="+port,
    "--ServerApp.port_retries=0","--ServerApp.root_dir="+os.getcwd(),
    "--IdentityProvider.token=","--PasswordIdentityProvider.hashed_password=",
    "--ServerApp.allow_remote_access=False","--ServerApp.log_level=ERROR",
    "--ServerApp.default_url=/lab","--ServerApp.open_browser=False"])
