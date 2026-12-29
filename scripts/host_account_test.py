import unittest
import host_account as monitor


class AccountTest(unittest.TestCase):
    def test_per_card_not_per_pid(self):
        state = {"gpuSeconds": 0}
        def sample(at, cards):
            jobs = {str(i): {"pid": i, "card": c} for i, c in enumerate(cards, 10)}
            monitor.observe(state, jobs, at)
        sample(10, [0, 0, 2])
        sample(25, [0, 0, 2])
        self.assertEqual(state["gpuSeconds"], 30)
        sample(40, [0])
        self.assertEqual(state["gpuSeconds"], 45)
        self.assertEqual([e["duration"] for e in state["history"] if e["kind"] == "end"], [30, 30])
        sample(120, [0])
        self.assertEqual(state["gpuSeconds"], 45)
        self.assertEqual(state["jobs"]["10"]["since"], 120)
        sample(200, [])
        self.assertEqual(state["history"][-1]["kind"], "start")

    def test_only_structured_trusted_events(self):
        item = dict(_UID="0", SYSLOG_IDENTIFIER="medai-gpu-task", __REALTIME_TIMESTAMP="45000000",
                    MESSAGE="scj kill pid=17 uid=1000006 gpu=1,3")
        self.assertEqual(monitor.parse_event(item), dict(at=45, kind="kill", pid=17, uid=1000006, cards="1,3"))
        self.assertIsNone(monitor.parse_event(item, "ddf"))
        second = dict(item, MESSAGE=item["MESSAGE"].replace("scj", "ddf"))
        self.assertIsNone(monitor.parse_event(second, "scj"))
        self.assertEqual(monitor.parse_event(second, "ddf")["kind"], "kill")
        self.assertIsNone(monitor.parse_event(dict(item, _UID="1001")))
        self.assertIsNone(monitor.parse_event(dict(item, MESSAGE=item["MESSAGE"]+" extra")))
        item.update(SYSLOG_IDENTIFIER="sshd", MESSAGE="Accepted publickey for scj from 2001:db8::1 port 22 ssh2 details")
        self.assertEqual(monitor.parse_event(item), dict(at=45, kind="login", ip="2001:db8::1"))
        self.assertIsNone(monitor.parse_event(dict(item, MESSAGE=item["MESSAGE"].replace("scj", "other"))))


if __name__ == "__main__":
    unittest.main()
