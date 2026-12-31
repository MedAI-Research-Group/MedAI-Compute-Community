"""No driver, Docker, package manager or shutdown calls are allowed in these tests."""
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch, Mock

import gpu_guardian as g


class Tests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.dir = Path(temp.name)
        self.cards = {"a", "b", "c", "d", "e"}
        self.guard = g.Guardian(self.cards, {}, "boot")
        self.clock = 100
        self.busy = ""
        self.status = "mismatch"
        self.inside = True
        self.run = Mock(return_value="")
        if g.os.name == "nt":  # Directory fsync is Linux-specific.
            writer = patch.object(g, "atomic", lambda p,d: p.write_text(g.json.dumps(d)))
            writer.start()
            self.addCleanup(writer.stop)
        self.patch = patch.multiple(g, RUN=self.dir, STATE=self.dir/"state", run=self.run,
                                    diagnose=self.diagnose, next_kernel=Mock(), window=lambda h: self.inside,
                                    blocker=lambda *args: self.busy)
        self.patch.start()
        self.addCleanup(self.patch.stop)
        clock = patch.object(g.time, "monotonic", lambda: self.clock)
        clock.start()
        self.addCleanup(clock.stop)

    def diagnose(self, expected, state, report):
        report.update(count=5, driver="a", library="b" if self.status == "mismatch" else "a")
        return self.status, self.status

    def tick(self, sec=30, action=""):
        self.clock += sec
        return self.guard.tick(action)

    def idle(self):
        self.tick()
        for _ in range(60):
            report = self.tick()
        return report

    def test_wait_double_check_one_attempt_even_after_restart(self):
        self.assertEqual(self.idle()["state"], "maintenance")
        self.run.assert_not_called()
        self.tick()
        self.run.assert_called_once_with("systemctl", "reboot")
        self.guard = g.Guardian(self.cards, g.json.loads((self.dir/"state").read_text()), "boot")
        self.assertEqual(self.tick()["state"], "locked")
        self.guard.boot = "new"
        self.assertEqual(self.tick()["state"], "locked")
        self.status = "healthy"
        self.assertEqual(self.tick()["state"], "healthy")
        self.assertNotIn("attempt", self.guard.state)
        self.run.assert_called_once()

    def test_immediate_requires_live_probe_and_can_only_reboot_once(self):
        self.inside = False
        probe = "now:" + "a"*32
        with patch.object(g, "platform_idle", return_value=True) as live, patch.object(g, "blocker", return_value="") as check:
            self.tick(action=probe)
            live.assert_called_once_with(probe)
            self.assertEqual(check.call_count, 2)
            self.assertEqual(check.call_args.args[2], probe)
            self.run.assert_called_once_with("systemctl", "reboot")
            self.assertTrue(g.json.loads((self.dir/"result.json").read_text())["accepted"])
            self.assertEqual(self.tick(action=probe)["state"], "locked")
            self.run.assert_called_once()

    def test_immediate_cancels_on_new_activity_expiry_or_unknown(self):
        probe = "now:" + "b"*32
        self.inside = False
        for checks in (["busy"], ["", "SSH"], [TimeoutError()], ["", ""]):
            with patch.object(g, "platform_idle", return_value=False), patch.object(g, "blocker", side_effect=checks):
                self.assertEqual(self.tick(action=probe)["state"], "mismatch")
                result = g.json.loads((self.dir/"result.json").read_text())
                self.assertEqual(result["probe"], probe)
                self.assertFalse(result["accepted"])
                self.assertNotIn("attempt", self.guard.state)
        self.status = "hardware"
        self.tick(action=probe)
        self.run.assert_not_called()

    def test_immediate_reboot_command_failure_is_locked(self):
        probe = "now:" + "f"*32
        self.run.side_effect = TimeoutError()
        with patch.object(g, "platform_idle", return_value=True):
            self.assertEqual(self.tick(action=probe)["state"], "locked")
            self.assertEqual(self.tick(action=probe)["state"], "locked")
        self.run.assert_called_once()

    def test_active_container_gap_or_unknown_blocks(self):
        self.idle()
        self.busy = "container"
        self.assertEqual(self.tick()["idle"], 0)
        self.busy = ""
        self.tick()
        self.assertEqual(self.tick(65)["idle"], 0)
        with patch.object(g, "blocker", side_effect=TimeoutError):
            self.assertIn("无法确认", self.tick()["blocker"])
        self.run.assert_not_called()

    def test_activity_during_final_check(self):
        self.idle()
        with patch.object(g, "blocker", side_effect=["", "user"]):
            self.tick()
        self.run.assert_not_called()
        self.assertEqual(self.tick()["idle"], 0)

    def test_pause_maintenance_window_and_driver_gate(self):
        self.inside = False
        self.idle()
        self.inside = True
        self.assertFalse(self.tick(action="pause")["scheduled"])
        self.assertEqual(self.tick(action="schedule4")["hour"], 4)
        with patch.object(g, "next_kernel", side_effect=ValueError):
            self.assertEqual(self.tick()["idle"], 0)
        self.status = "hardware"
        self.assertFalse(self.idle()["scheduled"])
        self.run.assert_not_called()

    def test_healthy_requires_explicit_planned_upgrade(self):
        self.status = "healthy"
        self.idle()
        self.run.assert_not_called()
        self.tick(action="schedule3")
        self.assertFalse(self.guard.state.get("plan"))
        self.tick(action="update3")
        for _ in range(61):
            self.tick()
        self.run.assert_called_once_with("systemctl", "--no-block", "start", g.UPGRADE)
        with patch.object(g, "properties", return_value="failed"):
            self.assertEqual(self.tick()["state"], "locked")
        self.run.assert_called_once()

    def test_stale_collector_restart_is_bounded(self):
        self.patch.stop()
        with patch.multiple(g, run=self.run, devices=lambda: self.cards, version=lambda: ("1","1"),
                            sample=lambda: {c:(0,0,36,0) for c in self.cards}, collector_ready=lambda _:False):
            for _ in range(3):
                self.assertEqual(g.diagnose(self.cards, self.guard.state, {})[0], "collector")
        self.run.assert_called_once_with("systemctl","--no-block","restart",g.METRICS)

    def test_either_engine_or_session_prevents_reboot(self):
        self.patch.stop()
        cid = "a" * 64
        for values in ([cid+" running", ""], ["", cid+" paused"], ["", "", "active"]):
            with patch.object(g, "run", side_effect=values):
                self.assertTrue(g.blocker(self.cards, {}))

    def test_container_identity_and_engine_are_sampled_with_count(self):
        self.patch.stop()
        report = {}
        host, platform = "a"*64, "b"*64
        with patch.object(g, "run", side_effect=[host+" running", platform+" restarting"]):
            self.assertEqual(g.blocker(self.cards, report), "等待 2 个活动容器退出")
        self.assertEqual(report["activeContainers"], [
            dict(id=host, engine="host", status="running"),
            dict(id=platform, engine="platform", status="restarting")])
        with patch.object(g, "run", return_value="abc running"):
            self.assertRaises(ValueError, g.blocker, self.cards, {})

    def test_duplicate_gpu_sample_rejected(self):
        self.run.return_value = "GPU-a, 0, 0, 24.12, 0"
        self.assertEqual(g.sample()["GPU-a"][2], 24.12)
        self.run.return_value = "GPU-a, 0, 0, nan, 0"
        with self.assertRaises(ValueError):
            g.sample()
        self.run.return_value = "GPU-a, 0, 0, 34, 0\nGPU-a, 0, 0, 34, 0"
        with self.assertRaises(ValueError):
            g.sample()
