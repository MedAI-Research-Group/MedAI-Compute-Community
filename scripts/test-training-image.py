"""Exercise the verification CLI without contacting a live compute engine."""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

VERIFY = Path(__file__).with_name("verify-training-image.py")
HEX = "a" * 64


class ImageProbe(unittest.TestCase):
    @unittest.skipUnless(os.getenv("MEDAI_TEST_IMAGE_ID"), "requires isolated Linux Docker engine")
    def test_non_root_training_image(self):
        with tempfile.TemporaryDirectory() as temp:
            image = os.environ["MEDAI_TEST_IMAGE_ID"]
            subprocess.run([sys.executable, VERIFY, "--socket", os.environ["MEDAI_TEST_IMAGE_SOCKET"],
                            "--image", image, "--node", "1", "--reports", temp], check=True)
            report = json.loads((Path(temp) / (image[7:] + ".json")).read_text())
            self.assertEqual(report["status"], "passed")
            self.assertEqual(report["digest"], image)
            self.assertEqual(report["cuda"], "13.2")
            self.assertEqual(report["monai"], "1.6.2")
            self.assertEqual(report["pytorch"].split("+")[0], "2.16.0")
            self.assertTrue(report["python"].startswith("3.11."))

    def test_forbids_default_engine(self):
        result = subprocess.run([sys.executable, VERIFY, "--socket", "/var/run/docker.sock",
                                 "--image", "sha256:" + HEX, "--node", "1", "--reports", "."],
                                capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("dedicated", result.stderr)

    def test_missing_engine_revokes_previous_pass(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / (HEX + ".json")
            path.write_text('{"status":"passed"}')
            result = subprocess.run([sys.executable, VERIFY, "--socket", str(Path(temp) / "missing.sock"),
                                     "--image", "sha256:" + HEX, "--node", "1", "--reports", temp],
                                    capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            report = json.loads(path.read_text())
            self.assertEqual(report["status"], "failed")
            self.assertEqual(report["digest"], "sha256:" + HEX)
            self.assertTrue(report["reason"])


if __name__ == "__main__":
    unittest.main()
