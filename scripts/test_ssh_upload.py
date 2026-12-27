import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import MagicMock, patch


client = Path(__file__).resolve().parents[1] / "web/src/view/transfers/sshUpload.py"
spec = importlib.util.spec_from_file_location("sshUpload", client)
upload = importlib.util.module_from_spec(spec)
spec.loader.exec_module(upload)


class SSHUploadTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.file = self.root / "数据 1.bin"
        self.file.write_bytes(b"abcdef")
        self.proc = MagicMock()
        self.proc.__enter__.return_value = self.proc
        self.proc.wait.return_value = 0
        self.sent = bytearray()
        self.proc.stdin.write.side_effect = self.sent.extend
        popen = patch.object(upload.subprocess, "Popen", return_value=self.proc)
        self.popen = popen.start()
        self.addCleanup(popen.stop)

    def run_client(self, root, *responses):
        self.proc.stdout = io.BytesIO(b"".join(json.dumps(r).encode() + b"\n" for r in responses))
        with patch("builtins.print"), patch.object(upload, "BLOCK", 2):
            upload.upload(root, "data.example", "2222", "17", "SHA256:test")

    def test_wait_resume_sorted_folder(self):
        sub = self.root / "a"
        sub.mkdir()
        (sub / "x").write_bytes(b"\x00\n1")
        (sub / "empty").touch()
        self.run_client(self.root, {"status": "waiting"}, {"status": "waiting"},
                        {"status": "ready", "offsets": [0, 1, 3]}, {"status": "done"})
        line, body = self.sent.split(b"\n", 1)
        manifest = json.loads(line)
        self.assertTrue(manifest["folder"])
        self.assertEqual([f["path"] for f in manifest["files"]], ["a/empty", "a/x", self.file.name])
        self.assertEqual(body, b"\n1def")
        self.proc.stdin.close.assert_called_once()
        command = self.popen.call_args[0][0]
        self.assertEqual(command[-2:], ["upload-17@data.example", "medai-dataset-v1"])
        self.assertIn("PreferredAuthentications=password", command)
        self.assertIn("ClearAllForwardings=yes", command)

    def test_single_file_complete_offset(self):
        self.run_client(self.file, {"status": "ready", "offsets": [6]}, {"status": "done"})
        self.assertEqual(json.loads(self.sent), {"folder": False, "files": [
            {"path": self.file.name, "size": 6, "sha256": hashlib.sha256(b"abcdef").hexdigest()}
        ]})

    def test_no_payload_without_approval_and_valid_offsets(self):
        for response in [{"status": "waiting"}, {"status": "done"},
                         {"status": "error", "message": "已驳回"}] + [
                {"status": "ready", "offsets": value} for value in ([], [7], [-1], [True], ["0"], None)]:
            with self.subTest(response=response), self.assertRaises(ValueError):
                self.run_client(self.file, response)
            self.assertEqual(self.sent.split(b"\n", 1)[1], b"")
            self.sent.clear()

    def test_require_done_and_successful_exit(self):
        ready = {"status": "ready", "offsets": [0]}
        with self.assertRaises(ValueError):
            self.run_client(self.file, ready)
        self.proc.wait.return_value = 1
        with self.assertRaises(ValueError):
            self.run_client(self.file, ready, {"status": "done"})

    def test_file_change_after_scan(self):
        self.proc.stdin.flush.side_effect = lambda: self.file.write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "变化"):
            self.run_client(self.file, {"status": "ready", "offsets": [0]})
        self.assertEqual(self.sent.split(b"\n", 1)[1], b"")

    @unittest.skipUnless(hasattr(os, "mkfifo"), "Linux special files")
    def test_reject_links_and_pipes(self):
        link = self.root / "link"
        link.symlink_to(self.file)
        with self.assertRaises(ValueError):
            upload.scan(self.root)
        link.unlink()
        os.mkfifo(self.root / "pipe")
        with self.assertRaises(ValueError):
            upload.scan(self.root)


if __name__ == "__main__":
    unittest.main()
