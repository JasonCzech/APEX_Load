"""Unit tests for scenarios in scenarios.py: K3 and the L2 soak length.

K3, every controller on a different wrapping key (HA-05 as fixed): the survivors of the leader's death refuse leadership, so the scenario first checks that
nobody is admitted and the lease does not move, then repairs the keys the way the
refusal tells an operator to, and requires a leader afterwards.

Run: python3 -m unittest discover -s scripts/ha-lab -p 'test_*.py'
"""
from __future__ import annotations

import os
import subprocess
import sys
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import scenarios  # noqa: E402


class FakeRun:
    def __init__(self, admissions):
        self.profile = {"fault_at": 0}
        self.failures: list[str] = []
        self.notes: dict = {}
        self.marks: list[tuple[str, dict]] = []
        self._admissions = list(admissions)

    def at(self, _seconds):
        pass

    def leader(self, _timeout=90):
        return "controller-1"

    def mark(self, name, **fields):
        self.marks.append((name, fields))

    def wait_new_leader(self, _previous, timeout=120):
        return self._admissions.pop(0), timeout


def logs(text):
    return subprocess.CompletedProcess([], 0, stdout=text, stderr="")


class K3Tests(unittest.TestCase):
    def setUp(self):
        keys = {f"HALAB_WRAPPING_KEY_{i}": f"key-{i}" for i in (1, 2, 3)}
        patcher = mock.patch.dict(os.environ, keys)
        patcher.start()
        self.addCleanup(patcher.stop)

    def inject(self, admissions, generations=(1, 1), log_text=scenarios.K3_REFUSAL, rows=None):
        run = FakeRun(admissions)
        rows = [{"generation": g} for g in generations] if rows is None else rows
        with mock.patch.object(scenarios.lab, "lease_row", side_effect=rows), \
                mock.patch.object(scenarios.time, "sleep"), \
                mock.patch.object(scenarios.faults, "kill") as kill, \
                mock.patch.object(scenarios.halab, "run", return_value=logs(log_text)), \
                mock.patch.object(scenarios.halab, "compose") as compose, \
                mock.patch.object(scenarios.halab, "record_event"), \
                mock.patch.object(scenarios.halab, "container_state", return_value={"running": True}), \
                mock.patch.object(scenarios.halab, "active_controllers", return_value=("controller-1", "controller-2", "controller-3")):
            scenarios.k3_mismatched(run)
        return run, kill, compose

    def test_refusal_then_repair_passes(self):
        run, kill, compose = self.inject([None, "controller-2"])
        self.assertEqual(run.failures, [])
        kill.assert_called_once_with("controller-1")
        args = compose.call_args.args
        self.assertIn("--force-recreate", args)
        self.assertEqual(args[-2:], ("controller-2", "controller-3"))
        # The survivors get the dead leader's key: the one the installation knows.
        self.assertEqual(os.environ["HALAB_WRAPPING_KEY_2"], "key-1")
        self.assertEqual(os.environ["HALAB_WRAPPING_KEY_3"], "key-1")
        self.assertIn("wrapping_keys_repaired", [name for name, _ in run.marks])

    def test_a_controller_admitted_with_an_unknown_key_fails(self):
        run, _, _ = self.inject(["controller-2", "controller-2"])
        self.assertTrue(any("was admitted with a wrapping key" in f for f in run.failures), run.failures)

    def test_a_lease_that_moves_during_the_hold_fails(self):
        run, _, _ = self.inject([None, "controller-3"], generations=(1, 4))
        self.assertTrue(any("lease moved from generation 1 to 4" in f for f in run.failures), run.failures)

    def test_a_failed_lease_read_after_the_hold_is_retried_not_a_move(self):
        run, _, _ = self.inject([None, "controller-2"], rows=[{"generation": 1}, None, None, {"generation": 1}])
        self.assertEqual(run.failures, [])
        self.assertEqual(run.notes["k3_lease_generation"], {"before_loss": 1, "after_hold": 1})

    def test_a_lease_that_cannot_be_read_after_the_hold_is_a_lab_error(self):
        with self.assertRaises(scenarios.LabError):
            self.inject([None, "controller-2"], rows=[{"generation": 1}] + [None] * scenarios.K3_LEASE_READ_ATTEMPTS)

    def test_a_survivor_that_does_not_say_why_fails(self):
        run, _, _ = self.inject([None, "controller-2"], log_text="nothing relevant")
        self.assertEqual(len([f for f in run.failures if "did not log" in f]), 2, run.failures)

    def test_no_leader_after_the_repair_fails(self):
        run, _, _ = self.inject([None, None])
        self.assertTrue(any("after the survivors were given" in f for f in run.failures), run.failures)

    def test_expectation_still_requires_the_run_to_end_and_the_lab_to_converge(self):
        expect = scenarios.REGISTRY["K3"].expectation("continue")
        self.assertEqual(expect["terminal"], ["FAILED"])
        self.assertEqual(expect["convergence_bound"], 240)


class L2SoakLengthTests(unittest.TestCase):
    """L2 honours HALAB_SOAK_SECONDS like SL1, so a driver with a time limit can run it."""

    def soak(self, env):
        run = FakeRun([])
        run.profile = dict(scenarios.REGISTRY["L2"].load)
        run.seed_script = lambda: "script"
        clock = iter([1000.0] + [10_000_000.0] * 20)  # the soak's end is computed, then already passed
        with mock.patch.dict(os.environ, env), mock.patch.object(scenarios.time, "time", side_effect=lambda: next(clock)):
            scenarios.l2_soak(run)
        return run

    def test_default_is_two_hours(self):
        self.assertEqual(self.soak({"HALAB_SOAK_SECONDS": ""}).notes["soak_seconds"], 7200)

    def test_environment_shortens_the_soak(self):
        run = self.soak({"HALAB_SOAK_SECONDS": "1800"})
        self.assertEqual(run.notes["soak_seconds"], 1800)
        self.assertEqual(run.notes["soak_runs"], [])


if __name__ == "__main__":
    unittest.main()


class ControllerImageNamingTests(unittest.TestCase):
    """One-shot controllers (K1, S15) run the image the lab resolves (lab.image_setting)."""

    def run_capturing(self, call):
        import os
        import subprocess
        from unittest import mock

        seen = []

        def fake_run(args, check=False, **_kwargs):
            seen.append(list(args))
            return subprocess.CompletedProcess(args, 1, stdout="", stderr="APEXLOAD_STORE=postgres")

        lab_env = {"HALAB_CONTROLLER_IMAGE": "apexload-halab-controller:from-env-file", "HALAB_POSTGRES_PASSWORD": "x",
                   "HALAB_WRAPPING_KEY": "k"}
        with mock.patch.object(scenarios.halab, "load_env", return_value=lab_env), \
                mock.patch.dict(os.environ, {"HALAB_CONTROLLER_IMAGE": "apexload-halab-controller:from-shell"}), \
                mock.patch.object(scenarios.halab, "run", side_effect=fake_run):
            call()
        return [args for args in seen if args[:2] == ["docker", "run"]]

    def test_k1_runs_the_resolved_controller_image(self):
        import types
        runs = self.run_capturing(lambda: scenarios.k1_sqlite_refusal(types.SimpleNamespace(notes={}, mark=lambda *a, **k: None, failures=[])))
        self.assertTrue(runs and runs[0][-1] == "apexload-halab-controller:from-shell", runs)

    def test_s15_runs_the_resolved_controller_image(self):
        runs = self.run_capturing(lambda: scenarios._s15_disabled_startup(wait=1))
        self.assertTrue(runs and "apexload-halab-controller:from-shell" in runs[0], runs)



def attempt(**over):
    base = {"http": 409, "code": "generator_placement_conflict", "conflict_codes": ["generator_placement"], "phase": "start",
            "seconds_after_links_restored": 0.2, "test_status_before": "QUEUED", "test_status_after": "QUEUED",
            "test_status_at_end": "QUEUED", "answer": "{'blocking_conflicts': [{'code': 'generator_placement'}]}"}
    base.update(over)
    return base


class StaleInventoryRefusalTests(unittest.TestCase):
    def test_bounded_placement_409_with_an_untouched_test_is_a_known_limitation(self):
        self.assertEqual(scenarios.refusal_verdict(attempt()), "known")
        self.assertEqual(scenarios.refusal_verdict(attempt(seconds_after_links_restored=scenarios.STALE_INVENTORY_BOUND)), "known")

    def test_anything_else_is_still_wrong(self):
        cases = {
            "outside the bound": attempt(seconds_after_links_restored=scenarios.STALE_INVENTORY_BOUND + 0.1),
            "no time recorded": {k: v for k, v in attempt().items() if k != "seconds_after_links_restored"},
            "another 409 code": attempt(code="quota_exceeded"),
            "a mixed conflict list": attempt(conflict_codes=["generator_placement", "zone_pin"]),
            "no conflict list": attempt(conflict_codes=[]),
            "the refused test started": attempt(test_status_at_end="RUNNING"),
            "the refused test failed": attempt(test_status_after="FAILED"),
            "status never readable": attempt(test_status_after="", test_status_at_end=""),
            "a 500": attempt(http=500),
        }
        for name, a in cases.items():
            with self.subTest(name):
                self.assertEqual(scenarios.refusal_verdict(a), "wrong")

    def test_503_rules_are_unchanged(self):
        self.assertEqual(scenarios.refusal_verdict(attempt(http=503, code="load_generators_unavailable", conflict_codes=[])), "ok")
        self.assertEqual(scenarios.refusal_verdict(attempt(http=503, test_status_after="", test_status_at_end="")), "ok")
        self.assertEqual(scenarios.refusal_verdict(attempt(http=503, test_status_at_end="RUNNING")), "wrong")
        self.assertEqual(scenarios.refusal_verdict(attempt(http=0, phase="create")), "unjudged")
        self.assertEqual(scenarios.refusal_verdict(attempt(http=0, phase="start")), "wrong")

    def test_known_limitation_edge_cases(self):
        self.assertEqual(scenarios.refusal_verdict(attempt(test_status_before="")), "known")
        self.assertEqual(scenarios.refusal_verdict(attempt(test_status_at_end="")), "known")
        self.assertEqual(scenarios.refusal_verdict(attempt(test_status_after="")), "known")
        self.assertEqual(scenarios.refusal_verdict(attempt(test_status_before="", test_status_after="QUEUED",
                                                           test_status_at_end="RESERVED")), "wrong")
