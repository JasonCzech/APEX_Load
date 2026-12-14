"""Unit tests for scenarios the HA lab records as skipped instead of running.

Controller autoscaling needs an in-cluster Kubernetes pod client, and a
controller with autoscaling on refuses to start without one, so S07 and S08
cannot run on the Compose lab. The runner must record why and never start the
stack; a scenario that runs again drops its stale skip. The summary must show
the skip with its reason and supersede repetitions recorded before it.

Run: python3 -m unittest discover -s scripts/ha-lab -p 'test_*.py'
"""
from __future__ import annotations

import io
import json
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import run_scenario  # noqa: E402
import scenarios  # noqa: E402
import summarize  # noqa: E402


class KubernetesOnlyScenarioTests(unittest.TestCase):
    def test_only_the_autoscaling_scenarios_are_skipped(self):
        skipped = {sid for sid, scenario in scenarios.REGISTRY.items() if scenario.skip_reason}
        self.assertEqual(skipped, {"S07", "S08"})
        for sid in sorted(skipped):
            self.assertIn("Kubernetes", scenarios.REGISTRY[sid].skip_reason)

    def test_runner_records_the_skip_without_starting_the_lab(self):
        with tempfile.TemporaryDirectory() as tmp, \
                mock.patch.object(run_scenario, "run_rep", side_effect=AssertionError("a skipped scenario must not run")), \
                mock.patch.object(run_scenario, "claim", side_effect=AssertionError("a skipped scenario must not claim a repetition")):
            printed = io.StringIO()
            with redirect_stdout(printed):
                code = run_scenario.main(["S08", "--out", tmp])
            self.assertEqual(code, 0)
            self.assertIn("S08 SKIPPED: Kubernetes-only", printed.getvalue())
            record = json.loads((Path(tmp) / "S08" / "skipped.json").read_text(encoding="utf-8"))
            self.assertEqual(record, {"scenario": "S08", "title": scenarios.REGISTRY["S08"].title,
                                      "reason": scenarios.KUBERNETES_ONLY})
            self.assertFalse((Path(tmp) / "S08" / "continue").exists())

    def test_runner_clears_a_stale_skip_when_the_scenario_runs(self):
        verdict = {"result": "PASS", "invariants": [], "measurements": {}}
        with tempfile.TemporaryDirectory() as tmp, \
                mock.patch.object(run_scenario, "claim", return_value=True), \
                mock.patch.object(run_scenario, "release"), \
                mock.patch.object(run_scenario, "run_rep", return_value=verdict) as run_rep:
            stale = Path(tmp) / "S09" / "skipped.json"
            stale.parent.mkdir(parents=True)
            stale.write_text(json.dumps({"scenario": "S09", "reason": "old skip"}), encoding="utf-8")
            with redirect_stdout(io.StringIO()):
                code = run_scenario.main(["S09", "--out", tmp, "--reps", "1"])
            self.assertEqual(code, 0)
            self.assertEqual(run_rep.call_count, 1)
            self.assertFalse(stale.exists(), "a scenario that runs must drop its stale skipped.json")

    def test_runner_keeps_the_skip_when_no_repetition_runs(self):
        with tempfile.TemporaryDirectory() as tmp, \
                mock.patch.object(run_scenario, "claim", return_value=False), \
                mock.patch.object(run_scenario, "run_rep", side_effect=AssertionError("must not run")):
            kept = Path(tmp) / "S09" / "skipped.json"
            kept.parent.mkdir(parents=True)
            kept.write_text(json.dumps({"scenario": "S09", "reason": "old skip"}), encoding="utf-8")
            with redirect_stdout(io.StringIO()):
                run_scenario.main(["S09", "--out", tmp, "--reps", "1"])
            self.assertTrue(kept.exists(), "skipped.json is dropped only when a repetition actually runs")

    def test_summary_supersedes_reps_recorded_before_the_skip(self):
        with tempfile.TemporaryDirectory() as tmp:
            evidence = Path(tmp)
            (evidence / "S08").mkdir()
            (evidence / "S08" / "skipped.json").write_text(json.dumps({"scenario": "S08", "reason": "Kubernetes-only: test"}),
                                                            encoding="utf-8")
            for scenario in ("S06", "S08"):
                rep = evidence / scenario / "continue" / "rep-1"
                rep.mkdir(parents=True)
                (rep / "verdicts.json").write_text(json.dumps({"result": "PASS", "invariants": [], "measurements": {}}),
                                                   encoding="utf-8")
            rows = summarize.summarize(summarize.load(evidence), summarize.load_skipped(evidence))
            # S08's PASS was recorded before the skip (scale-in without a pod
            # client, which the controller now refuses): superseded, not a result.
            self.assertEqual([(row["scenario"], row["policy"], row["result"]) for row in rows],
                             [("S06", "continue", "PASS"), ("S08", "-", "SKIPPED")])
            self.assertEqual(rows[1]["superseded_reps"], 1)
            self.assertEqual(rows[1]["superseded"], ["S08/continue/rep-1"])
            table = summarize.markdown(rows)
            self.assertIn("| S08 | - | 0 | SKIPPED |", table)
            self.assertIn("Kubernetes-only: test; 1 earlier repetition(s) superseded, not counted", table)
            self.assertNotIn("| S08 | continue |", table)


if __name__ == "__main__":
    unittest.main()
