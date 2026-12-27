import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import relay_download as relay


class RelayDownloadTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.destination = Path(temp.name) / "release.bin"
        self.payload = b"abcdefghi"
        self.digest = hashlib.sha256(self.payload).hexdigest()
        for override in (patch.object(relay, "CHUNK", 4), patch.object(relay.time, "sleep")):
            self.addCleanup(override.stop)
            override.start()
        curl = patch.object(relay.subprocess, "run", side_effect=self.respond)
        self.addCleanup(curl.stop)
        self.mock_run = curl.start()

    def respond(self, args, **kwargs):
        span = args[args.index("--range") + 1]
        start, last = map(int, span.split("-"))
        data = self.payload[start:last + 1]
        header = f"bytes {start}-{start + len(data) - 1}/{len(self.payload)}"
        Path(args[args.index("--output") + 1]).write_bytes(data)
        return subprocess.CompletedProcess(args, 0, b"206\n" + json.dumps({
            "content-range": [header],
        }).encode())

    def test_retry_only_failed_range_and_assemble_short_tail(self):
        def transient(args, **kwargs):
            if args[args.index("--range") + 1] == "4-7" and not failed:
                failed.append(True)
                raise subprocess.TimeoutExpired(args, 50)
            return self.respond(args, **kwargs)

        failed = []
        self.mock_run.side_effect = transient
        relay.download(self.digest, self.destination)
        self.assertEqual(self.destination.read_bytes(), self.payload)
        self.assertEqual(self.mock_run.call_count, 4)
        for call in self.mock_run.call_args_list:
            self.assertEqual(call.args[0][-1], f"{relay.SITE}/{self.digest}.bin")

    def test_reject_tampering(self):
        self.payload = b"abcdXfghi"
        with self.assertRaisesRegex(ValueError, "SHA256"):
            relay.download(self.digest, self.destination)
        self.assertEqual(list(self.destination.parent.iterdir()), [])

    def test_deadline_stops_new_requests_and_removes_partial_files(self):
        with patch.object(relay.time, "monotonic", side_effect=[0, 1, 80, 80]):
            with self.assertRaises(TimeoutError):
                relay.download(self.digest, self.destination)
        self.assertEqual(self.mock_run.call_count, 1)
        self.assertEqual(list(self.destination.parent.iterdir()), [])

    def test_reject_invalid_responses(self):
        for status, ranges in [
            (200, ["bytes 0-3/9"]), (206, []), (206, ["bytes 0-3/9"] * 2),
            (206, ["bytes 1-4/9"]), (206, ["bytes 0-2/9"]),
            (206, ["bytes 0-3/0"]), (206, [f"bytes 0-3/{relay.LIMIT + 1}"]),
        ]:
            with self.subTest(status=status, ranges=ranges):
                self.mock_run.reset_mock()
                response = f"{status}\n" + json.dumps({"content-range": ranges})

                def invalid(args, **kwargs):
                    result = self.respond(args, **kwargs)
                    result.stdout = response.encode()
                    return result

                self.mock_run.side_effect = invalid
                with self.assertRaises(ValueError):
                    relay.download(self.digest, self.destination)
                self.assertEqual(self.mock_run.call_count, 3)
                self.assertEqual(list(self.destination.parent.iterdir()), [])

    def test_reject_inconsistent_total_and_short_body(self):
        for part in [(b"efgh", "bytes 4-7/10"), (b"efg", "bytes 4-7/9")]:
            def request(url, start, stop, target):
                return {0: (b"abcd", "bytes 0-3/9"), 4: part, 8: (b"i", "bytes 8-8/9")}[start]

            with self.subTest(part=part), patch.object(relay, "_request", request):
                with self.assertRaises(ValueError):
                    relay.download(self.digest, self.destination)
                self.assertEqual(list(self.destination.parent.iterdir()), [])

    def test_reject_invalid_input_before_curl(self):
        for digest in ["A" * 64, "a" * 63, self.digest + "\n", "../release"]:
            with self.assertRaises(ValueError):
                relay.download(digest, self.destination)
        self.destination.write_bytes(b"existing")
        with self.assertRaises(FileExistsError):
            relay.download(self.digest, self.destination)
        self.assertEqual(self.destination.read_bytes(), b"existing")
        self.mock_run.assert_not_called()


if __name__ == "__main__":
    unittest.main()
