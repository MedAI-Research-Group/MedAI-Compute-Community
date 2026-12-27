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
        archive = root / f"medai-tianqi-{self.sha}.tar.gz"
        with tarfile.open(archive, "w:gz") as tar:
            tar.add(root / "REVISION", "REVISION")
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


if __name__ == "__main__":
    unittest.main()
