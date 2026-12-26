"""Unit tests of the faults, their probes and their journal, on a lab that is not there."""
import json
import re
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import rcafaults
from rcafaults import FAULTS
from rcalab import HERE, REPO, Lab, LabError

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
        self.bursting = True
        self.broken, self.deaf = set(), False
        self.restarts, self.sick, self.slow = {}, 0, 0
        self.saturated, self.unfelt, self.lossless, self.skew_ms = False, False, False, 0
        self.quota, self.generator_starts, self.idle, self.generator_ticks = 0, 1, False, 0
        # What the run sends beside the probes, in requests between two looks, and what came of it.
        self.run, self.refused, self.waited = 200, 0.0, 0.0
        self.counts, self.gc, self.usage = {"gateway": 0.0, "service": 0.0}, 0.0, 0

    def generator(self):
        return {"id": "c" * 64, "started_at": str(self.generator_starts), "quota_us": self.quota}

    def generator_cpu(self, container):
        # Reads are 5 seconds apart on the tests' clock: 0.2 of a CPU, or what it may have.
        assert container == "c" * 64
        self.generator_ticks += 1
        cores = 0.001 if self.idle else 0.2
        return {"usage_usec": round(self.generator_ticks * 5e6 * min(cores, self.quota / 100000 or cores)),
                **({"nr_periods": self.generator_ticks * 50, "nr_throttled": self.generator_ticks * 40} if self.quota else {})}

    def limit_generator(self, container, quota_us):
        assert container == "c" * 64
        if "generator" in self.broken:
            raise LabError("generator is broken")
        self.quota = quota_us if not self.deaf else self.quota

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

    def crash(self, app):
        """The app's container is replaced, and its settings start over."""
        self.restarts[app] = self.restarts.get(app, 0) + 1
        for name in {n for fault in FAULTS.values() for n in fault.settings.get(app, ())}:
            self.set[name] = 0

    def containers(self):
        return {app: [f"{app}-{self.uid if app == 'service' else 1}-{self.restarts.get(app, 0)}"] for app in ("gateway", "service", "consumer", "exporter")}

    def pod(self, app):
        return {"metadata": {"name": app + "-1", "uid": str(self.uid)}}

    def pid(self, app):
        return 42

    def psql(self, sql):
        return str((2 if self.value("pool_max") else 9) if "count(*) FROM pg_stat_activity WHERE" in sql else int(self.value("lock_hold_ms") > 0))

    def scrape(self, app):
        self.gc += 5 if self.value("gc_churn_mib") else 0
        self.waited += self.run / 10 if self.value("pool_max") else 0
        if app == "gateway" and self.value("quota_rps"):
            self.counts["gateway"] += self.run
            self.counts["service"] += self.run * (2.3 if self.value("fail_percent") else 1)
            self.refused += max(self.run - 20 * self.value("quota_rps"), 0)
        return f'# TYPE x counter\nhttp_requests_total{{code="200",route="catalog"}} {self.counts[app]}\ngo_cpu_classes_gc_total_cpu_seconds_total {self.gc}\n' \
               f'gateway_rate_limit_rejections_total {self.refused}\ndb_pool_wait_seconds_total {self.waited}\n'

    def kubectl(self, *args, **_):
        if args[0] == "delete":
            self.uid, self.cold = self.uid + 1, 3
        return LAG_SHOWN if self.value("consumer_delay_ms") and (self.run or self.bursting) else LAG_SHOWN.replace("9  ", "0  ")

    def clock_skew_ms(self):
        return self.skew_ms

    def node(self, *args, **_):
        if args[-1].endswith("cpu.max"):
            return "50000 100000\n"
        if args[-1].endswith("cpu.stat"):
            self.usage += 1
            busy = self.value("cpu_workers") > 0
            return f"usage_usec {self.usage * (10 ** 9 if busy else 1)}\nnr_throttled {self.usage * busy}\n"
        if "qdisc" in args and ("add" in args or "del" in args):
            self.netem = "add" in args
        return (NETEM_SHOWN.replace("dropped 2", "dropped 0") if self.lossless else NETEM_SHOWN) if self.netem else "qdisc noqueue 0: root refcnt 2\n"

    def burst(self, method, path, requests, concurrency):
        self.cold = max(self.cold - 1, 0)
        if self.saturated and (any(self.set.values()) or self.netem):
            return {"statuses": {"504": requests}, "median_ms": None, "mean_bytes": None}
        self.counts["gateway"] += requests
        self.counts["service"] += requests * (2.3 if self.value("fail_percent") else 1)
        refused = requests // 2 if self.value("quota_rps") else 0
        # So many bursts in which an unplanned problem fails half of the rest.
        failed, self.sick = (requests - refused) // 2 if self.sick else 0, max(self.sick - 1, 0)
        wait = (10 + self.value("delay_ms") + 5 * self.value("pool_hold_ms") + self.value("lock_hold_ms") + 5 * self.value("consumer_delay_ms")
                + 60 * self.netem + 400 * (self.cold > 0) + self.slow
                + sum(30 for name in ("cpu_workers", "gc_churn_mib", "fail_percent", "payload_kib") if self.value(name) and not self.unfelt))
        return {"statuses": {"200": requests - refused - failed, **({"429": refused} if refused else {}), **({"502": failed} if failed else {})}, "median_ms": float(wait),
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
            self.assertEqual(set(fault["evidence"]), {"before", "during", "containers", "after"} | ({"until"} if fault["kind"] != "healthy" else set()))
        self.assertFalse(any(self.lab.set.values()) or self.lab.netem)

    def test_a_fault_that_does_not_show_is_no_label(self):
        self.lab.deaf = True
        with self.assertRaisesRegex(LabError, "did not show"):
            rcafaults.apply(self.lab, "downstream", [])
        fault, = self.lab.journal()
        self.assertFalse(fault["verified"])
        self.assertIsNotNone(fault["cleared_at"])

    def test_a_fault_no_client_feels_is_no_label(self):
        # An analysis that names no cause of nothing is right.
        for kind in ("cpu", "gc", "retry_storm", "payload"):
            with self.subTest(kind=kind):
                self.setUp()
                self.lab.unfelt = True
                with self.assertRaisesRegex(LabError, "did not show"):
                    rcafaults.apply(self.lab, kind, [])
                self.assertFalse(self.lab.journal()[0]["verified"] or any(self.lab.set.values()))
        # Failures are felt, however fast they are.
        before = {"statuses": {"200": 9, "503": 1}, "median_ms": 10.0}
        for statuses, now, felt in (({"200": 10}, 25.0, False), ({"200": 10}, 30.0, True), ({"200": 8, "503": 2}, 10.0, True), ({"0": 10}, None, True)):
            with self.subTest(statuses=statuses, now=now):
                self.assertEqual(rcafaults.felt(before, {"statuses": statuses, "median_ms": now}), felt)

    def test_network_loss_needs_a_lost_packet(self):
        self.lab.lossless = True
        with self.assertRaisesRegex(LabError, "did not show"):
            rcafaults.apply(self.lab, "network_db", [])

    def test_the_collectors_probe_says_what_the_cpu_limit_did(self):
        during = rcafaults.apply(self.lab, "gc", [])["evidence"]["during"]
        self.assertLessEqual({"gc_cpu_cores", "cpu_of_limit", "throttled_periods", "median_ms"}, set(during))

    def test_clocks_that_part_make_no_label(self):
        for skew in (-1500, 1500):
            with self.subTest(skew=skew):
                self.setUp()
                self.lab.skew_ms = skew
                with self.assertRaisesRegex(LabError, "clock"):
                    rcafaults.apply(self.lab, "downstream", [])
                self.assertEqual(self.lab.journal(), [])
                self.lab.skew_ms = 40
                entry = rcafaults.apply(self.lab, "downstream", [])
                self.lab.skew_ms = skew
                rcafaults.clear(self.lab, entry)
                saved, = self.lab.journal()
                self.assertEqual((saved["verified"], saved["clear_verified"], saved["clock_skew_ms"]), (False, True, [40]))
                self.assertIn("clock", saved["error"])
        self.setUp()
        self.lab.skew_ms = 40
        entry = rcafaults.clear(self.lab, rcafaults.apply(self.lab, "downstream", []))
        self.assertEqual((entry["verified"], entry["clock_skew_ms"]), (True, [40, 40]))

    def test_the_journal_says_what_a_fault_brings_about(self):
        for kind, consequence, app in (("consumer_lag", "retries", "gateway"), ("lock", "pool_exhaustion", "service"), ("restart", "retries", "gateway"),
                                       ("gc", "resource_pressure", "service"), ("pool", "retries", "gateway")):
            with self.subTest(kind=kind):
                self.setUp()
                self.assertIn({"signature": consequence, "target_entity": f"workload:rca-lab/{app}"}, rcafaults.apply(self.lab, kind, [])["expected_consequences"])

    def test_an_unfelt_fault_is_one_no_client_notices(self):
        with self.assertRaisesRegex(LabError, "noticed by a client"):
            rcafaults.apply(self.lab, "payload", [], unfelt=True)
        fault, = self.lab.journal()
        self.assertEqual((fault["verified"], fault["unfelt"], self.lab.value("payload_kib")), (False, True, 0))
        self.assertIn("noticed", fault["error"])
        self.setUp()
        self.lab.unfelt = True
        entry = rcafaults.apply(self.lab, "payload", [], unfelt=True)
        self.assertEqual((entry["verified"], entry["unfelt"]), (True, True))

    def test_a_run_that_does_not_meet_a_fault_is_no_label(self):
        # The probes' own bursts showed each of them all the same.
        for kind, met in (("rate_limit", 1000), ("pool", 200), ("consumer_lag", 200)):
            for run in (met, 0):
                with self.subTest(kind=kind, run=run):
                    self.setUp()
                    self.lab.run = run
                    entry = rcafaults.apply(self.lab, kind, [])
                    self.assertTrue(entry["verified"])
                    self.lab.bursting = False
                    self.assertEqual(rcafaults.meets_run(self.lab, entry), run > 0, entry)
                    saved, = self.lab.journal()
                    self.assertEqual((saved["verified"], "in_run" in saved["evidence"], "error" in saved), (run > 0, True, not run))
        # A run under the quota is refused nothing, however many requests it makes.
        self.setUp()
        self.lab.run = 20 * 20
        self.assertFalse(rcafaults.meets_run(self.lab, rcafaults.apply(self.lab, "rate_limit", [])))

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
        # Nor is it a control, or a system for the faults that no client's answer verifies.
        for kind in ("healthy", "cpu", "gc"):
            with self.subTest(kind=kind), self.assertRaisesRegex(LabError, "not well"):
                rcafaults.apply(self.lab, kind, [])
        self.assertEqual(self.lab.journal(), [])

    def test_a_control_is_well_at_every_look(self):
        def before(lab, **state):
            vars(lab).update(state)
            return rcafaults.apply(lab, "healthy", [])
        for name, trouble in (("failing before", {"sick": 1}), ("slow before", {"slow": 200})):
            with self.subTest(name), self.assertRaisesRegex(LabError, "not well"):
                self.setUp()
                before(self.lab, **trouble)
        for name, trouble in (("failing once", {"sick": 1}), ("slower", {"slow": 120}), ("a restart", {"restarts": {"consumer": 1}}), ("nothing", {})):
            with self.subTest(name):
                self.setUp()
                entry = rcafaults.apply(self.lab, "healthy", [])
                vars(self.lab).update(trouble)
                self.assertEqual(rcafaults.clear(self.lab, entry)["clear_verified"], name == "nothing")
        self.setUp()
        measure = FakeLab.burst
        with mock.patch.object(FakeLab, "burst", lambda lab, *a: (measure(lab, *a), vars(lab).update(sick=int(lab.counts["gateway"] == 20)))[0]), \
             self.assertRaisesRegex(LabError, "did not show"):
            before(self.lab)

    def test_a_fault_lasts_until_it_is_taken_out(self):
        for kind, app, held in (("downstream", None, True), ("downstream", "service", False), ("rate_limit", "gateway", False), ("restart", None, True),
                                ("restart", "service", False), ("network_db", "service", False), ("cpu", "gateway", False)):
            with self.subTest(kind=kind, app=app):
                self.setUp()
                entry = rcafaults.apply(self.lab, kind, [])
                if app:
                    self.lab.crash(app)
                rcafaults.clear(self.lab, entry)
                saved, = self.lab.journal()
                self.assertEqual((saved["verified"], saved["clear_verified"], "error" in saved), (held, True, not held))
        # Its cause decides, for every kind, whatever clients see by then.
        for kind in (kind for kind in FAULTS if kind not in rcafaults.ALONE):
            settings = [name for names in FAULTS[kind].settings.values() for name in names]
            for name, state, held in (("no request is answered any more", {"saturated": True}, True),
                                      ("the system was slower before it, and no longer is", {"slow": 0}, True),
                                      *((setting + " is off", {"set": {setting: 0}}, False) for setting in settings),
                                      *((setting + " is another", {"set": {setting: 1}}, False) for setting in settings),
                                      *([("the delay is off", {"netem": False}, False)] if kind == "network_db" else [])):
                with self.subTest(kind=kind, name=name):
                    self.setUp()
                    self.lab.slow = 390 if "slow" in state else 0
                    entry = rcafaults.apply(self.lab, kind, [])
                    vars(self.lab).update({**state, "set": {**self.lab.set, **state.get("set", {})}})
                    rcafaults.clear(self.lab, entry)
                    self.assertEqual((entry["verified"], entry["clear_verified"]), (held, True), entry)
        # A look that fails says neither; one that keeps failing cannot vouch for the fault.
        for failures, held in ((2, True), (10 ** 6, False)):
            with self.subTest(failures=failures):
                self.setUp()
                entry, admin, left = rcafaults.apply(self.lab, "downstream", []), FakeLab.admin, iter(range(failures))

                def flaky(lab, app, *args):
                    if args[0] == "get" and next(left, None) is not None:
                        raise LabError("no answer")
                    return admin(lab, app, *args)
                with mock.patch.object(FakeLab, "admin", flaky):
                    self.assertEqual(rcafaults.clear(self.lab, entry)["verified"], held)
        # A planned restart is no surprise to the faults that were there before it.
        self.setUp()
        first = rcafaults.apply(self.lab, "rate_limit", [])
        second = rcafaults.apply(self.lab, "restart", [], True)
        self.assertTrue(rcafaults.clear(self.lab, second)["verified"] and rcafaults.clear(self.lab, first)["verified"])

    def test_a_restart_is_over_when_the_service_is_as_fast_as_before(self):
        entry = rcafaults.apply(self.lab, "restart", [])
        self.lab.cold, burst, left = 0, FakeLab.burst, iter((90, 60, 30, 10))

        def warming(lab, *args):
            lab.slow = next(left)
            return burst(lab, *args)
        with mock.patch.object(FakeLab, "burst", warming):
            rcafaults.clear(self.lab, entry)
        self.assertTrue(entry["verified"] and entry["clear_verified"], entry)
        self.assertEqual(entry["evidence"]["after"]["median_ms"], 20)

    def test_a_generator_short_of_cpu_is_a_control(self):
        entry = rcafaults.apply(self.lab, "generator", [])
        during = entry["evidence"]["during"]
        self.assertEqual((entry["target"], entry["expected_signatures"]), ("generator", ["load_generator"]))
        self.assertEqual((self.lab.quota, during["throttled_share"], during["cpu_cores"]), (10000, 0.8, 0.1))
        # The system is well, and nothing else may be put into it.
        self.assertFalse(any(self.lab.set.values()) or self.lab.netem)
        with self.assertRaisesRegex(LabError, "already in force"):
            rcafaults.apply(self.lab, "cpu", [], True)
        rcafaults.clear(self.lab, entry)
        self.assertTrue(entry["verified"] and entry["clear_verified"], entry)
        self.assertEqual((self.lab.quota, entry["evidence"]["after"]["throttled_share"]), (0, 0.0))
        rcafaults.apply(self.lab, "cpu", [])
        with self.assertRaisesRegex(LabError, "already in force"):
            rcafaults.apply(self.lab, "generator", [], True)

    def test_a_generator_fault_that_is_no_label(self):
        # Nothing to limit, a limit that is not the lab's, or one that takes no hold.
        for state, message in (({"idle": True}, "too little"), ({"quota": 5000}, "CPU limit already|not well"), ({"deaf": True}, "did not show")):
            with self.subTest(message=message):
                self.setUp()
                vars(self.lab).update(state)
                with self.assertRaisesRegex(LabError, message):
                    rcafaults.apply(self.lab, "generator", [])
                self.assertEqual(self.lab.quota, state.get("quota", 0))
                self.assertFalse(any(f["verified"] for f in self.lab.journal()))
        # A system that slowed down as well is no control.
        self.setUp()
        limit = FakeLab.limit_generator
        with mock.patch.object(FakeLab, "limit_generator", lambda lab, *a: (limit(lab, *a), vars(lab).update(slow=200))), self.assertRaisesRegex(LabError, "did not show"):
            rcafaults.apply(self.lab, "generator", [])
        self.assertEqual(self.lab.quota, 0)
        # Its container was started again, or somebody changed the limit.
        for state in ({"generator_starts": 2}, {"quota": 0}, {"quota": 50000}):
            with self.subTest(state=state):
                self.setUp()
                entry = rcafaults.apply(self.lab, "generator", [])
                vars(self.lab).update(state)
                rcafaults.clear(self.lab, entry)
                self.assertEqual((entry["verified"], entry["clear_verified"], self.lab.quota), (False, True, 0))
        # A limit that cannot be lifted stays open in the journal.
        self.setUp()
        entry = rcafaults.apply(self.lab, "generator", [])
        self.lab.broken = {"generator"}
        with self.assertRaisesRegex(LabError, "generator is broken"):
            rcafaults.clear(self.lab, entry)
        self.assertEqual([f["kind"] for f in rcafaults.open_faults(self.lab)], ["generator"])

    def test_every_pair_of_faults_clears_in_either_order(self):
        kinds = [kind for kind in FAULTS if kind not in (*rcafaults.ALONE, "restart")]
        for one in kinds:
            for other in kinds:
                if one == other:
                    continue
                with self.subTest(one=one, other=other):
                    self.setUp()
                    entries = [rcafaults.apply(self.lab, one, []), rcafaults.apply(self.lab, other, [], True)]
                    for entry in reversed(entries):
                        rcafaults.clear(self.lab, entry)
                        self.assertTrue(entry["verified"] and entry["clear_verified"], entry)

    def test_a_fault_put_into_a_cold_service_outlasts_its_warm_up(self):
        for kind in (kind for kind in FAULTS if kind not in (*rcafaults.ALONE, "restart")):
            with self.subTest(kind=kind):
                self.setUp()
                entries = [rcafaults.apply(self.lab, "restart", [])]
                self.lab.cold = 99
                entries.append(rcafaults.apply(self.lab, kind, [], True))
                self.lab.cold = 0
                for entry in reversed(entries):
                    rcafaults.clear(self.lab, entry)
                    self.assertTrue(entry["verified"] and entry["clear_verified"], entry)

    def test_how_well_clients_are_answered(self):
        quota, storm = {"kind": "rate_limit"}, {"kind": "retry_storm"}
        for statuses, before, others, well in (
                ({"200": 5}, {"200": 5}, [], True),
                ({"200": 5, "429": 5}, {"200": 5}, [], False),
                ({"200": 5, "429": 5}, {"200": 5, "429": 5}, [], False),
                ({"200": 5, "429": 5}, {"200": 5}, [quota], True),
                ({"200": 5, "503": 1}, {"200": 5}, [storm], True),
                ({"200": 5, "502": 1}, {"200": 5}, [quota, storm], False),
                ({"200": 5, "502": 1}, {"200": 5, "502": 1}, [quota], True),
                ({"429": 5}, {"200": 5}, [quota], False),
                ({"0": 5}, {"200": 5}, [quota], False)):
            with self.subTest(statuses=statuses, others=others):
                self.assertEqual(rcafaults.answering({"statuses": statuses}, {"statuses": before}, others), well)

    def test_parameters(self):
        self.assertEqual(rcafaults.parameters("pool", ["pool_max=1"]), {"pool_max": 1, "pool_hold_ms": 200})
        for bad in ("pool_max=0", "pool_max=-1", "pool_max", "delay_ms=5", "pool_max=1;id"):
            with self.subTest(bad=bad), self.assertRaises(LabError):
                rcafaults.parameters("pool", [bad])
        with self.assertRaisesRegex(LabError, "under 100"):
            rcafaults.parameters("generator", ["cpu_percent_of_used=100"])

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
        brought = {kind: {signature for signature, _ in fault.consequences} for kind, fault in FAULTS.items()}
        expected = {signature for kind, fault in FAULTS.items() for signature in (*fault.expected, *brought[kind])}
        self.assertFalse([kind for kind, fault in FAULTS.items() if set(fault.expected) & brought[kind]])
        self.assertTrue(expected and expected <= known, expected - known)

    def test_a_fault_moves_a_metric_the_way_its_signature_takes(self):
        # What each fault does to the lab's monitor queries, by their kind. The others show
        # in what the run itself measures.
        moves = {"cpu": {"cpu": "Increase", "cpu_throttle": "Increase"}, "gc": {"gc": "Increase", "memory": "Increase"}, "pool": {"pool": "Increase"},
                 "lock": {"db_wait": "Increase"}, "restart": {"scaling": "Increase", "replicas_ready": "Decrease"}, "consumer_lag": {"consumer_lag": "Increase"},
                 "rate_limit": {"rate_limit": "Increase"}, "retry_storm": {"retries": "Increase"}, "network_db": {"net_loss": "Increase"}}
        self.assertEqual(set(FAULTS) - set(moves), {"downstream", "payload", "generator", "healthy"})
        sources = "\n".join(path.read_text() for path in (REPO / "pkg/rca/signatures").glob("*.go") if not path.name.endswith("_test.go"))
        kinds = dict(re.findall(r'^\t(Kind\w+)\s*= "(\w+)"', sources, re.M))
        takes = {name: [(kinds[kind], way) for kind, way in re.findall(r'\{(Kind\w+), ("|\w+)', body)]
                 for name, body in re.findall(r'^\tName:\s+"(\w+)".*?^\tIndicators:\s+\[\]Indicator\{(.*?)\},\n', sources, re.M | re.S)}
        queried = {query["kind"] for query in json.loads((HERE / "queries.json").read_text())}
        for kind, moved in moves.items():
            self.assertLessEqual(set(moved), queried)
            for signature in FAULTS[kind].expected:
                with self.subTest(kind=kind, signature=signature):
                    self.assertTrue([1 for shown, way in takes[signature] if shown in moved and way in ('"', moved[shown])], takes[signature])

    def test_enough_classes_for_the_corpus(self):
        least = int(re.search(r"MinFaultClasses\s+= (\d+)", (REPO / "pkg/rca/eval.go").read_text())[1])
        self.assertGreaterEqual(len([f for f in FAULTS.values() if f.expected]), least)


if __name__ == "__main__":
    unittest.main()
