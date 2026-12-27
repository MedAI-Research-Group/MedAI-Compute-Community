import hashlib
import io
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

from cryptography.fernet import Fernet, InvalidToken

import delivery
import relay_client
import relay_receive


class DeliveryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = root = Path(tmp.name)
        self.site = root / "site"
        self.sha = "a" * 40
        key = Fernet.generate_key()
        (root / "key").write_bytes(key)
        (root / "REVISION").write_bytes((self.sha + "\n").encode())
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
        (root / "SHA256SUMS").write_bytes(f"{digest}  {archive.name}\n".encode())
        with patch.dict(os.environ, DELIVERY_KEY=key.decode(), GITHUB_SHA=self.sha,
                        GITHUB_RUN_NUMBER="10", GITHUB_RUN_ATTEMPT="1"):
            delivery.publish(root, self.site)
        (root / "REVISION").write_text("b" * 40 + "\n")
        (root / "deploy.sh").write_text('echo called >> "$(dirname "$0")/calls"\nexit 1\n')
        self.calls = root / "calls"
        self.relay = root / "relay"
        overrides = patch.multiple(delivery, CONFIG=root, STATE=root, ROOT=root, RELAY=self.relay, RELAY_WAIT=0,
                                   fetch=lambda name, limit: (self.site / name.split("?")[0]).read_bytes())
        overrides.start()
        self.addCleanup(overrides.stop)

    def test_relay_only_after_authenticated_request_and_verify_without_restart(self):
        (self.relay / "inbox").mkdir(parents=True)
        (self.root / "REVISION").write_text(self.sha)
        package = next(self.site.glob("*.bin"))
        manifest = (self.site / "release.txt").read_bytes()
        marker = self.root / "attempted"
        marker.write_text("10 1")
        with patch.object(delivery, "relay_payload") as request:
            delivery.pull()
            request.assert_not_called()
        with patch.object(relay_receive, "ROOT", self.relay), patch.object(relay_client, "HOME", self.root):
            def ssh(action, stream=None):
                return relay_receive.requested() if action == "request" else relay_receive.receive(stream)

            def download(digest, target):
                self.assertEqual(digest, package.stem)
                target.write_bytes(package.read_bytes())

            def upload(_):
                with patch.object(relay_client, "ssh", ssh):
                    relay_client.relay(download)

            with patch.object(delivery, "RELAY_WAIT", 5), patch.object(delivery.time, "sleep", upload), \
                    patch.object(delivery, "fetch", return_value=manifest) as fetch:
                delivery.pull(verify_relay=True)
                self.assertEqual(fetch.call_count, 1)
                self.assertTrue(fetch.call_args.args[0].startswith("release.txt?"))
        self.assertEqual(marker.read_text(), "10 1")
        self.assertFalse(self.calls.exists())
        self.assertFalse((self.relay / "request").exists())
        self.assertEqual(list((self.relay / "inbox").iterdir()), [])

    def test_missing_or_corrupt_upload_falls_back_without_skipping_verification(self):
        inbox = self.relay / "inbox"
        inbox.mkdir(parents=True)
        (self.root / "REVISION").write_text(self.sha)
        marker = self.root / "attempted"
        for payload in (None, b"corrupt"):
            if payload:
                (inbox / "payload.bin").write_bytes(payload)
            with patch.object(delivery, "fetch", wraps=delivery.fetch) as fetch:
                delivery.pull()
                self.assertEqual(fetch.call_count, 2)
            self.assertFalse((self.relay / "request").exists())
            self.assertEqual(marker.read_text().strip(), "10 1")
            marker.unlink()

    def test_diagnostic_requires_fresh_upload_and_rejects_pause(self):
        inbox = self.relay / "inbox"
        inbox.mkdir(parents=True)
        (self.root / "REVISION").write_text(self.sha)
        (self.root / "attempted").write_text("10 1")
        (inbox / "payload.bin").write_bytes(next(self.site.glob("*.bin")).read_bytes())
        with self.assertRaisesRegex(ValueError, "No matching SSH delivery"):
            delivery.pull(verify_relay=True)
        with patch.object(delivery, "RELAY_WAIT", 5), patch.object(delivery.time, "sleep",
                side_effect=lambda _: (self.root / "paused").touch()):
            with self.assertRaisesRegex(RuntimeError, "paused"):
                delivery.pull(verify_relay=True)
        self.assertFalse(self.calls.exists())

    def test_pause_during_relay(self):
        (self.relay / "inbox").mkdir(parents=True)
        with patch.object(delivery, "RELAY_WAIT", 5), patch.object(delivery.time, "sleep",
                side_effect=lambda _: (self.root / "paused").touch()):
            delivery.pull()
        self.assertFalse((self.relay / "request").exists())
        self.assertFalse((self.root / "attempted").exists())
        self.assertFalse(self.calls.exists())

    def test_receiver_rejects_partial_or_superseded_upload(self):
        inbox = self.relay / "inbox"
        inbox.mkdir(parents=True)
        with patch.object(relay_receive, "ROOT", self.relay):
            with self.assertRaises(ValueError):
                relay_receive.receive(io.BytesIO(b"partial"))
            (self.relay / "request").write_text(hashlib.sha256(b"current").hexdigest())
            with self.assertRaises(ValueError):
                relay_receive.receive(io.BytesIO(b"partial"))
            with patch.object(relay_receive, "requested", side_effect=[hashlib.sha256(b"current").hexdigest(), ""]):
                with self.assertRaises(ValueError):
                    relay_receive.receive(io.BytesIO(b"current"))
        self.assertEqual(list(inbox.iterdir()), [])

    @unittest.skipUnless(os.name == "posix", "Linux inbox")
    def test_relay_refuses_symlinks_and_fifos(self):
        inbox = self.relay / "inbox"
        inbox.mkdir(parents=True)
        package = next(self.site.glob("*.bin"))
        path = inbox / "payload.bin"
        path.symlink_to(package)
        self.assertIsNone(delivery.relay_payload(package.stem))
        path.unlink()
        os.mkfifo(path)
        self.assertIsNone(delivery.relay_payload(package.stem))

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
