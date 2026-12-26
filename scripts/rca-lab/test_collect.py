"""Unit tests of the trial collector, on a lab, a controller and an apexctl that are not there."""
import http.server
import json
import re
import subprocess
import tempfile
import threading
import unittest
from pathlib import Path
from unittest import mock

import collect
import rcafaults
import test_rcafaults
from rcalab import HERE, REPO, LabError

PHASES = {"warm_up": 120, "steady": 360, "fault": 240, "recovery": 120}


class Clock:
    now = 0.0

    def sleep(self, seconds):
        self.now += seconds

    def monotonic(self):
        self.now += 0.01
        return self.now


class FakeController:
    """Runs that come up after 20 seconds and end after their duration, unless told otherwise."""

    api = "http://127.0.0.1:1"

    def __init__(self, clock):
        self.clock, self.runs, self.calls, self.duration, self.end = clock, {}, [], 1200, "COMPLETE"
        self.crash_on = None

    def happened(self, what, run_id):
        self.calls.append((what, run_id))
        if self.crash_on == what:
            self.crash_on = None
            raise KeyboardInterrupt

    def create(self, request):
        run_id = f"run-{len(self.runs) + 1}"
        self.runs[run_id] = {"id": run_id, "name": request["name"], "vusers": request.get("vusers"), "from": None, "ended": None}
        self.happened("create", run_id)
        return run_id

    def start(self, run_id):
        self.runs[run_id]["from"] = self.clock.now + 20
        self.happened("start", run_id)

    def status(self, run_id):
        run = self.runs[run_id]
        if run["ended"] or run["from"] is None:
            return run["ended"] or "QUEUED"
        if self.clock.now >= run["from"] + self.duration:
            run["ended"] = self.end
        return run["ended"] or ("RUNNING" if self.clock.now >= run["from"] else "INITIALIZING")

    def abort(self, run_id):
        self.calls.append(("abort", run_id))
        self.runs[run_id]["ended"] = "ABORTED"

    def under_way(self):
        return [{**run, "status": self.status(run_id)} for run_id, run in self.runs.items() if self.status(run_id) in collect.UNDER_WAY]


class CollectTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.corpus, self.clock = self.root / "corpus", Clock()
        self.corpus.mkdir()
        (self.corpus / "manifest.json").write_text('{"schema": "apexload.rca_eval_manifest.v2", "trials": []}')
        (self.root / "run.json").write_text('{"name": "mine", "vusers": 20, "duration": "20m"}')
        for module in ("collect", "rcafaults"):
            for name in ("sleep", "monotonic"):
                patch = mock.patch(f"{module}.time.{name}", getattr(self.clock, name))
                patch.start()
                self.addCleanup(patch.stop)
        self.lab, self.controller = test_rcafaults.FakeLab(self.root), FakeController(self.clock)
        self.plan = {"plan_sha256": "f" * 64, "gaps": [], "phases_seconds": PHASES, "attempts": 2, "discard_reasons": ["fault_unverified", "fault_not_cleared", "run_failed", "interrupted"],
                     "trials": [self.trial("pool-001", "pool", pool_hold_ms=150), self.trial("healthy-001", "healthy"), self.trial("downstream-001", "downstream")]}
        self.added, self.add_fails, self.said = [], 0, []

    @staticmethod
    def trial(trial_id, *kinds, **settings):
        return {"id": trial_id, "seed": "s/" + trial_id, "split": "held_out", "class": trial_id[:-4], "run_request": "run.json",
                "faults": [{"kind": kind, **({"set": settings} if settings else {})} for kind in kinds]}

    def apexctl(self, argv, **_):
        verb, flags = argv[3], dict(zip(argv[4::2], argv[5::2]))
        if verb == "plan":
            return subprocess.CompletedProcess(argv, 0, json.dumps(self.plan))
        if self.add_fails:
            self.add_fails -= 1
            raise LabError("apexctl rca trial add failed (2): the archive did not settle in time")
        self.assertEqual(self.controller.status(flags["--run"]), "COMPLETE")
        self.assertTrue(Path(flags["--journal"]).is_file())
        path = self.corpus / "manifest.json"
        manifest = json.loads(path.read_text())
        if flags["--trial"] not in [t["id"] for t in manifest["trials"]]:
            manifest["trials"].append({"id": flags["--trial"], "seed": "s/" + flags["--trial"], "run_id": flags["--run"]})
            path.write_text(json.dumps(manifest))
        self.added.append((flags["--trial"], flags["--run"]))
        return subprocess.CompletedProcess(argv, 0, "{}")

    def collection(self):
        return collect.Collection(self.lab, self.controller, self.root / "plan.json", self.corpus, "apexctl", self.apexctl, self.said.append)

    def recorded(self):
        return [(t["id"], t["run_id"]) for t in json.loads((self.corpus / "manifest.json").read_text())["trials"]]

    def test_a_plan_is_collected_in_its_order(self):
        self.assertEqual(self.collection().collect(), 3)
        self.assertEqual(self.recorded(), [("pool-001", "run-1"), ("healthy-001", "run-2"), ("downstream-001", "run-3")])
        self.assertEqual([f["kind"] for f in self.lab.journal()], ["pool", "healthy", "downstream"])
        self.assertEqual(self.lab.journal()[0]["parameters"], {"pool_max": 2, "pool_hold_ms": 150})
        self.assertEqual(self.controller.runs["run-1"]["vusers"], 20)
        self.assertEqual(self.controller.runs["run-1"]["name"], "rca-trial s/pool-001 attempt 1")
        self.assertFalse((self.corpus / "discards.jsonl").exists() or (self.root / "collection.json").exists())
        # Nothing is left, so nothing is run.
        self.assertEqual(self.collection().collect(), 0)
        self.assertEqual(len(self.controller.runs), 3)

    def test_phases_have_their_length(self):
        at = {}
        measure, put_in, clear = rcafaults.FAULTS["pool"].measure, rcafaults.put_in, rcafaults.clear

        def slow_probe(*args):
            seen = measure(*args)
            self.clock.now += 0 if "probed" in at else 30
            at.setdefault("probed", self.clock.now)
            return seen
        with mock.patch.dict(rcafaults.FAULTS, pool=rcafaults.dataclasses.replace(rcafaults.FAULTS["pool"], measure=slow_probe)), \
             mock.patch("rcafaults.put_in", lambda *a: at.setdefault("put_in", self.clock.now) and put_in(*a)), \
             mock.patch("rcafaults.clear", lambda *a: at.setdefault("clear", self.clock.now) and clear(*a)):
            self.collection().collect(1)
        up = self.controller.runs["run-1"]["from"]
        self.assertAlmostEqual(at["probed"] - up, 480 - collect.QUIET + 30, delta=10)
        # What the probe before it did has passed by then, and the fault's time is its own.
        self.assertAlmostEqual(at["put_in"] - at["probed"], collect.QUIET, delta=5)
        self.assertAlmostEqual(at["clear"] - at["put_in"], 240, delta=5)

    def test_what_a_plan_cannot_be_scored_on_is_said(self):
        self.plan["gaps"] = ["no missing_evidence trials"]
        self.collection()
        self.assertEqual(self.said, ["with all of the plan's trials the corpus is not ready: no missing_evidence trials"])

    def test_a_fault_that_is_to_be_unfelt_is_verified_without_a_client(self):
        self.lab.unfelt = True
        beside = self.trial("beside-001", "payload", "downstream")
        self.plan["trials"] = [beside]
        with self.assertRaisesRegex(LabError, "discarded 2 times"):
            self.collection().collect()
        beside["faults"][0]["unfelt"] = True
        for noticed in (True, False):
            self.setUp()
            self.lab.unfelt = not noticed
            self.plan["trials"] = [beside]
            if noticed:
                with self.assertRaisesRegex(LabError, "discarded 2 times"):
                    self.collection().collect()
                self.assertIn("noticed", self.collection().discards()[0]["detail"])
        self.lab.unfelt = True
        self.plan["trials"] = [beside]
        self.collection().collect()
        self.assertEqual([t for t, _ in self.recorded()], ["beside-001"])

    def test_limit(self):
        self.assertEqual(self.collection().collect(1), 1)
        self.assertEqual(self.collection().collect(1), 1)
        self.assertEqual([t for t, _ in self.recorded()], ["pool-001", "healthy-001"])

    def test_several_faults_overlap(self):
        self.plan["trials"] = [self.trial("both-001", "pool", "consumer_lag")]
        self.collection().collect()
        first, second = self.lab.journal()
        self.assertLessEqual(second["applied_at"], first["cleared_at"])
        self.assertTrue(first["clear_verified"] and second["clear_verified"])

    def test_a_fault_that_does_not_show_is_discarded_and_tried_again(self):
        self.lab.deaf = True
        with self.assertRaisesRegex(LabError, "discarded 2 times"):
            self.collection().collect()
        lines = self.collection().discards()
        self.assertEqual([(d["trial"], d["class"], d["attempt"], d["reason"], d["run_id"]) for d in lines],
                         [("pool-001", "pool", 1, "fault_unverified", "run-1"), ("pool-001", "pool", 2, "fault_unverified", "run-2")])
        self.assertIn("did not show", lines[0]["detail"])
        self.assertEqual((self.recorded(), self.controller.under_way(), rcafaults.open_faults(self.lab)), ([], [], []))

    def test_a_fault_that_went_away_is_no_label(self):
        stay = collect.Collection.stay

        def crash(collection, run_id, seconds, during):
            stay(collection, run_id, seconds, during)
            if during == "with the fault in force" and seconds > collect.QUIET and run_id == "run-1":
                self.lab.crash("service")
        with mock.patch.object(collect.Collection, "stay", crash):
            self.collection().collect(1)
        line, = self.collection().discards()
        self.assertEqual((line["reason"], self.recorded()), ("fault_unverified", [("pool-001", "run-2")]))
        self.assertIn("before it was taken out", line["detail"])

    def test_a_restart_ends_when_the_service_is_warm(self):
        self.plan["trials"] = [self.trial("restart-001", "restart")]
        at = {}
        look = rcafaults.look_until
        with mock.patch("rcafaults.look_until", lambda *a, **k: (look(*a, **k), at.update({len(at): self.clock.now}))[0]):
            self.collection().collect()
        fault, = self.lab.journal()
        self.assertTrue(fault["verified"] and fault["clear_verified"])
        self.assertLess(at[2] - at[0], 30)
        self.assertEqual(self.controller.runs["run-1"]["ended"], "COMPLETE")

    def test_a_run_has_to_meet_the_fault_by_itself(self):
        # A run within the quota: only the probe's burst went over it.
        self.plan["trials"] = [self.trial("rate-001", "rate_limit")]
        self.lab.run = 100
        with self.assertRaisesRegex(LabError, "discarded 2 times"):
            self.collection().collect()
        line = self.collection().discards()[0]
        self.assertEqual((line["reason"], self.recorded()), ("fault_unverified", []))
        self.assertIn("the run's own load did not meet the fault", line["detail"])
        self.assertEqual(rcafaults.open_faults(self.lab), [])
        self.setUp()
        self.plan["trials"] = [self.trial("rate-001", "rate_limit")]
        self.lab.run = 1000
        at, meets = [], rcafaults.meets_run
        with mock.patch("rcafaults.meets_run", lambda *a: (at.append(self.clock.now), meets(*a))[1]):
            self.collection().collect()
        # The probe's burst had passed by then.
        self.assertGreaterEqual(at[0] - self.controller.runs["run-1"]["from"], 480 + collect.QUIET)
        self.assertIn("in_run", self.lab.journal()[0]["evidence"])

    def test_a_controller_that_fails_blames_no_fault(self):
        # In the quiet minute before the fault, which the fault's probe has begun.
        stay, silent = collect.Collection.stay, []

        def outage(collection, run_id, seconds, during):
            if seconds == collect.QUIET and not silent:
                silent.append(1)
                raise collect.ControllerError("the controller did not answer GET /tests/run-1")
            stay(collection, run_id, seconds, during)
        with mock.patch.object(collect.Collection, "stay", outage), self.assertRaisesRegex(collect.ControllerError, "did not answer"):
            self.collection().collect()
        self.assertEqual((self.collection().discards(), self.lab.journal()), ([], []))
        self.collection().collect(1)
        self.assertEqual([d["reason"] for d in self.collection().discards()], ["interrupted"])

    def test_a_generator_is_named_before_the_first_run(self):
        self.plan["trials"] = [self.trial("pool-001", "pool"), self.trial("generator-001", "generator")]
        with mock.patch.object(test_rcafaults.FakeLab, "generator", side_effect=LabError("name the load generator's container in RCALAB_GENERATOR")):
            # The plan is checked without it, as a dry run does.
            self.assertEqual(len(self.collection().left()), 2)
            with self.assertRaisesRegex(LabError, "RCALAB_GENERATOR"):
                self.collection().collect()
            self.assertEqual(self.controller.runs, {})
            # Once none of its trials is left it is not needed.
            (self.corpus / "manifest.json").write_text('{"trials": [{"id": "generator-001", "seed": "s/generator-001"}]}')
            self.assertEqual(self.collection().collect(), 1)

    def test_faults_that_refuse_are_cleared_like_any_other(self):
        self.plan["trials"] = [self.trial("a-001", "rate_limit", "pool"), self.trial("b-001", "retry_storm", "downstream")]
        self.lab.run = 1000
        self.assertEqual(self.collection().collect(), 2)
        self.assertEqual(self.collection().discards(), [])

    def test_a_discard_names_no_directory_of_this_host(self):
        broken = f"kubectl exec failed (1): open {self.lab.state}/kubeconfig: denied; see {Path.home()}/x and {REPO}/y"
        with mock.patch("rcafaults.apply", side_effect=LabError(broken)), self.assertRaisesRegex(LabError, "discarded 2 times"):
            self.collection().collect()
        text = (self.corpus / "discards.jsonl").read_text()
        self.assertIn("open <state>/kubeconfig: denied; see ~/x and <repository>/y", text)
        for path in (self.lab.state, Path.home(), REPO):
            self.assertNotIn(str(path), text)

    def test_the_run_ends_even_if_a_fault_stays(self):
        with mock.patch.object(collect.Collection, "stay", side_effect=[None, None, KeyboardInterrupt]), mock.patch("rcafaults.take_out", side_effect=LabError("no pod")), \
             self.assertRaises(KeyboardInterrupt):
            self.collection().collect()
        self.assertEqual((len(rcafaults.open_faults(self.lab)), self.controller.under_way()), (1, []))
        self.assertIn(("abort", "run-1"), self.controller.calls)

    def test_a_run_is_labelled_by_the_plan_and_corpus_it_was_made_for(self):
        def another_plan():
            self.plan["plan_sha256"] = "e" * 64

        def another_corpus():
            self.corpus = self.root / "other"
            self.corpus.mkdir()
            (self.corpus / "manifest.json").write_text('{"trials": []}')
        for change, message in ((another_plan, "another plan"), (another_corpus, "is of the corpus")):
            with self.subTest(message):
                self.setUp()
                self.add_fails = 1
                with self.assertRaisesRegex(LabError, "did not settle"):
                    self.collection().collect()
                plan, corpus = dict(self.plan), self.corpus
                change()
                with self.assertRaisesRegex(LabError, message):
                    self.collection().collect()
                self.assertEqual((self.added, len(self.controller.runs)), ([], 1))
                self.plan, self.corpus = plan, corpus
                self.collection().collect(1)
                self.assertEqual(self.recorded()[0], ("pool-001", "run-1"))

    def test_a_run_that_fails_or_is_short_is_discarded(self):
        for change, detail in (({"end": "FAILED"}, "ended as FAILED"), ({"duration": 700}, "must cover every phase"), ({"duration": 0, "end": "FAILED"}, "did not come up")):
            with self.subTest(detail=detail):
                self.setUp()
                vars(self.controller).update(change)
                with self.assertRaisesRegex(LabError, "discarded 2 times"):
                    self.collection().collect()
                line = self.collection().discards()[-1]
                self.assertEqual(line["reason"], "run_failed")
                self.assertIn(detail, line["detail"])
                self.assertEqual((self.recorded(), rcafaults.open_faults(self.lab)), ([], []))

    def test_only_a_listed_reason_discards(self):
        self.plan["discard_reasons"], self.lab.deaf = ["run_failed"], True
        for _ in range(2):
            with self.assertRaisesRegex(LabError, "does not list"):
                self.collection().collect()
        self.assertEqual((self.collection().discards(), len(self.controller.runs)), ([], 1))
        # Once the plan lists it, that is the reason, and not that the collection stopped.
        self.plan["discard_reasons"], self.lab.deaf, self.plan["plan_sha256"] = ["fault_unverified"], False, "e" * 64
        self.collection().collect(1)
        self.assertEqual([(d["reason"], d["plan_sha256"]) for d in self.collection().discards()], [("fault_unverified", "f" * 64)])
        self.assertEqual(self.recorded(), [("pool-001", "run-2")])

    def test_an_interrupted_collection_goes_on_without_duplicates(self):
        for moment in ("create", "start"):
            with self.subTest(moment=moment):
                self.setUp()
                self.controller.crash_on = moment
                with self.assertRaises(KeyboardInterrupt):
                    self.collection().collect()
                self.assertEqual((self.controller.under_way(), self.recorded()), ([], []))
                self.assertEqual(self.collection().collect(), 3)
                self.assertEqual([d["reason"] for d in self.collection().discards()], ["interrupted"])
                self.assertEqual(len(self.recorded()), 3)
                self.assertEqual(len({run for _, run in self.recorded()}), 3)

    def test_a_crash_with_the_fault_in_force(self):
        # No handler runs: what is left is the state file, the fault and the run.
        with mock.patch.object(collect.Collection, "quiet_down"), mock.patch("rcafaults.clear", side_effect=KeyboardInterrupt), self.assertRaises(KeyboardInterrupt):
            self.collection().collect()
        self.assertEqual((len(rcafaults.open_faults(self.lab)), len(self.controller.under_way())), (1, 1))
        self.collection().collect(1)
        self.assertEqual(rcafaults.open_faults(self.lab), [])
        self.assertIn(("abort", "run-1"), self.controller.calls)
        self.assertEqual(self.recorded(), [("pool-001", "run-2")])

    def test_a_run_that_is_whole_is_recorded_later_not_run_again(self):
        self.add_fails = 2
        for _ in range(2):
            with self.assertRaisesRegex(LabError, "did not settle"):
                self.collection().collect()
        self.assertEqual(self.collection().collect(1), 1)
        self.assertEqual(self.recorded(), [("pool-001", "run-1"), ("healthy-001", "run-2")])
        self.assertEqual(self.collection().discards(), [])

    def test_a_crash_just_after_recording_or_discarding(self):
        for deaf in (False, True):
            with self.subTest(deaf=deaf):
                self.setUp()
                self.lab.deaf = deaf
                with mock.patch.object(Path, "unlink", side_effect=KeyboardInterrupt), self.assertRaises(KeyboardInterrupt):
                    self.collection().collect()
                self.lab.deaf = False
                self.collection().collect()
                self.assertEqual(len(self.recorded()), 3)
                self.assertEqual(len(self.collection().discards()), int(deaf))
                self.assertEqual(len(self.controller.runs), 3 + deaf)

    def test_it_does_not_share_the_lab(self):
        other = self.controller.create({"name": "someone's"})
        self.controller.start(other)
        with self.assertRaisesRegex(LabError, "share the generator: someone's"):
            self.collection().collect()
        self.assertNotIn(("abort", other), self.controller.calls)
        self.controller.runs[other]["ended"] = "COMPLETE"
        rcafaults.apply(self.lab, "payload", [])
        with self.assertRaisesRegex(LabError, "a fault is in force"):
            self.collection().collect()
        self.assertEqual(len(self.controller.runs), 1)

    def test_a_strange_fault_is_not_taken_out(self):
        with mock.patch.object(collect.Collection, "quiet_down"), mock.patch.object(FakeController, "start", side_effect=KeyboardInterrupt), self.assertRaises(KeyboardInterrupt):
            self.collection().collect()
        rcafaults.apply(self.lab, "payload", [])
        with self.assertRaisesRegex(LabError, "not by this collection: payload"):
            self.collection().collect()
        self.assertEqual(len(rcafaults.open_faults(self.lab)), 1)

    def test_another_plans_trials(self):
        (self.corpus / "manifest.json").write_text('{"trials": [{"id": "pool-001", "seed": "other/pool-001"}]}')
        with self.assertRaisesRegex(LabError, "another plan's trial pool-001"):
            self.collection().collect()

    def test_a_plan_the_lab_cannot_follow(self):
        for trial, message in ((self.trial("x-001", "flood"), "no fault 'flood'"), (self.trial("x-001", "pool", delay_ms=3), "pool takes"),
                               ({**self.trial("x-001", "generator"), "faults": [{"kind": "generator"}, {"kind": "pool"}]}, "goes with no other fault"),
                               ({**self.trial("x-001", "pool"), "run_request": "none.json"}, "cannot read the run request")):
            with self.subTest(message=message), self.assertRaisesRegex(LabError, message):
                self.plan["trials"] = [trial]
                self.collection()


class ControllerTest(unittest.TestCase):
    def test_requests(self):
        seen, answers = [], [(500, b"busy"), (200, b'{"status": "complete"}'), (302, b"")]

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                seen.append((self.path, self.headers["Authorization"], self.headers["X-APEXLoad-API-Key"]))
                status, body = answers.pop(0)
                self.send_response(status)
                if status == 302:
                    self.send_header("Location", "/elsewhere")
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_):
                pass

        with http.server.HTTPServer(("127.0.0.1", 0), Handler) as server, mock.patch("collect.time.sleep"), \
             mock.patch.dict("os.environ", {"APEXLOAD_BEARER_TOKEN": "t", "APEXLOAD_API_KEY": "k"}):
            threading.Thread(target=server.serve_forever, daemon=True).start()
            try:
                controller = collect.Controller(f"http://127.0.0.1:{server.server_port}/")
                self.assertEqual(controller.status("a/b"), "COMPLETE")
                with self.assertRaisesRegex(LabError, "302"):
                    controller.under_way()
            finally:
                server.shutdown()
        self.assertEqual(seen, [("/api/v1/tests/a%2Fb", "Bearer t", "k")] * 2 + [("/api/v1/tests?active_only=true&limit=2000", "Bearer t", "k")])


class AgreementTest(unittest.TestCase):
    """What apexctl reads and says is what this side writes and does."""

    source = (REPO / "cmd/apexctl/rca_trial.go").read_text()

    def tags(self, name):
        return set(re.findall(r'json:"(\w+)', re.search(rf"type {name} struct {{\n.*?\n}}\n", self.source, re.S)[0]))

    def test_the_journal(self):
        with tempfile.TemporaryDirectory() as directory, mock.patch("rcafaults.time.sleep"):
            lab = test_rcafaults.FakeLab(Path(directory))
            entry = rcafaults.clear(lab, rcafaults.apply(lab, "pool", []))
            self.assertLessEqual(self.tags("rcaFaultJournal"), set(json.loads(lab.journal_file.read_text())))
        self.assertLessEqual(self.tags("rcaJournalledOne"), set(entry))
        self.assertEqual(self.tags("rcaJournalledConsequence"), set(entry["expected_consequences"][0]))

    def test_discard_reasons(self):
        listed = set(re.findall(r'"(\w+)"', re.search(r"var rcaDiscardReasons = .*", self.source)[0]))
        used = set(re.findall(r'(?:Discard\(|"reason", )"(\w+)"', (HERE / "collect.py").read_text()))
        self.assertEqual(listed, used)

    def test_the_example_plan(self):
        plan = json.loads((HERE / "plan.example.json").read_text())
        self.assertLessEqual(set(plan["phases_seconds"]), self.tags("rcaTrialPhases"))
        self.assertEqual({fault["kind"] for entry in plan["entries"] for fault in entry.get("faults", [])} | {"healthy"}, set(rcafaults.FAULTS))
        for entry in plan["entries"]:
            for fault in entry.get("faults", []):
                rcafaults.parameters(fault["kind"], collect.Collection.changes(fault))
        # That it would leave no gap in a corpus is tested with apexctl, which finds them.


if __name__ == "__main__":
    unittest.main()
