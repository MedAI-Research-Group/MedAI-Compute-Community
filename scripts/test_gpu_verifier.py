"""Synthetic verifier contract tests. No Docker or GPU access."""
import json
import tempfile
import unittest
from pathlib import Path

from gpu_verifier import Verifier

CARD = "GPU-12345678-aaaa-aaaa-aaaa-123456789abc"
ENV = dict(nodeId=3, engineId="dedicated", generation="boot1", driver="580",
           runtime="1.2", image="sha256:" + "a"*64, policy="v1")


class Hardware:
    def __init__(self):
        self.runs = []
        self.current = ENV.copy()

    def environment(self):
        return self.current.copy()

    def idle(self, card):
        return card == CARD

    def probe(self, card, attempt):
        self.runs.append(card)

    def recover(self, env, card, attempt):
        pass


class TestEvidence(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.path = Path(folder.name) / "proof"
        self.hardware = Hardware()
        self.service = Verifier(self.path, self.hardware)

    def test_bootstrap_without_existing_proof(self):
        self.service.bootstrap()
        self.assertEqual(self.hardware.runs, [None])
        self.assertEqual(json.loads(Path(str(self.path)+".environment").read_text()), ENV)
        proof = json.loads(self.path.read_text())
        self.assertTrue(proof["cpuIsolated"])
        self.assertEqual(proof["cards"], [])

    def test_recheck_failure_cannot_refresh_success_or_cpu(self):
        self.service.bootstrap()
        self.service.verify(ENV, CARD, "11111111-1111-4111-8111-111111111111")
        first = json.loads(self.path.read_text())
        self.assertEqual(first["cards"][0]["result"], "passed")
        def timeout(*args):
            raise TimeoutError
        self.hardware.probe = timeout
        with self.assertRaises(TimeoutError):
            self.service.verify(ENV, CARD, "22222222-2222-4222-8222-222222222222",
                                previous="11111111-1111-4111-8111-111111111111")
        last = json.loads(self.path.read_text())
        self.assertEqual(first["checkedAt"], last["checkedAt"])
        self.assertEqual(last["cards"][0]["result"], "failed")
        self.assertEqual(first["cards"][0]["expiresAt"], last["cards"][0]["expiresAt"])

    def test_engine_change_revokes_shared_environment(self):
        self.service.bootstrap()
        self.hardware.probe = lambda *_: self.hardware.current.update(generation="boot2")
        with self.assertRaises(ValueError):
            self.service.verify(ENV, CARD, "11111111-1111-4111-8111-111111111111")
        self.assertFalse(Path(str(self.path)+".environment").exists())

    def test_bounded_probe_cleans_only_its_own_container(self):
        from gpu_verifier import DockerHardware
        calls = []
        cid = "a"*64
        def docker(*args, **kwargs):
            calls.append(args)
            if args[0] == "create":
                return cid
            if args[0] == "start":
                raise TimeoutError
        hardware = DockerHardware("/dedicated.sock", 3, "dedicated", ENV["image"])
        hardware.docker = docker
        with self.assertRaises(TimeoutError):
            hardware.probe(CARD, "11111111-1111-4111-8111-111111111111")
        create = calls[0]
        for flag in ("--read-only", "--network=none", "--cap-drop=ALL", "--memory=2g",
                     "--cpus=1", "--pull=never", "driver=nvidia,device="+CARD, ENV["image"]):
            self.assertIn(flag, create)
        self.assertEqual(calls[-1], ("rm", "-f", cid))

    def test_isolation_failure_requires_fresh_card_proofs_after_bootstrap(self):
        from gpu_verifier import UnsafeIsolation
        self.service.bootstrap()
        self.service.verify(ENV, CARD, "11111111-1111-4111-8111-111111111111")
        other = "GPU-12345678-aaaa-aaaa-aaaa-123456789abd"
        def wrong_devices(*args):
            raise UnsafeIsolation
        self.hardware.idle = lambda _: True
        self.hardware.probe = wrong_devices
        with self.assertRaises(UnsafeIsolation):
            self.service.verify(ENV, other, "22222222-2222-4222-8222-222222222222")
        self.assertFalse(Path(str(self.path)+".environment").exists())
        self.hardware.probe = lambda *_: None
        self.service.bootstrap()
        self.assertEqual(json.loads(self.path.read_text())["cards"], [])

    def test_upgrade_disable_rollback_and_reenable_never_import_old_evidence(self):
        self.path.write_text("dedicated cpu-isolated " + CARD)
        self.service.bootstrap()
        self.assertEqual(json.loads(self.path.read_text())["cards"], [])
        self.service.verify(ENV, CARD, "11111111-1111-4111-8111-111111111111")
        archived = self.path.read_bytes()
        self.service.revoke()
        self.service.revoke()
        self.assertFalse(Path(str(self.path)+".environment").exists())
        self.path.write_bytes(archived)
        Verifier(self.path, self.hardware).bootstrap()
        self.assertEqual(json.loads(self.path.read_text())["cards"], [])

    def test_crash_before_container_id_returns_recovers_before_retry(self):
        self.service.bootstrap()
        attempt = "11111111-1111-4111-8111-111111111111"
        def crash(*args):
            raise SystemExit
        self.hardware.probe = crash
        with self.assertRaises(SystemExit):
            self.service.verify(ENV, CARD, attempt)
        hardware = Hardware()
        recovered = []
        hardware.recover = lambda env, card, key: recovered.append((env, card, key))
        restarted = Verifier(self.path, hardware)
        restarted.bootstrap()
        self.assertEqual(recovered, [(ENV, CARD, attempt)])
        self.assertEqual(json.loads(self.path.read_text())["cards"][0]["result"], "failed")
        restarted.bootstrap()
        self.assertEqual(len(recovered), 1)
        restarted.verify(ENV, CARD, "22222222-2222-4222-8222-222222222222", previous=attempt)
        self.assertEqual(hardware.runs, [None, None, CARD])

    def test_recovery_refuses_foreign_engine_or_grant_and_only_removes_exact_probe(self):
        from gpu_verifier import DockerHardware
        hardware = DockerHardware("/dedicated.sock", 3, "dedicated", ENV["image"])
        attempt = "11111111-1111-4111-8111-111111111111"
        cid = "c"*64
        removed = []
        item = dict(Id=cid, Image=ENV["image"], Name="/medai-probe-"+attempt,
                    Config=dict(Labels={"medai.gpu.probe": attempt}),
                    HostConfig=dict(DeviceRequests=[dict(Driver="nvidia", DeviceIDs=[CARD], Count=0)]))
        def docker(*args, **kw):
            if args[0] == "ps":
                self.assertIn("label=medai.gpu.probe="+attempt, args)
                return "" if removed else cid
            if args[0] == "inspect":
                return json.dumps([item])
            if args[0] == "rm":
                removed.append(args)
                return cid
            self.fail(args)
        hardware.docker = docker
        hardware.environment = lambda: dict(ENV, generation="boot2")
        with self.assertRaises(ValueError):
            hardware.recover(dict(ENV, engineId="foreign"), CARD, attempt)
        with self.assertRaises(ValueError):
            hardware.recover(ENV, None, attempt)
        self.assertEqual(removed, [])
        hardware.recover(ENV, CARD, attempt)
        hardware.recover(ENV, CARD, attempt)
        self.assertEqual(removed, [("rm", "-f", cid)])

    def test_delayed_request_cannot_overwrite_newer_attempt(self):
        self.service.bootstrap()
        first = "11111111-1111-4111-8111-111111111111"
        second = "22222222-2222-4222-8222-222222222222"
        self.service.verify(ENV, CARD, first)
        self.service.verify(ENV, CARD, second, previous=first)
        latest = self.path.read_bytes()
        with self.assertRaises(ValueError):
            self.service.verify(ENV, CARD, first, previous="")
        self.assertEqual(self.path.read_bytes(), latest)
        self.assertEqual(self.hardware.runs, [None, CARD, CARD])

    def test_environment_changes_and_downgrades_never_restore_prior_success(self):
        for key, changed in (("driver", "581"), ("runtime", "1.3"), ("image", "sha256:"+"b"*64),
                             ("policy", "v2"), ("generation", "boot2"), ("engineId", "rebuilt")):
            with self.subTest(key=key):
                self.service.bootstrap()
                self.service.verify(ENV, CARD, "11111111-1111-4111-8111-111111111111")
                self.hardware.current[key] = changed
                self.service.bootstrap()
                self.assertEqual(json.loads(self.path.read_text())["cards"], [])
                self.hardware.current = ENV.copy()
                self.service.bootstrap()
                self.assertEqual(json.loads(self.path.read_text())["cards"], [])

    def test_legacy_metadata_with_non_json_proof_starts_empty(self):
        Path(str(self.path)+".environment").write_text("old engine")
        self.path.write_text("dedicated cpu-isolated " + CARD)
        self.service.bootstrap()
        self.assertEqual(json.loads(self.path.read_text())["cards"], [])
