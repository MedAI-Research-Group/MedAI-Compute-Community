import os
import signal
import subprocess
import sys
import time

prefix = os.path.abspath(sys.argv[1])
os.umask(0o077)
with open(prefix + ".log", "xb", buffering=0) as log:
    argv = ["bash", "train.sh"]
    if len(sys.argv) == 4:
        project, command = sys.argv[2:]
        root = os.getcwd()
        try:
            if project:
                if any(part in ("", ".", "..") for part in project.split("/")) or "\\" in project:
                    raise ValueError()
                # chdir pins the directory. Verify its physical path after
                # entering it, then inherit cwd without resolving it again.
                os.chdir(project)
                if os.getcwd() != os.path.join(root, *project.split("/")):
                    raise ValueError()
        except (OSError, ValueError):
            log.write(b"[medai] invalid project directory\n")
            sys.exit(44)
        argv = ["bash", "-c", command]
    os.environ["MEDAI_EVENT_DIR"] = prefix + ".events"
    child = subprocess.Popen(argv, start_new_session=True,
                             stdin=subprocess.DEVNULL, stdout=log, stderr=log)
    while child.poll() is None:
        if os.path.isfile(prefix + ".cancel"):
            # The direct child remains unreaped, so its process group ID
            # cannot be recycled between the poll and either signal.
            os.killpg(child.pid, signal.SIGTERM)
            time.sleep(2)
            try:
                os.killpg(child.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            child.wait()
            sys.exit(43)
        time.sleep(0.5)
    log.write(("\n[medai] exit %d\n" % child.returncode).encode())
    if child.returncode < 0:
        sys.exit(45)
    sys.exit(42 if child.returncode == 0 else 44)
