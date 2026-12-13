"""Unit tests for the HA lab invariant checker.

Each test builds a small synthetic repetition on disk and checks that the
invariant under test passes on healthy evidence and fails on the specific
violation it exists to catch. An oracle that cannot fail is worthless.

Run: python3 -m unittest discover -s scripts/ha-lab -p 'test_*.py'
"""
from __future__ import annotations

import json
import sys
import tempfile
import unittest
from datetime import datetime, timezone
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import check_invariants as ci  # noqa: E402

T0 = 1_000_000.0
OWNER = {1: "controller-1/aaaa/n1/1", 2: "controller-2/bbbb/n2/1", 3: "controller-3/cccc/n3/1"}


def sample(t, leader, generation, *, admitted=None, edge=None, generators=None, health=None, readiness=200,
           restarts=None, probe=None, test=None, metrics=None, docker_seconds=0.05, execution=None, stale=None, lease_at=None, docker_lag=0.0):
    """One observer record. `leader` is the lease holder's index; `admitted` the set of admitted controllers."""
    admitted = {leader} if admitted is None else set(admitted)
    controllers = {}
    for index in (1, 2, 3):
        name = f"controller-{index}"
        is_admitted = index in admitted
        controllers[name] = {
            "health": (health or {}).get(index, 200), "health_at": t, "readiness": readiness, "readiness_at": t,
            "execution": (execution or {}).get(index, 200 if is_admitted else 503),
            "execution_at": t - (stale or {}).get(index, 0), "leader": is_admitted, "recovering": False,
            "write_probe": (probe or {}).get(index, 400 if is_admitted else 503), "write_probe_at": t,
        }
    record = {
        "t": t, "utc": f"t+{t - T0:.0f}",
        "lease": {"present": True, "owner": OWNER[leader], "holder": f"controller-{leader}", "generation": generation,
                  "expires_in": 25.0, "renewed_ago": 5.0, "at": t if lease_at is None else lease_at},
        "controllers": controllers,
        "containers": {"_docker_seconds": docker_seconds, "at": t - docker_lag,
                       **{f"controller-{i}": {"status": "running", "paused": False, "restarts": (restarts or {}).get(i, 0), "exit_code": 0}
                          for i in (1, 2, 3)}},
        "sample_seconds": 0.2,
        "generators": generators if generators is not None else {
            f"generator-{i}": {"generation": generation, "owner": OWNER[leader], "holder": f"controller-{leader}"} for i in (1, 2)},
        "edge": {"status": 200, "served_by": f"controller-{edge or leader}"} if admitted else {"status": 503, "served_by": None},
    }
    if test is not None:
        record["tests"] = {f"controller-{leader}": test}
    if metrics is not None:
        record["metrics"] = metrics
    return record


def write_rep(directory: Path, *, timeline, events=(), expect=None, final_test=None, target=None, load=None,
              database=None, report="", sinks=()) -> Path:
    raw = directory / "raw"
    raw.mkdir(parents=True)
    meta = {"scenario": "T", "policy": "continue", "rep": 1, "t0": T0, "expect": expect or {},
            "load": load or {"duration": 100}}
    (directory / "meta.json").write_text(json.dumps(meta))
    (raw / "timeline.jsonl").write_text("\n".join(json.dumps(s) for s in timeline) + "\n")
    (raw / "events.jsonl").write_text("\n".join(json.dumps(e) for e in events) + "\n")
    (raw / "final_test.json").write_text(json.dumps(final_test or {}))
    (raw / "target.json").write_text(json.dumps({"now": T0 + 200, "seconds": target or {}}))
    (raw / "sinks.json").write_text(json.dumps({"calls": list(sinks)}))
    (raw / "database.json").write_text(json.dumps(database or {}))
    if report:
        (raw / "report.csv").write_text(report)
    return directory


def log_stamp(t):
    """A controller log timestamp (RFC 3339, UTC) for epoch seconds t."""
    return datetime.fromtimestamp(t, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def mark(name, t, **fields):
    return {"kind": "mark", "name": name, "t": t, **fields}


def steady(start=0, end=100, leader=1, generation=1, **kwargs):
    return [sample(T0 + s, leader, generation, **kwargs) for s in range(start, end)]


def load_series(rate, start=0, end=100, zero=()):
    return {str(int(T0) + s): ({} if s in zero else {"10.0.0.21": rate // 2, "10.0.0.22": rate - rate // 2}) for s in range(start, end)}


class CheckerTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name) / "rep-1"

    def verdicts(self, **kwargs):
        result = ci.check_rep(write_rep(self.dir, **kwargs))
        return {item["id"]: item for item in result["invariants"]}, result

    # --- I1 -----------------------------------------------------------------
    def test_single_leader_passes_on_a_clean_takeover(self):
        timeline = steady(0, 30) + [sample(T0 + s, 1, 1, admitted=()) for s in range(30, 60)] + steady(60, 100, leader=2, generation=2)
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "PASS")
        self.assertEqual(verdicts["I1"]["metrics"]["generations_seen"], [1, 2])

    def test_one_stale_answer_repeated_in_two_records_is_one_overlap(self):
        # Controller 1's last "admitted" answer (at +29.5) is copied into two records while its next poll hangs.
        frozen = [sample(T0 + s, 2, 2, admitted=(1, 2), stale={1: s - 29.5}) for s in (30, 31)]
        verdicts, _ = self.verdicts(timeline=steady(0, 30) + frozen + steady(32, 60, leader=2, generation=2))
        self.assertEqual(verdicts["I1"]["status"], "PASS")
        self.assertEqual(verdicts["I1"]["metrics"]["double_admitted_samples"], 1)

    def test_overload_does_not_excuse_a_durable_lease_violation_but_does_excuse_polled_ones(self):
        polled = steady(0, 30, docker_seconds=3.0) + [sample(T0 + s, 2, 2, admitted=(1, 2), docker_seconds=3.0) for s in (30, 31)]
        verdicts, result = self.verdicts(timeline=polled)
        self.assertEqual(verdicts["I1"]["status"], "FAIL")
        self.assertEqual(result["result"], "INVALID")

    def test_two_admitted_controllers_fail(self):
        timeline = steady(0, 30) + [sample(T0 + s, 2, 2, admitted=(1, 2)) for s in (30, 31)] + steady(32, 60, leader=2, generation=2)
        verdicts, result = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "FAIL")
        self.assertIn("both answered as admitted leader", verdicts["I1"]["detail"])
        self.assertEqual(result["result"], "FAIL")

    def test_one_record_with_two_admitted_polls_is_reported_not_failed(self):
        # The two polls inside one record are up to a second apart, so one record proves no overlap.
        timeline = steady(0, 30) + [sample(T0 + 30, 2, 2, admitted=(1, 2))] + steady(31, 60, leader=2, generation=2)
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "PASS")
        self.assertEqual(verdicts["I1"]["metrics"]["double_admitted_samples"], 1)

    def test_stale_admission_answer_from_a_frozen_controller_is_not_an_admission(self):
        # Controller 1 last answered "admitted" 20 s ago and has been frozen since; controller 2 leads now.
        timeline = steady(0, 10) + [sample(T0 + s, 2, 2, admitted=(1, 2), stale={1: 20}) for s in range(10, 20)]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "PASS")

    def test_overload_does_not_hide_a_lease_violation(self):
        timeline = steady(0, 10, generation=3, docker_seconds=3.0) + steady(10, 20, generation=2, docker_seconds=3.0)
        verdicts, result = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["ENV"]["status"], "INVALID")
        self.assertEqual(verdicts["I1"]["status"], "FAIL")
        self.assertEqual(result["result"], "FAIL")

    def test_generation_going_backwards_fails(self):
        timeline = steady(0, 10, generation=3) + steady(10, 20, generation=2)
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "FAIL")
        self.assertIn("backwards", verdicts["I1"]["detail"])

    def test_owner_change_without_higher_generation_fails(self):
        timeline = steady(0, 10, leader=1, generation=1) + steady(10, 20, leader=2, generation=1)
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "FAIL")

    def test_admitted_controller_that_is_not_the_lease_holder_fails(self):
        timeline = steady(0, 10) + [sample(T0 + s, 2, 2, admitted=(1,)) for s in range(10, 15)]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "FAIL")
        self.assertIn("the lease row names controller-2", verdicts["I1"]["detail"])

    def test_one_slow_lease_reading_repeated_in_many_records_is_one_reading(self):
        # The lease stream stalled: five records carry the same (old) reading while controller 2 is already admitted.
        stalled = [sample(T0 + s, 1, 1, admitted=(2,), lease_at=T0 + 9) for s in range(10, 15)]
        verdicts, _ = self.verdicts(timeline=steady(0, 10) + stalled + steady(15, 30, leader=2, generation=2))
        self.assertEqual(verdicts["I1"]["status"], "PASS")

    def test_one_straddling_pair_per_handoff_is_allowed_across_several_handoffs(self):
        timeline = steady(0, 10) + [sample(T0 + 10, 2, 2, admitted=(1, 2))] + steady(11, 20, leader=2, generation=2)
        timeline += [sample(T0 + 20, 3, 3, admitted=(2, 3))] + steady(21, 30, leader=3, generation=3)
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I1"]["status"], "PASS")
        self.assertEqual(verdicts["I1"]["metrics"]["double_admitted_samples"], 2)

    def test_two_fresh_pairs_at_one_handoff_fail_even_when_the_lease_reading_flips_between_them(self):
        handoff = [sample(T0 + 10, 1, 1, admitted=(1, 2)), sample(T0 + 11, 2, 2, admitted=(1, 2))]
        verdicts, _ = self.verdicts(timeline=steady(0, 10) + handoff + steady(12, 30, leader=2, generation=2))
        self.assertEqual(verdicts["I1"]["status"], "FAIL")

    def test_convergence_record_with_a_lagging_lease_reading_is_not_a_leadership_change(self):
        events = [mark("settle_begin", T0 + 10)]
        # At +10 controller 2 is already admitted but the lease stream still shows controller 1's row.
        timeline = steady(0, 10) + [sample(T0 + 10, 1, 1, admitted=(2,))] + steady(11, 60, leader=2, generation=2)
        verdicts, _ = self.verdicts(timeline=timeline, events=events)
        self.assertEqual(verdicts["I12"]["status"], "PASS")

    def test_a_replica_the_fault_never_touched_must_keep_the_lease(self):
        events = [mark("settle_begin", T0 + 70), {"kind": "fault", "fault": "latency", "link": "controller-1:pg", "t": T0 + 20}]
        expect = {"healthy_keeps_lease": True}
        once = steady(0, 30) + steady(30, 100, leader=2, generation=2)
        verdicts, _ = self.verdicts(timeline=once, events=events, expect=expect)
        self.assertEqual(verdicts["I12"]["status"], "PASS")
        # The healthy successor loses the lease to the third replica; generation 3 is never sampled.
        self.dir = self.dir.with_name("rep-2")
        twice = steady(0, 30) + steady(30, 60, leader=2, generation=2) + steady(60, 100, leader=3, generation=4)
        verdicts, _ = self.verdicts(timeline=twice, events=events, expect=expect)
        self.assertEqual(verdicts["I12"]["status"], "FAIL")
        self.assertIn("controller-2, which the fault never touched, lost the lease it held at generation 2", verdicts["I12"]["detail"])
        self.assertIn("not sampled", verdicts["I12"]["detail"])
        # The slowed replica losing its own lease twice is the fault's doing, not a failure.
        self.dir = self.dir.with_name("rep-3")
        own = steady(0, 30) + steady(30, 40, leader=1, generation=2) + steady(40, 100, leader=2, generation=3)
        verdicts, _ = self.verdicts(timeline=own, events=events, expect=expect)
        self.assertEqual(verdicts["I12"]["status"], "PASS")
        # A healthy replica whose generation changes has lost a term, even if it holds the next one too.
        self.dir = self.dir.with_name("rep-4")
        again = steady(0, 30) + steady(30, 60, leader=2, generation=2) + steady(60, 100, leader=2, generation=3)
        verdicts, _ = self.verdicts(timeline=again, events=events, expect=expect)
        self.assertEqual(verdicts["I12"]["status"], "FAIL")
        # A term nobody sampled, right after the slowed replica's: it may have been a healthy replica's. Not a pass.
        self.dir = self.dir.with_name("rep-6")
        unseen = steady(0, 30) + steady(30, 100, leader=2, generation=3)
        verdicts, _ = self.verdicts(timeline=unseen, events=events, expect=expect)
        self.assertEqual(verdicts["I12"]["status"], "FAIL")
        self.assertIn("never sampled", verdicts["I12"]["detail"])
        # Without the expectation the second case passes: the lease was stable after the heal.
        self.dir = self.dir.with_name("rep-5")
        verdicts, _ = self.verdicts(timeline=twice, events=events)
        self.assertEqual(verdicts["I12"]["status"], "PASS")

    def test_leader_stable_expectation_fails_on_any_takeover(self):
        timeline = steady(0, 30) + steady(30, 60, leader=2, generation=2)
        verdicts, _ = self.verdicts(timeline=timeline, expect={"leader_stable": True})
        self.assertEqual(verdicts["I1"]["status"], "FAIL")

    # --- I2 -----------------------------------------------------------------
    def test_generator_epoch_ahead_of_lease_fails(self):
        ahead = {"generator-1": {"generation": 5, "owner": "x", "holder": "x"}}
        timeline = steady(0, 5) + [sample(T0 + s, 1, 1, generators=ahead) for s in range(5, 9)]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I2"]["status"], "FAIL")
        self.assertIn("ahead of lease generation", verdicts["I2"]["detail"])

    def test_generator_bound_to_a_different_owner_of_the_same_generation_fails(self):
        wrong = {"generator-1": {"generation": 1, "owner": OWNER[2], "holder": "controller-2"}}
        timeline = steady(0, 5) + [sample(T0 + 5, 1, 1, generators=wrong)]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I2"]["status"], "FAIL")

    def test_generator_epoch_going_backwards_fails(self):
        back = {"generator-1": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"}}
        timeline = steady(0, 5, leader=2, generation=2) + [sample(T0 + 5, 2, 2, generators=back)]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I2"]["status"], "FAIL")

    # --- I3 -----------------------------------------------------------------
    def test_follower_that_accepts_a_write_fails(self):
        timeline = steady(0, 5) + [sample(T0 + 5, 1, 1, probe={2: 404})] + steady(6, 10)
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I3"]["status"], "FAIL")

    def test_probe_answered_at_the_moment_of_admission_is_excused(self):
        timeline = steady(0, 5) + [sample(T0 + 5, 2, 2, admitted=(), probe={2: 404})] + steady(6, 10, leader=2, generation=2)
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I3"]["status"], "PASS")

    def test_probe_of_a_controller_that_answers_nothing_else_is_not_judged(self):
        # Its execution-readiness polls got no answer (status 0), so nothing says whether it was admitted.
        timeline = [sample(T0 + s, 1, 1, execution={2: 0}, probe={2: 404}) for s in range(0, 10)]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I3"]["status"], "PASS")
        self.assertEqual(verdicts["I3"]["metrics"]["violations"], 0)

    # --- I4 / I5 / outcome --------------------------------------------------------
    def continue_expect(self):
        return {"terminal": ["COMPLETE"], "load": "continuous", "leader_loss": True}

    def test_continuous_load_passes_and_a_zero_second_fails(self):
        events = [mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 100, status="COMPLETE")]
        timeline = steady(0, 30) + [sample(T0 + s, 1, 1, admitted=()) for s in range(30, 60)] + steady(60, 100, leader=2, generation=2)
        ok, _ = self.verdicts(timeline=timeline, events=events, expect=self.continue_expect(), target=load_series(80),
                              final_test={"status": "COMPLETE"})
        self.assertEqual(ok["I4"]["status"], "PASS")
        self.assertEqual(ok["OUT"]["status"], "PASS")
        self.dir = self.dir.with_name("rep-2")
        bad, _ = self.verdicts(timeline=timeline, events=events, expect=self.continue_expect(), target=load_series(80, zero={50, 51}),
                               final_test={"status": "COMPLETE"})
        self.assertEqual(bad["I4"]["status"], "FAIL")
        self.assertEqual(bad["I4"]["metrics"]["zero_seconds"], 2)

    def test_losing_most_of_the_load_fails_even_if_no_second_is_zero(self):
        events = [mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 100, status="COMPLETE")]
        series = load_series(80)
        for second in range(40, 100):
            series[str(int(T0) + second)] = {"10.0.0.21": 20}
        verdicts, _ = self.verdicts(timeline=steady(0, 100), events=events, expect=self.continue_expect(), target=series,
                                    final_test={"status": "COMPLETE"})
        self.assertEqual(verdicts["I4"]["status"], "FAIL")
        self.assertEqual(verdicts["I4"]["metrics"]["zero_seconds"], 0)
        self.assertEqual(verdicts["I4"]["metrics"]["sources_lost"], ["10.0.0.22"])
        self.assertGreaterEqual(verdicts["I4"]["metrics"]["longest_dip_seconds"], 50)

    def test_one_generator_going_silent_fails_unless_the_scenario_moves_load(self):
        events = [mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 100, status="COMPLETE")]
        series = load_series(80)
        for second in range(40, 100):
            series[str(int(T0) + second)] = {"10.0.0.21": 40, "10.0.0.23": 40}
        verdicts, _ = self.verdicts(timeline=steady(0, 100), events=events, expect=self.continue_expect(), target=series,
                                    final_test={"status": "COMPLETE"})
        self.assertEqual(verdicts["I4"]["status"], "FAIL")
        self.dir = self.dir.with_name("rep-2")
        moved = dict(self.continue_expect(), sources_may_change=True)
        verdicts, _ = self.verdicts(timeline=steady(0, 100), events=events, expect=moved, target=series, final_test={"status": "COMPLETE"})
        self.assertEqual(verdicts["I4"]["status"], "PASS")

    def test_unverified_fault_fails_the_repetition(self):
        events = [{"kind": "fault", "fault": "packet-loss", "controller": "controller-1", "verified": False, "t": T0 + 5}]
        verdicts, result = self.verdicts(timeline=steady(0, 20), events=events)
        self.assertEqual(verdicts["FLT"]["status"], "FAIL")
        self.assertEqual(result["result"], "FAIL")

    def test_probe_is_matched_to_a_wider_partition_and_only_that_controllers_heal_clears_it(self):
        events = [{"kind": "fault", "fault": "partition", "link": "controller-1:all-gen", "verified": True, "t": T0 + 5},
                  {"kind": "fault", "fault": "heal", "controller": "controller-2", "verified": True, "t": T0 + 6},
                  {"kind": "probe", "link": "controller-1:gen-3", "answers": {"gen-3": True}, "t": T0 + 7}]
        verdicts, _ = self.verdicts(timeline=steady(0, 20), events=events)
        self.assertEqual(verdicts["FLT"]["status"], "FAIL")
        self.assertIn("controller-1:gen-3", verdicts["FLT"]["detail"])

    def test_complete_by_database_row_only_still_needs_an_archive(self):
        rep = write_rep(self.dir, timeline=steady(0, 20), expect={"terminal": ["COMPLETE"]}, final_test={"http": 0},
                        database={"tests": [["run-1", "COMPLETE", "2", "0"]]})
        meta = json.loads((rep / "meta.json").read_text())
        meta["test_id"] = "run-1"
        (rep / "meta.json").write_text(json.dumps(meta))
        result = ci.check_rep(rep)
        self.assertEqual({i["id"]: i for i in result["invariants"]}["I6"]["status"], "INCONCLUSIVE")
        self.assertEqual(result["result"], "INCONCLUSIVE")

    def test_lab_that_could_not_start_is_invalid_not_failed(self):
        rep = write_rep(self.dir, timeline=[])
        meta = json.loads((rep / "meta.json").read_text())
        meta.update(runner_error="LabError: timed out after 600s: docker compose", lab_error=True)
        (rep / "meta.json").write_text(json.dumps(meta))
        (rep / "raw" / "timeline.jsonl").write_text("")
        self.assertEqual(ci.check_rep(rep)["result"], "INVALID")

    def test_probe_that_answers_through_a_cut_link_fails_the_repetition(self):
        events = [{"kind": "fault", "fault": "partition", "link": "controller-1:pg", "verified": True, "t": T0 + 5},
                  {"kind": "probe", "link": "controller-1:pg", "answers": {"pg": True}, "t": T0 + 6}]
        verdicts, _ = self.verdicts(timeline=steady(0, 20), events=events)
        self.assertEqual(verdicts["FLT"]["status"], "FAIL")
        self.dir = self.dir.with_name("rep-2")
        events[1]["answers"] = {"pg": False}
        verdicts, _ = self.verdicts(timeline=steady(0, 20), events=events)
        self.assertEqual(verdicts["FLT"]["status"], "PASS")

    def test_complete_run_without_an_archive_is_inconclusive_not_a_pass(self):
        events = [mark("terminal", T0 + 100, status="COMPLETE")]
        verdicts, result = self.verdicts(timeline=steady(0, 100), events=events, expect={"terminal": ["COMPLETE"], "load": "continuous"},
                                         target=load_series(80), final_test={"status": "COMPLETE"}, report="HTTP 404\n")
        self.assertEqual(verdicts["I6"]["status"], "INCONCLUSIVE")
        self.assertEqual(result["result"], "INCONCLUSIVE")

    def test_tolerated_generator_loss_must_get_its_load_back(self):
        events = [mark("fault_begin", T0 + 30), mark("terminal", T0 + 100, status="COMPLETE")]
        series = load_series(80)
        for second in range(31, 100):
            series[str(int(T0) + second)] = {"10.0.0.21": 50}
        expect = {"terminal": ["COMPLETE"], "load": "continuous", "sources_may_change": True, "load_recovers": True}
        verdicts, _ = self.verdicts(timeline=steady(0, 100), events=events, expect=expect, target=series, final_test={"status": "COMPLETE"})
        self.assertEqual(verdicts["I4"]["status"], "FAIL")
        self.assertIn("was not moved", verdicts["I4"]["detail"])

    def test_timeline_without_a_lease_reading_is_invalid(self):
        blind = steady(0, 30)
        for record in blind:
            record["lease"] = {"error": "no lease row read"}
        verdicts, result = self.verdicts(timeline=blind)
        self.assertEqual(verdicts["ENV"]["status"], "INVALID")
        self.assertEqual(verdicts["I1"]["status"], "INCONCLUSIVE")

    def test_scenario_that_broke_before_the_observer_started_is_a_failure_not_an_overload(self):
        rep = write_rep(self.dir, timeline=[])
        meta = json.loads((rep / "meta.json").read_text())
        meta["runner_error"] = "LabError: H4 needs HALAB_OLD_GENERATOR_IMAGE"
        (rep / "meta.json").write_text(json.dumps(meta))
        (rep / "raw" / "timeline.jsonl").write_text("")
        self.assertEqual(ci.check_rep(rep)["result"], "FAIL")

    def test_missing_final_status_is_inconclusive_not_a_pass(self):
        expect = {"terminal": ["FAILED"]}
        verdicts, result = self.verdicts(timeline=steady(0, 20), expect=expect, final_test={"http": 503})
        self.assertEqual(verdicts["OUT"]["status"], "INCONCLUSIVE")
        self.assertEqual(result["result"], "INCONCLUSIVE")

    def test_final_status_falls_back_to_the_database_row(self):
        rep = write_rep(self.dir, timeline=steady(0, 20), expect={"terminal": ["FAILED"]}, final_test={"http": 503},
                        database={"tests": [["run-1", "FAILED", "2", "0"]]})
        meta = json.loads((rep / "meta.json").read_text())
        meta["test_id"] = "run-1"
        (rep / "meta.json").write_text(json.dumps(meta))
        result = ci.check_rep(rep)
        self.assertEqual({i["id"]: i for i in result["invariants"]}["OUT"]["status"], "PASS")

    def test_terminal_mark_of_another_run_is_ignored(self):
        events = [mark("leader_loss", T0 + 30, controller="controller-1"),
                  mark("terminal", T0 + 40, status="COMPLETE", test_id="other-run"),
                  mark("terminal", T0 + 100, status="COMPLETE", test_id="run-1")]
        rep = write_rep(self.dir, timeline=steady(0, 100), events=events, expect=self.continue_expect(),
                        target=load_series(80, zero=set(range(60, 70))), final_test={"status": "COMPLETE"})
        meta = json.loads((rep / "meta.json").read_text())
        meta["test_id"] = "run-1"
        (rep / "meta.json").write_text(json.dumps(meta))
        verdicts = {i["id"]: i for i in ci.check_rep(rep)["invariants"]}
        self.assertEqual(verdicts["I4"]["status"], "FAIL")  # the gap at +60 s is inside the watched run's window

    def test_fail_policy_run_fails_the_continue_oracle(self):
        """The negative control: a run that stopped must not pass as one that continued."""
        events = [mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 90, status="FAILED")]
        timeline = steady(0, 30) + steady(60, 100, leader=2, generation=2)
        rep = write_rep(self.dir, timeline=timeline, events=events, expect={"terminal": ["FAILED"], "load": "stops", "leader_loss": True},
                        target=load_series(80, zero=set(range(56, 100))), final_test={"status": "FAILED"})
        as_fail = {i["id"]: i for i in ci.check_rep(rep)["invariants"]}
        self.assertEqual(as_fail["I5"]["status"], "PASS")
        self.assertEqual(as_fail["I5"]["metrics"]["stop_delay"], 26.0)
        as_continue = {i["id"]: i for i in ci.check_rep(rep, expect_policy="continue")["invariants"]}
        self.assertEqual(as_continue["OUT"]["status"], "FAIL")
        self.assertEqual(as_continue["I4"]["status"], "FAIL")

    def test_load_that_stops_too_late_fails(self):
        events = [mark("leader_loss", T0 + 30, controller="controller-1")]
        verdicts, _ = self.verdicts(timeline=steady(0, 100), events=events, expect={"terminal": ["FAILED"], "load": "stops", "leader_loss": True},
                                    target=load_series(80, zero=set(range(80, 100))), final_test={"status": "FAILED"})
        self.assertEqual(verdicts["I5"]["status"], "FAIL")

    def test_stop_bound_can_be_widened_by_the_scenario(self):
        events = [mark("leader_loss", T0 + 30, controller="controller-1")]
        verdicts, _ = self.verdicts(timeline=steady(0, 100), events=events,
                                    expect={"terminal": ["FAILED"], "load": "stops", "leader_loss": True, "stop_bound": 87},
                                    target=load_series(80, zero=set(range(80, 100))), final_test={"status": "FAILED"})
        self.assertEqual(verdicts["I5"]["status"], "PASS")

    # --- I6 / I7 ------------------------------------------------------------------
    REPORT = "section,key,metric,value\nmetric_populations,action,count,{count}\noverview,,completeness_status,complete\n{extra}"

    def test_archive_that_disagrees_with_the_target_fails(self):
        target = load_series(80)
        received = 80 * 100
        good, _ = self.verdicts(timeline=steady(), expect={"terminal": ["COMPLETE"], "load": "continuous"}, target=target,
                                final_test={"status": "COMPLETE"}, report=self.REPORT.format(count=received, extra=""))
        self.assertEqual(good["I6"]["status"], "PASS")
        self.dir = self.dir.with_name("rep-2")
        bad, _ = self.verdicts(timeline=steady(), expect={"terminal": ["COMPLETE"], "load": "continuous"}, target=target,
                               final_test={"status": "COMPLETE"}, report=self.REPORT.format(count=int(received * 0.9), extra=""))
        self.assertEqual(bad["I6"]["status"], "FAIL")
        self.assertEqual(bad["I6"]["metrics"]["delta_pct"], -10.0)

    # Completeness findings as the product exports them (report_sections.go / report_verdict.go).
    RUN_ERROR = ("run error", "archive_writer", "The run ended with an error, so its evidence may stop short: ownership was interrupted", 25)
    BEST_EFFORT = ("generator sources", "generator_sources", "All 4 known generator archive sources were collected on a best-effort basis; complete run evidence is not established.", 10)
    TRUNCATED = ("artifact truncation", "artifact_truncation", "Transaction archive contains 90 of 100 expected events.", 20)
    MISSING_SOURCE = ("generator sources", "generator_sources", "1 of 4 known generator archive sources were not collected: gen-2. Surviving measurements are partial evidence.", 30)
    DROPPED = ("telemetry gaps", "telemetry_gaps", "Telemetry reported dropped collector or websocket samples during the run.", 10)

    def coverage_report(self, count, findings, score=None):
        score = 100 - sum(f[3] for f in findings) if score is None else score
        status = "complete" if score >= 95 else "needs_review" if score >= 75 else "incomplete"
        rows = ["section,key,metric,value", f"metric_populations,action,count,{count}",
                f"overview,,completeness_score_pct,{score}", f"overview,,completeness_status,{status}"]
        for index, (label, dimension, message, _penalty) in enumerate(findings, 1):
            rows += [f"findings,F-{index:02d},title,Evidence coverage: {label}", f'findings,F-{index:02d},observed,"{message}"',
                     f"completeness_finding,{dimension},severity,warning", f'completeness_finding,{dimension},message,"{message}"']
        return "\n".join(rows) + "\n"

    def test_incomplete_archive_passes_only_when_failover_explains_every_deduction(self):
        target = load_series(80)
        received = 80 * 100
        cases = [
            ("run error and best-effort sources", "FAILED", [self.RUN_ERROR, self.BEST_EFFORT], None, "PASS"),
            ("aborted run, same deductions", "ABORTED", [self.RUN_ERROR, self.BEST_EFFORT], None, "PASS"),
            ("run error and truncated transactions", "FAILED", [self.RUN_ERROR, self.TRUNCATED], None, "FAIL"),
            ("run error and a missing source", "FAILED", [self.RUN_ERROR, self.MISSING_SOURCE], None, "FAIL"),
            ("run error, best effort and dropped telemetry", "FAILED", [self.RUN_ERROR, self.BEST_EFFORT, self.DROPPED], None, "FAIL"),
            # The findings explain 35 points but the score lost 50: a deduction the report does not name.
            ("score below the named deductions", "FAILED", [self.RUN_ERROR, self.BEST_EFFORT], 50, "FAIL"),
            ("failed run without the run-error finding", "FAILED", [self.BEST_EFFORT, self.TRUNCATED], None, "FAIL"),
            ("completed run with the same deductions", "COMPLETE", [self.RUN_ERROR, self.BEST_EFFORT], None, "FAIL"),
        ]
        for i, (name, status, findings, score, want) in enumerate(cases):
            with self.subTest(name):
                self.dir = self.dir.with_name(f"rep-i6-{i}")
                got, _ = self.verdicts(timeline=steady(), expect={"terminal": [status], "load": "continuous"}, target=target,
                                       final_test={"status": status}, report=self.coverage_report(received, findings, score))
                self.assertEqual(got["I6"]["status"], want, got["I6"]["detail"])

    def test_extra_report_is_judged_by_its_own_runs_status(self):
        # The watched run failed; the other run of the repetition completed, so its incomplete archive
        # is not excused by a run error. Without the other run's record it is not excused either.
        target = load_series(80)
        half = 80 * 50
        explained = [self.RUN_ERROR, self.BEST_EFFORT]
        for i, (other_status, want) in enumerate((("COMPLETE", "FAIL"), ("FAILED", "PASS"), (None, "FAIL"))):
            with self.subTest(other_status=other_status):
                self.dir = self.dir.with_name(f"rep-i6x-{i}")
                directory = write_rep(self.dir, timeline=steady(), expect={"terminal": ["FAILED"], "load": "continuous"}, target=target,
                                      final_test={"status": "FAILED"}, report=self.coverage_report(half, explained))
                other = "bbbbbbbb-0000-0000-0000-000000000002"
                (directory / "raw" / f"report-{other}.csv").write_text(self.coverage_report(half, explained))
                if other_status:
                    (directory / "raw" / f"test-{other}.json").write_text(json.dumps({"id": other, "status": other_status}))
                got = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
                self.assertEqual(got["I6"]["status"], want, got["I6"]["detail"])

    def failover_rep(self, gap, generation=2, with_section=True):
        events = [mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 100, status="COMPLETE")]
        progress = lambda s: {"http": 200, "status": "RUNNING", "run_total_requests": s * 80, "live_timestamp": s}
        timeline = [sample(T0 + s, 1, 1, test=progress(s)) for s in range(0, 30)]
        timeline += [sample(T0 + s, 1, 1, admitted=()) for s in range(30, 58)]
        timeline += [sample(T0 + s, 2, 2, test=progress(s)) for s in range(58, 100)]
        final = {"status": "COMPLETE", "continuity": {"failovers": [{"generation": generation, "gap_seconds": gap, "adopted_generators": 2,
                                                                      "last_observed_at": "2026-11-27T00:00:00Z"}]}}
        extra = "controller_failover,,failovers,1\n" if with_section else ""
        return dict(timeline=timeline, events=events, expect=self.continue_expect(), target=load_series(80), final_test=final,
                    report=self.REPORT.format(count=8000, extra=extra))

    def test_report_gap_that_matches_the_observed_gap_passes(self):
        verdicts, _ = self.verdicts(**self.failover_rep(gap=29.0))
        self.assertEqual(verdicts["I7"]["status"], "PASS")
        self.assertEqual(verdicts["I7"]["metrics"]["observed_unobserved_seconds"], 29.0)

    def test_gap_that_runs_into_the_end_of_the_run_counts(self):
        # The run's load finished during the gap: once adopted it goes terminal
        # without advancing again, so no progress sample closes the gap.
        events = [mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 65, status="COMPLETE")]
        progress = lambda s: {"http": 200, "status": "RUNNING", "run_total_requests": s * 80, "live_timestamp": s}
        timeline = [sample(T0 + s, 1, 1, test=progress(s)) for s in range(0, 30)]
        timeline += [sample(T0 + s, 1, 1, admitted=()) for s in range(30, 65)]
        timeline += [sample(T0 + 65, 2, 2, test={"http": 200, "status": "COMPLETE", "run_total_requests": 2400, "live_timestamp": 65})]
        final = {"status": "COMPLETE", "continuity": {"failovers": [{"generation": 2, "gap_seconds": 35.0, "adopted_generators": 2,
                                                                      "last_observed_at": "2026-11-27T00:00:00Z"}]}}
        verdicts, _ = self.verdicts(timeline=timeline, events=events, expect=self.continue_expect(), target=load_series(80, end=65),
                                    final_test=final, load={"duration": 65},
                                    report=self.REPORT.format(count=5200, extra="controller_failover,,failovers,1\n"))
        self.assertEqual(verdicts["I7"]["metrics"]["observed_unobserved_seconds"], 36.0)
        self.assertEqual(verdicts["I7"]["status"], "PASS", verdicts["I7"]["detail"])

    def test_wind_down_after_a_closed_gap_is_not_counted(self):
        # The failover gap (30-58) closes with progress; the run then shows RUNNING
        # with frozen metrics and STOPPING for a long time before it ends. Only the
        # failover gap is the unobserved window.
        kwargs = self.failover_rep(gap=29.0)
        frozen = {"http": 200, "status": "RUNNING", "run_total_requests": 89 * 80, "live_timestamp": 89}
        stopping = {"http": 200, "status": "STOPPING", "run_total_requests": 89 * 80, "live_timestamp": 89}
        timeline = [r for r in kwargs["timeline"] if r["t"] < T0 + 90]
        timeline += [sample(T0 + s, 2, 2, test=frozen) for s in range(90, 120)]
        timeline += [sample(T0 + s, 2, 2, test=stopping) for s in range(120, 160)]
        kwargs.update(timeline=timeline, load={"duration": 160},
                      events=[mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 160, status="COMPLETE")])
        verdicts, _ = self.verdicts(**kwargs)
        self.assertEqual(verdicts["I7"]["metrics"]["observed_unobserved_seconds"], 29.0)
        self.assertEqual(verdicts["I7"]["status"], "PASS", verdicts["I7"]["detail"])

    def test_report_gap_far_from_the_observed_gap_fails(self):
        verdicts, _ = self.verdicts(**self.failover_rep(gap=58.0))
        self.assertEqual(verdicts["I7"]["status"], "FAIL")
        self.assertIn("58 s gap", verdicts["I7"]["detail"])

    def test_report_with_the_wrong_generation_or_no_section_fails(self):
        verdicts, _ = self.verdicts(**self.failover_rep(gap=29.0, generation=7))
        self.assertEqual(verdicts["I7"]["status"], "FAIL")
        self.dir = self.dir.with_name("rep-2")
        verdicts, _ = self.verdicts(**self.failover_rep(gap=29.0, with_section=False))
        self.assertEqual(verdicts["I7"]["status"], "FAIL")

    def test_survived_failover_without_a_record_fails(self):
        kwargs = self.failover_rep(gap=29.0)
        kwargs["final_test"] = {"status": "COMPLETE", "continuity": {"failovers": []}}
        verdicts, _ = self.verdicts(**kwargs)
        self.assertEqual(verdicts["I7"]["status"], "FAIL")

    # --- I8 / I9 ------------------------------------------------------------------
    def test_duplicate_side_effect_fails(self):
        calls = [{"sink": "teams"}, {"sink": "teams"}]
        verdicts, _ = self.verdicts(timeline=steady(), expect={"sinks": {"teams": 1}}, sinks=calls)
        self.assertEqual(verdicts["I8"]["status"], "FAIL")
        self.dir = self.dir.with_name("rep-2")
        verdicts, _ = self.verdicts(timeline=steady(), expect={"sinks": {"teams": 1}}, sinks=calls[:1])
        self.assertEqual(verdicts["I8"]["status"], "PASS")

    def test_side_effect_expectation_follows_the_final_status(self):
        # J5c under the fail policy: the subscription has no test_aborted, so an ABORTED run sends
        # nothing and a FAILED one sends exactly one call.
        expect = {"sinks": {"teams": 1}, "sinks_by_status": {"ABORTED": {"teams": 0}, "FAILED": {"teams": 1}}}
        cases = [("ABORTED", 0, "PASS"), ("ABORTED", 1, "FAIL"), ("FAILED", 1, "PASS"), ("FAILED", 0, "FAIL"),
                 ("COMPLETE", 1, "PASS"), ("COMPLETE", 0, "FAIL")]  # a status not listed falls back to "sinks"
        for index, (status, calls, wanted) in enumerate(cases):
            self.dir = self.dir.with_name(f"rep-{index + 2}")
            verdicts, _ = self.verdicts(timeline=steady(), expect=expect, final_test={"status": status},
                                        sinks=[{"sink": "teams"}] * calls)
            self.assertEqual(verdicts["I8"]["status"], wanted, (status, calls, verdicts["I8"]["detail"]))

    def test_j5c_expects_no_call_for_an_aborted_fail_policy_run(self):
        import scenarios
        fail = scenarios.REGISTRY["J5c"].expectation("fail")
        self.assertEqual(fail["sinks_by_status"]["ABORTED"], {"teams": 0})
        self.assertEqual(fail["sinks_by_status"]["FAILED"], {"teams": 1})
        self.assertEqual(set(fail["terminal"]), set(fail["sinks_by_status"]))
        cont = scenarios.REGISTRY["J5c"].expectation("continue")
        self.assertNotIn("sinks_by_status", cont)
        self.assertEqual(cont["sinks"], {"teams": 1})

    def test_open_run_and_leaked_reservation_fail_hygiene(self):
        clean = {"tests": [["aaaaaaaa-1", "COMPLETE", "2", "0"]], "pod_capacity_reservations": [["0"]]}
        verdicts, _ = self.verdicts(timeline=steady(), expect={"terminal": ["COMPLETE"]}, database=clean)
        self.assertEqual(verdicts["I9"]["status"], "PASS")
        self.dir = self.dir.with_name("rep-2")
        dirty = {"tests": [["aaaaaaaa-1", "STOPPING", "2", "0"]], "pod_capacity_reservations": [["3"]]}
        verdicts, _ = self.verdicts(timeline=steady(), expect={"terminal": ["FAILED"]}, database=dirty)
        self.assertEqual(verdicts["I9"]["status"], "FAIL")
        self.assertIn("STOPPING", verdicts["I9"]["detail"])
        self.assertIn("pod_capacity_reservations", verdicts["I9"]["detail"])

    def test_checkpoint_left_on_a_terminal_run_is_counted(self):
        database = {"tests": [["aaaaaaaa-1", "COMPLETE", "2", "1461"]]}
        verdicts, _ = self.verdicts(timeline=steady(), expect={"terminal": ["COMPLETE"]}, database=database)
        self.assertEqual(verdicts["I9"]["status"], "PASS")
        self.assertEqual(verdicts["I9"]["metrics"]["terminal_runs_holding_a_checkpoint"], 1)

    def test_failover_record_without_a_gap_fails(self):
        kwargs = self.failover_rep(gap=29.0)
        kwargs["final_test"] = {"status": "COMPLETE", "continuity": {"failovers": [{"generation": 2, "adopted_generators": 2}]}}
        verdicts, _ = self.verdicts(**kwargs)
        self.assertEqual(verdicts["I7"]["status"], "FAIL")
        self.assertIn("no unobserved gap", verdicts["I7"]["detail"])

    # --- I10 / I11 / I12 / I13 ----------------------------------------------------
    def test_edge_serving_a_non_leader_fails_routing(self):
        timeline = steady(0, 10) + [sample(T0 + s, 2, 2, edge=1) for s in range(10, 20)]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I10"]["status"], "FAIL")

    def test_an_unanswered_probe_is_not_a_routing_violation(self):
        # The observer's own probe of the leader gets no answer (status 0) while the edge still reaches it.
        blind = []
        for s in range(10, 20):
            record = sample(T0 + s, 1, 1, admitted=(), execution={1: 0})
            record["edge"] = {"status": 200, "served_by": "controller-1"}
            blind.append(record)
        verdicts, _ = self.verdicts(timeline=steady(0, 10) + blind + steady(20, 30))
        self.assertEqual(verdicts["I10"]["status"], "PASS")
        # A controller that itself answers 503 and is still served by the edge is a violation.
        self.dir = self.dir.with_name("rep-2")
        refused = []
        for s in range(10, 20):
            record = sample(T0 + s, 1, 1, admitted=())
            record["edge"] = {"status": 200, "served_by": "controller-1"}
            refused.append(record)
        verdicts, _ = self.verdicts(timeline=steady(0, 10) + refused + steady(20, 30))
        self.assertEqual(verdicts["I10"]["status"], "FAIL")

    def test_restart_and_liveness_failure_of_an_untouched_controller_fail(self):
        timeline = steady(0, 5) + [sample(T0 + s, 1, 1, health={3: 0}) for s in range(5, 20)] + [sample(T0 + 20, 1, 1, restarts={3: 1})]
        verdicts, _ = self.verdicts(timeline=timeline)
        self.assertEqual(verdicts["I11"]["status"], "FAIL")
        self.assertIn("controller-3 restarted", verdicts["I11"]["detail"])
        self.assertIn("liveness", verdicts["I11"]["detail"])

    def test_fault_target_is_not_judged_for_its_own_health(self):
        events = [{"kind": "fault", "fault": "kill", "service": "controller-3", "t": T0 + 5}]
        timeline = steady(0, 5) + [sample(T0 + s, 1, 1, health={3: 0}) for s in range(5, 20)]
        verdicts, _ = self.verdicts(timeline=timeline, events=events)
        self.assertEqual(verdicts["I11"]["status"], "PASS")

    def test_readiness_must_drop_during_a_postgres_outage(self):
        events = [{"kind": "fault", "fault": "kill", "service": "postgres", "t": T0 + 10},
                  {"kind": "fault", "fault": "start", "service": "postgres", "t": T0 + 60}]
        ready = steady(0, 70)
        verdicts, _ = self.verdicts(timeline=ready, events=events)
        self.assertEqual(verdicts["I11"]["status"], "FAIL")
        self.dir = self.dir.with_name("rep-2")
        down = steady(0, 20) + steady(20, 61, readiness=503) + steady(61, 70)
        verdicts, _ = self.verdicts(timeline=down, events=events)
        self.assertEqual(verdicts["I11"]["status"], "PASS")

    def test_readiness_may_be_required_to_hold_during_a_redis_outage(self):
        events = [{"kind": "fault", "fault": "kill", "service": "redis", "t": T0 + 10},
                  {"kind": "fault", "fault": "start", "service": "redis", "t": T0 + 60}]
        down = steady(0, 12) + steady(12, 61, readiness=503) + steady(61, 70)
        verdicts, _ = self.verdicts(timeline=down, events=events, expect={"ready_without_redis": True})
        self.assertEqual(verdicts["I11"]["status"], "FAIL")
        self.assertIn("Redis-only outage", verdicts["I11"]["detail"])
        self.dir = self.dir.with_name("rep-2")
        verdicts, _ = self.verdicts(timeline=steady(0, 70), events=events, expect={"ready_without_redis": True})
        self.assertEqual(verdicts["I11"]["status"], "PASS")
        # Not-ready for only the first 15 s of the outage is still a failure.
        self.dir = self.dir.with_name("rep-4")
        early = steady(0, 10) + steady(10, 25, readiness=503) + steady(25, 70)
        verdicts, _ = self.verdicts(timeline=early, events=events, expect={"ready_without_redis": True})
        self.assertEqual(verdicts["I11"]["status"], "FAIL")
        # Without the expectation the checker only records what readiness did.
        self.dir = self.dir.with_name("rep-3")
        verdicts, _ = self.verdicts(timeline=down, events=events)
        self.assertEqual(verdicts["I11"]["status"], "PASS")
        self.assertEqual(verdicts["I11"]["metrics"]["readiness_during_outage"]["redis"]["not_ready_fraction"], 1.0)

    def test_convergence_bound_and_flapping(self):
        events = [mark("settle_begin", T0 + 10)]
        verdicts, _ = self.verdicts(timeline=steady(0, 60), events=events)
        self.assertEqual(verdicts["I12"]["status"], "PASS")
        self.dir = self.dir.with_name("rep-2")
        flapping = steady(0, 30) + steady(30, 60, leader=2, generation=2)
        verdicts, _ = self.verdicts(timeline=flapping, events=events)
        self.assertEqual(verdicts["I12"]["status"], "FAIL")
        self.dir = self.dir.with_name("rep-3")
        never = [sample(T0 + s, 1, 1, admitted=()) for s in range(0, 60)]
        verdicts, _ = self.verdicts(timeline=never, events=events)
        self.assertEqual(verdicts["I12"]["status"], "FAIL")

    def test_leader_rebinding_its_own_lapsed_generators_is_not_a_leadership_change(self):
        events = [mark("settle_begin", T0 + 10)]
        # After the links come back the leader ends its own term (HA-20) and takes generation 2 itself.
        rotated = steady(0, 30) + [sample(T0 + s, 1, 1, admitted=()) for s in range(30, 33)] + steady(33, 60, generation=2)
        stamp = log_stamp(T0 + 31.5)  # after the settle point, before the reading that shows generation 2
        released = (f'{stamp} {{"time":"{stamp}","level":"INFO",'
                    '"msg":"idle execution generation released to recover expired generators","generation":1}\n')
        in_place = (f'{stamp} {{"time":"{stamp}","level":"INFO","msg":'
                    '"execution generation rotated to rebind generators whose epoch lapsed","previous_generation":1,"generation":2}\n')
        for rep, log in (("rep-1", released), ("rep-2", in_place)):
            self.dir = self.dir.with_name(rep)
            directory = write_rep(self.dir, timeline=rotated, events=events)
            (directory / "raw" / "logs").mkdir()
            (directory / "raw" / "logs" / "controller-1.log").write_text(log)
            verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
            self.assertEqual(verdicts["I12"]["status"], "PASS", verdicts["I12"])
            self.assertEqual(verdicts["I12"]["metrics"]["own_term_rotations_after"], 1)
        # Without the replica's own log line the same timeline is still a change of term.
        self.dir = self.dir.with_name("rep-3")
        verdicts, _ = self.verdicts(timeline=rotated, events=events)
        self.assertEqual(verdicts["I12"]["status"], "FAIL")
        # A log line for another generation does not excuse this one.
        self.dir = self.dir.with_name("rep-4")
        directory = write_rep(self.dir, timeline=rotated, events=events)
        (directory / "raw" / "logs").mkdir()
        (directory / "raw" / "logs" / "controller-1.log").write_text(released.replace('"generation":1', '"generation":7'))
        verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
        self.assertEqual(verdicts["I12"]["status"], "FAIL")
        # Another replica taking the next generation is a change even if the old leader logged a release.
        self.dir = self.dir.with_name("rep-5")
        moved = steady(0, 30) + steady(30, 60, leader=2, generation=2)
        directory = write_rep(self.dir, timeline=moved, events=events)
        (directory / "raw" / "logs").mkdir()
        (directory / "raw" / "logs" / "controller-1.log").write_text(released)
        verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
        self.assertEqual(verdicts["I12"]["status"], "FAIL")
        # A skipped generation could hide another holder: still a change.
        self.dir = self.dir.with_name("rep-6")
        skipped = steady(0, 30) + steady(30, 60, generation=3)
        directory = write_rep(self.dir, timeline=skipped, events=events)
        (directory / "raw" / "logs").mkdir()
        (directory / "raw" / "logs" / "controller-1.log").write_text(released)
        verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
        self.assertEqual(verdicts["I12"]["status"], "FAIL")

    def test_known_limitation_is_shown_without_changing_the_result(self):
        directory = write_rep(self.dir, timeline=steady())
        meta = json.loads((directory / "meta.json").read_text())
        meta["notes"] = {"known_limitation_stale_inventory_409": [{"seconds_after_links_restored": 0.2}]}
        (directory / "meta.json").write_text(json.dumps(meta))
        result = ci.check_rep(directory)
        by_id = {i["id"]: i for i in result["invariants"]}
        self.assertEqual(by_id["KL"]["status"], "NA")
        self.assertIn("0.2 s", by_id["KL"]["detail"])
        self.dir = self.dir.with_name("rep-kl-none")
        plain = ci.check_rep(write_rep(self.dir, timeline=steady()))
        self.assertNotIn("KL", {i["id"] for i in plain["invariants"]})
        self.assertEqual(result["result"], plain["result"])

    def test_rotation_log_line_must_fall_inside_the_ended_term(self):
        events = [mark("settle_begin", T0 + 10)]
        rotated = steady(0, 30) + [sample(T0 + s, 1, 1, admitted=()) for s in range(30, 33)] + steady(33, 60, generation=2)
        line = ('{stamp} {{"time":"{stamp}","level":"INFO",'
                '"msg":"idle execution generation released to recover expired generators","generation":1}}\n')
        # Generation 1 is first seen at T0; the release may precede the settle mark (it reacts to the heal).
        cases = [("before the term began", T0 - 5, "FAIL"), ("after the change was seen", T0 + 45, "FAIL"),
                 ("in the term, just before the settle mark", T0 + 9.9, "PASS"), ("in between", T0 + 31.5, "PASS")]
        for index, (name, at, want) in enumerate(cases):
            with self.subTest(name):
                self.dir = self.dir.with_name(f"rep-t{index}")
                directory = write_rep(self.dir, timeline=rotated, events=events)
                (directory / "raw" / "logs").mkdir()
                (directory / "raw" / "logs" / "controller-1.log").write_text(line.format(stamp=log_stamp(at)))
                verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
                self.assertEqual(verdicts["I12"]["status"], want, verdicts["I12"])

    def test_rotation_log_line_window_allows_a_small_clock_tolerance(self):
        events = [mark("settle_begin", T0 + 10)]
        # Generation 2 is first read at T0 + 33.
        rotated = steady(0, 30) + [sample(T0 + s, 1, 1, admitted=()) for s in range(30, 33)] + steady(33, 60, generation=2)
        line = ('{stamp} {{"time":"{stamp}","level":"INFO",'
                '"msg":"idle execution generation released to recover expired generators","generation":1}}\n')
        for index, (name, at, want) in enumerate((("1 s after the new-generation reading", T0 + 34, "PASS"),
                                                  ("10 s after it", T0 + 43, "FAIL"),
                                                  ("1 s before the term was first read", T0 - 1, "PASS"))):
            with self.subTest(name):
                self.dir = self.dir.with_name(f"rep-tol{index}")
                directory = write_rep(self.dir, timeline=rotated, events=events)
                (directory / "raw" / "logs").mkdir()
                (directory / "raw" / "logs" / "controller-1.log").write_text(line.format(stamp=log_stamp(at)))
                verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
                self.assertEqual(verdicts["I12"]["status"], want, verdicts["I12"])

    def test_rotation_log_is_read_once_per_holder(self):
        events = [mark("settle_begin", T0 + 10)]
        # Two own-term rotations by the same leader: generation 1 -> 2 -> 3.
        timeline = steady(0, 30) + steady(30, 45, generation=2) + steady(45, 60, generation=3)
        lines = "".join(
            f'{log_stamp(at)} {{"time":"{log_stamp(at)}","msg":"idle execution generation released to recover expired generators","generation":{g}}}\n'
            for g, at in ((1, T0 + 29.5), (2, T0 + 44.5)))
        # The scenario allows two rotations (the default is one: own_term_rotations_after_settle_loop).
        directory = write_rep(self.dir, timeline=timeline, events=events, expect={"own_term_rotations_allowed": 2})
        (directory / "raw" / "logs").mkdir()
        (directory / "raw" / "logs" / "controller-1.log").write_text(lines)
        with mock.patch.object(ci, "own_term_rotations", wraps=ci.own_term_rotations) as reads:
            verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
        self.assertEqual(verdicts["I12"]["status"], "PASS", verdicts["I12"])
        self.assertEqual(verdicts["I12"]["metrics"]["own_term_rotations_after"], 2)
        self.assertEqual(reads.call_count, 1)

    def test_rotation_log_tolerance_uses_the_median_clock_offset_capped(self):
        import types

        def ev(offsets):
            return types.SimpleNamespace(timeline=[{"t": i, "lease": {"clock_offset": o}} for i, o in enumerate(offsets)])

        self.assertEqual(ci.rotation_log_tolerance(ev([])), ci.ROTATION_LOG_TOLERANCE)
        # One wild reading among small ones does not widen the window.
        self.assertEqual(ci.rotation_log_tolerance(ev([0.1] * 9 + [30.0])), ci.ROTATION_LOG_TOLERANCE)
        self.assertEqual(ci.rotation_log_tolerance(ev([4.0, 4.0, -4.0])), 4.0)
        self.assertEqual(ci.rotation_log_tolerance(ev([9.0, 9.0])), ci.ROTATION_LOG_TOLERANCE_CAP)

    def test_own_term_rotations_after_settle_loop(self):
        """One own-term rotation after the heal rebinds the lapsed generators; a second one is a loop."""
        events = [mark("settle_begin", T0 + 10)]
        timeline = steady(0, 30) + steady(30, 45, generation=2) + steady(45, 60, generation=3)
        lines = "".join(
            f'{log_stamp(at)} {{"time":"{log_stamp(at)}","msg":"idle execution generation released to recover expired generators","generation":{g}}}\n'
            for g, at in ((1, T0 + 29.5), (2, T0 + 44.5)))
        directory = write_rep(self.dir, timeline=timeline, events=events)
        (directory / "raw" / "logs").mkdir()
        (directory / "raw" / "logs" / "controller-1.log").write_text(lines)
        verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
        self.assertEqual(verdicts["I12"]["status"], "FAIL", verdicts["I12"])
        self.assertIn("ended its own term 2 times", verdicts["I12"]["detail"])
        # One rotation alone passes.
        self.dir = self.dir.with_name("rep-2")
        directory = write_rep(self.dir, timeline=steady(0, 30) + steady(30, 60, generation=2), events=events)
        (directory / "raw" / "logs").mkdir()
        (directory / "raw" / "logs" / "controller-1.log").write_text(lines.splitlines(keepends=True)[0])
        verdicts = {item["id"]: item for item in ci.check_rep(directory)["invariants"]}
        self.assertEqual(verdicts["I12"]["status"], "PASS", verdicts["I12"])

    def test_log_record_time_reads_nanosecond_fractions_on_older_pythons(self):
        """Go writes 9 fractional digits; fromisoformat before Python 3.11 reads only 3 or 6."""
        real = datetime

        class StrictDatetime(datetime):  # fromisoformat as Python 3.10 has it
            @classmethod
            def fromisoformat(cls, text):
                import re
                if "Z" in text or not re.fullmatch(r"[^.]*(\.(\d{3}|\d{6}))?([+-]\d\d:\d\d)?", text):
                    raise ValueError(f"Invalid isoformat string: {text!r}")
                return real.fromisoformat(text)

        with mock.patch.object(ci, "datetime", StrictDatetime):
            nanos = ci.log_record_time({"time": "2026-12-12T10:00:00.123456789Z"}, "")
            docker = ci.log_record_time({}, "2026-12-12T10:00:01.5Z {}")
        want = real(2026, 12, 12, 10, 0, 0, 123456, tzinfo=timezone.utc).timestamp()
        self.assertAlmostEqual(nanos, want, places=6)
        self.assertAlmostEqual(docker, want - 0.123456 + 1.5, places=6)

    def test_demand_exported_by_a_non_leader_fails(self):
        series = {"http": 200, "series": {'apexload_fleet_autoscaling{fleet="halab"}': "1"}}
        good = [sample(T0 + s, 1, 1, metrics={"controller-1": series, "controller-2": {"http": 200, "series": {}}}) for s in range(0, 20, 5)]
        verdicts, _ = self.verdicts(timeline=good)
        self.assertEqual(verdicts["I13"]["status"], "PASS")
        self.dir = self.dir.with_name("rep-2")
        stale = [sample(T0 + s, 1, 1, metrics={"controller-1": series, "controller-2": series}) for s in range(0, 20, 5)]
        verdicts, _ = self.verdicts(timeline=stale)
        self.assertEqual(verdicts["I13"]["status"], "FAIL")

    def test_overloaded_lab_makes_the_repetition_invalid_not_failed(self):
        healthy, result = self.verdicts(timeline=steady(0, 60))
        self.assertEqual(healthy["ENV"]["status"], "PASS")
        self.assertEqual(result["result"], "PASS")
        self.dir = self.dir.with_name("rep-2")
        slow = steady(0, 30) + steady(30, 60, docker_seconds=3.2)
        overloaded, result = self.verdicts(timeline=slow)
        self.assertEqual(overloaded["ENV"]["status"], "INVALID")
        self.assertEqual(result["result"], "INVALID")
        self.dir = self.dir.with_name("rep-3")
        blind = steady(0, 30) + steady(30, 60, docker_seconds=None)
        unread, result = self.verdicts(timeline=blind)
        self.assertEqual(unread["ENV"]["status"], "INVALID")

    def test_a_frozen_lab_makes_the_repetition_invalid(self):
        frozen = steady(0, 30) + [sample(T0 + s, 1, 1, docker_lag=s - 29) for s in range(30, 35)] + steady(35, 60)
        verdicts, result = self.verdicts(timeline=frozen)
        self.assertEqual(verdicts["ENV"]["status"], "INVALID")
        self.assertIn("stalled", verdicts["ENV"]["detail"])
        self.assertEqual(result["result"], "INVALID")
        self.dir = self.dir.with_name("rep-2")
        gap = steady(0, 30) + steady(34, 60)  # the observer itself skipped four seconds
        verdicts, _ = self.verdicts(timeline=gap)
        self.assertEqual(verdicts["ENV"]["status"], "INVALID")

    # Lab freezes, on a 200 s synthetic run with the leader lost at +30.
    LONG = {"duration": 200}

    def long_expect(self, **extra):
        # The synthetic repetition has no archive and no failover record; without those two checks
        # a clean one is a PASS, so each case below shows exactly what the freeze rule changes.
        return {**self.continue_expect(), "skip": ["I6", "I7"], **extra}

    def long_run(self, timeline, zero, expect=None, low=()):
        events = [mark("leader_loss", T0 + 30, controller="controller-1"), mark("terminal", T0 + 200, status="COMPLETE")]
        target = load_series(80, 0, 200, zero=set(zero))
        for second in low:  # a second with a little load: below the floor, not empty
            target[str(int(T0) + second)] = {"10.0.0.21": 10, "10.0.0.22": 10}
        return self.verdicts(timeline=timeline, events=events, expect=expect or self.long_expect(), load=self.LONG,
                             target=target, final_test={"status": "COMPLETE"})

    @staticmethod
    def hiccup_at(second, call=1.5, lag=0.9, end=200):
        return steady(0, second) + [sample(T0 + second, 1, 1, docker_seconds=call, docker_lag=lag)] + steady(second + 1, end)

    @staticmethod
    def stall_at(second, length, end=200):
        """The Docker poll stops answering at `second` for `length` seconds."""
        return (steady(0, second + 1) + [sample(T0 + s, 1, 1, docker_lag=s - second) for s in range(second + 1, second + length + 1)]
                + steady(second + length + 1, end))

    def test_a_load_failure_beside_a_lab_freeze_stands_and_says_so(self):
        # One Docker call took 1.5 s at +150 and the target has an empty second beside it. The failure
        # stands; the detail tells the reader to rerun before blaming the product.
        verdicts, result = self.long_run(self.hiccup_at(150), {149})
        self.assertEqual(verdicts["ENV"]["status"], "PASS")
        self.assertEqual(verdicts["I4"]["status"], "FAIL")
        self.assertEqual(verdicts["I4"]["metrics"]["zero_seconds"], 1)
        self.assertEqual(verdicts["I4"]["metrics"]["low_seconds_near_freeze"], 1)
        self.assertIn("lab freeze", verdicts["I4"]["detail"])
        self.assertEqual(result["result"], "FAIL")
        # The same empty second with no freeze anywhere fails without the note.
        self.dir = self.dir.with_name("rep-2")
        verdicts, result = self.long_run(steady(0, 200), {149})
        self.assertEqual(verdicts["I4"]["status"], "FAIL")
        self.assertNotIn("lab freeze", verdicts["I4"]["detail"])
        self.assertEqual(result["result"], "FAIL")
        # The note covers two seconds either side of the freeze (it began at +148.5): +146 and +152 are
        # inside, +145 and +153 are not.
        for index, (second, noted) in enumerate(((146, True), (145, False), (152, True), (153, False))):
            self.dir = self.dir.with_name(f"rep-1{index}")
            verdicts, result = self.long_run(self.hiccup_at(150), {second})
            self.assertEqual(result["result"], "FAIL")
            self.assertEqual("lab freeze" in verdicts["I4"]["detail"], noted, second)
        # Each sign of a freeze counts: a poll a full second late, an observer that skipped two seconds, a stall.
        self.dir = self.dir.with_name("rep-3")
        late_poll = steady(0, 150) + [sample(T0 + 150, 1, 1, docker_lag=2.0)] + steady(151, 200)
        verdicts, _ = self.long_run(late_poll, {149})
        self.assertIn("lab freeze", verdicts["I4"]["detail"])
        self.dir = self.dir.with_name("rep-4")
        verdicts, _ = self.long_run(steady(0, 150) + steady(151, 200), {149})  # the tick at +150 is missing
        self.assertEqual(verdicts["ENV"]["status"], "PASS")
        self.assertIn("lab freeze", verdicts["I4"]["detail"])
        self.dir = self.dir.with_name("rep-5")
        verdicts, result = self.long_run(self.stall_at(150, 3), {151}, self.long_expect(tolerate_stalls=True))
        self.assertIn("lab freeze", verdicts["I4"]["detail"])
        self.assertEqual(result["result"], "FAIL")
        # A poll that is merely most of a second late is not a freeze, and a Docker-heavy scenario has no freeze detection.
        self.dir = self.dir.with_name("rep-6")
        late = [sample(T0 + s, 1, 1, docker_seconds=0.9, docker_lag=1.8 if s % 7 == 0 else 0.0) for s in range(0, 200)]
        verdicts, _ = self.long_run(late, set(range(140, 170)))
        self.assertEqual(verdicts["ENV"]["status"], "PASS")
        self.assertNotIn("lab freeze", verdicts["I4"]["detail"])
        self.dir = self.dir.with_name("rep-7")
        verdicts, _ = self.long_run(self.hiccup_at(150), {149}, self.long_expect(docker_heavy=True))
        self.assertNotIn("lab freeze", verdicts["I4"]["detail"])

    def test_a_dip_must_last_five_seconds_to_fail(self):
        verdicts, _ = self.long_run(steady(0, 200), set(), low=range(100, 104))
        self.assertEqual(verdicts["I4"]["status"], "PASS")
        self.assertEqual(verdicts["I4"]["metrics"]["longest_dip_seconds"], 4)
        self.dir = self.dir.with_name("rep-2")
        verdicts, _ = self.long_run(steady(0, 200), set(), low=range(100, 105))
        self.assertEqual(verdicts["I4"]["status"], "FAIL")

    def test_a_lab_freeze_without_a_load_failure_changes_nothing(self):
        verdicts, _ = self.long_run(self.hiccup_at(150), set())
        self.assertEqual(verdicts["ENV"]["status"], "PASS")
        self.assertEqual(verdicts["I4"]["status"], "PASS")
        # One low (not empty) second beside it: the load check passes on every second, and no note is added.
        self.dir = self.dir.with_name("rep-2")
        verdicts, _ = self.long_run(self.hiccup_at(150), set(), low={149})
        self.assertEqual(verdicts["I4"]["status"], "PASS")
        self.assertEqual(verdicts["I4"]["metrics"]["low_seconds_near_freeze"], 1)
        self.assertNotIn("lab freeze", verdicts["I4"]["detail"])

    def test_a_long_repetition_may_tolerate_short_stalls_but_not_long_ones(self):
        expect = self.long_expect(tolerate_stalls=True)
        # A three-second stall with full load around it: tolerated, and said so.
        verdicts, _ = self.long_run(self.stall_at(150, 3), set(), expect)
        self.assertEqual(verdicts["ENV"]["status"], "PASS")
        self.assertIn("tolerated", verdicts["ENV"]["detail"])
        self.assertEqual(verdicts["ENV"]["metrics"]["stalls_tolerated"], 1)
        self.assertEqual(verdicts["I4"]["status"], "PASS")
        # Without the flag the same evidence is invalid.
        self.dir = self.dir.with_name("rep-2")
        _, result = self.long_run(self.stall_at(150, 3), set())
        self.assertEqual(result["result"], "INVALID")
        # A freeze long enough to threaten a lease renewal is never tolerated.
        self.dir = self.dir.with_name("rep-3")
        verdicts, result = self.long_run(self.stall_at(150, 12), set(), expect)
        self.assertEqual(verdicts["ENV"]["status"], "INVALID")
        self.assertIn("stalled", verdicts["ENV"]["detail"])
        self.assertEqual(result["result"], "INVALID")

    def test_a_scenario_that_could_not_inject_its_fault_is_invalid(self):
        events = [mark("fault_not_as_intended", T0 + 50, detail="a renewal got through")]
        verdicts, result = self.verdicts(timeline=steady(0, 100), events=events)
        self.assertEqual(verdicts["ENV"]["status"], "INVALID")
        self.assertIn("a renewal got through", verdicts["ENV"]["detail"])
        self.assertEqual(result["result"], "INVALID")

    def test_one_missing_docker_reading_does_not_invalidate_a_short_repetition(self):
        short = [sample(T0, 1, 1, docker_seconds=None)] + steady(1, 11)
        verdicts, _ = self.verdicts(timeline=short)
        self.assertEqual(verdicts["ENV"]["status"], "PASS")
        self.dir = self.dir.with_name("rep-2")
        blind = [sample(T0 + s, 1, 1, docker_seconds=None) for s in range(0, 4)] + steady(4, 11)
        verdicts, _ = self.verdicts(timeline=blind)
        self.assertEqual(verdicts["ENV"]["status"], "INVALID")

    def test_runner_error_fails_the_repetition(self):
        rep = write_rep(self.dir, timeline=steady(0, 5))
        meta = json.loads((rep / "meta.json").read_text())
        meta["runner_error"] = "LabError: boom"
        (rep / "meta.json").write_text(json.dumps(meta))
        result = ci.check_rep(rep)
        self.assertEqual(result["result"], "FAIL")
        self.assertEqual([i["id"] for i in result["invariants"][:2]], ["ENV", "RUN"])
        self.assertEqual(result["result"], "FAIL")

    # --- Scale-out (S1..S10, slot-aware I2/I3/I13) -------------------------------
    @staticmethod
    def scaleout_sample(t, slot0_leader=1, slot0_gen=1, slot1_leader=2, slot1_gen=1, *,
                        internal_probe=None, tests=None, scale_state=None, metrics=None,
                        generators=None, slot_leases_override=None):
        rec = sample(t, slot0_leader, slot0_gen, metrics=metrics)
        for name, c in rec["controllers"].items():
            idx = int(name.rsplit("-", 1)[1])
            c["internal_probe"] = (internal_probe or {}).get(idx, 401)
            c["internal_probe_at"] = t
        if generators is not None:
            rec["generators"] = generators
        else:
            rec["generators"] = {
                "generator-1": {"generation": slot0_gen, "owner": OWNER[slot0_leader], "holder": f"controller-{slot0_leader}"},
                "generator-2": {"generation": slot1_gen, "owner": OWNER[slot1_leader], "holder": f"controller-{slot1_leader}"},
            }
        slot_leases = slot_leases_override if slot_leases_override is not None else [
            {"name": "controller-execution-leader", "slot": 0, "owner": OWNER[slot0_leader], "holder": f"controller-{slot0_leader}", "generation": slot0_gen, "expires_in": 25.0},
            {"name": "controller-execution-slot-1", "slot": 1, "owner": OWNER[slot1_leader], "holder": f"controller-{slot1_leader}", "generation": slot1_gen, "expires_in": 25.0},
        ]
        rec["scaleout"] = {
            "at": t,
            "slot_leases": slot_leases,
            "scale_state": scale_state or {"desired_slots": 2, "draining_slots": "[]", "retired_slots": "[]", "retiring_instance_id": ""},
            "tests": tests or [],
        }
        return rec

    def test_scaleout_healthy_multi_slot_passes(self):
        timeline = [
            self.scaleout_sample(T0 + s, tests=[{"id": "run-worker-1", "slot": 1, "placement_state": "in_window", "status": "RUNNING"}])
            for s in range(0, 30)
        ]
        db = {
            "tests": [["run-worker-1", "COMPLETE", "1", "0"]],
            "tests_scaleout": [["run-worker-1", "1", "in_window", "1", OWNER[2], "1", "1", "COMPLETE", "1"]],
            "test_quota_reservations": [["0"]],
            "pod_capacity_reservations": [["0"]],
            "replay_session_leases": [["0"]],
        }
        verdicts, result = self.verdicts(
            timeline=timeline,
            expect={"scaleout": True, "terminal": ["COMPLETE"], "watched_slot": 1, "generator_slots": {"generator-1": 0, "generator-2": 1}},
            target=load_series(80, 0, 30),
            final_test={"status": "COMPLETE", "execution_slot": 1},
            report=self.REPORT.format(count=2400, extra=""),
            database=db,
        )
        self.assertEqual(result["result"], "PASS")
        for sid in ("S1", "S2", "S3", "S4", "S5", "S8", "I2", "I3"):
            self.assertEqual(verdicts[sid]["status"], "PASS", f"{sid}: {verdicts[sid]}")
        # No scale-in, no controller loss, no disable, no earlier build: those rules do not apply.
        for sid in ("S6", "S7", "S9", "S10"):
            self.assertEqual(verdicts[sid]["status"], "NA", f"{sid}: {verdicts[sid]}")

    def test_scaleout_slot_flip_and_dual_slot_generator_fail(self):
        timeline = [
            self.scaleout_sample(T0 + s, tests=[{"id": "run-1", "slot": 1, "placement_state": "in_window", "status": "RUNNING"}])
            for s in range(0, 10)
        ] + [
            self.scaleout_sample(
                T0 + 10,
                tests=[{"id": "run-1", "slot": 2, "placement_state": "in_window", "status": "RUNNING"}],
                generators={
                    "generator-1": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"},
                    "generator-2": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"},
                },
            )
        ]
        verdicts, result = self.verdicts(
            timeline=timeline,
            expect={"scaleout": True, "terminal": ["COMPLETE"]},
            final_test={"status": "COMPLETE", "execution_slot": 1},
            database={"tests": [["run-1", "COMPLETE", "1", "0"]]},
        )
        self.assertEqual(result["result"], "FAIL")
        self.assertEqual(verdicts["S2"]["status"], "FAIL")
        self.assertEqual(verdicts["S3"]["status"], "FAIL")

    def test_scaleout_retiring_holding_slot_and_unauthenticated_internal_fail(self):
        timeline = [
            self.scaleout_sample(
                T0 + s,
                internal_probe={2: 200},
                scale_state={"desired_slots": 1, "draining_slots": "[]", "retired_slots": "[1]", "retiring_instance_id": "controller-2"},
                tests=[{"id": "run-retired", "slot": 1, "placement_state": "in_window", "status": "RUNNING"}],
            )
            for s in range(0, 5)
        ]
        verdicts, _ = self.verdicts(timeline=timeline, expect={"scaleout": True, "forbidden_slot0_controller": "controller-3"})
        self.assertEqual(verdicts["S7"]["status"], "FAIL")
        self.assertEqual(verdicts["S8"]["status"], "FAIL")
        self.assertEqual(verdicts["I3"]["status"], "FAIL")

        self.dir = self.dir.with_name("rep-2")
        bad_legacy = [
            self.scaleout_sample(
                T0 + s,
                slot0_leader=3,
                slot0_gen=2,
            )
            for s in range(0, 5)
        ]
        verdicts2, _ = self.verdicts(timeline=bad_legacy, expect={"scaleout": True, "forbidden_slot0_controller": "controller-3"})
        self.assertEqual(verdicts2["S10"]["status"], "FAIL")

    def test_phased_controller_liveness_and_legacy_404_internal_probe(self):
        # Before controller-3 container exists in Docker, its absent health poll is ignored by I11;
        # once present in containers, failing health for >= 10s fails I11.
        before_created = []
        for s in range(0, 15):
            rec = self.scaleout_sample(T0 + s)
            rec["controllers"]["controller-3"]["health"] = 0
            rec["controllers"]["controller-3"]["internal_probe"] = 404
            del rec["containers"]["controller-3"]
            before_created.append(rec)
        after_created = [self.scaleout_sample(T0 + s, internal_probe={3: 404}) for s in range(15, 25)]
        verdicts_ok, _ = self.verdicts(timeline=before_created + after_created, expect={"scaleout": True, "forbidden_slot0_controller": "controller-3"})
        self.assertEqual(verdicts_ok["I11"]["status"], "PASS")
        self.assertEqual(verdicts_ok["I3"]["status"], "PASS")

        self.dir = self.dir.with_name("rep-phased-fail")
        failed_after = [sample(T0 + s, 1, 1, health={3: 0}) for s in range(0, 12)]
        verdicts_fail, _ = self.verdicts(timeline=failed_after)
        self.assertEqual(verdicts_fail["I11"]["status"], "FAIL")

    def test_phase5_retiring_uuid_s12_s23_s5_s6_s9_and_worker_takeover(self):
        # Rev4-H3: retiring_instance_id with <pod>/<uuid> suffix still matches PostgreSQL holder/owner.
        timeline_h3 = [
            self.scaleout_sample(
                T0 + s,
                scale_state={"desired_slots": 1, "draining_slots": "[]", "retired_slots": "[]",
                             "retiring_instance_id": f"{OWNER[2]}"},
            )
            for s in range(0, 5)
        ]
        verdicts_h3, _ = self.verdicts(timeline=timeline_h3, expect={"scaleout": True})
        self.assertEqual(verdicts_h3["S7"]["status"], "FAIL")

        # Rev4-C1: S12 slot0_lease_with_legacy_running must have expires_in <= 0.
        self.dir = self.dir.with_name("rep-s12-unexpired")
        rep_c1 = write_rep(
            self.dir,
            timeline=[self.scaleout_sample(T0 + s) for s in range(0, 5)],
            expect={"scaleout": True, "forbidden_slot0_controller": "controller-3"},
        )
        meta_c1 = json.loads((rep_c1 / "meta.json").read_text())
        meta_c1["notes"] = {"slot0_lease_with_legacy_running": {"owner": OWNER[1], "expires_in": 6.5}}
        (rep_c1 / "meta.json").write_text(json.dumps(meta_c1))
        verdicts_c1 = {v["id"]: v for v in ci.check_rep(rep_c1)["invariants"]}
        self.assertEqual(verdicts_c1["S10"]["status"], "FAIL")

        meta_c1["notes"] = {"slot0_lease_with_legacy_running": {"owner": OWNER[1], "expires_in": -2.5}}
        (rep_c1 / "meta.json").write_text(json.dumps(meta_c1))
        verdicts_c1_ok = {v["id"]: v for v in ci.check_rep(rep_c1)["invariants"]}
        self.assertEqual(verdicts_c1_ok["S10"]["status"], "PASS")

        # Rev4-C2: S23 scale* returning 409 fails S4; valid concurrent resolution passes S4.
        self.dir = self.dir.with_name("rep-s23-409")
        rep_c2 = write_rep(self.dir, timeline=[self.scaleout_sample(T0 + s) for s in range(0, 5)], expect={"scaleout": True})
        meta_c2 = json.loads((rep_c2 / "meta.json").read_text())
        meta_c2["notes"] = {"s23_quota_race": {"results": {"scale1": 409, "scale2": 409, "start3": 200}, "committed_vusers": 20}}
        (rep_c2 / "meta.json").write_text(json.dumps(meta_c2))
        verdicts_c2 = {v["id"]: v for v in ci.check_rep(rep_c2)["invariants"]}
        self.assertEqual(verdicts_c2["S4"]["status"], "FAIL")

        meta_c2["notes"] = {"s23_quota_race": {"results": {"scale1": 200, "scale2": 400, "start3": 200}, "committed_vusers": 30}}
        (rep_c2 / "meta.json").write_text(json.dumps(meta_c2))
        verdicts_c2_ok = {v["id"]: v for v in ci.check_rep(rep_c2)["invariants"]}
        self.assertEqual(verdicts_c2_ok["S4"]["status"], "PASS")

        # Rev4-H4: S5 detects execution_generation regression; S6 detects disturbed healthy-slot extra test; S9 checks S15 disable cycle.
        self.dir = self.dir.with_name("rep-s5-s6-s9")
        tl_h4 = [
            self.scaleout_sample(T0 + 0, tests=[{"id": "run-1", "slot": 1, "placement_state": "in_window", "execution_generation": 4}]),
            self.scaleout_sample(T0 + 1, tests=[{"id": "run-1", "slot": 1, "placement_state": "in_window", "execution_generation": 2}]),
        ]
        rep_h4 = write_rep(
            self.dir,
            timeline=tl_h4,
            expect={"scaleout": True, "leader_loss": True, "watched_slot": 1, "s9_baseline_verified": True},
        )
        (rep_h4 / "raw" / "test-healthy-0.json").write_text(json.dumps({"id": "healthy-0", "execution_slot": 0, "status": "FAILED"}))
        verdicts_h4 = {v["id"]: v for v in ci.check_rep(rep_h4)["invariants"]}
        self.assertEqual(verdicts_h4["S5"]["status"], "FAIL")
        self.assertEqual(verdicts_h4["S6"]["status"], "FAIL")
        self.assertEqual(verdicts_h4["S9"]["status"], "FAIL")

        # Rev4-M11 & M12: worker observed_takeover is non-negative and multi-test I6 sums report + report-<extra>.
        self.dir = self.dir.with_name("rep-m11-m12")
        tl_m11 = [self.scaleout_sample(T0 + s, slot1_leader=2, slot1_gen=1) for s in range(0, 12)] + [
            self.scaleout_sample(T0 + 12 + s, slot1_leader=3, slot1_gen=2) for s in range(0, 18)
        ]
        for s in range(12, 30):
            tl_m11[s]["scaleout"]["instances"] = [{"id": OWNER[3], "slot": 1, "state": "accepting"}]
        rep_m = write_rep(
            self.dir,
            timeline=tl_m11,
            events=[{"kind": "mark", "name": "leader_loss", "t": T0 + 10.0, "controller": "controller-2", "slot": 1}],
            expect={"scaleout": True, "terminal": ["COMPLETE"], "load": "continuous", "leader_loss": True,
                    "watched_slot": 1, "failover_slots": [0, 1]},
            target=load_series(80, 0, 30),
            final_test={"id": "watched-1", "status": "COMPLETE", "execution_slot": 1,
                        "continuity": {"failovers": [{"generation": 2, "gap_seconds": 2.0, "last_observed_at": "2026-04-20T00:00:10Z"}]}},
            report=self.REPORT.format(count=1200, extra="controller_failover,0,generation,2\n"),
        )
        (rep_m / "raw" / "test-extra-0.json").write_text(json.dumps({
            "id": "extra-0", "execution_slot": 0, "status": "COMPLETE", "continuity": {"failovers": []},
        }))
        (rep_m / "raw" / "report-extra-0.csv").write_text(self.REPORT.format(count=1200, extra=""))
        res_m = ci.check_rep(rep_m)
        verdicts_m = {v["id"]: v for v in res_m["invariants"]}
        self.assertGreaterEqual(res_m["measurements"]["lease_takeover_seconds"], 0.0)
        self.assertGreaterEqual(res_m["measurements"]["takeover_seconds"], 0.0)
        self.assertEqual(res_m["measurements"]["successor"], "controller-3")
        self.assertEqual(verdicts_m["I6"]["status"], "PASS")
        self.assertEqual(verdicts_m["I7"]["status"], "FAIL")  # extra-0 missing failover despite failover_slots=[0,1]

    def test_s15_expired_slot1_holder_reused_as_slot0_passes_s3_and_i2(self):
        # Simulate S15 restart: controller-3 held slot 1 in scale-out phase, then
        # became slot 0 holder on single-slot restart while the expired slot-1
        # lease row still records holder="controller-3". Generators 3 & 4 keep
        # slot 1's exact owner and must resolve to slot 1 rather than matching
        # slot 0 via holder prefix first.
        slot0_before = "controller-2/old-id/abc/1"
        slot1_owner = "controller-3/old-slot1/def/2"
        slot0_after = "controller-3/new-slot0/ghi/1"
        tl = [
            {
                "utc": "2026-12-06T21:06:15Z",
                "t": T0,
                "scaleout": {
                    "at": T0,
                    "instances": [
                        {"id": "controller-2/old-id", "slot": 0, "state": "accepting"},
                        {"id": "controller-3/old-slot1", "slot": 1, "state": "accepting"},
                    ],
                    "slot_leases": [
                        {"slot": 0, "generation": 1, "holder": "controller-2", "owner": slot0_before, "expires_in": 25.0},
                        {"slot": 1, "generation": 2, "holder": "controller-3", "owner": slot1_owner, "expires_in": 25.0},
                    ],
                    "tests": [],
                },
                "generators": {
                    "generator-1": {"generation": 1, "owner": slot0_before},
                    "generator-3": {"generation": 2, "owner": slot1_owner},
                },
            },
            {
                "utc": "2026-12-06T21:06:22Z",
                "t": T0 + 7,
                "scaleout": {
                    "at": T0 + 7,
                    "instances": [
                        {"id": "controller-3/new-slot0", "slot": 0, "state": "accepting"},
                    ],
                    "slot_leases": [
                        {"slot": 0, "generation": 2, "holder": "controller-3", "owner": slot0_after, "expires_in": 29.0},
                        {"slot": 1, "generation": 2, "holder": "controller-3", "owner": slot1_owner, "expires_in": -10.8},
                    ],
                    "tests": [],
                },
                "generators": {
                    "generator-1": {"generation": 2, "owner": slot0_after},
                    "generator-3": {"generation": 2, "owner": slot1_owner},
                },
            },
        ]
        verdicts, _ = self.verdicts(
            timeline=tl,
            expect={"scaleout": True, "load": "any", "terminal": ["COMPLETE"]},
            final_test={"status": "COMPLETE", "execution_slot": 0},
        )
        self.assertEqual(verdicts["I2"]["status"], "PASS", verdicts["I2"])
        self.assertEqual(verdicts["S3"]["status"], "PASS", verdicts["S3"])
        self.assertEqual(verdicts["S3"]["metrics"]["generator_slots"]["generator-3"], 1)

    def _s15_disable_timeline(self):
        slot0_before = "controller-1/old-0/aaa/1"
        slot1_before = "controller-2/old-1/bbb/2"
        slot0_after = "controller-1/new-0/ccc/2"
        return [
            {
                "utc": "2026-12-06T23:43:17Z",
                "t": T0,
                "scaleout": {
                    "at": T0,
                    "instances": [
                        {"id": "controller-1/old-0", "slot": 0, "state": "accepting"},
                        {"id": "controller-2/old-1", "slot": 1, "state": "accepting"},
                    ],
                    "slot_leases": [
                        {"slot": 0, "generation": 1, "holder": "controller-1", "owner": slot0_before, "expires_in": 29.0},
                        {"slot": 1, "generation": 2, "holder": "controller-2", "owner": slot1_before, "expires_in": 29.0},
                    ],
                    "tests": [],
                },
                "generators": {
                    "generator-1": {"generation": 1, "owner": slot0_before},
                    "generator-3": {"generation": 2, "owner": slot1_before},
                },
            },
        ] + [
            {
                "utc": f"2026-12-06T23:43:{25 + i:02d}Z",
                "t": T0 + 8 + i,
                "scaleout": {
                    "at": T0 + 8 + i,
                    "instances": [
                        {"id": "controller-1/new-0", "slot": 0, "state": "accepting"},
                        {"id": "controller-2/new-sby", "slot": None, "state": "standby"},
                    ],
                    "slot_leases": [
                        {"slot": 0, "generation": 3, "holder": "controller-1", "owner": slot0_after, "expires_in": 29.0 - i},
                        {"slot": 1, "generation": 2, "holder": "controller-2", "owner": slot1_before, "expires_in": -8.0 - i},
                    ],
                    "tests": [],
                },
                "generators": {
                    "generator-1": {"generation": 3, "owner": slot0_after},
                    "generator-3": {"generation": 3, "owner": slot0_after},
                },
            }
            for i in range(4)
        ]

    def test_s15_scaleout_disable_reattaches_slot1_generator_to_slot0(self):
        verdicts_ok, _ = self.verdicts(
            timeline=self._s15_disable_timeline(),
            expect={"scaleout": True, "load": "any", "terminal": ["COMPLETE"], "allow_scaleout_disable": True},
            final_test={"status": "COMPLETE", "execution_slot": 0},
        )
        self.assertEqual(verdicts_ok["I2"]["status"], "PASS", verdicts_ok["I2"])
        self.assertEqual(verdicts_ok["S3"]["status"], "PASS", verdicts_ok["S3"])
        self.assertEqual(verdicts_ok["S3"]["metrics"]["generator_slots"]["generator-3"], 0)

    def test_s15_scaleout_disable_switch_without_flag_still_fails(self):
        verdicts_strict, _ = self.verdicts(
            timeline=self._s15_disable_timeline(),
            expect={"scaleout": True, "load": "any", "terminal": ["COMPLETE"]},
            final_test={"status": "COMPLETE", "execution_slot": 0},
        )
        self.assertEqual(verdicts_strict["I2"]["status"], "FAIL")
        self.assertEqual(verdicts_strict["S3"]["status"], "FAIL")


    # --- S3: the observed slot comes from the epoch owner token, not the configuration ----------
    def test_s3_generator_claimed_by_wrong_slot_fails_without_a_switch(self):
        # generator-2 is configured for slot 1 but its epoch names slot 0's owner token in every
        # sample: one owner throughout, the wrong one. Reading the slot from the configuration
        # compared slot 1 with slot 1 and passed.
        generators = {
            "generator-1": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"},
            "generator-2": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"},
        }
        timeline = [self.scaleout_sample(T0 + s, generators=generators) for s in range(0, 10)]
        verdicts, _ = self.verdicts(
            timeline=timeline,
            expect={"scaleout": True, "generator_slots": {"generator-1": 0, "generator-2": 1}},
        )
        self.assertEqual(verdicts["S3"]["status"], "FAIL", verdicts["S3"])
        self.assertIn("generator-2", verdicts["S3"]["detail"])
        self.assertEqual(verdicts["S3"]["metrics"]["generator_slots"], {"generator-1": 0, "generator-2": 0})

    def test_s3_configured_generator_switching_slot_fails(self):
        # The slot-1 generator is claimed by slot 0's term part-way through.
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 5)] + [
            self.scaleout_sample(T0 + s, generators={
                "generator-1": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"},
                "generator-2": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"},
            }) for s in range(5, 10)
        ]
        verdicts, _ = self.verdicts(
            timeline=timeline,
            expect={"scaleout": True, "generator_slots": {"generator-1": 0, "generator-2": 1}},
        )
        self.assertEqual(verdicts["S3"]["status"], "FAIL", verdicts["S3"])
        self.assertIn("switched slot 1 -> 0", verdicts["S3"]["detail"])

    def _healthy_scaleout_rep(self, generators_at=None, slot_leases_at=None):
        """The healthy two-slot repetition of test_scaleout_healthy_multi_slot_passes, with the generator
        epochs or slot lease rows of chosen seconds replaced; returns (verdicts, result)."""
        timeline = []
        for s in range(0, 30):
            kwargs = {}
            if generators_at and s in generators_at:
                kwargs["generators"] = generators_at[s]
            if slot_leases_at and s in slot_leases_at:
                kwargs["slot_leases_override"] = slot_leases_at[s]
            timeline.append(self.scaleout_sample(
                T0 + s, tests=[{"id": "run-worker-1", "slot": 1, "placement_state": "in_window", "status": "RUNNING"}], **kwargs))
        db = {
            "tests": [["run-worker-1", "COMPLETE", "1", "0"]],
            "tests_scaleout": [["run-worker-1", "1", "in_window", "1", OWNER[2], "1", "1", "COMPLETE", "1"]],
            "test_quota_reservations": [["0"]],
            "pod_capacity_reservations": [["0"]],
            "replay_session_leases": [["0"]],
        }
        return self.verdicts(
            timeline=timeline,
            expect={"scaleout": True, "terminal": ["COMPLETE"], "watched_slot": 1, "generator_slots": {"generator-1": 0, "generator-2": 1}},
            target=load_series(80, 0, 30),
            final_test={"status": "COMPLETE", "execution_slot": 1},
            report=self.REPORT.format(count=2400, extra=""),
            database=db,
        )

    def test_s3_epoch_under_a_token_no_slot_lease_named_fails_the_rep(self):
        # For five seconds a third generator carries a claim from controller-3, which never held a
        # slot: a term no slot lease ever named. Every other reading is attributed, which used to make
        # S3 (and the repetition) pass.
        odd = {"generator-1": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"},
               "generator-2": {"generation": 1, "owner": OWNER[2], "holder": "controller-2"},
               "generator-3": {"generation": 1, "owner": OWNER[3], "holder": "controller-3"}}
        verdicts, result = self._healthy_scaleout_rep(generators_at={s: odd for s in range(10, 15)})
        self.assertEqual(verdicts["S3"]["status"], "FAIL", verdicts["S3"])
        self.assertIn("no slot lease named", verdicts["S3"]["detail"])
        self.assertEqual(result["result"], "FAIL")
        self.assertEqual([i["id"] for i in result["invariants"] if i["status"] == "FAIL"], ["S3"])

    def test_s3_token_named_by_two_slot_leases_fails_the_rep(self):
        # Slot 1's owner token shows up on slot 0's lease row too once slot 0 has expired and slot 1's
        # term ended: one term in two slots. Its generator readings were only "unattributed".
        both = [
            {"name": "controller-execution-leader", "slot": 0, "owner": OWNER[2], "holder": "controller-2", "generation": 1, "expires_in": -5.0},
            {"name": "controller-execution-slot-1", "slot": 1, "owner": OWNER[2], "holder": "controller-2", "generation": 1, "expires_in": -5.0},
        ]
        verdicts, result = self._healthy_scaleout_rep(slot_leases_at={29: both})
        self.assertEqual(verdicts["S3"]["status"], "FAIL", verdicts["S3"])
        self.assertIn("named by the leases of slots [0, 1]", verdicts["S3"]["detail"])
        self.assertEqual(result["result"], "FAIL")

    def test_s3_without_any_attributed_reading_leaves_the_rep_inconclusive(self):
        # The generators never carried a claim, so S3 observed nothing; the repetition must not pass.
        unclaimed = {"generator-1": {"generation": 0, "owner": "", "holder": ""},
                     "generator-2": {"generation": 0, "owner": "", "holder": ""}}
        verdicts, result = self._healthy_scaleout_rep(generators_at={s: unclaimed for s in range(0, 30)})
        self.assertEqual(verdicts["S3"]["status"], "INCONCLUSIVE", verdicts["S3"])
        self.assertEqual(result["result"], "INCONCLUSIVE")
        self.assertEqual([i["id"] for i in result["invariants"] if i["status"] in ("FAIL", "INCONCLUSIVE")
                          and i["id"] in ("OUT", "I1", "I2", "I4", "I5", "I8", "S1", "I6")], [])

    # --- S6..S10: a rule that does not apply says NA, not PASS -----------------------------------
    def test_s6_is_na_without_a_single_slot_controller_loss(self):
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 5)]
        verdicts, _ = self.verdicts(timeline=timeline, expect={"scaleout": True, "watched_slot": 1})
        self.assertEqual(verdicts["S6"]["status"], "NA", verdicts["S6"])
        self.dir = self.dir.with_name("rep-dual")
        verdicts_dual, _ = self.verdicts(timeline=timeline, expect={"scaleout": True, "watched_slot": 0,
                                                                    "leader_loss": True, "dual_loss": True})
        self.assertEqual(verdicts_dual["S6"]["status"], "NA", verdicts_dual["S6"])
        self.dir = self.dir.with_name("rep-applies")
        verdicts_ok, _ = self.verdicts(timeline=timeline, expect={"scaleout": True, "watched_slot": 1, "leader_loss": True})
        self.assertEqual(verdicts_ok["S6"]["status"], "PASS", verdicts_ok["S6"])

    def test_s7_is_na_without_scale_in_and_passes_on_a_clean_one(self):
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 5)]
        verdicts, _ = self.verdicts(timeline=timeline, expect={"scaleout": True})
        self.assertEqual(verdicts["S7"]["status"], "NA", verdicts["S7"])
        self.dir = self.dir.with_name("rep-retired")
        retired = [self.scaleout_sample(
            T0 + s, scale_state={"desired_slots": 1, "draining_slots": "[]", "retired_slots": "[1]", "retiring_instance_id": ""},
            slot_leases_override=[{"name": "controller-execution-leader", "slot": 0, "owner": OWNER[1], "holder": "controller-1",
                                   "generation": 1, "expires_in": 25.0}],
            generators={"generator-1": {"generation": 1, "owner": OWNER[1], "holder": "controller-1"}},
        ) for s in range(0, 5)]
        verdicts_ok, _ = self.verdicts(timeline=retired, expect={"scaleout": True})
        self.assertEqual(verdicts_ok["S7"]["status"], "PASS", verdicts_ok["S7"])

    def test_s8_keeps_a_not_applicable_auth_verdict(self):
        from unittest import mock
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 5)]
        na = ci.verdict("I3", "Internal peer auth enforcement", "NA", "not applicable")
        with mock.patch.object(ci, "_i3_scaleout_internal_auth", return_value=na):
            verdicts, _ = self.verdicts(timeline=timeline, expect={"scaleout": True})
        self.assertEqual(verdicts["S8"]["status"], "NA", verdicts["S8"])

    def _rep_with_notes(self, name, timeline, expect, notes, **kwargs):
        self.dir = self.dir.with_name(name)
        rep = write_rep(self.dir, timeline=timeline, expect=expect, **kwargs)
        meta = json.loads((rep / "meta.json").read_text())
        meta["notes"] = notes
        (rep / "meta.json").write_text(json.dumps(meta))
        return {v["id"]: v for v in ci.check_rep(rep)["invariants"]}

    def test_s9_is_na_unless_scale_out_is_disabled(self):
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 5)]
        verdicts, _ = self.verdicts(timeline=timeline, expect={"scaleout": True})
        self.assertEqual(verdicts["S9"]["status"], "NA", verdicts["S9"])

    def test_s9_requires_the_refusal_while_a_worker_runs_a_test(self):
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 5)]
        expect = {"scaleout": True, "s9_baseline_verified": True}
        full = {"refused_rc": 1, "refused_while_running_rc": 1, "baseline_final": "COMPLETE"}
        ok = self._rep_with_notes("rep-s9-ok", timeline, expect, {"s15_disable_cycle": full})
        self.assertEqual(ok["S9"]["status"], "PASS", ok["S9"])
        missing = dict(full)
        del missing["refused_while_running_rc"]
        bad = self._rep_with_notes("rep-s9-missing", timeline, expect, {"s15_disable_cycle": missing})
        self.assertEqual(bad["S9"]["status"], "FAIL", bad["S9"])
        accepted = dict(full, refused_while_running_rc=0)
        bad2 = self._rep_with_notes("rep-s9-accepted", timeline, expect, {"s15_disable_cycle": accepted})
        self.assertEqual(bad2["S9"]["status"], "FAIL", bad2["S9"])

    def test_s9_fails_when_a_worker_lease_is_live_after_the_disable(self):
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 10)]
        expect = {"scaleout": True, "s9_baseline_verified": True}
        note = {"refused_rc": 1, "refused_while_running_rc": 1, "baseline_final": "COMPLETE", "disabled_at": T0 + 5}
        verdicts = self._rep_with_notes("rep-s9-live", timeline, expect, {"s15_disable_cycle": note})
        self.assertEqual(verdicts["S9"]["status"], "FAIL", verdicts["S9"])
        self.assertIn("worker slot lease live after scale-out was disabled", verdicts["S9"]["detail"])

    def test_s10_is_na_without_an_earlier_build(self):
        timeline = [self.scaleout_sample(T0 + s) for s in range(0, 5)]
        verdicts, _ = self.verdicts(timeline=timeline, expect={"scaleout": True})
        self.assertEqual(verdicts["S10"]["status"], "NA", verdicts["S10"])

    def test_s10_fails_when_a_generator_accepts_a_claim_from_the_earlier_build(self):
        legacy = "controller-3/legacy/n3/7"
        before = [self.scaleout_sample(T0 + s) for s in range(0, 5)]
        after = [self.scaleout_sample(T0 + s, generators={
            "generator-1": {"generation": 2, "owner": legacy, "holder": "controller-3"},
            "generator-2": {"generation": 1, "owner": OWNER[2], "holder": "controller-2"},
        }) for s in range(5, 8)]
        verdicts, _ = self.verdicts(timeline=before + after, expect={"scaleout": True, "forbidden_slot0_controller": "controller-3"})
        self.assertEqual(verdicts["S10"]["status"], "FAIL", verdicts["S10"])
        self.assertIn("accepted a claim from earlier-build controller controller-3", verdicts["S10"]["detail"])
        # The earlier build's own claim from before any worker slot existed is not a violation.
        self.dir = self.dir.with_name("rep-s10-before-workers")
        only_slot0 = [{"name": "controller-execution-leader", "slot": 0, "owner": legacy, "holder": "controller-3",
                       "generation": 1, "expires_in": 25.0}]
        baseline = [self.scaleout_sample(T0 + s, slot_leases_override=only_slot0, generators={
            "generator-1": {"generation": 1, "owner": legacy, "holder": "controller-3"}}) for s in range(0, 3)]
        upgraded = [self.scaleout_sample(T0 + s, slot0_gen=2) for s in range(3, 8)]
        verdicts_ok, _ = self.verdicts(timeline=baseline + upgraded, expect={"scaleout": True, "forbidden_slot0_controller": "controller-3"})
        self.assertNotIn("accepted a claim", verdicts_ok["S10"]["detail"], verdicts_ok["S10"])


if __name__ == "__main__":
    unittest.main()


class ScenarioJudgingTest(unittest.TestCase):
    """Pure judging rules inside scenarios.py that decide a scenario's verdict."""

    @classmethod
    def setUpClass(cls):
        import scenarios
        cls.sc = scenarios

    # --- S22: exact "generation":N match in a JSON log line ---------------------------------
    def test_log_field_is_matches_the_exact_number_only(self):
        rotated = ('controller-2: 2026-12-12T06:04:10Z {"msg":"execution generation rotated to rebind generators whose epoch lapsed",'
                   '"previous_generation":2,"generation":3,"handed_over_runs":0}')
        self.assertTrue(self.sc._log_field_is(rotated, "previous_generation", 2))
        self.assertTrue(self.sc._log_field_is(rotated, "generation", 3))
        self.assertFalse(self.sc._log_field_is(rotated, "generation", 2))  # only previous_generation is 2
        self.assertTrue(self.sc._log_field_is('{"msg":"released","generation":2}', "generation", 2))
        self.assertTrue(self.sc._log_field_is('{"generation":2 }', "generation", 2))

    def test_log_field_is_refuses_longer_numbers_and_decimals(self):
        self.assertFalse(self.sc._log_field_is('{"generation":20}', "generation", 2))
        self.assertFalse(self.sc._log_field_is('{"generation":23,"x":1}', "generation", 2))
        self.assertFalse(self.sc._log_field_is('{"generation":2.5}', "generation", 2))
        self.assertFalse(self.sc._log_field_is('{"generation":"2"}', "generation", 2))
        self.assertFalse(self.sc._log_field_is('{"other_generation":2}', "generation", 2))

    def test_log_field_is_refuses_a_number_cut_at_the_end_of_a_line(self):
        # _log_lines cuts lines at 400 characters: "generation":2 may be what is left of "generation":23.
        head = '2026-12-12T06:04:10Z {"msg":"'
        tail = '","generation":2'
        raw = head + "x" * (400 - len(head) - len(tail)) + tail + '3,"handed_over_runs":0}'
        cut = "controller-1: " + raw[:400]  # as _log_lines returns it
        self.assertTrue(cut.endswith('"generation":2'), cut[-30:])
        self.assertTrue(self.sc._log_field_is("controller-1: " + raw, "generation", 23))
        self.assertFalse(self.sc._log_field_is(cut, "generation", 2))

    # --- S16 phase 2: allowed endings ---------------------------------------------------------
    NOT_RESUMED = "controller execution ownership was interrupted before the run completed; this run could not be resumed"

    def test_s16_phase2_allows_a_single_start(self):
        for status in ("COMPLETE", "COMPLETED"):
            outcome, problem = self.sc._s16_phase2_outcome(status, 1, None, "")
            self.assertEqual((outcome, problem), ("started_once", ""))

    def test_s16_phase2_accepts_failed_only_for_the_known_cause_without_running_or_load(self):
        outcome, problem = self.sc._s16_phase2_outcome("FAILED", 0, {}, self.NOT_RESUMED)
        self.assertEqual(problem, "")
        self.assertIn("pending a product decision", outcome)
        outcome, problem = self.sc._s16_phase2_outcome("FAILED", 0, {"10.231.0.23": 0}, self.NOT_RESUMED)
        self.assertEqual(problem, "")

    def test_s16_phase2_rejects_failed_for_another_cause(self):
        for error in ("test_quota_reservations exhausted", "generator target is configured for slot 0 and slot 1", ""):
            outcome, problem = self.sc._s16_phase2_outcome("FAILED", 0, {}, error)
            self.assertEqual(outcome, "not_allowed", error)
            self.assertIn("another cause", problem)

    def test_s16_phase2_rejects_failed_with_load_after_running_or_unmeasured(self):
        _, with_load = self.sc._s16_phase2_outcome("FAILED", 0, {"10.231.0.23": 5}, self.NOT_RESUMED)
        self.assertIn("received load", with_load)
        _, after_run = self.sc._s16_phase2_outcome("FAILED", 1, {}, self.NOT_RESUMED)
        self.assertIn("RUNNING episode", after_run)
        _, unmeasured = self.sc._s16_phase2_outcome("FAILED", 0, None, self.NOT_RESUMED)
        self.assertIn("not measured", unmeasured)

    def test_s16_phase2_rejects_other_endings_and_second_starts(self):
        for status, episodes in (("ABORTED", 0), ("STOPPED", 1), ("CANCELLED", 0), ("", 0), ("RUNNING", 1),
                                 ("COMPLETE", 2), ("COMPLETE", 0)):
            outcome, problem = self.sc._s16_phase2_outcome(status, episodes, {}, self.NOT_RESUMED)
            self.assertEqual(outcome, "not_allowed", (status, episodes))
            self.assertTrue(problem, (status, episodes))
