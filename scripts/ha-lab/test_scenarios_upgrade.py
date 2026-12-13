"""Unit tests for the judging helpers of U1 (scenarios_upgrade.py).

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
import scenarios_upgrade as upgrade  # noqa: E402

OLD = "controller-1/aaaa-0001/0123456789abcdef/1"
NEW = "controller-3/cccc-0003/fedcba9876543210/1"


def sample(t: float, owner: str = OLD, generation: int = 4, live: bool = True, renewed_at: float = 0.0,
           status: str = "RUNNING", started_at: str = "2026-12-12 10:00:00+00") -> dict:
    return {"t": t, "owner": owner, "generation": generation, "live": live, "renewed_at": renewed_at,
            "status": status, "started_at": started_at}


def steady(start: float, end: float, **kwargs) -> list[dict]:
    """One sample a second, renewed every 10 s."""
    return [sample(float(t), renewed_at=float(t - t % 10), **kwargs) for t in range(int(start), int(end) + 1)]


class RegistrationTests(unittest.TestCase):
    def test_u1_registers_with_the_mixed_version_expectations(self):
        scenario = scenarios.REGISTRY["U1"]
        self.assertFalse(scenario.skip_reason)
        self.assertEqual(scenario.policies, ("continue",))
        expect = scenario.expectation("continue")
        self.assertTrue(expect["scaleout"])
        self.assertTrue(expect["leader_loss"])
        self.assertEqual(expect["watched_slot"], 0)
        self.assertEqual(expect["load"], "continuous")
        self.assertEqual(expect["allowed_open_statuses"], [])
        # S10 judges a controller that is not slot-aware; U1 has none (see the note at register).
        self.assertNotIn("forbidden_slot0_controller", expect)
        # Step 3b's slot-1 run ends inside the window; step 4 judges the long run's own sources.
        self.assertTrue(expect["sources_may_change"])
        self.assertEqual(scenario.load["duration"], upgrade.U1_DURATION)


class OverrideTests(unittest.TestCase):
    def test_old_fleet_gets_old_images_and_an_empty_peer_addr(self):
        doc = upgrade.override_document("ctl:old", "gen:old", ("controller-1", "controller-2"), ("generator-1",))
        self.assertEqual(doc["services"]["controller-1"]["image"], "ctl:old")
        self.assertEqual(doc["services"]["controller-2"]["environment"], {"APEXLOAD_CONTROLLER_PEER_ADDR": ""})
        self.assertEqual(doc["services"]["generator-1"], {"image": "gen:old"})
        self.assertNotIn("environment", doc["services"]["generator-1"])


class SampleParseTests(unittest.TestCase):
    def test_parses_a_full_row(self):
        line = "U\t" + "\t".join([OLD, "4", "1", "1", "1765533600.5", "RUNNING", "2026-12-12 10:00:00+00",
                                  "4", "0", "0", "118", "0", "1", "1765533601.25"]) + "\n"
        got = upgrade.parse_sample(line, 100.0)
        self.assertEqual(got["owner"], OLD)
        self.assertEqual(got["generation"], 4)
        self.assertTrue(got["live"])
        self.assertEqual(got["schema_version"], 118)
        self.assertEqual(got["guard_slot_aware"], 0)
        self.assertEqual(got["quota_reservations"], 1)
        self.assertEqual(got["t"], 100.0)

    def test_rejects_other_lines(self):
        self.assertIsNone(upgrade.parse_sample("Sat Dec 12 10:00:00 2026 (every 1s)\n", 1.0))
        self.assertIsNone(upgrade.parse_sample("U\tshort\n", 1.0))
        bad = "U\t" + "\t".join([OLD, "four", "1", "1", "1", "RUNNING", "", "4", "0", "0", "118", "0", "0", "1"])
        self.assertIsNone(upgrade.parse_sample(bad, 1.0))


class LeaseKeptTests(unittest.TestCase):
    def test_passes_when_the_old_primary_keeps_and_renews_slot_0(self):
        self.assertEqual(upgrade.lease_kept_problems(steady(100, 160), OLD, 4, 100, 160, renewed_after=105), [])

    def test_fails_on_a_new_owner_a_new_generation_or_an_expired_row(self):
        samples = steady(100, 160)
        samples[30] = dict(samples[30], owner=NEW)
        samples[40] = dict(samples[40], generation=5)
        samples[50] = dict(samples[50], live=False)
        problems = upgrade.lease_kept_problems(samples, OLD, 4, 100, 160)
        self.assertEqual(len(problems), 3)
        self.assertTrue(any(NEW in p for p in problems))
        self.assertTrue(any("generation was 5" in p for p in problems))
        self.assertTrue(any("not live" in p for p in problems))

    def test_fails_when_a_gap_could_hide_a_lost_term(self):
        samples = [s for s in steady(100, 160) if not 120 < s["t"] < 135]
        problems = upgrade.lease_kept_problems(samples, OLD, 4, 100, 160)
        self.assertTrue(any("not sampled for 15.0 s" in p for p in problems))

    def test_fails_without_renewals_after_the_migrations(self):
        samples = [sample(float(t), renewed_at=99.0) for t in range(100, 161)]
        problems = upgrade.lease_kept_problems(samples, OLD, 4, 100, 160, renewed_after=105)
        self.assertEqual(len(problems), 1)
        self.assertIn("renewed slot 0 0 time(s)", problems[0])

    def test_fails_with_no_samples(self):
        self.assertTrue(upgrade.lease_kept_problems([], OLD, 4, 100, 160))


class StatusTests(unittest.TestCase):
    def test_running_throughout_passes_and_a_queued_sample_fails(self):
        samples = steady(100, 120)
        self.assertEqual(upgrade.status_problems(samples, 100, 120), [])
        samples[5] = dict(samples[5], status="QUEUED")
        self.assertIn("QUEUED", upgrade.status_problems(samples, 100, 120)[0])


class ProgressTests(unittest.TestCase):
    def test_steady_load_passes(self):
        totals = {s: 100 for s in range(0, 200)}
        problems, metrics = upgrade.progress_problems(totals, range(10, 30), range(30, 190))
        self.assertEqual(problems, [])
        self.assertEqual(metrics["baseline_rps"], 100)
        self.assertEqual(metrics["min_ratio"], 1.0)

    def test_a_silent_second_fails(self):
        totals = {s: 100 for s in range(0, 200) if s != 77}
        problems, metrics = upgrade.progress_problems(totals, range(10, 30), range(30, 190))
        self.assertEqual(metrics["zero_seconds"], 1)
        self.assertIn("without a request", problems[0])

    def test_a_five_second_dip_fails_and_a_four_second_one_does_not(self):
        totals = {s: (40 if 80 <= s < 84 else 100) for s in range(0, 200)}
        self.assertEqual(upgrade.progress_problems(totals, range(10, 30), range(30, 190))[0], [])
        totals = {s: (40 if 80 <= s < 85 else 100) for s in range(0, 200)}
        problems, metrics = upgrade.progress_problems(totals, range(10, 30), range(30, 190))
        self.assertEqual(metrics["longest_dip_seconds"], 5)
        self.assertIn("for 5 s", problems[0])

    def test_no_baseline_load_fails(self):
        problems, _ = upgrade.progress_problems({}, range(10, 30), range(30, 190))
        self.assertIn("no load", problems[0])


class SingleStartTests(unittest.TestCase):
    def test_one_running_episode_across_a_handoff_passes(self):
        samples = [sample(1, status="QUEUED", started_at=""), sample(2, status="INITIALIZING", started_at="")]
        samples += [sample(float(t)) for t in range(3, 40)]
        samples += [sample(float(t), owner=NEW, generation=5) for t in range(40, 60)]
        samples += [sample(60, owner=NEW, generation=5, status="COMPLETE")]
        problems, summary = upgrade.single_start_problems(samples)
        self.assertEqual(problems, [])
        self.assertEqual(summary["running_episodes"], 1)
        self.assertEqual(summary["slot0_generations_while_running"], [4, 5])
        self.assertEqual(summary["statuses"], ["QUEUED", "INITIALIZING", "RUNNING", "COMPLETE"])

    def test_a_restart_fails_three_ways(self):
        samples = [sample(float(t)) for t in range(1, 10)]
        samples += [sample(10, status="QUEUED", started_at="")]
        samples += [sample(float(t), started_at="2026-12-12 10:05:00+00") for t in range(11, 20)]
        problems, summary = upgrade.single_start_problems(samples)
        self.assertEqual(summary["running_episodes"], 2)
        self.assertTrue(any("went back to QUEUED" in p for p in problems))
        self.assertTrue(any("start time changed" in p for p in problems))
        self.assertTrue(any("RUNNING 2 times" in p for p in problems))

    def test_a_run_never_seen_running_fails(self):
        problems, _ = upgrade.single_start_problems([sample(1, status="QUEUED")])
        self.assertIn("never seen RUNNING", problems[0])


class PostgresLogTests(unittest.TestCase):
    LINES = [
        "2026-12-12T10:00:05.123456789Z 2026-12-12 10:00:05.123 UTC [77] 10.232.0.11(40123) ERROR:  relation \"x\" does not exist",
        "2026-12-12T10:00:05.123456789Z 2026-12-12 10:00:05.123 UTC [77] 10.232.0.11(40123) STATEMENT:  SELECT * FROM x",
        "2026-12-12T10:00:06.000000000Z 2026-12-12 10:00:06.000 UTC [78] 10.232.0.12(40124) ERROR:  duplicate key",
        "2026-12-12T10:00:07.000000000Z 2026-12-12 10:00:07.000 UTC [79] 10.232.0.11(40125) LOG:  process 79 still waiting for RowExclusiveLock",
        "2026-12-12T10:10:00.000000000Z 2026-12-12 10:10:00.000 UTC [80] 10.232.0.11(40126) FATAL:  terminating connection",
        "2026-12-12T09:59:00.000000000Z 2026-12-12 09:59:00.000 UTC [1]  LOG:  database system is ready to accept connections",
    ]

    def test_parses_prefixed_and_unprefixed_lines(self):
        entry = upgrade.parse_pg_line(self.LINES[0])
        self.assertEqual((entry["host"], entry["severity"], entry["pid"]), ("10.232.0.11", "ERROR", 77))
        self.assertAlmostEqual(entry["t"], upgrade.docker_time("2026-12-12T10:00:05Z") + 0.123456789, places=5)
        boot = upgrade.parse_pg_line(self.LINES[5])
        self.assertEqual((boot["host"], boot["severity"]), ("", "LOG"))
        self.assertIsNone(upgrade.parse_pg_line("not a postgres line"))

    def test_only_errors_from_the_named_address_inside_its_window_count(self):
        start = upgrade.docker_time("2026-12-12T10:00:00Z")
        windows = {"10.232.0.11": [(start, start + 60)]}
        got = upgrade.pg_errors(self.LINES, windows)
        self.assertEqual([e["message"] for e in got], ['relation "x" does not exist'])
        # The FATAL at 10:10 is outside the window; widen it and it counts.
        got = upgrade.pg_errors(self.LINES, {"10.232.0.11": [(start, start + 900)]})
        self.assertEqual([e["severity"] for e in got], ["ERROR", "FATAL"])
        self.assertEqual(upgrade.pg_errors(self.LINES, {"10.232.0.99": [(start, start + 900)]}), [])

    def test_controller_addresses_follow_their_toxiproxy(self):
        net = upgrade.halab.NET
        self.assertEqual(upgrade.controller_pg_address("controller-1"), f"10.{net}.0.11")
        self.assertEqual(upgrade.controller_pg_address("controller-4"), f"10.{net}.0.14")


class RollbackProbeTests(unittest.TestCase):
    REFUSAL = ('2026-12-12T10:00:00Z {"time":"2026-12-12T10:00:00Z","level":"ERROR","msg":"database refused",'
               '"cause":"newer_build","detail":"database schema version 118 is newer than supported version 116; '
               'a later build created it"}')

    def test_classifies_each_outcome(self):
        self.assertEqual(upgrade.classify_rollback_probe(False, 1, self.REFUSAL), "refused_schema_version")
        self.assertEqual(upgrade.classify_rollback_probe(True, None, self.REFUSAL), "started")
        self.assertEqual(upgrade.classify_rollback_probe(False, 1, "panic: peer key missing"), "exited_error")
        self.assertEqual(upgrade.classify_rollback_probe(False, 0, "bye"), "exited")


class TransitionTests(unittest.TestCase):
    def test_keeps_only_changes(self):
        rows = [{"t": 1.0, "v": 116, "g": 1}, {"t": 2.0, "v": 116, "g": 1}, {"t": 3.0, "v": 118, "g": 0},
                {"t": 4.0, "v": 118, "g": 1}, {"t": 5.0, "v": 118, "g": 1}]
        got = upgrade.transitions(rows, ("v", "g"))
        self.assertEqual([(r["t"], r["v"], r["g"]) for r in got], [(1.0, 116, 1), (3.0, 118, 0), (4.0, 118, 1)])



class FailoverTests(unittest.TestCase):
    @staticmethod
    def fo(prior: int, generation: int) -> dict:
        return {"prior_generation": prior, "generation": generation}

    def test_adopting_generations_come_from_the_row_while_running(self):
        samples = [{"status": "QUEUED", "execution_generation": 0}, {"status": "RUNNING", "execution_generation": 1},
                   {"status": "RUNNING", "execution_generation": 1}, {"status": "RUNNING", "execution_generation": 2},
                   {"status": "COMPLETE", "execution_generation": 3}]
        self.assertEqual(upgrade.adopting_generations(samples), [1, 2])

    def test_one_adoption_needs_its_failover(self):
        self.assertEqual(upgrade.failover_problems([self.fo(1, 2)], [1, 2]), [])
        problems = upgrade.failover_problems([], [1, 2])
        self.assertEqual(len(problems), 1)
        self.assertIn("records no failover", problems[0])

    def test_a_slot0_term_that_never_adopted_needs_no_entry(self):
        # Slot 0 went 1 -> 2 -> 3, but term 2 was brief and never stamped the run: the row went 1 -> 3.
        self.assertEqual(upgrade.failover_problems([self.fo(1, 3)], [1, 3]), [])

    def test_a_failover_for_another_term_or_without_an_adoption_fails(self):
        self.assertTrue(upgrade.failover_problems([self.fo(1, 3)], [1, 2]))
        self.assertTrue(upgrade.failover_problems([self.fo(1, 2)], [1]))
        self.assertEqual(upgrade.failover_problems([], [1]), [])

    def test_two_adoptions_need_a_chain(self):
        self.assertEqual(upgrade.failover_problems([self.fo(1, 2), self.fo(2, 3)], [1, 2, 3]), [])
        self.assertTrue(upgrade.failover_problems([self.fo(1, 3)], [1, 2, 3]))
        self.assertTrue(upgrade.failover_problems([self.fo(1, 2), self.fo(1, 3)], [1, 2, 3]))
        # An adoption too brief to be sampled is still a link of the chain.
        self.assertEqual(upgrade.failover_problems([self.fo(1, 2), self.fo(2, 3)], [1, 3]), [])
        self.assertTrue(upgrade.failover_problems([self.fo(2, 3)], [1, 3]))


TEST = "0642e99d-8588-4f76-979a-3e500c5a192e"
OTHER = "b7386c04-056d-45f7-a39d-64f8dc866fbb"


def row(t: float, slot: int = 1, state: str = "in_window", generation: int = 7, status: str = "RUNNING") -> str:
    return "\t".join(["P", TEST, status, state, str(slot), str(generation), "1", "owner", "3", "2026-12-12 10:00:00+00",
                      "1", "controller-2/x/1", "2", str(t)])


class RowParseTests(unittest.TestCase):
    def test_parses_a_row_at_the_database_clock(self):
        parsed = upgrade.parse_row(row(1765533600.25))
        self.assertEqual((parsed["t"], parsed["execution_slot"], parsed["slot_generation"]), (1765533600.25, 1, 2))
        self.assertIsNone(upgrade.parse_row("P\tshort"))
        self.assertIsNone(upgrade.parse_row(row(1.0).replace("\t7\t", "\tseven\t")))


class PeerCommandTests(unittest.TestCase):
    REJECT = ('controller-1: 2026-12-12T10:00:01.0Z {"level":"WARN","msg":"internal peer command rejected",'
              '"command":"promotion-wake","source_controller":"controller-3/aa","sender_role":"worker",'
              '"reason":"sender execution lease term has ended or been superseded"}')

    def test_groups_rejections_by_receiver_command_sender_and_reason(self):
        lines = [self.REJECT, self.REJECT, 'controller-1: 2026-12-12T10:00:02.0Z {"level":"INFO","msg":"http request"}',
                 "controller-1: garbage", self.REJECT.replace("controller-3/aa", "controller-4/bb")]
        got = upgrade.peer_rejections(lines)
        self.assertEqual([(g["receiver"], g["sender"], g["count"]) for g in got],
                         [("controller-1", "controller-3", 2), ("controller-1", "controller-4", 1)])
        self.assertEqual(got[0]["command"], "promotion-wake")
        self.assertIn("superseded", got[0]["reason"])

    def test_audit_rows_group_by_direction(self):
        lines = ["C\tpromotion-wake\tdenied\tcontroller-3\tworker\t1\tcontroller-1\t403\tsender execution lease term has ended\t4\t1765533600.5",
                 "C\tgrant-wake\tsuccess\tcontroller-1\tprimary\t0\tcontroller-3\t200\t\t2\t1765533601.0",
                 "C\tgrant-wake\tsuccess\tcontroller-1\tprimary\t0\tcontroller-4\t200\t\t1\t1765533602.0",
                 "C\tbroken"]
        rows = [r for r in (upgrade.parse_audit_row(line) for line in lines) if r]
        self.assertEqual(len(rows), 3)
        versions = {"controller-1": "old", "controller-3": "new", "controller-4": "new"}
        self.assertEqual(upgrade.command_directions(rows, versions),
                         {"worker new -> old": {"denied": 4}, "primary old -> new": {"success": 3}})
        self.assertEqual(upgrade.command_directions(rows[:1], {}), {"worker ? -> ?": {"denied": 4}})


class MixedStartTests(unittest.TestCase):
    def test_each_outcome(self):
        outcome = upgrade.mixed_start_outcome
        self.assertEqual(outcome([202], ["QUEUED", "RUNNING", "COMPLETE"], 1, "COMPLETE"), "completed_once")
        self.assertEqual(outcome([202], ["RUNNING", "QUEUED", "RUNNING"], 2, "RUNNING"), "started_twice")
        self.assertEqual(outcome([202], ["RUNNING", "FAILED"], 1, "FAILED"), "ended_failed")
        self.assertEqual(outcome([202], ["RUNNING"], 1, "RUNNING"), "stuck")
        self.assertEqual(outcome([202], ["QUEUED"], 0, "QUEUED"), "stuck")
        self.assertEqual(outcome([202], ["QUEUED"], 0, "QUEUED", worker_live=False), "queued_without_worker")
        self.assertEqual(outcome([202], ["RUNNING"], 1, "RUNNING", worker_live=False), "stuck")
        self.assertEqual(outcome([202], ["QUEUED", "CANCELLED"], 0, "CANCELLED"), "ended_cancelled")
        self.assertEqual(outcome([503, 503, 503], ["DRAFT"], 0, "DRAFT"), "refused_retryable")
        self.assertEqual(outcome([503, 409], ["DRAFT"], 0, "DRAFT"), "refused")
        self.assertEqual(outcome([], [], 0, ""), "refused")



class LostSourcesTests(unittest.TestCase):
    SERIES = {
        **{t: {"10.0.0.21": 40} for t in range(100, 120)},
        **{t: {"10.0.0.21": 40, "10.0.0.22": 10} for t in range(120, 140)},
        **{t: {"10.0.0.21": 40} for t in range(140, 200)},
    }

    def test_a_run_that_ends_inside_the_window_is_not_lost_when_its_source_is_left_out(self):
        self.assertEqual(upgrade.lost_sources(self.SERIES, range(100, 120), range(190, 200)), [])
        # Over the checker's own window it would be.
        self.assertEqual(upgrade.lost_sources(self.SERIES, range(100, 160), range(190, 200)), ["10.0.0.22"])

    def test_the_long_runs_generator_going_silent_is_lost(self):
        series = {**self.SERIES, **{t: {} for t in range(185, 200)}}
        self.assertEqual(upgrade.lost_sources(series, range(100, 120), range(190, 200)), ["10.0.0.21"])
        # One request in the last ten seconds is enough to count as still sending.
        series[195] = {"10.0.0.21": 1}
        self.assertEqual(upgrade.lost_sources(series, range(100, 120), range(190, 200)), [])



C1, C2, C3 = "10.232.0.11", "10.232.0.12", "10.232.0.13"
NAMES = {C1: "controller-1", C2: "controller-2", C3: "controller-3"}
PRIMARY_OWNER = "controller-1/aa/0123456789abcdef/1"
WORKER_OWNER = "controller-2/bb/fedcba9876543210/2"
LATER_WORKER = "controller-3/cc/00112233445566778/3"
SLOT1_LEASE = (WORKER_OWNER, 5, 1000.0)  # the watched slot's lease as the trigger reads it: holder, generation, expiry
PRIMARY_LEASE = (3, 1000.0)  # the primary's lease generation and expiry


def audit(at: float, client: str, old: tuple, new: tuple, *, op: str = "UPDATE", slot=1, new_slot=None, generation=5,
          old_generation=None, grant_slot=None, old_grant_slot=0, grant_owner="", grant_generation=0,
          query: str = "UPDATE tests SET x = $1 WHERE id = $2", lease: tuple = SLOT1_LEASE, changed=("x",),
          primary_lease: tuple = PRIMARY_LEASE, tx_now=None) -> dict:
    """An audit row as the trigger records it: old/new are (status, placement); `slot` is the
    row's slot before the write and `new_slot` after it (default unchanged); the lease columns
    are the WATCHED slot's lease at the write (slot 1 here), whoever writes and wherever the
    write puts the row."""
    return {"at": at, "tx_now": at if tx_now is None else tx_now, "xid": "1", "client": client, "op": op, "test_id": TEST, "watch_slot": 1,
            "old_status": old[0], "new_status": new[0], "old_placement": old[1], "new_placement": new[1],
            "old_slot": slot, "new_slot": slot if new_slot is None else new_slot, "old_grant_slot": old_grant_slot,
            "new_grant_slot": slot if grant_slot is None else grant_slot,
            "old_generation": generation if old_generation is None else old_generation, "new_generation": generation,
            "new_grant_owner": grant_owner, "new_grant_generation": grant_generation, "slot_owner": lease[0],
            "slot_generation": lease[1], "slot_expires": lease[2], "primary_owner": PRIMARY_OWNER,
            "primary_generation": primary_lease[0], "primary_expires": primary_lease[1],
            "changed": sorted(changed), "query": query}


GRANT = "UPDATE tests SET placement_state = 'granted', intended_slot = $1, grant_slot = $2 WHERE id = $9"
BULK_CLEAR = ("UPDATE tests SET timeslot_id = NULL, capacity_window_start_at = NULL, capacity_window_end_at = NULL "
              "WHERE timeslot_id = $1 AND COALESCE(placement_state, 'unbound') <> 'granted' AND (execution_slot = 0 "
              "OR COALESCE(placement_state, 'unbound') <> 'in_window')")
TIMESLOT_COLS = ("capacity_window_end_at", "capacity_window_start_at", "timeslot_id")


def granted(at: float = 2, **kw) -> dict:
    return audit(at, C1, ("QUEUED", "unbound"), ("QUEUED", "granted"), slot=0, grant_slot=1, generation=0,
                 grant_owner=WORKER_OWNER, grant_generation=5, query=GRANT, **kw)


def clean_window() -> list[dict]:
    return [
        audit(1, C1, ("", ""), ("QUEUED", "unbound"), op="INSERT", slot=0, grant_slot=0, generation=0),
        granted(),
        audit(3, C2, ("QUEUED", "granted"), ("RUNNING", "in_window"), slot=0, new_slot=1, old_grant_slot=1, grant_slot=0,
              old_generation=0),
        audit(4, C2, ("RUNNING", "in_window"), ("RUNNING", "in_window"), grant_slot=0),
        audit(5, C2, ("RUNNING", "in_window"), ("COMPLETE", "in_window"), grant_slot=0),
        audit(6, C2, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), grant_slot=0),
        audit(7, C1, ("COMPLETE", "completed"), ("COMPLETE", "completed"), grant_slot=0),  # after the window: the primary's
    ]


class RowAuditTests(unittest.TestCase):
    def test_parses_an_audit_row(self):
        fields = {"at": "1765533600.5", "tx_now": "1765533600.4", "xid": "901", "client": C1, "op": "UPDATE",
                  "test_id": TEST, "watch_slot": "1", "old_status": "QUEUED", "new_status": "QUEUED",
                  "old_placement": "unbound", "new_placement": "granted", "old_slot": "0", "new_slot": "0",
                  "old_grant_slot": "0", "new_grant_slot": "1", "old_generation": "0", "new_generation": "0",
                  "new_grant_owner": WORKER_OWNER, "new_grant_generation": "5", "slot_owner": WORKER_OWNER,
                  "slot_generation": "5", "slot_expires": "1765533610.25", "slot_acquired": "1765533500.0",
                  "slot_updated": "1765533599.0", "slot_xmin": "7731", "primary_owner": PRIMARY_OWNER,
                  "primary_generation": "3", "primary_expires": "1765533612.0",
                  "changed": "grant_slot,placement_state", "query": GRANT}
        line = "\t".join(["W"] + [fields[k] for k in upgrade.ROW_AUDIT_FIELDS])
        row = upgrade.parse_row_audit(line)
        self.assertEqual((row["at"], row["new_grant_slot"], row["new_placement"], row["slot_expires"], row["slot_generation"]),
                         (1765533600.5, 1, "granted", 1765533610.25, 5))
        self.assertEqual(row["changed"], ["grant_slot", "placement_state"])
        inserted = upgrade.parse_row_audit("\t".join(["W"] + [("" if k in ("old_slot", "slot_expires", "changed") else fields[k])
                                                              for k in upgrade.ROW_AUDIT_FIELDS]))
        self.assertEqual((inserted["old_slot"], inserted["slot_expires"], inserted["changed"]), (None, None, []))
        self.assertIsNone(upgrade.parse_row_audit("W\tshort"))

    def test_the_watch_case_takes_only_test_ids(self):
        self.assertEqual(upgrade.row_audit_watch_case({TEST: 1, OTHER: 2}), f"WHEN '{TEST}' THEN 1 WHEN '{OTHER}' THEN 2")
        with self.assertRaises(upgrade.LabError):
            upgrade.row_audit_watch_case({"x'); DROP TABLE tests; --": 1})

    def test_the_primarys_listed_writes_are_named(self):
        self.assertEqual(upgrade.allowed_primary_write(granted()), "grant")
        void = audit(1, C1, ("QUEUED", "granted"), ("QUEUED", "unbound"), slot=0, grant_slot=0)
        self.assertEqual(upgrade.allowed_primary_write(void), "grant void")
        clear = audit(1, C1, ("RUNNING", "bound_idle"), ("RUNNING", "bound_idle"), query=BULK_CLEAR, changed=TIMESLOT_COLS)
        self.assertEqual(upgrade.allowed_primary_write(clear), "timeslot binding maintenance")
        repair = audit(1, C1, ("RUNNING", "in_window"), ("RUNNING", "in_window"), changed=("timeslot_id",),
                       query="UPDATE tests SET timeslot_id = $1 WHERE id = $2 AND execution_slot = $3")
        self.assertEqual(upgrade.allowed_primary_write(repair), "timeslot binding maintenance")
        # A status write, an archive finalization or a move by the primary is not on the list.
        self.assertEqual(upgrade.allowed_primary_write(audit(1, C1, ("RUNNING", "in_window"), ("COMPLETE", "in_window"))), "")
        self.assertEqual(upgrade.allowed_primary_write(audit(1, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"))), "")

    def test_only_the_bulk_timeslot_statements_count_and_only_when_they_change_timeslot_columns(self):
        single_bind = ("UPDATE tests SET timeslot_id = $1, capacity_window_start_at = $2, capacity_window_end_at = $3 "
                       "WHERE id = $4 AND timeslot_id IS NULL")
        single_release = ("UPDATE tests SET timeslot_id = NULL, capacity_window_start_at = NULL, capacity_window_end_at = NULL "
                          "WHERE id = $1 AND timeslot_id = $2")
        for query in (single_bind, single_release, "UPDATE tests SET timeslot_id = NULL, status = $1 WHERE id = $2"):
            row = audit(1, C1, ("RUNNING", "in_window"), ("RUNNING", "in_window"), query=query, changed=TIMESLOT_COLS)
            self.assertEqual(upgrade.allowed_primary_write(row), "", query)
        # A listed statement whose row change reaches other columns (a trigger, a rewritten
        # statement) is not maintenance.
        wider = audit(1, C1, ("RUNNING", "in_window"), ("RUNNING", "in_window"), query=BULK_CLEAR,
                      changed=TIMESLOT_COLS + ("placement_state",))
        self.assertEqual(upgrade.allowed_primary_write(wider), "")
        # A listed statement that matched the row but changed nothing changes no other column either.
        self.assertEqual(upgrade.allowed_primary_write({**wider, "changed": []}), "timeslot binding maintenance")

    def test_a_reclaim_needs_the_product_statement_a_reclaimable_status_and_an_ended_term(self):
        term = (WORKER_OWNER, 5)
        live = dict(slot_owner=WORKER_OWNER, slot_generation=5, slot_expires=1000.0)
        for query in (RECLAIM, RECLAIM_MATERIALIZED):
            for status in ("SHAKEOUT", "INITIALIZING"):
                row = {**audit(10, C1, (status, "in_window"), ("FAILED", "completed"), query=query,
                               changed=("end_time", "error", "placement_state", "status")), **live}
                self.assertEqual(upgrade.allowed_primary_write(row, term), "", "term still live")
                # Expiry alone is not an ended term (the product ends one in the same transaction first).
                self.assertEqual(upgrade.allowed_primary_write({**row, "slot_expires": 9.0}, term), "", "expired, not ended")
                self.assertEqual(upgrade.allowed_primary_write({**row, "slot_owner": "", "slot_generation": 6}, term),
                                 "reclaim of a pre-execution row", "ended by eviction")
                # Another generation than the one that stamped the row: ended (workerSlotTermEndedInTransaction).
                self.assertEqual(upgrade.allowed_primary_write({**row, "slot_owner": LATER_WORKER, "slot_generation": 6}, term),
                                 "reclaim of a pre-execution row", "new generation")
                # The same generation under another token is not an ended term for the product.
                self.assertEqual(upgrade.allowed_primary_write({**row, "slot_owner": LATER_WORKER}, term), "", "same generation")
                self.assertEqual(upgrade.allowed_primary_write({**row, "slot_owner": "", "slot_expires": None}, term),
                                 "reclaim of a pre-execution row", "lease gone")
        for status in ("SHAKEOUT_REVIEW", "QUEUED", "PENDING", "DRAFT", "RUNNING"):
            row = audit(10, C1, (status, "in_window"), ("FAILED", "completed"), lease=ENDED, query=RECLAIM,
                        changed=("status",))
            self.assertEqual(upgrade.allowed_primary_write(row, term), "", status)

    def test_a_reclaim_that_changes_other_columns_or_uses_another_statement_is_a_violation(self):
        row = audit(10, C1, ("SHAKEOUT", "in_window"), ("FAILED", "completed"), query=RECLAIM, lease=ENDED,
                    changed=("error", "status"))
        self.assertEqual(upgrade.allowed_primary_write(row), "reclaim of a pre-execution row")
        self.assertEqual(upgrade.allowed_primary_write({**row, "changed": ["error", "notes", "status"]}), "")
        self.assertEqual(upgrade.allowed_primary_write({**row, "query": "UPDATE tests SET status = $1, notes = $2 WHERE id = $3"}), "")
        rows = shakeout_window() + [{**row, "changed": ["error", "notes", "status"]}]
        self.assertEqual(len(upgrade.window_writes(rows, 1, NAMES)["violations"]), 1)

    def test_a_clean_window_passes_from_the_grant_to_the_archive(self):
        got = upgrade.window_writes(clean_window(), 1, NAMES)
        self.assertEqual(got["problems"], [])
        self.assertEqual((got["opened_at"], got["closed_at"]), (2, 6))
        self.assertEqual(got["owner_writes"], 4)
        self.assertEqual([w["rule"] for w in got["allowed_primary_writes"]], ["grant"])
        self.assertEqual(got["writes_outside"], 2)
        self.assertEqual([(w["term_owner"], w["term_generation"]) for w in got["windows"]], [("controller-2", 5)])

    def test_the_old_primary_moving_an_in_window_row_off_its_slot_fails(self):
        # The old primary rewrites the in_window slot-1 row to slot 0, no grant, unbound. The
        # trigger reads the WATCHED slot's lease (controller-2), so the writer is not the owner
        # even though the write puts the row on slot 0, and the window's close is judged.
        rows = clean_window()[:4] + [
            audit(4.5, C1, ("RUNNING", "in_window"), ("RUNNING", "unbound"), new_slot=0, grant_slot=0,
                  changed=("execution_slot", "placement_state"))]
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual([v["writer"] for v in got["violations"]], ["controller-1"])
        self.assertIn("slot 0", got["violations"][0]["change"])
        self.assertEqual(got["closed_at"], 4.5)
        self.assertTrue(any("controller-1 wrote the row at" in p for p in got["problems"]))

    def test_the_old_primary_writing_inside_the_window_fails(self):
        rows = clean_window()
        rows.insert(4, audit(4.5, C1, ("RUNNING", "in_window"), ("RUNNING", "in_window"), grant_slot=0))
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual([v["writer"] for v in got["violations"]], ["controller-1"])
        self.assertIn("controller-1 wrote the row", got["problems"][0])

    def test_the_holders_host_with_an_expired_or_newer_lease_is_not_the_owner(self):
        expired = clean_window()
        expired[3] = {**expired[3], "slot_expires": 3.5}
        got = upgrade.window_writes(expired, 1, NAMES)
        self.assertEqual([v.get("why") for v in got["violations"]], ["the slot lease had expired at the transaction start"])
        # Expiry is judged at the transaction start, not at the trigger time.
        late_trigger = clean_window()
        late_trigger[3] = {**late_trigger[3], "at": 4.0, "tx_now": 3.4, "slot_expires": 3.5}
        self.assertEqual(upgrade.window_writes(late_trigger, 1, NAMES)["violations"], [])
        newer = clean_window()
        newer[3] = {**newer[3], "slot_generation": 6}
        got = upgrade.window_writes(newer, 1, NAMES)
        self.assertEqual(len(got["violations"]), 1)
        self.assertIn("not the window's 5", got["violations"][0]["why"])
        # The same host under a new owner token (a restarted controller) is another term.
        restarted = clean_window()
        restarted[4] = {**restarted[4], "slot_owner": "controller-2/bb/fedcba9876543210/3"}
        got = upgrade.window_writes(restarted, 1, NAMES)
        self.assertEqual(len(got["violations"]), 1)
        self.assertIn("another term", got["violations"][0]["why"])

    def test_a_third_controller_writing_inside_the_window_fails_even_with_a_listed_change(self):
        rows = clean_window()
        rows.insert(4, audit(4.5, C3, ("RUNNING", "in_window"), ("RUNNING", "in_window"), grant_slot=0,
                             query=BULK_CLEAR, changed=TIMESLOT_COLS))
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual([v["writer"] for v in got["violations"]], ["controller-3"])

    def test_archive_finalization_by_a_non_owner_counts(self):
        rows = clean_window()
        rows[5] = audit(6, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), grant_slot=0)
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual([v["change"] for v in got["violations"]], ["COMPLETE/in_window -> COMPLETE/completed"])

    def test_a_voided_grant_closes_the_window_with_an_allowed_write(self):
        rows = clean_window()[:2] + [audit(3, C1, ("QUEUED", "granted"), ("QUEUED", "unbound"), slot=0, grant_slot=0)]
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual(got["problems"], [])
        self.assertEqual([w["rule"] for w in got["allowed_primary_writes"]], ["grant", "grant void"])

    def test_every_window_is_judged_including_a_retry_after_a_void(self):
        void = audit(2.5, C1, ("QUEUED", "granted"), ("QUEUED", "unbound"), slot=0, grant_slot=0)
        rows = clean_window()[:2] + [void] + [{**r, "at": r["at"] + 10} for r in clean_window()[1:6]]
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual(got["problems"], [])
        self.assertEqual(len(got["windows"]), 2)
        self.assertEqual((got["opened_at"], got["closed_at"]), (2, 16))
        # A violation in the second window is found.
        rows.insert(6, audit(14.5, C1, ("RUNNING", "in_window"), ("RUNNING", "in_window"), grant_slot=0))
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual([v["utc"] for v in got["violations"]], [upgrade._clock(14.5)])
        self.assertEqual([len(w["violations"]) for w in got["windows"]], [0, 1])

    def test_moving_slot_or_term_inside_the_window_fails(self):
        moved = clean_window()
        moved[3] = {**moved[3], "new_slot": 2}
        self.assertTrue(any("moved to slot 2" in p for p in upgrade.window_writes(moved, 1, NAMES)["problems"]))
        retermed = clean_window()
        retermed[3] = {**retermed[3], "new_generation": 6}
        self.assertTrue(any("5 -> 6" in p for p in upgrade.window_writes(retermed, 1, NAMES)["problems"]))
        stamped_wrong = clean_window()
        stamped_wrong[2] = {**stamped_wrong[2], "new_generation": 4}
        self.assertTrue(any("stamped at generation 4" in p for p in upgrade.window_writes(stamped_wrong, 1, NAMES)["problems"]))

    def test_no_window_or_an_open_one_is_reported(self):
        never = upgrade.window_writes(clean_window()[:1], 1, NAMES)
        self.assertIsNone(never["opened_at"])
        self.assertIn("never entered a window", never["problems"][0])
        still_open = upgrade.window_writes(clean_window()[:4], 1, NAMES)
        self.assertIsNone(still_open["closed_at"])
        self.assertIn("had not closed", still_open["problems"][0])

    def test_an_unknown_client_is_a_violation(self):
        rows = clean_window()
        rows.insert(4, audit(4.5, "127.0.0.1", ("RUNNING", "in_window"), ("RUNNING", "in_window"), grant_slot=0))
        self.assertEqual([v["writer"] for v in upgrade.window_writes(rows, 1, NAMES)["violations"]], ["127.0.0.1"])

    def test_dropped_audit_rows_fail_the_check(self):
        self.assertEqual(upgrade.row_audit_failure_problems({"counted": 0, "logged": 0}), [])
        self.assertTrue(upgrade.row_audit_failure_problems({"counted": 2, "logged": 0, "last_error": "boom"}))
        self.assertTrue(upgrade.row_audit_failure_problems({"counted": 0, "logged": 1, "log_lines": ["x"]}))


PLACEMENT_SET = (", intended_slot = CASE WHEN COALESCE(tests.placement_state, 'unbound') IN ('unbound', 'bound_idle', 'granted') "
                 "THEN tests.execution_slot ELSE tests.intended_slot END, placement_state = CASE WHEN EXISTS (SELECT 1 FROM "
                 "archive_finalization_jobs j WHERE j.test_id = tests.id AND COALESCE(j.refresh_token, '') = '') THEN 'in_window' "
                 "ELSE 'completed' END, grant_slot = 0, grant_owner_id = '', grant_generation = 0, grant_id = '', reserved_vusers = 0")
# The product's two reclaim statements (sqlite_tests.go), as PostgreSQL sees them.
RECLAIM = ("UPDATE tests SET status = $1, end_time = $2, error = $3" + PLACEMENT_SET + " WHERE id = $4 AND execution_slot = $5 "
           "AND COALESCE(execution_generation, 0) = $6 AND COALESCE(placement_state, 'unbound') = 'in_window' "
           "AND status IN ('SHAKEOUT', 'INITIALIZING')")
RECLAIM_MATERIALIZED = ("UPDATE tests SET status = $1, end_time = $2, error = $3" + PLACEMENT_SET +
                        " WHERE id = $4 AND TRIM(COALESCE(materialization_key, '')) = $5 AND execution_slot = $6 "
                        "AND COALESCE(placement_state, 'unbound') = 'in_window' AND COALESCE(execution_generation, 0) = $7 "
                        "AND status IN ('SHAKEOUT', 'INITIALIZING')")
TAKEOVER = ("UPDATE tests SET execution_slot = 0, intended_slot = $1 WHERE id = $2 AND execution_slot = $3 "
            "AND status IN ($4, $5, $6)")
RECLAIM_CLOSE = ("UPDATE tests SET placement_state = 'completed', grant_slot = 0, grant_owner_id = '', grant_generation = 0, "
                 "grant_id = '', reserved_vusers = 0 WHERE id = $1 AND execution_slot = $2 "
                 "AND COALESCE(placement_state, 'unbound') = 'in_window'")
ARCHIVE_CLOSE = ("UPDATE tests SET placement_state = 'completed', reserved_vusers = 0 WHERE id = $1 "
                 "AND COALESCE(placement_state, 'unbound') = 'in_window'")
CHECKPOINT_CLEAR = ("UPDATE tests SET telemetry_checkpoint_json = NULL WHERE id = $1 AND telemetry_checkpoint_json IS NOT NULL "
                    "AND status IN ($2, $3, $4)")
QUOTA = "UPDATE tests SET reserved_vusers = $1 WHERE id = $2"
ENDED = ("", 6, 9.0)  # slot 1's term ended by eviction (only an expired lease is evicted): owner '' and generation + 1


def shakeout_window() -> list[dict]:
    """Granted, stamped while SHAKEOUT, then the worker's term ends."""
    return [
        granted(),
        audit(3, C2, ("QUEUED", "granted"), ("SHAKEOUT", "in_window"), slot=0, new_slot=1, old_grant_slot=1, grant_slot=1,
              old_generation=0),
    ]


class PrimaryTakeoverTests(unittest.TestCase):
    def test_a_reclaim_then_its_close_passes_once_the_term_has_ended(self):
        rows = shakeout_window() + [
            audit(10, C1, ("SHAKEOUT", "in_window"), ("FAILED", "in_window"), query=RECLAIM, lease=ENDED,
                  changed=("end_time", "error", "status")),
            audit(11, C1, ("FAILED", "in_window"), ("FAILED", "completed"), query=RECLAIM_CLOSE, lease=ENDED, grant_slot=0,
                  changed=("grant_slot", "placement_state", "reserved_vusers")),
        ]
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual(got["problems"], [])
        self.assertEqual([w["rule"] for w in got["allowed_primary_writes"]],
                         ["grant", "reclaim of a pre-execution row", "vacant-slot window close"])

    def test_the_vacant_slot_close_needs_a_terminal_row_and_a_dead_lease(self):
        def close(lease, status="FAILED"):
            return shakeout_window() + [
                audit(11, C1, (status, "in_window"), (status, "completed"), query=RECLAIM_CLOSE, lease=lease,
                      grant_slot=0, changed=("placement_state", "reserved_vusers"))]
        # Live lease: a violation.
        self.assertEqual(len(upgrade.window_writes(close(SLOT1_LEASE), 1, NAMES)["violations"]), 1)
        # Expired at the transaction start (no term ended: the product ends none here), or ended: allowed.
        for lease in ((WORKER_OWNER, 5, 9.0), ENDED):
            got = upgrade.window_writes(close(lease), 1, NAMES)
            self.assertEqual(got["violations"], [], lease)
            self.assertEqual(got["allowed_primary_writes"][-1]["rule"], "vacant-slot window close")
        # A non-terminal row on a dead slot is still a violation.
        self.assertEqual(len(upgrade.window_writes(close((WORKER_OWNER, 5, 9.0), status="RUNNING"), 1, NAMES)["violations"]), 1)

    def test_a_move_on_a_vacant_slot_passes_only_on_a_terminal_row_with_a_dead_lease(self):
        folder_only = ("UPDATE tests SET folder_id = $1 WHERE id = $2 AND execution_slot = $3 "
                       "AND COALESCE(placement_state, 'unbound') = 'in_window'")
        with_close = ("UPDATE tests SET folder_id = $1, placement_state = 'completed', grant_slot = 0, grant_owner_id = '', "
                      "grant_generation = 0, grant_id = '', reserved_vusers = 0 WHERE id = $2 AND execution_slot = $3 "
                      "AND COALESCE(placement_state, 'unbound') = 'in_window'")
        term, expired = (WORKER_OWNER, 5), (WORKER_OWNER, 5, 9.0)
        move = audit(11, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), query=folder_only, lease=expired,
                     changed=("folder_id",))
        self.assertEqual(upgrade.allowed_primary_write(move, term), "move on a vacant slot")
        both = audit(11, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), query=with_close, lease=expired,
                     changed=("folder_id", "placement_state", "reserved_vusers"))
        self.assertEqual(upgrade.allowed_primary_write(both, term), "move and close on a vacant slot")
        live = {**move, "slot_expires": 1000.0}
        self.assertEqual(upgrade.allowed_primary_write(live, term), "")
        self.assertEqual(upgrade.allowed_primary_write({**move, "old_status": "RUNNING", "new_status": "RUNNING"}, term), "")
        self.assertEqual(upgrade.allowed_primary_write({**move, "changed": ["folder_id", "name"]}, term), "")
        # Through window_writes: the move closes nothing, the later close does.
        rows = clean_window()[:5] + [{**move, "at": 5.5, "tx_now": 5.5, "slot_expires": 5.0},
                                     {**both, "at": 5.8, "tx_now": 5.8, "slot_expires": 5.0}]
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual(got["problems"], [])
        self.assertEqual([w["rule"] for w in got["allowed_primary_writes"]],
                         ["grant", "move on a vacant slot", "move and close on a vacant slot"])

    def test_the_close_must_be_the_listed_statement_on_a_terminal_row(self):
        wrong = audit(11, C1, ("FAILED", "in_window"), ("FAILED", "completed"), lease=ENDED,
                      query=RECLAIM_CLOSE, changed=("placement_state", "status"))
        self.assertEqual(upgrade.allowed_primary_write(wrong, (WORKER_OWNER, 5)), "")
        running = audit(11, C1, ("RUNNING", "in_window"), ("RUNNING", "completed"), lease=ENDED,
                        query=RECLAIM_CLOSE, changed=("placement_state",))
        self.assertEqual(upgrade.allowed_primary_write(running, (WORKER_OWNER, 5)), "")

    def test_the_archive_statements_pass_only_after_the_takeover_on_an_ended_term(self):
        clear = audit(20, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), query=CHECKPOINT_CLEAR, lease=ENDED,
                      slot=0, changed=("telemetry_checkpoint_json",))
        close = audit(21, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), query=ARCHIVE_CLOSE, lease=ENDED,
                      slot=0, changed=("placement_state", "reserved_vusers"))
        self.assertEqual(upgrade.allowed_primary_write(clear), "archive finalization takeover")
        self.assertEqual(upgrade.allowed_primary_write(close), "archive finalization takeover")
        self.assertEqual(upgrade.allowed_primary_write({**close, "changed": ["placement_state", "status"]}), "")
        # Still on the worker slot (no takeover move first): not allowed, even with the term ended.
        self.assertEqual(upgrade.allowed_primary_write({**close, "old_slot": 1, "new_slot": 1}), "")
        rows = clean_window()[:5] + [{**close, "old_slot": 1, "new_slot": 1}]
        self.assertEqual(len(upgrade.window_writes(rows, 1, NAMES)["violations"]), 1)

    def test_a_live_new_holder_refuses_every_takeover_and_vacant_write(self):
        live_new = (LATER_WORKER, 6, 1000.0)  # controller-3 holds slot 1 live: not ended, not vacant
        takeover = audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), lease=live_new, new_slot=0,
                         changed=("execution_slot", "intended_slot"),
                         query="UPDATE tests SET execution_slot = 0, intended_slot = $1 WHERE id = $2 AND execution_slot = $3 "
                               "AND status IN ($4, $5)")
        folder = audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), lease=live_new, changed=("folder_id",),
                       query="UPDATE tests SET folder_id = $1 WHERE id = $2 AND execution_slot = $3 "
                             "AND COALESCE(placement_state, 'unbound') = 'in_window'")
        release = audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), lease=live_new, query=RECLAIM_CLOSE,
                        changed=("placement_state", "reserved_vusers"))
        archive = audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), lease=live_new, slot=0,
                        query=ARCHIVE_CLOSE, changed=("placement_state", "reserved_vusers"))
        for name, row in (("takeover", takeover), ("folder", folder), ("release", release), ("archive", archive)):
            self.assertEqual(upgrade.allowed_primary_write(row, (WORKER_OWNER, 5)), "", name)
            got = upgrade.window_writes(clean_window()[:5] + [row], 1, NAMES)
            self.assertEqual(len(got["violations"]), 1, name)

    def test_a_takeover_then_its_finalization_passes_through_window_writes(self):
        # Turning off the takeover tracking fails this: the move to slot 0 would be reported,
        # and the finalization on slot 0 judged against slot 1's (ended) lease.
        rows = clean_window()[:5] + [
            audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), query=TAKEOVER, lease=ENDED, new_slot=0,
                  grant_slot=0, changed=("execution_slot", "intended_slot")),
            # A new holder takes slot 1 meanwhile: the row is on slot 0 now, its writes are the primary's.
            audit(11, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), query=CHECKPOINT_CLEAR, slot=0, grant_slot=0,
                  lease=(LATER_WORKER, 7, 1000.0), changed=("telemetry_checkpoint_json",)),
            audit(12, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), query=ARCHIVE_CLOSE, slot=0, grant_slot=0,
                  lease=(LATER_WORKER, 7, 1000.0), changed=("placement_state", "reserved_vusers")),
        ]
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual(got["problems"], [])
        self.assertEqual(got["windows"][0]["taken_over_at"], 10)
        self.assertEqual(got["closed_at"], 12)
        self.assertEqual(got["owner_writes"], 3)
        self.assertEqual([w["rule"] for w in got["allowed_primary_writes"]],
                         ["grant", "archive takeover to slot 0", "archive finalization takeover",
                          "archive finalization takeover"])
        # Another controller writing after the takeover is still a violation.
        rows.insert(6, audit(10.5, C3, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), slot=0, grant_slot=0))
        self.assertEqual([v["writer"] for v in upgrade.window_writes(rows, 1, NAMES)["violations"]], ["controller-3"])

    def test_an_expired_but_not_ended_lease_is_not_an_ended_term(self):
        self.assertFalse(upgrade.slot_term_ended_exactly(audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"),
                                                               lease=(WORKER_OWNER, 5, 9.0))))
        self.assertTrue(upgrade.slot_term_ended_exactly(audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"),
                                                              lease=ENDED)))

    def test_a_lease_acquired_or_renewed_during_the_statement_is_inconclusive_not_a_violation(self):
        takeover = audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "in_window"), lease=(LATER_WORKER, 6, 1000.0),
                         new_slot=0, tx_now=9.8, changed=("execution_slot", "intended_slot"), query=TAKEOVER)
        release = audit(10, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), lease=(WORKER_OWNER, 5, 1000.0),
                        tx_now=9.8, query=RECLAIM_CLOSE, changed=("placement_state", "reserved_vusers"))
        cases = (("acquired", takeover, {"slot_acquired": 9.9, "slot_updated": 9.9}),
                 ("renewed in place", release, {"slot_acquired": 1.0, "slot_updated": 9.9}))
        for name, row, stamps in cases:
            # The lease did not change during the statement: a live lease is a violation.
            settled = {**row, "slot_acquired": 1.0, "slot_updated": 9.0}
            got = upgrade.window_writes(clean_window()[:5] + [settled], 1, NAMES)
            self.assertEqual((len(got["violations"]), got["inconclusive"]), (1, []), name)
            # It changed after tx_now: inconclusive, recorded, not a violation.
            got = upgrade.window_writes(clean_window()[:5] + [{**row, **stamps}], 1, NAMES)
            self.assertEqual(got["violations"], [], name)
            self.assertEqual([i["why"] for i in got["inconclusive"]], ["inconclusive: lease changed during the statement"], name)
        # A write no dead lease would allow stays a violation even when the lease changed.
        status_write = audit(10, C1, ("RUNNING", "in_window"), ("COMPLETE", "in_window"), tx_now=9.8)
        got = upgrade.window_writes(clean_window()[:4] + [{**status_write, "slot_updated": 9.9}], 1, NAMES)
        self.assertEqual((len(got["violations"]), got["inconclusive"]), (1, []))

    def test_the_vacant_check_is_judged_at_the_trigger_time(self):
        row = audit(10.6, C1, ("COMPLETE", "in_window"), ("COMPLETE", "completed"), query=RECLAIM_CLOSE, tx_now=10.0,
                    lease=(WORKER_OWNER, 5, 10.5), changed=("placement_state", "reserved_vusers"))
        self.assertEqual(upgrade.allowed_primary_write(row, (WORKER_OWNER, 5)), "vacant-slot window close")
        self.assertEqual(upgrade.allowed_primary_write({**row, "at": 10.4}, (WORKER_OWNER, 5)), "")

    def test_a_quota_write_passes_at_any_time_but_only_on_the_reservation_column(self):
        quota = audit(5, C1, ("RUNNING", "in_window"), ("RUNNING", "in_window"), query=QUOTA, changed=("reserved_vusers",))
        self.assertEqual(upgrade.allowed_primary_write(quota, (WORKER_OWNER, 5)), "quota reservation write")
        with_status = {**quota, "new_status": "STOPPING", "changed": ["reserved_vusers", "status"]}
        self.assertEqual(upgrade.allowed_primary_write(with_status, (WORKER_OWNER, 5)), "")
        rows = clean_window()
        rows.insert(4, {**with_status, "at": 4.5})
        self.assertEqual([v["utc"] for v in upgrade.window_writes(rows, 1, NAMES)["violations"]], [upgrade._clock(4.5)])

    def test_a_listed_write_needs_an_unexpired_primary_lease_at_the_transaction_start(self):
        quota = audit(5, C1, ("RUNNING", "in_window"), ("RUNNING", "in_window"), query=QUOTA, changed=("reserved_vusers",),
                      primary_lease=(3, 4.9))
        rows = clean_window()
        rows.insert(4, {**quota, "at": 5.2, "tx_now": 5.0})  # the trigger ran later still; tx start is what counts
        self.assertEqual([v.get("why") for v in upgrade.window_writes(rows, 1, NAMES)["violations"]],
                         ["the primary's lease had expired at the transaction start"])
        rows[4] = {**rows[4], "primary_expires": 9.0}
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual(got["violations"], [])
        # The primary's lease expires between the transaction start and the trigger: judged at the start, it passes.
        rows[4] = {**rows[4], "tx_now": 5.0, "at": 5.4, "primary_expires": 5.2}
        got = upgrade.window_writes(rows, 1, NAMES)
        self.assertEqual(got["violations"], [])
        self.assertEqual([w["rule"] for w in got["allowed_primary_writes"]], ["grant", "quota reservation write"])


class LongRunLoadTests(unittest.TestCase):
    LONG, OTHER_GEN = "10.232.0.21", "10.232.0.22"

    def series(self, long_rate, other_rate: int = 32, window=range(150, 170)) -> dict:
        out = {t: {self.LONG: 80} for t in range(100, 200)}
        for t in window:
            out[t] = {self.LONG: long_rate(t) if callable(long_rate) else long_rate, self.OTHER_GEN: other_rate}
        return out

    def judge(self, series: dict) -> list[str]:
        return upgrade.long_run_load_problems(series, range(110, 140), range(110, 140), range(141, 180))[0]

    def test_steady_long_run_passes_beside_another_run(self):
        self.assertEqual(self.judge(self.series(80)), [])

    def test_another_runs_load_does_not_mask_a_slow_long_run(self):
        series = self.series(10)
        # Summed over every source, 42 req/s clears the 40 req/s floor every second ...
        totals = {t: sum(c.values()) for t, c in series.items()}
        self.assertEqual(upgrade.progress_problems(totals, range(110, 140), range(141, 180))[0], [])
        # ... but the long run's own generator was at 10 req/s for 20 s.
        self.assertIn("under 50%", self.judge(series)[0])

    def test_another_runs_load_does_not_mask_a_stall(self):
        series = self.series(lambda t: 0 if 155 <= t < 159 else 80)
        totals = {t: sum(c.values()) for t, c in series.items()}
        self.assertEqual(upgrade.progress_problems(totals, range(110, 140), range(141, 180))[0], [])
        self.assertIn("4 second(s) without a request", self.judge(series)[0])

    def test_no_long_run_source_fails(self):
        self.assertTrue(upgrade.long_run_load_problems({}, range(110, 140), range(110, 140), range(141, 180))[0])


if __name__ == "__main__":
    unittest.main()


class StopAtCompose(Exception):
    pass


class NewImageNamingTests(unittest.TestCase):
    """U1 names its new images the way the lab resolves them (lab.image_setting)."""

    def test_new_images_follow_the_shell_over_lab_env(self):
        import os
        import tempfile
        import types
        from unittest import mock

        lab_env = {"HALAB_CONTROLLER_IMAGE": "apexload-halab-controller:from-env-file",
                   "HALAB_GENERATOR_IMAGE": "apexload-halab-generator:from-env-file"}
        with tempfile.TemporaryDirectory() as raw, \
                mock.patch.object(upgrade.halab, "load_env", return_value=dict(lab_env)), \
                mock.patch.dict(os.environ, {"HALAB_CONTROLLER_IMAGE": "apexload-halab-controller:from-shell"}), \
                mock.patch.object(upgrade, "_image_id", side_effect=lambda ref: "sha256:" + ref), \
                mock.patch.object(upgrade, "_compose_with", side_effect=StopAtCompose):
            run = types.SimpleNamespace(raw=Path(raw), notes={})
            with self.assertRaises(StopAtCompose):  # the images are named before the stack is touched
                upgrade._u1_up(run)
        self.assertEqual(run.u1["new_controller"], "apexload-halab-controller:from-shell")
        self.assertEqual(run.u1["new_generator"], "apexload-halab-generator:from-env-file")
        self.assertEqual(run.notes["u1"]["images"]["new"]["controller"], "apexload-halab-controller:from-shell")
