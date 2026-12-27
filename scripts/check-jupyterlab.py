"""Run only inside the disposable offline Linux test container."""
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
from urllib.error import URLError
from urllib.request import urlopen


launcher = (Path(__file__).resolve().parents[1] / "server/service/instance/jupyterlab.py").read_text()


def exercise(folder, base):
    import nbformat
    from playwright.sync_api import expect, sync_playwright

    path = folder / "acceptance.ipynb"
    cell = nbformat.v4.new_code_cell("print(6 * 7)")
    book = nbformat.v4.new_notebook(cells=[cell], metadata={
        "kernelspec": {"name": "python3", "display_name": "Python 3", "language": "python"}
    })
    nbformat.write(book, path)

    def kernel_id():
        with urlopen(base + "/api/sessions", timeout=3) as response:
            session, = json.load(response)
        assert session["path"] == path.name
        return session["kernel"]["id"]

    with sync_playwright() as client:
        browser = client.chromium.launch()
        print("Chromium", browser.version, flush=True)
        page = browser.new_page()
        page.goto(base + "/lab/tree/" + path.name)
        editor = page.locator(".jp-Notebook .jp-CodeCell .cm-content").first
        output = page.locator(".jp-Notebook .jp-OutputArea-output").first
        # The editor can render before the kernel and command registry are ready.
        idle = page.get_by_role("button", name="Python 3 (ipykernel) | Idle", exact=True)
        run = page.get_by_role("button", name="Run this cell and advance")
        expect(idle).to_be_visible(timeout=30000)
        expect(editor).to_have_text("print(6 * 7)")
        editor.click()
        run.click()
        expect(output).to_have_text("42", timeout=30000)
        editor.click()
        with page.expect_response(lambda r: r.request.method == "PUT" and
                                  r.url.split("?")[0].endswith("/api/contents/" + path.name)) as saved:
            page.keyboard.press("Control+s")
        assert saved.value.ok
        stored = nbformat.read(path, as_version=4).cells[0]
        assert stored.execution_count == 1 and stored.outputs[0].text.strip() == "42"
        original = kernel_id()
        page.reload()
        expect(output).to_have_text("42", timeout=30000)
        expect(idle).to_be_visible(timeout=30000)
        editor.dblclick()
        page.keyboard.press("Control+a")
        page.keyboard.insert_text("print(7 * 8)")
        expect(editor).to_have_text("print(7 * 8)")
        run.click()
        expect(output).to_have_text("56", timeout=30000)
        assert kernel_id() == original
        with urlopen(base + "/api/status", timeout=3) as response:
            assert json.load(response)["kernels"] == 1
        browser.close()


if __name__ == "__main__":
    assert os.getuid() != 0
    base = "http://127.0.0.1:18888"
    with tempfile.TemporaryDirectory() as root:
        with subprocess.Popen([sys.executable, "-P", "-c", launcher, root, "18888"],
                              cwd=root, stdin=subprocess.PIPE) as proc:
            try:
                for _ in range(120):
                    assert proc.poll() is None, proc.returncode
                    try:
                        with urlopen(base + "/api/status", timeout=2) as response:
                            assert json.load(response)["kernels"] == 0
                        break
                    except URLError:
                        time.sleep(0.25)
                else:
                    raise AssertionError("JupyterLab did not become ready")
                exercise(Path(root), base)
            finally:
                proc.stdin.close()
                try:
                    proc.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    raise
        with socket.socket() as probe:
            assert probe.connect_ex(("127.0.0.1", 18888)) != 0
        print("JupyterLab executed, saved, reloaded, executed again and stopped")
