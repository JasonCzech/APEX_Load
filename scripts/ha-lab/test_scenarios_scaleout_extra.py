"""Unit tests for the judging helpers of S08F and SL1 (scenarios_scaleout_extra.py).

Each check is shown passing on clean evidence and failing on the defect it is
there to catch, so none of them can pass whatever happens.

Run: python3 -m unittest discover -s scripts/ha-lab -p 'test_*.py'
"""
from __future__ import annotations

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import scenarios  # noqa: E402
import scenarios_scaleout_extra as extra  # noqa: E402

SLOTS = {"generator-1": 0, "generator-2": 1, "generator-3": 2}
P0 = "controller-2/aaaa-0001/0123456789abcdef/1"
W1 = "controller-1/bbbb-0002/fedcba9876543210/3"
W2 = "controller-3/cccc-0003/00000000deadbeef/2"
W2B = "controller-4/dddd-0004/1111111111111111/1"


def lease(slot: int, owner: str, generation: int, live: bool = True) -> dict:
    return {"slot": slot, "owner": owner, "generation": generation, "expires_in": 25.0 if live else -1.0}


def record(t: float, leases: list[dict], generators: dict[str, tuple[str, int]]) -> dict:
    return {"t": t, "utc": f"t+{t}", "scaleout": {"slot_leases": leases},
            "generators": {name: {"owner": owner, "generation": gen, "at": t} for name, (owner, gen) in generators.items()}}


class RegistrationTests(unittest.TestCase):
    def test_both_scenarios_register_and_neither_is_skipped(self):
        for sid in ("S08F", "SL1"):
            self.assertIn(sid, scenarios.REGISTRY)
            self.assertFalse(scenarios.REGISTRY[sid].skip_reason)
        self.assertIn("Kubernetes-only", scenarios.REGISTRY["S08F"].title)


class LeaseHolderIdentityTests(unittest.TestCase):
    def test_controller_id_may_contain_a_slash(self):
        self.assertEqual(extra.lease_holder_identity(W1), "controller-1/bbbb-0002")

    def test_malformed_tokens_have_no_identity(self):
        for token in ("", "controller-1", "controller-1/abc/x", "controller-1/xyz!/3", "/0a/1"):
            self.assertEqual(extra.lease_holder_identity(token), "", token)


class GeneratorClaimTests(unittest.TestCase):
    def leases(self, w2: str = W2, w2_generation: int = 4) -> list[dict]:
        return [lease(0, P0, 2), lease(1, W1, 3), lease(2, w2, w2_generation)]

    def test_each_generator_claimed_by_its_own_slot_passes(self):
        records = [record(t, self.leases(), {"generator-1": (P0, 2), "generator-2": (W1, 3), "generator-3": (W2, 4)})
                   for t in range(5)]
        got = extra.generator_claim_violations(records, SLOTS)
        self.assertEqual(got["problems"], [])
        self.assertEqual(got["claimed_readings"], 15)
        self.assertEqual(got["claimed_by"], {"generator-1": [0], "generator-2": [1], "generator-3": [2]})

    def test_a_generator_claimed_by_another_slots_term_fails(self):
        records = [record(0, self.leases(), {"generator-3": (W2, 4)}),
                   record(1, self.leases(), {"generator-3": (W1, 3)})]  # slot 1's term claimed slot 2's generator
        got = extra.generator_claim_violations(records, SLOTS)
        self.assertEqual(got["violations"], 1)
        self.assertIn("generator-3 (a slot 2 generator) was claimed by slot 1's term", got["problems"][0])

    def test_one_owner_token_on_two_slots_fails(self):
        records = [record(0, [lease(1, W1, 3), lease(2, W1, 3)], {"generator-2": (W1, 3)})]
        got = extra.generator_claim_violations(records, SLOTS)
        self.assertIn("the term of slots [1, 2] at once", got["problems"][0])

    def test_a_generation_held_for_the_wrong_owner_fails(self):
        records = [record(0, self.leases(), {}), record(1, self.leases(w2=W2B, w2_generation=5), {}),
                   record(2, self.leases(w2=W2B, w2_generation=5), {"generator-3": (W2, 5)})]
        got = extra.generator_claim_violations(records, SLOTS)
        self.assertIn("holds generation 5 for", got["problems"][0])

    def test_an_adopted_slot_keeps_its_generator(self):
        records = [record(0, self.leases(), {"generator-3": (W2, 4)}),
                   record(1, self.leases(w2=W2B, w2_generation=5), {"generator-3": (W2, 4)}),  # not claimed yet
                   record(2, self.leases(w2=W2B, w2_generation=5), {"generator-3": (W2B, 5)})]
        self.assertEqual(extra.generator_claim_violations(records, SLOTS)["problems"], [])

    def test_an_owner_no_lease_ever_had_fails_only_when_it_persists(self):
        stranger = "controller-9/eeee/0abc/1"
        brief = [record(t, self.leases(), {"generator-2": (stranger if t == 1 else W1, 3)}) for t in range(4)]
        self.assertEqual(extra.generator_claim_violations(brief, SLOTS)["problems"], [])
        lasting = [record(t, self.leases(), {"generator-2": (stranger, 3)}) for t in range(6)]
        got = extra.generator_claim_violations(lasting, SLOTS, unattributed_limit=5)
        self.assertEqual(got["violations"], 1)
        self.assertIn("the owner of no sampled slot lease", got["problems"][0])

    def test_a_repeated_stale_reading_is_counted_once(self):
        stale = {"generator-2": {"owner": W1, "generation": 3, "at": 7.0}}
        records = [{"t": t, "utc": "", "scaleout": {"slot_leases": self.leases()}, "generators": stale} for t in range(4)]
        self.assertEqual(extra.generator_claim_violations(records, SLOTS)["readings"], 1)


ARCHIVE_CSV = """section,key,metric,value
generator_shard,g1,target,slot-2-only:19102
archive_source,slot-2-only:19102,collected,true
archive_source,slot-2-only:19102,generator_id,halab-generator-3
archive_source,slot-2-only:19102,groups,g1; g2
network_phases,host_network:slot-2-only:19102,note,"Counters cover a shared namespace, so they are not attributed."
"""


def run_record(slot: int, *, selected: list[str] | None = None, reported: dict | None = None, shards: list | None = None,
               groups: tuple[str, ...] = ("g1", "g2")) -> dict:
    address = extra.slot_address(slot)
    out = {"id": f"t-{slot}", "status": "COMPLETE", "execution_slot": slot,
           "assignment": {"mode": "specific_hosts", "selected_targets": [address] if selected is None else selected},
           "groups": [{"name": g} for g in groups]}
    if reported is not None:
        out["live_metrics"] = {"generator_resources": reported}
    if shards is not None:
        out["generator_shards"] = shards
    return out


def own_archive(slot: int, groups: list[str] | None = None, generator: str | None = None, target: str | None = None) -> dict:
    return {target or extra.slot_address(slot): {"generator_id": generator or extra.slot_generator(slot), "collected": "true",
                                                 "groups": ["g1", "g2"] if groups is None else groups}}


class RunTargetTests(unittest.TestCase):
    def judge(self, *items: dict) -> list[str]:
        return extra.run_target_violations(list(items))

    def test_the_archive_report_parses_into_sources(self):
        self.assertEqual(extra.parse_archive_sources(ARCHIVE_CSV),
                         {"slot-2-only:19102": {"generator_id": "halab-generator-3", "collected": "true", "groups": ["g1", "g2"]}})
        self.assertEqual(extra.parse_archive_sources(""), {})

    def test_a_run_dispatched_to_and_archived_from_its_own_generator_passes(self):
        self.assertEqual(self.judge({"test_id": "a", "slot": 2, "record": run_record(2), "archive": own_archive(2)}), [])

    def test_a_run_archived_from_another_slots_generator_fails(self):
        wrong = own_archive(2, generator="halab-generator-2", target="slot-1-only:19101")
        got = self.judge({"test_id": "a", "slot": 2, "record": run_record(2), "archive": wrong})
        self.assertTrue(any("names generator halab-generator-2 at slot-1-only:19101" in p for p in got), got)

    def test_a_run_dispatched_to_another_slots_address_fails(self):
        got = self.judge({"test_id": "a", "slot": 2, "record": run_record(2, selected=["slot-1-only:19101"]), "archive": own_archive(2)})
        self.assertTrue(any("dispatched to ['slot-1-only:19101']" in p for p in got), got)

    def test_a_group_with_no_archived_source_fails(self):
        got = self.judge({"test_id": "a", "slot": 1, "record": run_record(1), "archive": own_archive(1, groups=["g1"])})
        self.assertTrue(any("groups ['g2'] have no archived source" in p for p in got), got)

    def test_live_metrics_stand_in_when_the_archive_cannot_be_read(self):
        good = {"halab-generator-2": {"target": "slot-1-only:19101"}}
        bad = {"halab-generator-3": {"target": "slot-2-only:19102"}}
        self.assertEqual(self.judge({"test_id": "a", "slot": 1, "record": run_record(1, reported=good), "archive": {}}), [])
        got = self.judge({"test_id": "a", "slot": 1, "record": run_record(1, reported=bad), "archive": {}})
        self.assertTrue(any("its live metrics names generator halab-generator-3" in p for p in got), got)

    def test_missing_data_fails_instead_of_passing(self):
        # Neither archive nor live metrics: where the run went cannot be determined.
        got = self.judge({"test_id": "a", "slot": 2, "record": run_record(2), "archive": {}})
        self.assertTrue(any("cannot be determined" in p for p in got), got)
        # No dispatch targets on the record.
        record = run_record(2)
        record["assignment"] = {"mode": "specific_hosts"}
        got = self.judge({"test_id": "a", "slot": 2, "record": record, "archive": own_archive(2)})
        self.assertTrue(any("no assignment.selected_targets" in p for p in got), got)
        # No record at all.
        got = self.judge({"test_id": "a", "slot": 2, "record": {}, "archive": own_archive(2)})
        self.assertTrue(any("record unreadable" in p for p in got), got)

    def test_shards_outside_the_runs_slot_fail(self):
        shards = [{"group": "g1", "target": "slot-2-only:19102"}, {"group": "g2", "target": "slot-1-only:19101"}]
        got = self.judge({"test_id": "a", "slot": 2, "record": run_record(2, shards=shards), "archive": own_archive(2)})
        self.assertEqual(got, ["run a (slot 2): generator_shards sent group g2 to slot-1-only:19101"])


def lease_sample(t: float, owners: dict[int, str | None]) -> dict:
    rows = [{"slot": slot, "owner": owner or "", "expires_in": 25.0 if owner else -1.0} for slot, owner in owners.items()]
    return {"t": t, "utc": f"t+{t}", "scaleout": {"slot_leases": rows}}


class SlotAvailabilityTests(unittest.TestCase):
    def timeline(self, slot2: list[str | None]) -> list[dict]:
        return [lease_sample(float(t), {0: P0, 1: W1, 2: owner}) for t, owner in enumerate(slot2)]

    def test_a_steady_soak_passes(self):
        got = extra.slot_availability(self.timeline([W2] * 30), slots=(0, 1, 2), holder_faults=[], drains=[])
        self.assertEqual(got["problems"], [])
        self.assertEqual(got["longest_unheld_s"], {0: 0.0, 1: 0.0, 2: 0.0})

    def test_a_takeover_within_the_bounds_passes(self):
        slot2 = [W2] * 5 + [W2] * 25 + [None] * 5 + [W2B] * 10  # holder killed at t=5, lease expires at 30, taken at 35
        fault = {"slot": 2, "t": 5.0, "owner": W2, "fault": "kill_worker", "round": 1}
        got = extra.slot_availability(self.timeline(slot2), slots=(0, 1, 2), holder_faults=[fault], drains=[])
        self.assertEqual(got["problems"], [])
        self.assertEqual(got["takeovers"][0]["seconds"], 30.0)

    def test_a_slot_unheld_past_the_bound_fails(self):
        slot2 = [W2] * 5 + [None] * (extra.UNHELD_BOUND + 2) + [W2B] * 3
        fault = {"slot": 2, "t": 4.0, "owner": W2, "fault": "kill_worker", "round": 1}
        got = extra.slot_availability(self.timeline(slot2), slots=(0, 1, 2), holder_faults=[fault], drains=[])
        self.assertTrue(any("had no live lease for" in p for p in got["problems"]), got)

    def test_a_slow_or_missing_takeover_fails(self):
        slow = [W2] * (extra.TAKEOVER_BOUND + 5) + [W2B] * 3  # the dead holder's lease outlived the bound
        fault = {"slot": 2, "t": 0.5, "owner": W2, "fault": "pg_cut", "round": 2}
        got = extra.slot_availability(self.timeline(slow), slots=(2,), holder_faults=[fault], drains=[])
        self.assertTrue(any("to get a new term after pg_cut" in p for p in got["problems"]), got)
        never = extra.slot_availability(self.timeline([W2] * 20), slots=(2,), holder_faults=[fault], drains=[])
        self.assertTrue(any("never got a new term" in p for p in never["problems"]), never)

    def test_a_term_change_with_no_fault_on_the_slot_fails(self):
        slot2 = [W2] * 10 + [W2B] * 10
        other = {"slot": 1, "t": 5.0, "owner": W1, "fault": "kill_worker", "round": 1}  # a fault on another slot
        got = extra.slot_availability(self.timeline(slot2), slots=(2,), holder_faults=[other], drains=[])
        self.assertTrue(any("a fault spread to it" in p for p in got["problems"]), got)

    def test_a_drain_window_excuses_the_unheld_slot_and_the_resume_explains_the_new_term(self):
        slot2 = [W2] * 5 + [None] * 40 + [W2B] * 5
        drain = {"slot": 2, "from": 2.0, "to": 44.0}
        got = extra.slot_availability(self.timeline(slot2), slots=(2,), holder_faults=[], drains=[drain])
        self.assertEqual(got["problems"], [])
        late = extra.slot_availability(self.timeline([W2] * 5 + [None] * 40 + [None] * 20 + [W2B]), slots=(2,),
                                       holder_faults=[], drains=[drain])
        self.assertTrue(any("had no live lease for" in p for p in late["problems"]), late)

    def test_no_samples_fails(self):
        got = extra.slot_availability([{"t": 1.0}], slots=(2,), holder_faults=[], drains=[])
        self.assertIn("cannot be judged", got["problems"][-1])


def outcome(slot: int, *, fault_slot: int | None, failovers: int, execution_slot: int | None = None,
            record: dict | None = None) -> dict:
    continuity = {"policy": "continue", "execution_generation": 3}
    if failovers:
        continuity["failovers"] = [{"generation": 4}] * failovers
    rec = {"status": "COMPLETE", "execution_slot": slot if execution_slot is None else execution_slot, "continuity": continuity}
    return {"round": 1, "slot": slot, "test_id": "abcdef12-0000", "fault": "kill_worker", "holder_fault_slot": fault_slot,
            "record": rec if record is None else record}


class RunFailoverTests(unittest.TestCase):
    def test_one_failover_on_the_faulted_slot_and_none_elsewhere_passes(self):
        got = extra.run_failover_violations([outcome(2, fault_slot=2, failovers=1), outcome(1, fault_slot=2, failovers=0),
                                             outcome(0, fault_slot=None, failovers=0)])
        self.assertEqual(got, [])

    def test_a_failover_on_a_healthy_slot_fails(self):
        got = extra.run_failover_violations([outcome(1, fault_slot=2, failovers=1)])
        self.assertIn("recorded 1 failover(s), want 0", got[0])

    def test_a_faulted_slot_run_that_was_not_adopted_once_fails(self):
        self.assertIn("want 1", extra.run_failover_violations([outcome(2, fault_slot=2, failovers=0)])[0])
        self.assertIn("want 1", extra.run_failover_violations([outcome(2, fault_slot=2, failovers=2)])[0])

    def test_the_wrong_slot_or_an_unreadable_record_fails(self):
        self.assertIn("pinned to slot 2", extra.run_failover_violations([outcome(2, fault_slot=None, failovers=0, execution_slot=1)])[0])
        self.assertIn("could not be read", extra.run_failover_violations([outcome(2, fault_slot=None, failovers=0, record={})])[0])
        no_continuity = {"status": "COMPLETE", "execution_slot": 2}
        self.assertIn("no continue-policy continuity block",
                      extra.run_failover_violations([outcome(2, fault_slot=None, failovers=0, record=no_continuity)])[0])


class RecordContinuityTests(unittest.TestCase):
    """S08F judges its two runs with the same rule (L4: no unreadable record, no missing slot)."""

    def test_a_record_without_an_execution_slot_fails(self):
        record = {"status": "COMPLETE", "execution_slot": None, "continuity": {"policy": "continue"}}
        got = extra.record_continuity_problems(record, label="the drained run", want_slot=2, want_failovers=0)
        self.assertEqual(got, ["the drained run: ran on execution_slot None, pinned to slot 2"])

    def test_a_clean_record_passes(self):
        record = {"status": "COMPLETE", "execution_slot": 2, "continuity": {"policy": "continue"}}
        self.assertEqual(extra.record_continuity_problems(record, label="x", want_slot=2, want_failovers=0), [])


class AggregateSlotStatusTests(unittest.TestCase):
    def test_busy_until_every_run_on_the_slot_ended(self):
        self.assertEqual(extra.aggregate_slot_status(1, ["COMPLETE", "COMPLETE"]), "RUNNING")
        self.assertEqual(extra.aggregate_slot_status(0, ["COMPLETE", "RUNNING"]), "RUNNING")
        self.assertEqual(extra.aggregate_slot_status(0, ["COMPLETE", ""]), "RUNNING")
        self.assertEqual(extra.aggregate_slot_status(0, []), "RUNNING")
        self.assertEqual(extra.aggregate_slot_status(0, ["COMPLETE", "COMPLETED"]), "COMPLETE")
        self.assertEqual(extra.aggregate_slot_status(0, ["COMPLETE", "FAILED"]), "FAILED")


class FakeRun:
    """Just enough of run_scenario.Run for _start_soak_run."""

    def __init__(self, start_answers: list[int], status_after_refusal: str):
        self.start_answers = list(start_answers)
        self.status_after_refusal = status_after_refusal
        self.created: list[str] = []
        self.started: list[str] = []
        self.deleted: list[str] = []
        self.extra_tests: list[str] = []
        self.last_answer: dict[str, int] = {}

    def wait_edge(self, timeout=20):
        return True

    def create_test(self, name, **overrides):
        self.created.append(f"{len(self.created) + 1:08d}-0000-0000-0000-000000000000")
        return self.created[-1]

    def start_test(self, test_id):
        self.started.append(test_id)
        self.last_answer[test_id] = self.start_answers.pop(0)
        return self.last_answer[test_id], {"error": "refused"}

    def status_anywhere(self, test_id):
        if test_id in self.deleted:
            return ""
        return "RUNNING" if self.last_answer.get(test_id) in (200, 202) else self.status_after_refusal

    def api(self, method, path, body=None, **kwargs):
        if method == "DELETE":
            self.deleted.append(path.rsplit("/", 1)[1])
        return 200, {}

    def test(self, test_id, via="edge"):
        return {"status": "RUNNING", "execution_slot": 1}


class StartSoakRunTests(unittest.TestCase):
    def setUp(self):
        from unittest import mock
        self.sleep = mock.patch.object(extra.time, "sleep")
        self.sleep.start()

    def tearDown(self):
        self.sleep.stop()

    def test_a_refused_start_leaves_the_test_queued_and_the_same_test_is_retried(self):
        run = FakeRun([409, 200], "QUEUED")
        test_id, _, refusals = extra._start_soak_run(run, "r", 1, "pool")
        self.assertEqual(len(run.created), 1, "a QUEUED test is started again, not replaced")
        self.assertEqual(run.started, [run.created[0]] * 2)
        self.assertEqual(test_id, run.created[0])
        self.assertEqual(len(refusals), 1)
        self.assertEqual(run.deleted, [])

    def test_a_test_that_never_starts_is_deleted_not_left_queued(self):
        run = FakeRun([409] * extra.START_ATTEMPTS, "QUEUED")
        test_id, status, refusals = extra._start_soak_run(run, "r", 1, "pool")
        self.assertEqual((test_id, status), ("", "NOT_STARTED"))
        self.assertEqual(run.deleted, run.created)
        self.assertEqual(len(refusals), extra.START_ATTEMPTS)
        self.assertEqual(run.extra_tests, [])

    def test_a_start_the_refusal_ended_is_replaced(self):
        run = FakeRun([409, 200], "FAILED")
        test_id, _, _ = extra._start_soak_run(run, "r", 1, "pool")
        self.assertEqual(len(run.created), 2)
        self.assertEqual(test_id, run.created[1])
        self.assertIn(run.created[0], run.extra_tests, "the ended test is judged with the rest")

    def test_a_test_taken_despite_an_error_answer_is_followed(self):
        run = FakeRun([503], "INITIALIZING")
        test_id, _, refusals = extra._start_soak_run(run, "r", 1, "pool")
        self.assertEqual(test_id, run.created[0])
        self.assertEqual(len(run.created), 1)
        self.assertEqual(len(refusals), 1)


class Interrupted(Exception):
    """Stands for anything that can land between a fault and its restore (an error, a Ctrl-C)."""


class MarkingRun:
    def __init__(self):
        self.marks: list[str] = []
        self.calls: list[tuple[str, str]] = []

    def mark(self, name, **fields):
        self.marks.append(name)

    def api(self, method, path, body=None, **kwargs):
        self.calls.append((method, path))
        return 200, {"manual_drain_slots": [2], "retired_slots": []}


class FaultRestoreTests(unittest.TestCase):
    """L5: every paired fault restores in a finally, whatever lands between the pair."""

    TERM = {"holder": "controller-3", "owner": W2, "generation": 4, "expires_in": 25.0}

    def setUp(self):
        from unittest import mock
        self.mock = mock
        self.calls: list[str] = []
        self.patches = [mock.patch.object(extra, "_live_terms", return_value={2: self.TERM})]
        for name in ("redis_stop", "redis_start", "kill", "start", "term", "partition", "heal"):
            self.patches.append(mock.patch.object(extra.faults, name, side_effect=self.recorder(name)))
        for patch in self.patches:
            patch.start()

    def tearDown(self):
        for patch in self.patches:
            patch.stop()

    def recorder(self, name):
        def call(*args, **kwargs):
            self.calls.append(name)
            return {"verified": True}
        return call

    def interrupt_sleep(self):
        return self.mock.patch.object(extra.time, "sleep", side_effect=Interrupted("between the pair"))

    def test_redis_is_started_again_when_the_outage_is_interrupted(self):
        with self.interrupt_sleep(), self.assertRaises(Interrupted):
            extra._inject_soak_fault(MarkingRun(), "redis_stop", 1, 0)
        self.assertEqual(self.calls, ["redis_stop", "redis_start"])

    def test_the_link_is_healed_when_the_cut_is_interrupted(self):
        with self.interrupt_sleep(), self.assertRaises(Interrupted):
            extra._inject_soak_fault(MarkingRun(), "pg_cut", 1, 2)
        self.assertEqual(self.calls, ["partition", "heal"])

    def test_the_link_is_healed_even_when_the_partition_itself_fails(self):
        with self.mock.patch.object(extra.faults, "partition", side_effect=Interrupted("half applied")), \
                self.assertRaises(Interrupted):
            extra._inject_soak_fault(MarkingRun(), "pg_cut", 1, 2)
        self.assertEqual(self.calls, ["heal"])

    def test_a_killed_or_terminated_controller_is_started_again(self):
        with self.interrupt_sleep(), self.assertRaises(Interrupted):
            extra._inject_soak_fault(MarkingRun(), "kill_worker", 1, 2)
        self.assertEqual(self.calls, ["kill", "start"])
        self.calls.clear()
        with self.mock.patch.object(extra.faults, "term", side_effect=Interrupted("grace cut short")), \
                self.assertRaises(Interrupted):
            extra._inject_soak_fault(MarkingRun(), "term_worker", 1, 2)
        self.assertEqual(self.calls, ["start"])

    def test_a_completed_fault_restores_once(self):
        with self.mock.patch.object(extra.time, "sleep"):
            extra._inject_soak_fault(MarkingRun(), "redis_stop", 1, 0)
            extra._inject_soak_fault(MarkingRun(), "pg_cut", 1, 2)
        self.assertEqual(self.calls, ["redis_stop", "redis_start", "partition", "heal"])

    def test_a_drained_slot_is_resumed_when_the_drain_round_breaks(self):
        run = MarkingRun()
        with self.mock.patch.object(extra, "drain_sample_slot", side_effect=Interrupted("database gone")), \
                self.assertRaises(Interrupted):
            extra._drain_cycle(run, 2, ["a"], 1, deadline=extra.time.time() + 60)
        self.assertEqual(run.calls, [("POST", "/api/v1/system/controllers/slots/2/drain"),
                                     ("POST", "/api/v1/system/controllers/slots/2/resume")])

    def test_s08f_resumes_its_slot_when_it_breaks(self):
        run = MarkingRun()
        with self.mock.patch.object(extra, "_s08f_body", side_effect=Interrupted("broke after the drain")), \
                self.assertRaises(Interrupted):
            extra.s08f_drain_fixed_mode(run)
        self.assertEqual(run.calls, [("POST", f"/api/v1/system/controllers/slots/{extra.DRAIN_SLOT}/resume")])


class RunsPerSlotTests(unittest.TestCase):
    def test_default_and_the_installation_limit(self):
        import os
        from unittest import mock
        with mock.patch.dict(os.environ, {"HALAB_SOAK_RUNS_PER_SLOT": ""}):
            self.assertEqual(extra.runs_per_slot(), extra.DEFAULT_RUNS_PER_SLOT)
        for bad in ("0", "4", "x"):
            with mock.patch.dict(os.environ, {"HALAB_SOAK_RUNS_PER_SLOT": bad}):
                with self.assertRaises(extra.LabError):
                    extra.runs_per_slot()


class EndStateTests(unittest.TestCase):
    LIVE = {"controller-2/aaaa-0001", "controller-1/bbbb-0002", "controller-3/cccc-0003"}
    RUNNING = {"controller-1", "controller-2", "controller-3", "controller-4"}

    def test_every_slot_held_by_a_live_process_passes(self):
        rows = [(0, P0, True), (1, W1, True), (2, W2, True)]
        self.assertEqual(extra.end_state_violations(rows, self.LIVE, self.RUNNING, (0, 1, 2)), [])

    def test_a_lease_of_a_dead_process_fails(self):
        rows = [(0, P0, True), (1, W1, True), (2, W2, True)]
        got = extra.end_state_violations(rows, self.LIVE - {"controller-3/cccc-0003"}, self.RUNNING - {"controller-3"}, (0, 1, 2))
        self.assertEqual(len(got), 2)
        self.assertTrue(all("slot 2" in p for p in got))

    def test_a_restarted_process_with_its_old_token_still_holding_fails(self):
        rows = [(0, P0, True), (1, W1, True), (2, W2, True)]
        live = (self.LIVE - {"controller-3/cccc-0003"}) | {"controller-3/ffff-0009"}
        got = extra.end_state_violations(rows, live, self.RUNNING, (0, 1, 2))
        self.assertEqual(len(got), 1)
        self.assertIn("no live registry row", got[0])

    def test_an_unheld_slot_fails(self):
        rows = [(0, P0, True), (1, W1, True), (2, W2, False)]
        self.assertEqual(extra.end_state_violations(rows, self.LIVE, self.RUNNING, (0, 1, 2)),
                         ["slot 2 has no live lease at the end"])


def drain_samples(statuses: list[str], drained: list[dict | None], *, retired_from: int | None = None,
                  instances: dict[int, int] | None = None) -> list[dict]:
    out = []
    for index, (status, lease_field) in enumerate(zip(statuses, drained)):
        out.append({"t": float(index), "utc": f"t+{index}", "drained": lease_field, "drained_status": status,
                    "busy": {"owner": W1, "generation": 3, "live": True}, "busy_status": "RUNNING",
                    "manual": [2], "retired": [2] if retired_from is not None and index >= retired_from else [],
                    "slot_instances": (instances or {}).get(index, 0)})
    return out


HELD = {"owner": W2, "generation": 4, "live": True}
GONE = None


class EvaluateDrainTests(unittest.TestCase):
    def judge(self, samples: list[dict], **kwargs) -> dict:
        return extra.evaluate_drain(samples, slot=2, owner=W2, generation=4, busy_owner=W1, busy_generation=3,
                                    min_watch=kwargs.pop("min_watch", 3), registry_grace=kwargs.pop("registry_grace", 2), **kwargs)

    def test_held_until_the_run_ends_then_released_and_left_empty_passes(self):
        samples = drain_samples(["RUNNING"] * 3 + ["COMPLETED"] * 6, [HELD] * 5 + [GONE] * 4, retired_from=4,
                                instances={5: 1, 6: 1})  # the released holder's row clears within the grace
        got = self.judge(samples)
        self.assertEqual(got["problems"], [])
        self.assertEqual(got["released_after_end_s"], 2.0)
        self.assertEqual(got["retired_after_end_s"], 1.0)

    def test_released_while_running_fails(self):
        samples = drain_samples(["RUNNING"] * 3 + ["COMPLETED"] * 4, [HELD, GONE] + [GONE] * 5)
        self.assertTrue(any("lost its lease while its run was RUNNING" in p for p in self.judge(samples)["problems"]))

    def test_retired_while_running_fails(self):
        samples = drain_samples(["RUNNING"] * 3 + ["COMPLETED"] * 5, [HELD] * 4 + [GONE] * 4, retired_from=1)
        self.assertTrue(any("was retired while its run was RUNNING" in p for p in self.judge(samples)["problems"]))

    def test_a_standby_taking_the_drained_slot_fails(self):
        retaken = {"owner": W2B, "generation": 5, "live": True}
        samples = drain_samples(["RUNNING", "COMPLETED", "COMPLETED", "COMPLETED", "COMPLETED", "COMPLETED"],
                                [HELD, HELD, GONE, retaken, retaken, retaken], retired_from=1)
        self.assertTrue(any("was taken again while drained" in p for p in self.judge(samples)["problems"]))

    def test_a_term_change_while_running_fails(self):
        moved = {"owner": W2B, "generation": 5, "live": True}
        samples = drain_samples(["RUNNING", "RUNNING", "COMPLETED", "COMPLETED", "COMPLETED", "COMPLETED", "COMPLETED"],
                                [HELD, moved, moved, GONE, GONE, GONE, GONE], retired_from=2)
        self.assertTrue(any("changed term while drained" in p for p in self.judge(samples)["problems"]))

    def test_an_instance_registered_on_the_slot_after_the_grace_fails(self):
        samples = drain_samples(["RUNNING"] + ["COMPLETED"] * 7, [HELD, HELD] + [GONE] * 6, retired_from=1,
                                instances={6: 1})
        self.assertTrue(any("registered slot 2" in p for p in self.judge(samples)["problems"]))

    def test_never_released_or_failed_run_fails(self):
        never = drain_samples(["RUNNING"] + ["COMPLETED"] * 4, [HELD] * 5, retired_from=2)
        self.assertTrue(any("never released" in p for p in self.judge(never)["problems"]))
        failed = drain_samples(["RUNNING"] + ["FAILED"] * 6, [HELD, HELD] + [GONE] * 5, retired_from=1)
        self.assertTrue(any("ended FAILED" in p for p in self.judge(failed)["problems"]))

    def test_a_lost_drain_mark_or_a_busy_instance_losing_its_slot_fails(self):
        samples = drain_samples(["RUNNING"] + ["COMPLETED"] * 6, [HELD, HELD] + [GONE] * 5, retired_from=1)
        samples[3]["manual"] = []
        samples[0]["busy"] = {"owner": W1, "generation": 3, "live": False}
        problems = self.judge(samples)["problems"]
        self.assertTrue(any("lost its drain mark" in p for p in problems))
        self.assertTrue(any("busy instance lost its own slot's term" in p for p in problems))

    def test_a_short_watch_after_the_release_fails(self):
        samples = drain_samples(["RUNNING", "COMPLETED", "COMPLETED"], [HELD, HELD, GONE], retired_from=1)
        self.assertTrue(any("watched for only" in p for p in self.judge(samples)["problems"]))


class NextFaultTests(unittest.TestCase):
    def test_every_fault_kind_comes_up_once_in_each_bag_and_the_order_is_seeded(self):
        import random
        def draw(seed: str, count: int) -> list[str]:
            rng, bag = random.Random(seed), []
            return [extra.next_fault(rng, bag) for _ in range(count)]
        kinds = len(extra.SOAK_FAULTS)
        first = draw("s", 2 * kinds)
        for start in (0, kinds):
            self.assertEqual(sorted(first[start:start + kinds]), sorted(extra.SOAK_FAULTS))
        self.assertEqual(first, draw("s", 2 * kinds))
        self.assertIn("drain_cycle", extra.SOAK_FAULTS)


class SoakSecondsTests(unittest.TestCase):
    def test_env_overrides_the_profile_and_rejects_nonsense(self):
        class FakeRun:
            profile = {"soak_seconds": 7200}
        import os
        from unittest import mock
        with mock.patch.dict(os.environ, {"HALAB_SOAK_SECONDS": ""}):
            self.assertEqual(extra.soak_seconds(FakeRun()), 7200)
        with mock.patch.dict(os.environ, {"HALAB_SOAK_SECONDS": "600"}):
            self.assertEqual(extra.soak_seconds(FakeRun()), 600)
        for bad in ("ten", "0", "-5"):
            with mock.patch.dict(os.environ, {"HALAB_SOAK_SECONDS": bad}):
                with self.assertRaises(extra.LabError):
                    extra.soak_seconds(FakeRun())


if __name__ == "__main__":
    unittest.main()
