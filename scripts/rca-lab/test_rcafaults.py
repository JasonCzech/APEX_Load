"""Unit tests of the faults, their probes and their journal, on a lab that is not there."""
import re
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import rcafaults
from rcafaults import FAULTS
from rcalab import REPO, Lab, LabError

NETEM_SHOWN = """qdisc prio 1: root refcnt 2 bands 4 priomap 1 2 2 2 1 2 0 0 1 1 1 1 1 1 1 1
 Sent 9000 bytes 90 pkt (dropped 2, overlimits 0 requeues 0)
qdisc netem 40: parent 1:4 limit 1000 delay 50ms loss 5%
 Sent 4000 bytes 40 pkt (dropped 2, overlimits 0 requeues 0)
"""
LAG_SHOWN = """
GROUP           TOPIC           PARTITION  CURRENT-OFFSET  LOG-END-OFFSET  LAG             CONSUMER-ID     HOST            CLIENT-ID
fulfilment      fulfilments     0          120             129             9               kgo-1           /10.0.0.9       kgo
"""


class FakeLab(Lab):
    """A lab whose system does what its settings say, as its probes would see it."""

    def __init__(self, state):
        super().__init__(state)
        self._ownership = {"run_id": "0123456789ab"}
        self.set, self.netem, self.uid, self.cold = {}, False, 1, 0
        self.broken, self.deaf = set(), False
        self.counts, self.gc, self.usage = {"gateway": 0.0, "service": 0.0}, 0.0, 0

    def value(self, name):
        return self.set.get(name, 0)

    def admin(self, app, *args):
        if app in self.broken:
            raise LabError(app + " is broken")
        if args[0] == "set" and not self.deaf:
            for arg in args[1:]:
                name, _, value = arg.partition("=")
                self.set[name] = int(value)
        return dict(self.set) if args[0] == "get" else {}

    def pod(self, app):
        return {"metadata": {"name": app + "-1", "uid": str(self.uid)}}

    def pid(self, app):
        return 42

    def psql(self, sql):
        return str((2 if self.value("pool_max") else 9) if "count(*) FROM pg_stat_activity WHERE" in sql else int(self.value("lock_hold_ms") > 0))

    def scrape(self, app):
        self.gc += 5 if self.value("gc_churn_mib") else 0
        return f'# TYPE x counter\nhttp_requests_total{{code="200",route="catalog"}} {self.counts[app]}\ngo_cpu_classes_gc_total_cpu_seconds_total {self.gc}\n'

    def kubectl(self, *args, **_):
        if args[0] == "delete":
            self.uid, self.cold = self.uid + 1, 3
        return LAG_SHOWN if self.value("consumer_delay_ms") else LAG_SHOWN.replace("9  ", "0  ")

    def node(self, *args, **_):
        if args[-1].endswith("cpu.max"):
            return "50000 100000\n"
        if args[-1].endswith("cpu.stat"):
            self.usage += 1
            busy = self.value("cpu_workers") > 0
            return f"usage_usec {self.usage * (10 ** 9 if busy else 1)}\nnr_throttled {self.usage * busy}\n"
        if "qdisc" in args and ("add" in args or "del" in args):
            self.netem = "add" in args
        return NETEM_SHOWN if self.netem else "qdisc noqueue 0: root refcnt 2\n"

    def burst(self, method, path, requests, concurrency):
        self.cold = max(self.cold - 1, 0)
        self.counts["gateway"] += requests
        self.counts["service"] += requests * (2.3 if self.value("fail_percent") else 1)
        refused = requests // 2 if self.value("quota_rps") else 0
        wait = (10 + self.value("delay_ms") + 5 * self.value("pool_hold_ms") + self.value("lock_hold_ms") + 5 * self.value("consumer_delay_ms")
                + 60 * self.netem + 400 * (self.cold > 0))
        return {"statuses": {"200": requests - refused, **({"429": refused} if refused else {})}, "median_ms": float(wait),
                "mean_bytes": 1024 * (self.value("payload_kib") or 2)}


class FaultsTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.lab = FakeLab(Path(directory.name))
        clock = iter(range(0, 10 ** 9, 5))
        for patch in (mock.patch("rcafaults.time.sleep"), mock.patch("rcafaults.time.monotonic", lambda: next(clock))):
            patch.start()
            self.addCleanup(patch.stop)

    def test_every_fault_shows_and_clears_three_times(self):
        said = []
        self.assertEqual(rcafaults.cycle(self.lab, list(FAULTS), 3, said.append), [], said)
        journal = self.lab.journal()
        self.assertEqual(len(journal), 3 * len(FAULTS))
        self.assertEqual(len({f["id"] for f in journal}), len(journal))
        for fault in journal:
            self.assertTrue(fault["verified"] and fault["clear_verified"], fault)
            self.assertLessEqual(fault["applied_at"], fault["cleared_at"])
            self.assertEqual(set(fault["evidence"]), {"before", "during", "after"})
        self.assertFalse(any(self.lab.set.values()) or self.lab.netem)

    def test_a_fault_that_does_not_show_is_no_label(self):
        self.lab.deaf = True
        with self.assertRaisesRegex(LabError, "did not show"):
            rcafaults.apply(self.lab, "downstream", [])
        fault, = self.lab.journal()
        self.assertFalse(fault["verified"])
        self.assertIsNotNone(fault["cleared_at"])

    def test_half_a_fault_is_taken_out_or_stays_open(self):
        # The service takes its half and the gateway does not answer, then or later.
        self.lab.broken = {"gateway"}
        with self.assertRaisesRegex(LabError, "gateway is broken"):
            rcafaults.apply(self.lab, "retry_storm", [])
        fault, = self.lab.journal()
        self.assertIsNone(fault["cleared_at"])
        self.assertEqual(fault["error"], "gateway is broken")
        self.assertEqual(self.lab.value("fail_percent"), 0)
        self.lab.broken = set()
        self.assertTrue(rcafaults.clear(self.lab, fault)["clear_verified"])
        self.assertEqual(rcafaults.open_faults(self.lab), [])

    def test_one_fault_at_a_time_unless_asked(self):
        rcafaults.apply(self.lab, "payload", [])
        for kind, others in (("downstream", False), ("payload", True), ("restart", True), ("healthy", True)):
            with self.subTest(kind=kind), self.assertRaises(LabError):
                rcafaults.apply(self.lab, kind, [], others)
        rcafaults.apply(self.lab, "consumer_lag", [], True)
        self.assertEqual([f["kind"] for f in rcafaults.open_faults(self.lab)], ["payload", "consumer_lag"])

    def test_a_system_that_is_not_well_gets_no_fault(self):
        self.lab.set["delay_ms"] = 0
        self.lab.set["quota_rps"] = 5
        with self.assertRaisesRegex(LabError, "not well"):
            rcafaults.apply(self.lab, "downstream", [])
        with self.assertRaisesRegex(LabError, "did not show"):
            rcafaults.apply(self.lab, "healthy", [])
        self.assertEqual([f["kind"] for f in self.lab.journal()], ["healthy"])

    def test_parameters(self):
        self.assertEqual(rcafaults.parameters("pool", ["pool_max=1"]), {"pool_max": 1, "pool_hold_ms": 200})
        for bad in ("pool_max=0", "pool_max=-1", "pool_max", "delay_ms=5", "pool_max=1;id"):
            with self.subTest(bad=bad), self.assertRaises(LabError):
                rcafaults.parameters("pool", [bad])

    def test_a_probe_that_reads_nothing_says_so(self):
        with mock.patch.object(FakeLab, "scrape", lambda *_: "other 1\n"), self.assertRaisesRegex(LabError, "not exposed"):
            rcafaults.collector(self.lab, {})
        with mock.patch.object(FakeLab, "kubectl", lambda *_, **__: ""), self.assertRaisesRegex(LabError, "does not describe"):
            rcafaults.lag(self.lab, {})


class AgreementTest(unittest.TestCase):
    """What this side says of the binary and of the engine is what they say."""

    def test_settings_are_the_binarys(self):
        source = (REPO / "cmd/apexrca-sut/faults.go").read_text()
        names = dict(re.findall(r'^\t(\w+)\s+= "(\w+)"', source, re.M))
        table = re.search(r"var roleSettings = .*?\n}\n", source, re.S)[0]
        roles = {role.lower(): {names[n]: limit for n, limit in re.findall(r"(\w+): (\w+)", body)} for role, body in re.findall(r"\trole(\w+):\s+{(.*?)},\n", table)}
        used = {}
        for kind, fault in FAULTS.items():
            for app, settings in fault.settings.items():
                for name in settings:
                    self.assertNotIn((app, name), used, "two faults share a setting")
                    used[app, name] = kind
                    limit = roles[app][name]
                    self.assertLessEqual(fault.params[name], int(limit) if limit.isdigit() else 20)
        self.assertEqual(set(used), {(app, name) for app, settings in roles.items() for name in settings})

    def test_expected_signatures_are_the_engines(self):
        known = set()
        for path in (REPO / "pkg/rca/signatures").glob("*.go"):
            known |= set(re.findall(r'^\tName:\s+"(\w+)"', path.read_text(), re.M))
        expected = {signature for fault in FAULTS.values() for signature in fault.expected}
        self.assertTrue(expected and expected <= known, expected - known)

    def test_enough_classes_for_the_corpus(self):
        least = int(re.search(r"MinFaultClasses\s+= (\d+)", (REPO / "pkg/rca/eval.go").read_text())[1])
        self.assertGreaterEqual(len([f for f in FAULTS.values() if f.expected]), least)


if __name__ == "__main__":
    unittest.main()
