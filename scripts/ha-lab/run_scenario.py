#!/usr/bin/env python3
"""Run one HA lab scenario: clean stack, seed, inject faults, collect evidence, check invariants.

  run_scenario.py <scenario-id> [--policy fail|continue|both] [--reps N] [--first-rep K]
                  [--seed S] [--profile reduced|full] [--keep-stack] [--out DIR]

Each repetition starts from a new stack with new volumes, and leaves:

  <out>/<scenario>/<policy>/rep-<k>/meta.json       what was run, when, with which seed
  <out>/<scenario>/<policy>/rep-<k>/verdicts.json   one verdict per invariant (check_invariants.py)
  <out>/<scenario>/<policy>/rep-<k>/raw/            timeline, fault events, logs, final test JSON,
                                                    archive report, sink calls, target series (git-ignored)

Exit status: 0 when every repetition passed every applicable invariant, 1 otherwise, 2 on a lab error.
"""
from __future__ import annotations

import argparse
import json
import os
import random
import subprocess
import sys
import time
import traceback
from pathlib import Path

import check_invariants
import faults
import halab
import lab
from halab import LabError

DEFAULT_OUT = halab.REPO / "docs" / "qa" / "ha-audit" / "evidence"
TERMINAL = {"COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED"}
PROFILES = {
    # duration (s), groups, VUsers per group, fault offset (s after start), quiet seconds watched after convergence
    "reduced": {"duration": 120, "groups": 4, "vusers": 5, "fault_at": 30, "quiet": 45},
    "full": {"duration": 300, "groups": 4, "vusers": 25, "fault_at": 60, "quiet": 300},
    # A scale run's archive holds hundreds of thousands of requests: give its report four times as long.
    "scale": {"duration": 240, "groups": 4, "vusers": 200, "fault_at": 60, "quiet": 60, "archive_patience": 4},
}


class Run:
    """One repetition: the handle scenario code uses to act on the lab."""

    def __init__(self, scenario, policy: str, rep: int, seed: int, profile: str, out: Path) -> None:
        self.scenario = scenario
        self.policy = policy
        self.rep = rep
        self.profile_name = profile
        self.profile = dict(PROFILES[profile], **scenario.load)
        self.rng = random.Random(f"{seed}:{scenario.id}:{policy}:{rep}")
        self.seed = seed
        self.dir = out / scenario.id / policy / f"rep-{rep}"
        self.raw = self.dir / "raw"
        self.t0 = 0.0
        self.test_id = ""
        self.script_id = ""
        self.extra_tests: list[str] = []
        self.last_created_status = ""
        self.notes: dict = {}
        # Claims a scenario checked and found broken. They are raised after the repetition has
        # run to its end, so the outcome, convergence and hygiene checks still have evidence.
        self.failures: list[str] = []
        self.observer: subprocess.Popen | None = None
        # The images the stack runs (lab.images_under_test), taken once the scenario's preparation
        # set its overrides and again whenever a scenario sets one (scenarios.set_image_override).
        self.images_under_test: dict | None = None

    def record_images(self) -> None:
        """Record the images the stack runs. A failure to read them is recorded on the repetition
        (images_under_test.error and a runner_error event) instead of aborting it."""
        try:
            self.images_under_test = lab.images_under_test()
        except Exception as err:  # noqa: BLE001 - the repetition must not be lost over its image record
            detail = f"{type(err).__name__}: {err}"
            self.images_under_test = {"error": detail}
            halab.record_event("runner_error", detail=f"images_under_test: {detail}"[:500])

    # --- time ---------------------------------------------------------------------
    def elapsed(self) -> float:
        return time.time() - self.t0

    def at(self, seconds: float) -> None:
        """Sleep until `seconds` after the run started."""
        delay = self.t0 + seconds - time.time()
        if delay > 0:
            time.sleep(delay)

    def mark(self, name: str, **fields) -> None:
        halab.record_event("mark", name=name, elapsed=round(self.elapsed(), 2) if self.t0 else None, **fields)

    # --- leadership -----------------------------------------------------------------
    def leader(self, timeout: float = 90) -> str:
        return lab.wait_for_leader(timeout)

    def lease_holder(self) -> str | None:
        row = lab.lease_row()
        return row["owner"].split("/", 1)[0] if row else None

    def followers(self, leader: str | None = None) -> list[str]:
        leader = leader or self.leader()
        return [name for name in halab.active_controllers() if name != leader]

    def slot_holder(self, slot: int, timeout: float = 90) -> str | None:
        deadline = time.time() + timeout
        while time.time() < deadline:
            for row in lab.slot_leases():
                if row["slot"] == slot and row["expires_in"] > 0 and row["holder"]:
                    return row["holder"]
            time.sleep(0.5)
        return None

    def wait_new_slot_holder(self, slot: int, previous: str, timeout: float = 120) -> str | None:
        deadline = time.time() + timeout
        while time.time() < deadline:
            holder = self.slot_holder(slot, timeout=0.5)
            if holder and holder != previous:
                self.mark("new_slot_holder", slot=slot, holder=holder)
                return holder
            time.sleep(0.5)
        return None

    def wait_new_leader(self, previous: str, timeout: float = 120) -> tuple[str | None, float]:
        """Wait until a controller other than `previous` is the admitted leader."""
        started = time.time()
        while time.time() - started < timeout:
            leaders = [name for name in lab.admitted_leaders() if name != previous]
            if leaders:
                took = round(time.time() - started, 2)
                self.mark("new_leader_admitted", leader=leaders[0], seconds=took)
                return leaders[0], took
            time.sleep(0.5)
        self.mark("new_leader_timeout", seconds=timeout)
        return None, timeout

    def wait_edge(self, timeout: float = 20) -> bool:
        """Wait until the edge routes leader-only paths to an admitted leader."""
        deadline = time.time() + timeout
        while time.time() < deadline:
            status, _, _ = halab.http("GET", f"http://127.0.0.1:{halab.port('edge')}/api/v1/system/execution-readiness", timeout=2)
            if status == 200:
                return True
            time.sleep(0.5)
        return False

    def wait_recovering(self, exclude: str, timeout: float = 90) -> str | None:
        """Wait until another controller holds the lease (it may still be recovering)."""
        started = time.time()
        while time.time() - started < timeout:
            holder = self.lease_holder()
            if holder and holder != exclude:
                self.mark("successor_holds_lease", holder=holder, seconds=round(time.time() - started, 2))
                return holder
            time.sleep(0.2)
        return None

    # --- API ------------------------------------------------------------------------
    def api(self, method: str, path: str, body: dict | None = None, via: str = "edge", timeout: float = 10, headers: dict | None = None):
        base = f"http://127.0.0.1:{halab.port('edge')}" if via == "edge" else halab.controller_url(via)
        return halab.http_json(method, base + path, body, timeout=timeout, headers=headers)

    def seed_script(self, name: str = "HALab_Target") -> str:
        script = json.loads((halab.REPO / "examples" / "k8s-distributed-smoke.json").read_text(encoding="utf-8"))
        script["script"]["name"] = name
        script["script"]["config"]["base_url"] = "http://target:8090"
        status, body = self.api("POST", "/api/v1/scripts", script)
        if status not in (200, 201) or not isinstance(body, dict) or not body.get("id"):
            raise LabError(f"script create failed: HTTP {status} {str(body)[:300]}")
        return body["id"]

    def test_payload(self, name: str = "halab-run", **overrides) -> dict:
        profile = dict(self.profile, **overrides)
        assignment: dict = {"failover_policy": self.policy}
        if profile.get("tolerate_generator_loss"):
            assignment["tolerate_generator_loss"] = True
        assignment.update(profile.get("assignment", {}))
        groups = []
        for index in range(profile["groups"]):
            group = {"name": f"g{index + 1}", "script_id": self.script_id, "vusers": profile["vusers"]}
            if profile.get("stages"):
                group["stages"] = profile["stages"]
            else:
                group["ramp_up"] = profile.get("ramp_up", "5s")
            groups.append(group)
        return {"name": name, "duration": f"{profile['duration']}s", "assignment": assignment, "groups": groups}

    def create_test(self, name: str = "halab-run", **overrides) -> str:
        status, body = self.api("POST", "/api/v1/tests", self.test_payload(name, **overrides))
        if status not in (200, 201) or not isinstance(body, dict) or not body.get("id"):
            raise LabError(f"test create failed: HTTP {status} {str(body)[:300]}")
        self.last_created_status = str(body.get("status") or "")
        return body["id"]

    def start_test(self, test_id: str | None = None) -> tuple[int, object]:
        status, body = self.api("POST", f"/api/v1/tests/{test_id or self.test_id}/start", {}, timeout=30)
        self.mark("start_requested", test_id=test_id or self.test_id, http=status)
        return status, body

    def test(self, test_id: str | None = None, via: str = "edge") -> dict:
        status, body = self.api("GET", f"/api/v1/tests/{test_id or self.test_id}", via=via, timeout=4)
        return body if status == 200 and isinstance(body, dict) else {"http": status}

    def status_anywhere(self, test_id: str | None = None) -> str:
        """The run's status from whichever controller answers (reads are served by every replica)."""
        for via in ("edge", *halab.active_controllers()):
            status = self.test(test_id, via=via).get("status")
            if status:
                return status
        return ""

    def generator_of(self, group: str = "g2") -> str:
        """The lab generator that carries `group` of the watched run (so a fault hits one that is sending load)."""
        slot_target_map = {
            "slot-0-a": "generator-1", "slot-0-b": "generator-2",
            "slot-1-a": "generator-3", "slot-1-b": "generator-4",
            "slot-0-only": "generator-1", "slot-1-only": "generator-2",
            "slot-2-only": "generator-3", "slot-3-only": "generator-4",
        }
        shards = self.test().get("generator_shards") or []
        for shard in shards:
            target = str(shard.get("target", ""))
            host = target.split(":")[0]
            if shard.get("group") == group:
                if host in slot_target_map:
                    return slot_target_map[host]
                if target.startswith("gen-"):
                    return "generator-" + host.split("-")[1]
        raise LabError(f"cannot tell which generator carries group {group}: {shards}")

    def wait_terminal(self, max_wait: float, test_id: str | None = None) -> str:
        deadline = time.time() + max_wait
        status = ""
        while time.time() < deadline:
            status = self.status_anywhere(test_id)
            if status in TERMINAL:
                self.mark("terminal", status=status, test_id=test_id or self.test_id)
                return status
            time.sleep(1)
        self.mark("terminal_timeout", last_status=status, test_id=test_id or self.test_id)
        return status

    # --- lifecycle --------------------------------------------------------------------
    def start_observer(self) -> None:
        self.observer = subprocess.Popen(
            [sys.executable, str(Path(__file__).with_name("observer.py")), "--out", str(self.raw / "timeline.jsonl"),
             "--test-id-file", str(self.raw / "test_id")],
            env=dict(os.environ), stdout=subprocess.DEVNULL, stderr=open(self.raw / "observer.err", "w"))

    def stop_observer(self) -> None:
        if self.observer is not None:
            self.observer.terminate()
            try:
                self.observer.wait(timeout=10)
            except subprocess.TimeoutExpired:
                self.observer.kill()
            self.observer = None

    def start_default_run(self) -> None:
        """Seed the standard script and test, start it, and wait for load at the target."""
        self.script_id = self.seed_script()
        self.test_id = self.create_test()
        (self.raw / "test_id").write_text(self.test_id, encoding="utf-8")
        status, body = self.start_test()
        if status not in (200, 202):
            raise LabError(f"test start failed: HTTP {status} {str(body)[:300]}")
        self.t0 = time.time()
        self.mark("run_started", test_id=self.test_id, policy=self.policy)

    def collect(self) -> None:
        raw = self.raw
        leaders = lab.admitted_leaders()
        via = leaders[0] if leaders else "edge"
        bases = [halab.controller_url(via) if via != "edge" else f"http://127.0.0.1:{halab.port('edge')}"]
        bases += [halab.controller_url(name) for name in halab.active_controllers() if halab.controller_url(name) not in bases]
        if self.test_id:
            final = self.test(via=via)
            for other in halab.active_controllers():  # reads are served by every replica; take any that answers
                if final.get("status"):
                    break
                final = self.test(via=other)
            (raw / "final_test.json").write_text(json.dumps(final, indent=1, sort_keys=True), encoding="utf-8")
            for name, path in (("report.csv", "archive/report?profile=engineer&format=csv"), ("report.html", "report?profile=engineer")):
                status, body = 0, b""
                for base in bases:  # every replica reads the shared archive; take the first that has it
                    status, _, body = halab.http("GET", f"{base}/api/v1/tests/{self.test_id}/{path}", timeout=30 * self.profile.get("archive_patience", 1))
                    if status == 200:
                        break
                (raw / name).write_bytes(body if status == 200 else f"HTTP {status}\n".encode() + body[:2000])
        for extra in self.extra_tests:
            extra_rec = self.test(extra, via=via)
            (raw / f"test-{extra}.json").write_text(json.dumps(extra_rec, indent=1, sort_keys=True), encoding="utf-8")
            if extra_rec.get("status") in ("COMPLETE", "COMPLETED"):
                for base in bases:
                    status, _, body = halab.http("GET", f"{base}/api/v1/tests/{extra}/archive/report?profile=engineer&format=csv", timeout=30 * self.profile.get("archive_patience", 1))
                    if status == 200 and body:
                        (raw / f"report-{extra}.csv").write_bytes(body)
                        break
        status, body = halab.http_json("GET", f"http://127.0.0.1:{halab.port('target')}/__stats?since={int(self.t0 or time.time()) - 30}", timeout=10)
        (raw / "target.json").write_text(json.dumps(body if status == 200 else {"http": status}), encoding="utf-8")
        status, body = halab.http_json("GET", f"http://127.0.0.1:{halab.port('sinks')}/__calls", timeout=10)
        (raw / "sinks.json").write_text(json.dumps(body if status == 200 else {"http": status}), encoding="utf-8")
        database: dict = {}
        queries = {
            "leases": "SELECT name, owner_id, generation, expires_at > clock_timestamp() FROM scheduler_leases ORDER BY name",
            "tests": "SELECT id, status, COALESCE(execution_generation,0), COALESCE(length(continuity_checkpoint_json),0), "
                     "translate(COALESCE(error,''), E'\\n\\r\\t', '   ') FROM tests ORDER BY id",
            "tests_scaleout": "SELECT id, execution_slot, placement_state, grant_slot, grant_owner_id, COALESCE(grant_generation,0), intended_slot, status, COALESCE(execution_generation,0) FROM tests ORDER BY id",
            "pod_capacity_reservations": "SELECT count(*) FROM pod_capacity_reservations",
            "capacity_reservations": "SELECT count(*) FROM capacity_reservations",
            "test_quota_reservations": "SELECT count(*) FROM test_quota_reservations",
            "replay_session_leases": "SELECT count(*) FROM replay_session_leases WHERE state = 'active'",
            "deployment_leases": "SELECT count(*) FROM deployment_leases WHERE owner_id <> '' AND expires_at > clock_timestamp()",
            "archive_finalization_jobs": "SELECT count(*) FROM archive_finalization_jobs",
            "run_archive_collection_intents": "SELECT count(*) FROM run_archive_collection_intents",
            "controller_scale_state": "SELECT desired_slots, draining_slots_json, manual_drain_slots_json, retired_slots_json, retiring_instance_id, held_desired_replicas FROM controller_scale_state WHERE id=1",
            "controller_instances": "SELECT id, COALESCE(execution_slot::text,'null'), state, load_score_milli, internal_addr FROM controller_instances WHERE expires_at > clock_timestamp() ORDER BY id",
        }
        for key, sql in queries.items():
            try:
                database[key] = [line.split("\t") for line in halab.psql(sql).splitlines()]
            except LabError as err:
                database[key] = {"error": str(err)[-200:]}
        (raw / "database.json").write_text(json.dumps(database, indent=1), encoding="utf-8")
        logs = raw / "logs"
        logs.mkdir(exist_ok=True)
        for service in (*halab.active_controllers(), *halab.GENERATORS, "postgres", "edge"):
            with open(logs / f"{service}.log", "w", encoding="utf-8") as handle:
                subprocess.run(["docker", "logs", "--timestamps", halab.container(service)], stdout=handle, stderr=subprocess.STDOUT, timeout=120, check=False)


def record_skip(out: Path, scenario) -> Path:
    """Record why the lab does not run a scenario, in place of its repetitions."""
    path = out / scenario.id / "skipped.json"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps({"scenario": scenario.id, "title": scenario.title, "reason": scenario.skip_reason},
                               indent=1, sort_keys=True) + "\n", encoding="utf-8")
    return path


def read_result(rep_dir: Path) -> str:
    try:
        return json.loads((rep_dir / "verdicts.json").read_text(encoding="utf-8")).get("result", "")
    except (OSError, ValueError):
        return ""


def claim(rep_dir: Path) -> bool:
    """Take the repetition for this process; False when another process holds it.

    The lock directory appears with its pid file already inside (written under a
    private name, then renamed into place), so a lock is never visible without an
    owner. A lock whose owner is dead is moved aside before it is removed, so two
    processes cannot both break it. A lock directory with no pid file is treated
    as held: remove it by hand if its process is gone.
    """
    lock = rep_dir.with_name(rep_dir.name + ".lock")
    lock.parent.mkdir(parents=True, exist_ok=True)
    mine = lock.with_name(f"{lock.name}.{os.getpid()}")
    for _ in range(2):
        subprocess.run(["rm", "-rf", str(mine)], check=False)
        mine.mkdir()
        (mine / "pid").write_text(str(os.getpid()), encoding="utf-8")
        if not lock.exists():
            try:
                os.rename(mine, lock)
                return True
            except OSError:
                pass
        subprocess.run(["rm", "-rf", str(mine)], check=False)
        try:
            owner = int((lock / "pid").read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return False  # no readable owner: held, or being created
        try:
            os.kill(owner, 0)
            return False  # its owner is alive
        except OSError:
            stale = lock.with_name(f"{lock.name}.stale.{os.getpid()}")
            try:
                os.rename(lock, stale)  # only one process can move a given stale lock aside
            except OSError:
                return False
            subprocess.run(["rm", "-rf", str(stale)], check=False)
    return False


def release(rep_dir: Path) -> None:
    lock = rep_dir.with_name(rep_dir.name + ".lock")
    try:
        if int((lock / "pid").read_text(encoding="utf-8")) == os.getpid():
            subprocess.run(["rm", "-rf", str(lock)], check=False)
    except (OSError, ValueError):
        pass


def run_rep(scenario, policy: str, rep: int, seed: int, profile: str, out: Path, keep_stack: bool) -> dict:
    run = Run(scenario, policy, rep, seed, profile, out)
    if run.dir.exists():
        previous = read_result(run.dir)
        if previous == "INVALID":  # keep what an overloaded lab recorded; it is evidence about the lab
            attempt = 1
            while run.dir.with_name(f"{run.dir.name}.invalid-{attempt}").exists():
                attempt += 1
            run.dir.rename(run.dir.with_name(f"{run.dir.name}.invalid-{attempt}"))
        else:
            subprocess.run(["rm", "-rf", str(run.dir)], check=True)
    run.raw.mkdir(parents=True)
    os.environ["HALAB_EVENTS"] = str(run.raw / "events.jsonl")
    meta = {
        "scenario": scenario.id, "title": scenario.title, "policy": policy, "rep": rep, "seed": seed,
        "profile": profile, "load": run.profile, "expect": scenario.expectation(policy),
        "tooling_commit": lab.commit(), "tooling_dirty": lab.dirty(),
        "tooling_sha256": lab.TOOLING_SHA256,
        "instance": halab.INSTANCE, "started_utc": halab.utc_iso(),
    }
    error = ""
    try:
        scenario.before_up(run)
        run.record_images()  # after before_up cleared the shell's overrides and the preparation set its own
        try:
            lab.down()
            if scenario.custom_up:
                scenario.custom_up(run)
            elif not scenario.custom_stack:
                lab.up(wait=False)
        except LabError:
            meta["lab_error"] = True  # Docker could not bring the stack up: nothing was tested
            raise
        if not scenario.custom_stack and not scenario.custom_up:
            try:
                leader = lab.wait_for_leader()
                halab.record_event("lab", action="ready", leader=leader)
            except LabError:
                # With a scenario-specific configuration, "no single leader" may be the result under test.
                meta["lab_error"] = scenario.prepare is None
                raise
        run.start_observer()
        time.sleep(2)
        if scenario.needs_run:
            run.start_default_run()
        else:
            run.t0 = time.time()
            run.mark("scenario_started")
        scenario.inject(run)
        if scenario.needs_run and not scenario.skip_wait:
            run.wait_terminal(scenario.max_wait(run))
        run.mark("settle_begin")
        faults.heal("all") if not (scenario.custom_stack or scenario.custom_up) else None
        time.sleep(scenario.settle)
        try:
            lab.wait_for_leader(scenario.converge_bound)
            run.mark("converged")
        except LabError as err:
            run.mark("not_converged", detail=str(err))
        if scenario.needs_run and scenario.wait_archive:
            deadline = time.time() + scenario.wait_archive * run.profile.get("archive_patience", 1)
            while time.time() < deadline:
                status, _, _ = halab.http("GET", f"http://127.0.0.1:{halab.port('edge')}/api/v1/tests/{run.test_id}/archive/report?profile=engineer&format=csv", timeout=10)
                if status == 200:
                    run.mark("archive_available")
                    break
                time.sleep(3)
        time.sleep(run.profile["quiet"] if scenario.watch_quiet else 3)
        run.mark("observation_end")
        if run.failures:
            error = "; ".join(run.failures)
            halab.record_event("runner_error", detail=error[:500])
    except Exception as err:  # the rep is evidence even when it breaks
        error = "; ".join(run.failures + [f"{type(err).__name__}: {err}"])
        (run.raw / "runner_error.txt").write_text(traceback.format_exc(), encoding="utf-8")
        halab.record_event("runner_error", detail=error[:500])
    finally:
        run.stop_observer()
        try:
            run.collect()
        except Exception as err:
            error = error or f"collect failed: {type(err).__name__}: {err}"
        if run.images_under_test is None:  # before_up failed: record what the environment names
            run.record_images()
        meta["images_under_test"] = run.images_under_test
        meta.update({"t0": run.t0, "test_id": run.test_id, "extra_tests": run.extra_tests, "notes": run.notes,
                     "runner_error": error, "finished_utc": halab.utc_iso()})
        (run.dir / "meta.json").write_text(json.dumps(meta, indent=1, sort_keys=True), encoding="utf-8")
        if not keep_stack:
            try:
                lab.down()
            except LabError as err:  # the evidence is already on disk; do not lose the verdict over a slow teardown
                halab.record_event("runner_error", detail=f"teardown: {err}"[:500])
    verdicts = check_invariants.check_rep(run.dir)
    (run.dir / "verdicts.json").write_text(json.dumps(verdicts, indent=1, sort_keys=True), encoding="utf-8")
    return verdicts


def main(argv: list[str] | None = None) -> int:
    import scenarios  # registry; imported late so `--help` works without it
    import scenarios_scaleout_extra  # noqa: F401  registers S08F and SL1 in scenarios.REGISTRY
    import scenarios_upgrade  # noqa: F401  registers U1 in scenarios.REGISTRY

    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("scenario")
    parser.add_argument("--policy", default="both", choices=("fail", "continue", "both"))
    parser.add_argument("--reps", type=int, default=0, help="repetitions (default: the scenario's own count)")
    parser.add_argument("--first-rep", type=int, default=1)
    parser.add_argument("--seed", type=int, default=20261127)
    parser.add_argument("--profile", default="reduced", choices=tuple(PROFILES))
    parser.add_argument("--keep-stack", action="store_true")
    parser.add_argument("--skip-existing", action="store_true", help="do not rerun a repetition that already has verdicts.json")
    parser.add_argument("--out", default=str(DEFAULT_OUT))
    args = parser.parse_args(argv)
    scenario = scenarios.REGISTRY.get(args.scenario)
    if scenario is None:
        print(f"unknown scenario {args.scenario!r}; known: {' '.join(sorted(scenarios.REGISTRY))}", file=sys.stderr)
        return 2
    if scenario.skip_reason:
        record_skip(Path(args.out), scenario)
        print(f"{halab.utc_iso()} {scenario.id} SKIPPED: {scenario.skip_reason}", flush=True)
        return 0
    policies = [p for p in scenario.policies if args.policy in ("both", p)]
    reps = args.reps or scenario.reps
    failed = 0
    for policy in policies:
        for rep in range(args.first_rep, args.first_rep + reps):
            started = time.time()
            rep_dir = Path(args.out) / scenario.id / policy / f"rep-{rep}"
            if not claim(rep_dir):
                print(f"{halab.utc_iso()} {scenario.id} {policy} rep-{rep} SKIPPED: another lab instance is running it", flush=True)
                continue
            # Checked under the lock: a repetition is rerun only if it has no verdict or was measured on an
            # overloaded lab. PASS, FAIL and INCONCLUSIVE are final; delete the directory to rerun one.
            if args.skip_existing and read_result(rep_dir) not in ("", "INVALID"):
                release(rep_dir)
                continue
            # The scenario runs again: a skip recorded earlier no longer applies, and
            # the summary would otherwise keep superseding its repetitions.
            (Path(args.out) / scenario.id / "skipped.json").unlink(missing_ok=True)
            verdicts = {}
            try:
                for attempt in range(1, 4):
                    try:
                        verdicts = run_rep(scenario, policy, rep, args.seed, args.profile, Path(args.out), args.keep_stack)
                    except LabError as err:
                        print(f"{halab.utc_iso()} {scenario.id} {policy} rep-{rep} lab error: {err}", flush=True)
                        return 2
                    if verdicts["result"] != "INVALID":
                        break
                    health = verdicts["invariants"][0]
                    print(f"{halab.utc_iso()} {scenario.id} {policy} rep-{rep} INVALID attempt {attempt}: {health['detail']}", flush=True)
                    time.sleep(30 * attempt)
            finally:
                release(rep_dir)
            bad = [v["id"] for v in verdicts["invariants"] if v["status"] in ("FAIL", "INVALID")]
            bad += [v["id"] + "?" for v in verdicts["invariants"] if v["status"] == "INCONCLUSIVE" and verdicts["result"] == "INCONCLUSIVE"]
            failed += 1 if bad else 0
            print(f"{halab.utc_iso()} {scenario.id} {policy} rep-{rep} {verdicts['result']}{' ' + ','.join(bad) if bad else ''} "
                  f"({time.time() - started:.0f}s) {json.dumps(verdicts.get('measurements', {}), sort_keys=True)}", flush=True)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
