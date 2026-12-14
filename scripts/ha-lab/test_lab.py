"""Unit tests for the lab driver's own bookkeeping.

Run: python3 -m unittest discover -s scripts/ha-lab -p 'test_*.py'
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import lab  # noqa: E402


class ImagesUnderTestTests(unittest.TestCase):
    def images(self, environ: dict[str, str]) -> dict:
        inspected: list[str] = []

        def run(args, check=False, **_kwargs):
            inspected.append(args[-1])
            return subprocess.CompletedProcess(args, 0, stdout=f"sha256:{args[-1]} 2026-12-12T00:00:00Z\n", stderr="")

        env_file = {"HALAB_CONTROLLER_IMAGE": "apexload-halab-controller:file", "HALAB_GENERATOR_IMAGE": "apexload-halab-generator:file"}
        with mock.patch.object(lab.halab, "load_env", return_value=env_file), mock.patch.object(lab.halab, "run", side_effect=run), \
                mock.patch.dict(os.environ, environ, clear=False):
            for key in ("HALAB_CONTROLLER_IMAGE", "HALAB_GENERATOR_IMAGE", *lab.SERVICE_IMAGE_OVERRIDES.values()):
                if key not in environ:
                    os.environ.pop(key, None)
            out = lab.images_under_test()
        self.assertEqual(inspected[:2], [out["controller"]["tag"], out["generator"]["tag"]])
        return out

    def test_records_the_env_file_images_by_default(self):
        out = self.images({})
        self.assertEqual(out["controller"]["tag"], "apexload-halab-controller:file")
        self.assertEqual(out["generator"]["tag"], "apexload-halab-generator:file")

    def test_records_the_images_the_shell_environment_overrides(self):
        # Compose lets the shell environment win over --env-file: the record must name what runs.
        out = self.images({"HALAB_CONTROLLER_IMAGE": "apexload-halab-controller:main-x"})
        self.assertEqual(out["controller"]["tag"], "apexload-halab-controller:main-x")
        self.assertEqual(out["controller"]["id"], "sha256:apexload-halab-controller:main-x")
        self.assertEqual(out["generator"]["tag"], "apexload-halab-generator:file")

    def test_records_per_service_overrides(self):
        # Compose runs controller-N on HALAB_CONTROLLER_IMAGE_N and generator-4 on HALAB_GENERATOR_IMAGE_4
        # when they are set (the upgrade and legacy scenarios set them).
        out = self.images({"HALAB_CONTROLLER_IMAGE_3": "apexload-halab-controller:legacy", "HALAB_GENERATOR_IMAGE_4": "apexload-halab-generator:old"})
        self.assertEqual(out["overrides"]["controller-3"]["tag"], "apexload-halab-controller:legacy")
        self.assertEqual(out["overrides"]["controller-3"]["id"], "sha256:apexload-halab-controller:legacy")
        self.assertEqual(out["overrides"]["generator-4"]["tag"], "apexload-halab-generator:old")
        self.assertEqual(set(out["overrides"]), {"controller-3", "generator-4"})
        self.assertEqual(out["controller"]["tag"], "apexload-halab-controller:file")

    def test_no_overrides_records_none(self):
        self.assertEqual(self.images({}).get("overrides", {}), {})


class RunRepImageRecordTests(unittest.TestCase):
    """meta.json names the images the repetition ran: the overrides a scenario's preparation sets,
    and one a scenario sets while it runs, not the calling shell's leftovers."""

    def test_images_are_recorded_after_preparation_and_follow_a_mid_run_override(self):
        import tempfile

        import run_scenario
        import scenarios

        def prepare(_run):
            os.environ["HALAB_GENERATOR_IMAGE_4"] = "apexload-halab-generator:old"  # as H4's preparation does

        def inject(run):
            scenarios.set_image_override(run, "HALAB_CONTROLLER_IMAGE_3", "apexload-halab-controller:legacy")  # as S12 does

        scenario = scenarios.Scenario("IMG", "image record", inject, needs_run=False, custom_stack=True, prepare=prepare,
                                      settle=0, wait_archive=0, watch_quiet=False)

        def docker(args, check=False, **_kwargs):
            return subprocess.CompletedProcess(args, 0, stdout=f"sha256:{args[-1]} 2026-12-12T00:00:00Z\n", stderr="")

        env_file = {"HALAB_CONTROLLER_IMAGE": "apexload-halab-controller:file", "HALAB_GENERATOR_IMAGE": "apexload-halab-generator:file"}
        with tempfile.TemporaryDirectory() as out, \
                mock.patch.dict(os.environ, {"HALAB_CONTROLLER_IMAGE_1": "apexload-halab-controller:from-the-shell"}), \
                mock.patch.object(lab.halab, "load_env", return_value=env_file), mock.patch.object(lab.halab, "run", side_effect=docker), \
                mock.patch.object(lab.halab, "record_event"), mock.patch.object(lab, "down"), \
                mock.patch.object(lab, "wait_for_leader", return_value="controller-1"), \
                mock.patch.object(lab, "commit", return_value="abc"), mock.patch.object(lab, "dirty", return_value=False), \
                mock.patch.object(run_scenario.time, "sleep"), \
                mock.patch.object(run_scenario.Run, "start_observer"), mock.patch.object(run_scenario.Run, "stop_observer"), \
                mock.patch.object(run_scenario.Run, "collect"), \
                mock.patch.object(run_scenario.check_invariants, "check_rep", return_value={}):
            os.environ.pop("HALAB_CONTROLLER_IMAGE_3", None)
            os.environ.pop("HALAB_GENERATOR_IMAGE_4", None)
            run_scenario.run_rep(scenario, "continue", 1, 1, "reduced", Path(out), keep_stack=True)
            meta = json.loads((Path(out) / "IMG" / "continue" / "rep-1" / "meta.json").read_text())
        images = meta["images_under_test"]
        self.assertEqual(images["controller"]["tag"], "apexload-halab-controller:file")
        self.assertEqual(set(images["overrides"]), {"controller-3", "generator-4"}, images)
        self.assertEqual(images["overrides"]["generator-4"]["tag"], "apexload-halab-generator:old")
        self.assertEqual(images["overrides"]["controller-3"]["tag"], "apexload-halab-controller:legacy")

    def test_a_failed_image_record_is_kept_on_the_repetition(self):
        import tempfile

        import run_scenario
        import scenarios

        injected = []
        scenario = scenarios.Scenario("IMGF", "image record fails", lambda run: injected.append(True), needs_run=False,
                                      custom_stack=True, settle=0, wait_archive=0, watch_quiet=False)
        with tempfile.TemporaryDirectory() as out, \
                mock.patch.object(lab, "images_under_test", side_effect=RuntimeError("docker is slow")), \
                mock.patch.object(lab.halab, "record_event") as events, mock.patch.object(lab, "down"), \
                mock.patch.object(lab, "wait_for_leader", return_value="controller-1"), \
                mock.patch.object(lab, "commit", return_value="abc"), mock.patch.object(lab, "dirty", return_value=False), \
                mock.patch.object(run_scenario.time, "sleep"), \
                mock.patch.object(run_scenario.Run, "start_observer"), mock.patch.object(run_scenario.Run, "stop_observer"), \
                mock.patch.object(run_scenario.Run, "collect"), \
                mock.patch.object(run_scenario.check_invariants, "check_rep", return_value={}):
            run_scenario.run_rep(scenario, "continue", 1, 1, "reduced", Path(out), keep_stack=True)
            meta = json.loads((Path(out) / "IMGF" / "continue" / "rep-1" / "meta.json").read_text())
        self.assertEqual(injected, [True], "the repetition stopped at its image record")
        self.assertEqual(meta["images_under_test"], {"error": "RuntimeError: docker is slow"})
        self.assertEqual(meta["runner_error"], "")
        self.assertTrue(any(call.args[:1] == ("runner_error",) and "images_under_test" in call.kwargs.get("detail", "")
                            for call in events.call_args_list), events.call_args_list)


if __name__ == "__main__":
    unittest.main()
