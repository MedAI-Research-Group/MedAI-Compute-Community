import hashlib
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

from cryptography.fernet import Fernet, InvalidToken

import delivery


class DeliveryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = root = Path(tmp.name)
        self.site = root / "site"
        self.sha = "a" * 40
        key = Fernet.generate_key()
        (root / "key").write_bytes(key)
        (root / "REVISION").write_text(self.sha + "\n")
        (root / "bin").mkdir()
        checksums = []
        for name, path in [("server", "bin/server"), ("source.tar.gz", "source.tar.gz")]:
            (root / path).write_bytes(b"cloud")
            checksums.append(f"{hashlib.sha256(b'cloud').hexdigest()}  {name}\n")
        (root / "SHA256SUMS").write_text("".join(checksums))
        archive = root / f"medai-tianqi-{self.sha}.tar.gz"
        with tarfile.open(archive, "w:gz") as tar:
            tar.add(root / "REVISION", "REVISION")
            tar.add(root / "SHA256SUMS", "SHA256SUMS")
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        (root / "SHA256SUMS").write_text(f"{digest}  {archive.name}\n")
        with patch.dict(os.environ, DELIVERY_KEY=key.decode(), GITHUB_SHA=self.sha,
                        GITHUB_RUN_NUMBER="10", GITHUB_RUN_ATTEMPT="1"):
            delivery.publish(root, self.site)
        (root / "REVISION").write_text("b" * 40 + "\n")
        (root / "deploy.sh").write_text('echo called >> "$(dirname "$0")/calls"\nexit 1\n')
        self.calls = root / "calls"
        overrides = patch.multiple(delivery, CONFIG=root, STATE=root, ROOT=root,
                                   fetch=lambda name, limit: (self.site / name.split("?")[0]).read_bytes())
        overrides.start()
        self.addCleanup(overrides.stop)

    def test_reject_tampering_retry_download_and_attempt_deploy_once(self):
        manifest = self.site / "release.txt"
        valid = manifest.read_bytes()
        manifest.write_bytes(b"bad")
        with self.assertRaises(InvalidToken):
            delivery.pull()
        manifest.write_bytes(valid)
        package = next(self.site.glob("*.bin"))
        good = package.read_bytes()
        package.write_bytes(b"bad")
        with self.assertRaisesRegex(ValueError, "digest"):
            delivery.pull()
        self.assertFalse(self.calls.exists())
        package.write_bytes(good)
        with self.assertRaises(subprocess.CalledProcessError):
            delivery.pull()
        delivery.pull()
        self.assertEqual(self.calls.read_text(), "called\n")

    def test_skip_old_and_installed(self):
        marker = self.root / "attempted"
        marker.write_text("11 1")
        delivery.pull()
        self.assertEqual(marker.read_text(), "11 1")
        marker.unlink()
        (self.root / "REVISION").write_text(self.sha)
        delivery.pull()
        self.assertEqual(marker.read_text(), "10 1\n")
        self.assertFalse(self.calls.exists())

    def test_same_commit_different_binary(self):
        (self.root / "REVISION").write_text(self.sha)
        (self.root / "bin/server").write_bytes(b"local")
        with self.assertRaises(subprocess.CalledProcessError):
            delivery.pull()
        self.assertEqual(self.calls.read_text(), "called\n")


class TransferTest(unittest.TestCase):
    def test_order_and_range_validation(self):
        payload = bytes(range(251)) * 3000

        def request(name, limit, span):
            first, last = map(int, span.split("-"))
            return payload[first:last+1], f"bytes {span}/{len(payload)}"

        with patch.object(delivery, "request", request):
            self.assertEqual(delivery.fetch("test", delivery.LIMIT), payload)
            with self.assertRaisesRegex(ValueError, "size"):
                delivery.fetch("test", len(payload) - 1)
        with patch.object(delivery, "request", return_value=request("test", 0, "0-131071")):
            with self.assertRaisesRegex(ValueError, "range"):
                delivery.fetch("test", delivery.LIMIT)


if __name__ == "__main__":
    unittest.main()
