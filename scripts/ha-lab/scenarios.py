"""Scenario registry for the Docker HA lab.

A scenario is a small function that injects faults into a running repetition
plus the expectation the invariant checker holds it to. Expectations state what
the documented HA behaviour promises, not what the code is believed to do: a
scenario that contradicts the documentation is meant to fail.

IDs follow the audit matrix (A baseline, B leader crash, C graceful, D paused
leader, E partitions, F dependency outages, G cascading, H generator side,
J control-plane features, K configuration, L scale and soak).
"""
from __future__ import annotations

import base64
import json
import os
import socket
import time
import urllib.parse
from dataclasses import dataclass, field
from typing import Callable

import faults
import halab
import lab
from halab import LabError

OVERRIDES = (
    "HALAB_WRAPPING_KEY_1", "HALAB_WRAPPING_KEY_2", "HALAB_WRAPPING_KEY_3", "HALAB_WRAPPING_KEY_4",
    "HALAB_CONTROLLER_ID", "HALAB_GENERATOR_IMAGE_4",
    "HALAB_CONTROLLER_IMAGE_1", "HALAB_CONTROLLER_IMAGE_2", "HALAB_CONTROLLER_IMAGE_3", "HALAB_CONTROLLER_IMAGE_4",
    "HALAB_SCALE_OUT", "HALAB_AUTOSCALING", "HALAB_MAX_SLOTS", "HALAB_STANDBYS",
    "HALAB_GENERATORS", "HALAB_PEER_HEADER_TIMEOUT", "HALAB_CONTROLLERS", "HALAB_CONTROLLER_ENV",
    "HALAB_ALLOW_BOOTSTRAP_ADMIN", "HALAB_BOOTSTRAP_SUBJECT", "HALAB_PROXY_SECRET",
)
def set_image_override(run, key: str, tag: str) -> None:
    """Run a service on its own image (one of lab.SERVICE_IMAGE_OVERRIDES), and record it.

    A scenario that sets an override after the stack's images were recorded (in its custom_up or
    inject) must use this, so meta.json names the image the service ran."""
    os.environ[key] = tag
    record = getattr(run, "record_images", None)
    if callable(record):
        record()


SURVIVES = {"terminal": ["COMPLETE", "COMPLETED"], "load": "continuous"}
# A controller with APEXLOAD_CONTROLLER_SCALE_OUT=true and APEXLOAD_CONTROLLER_AUTOSCALING=true
# refuses to start without an in-cluster Kubernetes pod client and namespace (SO-46): it could
# neither annotate a retiring standby nor verify the annotation. The Compose lab has neither.
KUBERNETES_ONLY = ("Kubernetes-only: controller autoscaling needs an in-cluster pod client, and a controller with "
                   "autoscaling on refuses to start without one; evidence for this scenario must come from a Kubernetes run")
FAILS = {"terminal": ["FAILED"], "load": "stops"}
ORPHAN_GRACE = 45


@dataclass
class Scenario:
    id: str
    title: str
    inject: Callable
    policies: tuple = ("fail", "continue")
    reps: int = 3
    load: dict = field(default_factory=dict)
    expect: dict | Callable = field(default_factory=dict)
    needs_run: bool = True
    skip_wait: bool = False
    custom_stack: bool = False
    custom_up: Callable | None = None
    settle: float = 5
    converge_bound: float = 90
    wait_archive: float = 75
    watch_quiet: bool = True
    extra_wait: float = 170
    headline: bool = False
    prepare: Callable | None = None
    # Set for a scenario this lab cannot run: run_scenario.py records the reason
    # (<out>/<id>/skipped.json) instead of starting the stack.
    skip_reason: str = ""

    def before_up(self, run) -> None:
        # Start every repetition from the default stack: no scenario inherits another's
        # (or the calling shell's) wrapping-key, identity or image override.
        for name in OVERRIDES:
            os.environ.pop(name, None)
        if self.prepare:
            self.prepare(run)

    def max_wait(self, run) -> float:
        # A scale run's finalization takes minutes: its profile stretches the wait for the terminal state too.
        return run.profile["duration"] + self.extra_wait * run.profile.get("archive_patience", 1)

    def expectation(self, policy: str) -> dict:
        value = self.expect(policy) if callable(self.expect) else dict(self.expect)
        value.setdefault("convergence_bound", self.converge_bound)
        return value


REGISTRY: dict[str, Scenario] = {}


def register(scenario: Scenario) -> Scenario:
    if scenario.id in REGISTRY:
        raise ValueError(f"duplicate scenario id {scenario.id}")
    REGISTRY[scenario.id] = scenario
    return scenario


def leader_loss(policy: str, **extra) -> dict:
    """The documented outcome of losing the leader mid-run."""
    base = dict(SURVIVES if policy == "continue" else FAILS)
    base["leader_loss"] = True
    base.update(extra)
    return base


def graceful_loss(policy: str, **extra) -> dict:
    """A leader stopped gracefully: continue-policy runs are handed off; the others are stopped
    by the departing leader itself, which records them as ABORTED (a crash leaves FAILED)."""
    base = leader_loss(policy, **extra)
    if policy != "continue":
        base["terminal"] = ["ABORTED", "FAILED"]
    return base


def unaffected(_policy: str = "", **extra) -> dict:
    """The run must not notice: same leader, continuous load, COMPLETE."""
    return dict(SURVIVES, leader_loss=False, leader_stable=True, **extra)


def cut(link: str, mode: str = "blackhole") -> None:
    """Cut a link and prove with real traffic that nothing gets through."""
    faults.partition(link, mode)
    answers = faults.probe(link)
    if any(answers.values()):
        raise LabError(f"link {link} still answers after the partition: {answers}")


def lose(run, how: Callable, **fields) -> str:
    """Mark and remove the current leader; returns its name."""
    leader = run.leader()
    run.mark("leader_loss", controller=leader, **fields)
    how(leader)
    return leader


# --- A. baseline and steady state ----------------------------------------------------------

def a1_cold_start(run) -> None:
    lease = lab.lease_row()
    run.notes["lease_after_cold_start"] = lease
    errors = {}
    for name in halab.CONTROLLERS:
        logs = halab.run(["docker", "logs", halab.container(name)], check=False).stdout + halab.run(["docker", "logs", halab.container(name)], check=False).stderr
        errors[name] = sum(1 for line in logs.splitlines() if '"level":"ERROR"' in line and "execution-readiness" not in line and "/start" not in line)
    run.notes["startup_error_lines"] = errors
    time.sleep(20)


register(Scenario("A1", "Cold start of three controllers on an empty database", a1_cold_start, policies=("fail",), needs_run=False,
                  expect={"leader_stable": True}, watch_quiet=False))


def a2_idle(run) -> None:
    time.sleep(run.profile.get("idle_seconds", 300))


register(Scenario("A2", "Idle: no leadership flapping, generation unchanged", a2_idle, policies=("fail",), needs_run=False, reps=1,
                  expect={"leader_stable": True}, watch_quiet=False, load={"idle_seconds": 1800}))


def a3_baseline(run) -> None:
    return


register(Scenario("A3", "No-failover baseline run", a3_baseline, expect=unaffected))


def a4_followers(run) -> None:
    run.at(20)
    leader = run.leader()
    observed = {}
    codes = {}
    for follower in run.followers(leader):
        read, _ = run.api("GET", "/api/v1/tests", via=follower)
        one, _ = run.api("GET", f"/api/v1/tests/{run.test_id}", via=follower)
        dashboard, _, _ = halab.http("GET", halab.controller_url(follower) + "/", timeout=5)
        stop, stop_body = run.api("POST", f"/api/v1/tests/{run.test_id}/stop", {}, via=follower)
        scale, scale_body = run.api("PATCH", f"/api/v1/tests/{run.test_id}/vusers", {"group": "g1", "target_vusers": 1}, via=follower)
        create, create_body = run.api("POST", "/api/v1/tests", run.test_payload("follower-create"), via=follower)
        observed[follower] = {"list": read, "get": one, "dashboard": dashboard, "stop": stop, "scale": scale, "create": create}
        # HA-11: a follower's refusal names itself (code not_execution_leader).
        codes[follower] = {key: (body.get("code") if isinstance(body, dict) else None)
                           for key, body in (("stop", stop_body), ("scale", scale_body), ("create", create_body))}
    run.notes["follower_http"] = observed
    run.notes["follower_refusal_codes"] = codes
    run.mark("follower_probe", observed=observed, codes=codes)
    wanted = {"list": 200, "get": 200, "dashboard": 200, "stop": 503, "scale": 503, "create": 503}
    wrong = {f"{name}.{key}": got[key] for name, got in observed.items() for key in wanted if got[key] != wanted[key]}
    if wrong:
        run.failures.append(f"followers must serve reads (200) and refuse execution writes (503); got {wrong}")
    uncoded = {f"{name}.{key}": code for name, got in codes.items() for key, code in got.items() if code != "not_execution_leader"}
    if uncoded:
        run.failures.append(f"a follower's 503 must carry code not_execution_leader; got {uncoded}")


register(Scenario("A4", "Followers serve reads and refuse execution writes", a4_followers, policies=("continue",), expect=unaffected))


def a5_rolling_followers(run) -> None:
    run.at(run.profile["fault_at"])
    since = time.time()
    followers = run.followers()
    slow = []
    for follower in followers:
        started = time.time()
        faults.restart(follower, grace=35)
        took = time.time() - started
        # The grace outlasts the controller's own 30 s shutdown budget, so a stop that overruns it
        # logs its error before docker kills it; a follower should stop in a few seconds, so a
        # restart over 25 s counts as a hang even if it logged nothing.
        if took > 25:
            slow.append(f"{follower}: restart took {took:.1f} s")
        time.sleep(15)
    # A follower's graceful shutdown must not try to stop the leader's runs: with one slot it
    # reports slot 0 and holds them in memory, and the attempt failed at the run fence and made
    # it exit with an error on every rolling restart (fixed in 69b1f521f).
    errors = _log_lines(followers, since, "controller stopped with an error")
    errors += [l for l in _log_lines(followers, since, "stop active test") if l not in errors]
    run.notes["a5_follower_shutdown_errors"] = errors
    run.notes["a5_slow_follower_shutdowns"] = slow
    if errors:
        run.failures.append(f"a follower's graceful shutdown ended with an error: {errors[:3]}")
    if slow:
        run.failures.append(f"a follower's graceful shutdown did not finish within 25 s: {slow}")


register(Scenario("A5", "Rolling restart of followers during a run", a5_rolling_followers, policies=("continue",),
                  expect=unaffected))


# --- B. leader crash (SIGKILL) ---------------------------------------------------------------

def b1_idle_kill(run) -> None:
    time.sleep(15)
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)


register(Scenario("B1", "Leader SIGKILL while idle", b1_idle_kill, policies=("fail",), needs_run=False,
                  expect={"leader_loss": True}))


def b3_steady_kill(run) -> None:
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)


register(Scenario("B3", "Leader SIGKILL in steady state", b3_steady_kill, expect=leader_loss, reps=10, headline=True))


def b4_ramp_kill(run) -> None:
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)


register(Scenario("B4", "Leader SIGKILL during a controller-driven stage ramp", b4_ramp_kill,
                  load={"stages": [{"type": "ramp_up", "duration": "50s", "target_vusers": 5}, {"type": "hold", "duration": "70s", "target_vusers": 5}],
                        "fault_at": 25},
                  expect=leader_loss))


def b8_stop_in_flight(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    status, _ = run.api("POST", f"/api/v1/tests/{run.test_id}/stop", {}, timeout=1.0)
    run.mark("stop_requested", http=status)
    run.mark("leader_loss", controller=leader)
    faults.kill(leader)
    run.wait_new_leader(leader)


register(Scenario("B8", "Stop in flight when the leader dies", b8_stop_in_flight,
                  expect=lambda p: {"terminal": ["STOPPED", "FAILED", "ABORTED", "COMPLETE"], "load": "stops", "leader_loss": True, "skip": ["I6"]}))


def b13_concurrent(run) -> None:
    for index in range(2):
        extra = run.create_test(f"halab-extra-{index + 1}", groups=1, vusers=3)
        run.extra_tests.append(extra)
        status, _ = run.start_test(extra)
        run.mark("extra_started", test_id=extra, http=status)
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)
    wanted = ("COMPLETE", "COMPLETED") if run.policy == "continue" else ("FAILED",)
    finals = {extra: run.wait_terminal(run.profile["duration"] + 170, extra) for extra in run.extra_tests}
    run.notes["extra_runs"] = finals
    wrong = {test_id[:8]: status for test_id, status in finals.items() if status not in wanted}
    if wrong:
        run.failures.append(f"concurrent runs did not end as documented for the {run.policy} policy ({wanted}): {wrong}")


# I6 is skipped: the target counts every run's requests together, the archive only the watched run's.
register(Scenario("B13", "Leader SIGKILL with three concurrent runs", b13_concurrent, load={"groups": 2},
                  expect=lambda p: leader_loss(p, skip=["I6"])))


# --- C. graceful and operational ---------------------------------------------------------------

def c1_sigterm(run) -> None:
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.term, signal="TERM")
    run.wait_new_leader(leader)


register(Scenario("C1", "Leader SIGTERM mid-run (graceful handoff)", c1_sigterm, expect=graceful_loss))


def c2_rolling_update(run) -> None:
    run.at(run.profile["fault_at"])
    first = True
    for name in sorted(halab.CONTROLLERS, key=lambda n: n == run.leader()):
        if name == run.leader() and first:
            run.mark("leader_loss", controller=name, signal="TERM")
            first = False
        faults.term(name)
        faults.start(name)
        time.sleep(20)


register(Scenario("C2", "Rolling update of all three controllers during one run", c2_rolling_update, load={"duration": 180},
                  expect=lambda p: graceful_loss(p, stable_after_failover=False)))


# --- D. paused (zombie) leader -------------------------------------------------------------------

def paused_leader(seconds: int) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        leader = run.leader()
        if seconds > 30:
            run.mark("leader_loss", controller=leader, how="pause")
        else:
            run.mark("fault_begin", controller=leader, how="pause")
        faults.pause(leader)
        time.sleep(seconds)
        faults.unpause(leader)
        run.mark("zombie_resumed", controller=leader)
    return inject


register(Scenario("D1", "Leader paused 15 s (below the TTL), then resumed", paused_leader(15), expect=unaffected))
register(Scenario("D2", "Leader paused 35 s (just over the TTL), then resumed", paused_leader(35), expect=leader_loss, reps=10, headline=True))
register(Scenario("D3", "Leader paused 120 s, run adopted, then resumed", paused_leader(120), load={"duration": 200}, expect=leader_loss))


# --- E. network partitions ---------------------------------------------------------------------

def e1_leader_pg_cut(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    run.mark("leader_loss", controller=leader, how="postgres link cut")
    cut(f"{leader}:pg")
    run.wait_new_leader(leader)
    time.sleep(30)
    faults.heal(leader)


register(Scenario("E1", "Leader loses PostgreSQL only; generators stay reachable", e1_leader_pg_cut, expect=leader_loss))


def e2_leader_generators_cut(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    run.mark("leader_loss", controller=leader, how="all generator links cut; the leader keeps its lease")
    cut(f"{leader}:all-gen")
    time.sleep(100)
    faults.heal(leader)


register(Scenario("E2", "Leader loses every generator but keeps PostgreSQL", e2_leader_generators_cut, reps=10, headline=True,
                  load={"duration": 180},
                  expect=lambda p: {"terminal": ["FAILED"], "load": "stops", "leader_loss": True, "skip": ["I7"],
                                    "stop_bound": 30 + 12 + (ORPHAN_GRACE if p == "continue" else 0)}))


def archive_work() -> dict:
    """Pending archive rows, read straight from PostgreSQL: the leader may not release a term while either is non-zero."""
    try:
        raw = halab.psql("SELECT (SELECT count(*) FROM archive_finalization_jobs), "
                         "(SELECT count(*) FROM run_archive_collection_intents WHERE resolved::int = 0 AND exhausted::int = 0)")
        finalization, intents = (int(value) for value in raw.split("\t")[:2])
        return {"finalization_rows": finalization, "open_collection_intents": intents}
    except (LabError, ValueError) as err:
        return {"error": str(err)[-120:]}


# The keeper passes every 5 s and the term rotation is one statement; 60 s leaves room for a slow lab.
START_BOUND = 60
# How long a cut-era inventory can still be judged on: a probe that started just before the heal writes
# up to generatorInventoryRefreshTimeout (10 s) later and stays valid for defaultGeneratorSnapshotTTL
# (30 s) if the next refresh is skipped (pkg/api/server.go, cache_backend.go); plus 5 s of heal latency.
STALE_INVENTORY_BOUND = 45
# A new test is QUEUED (or RESERVED/SCHEDULED for a reserved or scheduled one) until it starts;
# DRAFT and PENDING are the other statuses a test has before it has ever run.
NOT_STARTED = {"QUEUED", "RESERVED", "SCHEDULED", "DRAFT", "PENDING"}


def stale_inventory_refusal(a: dict) -> bool:
    """Known limitation (pre-existing on main; open product work in the scale-out ledger): for a short
    time after the generator links return, the start gate can still judge placement on the inventory
    cached during the cut and answer 409 generator_placement_conflict ("no compatible generator target
    ...") instead of the retryable 503. Only that answer, inside STALE_INVENTORY_BOUND, whose every
    blocking conflict is a generator_placement one, qualifies; refusal_verdict() still requires the
    refused test to be provably untouched."""
    codes = a.get("conflict_codes")
    return a.get("http") == 409 and a.get("code") == "generator_placement_conflict" and \
        bool(codes) and all(code == "generator_placement" for code in codes) and \
        a.get("seconds_after_links_restored", STALE_INVENTORY_BOUND + 1) <= STALE_INVENTORY_BOUND


def refusal_verdict(a: dict) -> str:
    """Judge one refused start after the links return: "ok" (a 503 that left the test untouched),
    "known" (the bounded stale-inventory 409 above, test provably untouched), "unjudged" (the lab could
    not create the test), or "wrong"."""
    if a.get("http") == 0 and a.get("phase") == "create":
        return "unjudged"
    known = stale_inventory_refusal(a)
    if a.get("http") != 503 and not known:
        return "wrong"
    before, after, at_end = a.get("test_status_before"), a.get("test_status_after"), a.get("test_status_at_end")
    if not after and not at_end:
        # Neither read after the answer succeeded: a 503 is judged on its answer alone; the 409
        # exception needs proof that the test was left untouched.
        return "wrong" if known else "ok"
    if before:
        # A status that could not be read is judged by the other one alone.
        changed = any(seen not in ("", before) for seen in (after, at_end))
    else:
        changed = any(seen not in ("",) and seen not in NOT_STARTED for seen in (after, at_end)) or \
            bool(after and at_end and after != at_end)
    if changed:
        return "wrong"
    return "known" if known else "ok"


def e2_then_start(probe: bool) -> Callable:
    """E2, then the question E2 never asked: can this installation start a test once the links are back?

    The leader keeps its lease through the cut, so no other controller takes over. Its generators'
    epoch has lapsed; since the HA-20 fix it rotates its own term in place (one generation higher, no
    wait for archive work) as soon as a generator answers "expired". With `probe` a new short test is
    started every 10 s from the moment the links are restored (what an operator retrying would do);
    without it the lab only watches until the term changes and then starts one test.
    Times are counted from the heal call's return.

    Pass: a start is accepted within START_BOUND s of the restoration and that test ends COMPLETE;
    every refusal before it is a 503 (the documented "no usable generator" answer, a transient
    admission refusal, or a not-yet-admitted leader during the rotation) that leaves its test
    startable. A 500, any other answer, a start request that got no answer, or a refused test whose
    status is not the one it had before the request (right after the answer or at the end of the
    watch: failed, or started anyway) is a failure. When the pre-start status could not be read,
    the refused test must still be in a not-yet-started state (QUEUED, RESERVED, SCHEDULED, DRAFT,
    PENDING) at the
    end; a status read that fails (right after the answer or at the end) is judged by the other read,
    and an attempt whose status could not be read at all is judged on its HTTP answer alone. A 409
    counts as wrong: the start gate is meant to answer the no-usable-generator state with 503. The one
    exception (both E2S and E2W) is the known, bounded stale-inventory 409 right after the heal
    (stale_inventory_refusal, refusal_verdict): it is recorded as a known limitation, not passed
    silently, and only when the refused test is provably untouched. Attempts the lab itself could not
    set up (creating the test failed) are recorded, not judged. An attempt's time is taken just
    before its start request.
    """
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        leader = run.leader()
        before = lab.lease_row() or {}
        run.mark("leader_loss", controller=leader, how="all generator links cut; the leader keeps its lease")
        cut(f"{leader}:all-gen")
        time.sleep(100)
        faults.heal(leader)
        restored = time.time()
        run.mark("links_restored", controller=leader, generation=before.get("generation"))
        run.notes["first_run_status"] = run.wait_terminal(60)
        run.notes["first_run_error"] = (run.test().get("error") or "")[:200]
        run.notes["generation_before_cut"] = before.get("generation")
        states: list[dict] = []
        attempts: list[dict] = []
        released_after = None
        started_after = None
        test_id = ""

        def observe() -> dict:
            nonlocal released_after
            lease = lab.lease_row() or {}
            state = dict(archive_work(), generation=lease.get("generation"), owner=str(lease.get("owner", "")).split("/")[0])
            if released_after is None and lease.get("generation") not in (None, before.get("generation")):
                released_after = round(time.time() - restored, 1)
            if not states or any(states[-1].get(key) != value for key, value in state.items()):
                states.append(dict(state, seconds_after_links_restored=round(time.time() - restored, 1)))
            return state

        def attempt() -> bool:
            nonlocal started_after, test_id
            since = round(time.time() - restored, 1)
            state = observe()
            phase, attempt_test, before = "create", "", ""
            try:
                run.wait_edge(10)
                attempt_test = test_id = run.create_test(f"halab-after-partition-{len(attempts) + 1}", duration=30)
                before = run.status_anywhere(test_id) or (time.sleep(1) or run.status_anywhere(test_id)) or run.last_created_status
                phase = "start"
                # Time the attempt by the start request itself, not by the setup before it.
                since = round(time.time() - restored, 1)
                status, body = run.start_test(test_id)
                after = "started"
                if status not in (200, 202):
                    after = run.status_anywhere(test_id) or (time.sleep(1) or run.status_anywhere(test_id))
            except LabError as err:
                status, body, after = 0, str(err), ""
            code = body.get("code", "") if isinstance(body, dict) else ""
            conflicts = body.get("blocking_conflicts") if isinstance(body, dict) else None
            conflict_codes = [c.get("code", "") for c in conflicts if isinstance(c, dict)] if isinstance(conflicts, list) else []
            attempts.append(dict(state, seconds_after_links_restored=since, http=status, test_status_before=before, test_status_after=after,
                                 code=code, conflict_codes=conflict_codes, phase=phase, test_id=attempt_test,
                                 answer="" if status in (200, 202) else str(body)[:160]))
            if status == 0 and phase == "start":
                # The request got no answer but may still have started the test: track it like any other.
                run.extra_tests.append(test_id)
            if status in (200, 202):
                started_after = since
                run.extra_tests.append(test_id)
            return status in (200, 202)

        if probe:
            while time.time() - restored < 600 and not attempt():
                time.sleep(10)
        else:
            while time.time() - restored < 600 and released_after is None:
                observe()
                time.sleep(2)
            # The term has changed (or the wait ran out): the leader needs a few seconds to be admitted again.
            deadline = time.time() + 90
            while time.time() < deadline and not attempt():
                time.sleep(5)
        observe()
        refused = [a for a in attempts if a["http"] not in (200, 202)]
        run.notes.update({"archive_and_lease_states": states[:80], "start_attempts_after_links_restored": attempts[:70],
                          "seconds_from_links_restored_to_term_change": released_after,
                          "seconds_from_links_restored_to_first_accepted_start": started_after})
        run.mark("start_after_partition", accepted_after=started_after, refused=len(refused), term_changed_after=released_after)
        if started_after is not None:
            run.notes["follow_up_status"] = run.wait_terminal(120, test_id)
        # A refused test must be left exactly as it was before the start request, right after the answer
        # and at the end of the watch: neither failed nor quietly started.
        for a in refused:
            if a.get("test_id"):
                a["test_status_at_end"] = run.status_anywhere(a["test_id"]) or (time.sleep(1) or run.status_anywhere(a["test_id"]))
                if a["http"] == 0 and a.get("phase") == "start" and a["test_status_at_end"] not in ("", a.get("test_status_before")):
                    a["test_status_at_end"] = run.wait_terminal(120, a["test_id"]) or a["test_status_at_end"]
        # A refusal is acceptable only as a 503 that leaves the test untouched, or as the known, bounded
        # stale-inventory 409 (refusal_verdict), which is recorded as a known limitation. A start request that got
        # no answer at all (HTTP 0 in the start phase: hung or reset) is a failure too; only attempts the
        # lab could not set up (HTTP 0 while creating the test) are left unjudged.
        # The pre-start status comes from a read, or else from the create answer. If neither is known,
        # the refused test must at least be unchanged between the answer and the end of the watch and
        # never have started.
        verdicts = [(a, refusal_verdict(a)) for a in refused]
        wrong = [a for a, v in verdicts if v == "wrong"]
        known = [a for a, v in verdicts if v == "known"]
        if known:
            run.notes["known_limitation_stale_inventory_409"] = [
                {k: a.get(k) for k in ("seconds_after_links_restored", "http", "code", "conflict_codes", "answer", "test_status_after",
                                       "test_status_at_end")} for a in known]
            run.mark("known_limitation_stale_inventory_409", count=len(known),
                     latest_seconds_after_links_restored=max(a["seconds_after_links_restored"] for a in known))
        if started_after is None:
            run.failures.append(f"no test could be started in the {int(time.time() - restored)} s after the generator links were restored: {refused[:2]}")
        elif started_after > START_BOUND:
            run.failures.append(f"the first start was accepted {started_after} s after the generator links were restored (bound {START_BOUND} s)")
        if wrong:
            run.failures.append(f"{len(wrong)} start(s) were refused the wrong way after the generator links were restored: "
                                f"HTTP {wrong[0]['http']} {wrong[0]['answer'][:80]}; the refused test was left {wrong[0]['test_status_after'] or 'unknown'}")
        if started_after is not None and run.notes.get("follow_up_status") != "COMPLETE":
            run.failures.append(f"the test accepted {started_after} s after the links were restored ended {run.notes.get('follow_up_status') or 'unknown'}, not COMPLETE")
        if not probe and released_after is None:
            run.failures.append("the leader's term did not change in the 600 s after the generator links were restored")
    return inject


# The run is 110 s so that its load window is closed before the links are restored: the follow-up
# test sends to the same target (hence no I6 either), and its requests must not be read as the watched run's.
for _id, _probe, _what in (("E2S", True, "a start request every 10 s after the links are restored"),
                           ("E2W", False, "one start request once the leader's term has changed")):
    register(Scenario(_id, f"Leader loses every generator but keeps PostgreSQL, then {_what}", e2_then_start(_probe),
                      load={"duration": 110},
                      expect=lambda p: {"terminal": ["FAILED"], "load": "stops", "leader_loss": True, "skip": ["I6", "I7"],
                                        "stop_bound": 30 + 12 + (ORPHAN_GRACE if p == "continue" else 0)}))


def e5_follower_pg_cut(run) -> None:
    run.at(run.profile["fault_at"])
    follower = run.followers()[0]
    run.mark("fault_begin", controller=follower)
    cut(f"{follower}:pg")
    time.sleep(50)
    faults.heal(follower)


register(Scenario("E5", "Follower loses PostgreSQL", e5_follower_pg_cut, policies=("continue",), expect=unaffected))


def e9_leader_redis_cut(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    run.mark("fault_begin", controller=leader)
    cut(f"{leader}:redis")
    time.sleep(50)
    faults.heal(leader)


register(Scenario("E9", "Leader loses Redis only", e9_leader_redis_cut, policies=("continue",), expect=unaffected))


# --- F. dependency outages ---------------------------------------------------------------------

def postgres_outage(seconds: int) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        leader = run.leader()
        if seconds >= 30:
            run.mark("leader_loss", controller=leader, how=f"postgres down {seconds}s")
        else:
            run.mark("fault_begin", how=f"postgres down {seconds}s")
        faults.pg_stop()
        time.sleep(seconds)
        faults.pg_start()
    return inject


register(Scenario("F1", "PostgreSQL down 15 s (below the TTL)", postgres_outage(15), expect=unaffected))


def f1t_two_missed_renewals(run) -> None:
    """PostgreSQL away for exactly two renewal ticks, back before the third.

    The leader renews every 10 s and keeps its lease until 30 s after the last renewal that
    worked, so it survives this. The question is what its generators and its run do, and
    whether the installation can start a test afterwards.
    """
    run.at(run.profile["fault_at"])
    deadline = time.time() + 25
    row = None
    while time.time() < deadline:
        row = lab.lease_row()
        if row and 7.5 <= row["renewed_ago"] <= 8.5:
            break
        time.sleep(0.2)
    else:
        # The lease row could not be caught 8 s after a renewal: the lab's timing, not a finding.
        run.mark("fault_not_as_intended", detail=f"could not time the outage against a renewal: {row}")
        return
    run.mark("fault_begin", how="postgres down 15 s, starting 8 s after a renewal (two ticks missed)", renewed_ago=row["renewed_ago"],
             generation=row["generation"])
    faults.pg_stop()
    time.sleep(15)
    faults.pg_start()
    back = time.time()
    after: dict = {}
    for _ in range(25):  # the database answers a moment after its container is back
        after = lab.lease_row() or {}
        if after:
            break
        time.sleep(0.2)
    run.mark("postgres_back", renewed_ago=after.get("renewed_ago"), generation=after.get("generation"))
    run.notes["lease_renewed_ago_when_postgres_returned"] = after.get("renewed_ago")
    renewed_before = row["db_now"] - row["renewed_ago"]
    since_renewal = after["db_now"] - renewed_before if after else None
    # A renewal that landed before the database went away defeats the timing. One that landed after it
    # came back is the third renewal succeeding, which is what this scenario is about.
    renewed_now = after["db_now"] - after["renewed_ago"] if after else None
    # (The row was read about 8 s after a renewal, so the next tick is due about 2 s after that read;
    # nothing can land during the 15 s outage, and the tick after it lands 15 s or more after the read.)
    renewal_got_through = (bool(after) and after.get("generation") == row["generation"]
                           and renewed_now - renewed_before > 0.5 and renewed_now < row["db_now"] + 10.0)
    if since_renewal is None or since_renewal >= 28 or renewal_got_through:
        # The fault did not do what this scenario is about: the row could not be read, the database
        # was away so long that the third renewal had no time left, or a renewal got through. That
        # is the lab's timing, not a finding: the repetition is marked so the checker sets it aside,
        # and the run is left to finish. (A lease that changed hands inside the 28 s is the product's
        # doing and is judged.)
        run.mark("fault_not_as_intended", detail=f"the outage did not cover exactly two renewals: before {row}, after {after}")
        return
    final = run.wait_terminal(run.profile["duration"] + 120)
    ended = time.time()
    still_running = final not in ("COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED")
    if still_running:
        run.failures.append(f"the first run was still {final or 'unknown'} {int(ended - back)} s after PostgreSQL returned")
    run.notes["first_run_status"] = final
    run.notes["first_run_error"] = (run.test().get("error") or "")[:200]
    # Can the installation run a test now that the first run is over and its generators are free?
    # A new short test every 10 s (a refused start can leave its test FAILED, so each attempt gets
    # its own) until one is accepted, for up to 5 minutes. Times are counted from PostgreSQL's return.
    run.notes["first_run_ended_seconds_after_postgres_back"] = round(ended - back, 1)
    started_after = None
    attempts: list[dict] = []
    while time.time() - ended < 300:
        since = round(time.time() - back, 1)
        try:
            run.wait_edge(10)
            test_id = run.create_test(f"halab-after-outage-{len(attempts) + 1}", duration=30)
            status, body = run.start_test(test_id)
            after = (run.test(test_id).get("status") or "") if status not in (200, 202) else "started"
        except LabError as err:
            test_id, status, body, after = "", 0, str(err), ""
        attempts.append({"seconds_after_postgres_back": since, "http": status, "test_status_after": after,
                         "answer": "" if status in (200, 202) else str(body)[:160]})
        if status in (200, 202):
            started_after = since
            run.extra_tests.append(test_id)
            break
        time.sleep(10)
    run.notes["start_attempts_after_outage"] = attempts[:40]
    run.notes["seconds_from_postgres_back_to_first_accepted_start"] = started_after
    lease = lab.lease_row() or {}
    run.notes["generation_at_end"] = lease.get("generation")
    refused = [a for a in attempts if a["http"] not in (200, 202)]
    run.mark("start_after_outage", accepted_after=started_after, refused=len(refused))
    if started_after is None:
        run.failures.append(f"no test could be started in the {int(time.time() - ended)} s after "
                            + ("the wait for the first run was given up " if still_running else "the first run ended ")
                            + f"({int(time.time() - back)} s after PostgreSQL returned): {refused[:3]}")
    else:
        run.wait_terminal(120, test_id)
        if refused:
            when = "while the first run was still not finished" if still_running else "after the first run had ended"
            run.failures.append(f"{len(refused)} start(s) were refused {when} (first accepted {started_after} s after PostgreSQL returned): "
                                f"HTTP {refused[0]['http']} {refused[0]['answer'][:80]}; the refused test was left {refused[0]['test_status_after'] or 'unknown'}")


# I6 is skipped: the follow-up test sends to the same target, so the target's count is not the watched run's.
register(Scenario("F1T", "PostgreSQL down for exactly two lease renewals (15 s), lease kept", f1t_two_missed_renewals,
                  expect=lambda p: unaffected(p, skip=["I6"]), extra_wait=560))
register(Scenario("F2", "PostgreSQL down 45 s (over the TTL)", postgres_outage(45),
                  expect=lambda p: leader_loss(p, stable_after_failover=False), converge_bound=120))


def f5_lease_row_lock(run) -> None:
    run.at(run.profile["fault_at"])
    run.mark("leader_loss", controller=run.leader(), how="lease row locked 40s by an external session")
    faults.pg_lock_lease_row(40)
    time.sleep(45)


register(Scenario("F5", "Lease row locked 40 s by an external session", f5_lease_row_lock,
                  expect=lambda p: leader_loss(p, stable_after_failover=False)))


def f6_terminate_backends(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    run.mark("fault_begin", controller=leader)
    for _ in range(3):
        faults.pg_terminate_backends(leader)
        time.sleep(4)


register(Scenario("F6", "pg_terminate_backend on the leader's connections", f6_terminate_backends, policies=("continue",), expect=unaffected))


def redis_outage(seconds: int, flush: bool = False) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        run.mark("fault_begin", how=f"redis down {seconds}s")
        faults.redis_stop()
        time.sleep(seconds)
        faults.redis_start()
        if flush:
            time.sleep(3)
            faults.redis_flushall()
    return inject


register(Scenario("F7", "Redis down 60 s", redis_outage(60), expect=lambda p: unaffected(p, ready_without_redis=True)))
register(Scenario("F8", "Redis restarted with FLUSHALL", redis_outage(5, flush=True), policies=("continue",), expect=unaffected))


# --- G. cascading failures ---------------------------------------------------------------------

def second_failover(offset: float) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        first = lose(run, faults.kill)
        successor = run.wait_recovering(first)
        if successor is None:
            raise LabError("no successor took the lease after the first kill")
        time.sleep(offset)
        run.mark("second_leader_loss", controller=successor, offset=offset)
        faults.kill(successor)
        run.wait_new_leader(successor)
    return inject


register(Scenario("G1", "Second failover while the successor is adopting", second_failover(0.3), expect=leader_loss, reps=10,
                  headline=True, load={"duration": 180}))
def g1_mid_claim(run) -> None:
    # Adoption normally takes about 20 ms, too short to hit with a kill. Slow every
    # standby's generator links so the adoption claims are in flight for about a second.
    leader = run.leader()
    # 600 ms each way keeps a claim's round trip (1.2 s) inside its 2 s transit budget.
    for name in run.followers(leader):
        faults.latency(f"{name}:all-gen", 600, 100)
    run.at(run.profile["fault_at"])
    run.mark("leader_loss", controller=leader)
    faults.kill(leader)
    successor = run.wait_recovering(leader)
    if successor is None:
        raise LabError("no successor took the lease after the first kill")
    time.sleep(0.6)
    run.mark("second_leader_loss", controller=successor, offset=0.6, how="adoption claims delayed 0.6 s each way")
    faults.kill(successor)
    faults.heal("all")
    run.wait_new_leader(successor)


register(Scenario("G1m", "Second failover while adoption claims are in flight (generator links slowed)", g1_mid_claim,
                  expect=leader_loss, reps=5, load={"duration": 180}))
register(Scenario("G1b", "Second failover 3 s into the successor's term", second_failover(3.0), expect=leader_loss, load={"duration": 180}))
register(Scenario("G1c", "Second failover 10 s into the successor's term", second_failover(10.0), expect=leader_loss, load={"duration": 180}))


def all_controllers_down(seconds: int) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        leader = run.leader()
        run.mark("leader_loss", controller=leader, how=f"every controller down {seconds}s")
        for name in halab.CONTROLLERS:
            faults.kill(name)
        time.sleep(seconds)
        faults.start(run.followers(leader)[0])
    return inject


register(Scenario("G3", "Every controller down for less than the orphan grace", all_controllers_down(20),
                  expect=lambda p: leader_loss(p), converge_bound=120))
register(Scenario("G4", "Every controller down for longer than the orphan grace", all_controllers_down(100), load={"duration": 240},
                  expect=lambda p: {"terminal": ["FAILED"], "load": "stops", "leader_loss": True, "skip": ["I7"],
                                    "stop_bound": 30 + 12 + (ORPHAN_GRACE if p == "continue" else 0)},
                  converge_bound=120))


def g7_restart_old_leader(run) -> None:
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)
    time.sleep(5)
    faults.start(leader)
    run.mark("old_leader_restarted", controller=leader)


register(Scenario("G7", "Killed leader returns as a follower after takeover", g7_restart_old_leader, expect=leader_loss))


def g8_three_failovers(run) -> None:
    run.at(run.profile["fault_at"])
    for round_number in range(3):
        leader = run.leader(120)
        run.mark("leader_loss" if round_number == 0 else "next_leader_loss", controller=leader, round=round_number + 1)
        faults.kill(leader)
        successor, _ = run.wait_new_leader(leader, 120)
        faults.start(leader)
        time.sleep(12)


register(Scenario("G8", "Three successive failovers in one run", g8_three_failovers, load={"duration": 300},
                  expect=lambda p: leader_loss(p, failovers_min=3), converge_bound=120))


# --- K. configuration and negative paths ------------------------------------------------------------

def k1_sqlite_refusal(run) -> None:
    env = halab.load_env()
    result = halab.run(["docker", "run", "--rm", "--label", f"com.docker.compose.project={halab.PROJECT}",
                        "-e", "APEXLOAD_ENV=development", "-e", "APEXLOAD_CONTROLLER_HA=true", "-e", "APEXLOAD_DB=/tmp/apexload.db",
                        "--tmpfs", "/tmp", lab.image_setting("HALAB_CONTROLLER_IMAGE", env)], check=False, timeout=60)
    output = (result.stdout + result.stderr)[-600:]
    run.notes["exit_code"] = result.returncode
    run.notes["output_tail"] = output
    run.notes["refused"] = result.returncode != 0 and "APEXLOAD_STORE=postgres" in output
    run.mark("sqlite_ha_start", exit_code=result.returncode, refused=run.notes["refused"])
    if not run.notes["refused"]:
        raise LabError("an HA controller started on a per-replica store, or failed for another reason: " + output[-200:])


register(Scenario("K1", "HA with a SQLite store must refuse to start", k1_sqlite_refusal, policies=("fail",), needs_run=False, reps=1,
                  expect={}, watch_quiet=False))


# --- second tranche: late kill, generator loss, key configuration, features -----------------------

register(Scenario("B3L", "Leader SIGKILL late in the run (does the reported gap track the real one?)", b3_steady_kill,
                  policies=("continue",), load={"duration": 180, "fault_at": 90}, expect=leader_loss))


def b2_kill_at_start(run) -> None:
    # The default run is already RUNNING when inject begins; kill within the ramp.
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)


register(Scenario("B2", "Leader SIGKILL right after start (ramp, checkpoint just armed)", b2_kill_at_start, expect=leader_loss))


def b7_adjust_in_flight(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    status, _ = run.api("PATCH", f"/api/v1/tests/{run.test_id}/vusers", {"group": "g1", "target_vusers": 8}, timeout=1.0)
    run.mark("adjust_requested", http=status)
    run.notes["adjust_http"] = status
    run.mark("leader_loss", controller=leader)
    faults.kill(leader)
    run.wait_new_leader(leader)


register(Scenario("B7", "VUser adjustment in flight when the leader dies", b7_adjust_in_flight, expect=leader_loss))


def c3_force_recreate(run) -> None:
    run.at(run.profile["fault_at"])
    run.mark("leader_loss", controller=run.leader(), how="compose up --force-recreate of every controller")
    halab.compose("up", "-d", "--no-build", "--force-recreate", "--no-deps", *halab.CONTROLLERS, timeout=300)
    for name in halab.CONTROLLERS:
        halab.record_event("fault", fault="force-recreate", verified=bool(halab.container_state(name).get("running")), service=name)


register(Scenario("C3", "compose up --force-recreate of the controllers mid-run", c3_force_recreate,
                  expect=lambda p: graceful_loss(p, docker_heavy=True), converge_bound=120))


def d4_pause_during_recovery(run) -> None:
    run.at(run.profile["fault_at"])
    first = lose(run, faults.kill)
    successor = run.wait_recovering(first)
    if successor is None:
        raise LabError("no successor took the lease")
    faults.pause(successor)
    run.mark("successor_paused", controller=successor)
    time.sleep(35)
    faults.unpause(successor)


register(Scenario("D4", "Successor paused 35 s in the middle of adoption", d4_pause_during_recovery, expect=leader_loss,
                  load={"duration": 200}, converge_bound=120))


def e3_one_generator_cut(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    victim = run.generator_of("g2")
    run.mark("fault_begin", controller=leader, how=f"link to {victim} cut")
    cut(f"{leader}:gen-{victim.rsplit('-', 1)[1]}")
    time.sleep(70)
    faults.heal(leader)


register(Scenario("E3", "Leader loses one generator (no loss tolerance)", e3_one_generator_cut,
                  expect=lambda p: {"terminal": ["FAILED"], "load": "any", "leader_loss": False, "skip": ["I6", "I7"]}))
register(Scenario("E3T", "Leader loses one generator (generator loss tolerated)", e3_one_generator_cut,
                  load={"tolerate_generator_loss": True, "groups": 3, "duration": 300},
                  expect=lambda p: {"terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False, "skip": ["I6", "I7"],
                                    "sources_may_change": True, "load_recovers": True}))


def e6_pg_latency(renewal_seconds: int) -> Callable:
    # A renewal is one transaction of about five round trips (begin, clock, upsert, read back,
    # commit), and the toxic delays each direction, so per-direction latency = renewal time / 10.
    ms = renewal_seconds * 100

    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        leader = run.leader()
        run.mark("fault_begin", controller=leader, how=f"{ms} ms each way on the leader's postgres link (about {renewal_seconds} s per renewal)")
        faults.latency(f"{leader}:pg", ms, ms // 10)
        time.sleep(70)
        faults.heal(leader)
    return inject


for _seconds in (5, 9, 11, 25, 31):
    register(Scenario(f"E6-{_seconds}s", f"Lease renewal slowed to about {_seconds} s by latency on the leader's PostgreSQL link",
                      e6_pg_latency(_seconds), policies=("continue",), reps=2,
                      # The fault is on one replica only: a healthy replica that takes the lease must keep it.
                      expect=lambda p: {"terminal": ["COMPLETE", "FAILED"], "load": "any", "leader_loss": False, "healthy_keeps_lease": True,
                                        "skip": ["I6", "I7"]}, load={"duration": 150}))


def e7_packet_loss(pct: int) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        leader = run.leader()
        run.mark("fault_begin", controller=leader, how=f"{pct}% packet loss on the leader's private interface")
        faults.packet_loss(leader, pct)
        time.sleep(60)
        faults.heal(leader)
    return inject


def e6f_follower_pg_latency(run) -> None:
    """A slow database link on a replica that is NOT the leader. The leader's own link is healthy,
    so it must keep its lease; it loses it only if the slow replica can hold the lease row's lock."""
    run.at(run.profile["fault_at"])
    follower = run.followers()[0]
    run.mark("fault_begin", controller=follower, how="2500 ms each way on one follower's postgres link")
    faults.latency(f"{follower}:pg", 2500, 250)
    time.sleep(70)
    faults.heal(follower)


register(Scenario("E6F", "PostgreSQL link of one follower slowed by 2.5 s each way (the leader must not notice)", e6f_follower_pg_latency,
                  policies=("continue", "fail"), expect=unaffected))


for _pct in (5, 20, 50):
    register(Scenario(f"E7-{_pct}", f"{_pct}% packet loss on the leader's PostgreSQL/Redis/generator interface", e7_packet_loss(_pct),
                      policies=("continue",), reps=2,
                      expect=lambda p: {"terminal": ["COMPLETE", "COMPLETED", "FAILED"], "load": "any", "leader_loss": False, "skip": ["I6", "I7"]}))


def e8_flapping_pg(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    run.mark("fault_begin", controller=leader, how="postgres link 2 s down / 5 s up")
    began = time.time()
    cycle = 0
    while time.time() - began < run.profile.get("flap_seconds", 120):
        # Scheduled against absolute times so the 7 s cycle does not drift with call overhead.
        time.sleep(max(0.0, began + 7 * cycle - time.time()))
        down_at = time.time()
        faults.partition(f"{leader}:pg", "refuse")
        time.sleep(max(0.0, began + 7 * cycle + 2 - time.time()))
        faults.heal(leader)
        if time.time() - down_at > 2.8:  # a longer window can swallow two renewals: that would be the lab's doing
            raise LabError(f"flap cycle {cycle} kept the link down {time.time() - down_at:.1f} s instead of 2 s")
        cycle += 1


# 2 s down in every 7 s: renewals are 10 s apart, so if one lands in a down window ([0, 2) of
# the cycle) the next lands at +3 s of a cycle, in an up window. No two consecutive renewals
# can fail, which is what a leader needs to keep its generators' epochs alive.
register(Scenario("E8", "Flapping PostgreSQL link on the leader (2 s down, 5 s up)", e8_flapping_pg, policies=("continue",), reps=2,
                  load={"duration": 180}, expect=unaffected))


def f3_pg_restart(run) -> None:
    run.at(run.profile["fault_at"])
    run.mark("fault_begin", how="postgres fast restart")
    faults.restart("postgres", 5)


register(Scenario("F3", "PostgreSQL fast restart mid-run", f3_pg_restart, expect=unaffected))


def f4_pg_exhaust(run) -> None:
    run.at(run.profile["fault_at"])
    run.mark("fault_begin", how="every free postgres connection slot taken for 40 s")
    faults.pg_exhaust_connections(40)
    time.sleep(45)


register(Scenario("F4", "PostgreSQL connection slots exhausted for 40 s", f4_pg_exhaust, policies=("continue",), expect=unaffected))


def f10_pg_and_redis(run) -> None:
    run.at(run.profile["fault_at"])
    run.mark("leader_loss", controller=run.leader(), how="postgres and redis down 45 s")
    faults.pg_stop()
    faults.redis_stop()
    time.sleep(45)
    if run.rep % 2:
        faults.pg_start(); time.sleep(5); faults.redis_start()
    else:
        faults.redis_start(); time.sleep(5); faults.pg_start()


register(Scenario("F10", "PostgreSQL and Redis down together, restored in either order", f10_pg_and_redis, reps=2,
                  expect=lambda p: leader_loss(p, stable_after_failover=False), converge_bound=150))


def g2_kill_during_recovery(run) -> None:
    run.at(run.profile["fault_at"])
    first = lose(run, faults.kill)
    # Kill the successor the moment the old lease can expire, before it can adopt.
    deadline = time.time() + 60
    while time.time() < deadline:
        holder = run.lease_holder()
        if holder and holder != first:
            break
        time.sleep(0.05)
    else:
        raise LabError("no successor took the lease")
    run.mark("second_leader_loss", controller=holder, offset=0)
    faults.kill(holder)
    run.wait_new_leader(holder)


register(Scenario("G2", "Successor killed at the instant it takes the lease", g2_kill_during_recovery, expect=leader_loss,
                  load={"duration": 180}))


ATTESTATION = "all-generator-processes-stopped"


def attest_if_held(run, wait: float = 150) -> None:
    """A run with a generator that is gone is held STOPPING until an administrator attests
    that every generator process is stopped (claim C13). Give it time to end by itself,
    then attest and record what the route answered."""
    deadline = time.time() + wait
    status = ""
    while time.time() < deadline:
        status = run.status_anywhere()
        if status in ("FAILED", "COMPLETE", "COMPLETED", "STOPPED", "ABORTED"):
            run.notes["ended_without_attestation"] = status
            return
        time.sleep(2)
    run.notes["status_before_attestation"] = status
    http, body = run.api("POST", f"/api/v1/tests/{run.test_id}/interrupted-stop/resolve",
                         {"attestation": ATTESTATION, "note": "HA lab: a generator was killed"}, timeout=20)
    run.notes["attestation_http"] = http
    run.notes["attestation_body"] = str(body)[:240] if http != 200 else "ok"
    run.mark("attestation", http=http, status_before=status)
    run.wait_terminal(60)


def g5_leader_and_generator(run) -> None:
    run.at(run.profile["fault_at"])
    leader = run.leader()
    # Leader first: a live leader reacts to a lost generator within a few hundred
    # milliseconds, and this scenario is about a generator lost while nobody leads.
    victim = run.generator_of("g2")
    run.mark("leader_loss", controller=leader, how=f"leader killed, then {victim} while no controller leads")
    faults.kill(leader)
    faults.kill(victim)
    run.wait_new_leader(leader)
    attest_if_held(run)


register(Scenario("G5", "Leader and one generator killed together (loss tolerated)", g5_leader_and_generator,
                  load={"tolerate_generator_loss": True, "duration": 180, "groups": 3},
                  expect=lambda p: {"terminal": ["FAILED"], "load": "any", "leader_loss": True, "skip": ["I6", "I7"]}, extra_wait=240))
register(Scenario("G5N", "Leader and one generator killed together (no loss tolerance)", g5_leader_and_generator,
                  load={"duration": 180},
                  expect=lambda p: {"terminal": ["FAILED"], "load": "any", "leader_loss": True, "skip": ["I6", "I7"]}, extra_wait=240))


def g6_chaos(run) -> None:
    run.at(run.profile["fault_at"])
    end = time.time() + run.profile.get("chaos_seconds", 600)
    first = True
    while time.time() < end:
        victim = run.rng.choice(halab.CONTROLLERS)
        if halab.container_state(victim).get("running"):
            leading = victim in lab.admitted_leaders()
            run.mark("leader_loss" if (first and leading) else "chaos_kill", controller=victim, was_leader=leading)
            first = first and not leading
            faults.kill(victim)
            time.sleep(run.rng.uniform(4, 10))
            faults.start(victim)
        time.sleep(run.rng.uniform(15, 45))


register(Scenario("G6", "Chaos loop: a random controller killed every 15-45 s", g6_chaos, policies=("continue",), reps=2,
                  load={"duration": 780, "chaos_seconds": 600},
                  expect=lambda p: leader_loss(p, stable_after_failover=False, skip=["I7"]),
                  converge_bound=150))


def generator_fault_in_orphan_window(action: str) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["fault_at"])
        victim = run.generator_of("g2")
        leader = lose(run, faults.kill)
        time.sleep(8)
        if action == "kill":
            faults.kill(victim)
        else:
            faults.restart(victim, 2)
        run.wait_new_leader(leader)
        attest_if_held(run)
    return inject


register(Scenario("H1", "Generator SIGKILL during the orphan window", generator_fault_in_orphan_window("kill"), policies=("continue",),
                  expect=lambda p: {"terminal": ["FAILED"], "load": "any", "leader_loss": True, "skip": ["I6", "I7"]}, extra_wait=240))
register(Scenario("H2", "Generator restart during the orphan window", generator_fault_in_orphan_window("restart"), policies=("continue",),
                  expect=lambda p: {"terminal": ["FAILED"], "load": "any", "leader_loss": True, "skip": ["I6", "I7"]}, extra_wait=240))


def j8_keda(run) -> None:
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)
    time.sleep(10)
    faults.start(leader)


register(Scenario("J8", "Fleet demand gauge on every replica across a failover", j8_keda, policies=("continue",),
                  expect=lambda p: leader_loss(p)))


def keys(mode: str) -> Callable:
    """`none`: no controller has a wrapping key. `different`: each has its own freshly generated key."""
    def prepare(run) -> None:
        for index in (1, 2, 3):
            os.environ[f"HALAB_WRAPPING_KEY_{index}"] = "" if mode == "none" else base64.b64encode(os.urandom(32)).decode()
        run.notes["wrapping_keys"] = mode
    return prepare


def k2_preflight_then_kill(run) -> None:
    status, body = run.api("POST", "/api/v1/tests/preflight", run.test_payload("halab-preflight"))
    run.notes["preflight_http"] = status
    run.notes["preflight_mentions_continuity"] = "failover_continuity_unavailable" in str(body)
    if status != 200 or not run.notes["preflight_mentions_continuity"]:
        run.failures.append(f"launch preflight (HTTP {status}) did not warn that continuity is unavailable without a wrapping key")
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)


register(Scenario("K2", "No wrapping key on any controller: continue behaves as fail", k2_preflight_then_kill, policies=("continue",),
                  prepare=keys("none"),
                  expect=lambda p: dict(FAILS, leader_loss=True)))


K3_REFUSAL = "refusing execution leadership: wrapping key mismatch"
K3_HOLD = 90  # seconds the survivors are watched with keys the installation does not know
K3_LEASE_READ_ATTEMPTS = 5


def k3_lease_generation(when: str) -> int:
    """The lease generation, read again on a failed read: a reading that cannot be taken is not a move."""
    for attempt in range(K3_LEASE_READ_ATTEMPTS):
        row = lab.lease_row()
        if row is not None and isinstance(row.get("generation"), int):
            return row["generation"]
        if attempt + 1 < K3_LEASE_READ_ATTEMPTS:
            time.sleep(2)
    raise LabError(f"K3: the execution lease could not be read {when} ({K3_LEASE_READ_ATTEMPTS} attempts)")


def k3_mismatched(run) -> None:
    """HA-05 as fixed: a controller whose key the installation does not know refuses leadership.

    The leader's key is the installation's key (it sealed the key canary; the others refused at
    boot). After it dies nobody may lead, so the run cannot end and the lease must not move. Then
    the operator does what the refusal tells them: the survivors get the installation's key and
    are recreated. One of them must lead and end the run.
    """
    run.at(run.profile["fault_at"])
    generation = k3_lease_generation("before the leader was killed")
    leader = lose(run, faults.kill)
    survivors = [name for name in halab.active_controllers() if name != leader]
    usurper, _ = run.wait_new_leader(leader, K3_HOLD)
    if usurper:
        run.failures.append(f"{usurper} was admitted with a wrapping key the installation does not know")
    after = k3_lease_generation("after the hold")
    run.notes["k3_lease_generation"] = {"before_loss": generation, "after_hold": after}
    if usurper is None and after != generation:
        run.failures.append(f"the lease moved from generation {generation} to {after} while no controller knew the installation's key")
    for name in survivors:
        result = halab.run(["docker", "logs", halab.container(name)], check=False, timeout=60)
        if K3_REFUSAL not in result.stdout + result.stderr:
            run.failures.append(f"{name} did not log {K3_REFUSAL!r}")
    key = os.environ.get(f"HALAB_WRAPPING_KEY_{halab.controller_index(leader)}", "")
    if not key:
        raise LabError(f"K3: no wrapping key recorded for {leader}")
    for name in survivors:
        os.environ[f"HALAB_WRAPPING_KEY_{halab.controller_index(name)}"] = key
    run.mark("wrapping_keys_repaired", controllers=survivors, key_of=leader)
    halab.compose("up", "-d", "--no-build", "--no-deps", "--force-recreate", *survivors, timeout=300)
    for name in survivors:
        halab.record_event("fault", fault="force-recreate", verified=bool(halab.container_state(name).get("running")), service=name)
    repaired, _ = run.wait_new_leader(leader, 180)
    if repaired is None:
        run.failures.append("no controller was admitted after the survivors were given the installation's key")


register(Scenario("K3", "Each controller has a different wrapping key; the operator then repairs the keys", k3_mismatched,
                  policies=("continue",), prepare=keys("different"),
                  # The generators orphan the run 30 + 12 + ORPHAN_GRACE s after the loss, long before the repair;
                  # the repaired leader finds nothing to adopt and fails it.
                  expect=lambda p: {"terminal": ["FAILED"], "load": "stops", "leader_loss": True, "skip": ["I7"],
                                    "stop_bound": 30 + 12 + ORPHAN_GRACE},
                  converge_bound=240, extra_wait=420))


def h0_generator_kill(run) -> None:
    run.at(run.profile["fault_at"])
    victim = run.generator_of("g2")
    run.mark("fault_begin", how=f"{victim} killed under a live leader")
    faults.kill(victim)


register(Scenario("H0", "Generator SIGKILL under a live leader (no loss tolerance)", h0_generator_kill,
                  load={"groups": 3}, expect=lambda p: {"terminal": ["FAILED"], "load": "any", "leader_loss": False, "skip": ["I6", "I7"]}))
register(Scenario("H0T", "Generator SIGKILL under a live leader (loss tolerated, one spare generator)", h0_generator_kill,
                  load={"groups": 3, "tolerate_generator_loss": True, "duration": 300},
                  expect=lambda p: {"terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False, "skip": ["I6", "I7"],
                                    "sources_may_change": True, "load_recovers": True}))


# --- J. control-plane features across a failover ----------------------------------------------------

def configure_webhook(run, events=("test_complete", "test_failed")) -> None:
    """Send run-completion events to the mock sink (Teams format)."""
    status, settings = run.api("GET", "/api/v1/system/settings")
    if status != 200 or not isinstance(settings, dict):
        raise LabError(f"cannot read system settings: HTTP {status}")
    settings["notifications"] = {"webhooks": [{"name": "halab-sink", "enabled": True, "url": "http://sinks:8091/teams/run-events",
                                               "format": "teams", "events": list(events)}]}
    settings["expected_revision"] = settings.get("revision")
    status, body = run.api("PUT", "/api/v1/system/settings", settings)
    if status != 200:
        raise LabError(f"cannot configure the webhook: HTTP {status} {str(body)[:200]}")
    run.mark("webhook_configured")


def with_webhook(inject: Callable, events=("test_complete", "test_failed")) -> Callable:
    def wrapped(run) -> None:
        configure_webhook(run, events)
        inject(run)
    return wrapped


ONE_EVENT = {"sinks": {"teams": 1}}

register(Scenario("J5a", "Run-completion webhook with no failover (control)", with_webhook(a3_baseline),
                  expect=lambda p: unaffected(**ONE_EVENT)))
register(Scenario("J5", "Run-completion webhook across a leader SIGKILL", with_webhook(b3_steady_kill),
                  expect=lambda p: leader_loss(p, **ONE_EVENT)))
# Under the fail policy the departing leader records the run ABORTED (FAILED if it crashes first).
# This subscription names test_complete and test_failed only, so an ABORTED run sends nothing (HA-18).
J5C_SINKS_BY_STATUS = {"ABORTED": {"teams": 0}, "FAILED": {"teams": 1}}
register(Scenario("J5c", "Run-completion webhook across a graceful leader stop", with_webhook(c1_sigterm),
                  expect=lambda p: graceful_loss(p, **ONE_EVENT, **({} if p == "continue" else {"sinks_by_status": J5C_SINKS_BY_STATUS}))))
# HA-18: test_aborted is a subscribable event; a subscription that names it
# hears about a run a graceful leader stop ended ABORTED, exactly once (J5c's
# subscription, without it, still hears nothing by design).
register(Scenario("J5d", "test_aborted webhook across a graceful leader stop", with_webhook(c1_sigterm, ("test_complete", "test_failed", "test_aborted")),
                  expect=lambda p: graceful_loss(p, **ONE_EVENT)))


def j5e_kill_at_completion(run) -> None:
    run.at(run.profile["duration"] - 0.5)
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)


register(Scenario("J5e", "Leader SIGKILL as the run reaches its duration", with_webhook(j5e_kill_at_completion), policies=("continue",),
                  expect=lambda p: {"terminal": ["COMPLETE", "COMPLETED"], "load": "any", "leader_loss": True, "skip": ["I7"], **ONE_EVENT}))


def k5_shared_identity(run) -> None:
    run.at(run.profile["fault_at"])
    owners = [row for row in halab.psql("SELECT owner_id FROM scheduler_leases WHERE name='controller-execution-leader'").splitlines()]
    run.notes["lease_owner_with_shared_identity"] = owners
    leader = lab.admitted_leaders()[0]
    run.mark("leader_loss", controller=leader)
    faults.kill(leader)
    run.wait_new_leader(leader)


def shared_identity(run) -> None:
    os.environ["HALAB_CONTROLLER_ID"] = "halab-same-id"


register(Scenario("K5", "Every controller configured with the same APEXLOAD_CONTROLLER_ID", k5_shared_identity, prepare=shared_identity,
                  expect=lambda p: leader_loss(p, identity_shared=True)))


def j2_keyed_create(run) -> None:
    """Idempotency-Key on run create across a failover, and apexctl's exit code on a transport error."""
    import subprocess
    key = f"halab-{run.seed}-{run.rep}"
    payload = run.test_payload("halab-keyed")
    headers = {"Idempotency-Key": key}
    status, body = run.api("POST", "/api/v1/tests", payload, headers=headers)
    first = body.get("id") if isinstance(body, dict) else None
    run.notes["first_create"] = {"http": status, "id": first}
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    during = []
    deadline = time.time() + 90
    second = None
    while time.time() < deadline:
        status, body = run.api("POST", "/api/v1/tests", payload, headers=headers, timeout=5)
        during.append(status)
        if status in (200, 201) and isinstance(body, dict):
            second = body.get("id")
            break
        time.sleep(2)
    run.notes["retries_http"] = during
    run.notes["retry_id"] = second
    rows = halab.psql("SELECT count(*) FROM tests WHERE name = 'halab-keyed'")
    run.notes["rows_named_halab_keyed"] = rows
    run.mark("keyed_create", first=first, second=second, rows=rows, during=during)
    apexctl = halab.STATE_DIR / "bin" / "apexctl"
    if apexctl.exists():
        result = subprocess.run([str(apexctl), "ci", "run", "--auth-mode=api-key", "--controller-url", "http://127.0.0.1:1",
                                 "--project-id", "halab", "--publish-check=false", "--script-path",
                                 str(halab.REPO / "examples" / "k8s-distributed-smoke.json"),
                                 "--json", str(run.raw / "apexctl-result.json"), "--junit", str(run.raw / "apexctl-results.xml")],
                                capture_output=True, text=True, timeout=180, env={"APEXLOAD_API_KEY": "halab-not-a-real-key", "PATH": "/usr/bin:/bin"})
        run.notes["apexctl_unreachable_exit_code"] = result.returncode
        if result.returncode != 3:
            run.failures.append(f"apexctl ci run exited {result.returncode} on a transport error; the documented code is 3")
    else:
        run.failures.append(f"apexctl was not built ({apexctl}); run `scripts/ha-lab/lab.py build`")
    if not first or first != second or rows != "1":
        run.failures.append(f"keyed create was not idempotent across the failover: first={first} retry={second} rows={rows}")


register(Scenario("J2", "Idempotency-Key run create retried across a failover; apexctl exit code on transport error", j2_keyed_create,
                  policies=("continue",), expect=leader_loss))


def c4_deployment_lease(run) -> None:
    run.script_id = run.seed_script()
    test_id = run.create_test("halab-under-lease", duration=30)
    token = os.urandom(32).hex()  # the route requires 64 hex characters
    headers = {"X-APEXLoad-Deployment-Lease-Token": token}
    status, body = run.api("POST", "/api/v1/system/deployment-lease/acquire",
                           {"owner_id": "github:halab/audit:1:1", "ttl_seconds": 600}, headers=headers)
    run.notes["acquire"] = {"http": status, "status": body.get("status") if isinstance(body, dict) else str(body)[:120]}
    if status != 200:
        raise LabError(f"could not acquire the deployment lease (HTTP {status}): {str(body)[:200]}")
    before, body = run.start_test(test_id)
    run.notes["start_under_lease"] = {"http": before, "body": str(body)[:200]}
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader)
    if not run.wait_edge():
        raise LabError("the edge did not route to the new leader within 20 s")
    after, body = run.start_test(test_id)
    run.notes["start_under_lease_after_failover"] = {"http": after, "body": str(body)[:200]}
    blocked_by_lease = "deployment lease" in run.notes["start_under_lease"]["body"] and "deployment lease" in str(body)
    status, _ = run.api("POST", "/api/v1/system/deployment-lease/release", {"owner_id": "github:halab/audit:1:1"}, headers=headers)
    run.notes["release_http"] = status
    released, _ = run.start_test(test_id)
    run.notes["start_after_release_http"] = released
    if released in (200, 202):
        run.test_id = test_id
        (run.raw / "test_id").write_text(test_id, encoding="utf-8")
        run.wait_terminal(120, test_id)
    run.mark("deployment_lease", before=before, after=after, released=released)
    if before in (200, 202) or after in (200, 202) or released not in (200, 202) or not blocked_by_lease:
        run.failures.append(f"deployment lease did not gate starts as documented: under lease {before}, after failover {after}, after release {released}")


register(Scenario("C4", "Deployment lease blocks new starts, across a failover", c4_deployment_lease, policies=("fail",), needs_run=False,
                  expect={"leader_loss": True}, watch_quiet=False))


# --- third tranche: start and finalize phases, mixed fleet, soak ---------------------------------------

def kill_during_start(delay: float) -> Callable:
    def inject(run) -> None:
        import threading
        run.script_id = run.seed_script()
        run.test_id = run.create_test()
        (run.raw / "test_id").write_text(run.test_id, encoding="utf-8")
        leader = run.leader()
        result: dict = {}
        thread = threading.Thread(target=lambda: result.update(http=run.start_test()[0]))
        run.t0 = time.time()
        thread.start()
        time.sleep(delay)
        run.mark("leader_loss", controller=leader, how=f"killed {delay}s after the start request")
        faults.kill(leader)
        thread.join(40)
        run.notes["start_http"] = result.get("http")
        run.notes["status_at_kill"] = run.status_anywhere()
        run.wait_new_leader(leader)
        time.sleep(40)  # past the interrupted-run settle time
        status = run.status_anywhere()
        if status in ("QUEUED", "PENDING"):  # the kill landed before the start committed: the run never began
            run.mark("never_started", status=status)
            return
        run.wait_terminal(run.profile["duration"] + 170)
    return inject


for _id, _delay in (("B5", 0.15), ("B6", 0.6)):
    register(Scenario(_id, f"Leader SIGKILL {_delay} s after the start request (staging / commit)", kill_during_start(_delay),
                      needs_run=False,
                      expect=lambda p: {"terminal": ["FAILED", "COMPLETE", "QUEUED", "PENDING"], "load": "any", "leader_loss": True,
                                        "skip": ["I6", "I7"], "allowed_open_statuses": ["QUEUED", "PENDING"]}))


def kill_after_duration(offset: float) -> Callable:
    def inject(run) -> None:
        run.at(run.profile["duration"] + offset)
        run.notes["status_at_kill"] = run.status_anywhere()
        leader = lose(run, faults.kill)
        run.wait_new_leader(leader)
    return inject


for _id, _offset, _what in (("B9", 1.0, "while generator archives are collected"), ("B10", 3.0, "during archive finalization")):
    register(Scenario(_id, f"Leader SIGKILL {_offset} s after the run's duration ({_what})", kill_after_duration(_offset),
                      expect=lambda p: {"terminal": ["COMPLETE", "COMPLETED", "FAILED"], "load": "any", "leader_loss": True, "skip": ["I7"]},
                      wait_archive=150))


def old_generator(run) -> None:
    image = os.environ.get("HALAB_OLD_GENERATOR_IMAGE", "")
    if not image:
        raise LabError("H4 needs HALAB_OLD_GENERATOR_IMAGE: the tag of a generator image built from an older commit")
    described = halab.run(["docker", "image", "inspect", "--format", "{{.Id}} {{.Created}}", image], check=False).stdout.strip()
    if not described:
        raise LabError(f"H4: image {image} is not present locally")
    set_image_override(run, "HALAB_GENERATOR_IMAGE_4", image)
    run.notes["generator_4_image"] = {"tag": image, "id_and_created": described}


register(Scenario("H4", "Mixed fleet: generator-4 runs an older image, leader SIGKILL", b3_steady_kill, prepare=old_generator,
                  expect=lambda p: {"terminal": ["FAILED", "COMPLETE", "COMPLETED"], "load": "any", "leader_loss": True, "skip": ["I6", "I7"]}))

SOAK_FAULTS = ("kill_leader", "pause_leader_35", "pause_leader_10", "pg_down_15", "pg_down_40", "redis_down_30",
               "leader_pg_cut_40", "kill_follower", "term_leader", "leader_gen_latency")


def l2_soak(run) -> None:
    """Back-to-back continue-policy runs, one seeded random fault in each, for the profile's soak time."""
    from scenarios_scaleout_extra import soak_seconds  # late: that module imports this one

    # HALAB_SOAK_SECONDS shortens the soak, as it does for SL1. A driver with a time limit must allow
    # the soak plus about 10 minutes (stack up, the last run's wait, settle and collection).
    seconds = soak_seconds(run)
    run.notes["soak_seconds"] = seconds
    run.script_id = run.seed_script()
    end = time.time() + seconds
    outcomes = []
    slow_starts: list[dict] = []
    not_started = 0  # consecutive
    index = 0
    while time.time() < end:
        index += 1
        for name in halab.CONTROLLERS:
            if not halab.container_state(name).get("running"):
                faults.start(name)
        try:
            run.leader(180)
        except LabError as err:
            outcomes.append({"run": index, "fault": "none", "status": "NO_LEADER", "detail": str(err)})
            break
        # A controller was just restarted or healed: wait until the edge routes to the leader, and
        # retry a create or start the edge still sent elsewhere, so a slow edge is not counted as a failed run.
        test_id, status, refusals = "", 0, []
        for _ in range(6):
            run.wait_edge(30)
            try:
                test_id = test_id or run.create_test(f"halab-soak-{index}", duration=150)
                status, _ = run.start_test(test_id)
            except LabError as err:
                status = -1
                refusals.append(str(err)[:80])
            if status in (200, 202):
                break
            if status != -1:
                refusals.append(f"start HTTP {status}")
            test_id = ""  # a refused start can leave its test FAILED: the next attempt creates a new one
            time.sleep(3)
        if refusals:
            # Every refusal is kept: a leader that turns starts away after each fault must not soak clean.
            run.mark("soak_start_refused", run=index, refusals=refusals)
            slow_starts.append({"run": index, "refusals": refusals})
        if status not in (200, 202):
            # Recorded as a failed soak run, and the soak goes on: how long the installation stays
            # unable to start a test is part of what the soak measures.
            outcomes.append({"run": index, "fault": "none", "start_http": status, "status": "NOT_STARTED", "error": "create or start refused six times"})
            not_started += 1
            if not_started >= 8:
                break
            time.sleep(20)
            continue
        not_started = 0
        run.extra_tests.append(test_id)
        started = time.time()
        fault = run.rng.choice(SOAK_FAULTS)
        time.sleep(run.rng.uniform(25, 60))
        try:
            leader = run.leader(120)
        except LabError as err:
            outcomes.append({"run": index, "fault": "none", "start_http": status, "status": "NO_LEADER", "error": str(err)[:160]})
            break
        run.mark("soak_fault", fault=fault, run=index, test_id=test_id, leader=leader)
        if fault == "kill_leader":
            faults.kill(leader)
        elif fault == "term_leader":
            faults.term(leader); faults.start(leader)
        elif fault.startswith("pause_leader"):
            faults.pause(leader); time.sleep(int(fault.rsplit("_", 1)[1])); faults.unpause(leader)
        elif fault.startswith("pg_down"):
            faults.pg_stop(); time.sleep(int(fault.rsplit("_", 1)[1])); faults.pg_start()
        elif fault == "redis_down_30":
            faults.redis_stop(); time.sleep(30); faults.redis_start()
        elif fault == "leader_pg_cut_40":
            faults.partition(f"{leader}:pg"); time.sleep(40); faults.heal(leader)
        elif fault == "kill_follower":
            faults.kill(run.followers(leader)[0])
        elif fault == "leader_gen_latency":
            faults.latency(f"{leader}:all-gen", 300, 50); time.sleep(40); faults.heal(leader)
        final = run.wait_terminal(max(30, 150 + 200 - (time.time() - started)), test_id)
        outcomes.append({"run": index, "fault": fault, "start_http": status, "status": final,
                         "error": (run.test(test_id).get("error") or "")[:160]})
        faults.heal("all")
    run.notes["soak_runs"] = outcomes
    run.notes["soak_summary"] = {}
    for outcome in outcomes:
        bucket = run.notes["soak_summary"].setdefault(outcome["fault"], {})
        bucket[outcome["status"]] = bucket.get(outcome["status"], 0) + 1
    run.mark("soak_done", runs=len(outcomes), summary=run.notes["soak_summary"])
    run.notes["soak_start_refusals"] = slow_starts
    stuck = [item for item in slow_starts if len(item["refusals"]) > 2]
    if stuck:
        run.failures.append(f"{len(stuck)} soak runs were refused more than twice before they started: "
                            + "; ".join(f"run {item['run']}: {item['refusals'][-1]}" for item in stuck[:6]))
    bad = [o for o in outcomes if o["status"] not in ("COMPLETE", "COMPLETED")]
    if bad:
        run.failures.append(f"{len(bad)} of {len(outcomes)} soak runs did not complete: "
                            + "; ".join(f"run {o['run']} after {o['fault']}: {o['status']}" for o in bad[:8]))


register(Scenario("L2", "Soak: back-to-back continue-policy runs with one seeded random fault each", l2_soak, policies=("continue",),
                  needs_run=False, reps=1, load={"soak_seconds": 7200},
                  expect={"runs_must_end": True, "tolerate_stalls": True},
                  converge_bound=180))


# --- S. multi-controller scale-out qualification (Section 12, Scenarios 1..24) -------------

SCALEOUT_DEFAULT_GENS = "slot-{slot}-a:190{slot}1,slot-{slot}-b:190{slot}2"
SCALEOUT_3SLOT_GENS = "slot-{slot}-only:1910{slot}"
SCALEOUT_DEFAULT_GEN_SLOTS = {
    "generator-1": 0, "generator-2": 0,
    "generator-3": 1, "generator-4": 1,
}
SCALEOUT_3SLOT_GEN_SLOTS = {
    "generator-1": 0, "generator-2": 1, "generator-3": 2,
}


# standbys is the fixed-mode standby reserve (APEXLOAD_CONTROLLER_STANDBYS).
# Since #536 a reserved standby takes only slot 0, or a worker slot that still
# has work: an emptied worker slot is refilled once the replica count is back.
# Scenarios restart a killed controller, as a Deployment would, before they
# wait for an emptied worker slot. S12 and S20 run with standbys=0.
def prepare_scaleout(*, max_slots: int = 2, autoscaling: bool = False, standbys: int = 1,
                     controllers: int = 3, generators: str = SCALEOUT_DEFAULT_GENS, **extra: str) -> Callable:
    def _prepare(_run) -> None:
        os.environ["HALAB_SCALE_OUT"] = "true"
        os.environ["HALAB_AUTOSCALING"] = "true" if autoscaling else "false"
        os.environ["HALAB_MAX_SLOTS"] = str(max_slots)
        os.environ["HALAB_STANDBYS"] = str(standbys)
        os.environ["HALAB_CONTROLLERS"] = str(controllers)
        os.environ["HALAB_GENERATORS"] = generators
        for k, v in extra.items():
            os.environ[k] = v
    return _prepare


def _slot_leases_strict(attempts: int = 5) -> list[dict]:
    """The slot lease rows, retried: lab.slot_leases() answers [] on a read error, which must never
    pass for "no lease" (a baseline generation of 0 would make any later term look new)."""
    for attempt in range(attempts):
        rows = lab.slot_leases()
        if rows:
            return rows
        time.sleep(0.5 * (attempt + 1))
    raise LabError(f"could not read the slot lease rows after {attempts} attempts")


def _slot_generation(slot: int) -> int:
    rows = {r["slot"]: r for r in _slot_leases_strict()}
    generation = int((rows.get(slot) or {}).get("generation") or 0)
    if generation < 1:
        raise LabError(f"slot {slot} has no lease row to take a generation from: {rows.get(slot)}")
    return generation


def _wait_new_slot_term(run, slot: int, after_generation: int, timeout: float = 90) -> str | None:
    """Holder of `slot` once its lease is live at a generation above `after_generation`, whichever controller took it."""
    if after_generation < 1:
        raise LabError(f"no baseline generation for slot {slot} (got {after_generation}): any live term would look new")
    deadline = time.time() + timeout
    while time.time() < deadline:
        for row in lab.slot_leases():
            if (row["slot"] == slot and row.get("expires_in", 0) > 0 and row.get("holder")
                    and int(row.get("generation") or 0) > after_generation):
                run.mark("new_slot_holder", slot=slot, holder=row["holder"])
                return row["holder"]
        time.sleep(0.5)
    return None


def _wait_slot_holders(run, slots: tuple[int, ...], timeout: float = 90) -> dict[int, str]:
    deadline = time.time() + timeout
    found: dict[int, str] = {}
    while time.time() < deadline:
        rows = {r["slot"]: r for r in lab.slot_leases() if r.get("expires_in", 0) > 0 and r.get("holder")}
        if all(s in rows for s in slots):
            return {s: rows[s]["holder"] for s in slots}
        found = {s: rows[s]["holder"] for s in slots if s in rows}
        time.sleep(0.5)
    raise LabError(f"timed out waiting for slot holders {slots}; got {found}")


def _update_settings(run, mutate: Callable[[dict], None], headers: dict | None = None) -> dict:
    url = f"http://127.0.0.1:{halab.port('edge')}/api/v1/system/settings"
    status, resp_headers, raw = halab.http("GET", url, timeout=10, headers=headers)
    try:
        body = json.loads(raw) if raw else None
    except ValueError:
        body = raw.decode("utf-8", "replace")
    if status != 200 or not isinstance(body, dict):
        raise LabError(f"GET /api/v1/system/settings failed: HTTP {status} {str(body)[:200]}")
    settings = body.get("settings") if isinstance(body.get("settings"), dict) else dict(body)
    etag = next((str(v).strip() for k, v in (resp_headers or {}).items() if k.lower() == "etag"), "")
    revision = body.get("revision") or settings.get("revision") or etag.strip('"')
    payload = dict(settings)
    mutate(payload)
    if revision:
        payload["expected_revision"] = revision
    put_headers = dict(headers or {})
    if etag:
        put_headers["If-Match"] = etag
    elif revision:
        put_headers["If-Match"] = f'"{revision}"'
    status, updated = run.api("PUT", "/api/v1/system/settings", payload, timeout=10, headers=put_headers)
    if status != 200 or not isinstance(updated, dict):
        raise LabError(f"PUT /api/v1/system/settings failed: HTTP {status} {str(updated)[:300]}")
    return updated


def _create_slot_pool(run, name: str, slot: int, members: list[tuple[str, str]]) -> str:
    payload = {
        "name": name,
        "cloud_provider": "onprem",
        "execution_slot": slot,
        "min_size": 0,
        "max_size": max(2, len(members)),
        "desired_size": len(members),
        "members": [{"generator_id": gid, "target": tgt, "status": "ready"} for gid, tgt in members],
    }
    status, body = run.api("POST", "/api/v1/fleet/pools", payload, timeout=10)
    if status not in (200, 201) or not isinstance(body, dict) or not body.get("id"):
        raise LabError(f"POST /api/v1/fleet/pools ({name}, slot {slot}) failed: HTTP {status} {str(body)[:250]}")
    return body["id"]


def _start_pinned_run(run, name: str, slot: int, pool_id: str | None = None,
                      duration: int = 45, vusers: int = 4, policy: str = "continue",
                      groups: int = 2, set_watched: bool = False, ramp_up: str | None = None) -> str:
    assignment: dict = {"failover_policy": policy}
    if pool_id:
        assignment["mode"] = "pool"
        assignment["pool_id"] = pool_id
    create_kwargs: dict = {"duration": duration, "vusers": vusers, "groups": groups, "assignment": assignment}
    if ramp_up is not None:
        create_kwargs["ramp_up"] = ramp_up
    test_id = run.create_test(name, **create_kwargs)
    if set_watched:
        run.test_id = test_id
        (run.raw / "test_id").write_text(test_id, encoding="utf-8")
    else:
        run.extra_tests.append(test_id)
    status, body = run.start_test(test_id)
    if status not in (200, 202):
        raise LabError(f"start {name} ({test_id}) failed: HTTP {status} {str(body)[:250]}")
    deadline = time.time() + 30
    rec = run.test(test_id)
    while time.time() < deadline and (rec.get("status") != "RUNNING" or rec.get("execution_slot") != slot):
        time.sleep(0.3)
        rec = run.test(test_id)
    if rec.get("status") != "RUNNING" or rec.get("execution_slot") != slot:
        raise LabError(f"{name} ({test_id}) did not reach RUNNING on slot {slot} within 30s: status={rec.get('status')} slot={rec.get('execution_slot')} reason={rec.get('pending_reason')}")
    if set_watched and not run.t0:
        run.t0 = time.time()
    return test_id


def _wait_archive_csv(run, test_id: str, timeout: float = 45.0) -> tuple[int, bytes]:
    deadline = time.time() + timeout
    last_status, last_body = 0, b""
    url = f"http://127.0.0.1:{halab.port('edge')}/api/v1/tests/{test_id}/archive/report?profile=engineer&format=csv"
    while time.time() < deadline:
        last_status, _, last_body = halab.http("GET", url, timeout=15)
        if last_status == 200 and last_body:
            return last_status, last_body
        time.sleep(0.5)
    return last_status, last_body


def _read_ws_test_frame(base_url: str, test_id: str, timeout: float = 10.0) -> bytes:
    import base64 as _b64
    import socket as _sock
    import urllib.parse as _up
    parsed = _up.urlparse(base_url)
    host = parsed.hostname or "127.0.0.1"
    port = parsed.port or (443 if parsed.scheme == "https" else 80)
    key = _b64.b64encode(os.urandom(16)).decode("ascii")
    path = f"/api/v1/tests/{test_id}/stream"
    req = (
        f"GET {path} HTTP/1.1\r\n"
        f"Host: {host}:{port}\r\n"
        f"Upgrade: websocket\r\n"
        f"Connection: Upgrade\r\n"
        f"Sec-WebSocket-Key: {key}\r\n"
        f"Sec-WebSocket-Version: 13\r\n\r\n"
    ).encode("ascii")
    with _sock.create_connection((host, port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        sock.sendall(req)
        buf = b""
        while b"\r\n\r\n" not in buf:
            chunk = sock.recv(4096)
            if not chunk:
                break
            buf += chunk
        head, rest = (buf.split(b"\r\n\r\n", 1) + [b""])[:2]
        if b"101 " not in head.split(b"\r\n", 1)[0]:
            raise LabError(f"WS {path} on {base_url} did not return 101: {head[:200]!r}")
        data = rest
        deadline = time.time() + timeout
        while len(data) < 2 and time.time() < deadline:
            chunk = sock.recv(4096)
            if not chunk:
                break
            data += chunk
        if len(data) < 2:
            return b""
        length = data[1] & 0x7F
        offset = 2
        if length == 126 and len(data) >= 4:
            length = int.from_bytes(data[2:4], "big")
            offset = 4
        elif length == 127 and len(data) >= 10:
            length = int.from_bytes(data[2:10], "big")
            offset = 10
        while len(data) < offset + length and time.time() < deadline:
            chunk = sock.recv(4096)
            if not chunk:
                break
            data += chunk
        return data[offset:offset + length]


def _assert_combined_archives(run, test_ids: list[str]) -> None:
    import csv as _csv
    import io as _io
    total_archived = 0
    for tid in test_ids:
        status, body = _wait_archive_csv(run, tid, timeout=45.0)
        if status != 200:
            run.failures.append(f"archive/report for {tid[:8]} returned HTTP {status}")
            return
        rows = {(r[0], r[1], r[2]): r[3] for r in _csv.reader(_io.StringIO(body.decode("utf-8", "replace"))) if len(r) >= 4}
        completeness = rows.get(("overview", "", "completeness_status"), "")
        if completeness not in ("complete", "needs_review"):
            run.failures.append(f"archive/report for {tid[:8]} unexpected completeness_status={completeness!r}")
            return
        try:
            total_archived += int(float(rows.get(("metric_populations", "action", "count"), "nan")))
        except ValueError:
            run.failures.append(f"archive/report for {tid[:8]} missing action count")
            return
    status, stats = halab.http_json("GET", f"http://127.0.0.1:{halab.port('target')}/__stats?since={int(run.t0 or time.time()) - 30}", timeout=10)
    if status != 200 or not isinstance(stats, dict):
        run.failures.append(f"target __stats returned HTTP {status}")
        return
    received = sum(sum(sec.values()) for sec in (stats.get("seconds") or {}).values())
    run.notes["combined_archive_fidelity"] = {"archived": total_archived, "received": received}
    if received > 0 and abs(total_archived - received) / received > 0.01:
        run.failures.append(f"combined archive fidelity delta too large: archived={total_archived} received={received}")


def _set_watched(run, test_id: str) -> None:
    if test_id in run.extra_tests:
        run.extra_tests.remove(test_id)
    run.test_id = test_id
    (run.raw / "test_id").write_text(test_id, encoding="utf-8")


_SO_TERMINAL = frozenset({"COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED"})
_SO_PRE_EXECUTION = frozenset({"DRAFT", "QUEUED", "PENDING", "INITIALIZING", "SHAKEOUT_REVIEW"})


def _failovers(rec: dict) -> list:
    return list((((rec or {}).get("continuity") or {}).get("failovers")) or [])


def _placement(test_id: str) -> dict:
    """A test's placement columns and its quota reservation, read straight from PostgreSQL."""
    raw = halab.psql(
        "SELECT status, placement_state, COALESCE(execution_slot, 0), COALESCE(execution_generation, 0), grant_slot, "
        "grant_owner_id, grant_generation, (SELECT count(*) FROM test_quota_reservations q WHERE q.test_id = t.id), "
        "COALESCE(started_at::text, ''), 'end' "
        f"FROM tests t WHERE t.id = '{test_id}'")
    if not raw:
        return {}
    cols = raw.split("\t")
    if len(cols) < 10:
        return {"raw": raw}
    return {"status": cols[0], "placement_state": cols[1], "execution_slot": int(cols[2]), "execution_generation": int(cols[3]),
            "grant_slot": int(cols[4]), "grant_owner_id": cols[5], "grant_generation": int(cols[6]),
            "reservations": int(cols[7]), "started_at": cols[8]}


def _wait_placement_in_db(test_id: str, state: str, seconds: float = 10.0) -> dict:
    """Block inside PostgreSQL until the test's placement_state is `state`, polling every 10 ms.

    One round trip instead of one `docker exec` per poll: a busy Docker host makes each exec take
    long enough to miss a grant that lasts under a second. Returns the grant columns of the first
    row seen in that state ({} if it never was)."""
    loops = max(1, int(seconds * 100))
    raw = halab.psql(
        "DO $$ DECLARE r text; BEGIN PERFORM set_config('halab.seen', '', false); "
        f"FOR i IN 1..{loops} LOOP "
        "SELECT concat_ws(',', status, grant_slot, grant_generation, COALESCE(execution_generation, 0), grant_owner_id) INTO r "
        f"FROM tests WHERE id = '{test_id}' AND placement_state = '{state}'; "
        "IF r IS NOT NULL THEN PERFORM set_config('halab.seen', r, false); RETURN; END IF; "
        "PERFORM pg_sleep(0.01); END LOOP; END $$; SELECT current_setting('halab.seen', true)",
        timeout=seconds + 15)
    cols = raw.split(",")
    if len(cols) < 5:
        return {}
    return {"status": cols[0], "placement_state": state, "grant_slot": int(cols[1] or 0), "grant_generation": int(cols[2] or 0),
            "execution_generation": int(cols[3] or 0), "grant_owner_id": cols[4]}


def _unstamped_in_queue(row: dict) -> bool:
    """Returned to the queue unstamped: startable, no grant, no slot term, no quota reservation."""
    return (row.get("status") in ("QUEUED", "PENDING") and row.get("placement_state") == "unbound"
            and row.get("grant_slot") == 0 and not row.get("grant_owner_id") and row.get("grant_generation") == 0
            and row.get("execution_generation") == 0 and row.get("execution_slot") == 0 and row.get("reservations") == 0)


def _logs_since(service: str, since: float) -> str:
    stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(since - 2))
    res = halab.run(["docker", "logs", "--timestamps", "--since", stamp, halab.container(service)], check=False, timeout=30)
    return (res.stdout or "") + (res.stderr or "")


def _log_lines(services, since: float, *needles: str) -> list[str]:
    """Lines of the services' logs since `since` that contain every needle, each prefixed with its service."""
    out = []
    for service in services:
        for line in _logs_since(service, since).splitlines():
            if all(n in line for n in needles):
                out.append(f"{service}: {line[:400]}")
    return out


def _log_field_is(line: str, key: str, value: int) -> bool:
    """True when a JSON log line carries "key":value exactly: "generation":2 matches neither 20 nor 2.5,
    and a number at the very end of the line never matches, because `_log_lines` cuts lines and
    "generation":2 may be what is left of "generation":23."""
    import re
    return re.search(r'"%s":%d(?=[,}\s])' % (re.escape(key), value), line) is not None


def _log_time(line: str) -> float | None:
    """Host time of a `docker logs --timestamps` line as `_log_lines` returns it."""
    import datetime as _dt
    try:
        stamp = line.split(": ", 1)[1].split(" ", 1)[0]
        return _dt.datetime.fromisoformat(stamp[:26] + "+00:00").timestamp()
    except (IndexError, ValueError):
        return None


def _generator_epoch(service: str) -> dict:
    """The generator's durable execution epoch (generation and lease owner token)."""
    res = halab.run(["docker", "exec", halab.container(service), "sh", "-c", "cat /data/state/*.execution-epoch.json 2>/dev/null"],
                    check=False, timeout=15)
    for line in (res.stdout or "").splitlines():
        line = line.strip()
        if line.startswith("{"):
            try:
                state = json.loads(line)
            except ValueError:
                continue
            return {"generation": int(state.get("generation") or 0), "owner": str(state.get("lease_owner_id") or "")}
    return {}


def _slot_lease(slot: int) -> dict:
    row = next((r for r in _slot_leases_strict() if r["slot"] == slot), {})
    if not row:
        raise LabError(f"slot {slot} has no lease row")
    return row


def _readiness(service: str, slot: int | None = None) -> tuple[int, dict]:
    query = f"?slot={slot}" if slot is not None else ""
    status, body = halab.http_json("GET", halab.controller_url(service) + "/api/v1/system/execution-readiness" + query, timeout=3)
    return status, body if isinstance(body, dict) else {}


class _RunsOnceWatch:
    """Watches one test row in PostgreSQL from before a fault until it ends, and fails the run if it is
    ever started a second time: a pre-execution status after RUNNING, a second RUNNING episode, or a
    start time that changes after RUNNING. Start it before the fault so no episode goes unseen."""

    def __init__(self, test_id: str, label: str, interval: float = 0.4) -> None:
        import threading
        self.test_id, self.label, self.interval = test_id, label, interval
        self.status, self.prev, self.episodes, self.ran_start = "", "", 0, ""
        self.seen: list[str] = []
        self.problems: list[str] = []
        self.first_stamped_at: float | None = None  # first in_window / INITIALIZING / RUNNING seen
        self.running_at: list[float] = []
        self.terminal_at: float | None = None
        self.started_watching = time.time()
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._loop, daemon=True)
        self._thread.start()

    def _loop(self) -> None:
        while not self._stop.is_set():
            try:
                row = _placement(self.test_id)
            except LabError:
                self._stop.wait(1)
                continue
            now = time.time()
            status = row.get("status", "")
            if status and (not self.seen or self.seen[-1] != status):
                self.seen.append(status)
            if self.first_stamped_at is None and (row.get("placement_state") == "in_window" or status in ("INITIALIZING", "RUNNING")):
                self.first_stamped_at = now
            if status == "RUNNING" and self.prev != "RUNNING":
                self.episodes += 1
                self.running_at.append(now)
                if self.episodes == 2:
                    self.problems.append(f"{self.label}: test {self.test_id[:8]} entered RUNNING a second time (statuses {self.seen})")
            if self.episodes and status in _SO_PRE_EXECUTION and not any("went back to" in x for x in self.problems):
                self.problems.append(f"{self.label}: test {self.test_id[:8]} went back to {status} after it ran (statuses {self.seen})")
            start = row.get("started_at", "")
            if status == "RUNNING" and start:
                if self.ran_start and start != self.ran_start and not any("start time changed" in x for x in self.problems):
                    self.problems.append(f"{self.label}: test {self.test_id[:8]} start time changed after it ran: {self.ran_start} -> {start}")
                self.ran_start = self.ran_start or start
            self.prev = status or self.prev
            self.status = status or self.status
            if status in _SO_TERMINAL:
                self.terminal_at = now
                return
            self._stop.wait(self.interval)

    def finish(self, run, max_wait: float) -> str:
        """Wait up to max_wait for the test to end, then record and judge what the watch saw."""
        self._thread.join(max_wait)
        self._stop.set()
        self._thread.join(5)
        run.notes.setdefault("runs_once", {})[self.label] = {
            "test_id": self.test_id, "statuses": self.seen, "running_episodes": self.episodes, "started_at": self.ran_start,
            "watched_from": round(self.started_watching, 2)}
        for problem in dict.fromkeys(self.problems):
            run.failures.append(problem)
        if self.status in _SO_TERMINAL:
            run.mark("terminal", status=self.status, test_id=self.test_id)
        else:
            run.mark("terminal_timeout", last_status=self.status, test_id=self.test_id)
        return self.status


def _wait_runs_once(run, test_id: str, max_wait: float, label: str) -> str:
    """_RunsOnceWatch from now until the test ends (for callers with no fault still to come)."""
    return _RunsOnceWatch(test_id, label).finish(run, max_wait)


def _target_load(since: float, until: float) -> dict[str, int]:
    """Requests the target received per source address in whole seconds [since, until]."""
    status, body = halab.http_json("GET", f"http://127.0.0.1:{halab.port('target')}/__stats?since={int(since)}", timeout=10)
    if status != 200 or not isinstance(body, dict):
        raise LabError(f"target stats unreadable: HTTP {status}")
    out: dict[str, int] = {}
    for second, by_source in (body.get("seconds") or {}).items():
        if int(since) <= int(second) <= int(until):
            for source, count in (by_source or {}).items():
                out[source] = out.get(source, 0) + int(count)
    return out


def _controller_loads() -> dict[int, dict]:
    """Live controller instances by execution slot: load score (milli) and state, as placement reads them."""
    raw = halab.psql("SELECT execution_slot, id, state, load_score_milli FROM controller_instances "
                     "WHERE expires_at > clock_timestamp() AND execution_slot IS NOT NULL ORDER BY execution_slot")
    out: dict[int, dict] = {}
    for line in raw.splitlines():
        cols = line.split("\t")
        if len(cols) == 4:
            out[int(cols[0])] = {"id": cols[1], "state": cols[2], "load_milli": int(cols[3])}
    return out


def _probe_from_pod(network: str, *curl_args: str) -> tuple[int, str]:
    """One curl from a throwaway container on a lab network (a pod inside the cluster): (HTTP status, body)."""
    import shlex as _shlex
    cmd = "curl -sS --max-time 8 -o /tmp/body -w '%{http_code}' " + " ".join(_shlex.quote(a) for a in curl_args) + "; echo; cat /tmp/body"
    res = halab.tools(network, "sh", "-c", cmd, timeout=40)
    first, _, body = (res.stdout or "").partition("\n")
    try:
        return int(first.strip()[-3:]), body
    except ValueError:
        return 0, (res.stdout or "") + (res.stderr or "")


# S01: Two slots running; kill worker. Standby adopts only worker's run.
def s01_worker_kill(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s01-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    p1 = _create_slot_pool(run, "s01-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t0_id = _start_pinned_run(run, "s01-primary-run", 0, p0, duration=45)
    t1_id = _start_pinned_run(run, "s01-worker-run", 1, p1, duration=45, set_watched=True)
    run.t0 = time.time()
    run.mark("run_started", slot0=t0_id, slot1=t1_id, holders=holders)
    run.at(12)
    worker = holders[1]
    run.mark("leader_loss", controller=worker, slot=1)
    faults.kill(worker)
    new_worker = run.wait_new_slot_holder(1, worker, timeout=90)
    if not new_worker:
        run.failures.append("standby did not take slot 1 after worker SIGKILL")
    final0 = run.wait_terminal(120, t0_id)
    final1 = run.wait_terminal(120, t1_id)
    if final0 not in ("COMPLETE", "COMPLETED") or final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"runs did not complete cleanly: slot0={final0} slot1={final1}")
    # Verify slot 0's run had 0 failovers (was never disturbed) while slot 1 had >= 1 failover
    r0 = run.test(t0_id)
    if len(((r0.get("continuity") or {}).get("failovers")) or []) != 0:
        run.failures.append(f"primary run {t0_id[:8]} recorded spurious failover during worker kill: {r0.get('continuity')}")
    _assert_combined_archives(run, [t0_id, t1_id])


register(Scenario(
    "S01", "Scale-out 2 slots: SIGKILL worker; standby adopts only worker's run",
    s01_worker_kill, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 45, "fault_at": 12, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": True,
            "watched_slot": 1},
))


# S02: Two slots running; SIGKILL primary. Worker finishes with archive; new primary mirrors & enforces quota.
def s02_primary_kill_worker_survives(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    _update_settings(run, lambda s: s.setdefault("general", {}).update({"max_concurrent_tests": 2}))
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s02-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    p1 = _create_slot_pool(run, "s02-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t0_id = _start_pinned_run(run, "s02-primary-run", 0, p0, duration=80, set_watched=True)
    t1_id = _start_pinned_run(run, "s02-worker-run", 1, p1, duration=80)
    run.t0 = time.time()
    run.at(12)
    primary = holders[0]
    run.mark("leader_loss", controller=primary, slot=0)
    faults.kill(primary)
    new_primary, _ = run.wait_new_leader(primary, timeout=90)
    if not new_primary:
        run.failures.append("no standby promoted to slot 0 after primary SIGKILL")
    run.wait_edge(20)
    # New primary must count worker run on slot 1 + adopted slot 0 run against max_concurrent_tests=2.
    t3_id = run.create_test("s02-quota-probe", duration=10, vusers=2, groups=2)
    run.extra_tests.append(t3_id)
    st3, b3 = run.start_test(t3_id)
    b3_status = str((b3.get("status") if isinstance(b3, dict) else "") or "").lower()
    b3_test_status = str((((b3.get("test") or {}).get("status")) if isinstance(b3, dict) else "") or "").upper()
    run.notes["quota_during_concurrent"] = {"http": st3, "status": b3_status, "test_status": b3_test_status, "body": str(b3)[:200]}
    deferred = (st3 in (409, 429)) or (st3 in (200, 202) and (b3_status == "pending" or b3_test_status == "PENDING"))
    if not deferred:
        run.failures.append(f"new primary failed to enforce global max_concurrent_tests=2 with worker running: HTTP {st3} {str(b3)[:200]}")
    # Remove the probe so it does not auto-promote after t0/t1 finish and affect target request stats.
    run.api("POST", f"/api/v1/tests/{t3_id}/stop", {}, timeout=10)
    run.api("DELETE", f"/api/v1/tests/{t3_id}", timeout=10)
    if t3_id in run.extra_tests:
        run.extra_tests.remove(t3_id)
    final0 = run.wait_terminal(150, t0_id)
    final1 = run.wait_terminal(150, t1_id)
    r1 = run.test(t1_id)
    if final0 not in ("COMPLETE", "COMPLETED") or final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"runs did not complete cleanly: slot0={final0} slot1={final1}")
    if len(((r1.get("continuity") or {}).get("failovers")) or []) != 0:
        run.failures.append(f"worker run {t1_id[:8]} recorded spurious failover during primary kill: {r1.get('continuity')}")
    _assert_combined_archives(run, [t0_id, t1_id])


register(Scenario(
    "S02", "Scale-out 2 slots: SIGKILL primary; worker finishes & new primary mirrors/counts quota",
    s02_primary_kill_worker_survives, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 80, "fault_at": 12, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": True,
            "watched_slot": 0},
))


# S03: Primary and worker die together with 1 standby -> slot 0 taken first; the worker's run keeps
# running on its generators (continue policy) until the replacement adopts it; its unstamped grant
# returns to the queue.
def s03_dual_death_slot0_priority(run) -> None:
    import threading
    holders = _wait_slot_holders(run, (0, 1))
    standby = next(c for c in halab.active_controllers() if c not in holders.values())
    primary, worker = holders[0], holders[1]
    w_idx = halab.controller_index(worker)
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s03-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    p1 = _create_slot_pool(run, "s03-slot1", 1, [("halab-generator-3", "slot-1-a:19011")])
    # A second slot-1 pool for the test the worker holds only a grant for when it dies.
    p1g = _create_slot_pool(run, "s03-slot1-grant", 1, [("halab-generator-4", "slot-1-b:19012")])
    t0_id = _start_pinned_run(run, "s03-slot0-run", 0, p0, duration=75, set_watched=True)
    t1_id = _start_pinned_run(run, "s03-slot1-run", 1, p1, duration=75)
    t2_id = run.create_test("s03-unstamped-grant", duration=20, vusers=2, groups=1,
                            assignment={"mode": "pool", "pool_id": p1g, "failover_policy": "continue"})
    run.t0 = time.time()
    run.at(12)
    slot1_gen_before = next((r["generation"] for r in lab.slot_leases() if r["slot"] == 1), 0)
    # Slow the primary's grant call to the worker so both die while t2's row is granted to slot 1, unstamped.
    faults.latency(f"{primary}:peer-{w_idx}", 1500, 0)
    res2: dict = {}
    th2 = threading.Thread(target=lambda: res2.update(start=run.start_test(t2_id)))
    th2.start()
    _wait_placement_in_db(t2_id, "granted", 10)
    # The worker first: it is the one that would commit the grant.
    run.mark("leader_loss", controller=holders[0], both=[holders[0], holders[1]])
    faults.kill(holders[1])
    faults.kill(holders[0])
    faults.heal(primary)
    granted_row = _placement(t2_id)
    run.notes["s03_grant_at_kill"] = granted_row
    grant_held = (granted_row.get("placement_state") == "granted" and granted_row.get("grant_slot") == 1
                  and granted_row.get("execution_generation") == 0)
    if not grant_held:
        run.failures.append(f"s03 did not hold an unstamped slot-1 grant when primary and worker died: {granted_row}")
    new_primary, _ = run.wait_new_leader(holders[0], timeout=90)
    if new_primary != standby:
        run.failures.append(f"sole standby {standby} did not take slot 0 first; got {new_primary}")
    # Start killed worker so it re-acquires slot 1 at a strictly newer generation and adopts slot 1's run.
    faults.start(holders[1])
    th2.join(25)
    deadline = time.time() + 90
    new_worker = ""
    t1_status_in_gap: list[str] = []
    while time.time() < deadline:
        st1 = _placement(t1_id).get("status", "")
        if st1 and (not t1_status_in_gap or t1_status_in_gap[-1] != st1):
            t1_status_in_gap.append(st1)
        row1 = next((r for r in lab.slot_leases() if r["slot"] == 1 and r.get("expires_in", 0) > 0 and r.get("holder")), None)
        if row1 and row1.get("generation", 0) > slot1_gen_before:
            new_worker = row1["holder"]
            break
        time.sleep(0.5)
    run.notes["s03_slot1_run_until_replacement"] = t1_status_in_gap
    if not new_worker:
        run.failures.append("replacement controller did not recover slot 1")
    elif new_worker == new_primary:
        run.failures.append(f"the controller that took slot 0 ({new_primary}) also took slot 1")
    if any(st in _SO_TERMINAL for st in t1_status_in_gap):
        run.failures.append(f"slot 1's continue-policy run ended before a replacement took slot 1: {t1_status_in_gap}")
    if grant_held:
        # The unstamped grant goes back to the queue: no grant, no slot term, no reservation; it never ran.
        queue_deadline = time.time() + 60
        row2 = _placement(t2_id)
        while time.time() < queue_deadline and not _unstamped_in_queue(row2):
            time.sleep(0.5)
            row2 = _placement(t2_id)
        run.notes["s03_unstamped_grant_after"] = {"row": row2, "start": str(res2)[:200]}
        if not _unstamped_in_queue(row2):
            run.failures.append(f"slot 1's unstamped grant did not return to the queue after the worker died: {row2}")
        if row2.get("started_at"):
            run.failures.append(f"the test held only as a grant was started: {row2}")
        run.api("POST", f"/api/v1/tests/{t2_id}/stop", {}, timeout=10)
        run.api("DELETE", f"/api/v1/tests/{t2_id}", timeout=10)
    else:
        # It was stamped (and may run): count its load and archive like the other runs.
        run.extra_tests.append(t2_id)
    final0 = run.wait_terminal(150, t0_id)
    final1 = run.wait_terminal(150, t1_id)
    if final0 not in ("COMPLETE", "COMPLETED") or final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"dual death runs did not complete: slot0={final0} slot1={final1}")
    if not grant_held:
        run.wait_terminal(90, t2_id)
    r1 = run.test(t1_id)
    fo1 = _failovers(r1)
    run.notes["s03_slot1_run_continuity"] = r1.get("continuity")
    if r1.get("execution_slot") != 1 or not fo1 or int(fo1[-1].get("generation") or 0) <= slot1_gen_before:
        run.failures.append(f"slot 1's run was not adopted on slot 1 by the replacement's newer term: slot={r1.get('execution_slot')} "
                            f"continuity={r1.get('continuity')} (term before {slot1_gen_before})")
    _assert_combined_archives(run, [t0_id, t1_id] + ([] if grant_held else [t2_id]))


register(Scenario(
    "S03", "Primary and worker killed with 1 standby: slot 0 first, replacement recovers slot 1",
    s03_dual_death_slot0_priority, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 75, "fault_at": 12, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": True,
            "watched_slot": 0, "dual_loss": True},
))


# S04: Cut worker from PostgreSQL -> it steps down, its generators' epoch lapses, the successor adopts slot 1's run.
def s04_worker_pg_partition(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    run.script_id = run.seed_script()
    p1 = _create_slot_pool(run, "s04-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t1_id = _start_pinned_run(run, "s04-worker-pg-cut", 1, p1, duration=70, set_watched=True)
    run.t0 = time.time()
    run.at(12)
    worker = holders[1]
    gen_before = _slot_generation(1)
    run.mark("leader_loss", controller=worker, slot=1, link=f"{worker}:pg")
    cut_at = time.time()
    cut(f"{worker}:pg")
    # Watch the cut worker's own answer for slot 1 and the lease row together: it must stop
    # answering as slot 1's leader no later than a successor holds the slot.
    # Only an actual non-ready answer counts; a readiness poll that times out (status 0) says nothing.
    step_down_at, step_down_status, readiness_timeouts = None, None, 0
    new_worker, takeover_at, new_row = None, None, {}
    deadline = time.time() + 90
    while time.time() < deadline and not new_worker:
        if step_down_at is None:
            st, _ = _readiness(worker, 1)
            if st == 0:
                readiness_timeouts += 1
            elif st != 200:
                step_down_at, step_down_status = time.time(), st
        for row in lab.slot_leases():
            if (row["slot"] == 1 and row.get("expires_in", 0) > 0 and row.get("holder") and row["holder"] != worker
                    and int(row.get("generation") or 0) > gen_before):
                new_worker, takeover_at, new_row = row["holder"], time.time(), row
                run.mark("new_slot_holder", slot=1, holder=new_worker)
        time.sleep(0.5)
    run.notes["s04_step_down"] = {"cut_at": round(cut_at, 2), "step_down_after": round(step_down_at - cut_at, 2) if step_down_at else None,
                                  "takeover_after": round(takeover_at - cut_at, 2) if takeover_at else None,
                                  "successor": new_worker, "generation": new_row.get("generation"),
                                  "step_down_http": step_down_status, "readiness_timeouts": readiness_timeouts}
    if not new_worker:
        run.failures.append("standby did not adopt slot 1 after worker PG cut")
    if step_down_at is None or (takeover_at is not None and step_down_at > takeover_at):
        run.failures.append(f"cut worker {worker} still answered as slot 1's execution leader when the successor took slot 1: {run.notes['s04_step_down']}")
    stepped = _log_lines([worker], cut_at, "execution leadership")
    run.notes["s04_worker_leadership_log"] = stepped[:4]
    if not any("expired without a successful renewal" in line or "leadership lost" in line or "leadership ended" in line for line in stepped):
        run.failures.append(f"cut worker {worker} logged no step-down after losing PostgreSQL")
    # Each slot-1 generator's epoch lapses before the successor claims it.
    for gen in ("generator-3", "generator-4"):
        lapsed = _log_lines([gen], cut_at, "generator execution epoch expired")
        lapse_at = _log_time(lapsed[0]) if lapsed else None
        run.notes[f"s04_{gen}_epoch_lapse"] = lapsed[:1]
        if not lapsed:
            run.failures.append(f"{gen}'s execution epoch did not lapse after its slot-1 owner lost PostgreSQL")
        elif takeover_at is not None and lapse_at is not None and lapse_at > takeover_at + 1:
            run.failures.append(f"{gen}'s epoch lapsed only after the successor took slot 1 ({round(lapse_at - takeover_at, 1)} s later)")
    # The successor adopted: its term owns the slot-1 generators ...
    if new_row:
        epochs: dict = {}
        claim_deadline = time.time() + 30
        while time.time() < claim_deadline:
            epochs = {gen: _generator_epoch(gen) for gen in ("generator-3", "generator-4")}
            if all(e.get("owner") == new_row.get("owner") for e in epochs.values()):
                break
            time.sleep(1)
        run.notes["s04_slot1_generator_epochs"] = epochs
        for gen, epoch in epochs.items():
            if epoch.get("owner") != new_row.get("owner") or epoch.get("generation") != int(new_row["generation"]):
                run.failures.append(f"{gen} epoch {epoch} was not claimed by the successor's slot-1 term "
                                    f"{new_row.get('owner')} (generation {new_row.get('generation')})")
    final1 = run.wait_terminal(150, t1_id)
    if final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"slot 1 run ended {final1} after worker PG partition")
    else:
        _wait_archive_csv(run, t1_id, timeout=45.0)
    # ... and the run records the adoption at the successor's generation.
    if new_row:
        r1 = run.test(t1_id)
        fo1 = _failovers(r1)
        if r1.get("execution_slot") != 1 or not fo1 or int(fo1[-1].get("generation") or 0) != int(new_row["generation"]):
            run.failures.append(f"slot 1 run was not adopted by the successor's term {new_row.get('generation')}: "
                                f"slot={r1.get('execution_slot')} continuity={r1.get('continuity')}")


register(Scenario(
    "S04", "Cut worker from PostgreSQL: worker steps down, successor adopts slot 1 run",
    s04_worker_pg_partition, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 70, "fault_at": 12, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": True,
            "watched_slot": 1, "healthy_keeps_lease": True},
))


# S05: Cut peer link between primary and worker -> forwarded requests fail retryably; runs continue; placement avoids unreachable worker.
def s05_peer_link_partition(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    primary, worker = holders[0], holders[1]
    w_idx = halab.controller_index(worker)
    p_idx = halab.controller_index(primary)
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s05-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    p1 = _create_slot_pool(run, "s05-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t0_id = _start_pinned_run(run, "s05-slot0-run", 0, p0, duration=45)
    t1_id = _start_pinned_run(run, "s05-slot1-run", 1, p1, duration=45, set_watched=True)
    run.t0 = time.time()
    run.at(10)
    gens_before = {slot: _slot_generation(slot) for slot in (0, 1)}
    # Placement picks the lightest accepting slot (a worker on a tie). Four hosted sessions fill a slot,
    # so one session on slot 0 makes it clearly heavier than the worker; a later session that still
    # lands on slot 0 then shows the unreachable worker was left out, not outweighed.
    _update_settings(run, lambda s: s.setdefault("controller_scaling", {}).update({"max_hosted_sessions_per_slot": 4}))
    cut(f"{primary}:peer-{w_idx}")
    cut(f"{worker}:peer-{p_idx}")
    # Forwarded owner write to worker through primary must return retryable 503 promptly (< 10s thanks to ResponseHeaderTimeout).
    sent = time.time()
    st_fwd, fwd_headers, fwd_raw = halab.http("PATCH", halab.controller_url(primary) + f"/api/v1/tests/{t1_id}/vusers",
                                              {"group": "g1", "target_vusers": 5}, timeout=12)
    fwd_seconds = round(time.time() - sent, 2)
    try:
        b_fwd = json.loads(fwd_raw) if fwd_raw else None
    except ValueError:
        b_fwd = fwd_raw.decode("utf-8", "replace")
    retry_after = next((v for k, v in (fwd_headers or {}).items() if k.lower() == "retry-after"), "")
    fwd_code = b_fwd.get("code") if isinstance(b_fwd, dict) else ""
    run.notes["forwarded_during_peer_cut"] = {"http": st_fwd, "body": str(b_fwd)[:200], "retry_after": retry_after, "seconds": fwd_seconds}
    if st_fwd != 503:
        run.failures.append(f"forwarded write through {primary} while peer-{w_idx} cut returned HTTP {st_fwd}, want 503")
    elif not retry_after or fwd_code != "owner_controller_unavailable" or fwd_seconds >= 10:
        run.failures.append(f"forwarded write through {primary} while peer-{w_idx} cut was not a prompt retryable answer: "
                            f"code={fwd_code!r} Retry-After={retry_after!r} after {fwd_seconds} s")
    # Also place a new unbound interactive session via primary -> should avoid blackholed worker slot 1 and land on slot 0.
    draft_req = {
        "script": {"name": "s05-sess", "version": "1.0.0", "protocol": "http",
                   "config": {"base_url": "http://target:8090"},
                   "actions": [{"name": "ping", "type": "request", "method": "GET", "target": "/"}]},
        "start_paused": True,
    }
    def _create_session(label: str) -> tuple[int, str, str]:
        st_c, b_c = run.api("POST", "/api/v1/scripts/replay/sessions", draft_req, via=primary, timeout=12)
        sid = ((b_c.get("session") or {}).get("id")) if isinstance(b_c, dict) else ""
        slot_c = halab.psql(f"SELECT COALESCE(execution_slot, -1) FROM replay_session_leases WHERE session_id = '{sid}'") if sid else ""
        if st_c not in (200, 201) or not sid:
            run.failures.append(f"session {label} create via {primary} while peer-{w_idx} blackholed failed: HTTP {st_c} {str(b_c)[:200]}")
        elif slot_c != "0":
            run.failures.append(f"session {label} created via {primary} while worker {worker} was unreachable was placed on slot {slot_c!r}, want 0")
        return st_c, sid, slot_c

    st_sess, sess_id, sess_slot = _create_session("A")
    run.notes["session_during_peer_cut"] = {"http": st_sess, "session_id": sess_id, "execution_slot": sess_slot}
    # Wait for the heartbeat that shows session A on slot 0: slot 0 now heavier than the worker.
    loads_pinned: dict = {}
    pin_deadline = time.time() + 20
    while time.time() < pin_deadline:
        loads_pinned = _controller_loads()
        if (0 in loads_pinned and 1 in loads_pinned and loads_pinned[0]["load_milli"] >= 250
                and loads_pinned[1]["load_milli"] < loads_pinned[0]["load_milli"]):
            break
        time.sleep(0.5)
    # Renew the primary's unreachable mark for the worker (it lasts 15 s) with one more failed forward.
    st_fwd2, _, _ = halab.http("PATCH", halab.controller_url(primary) + f"/api/v1/tests/{t1_id}/vusers",
                               {"group": "g1", "target_vusers": 5}, timeout=12)
    loads_before_b = _controller_loads()
    st_b, sess_b, slot_b = _create_session("B")
    loads_after_b = _controller_loads()
    run.notes["session_placement_with_worker_lighter"] = {
        "loads_after_session_a": loads_pinned, "renew_forward_http": st_fwd2, "loads_before_b": loads_before_b,
        "loads_after_b": loads_after_b, "session_b": {"http": st_b, "session_id": sess_b, "execution_slot": slot_b}}
    lighter = all(0 in loads and 1 in loads and loads[1]["load_milli"] < loads[0]["load_milli"] and loads[0]["state"] == "accepting"
                  and loads[1]["state"] == "accepting" and loads[0]["load_milli"] < 750 for loads in (loads_before_b, loads_after_b))
    if not lighter:
        run.failures.append(f"could not show the avoidance: the worker was not the lighter accepting slot while session B was placed "
                            f"(before {loads_before_b}, after {loads_after_b})")
    for sid in (sess_id, sess_b):
        if sid:
            run.api("POST", f"/api/v1/replay/sessions/{sid}/stop", {}, via=primary, timeout=10)
    time.sleep(3)
    gens_during = {slot: _slot_generation(slot) for slot in (0, 1)}
    faults.heal(primary)
    faults.heal(worker)
    if run.wait_terminal(120, t0_id) not in ("COMPLETE", "COMPLETED") or run.wait_terminal(120, t1_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("runs did not complete cleanly after peer partition healed")
    # Runs continue: neither slot changed term and neither run failed over.
    run.notes["s05_slot_generations"] = {"before": gens_before, "during": gens_during}
    if gens_during != gens_before:
        run.failures.append(f"a slot changed term while only the peer link was cut: before={gens_before} during={gens_during}")
    for tid in (t0_id, t1_id):
        if _failovers(run.test(tid)):
            run.failures.append(f"run {tid[:8]} recorded a failover while only the peer link was cut: {run.test(tid).get('continuity')}")
    _assert_combined_archives(run, [t0_id, t1_id])


register(Scenario(
    "S05", "Cut peer link between primary and worker: forwarding returns 503, runs continue, placement avoids unreachable worker",
    s05_peer_link_partition, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 45, "fault_at": 10, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False,
            "leader_stable": True},
))


# S06: One generator bound to two slots + reverse gateway wrong slot rejection.
# The third APEXLOAD_GENERATORS entry expands to slot-1-b:19002 on slot 1, which reaches the same
# endpoint (this controller's toxiproxy, port 19002 = generator-2) as slot 0's slot-0-b:19002.
S06_GENS = SCALEOUT_DEFAULT_GENS + ",slot-{slot}-b:19002"


def s06_generator_exclusivity(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    primary, worker = holders[0], holders[1]
    # 0. One owner: slot 0 keeps generator-2; slot 1 refuses it and reports the configuration fault.
    fault_body: dict = {}
    fault_deadline = time.time() + 30
    while time.time() < fault_deadline:
        st_r, fault_body = _readiness(worker, 1)
        if st_r == 200 and any(int(fault_body.get(k) or 0) > 0 for k in
                               ("generator_target_conflicts", "generator_targets_withheld", "generator_ownership_faults")):
            break
        time.sleep(1)
    reported = {k: fault_body.get(k) for k in ("generator_target_conflicts", "generator_targets_withheld",
                                                 "generator_ownership_faults", "generator_target_bind_failing")}
    since = run.t0 or (time.time() - 600)
    worker_log = _log_lines([worker], time.time() - 600, "generator target is configured for")
    run.notes["dual_slot_generator"] = {"worker_slot1_readiness": reported, "worker_log": worker_log[:2]}
    if not any(int(reported.get(k) or 0) > 0 for k in ("generator_target_conflicts", "generator_targets_withheld", "generator_ownership_faults")):
        run.failures.append(f"worker {worker} (slot 1) did not report the generator configured for two slots: readiness {reported}")
    if not worker_log:
        run.failures.append(f"worker {worker} (slot 1) logged no generator configuration fault")
    slot0_owner = _slot_lease(0).get("owner")
    epoch2 = _generator_epoch("generator-2")
    run.notes["dual_slot_generator"].update({"generator_2_epoch": epoch2, "slot0_owner": slot0_owner, "since": since})
    if not slot0_owner or epoch2.get("owner") != slot0_owner:
        run.failures.append(f"generator-2 (configured for slots 0 and 1) is not owned by slot 0's term: epoch {epoch2}, slot 0 {slot0_owner}")
    # 1. Start a reverse execution target bound to slot 0 and verify slot-1 worker rejects wrong listener slot (503) and wrong target slot (409).
    rev_token = "r" * 32
    et_status, et_body = run.api("POST", "/api/v1/system/execution-targets", {
        "name": "s06-rev-target",
        "kind": "static",
        "connectivity_mode": "reverse",
        "standing_owner": "external",
        "burst_owner": "disabled",
        "archive_mode": "controller_pull",
        "execution_slot": 0,
        "status": "active",
        "enrollment_token": rev_token,
        "static": {"targets": ["rev-gen-0:19099"]},
    }, timeout=10)
    if et_status not in (200, 201) or not isinstance(et_body, dict) or not et_body.get("id"):
        raise LabError(f"create reverse execution target failed: HTTP {et_status} {str(et_body)[:200]}")
    worker = holders[1]
    gw_listener_status, _, _ = halab.http("GET", f"{halab.controller_url(worker)}/api/v1/generator-gateway/slots/0/connect", timeout=5)
    target_headers = {
        "Authorization": f"Bearer {rev_token}",
        "X-Apexload-Generator-ID": "gen-rev-s06",
        "X-Apexload-Execution-Target-ID": et_body["id"],
        "X-Apexload-Session-Nonce": "a" * 32,
        "X-Apexload-Session-Timestamp": str(int(time.time())),
    }
    gw_target_status, _, gw_target_raw = halab.http(
        "GET",
        f"{halab.controller_url(worker)}/api/v1/generator-gateway/slots/1/connect",
        timeout=5,
        headers=target_headers,
    )
    gw_edge_status, _, gw_edge_raw = halab.http(
        "GET",
        f"http://127.0.0.1:{halab.port('edge')}/api/v1/generator-gateway/slots/1/connect",
        timeout=5,
        headers={**target_headers, "X-Apexload-Session-Nonce": "b" * 32},
    )
    run.notes["reverse_gateway_wrong_slot_http"] = {
        "wrong_listener": gw_listener_status,
        "wrong_target": gw_target_status,
        "edge_slot1_wrong_target": gw_edge_status,
    }
    if (gw_listener_status != 503 or gw_target_status != 409 or b"wrong_execution_slot" not in gw_target_raw
            or gw_edge_status != 409 or b"wrong_execution_slot" not in gw_edge_raw):
        run.failures.append(
            f"reverse gateway slot checks failed: listener={gw_listener_status} (want 503), "
            f"worker={gw_target_status} edge={gw_edge_status} body={gw_edge_raw[:160]!r} (want 409 wrong_execution_slot)"
        )
    # 2. Fleet pool disjointness rejection when two pools try to share the same static generator target across slots.
    # generator-2 is configured for both slots, so slot 0's pool carries generator-1 only; a pool
    # naming generator-2 is itself a configuration fault and is refused.
    dual_status, dual_body = run.api("POST", "/api/v1/fleet/pools", {
        "name": "s06-p0-dual", "cloud_provider": "onprem", "execution_slot": 0,
        "members": [{"generator_id": "halab-generator-2", "target": "slot-0-b:19002", "status": "ready"}],
    }, timeout=10)
    run.notes["dual_slot_generator"]["slot0_pool_naming_it"] = {"http": dual_status, "body": str(dual_body)[:200]}
    if dual_status != 409:
        run.failures.append(f"a slot-0 pool naming the generator configured for two slots was not refused with 409: HTTP {dual_status} {str(dual_body)[:200]}")
    p0_status, p0_body = run.api("POST", "/api/v1/fleet/pools", {
        "name": "s06-p0", "cloud_provider": "onprem", "execution_slot": 0,
        "members": [
            {"generator_id": "halab-generator-1", "target": "slot-0-a:19001", "status": "ready"},
        ],
    }, timeout=10)
    p1_status, p1_body = run.api("POST", "/api/v1/fleet/pools", {
        "name": "s06-p1-dup", "cloud_provider": "onprem", "execution_slot": 1,
        "members": [{"generator_id": "halab-generator-dup", "target": "slot-0-a:19001", "status": "ready"}],
    }, timeout=10)
    run.notes["pool_overlap"] = {"p0": p0_status, "p1_dup": p1_status, "body": str(p1_body)[:200]}
    p0_id = p0_body.get("id") if isinstance(p0_body, dict) else ""
    if p0_status not in (200, 201) or not p0_id or p1_status != 409:
        run.failures.append(f"expected overlapping cross-slot pool target to return 409 Conflict, got p0={p0_status} p1={p1_status}")
    # 3. Run concurrent live load on both slot 0 and slot 1 -> per-slot generator lineage & archives hold cleanly.
    p1_id = _create_slot_pool(run, "s06-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    run.script_id = run.seed_script()
    t0_id = _start_pinned_run(run, "s06-slot0-run", 0, p0_id, duration=25, vusers=2, groups=2)
    t1_id = _start_pinned_run(run, "s06-slot1-run", 1, p1_id, duration=25, vusers=2, groups=2, set_watched=True)
    run.t0 = time.time()
    final0 = run.wait_terminal(90, t0_id)
    final1 = run.wait_terminal(90, t1_id)
    if final0 not in ("COMPLETE", "COMPLETED") or final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"s06 concurrent slot runs failed: slot0={final0} slot1={final1}")
    else:
        _assert_combined_archives(run, [t0_id, t1_id])
    # Still one owner after both slots ran.
    epoch2_end = _generator_epoch("generator-2")
    slot0_end = _slot_lease(0).get("owner")
    run.notes["dual_slot_generator"]["generator_2_epoch_end"] = epoch2_end
    if epoch2_end.get("owner") != slot0_end:
        run.failures.append(f"generator-2 left slot 0's term during the runs: epoch {epoch2_end}, slot 0 {slot0_end}")


register(Scenario(
    "S06", "Overlapping generator across slots & wrong reverse gateway slot: one owner, conflict refused",
    s06_generator_exclusivity, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3, generators=S06_GENS),
    load={"duration": 25, "fault_at": 10, "quiet": 5},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS, "leader_loss": False,
            "load": "continuous", "terminal": ["COMPLETE", "COMPLETED"], "watched_slot": 1},
))


# S07: Saturate slot 0 -> standby takes slot 1, waiting test starts there, new standby arrives.
def _s07_up(run) -> None:
    lab.up(["postgres", "redis", "target", "sinks", "edge",
            "generator-1", "generator-2", "generator-3", "generator-4",
            "toxiproxy-1", "toxiproxy-2", "controller-1", "controller-2"], wait=False)
    lab.wait_for_leader(90)


def s07_autoscaler_scale_out(run) -> None:
    # Wait until slot 0 + 1 standby exist cleanly (DesiredSlots=1 -> requiredReplicas=2).
    _wait_slot_holders(run, (0,))
    # Configure valid bounds so 1 running stream saturates slot 0 deterministically.
    _update_settings(run, lambda s: s.setdefault("controller_scaling", {}).update({
        "placement_threshold": 0.25, "scale_out_threshold": 0.30, "release_hysteresis": 0.05,
        "max_active_metric_streams_per_slot": 1, "scale_out_cooldown_seconds": 0, "scale_in_cooldown_seconds": 60,
    }))
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s07-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    t0_id = _start_pinned_run(run, "s07-slot0-saturate", 0, p0, duration=30, groups=2, vusers=4)
    # Wait for slot 0 heartbeat so metric_streams drives slot 0 load score to 1.0 before queued slot-1 wait.
    time.sleep(6)
    p1 = _create_slot_pool(run, "s07-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t1_id = run.create_test("s07-waiting-slot1", duration=25, vusers=4, groups=2, assignment={"mode": "pool", "pool_id": p1})
    _set_watched(run, t1_id)
    st1, _ = run.start_test(t1_id)
    run.t0 = time.time()
    # Start controller-3 (warm standby arrival) as DesiredSlots reaches 2.
    halab.compose("up", "-d", "--no-build", "toxiproxy-3", "controller-3", timeout=120)
    # Wait for slot 1 lease and waiting test to start and complete on slot 1.
    holder1 = run.slot_holder(1, timeout=90)
    if not holder1:
        run.failures.append("standby did not acquire slot 1 after slot 0 saturation")
    final1 = run.wait_terminal(120, t1_id)
    run.wait_terminal(120, t0_id)
    _assert_combined_archives(run, [t0_id, t1_id])
    r1 = run.test(t1_id)
    if st1 not in (200, 202) or final1 not in ("COMPLETE", "COMPLETED") or r1.get("execution_slot") != 1:
        run.failures.append(f"waiting test did not run/complete on slot 1: start={st1} status={final1} slot={r1.get('execution_slot')}")


register(Scenario(
    "S07", "Saturate slot 0: autoscaler opens slot 1, waiting run starts there, standby arrives",
    s07_autoscaler_scale_out, policies=("continue",), reps=1, needs_run=False, custom_up=_s07_up, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, autoscaling=True, standbys=1, controllers=3), skip_reason=KUBERNETES_ONLY,
    load={"duration": 30, "fault_at": 10, "quiet": 5},
    expect={"scaleout": True, "leader_loss": False, "load": "any", "watched_slot": 1, "docker_heavy": True,
            "terminal": ["COMPLETE", "COMPLETED"]},
))


# S08: Drain highest slot while busy; retired only after empty, no retake, retiring standby hits 503 readiness.
def s08_drain_and_q2_retiring(run) -> None:
    holders = _wait_slot_holders(run, (0,))
    primary = holders[0]
    _update_settings(run, lambda s: s.setdefault("controller_scaling", {}).update({
        "placement_threshold": 0.25, "scale_out_threshold": 0.30, "release_hysteresis": 0.05,
        "max_active_metric_streams_per_slot": 1, "scale_out_cooldown_seconds": 0, "scale_in_cooldown_seconds": 120,
    }))
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s08-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    p1 = _create_slot_pool(run, "s08-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    # Saturate slot 0 briefly so autoscaler opens DesiredSlots=2 and assigns slot 1.
    t0_id = _start_pinned_run(run, "s08-slot0-busy", 0, p0, duration=45, groups=1, vusers=2)
    _wait_slot_holders(run, (0, 1), timeout=60)
    t1_id = _start_pinned_run(run, "s08-drain-slot1-run", 1, p1, duration=25, set_watched=True)
    run.t0 = time.time()
    # Manual drain slot 1 while test runs; verify slot 1 lease stays held while RUNNING!
    st_drain, b_drain = run.api("POST", "/api/v1/system/controllers/slots/1/drain", {}, timeout=10)
    run.notes["drain_http"] = st_drain
    if st_drain != 200:
        run.failures.append(f"drain slot 1 returned HTTP {st_drain}: {str(b_drain)[:200]}")
    time.sleep(3)
    if not run.slot_holder(1, timeout=5):
        run.failures.append("slot 1 lease was released while run was still RUNNING")
    # Wait for slot 1 run to finish -> slot 1 drains -> retires -> releases and picks retiring standby (readiness 503).
    final1 = run.wait_terminal(90, t1_id)
    if final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"slot 1 run did not complete: {final1}")
    _wait_archive_csv(run, t1_id, timeout=45.0)
    deadline = time.time() + 45
    retiring_id = ""
    released = False
    while time.time() < deadline:
        slot1_active = any(r["slot"] == 1 and r["expires_in"] > 0 for r in lab.slot_leases())
        st_ctrl, b_ctrl = run.api("GET", "/api/v1/system/controllers", timeout=5)
        if isinstance(b_ctrl, dict):
            scale_st = b_ctrl.get("scale_state") or {}
            retiring_id = str(scale_st.get("retiring_instance_id") or "")
        if not slot1_active and retiring_id:
            released = True
            break
        time.sleep(1)
    ret_svc = retiring_id.split("/", 1)[0] if retiring_id else ""
    run.notes["s08_released_and_retiring"] = {"released": released, "retiring_instance_id": retiring_id, "primary": primary}
    if not released or not retiring_id or ret_svc == primary:
        run.failures.append(f"slot 1 did not drain cleanly & set Q2 retiring standby: released={released} retiring={retiring_id} primary={primary}")
    else:
        # Probe retiring pod readiness -> must answer 503 with reason retiring!
        if ret_svc in halab.ALL_CONTROLLERS:
            r_code, r_body = halab.http_json("GET", halab.controller_url(ret_svc) + "/api/v1/system/readiness", timeout=5)
            run.notes["retiring_readiness"] = {"service": ret_svc, "http": r_code, "body": str(r_body)[:250]}
            if r_code != 503 or "retiring" not in str(r_body).lower():
                run.failures.append(f"retiring controller {ret_svc} readiness returned HTTP {r_code} {str(r_body)[:200]}, want 503 retiring")
            ret_slot = halab.psql(
                f"SELECT COALESCE(execution_slot::text, 'null') FROM controller_instances WHERE id = '{retiring_id.replace(chr(39), chr(39)*2)}' AND expires_at > clock_timestamp()"
            ).strip()
            run.notes["retiring_slot_in_db"] = ret_slot
            if ret_slot not in ("", "null"):
                run.failures.append(f"retiring controller {retiring_id} still has execution_slot={ret_slot!r} in controller_instances")
            faults.term(ret_svc, grace=5)
        # Hold briefly after terminating retiring standby and prove no standby re-acquires retired slot 1 and retiring controller never holds any slot lease.
        time.sleep(5)
        post_leases = [r for r in lab.slot_leases() if r.get("expires_in", 0) > 0]
        if any(r["slot"] == 1 for r in post_leases):
            run.failures.append(f"standby re-acquired drained/retired slot 1 while retiring: {post_leases}")
        if any(r.get("owner") == retiring_id or r.get("holder") == ret_svc for r in post_leases):
            run.failures.append(f"retiring controller {retiring_id} acquired/held slot lease: {post_leases}")
    if run.wait_terminal(90, t0_id) in ("COMPLETE", "COMPLETED"):
        _assert_combined_archives(run, [t0_id, t1_id])


register(Scenario(
    "S08", "Drain slot 1 while active: stays held until empty, releases, sets retiring 503",
    s08_drain_and_q2_retiring, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, autoscaling=True, standbys=1, controllers=3), skip_reason=KUBERNETES_ONLY,
    load={"duration": 25, "fault_at": 8, "quiet": 5},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False,
            "watched_slot": 1},
))


# S09: Rolling upgrade across three slots (0, 1, 2) with 4 controllers (3 active + 1 standby).
def s09_three_slot_rolling_upgrade(run) -> None:
    holders = _wait_slot_holders(run, (0, 1, 2), timeout=120)
    run.script_id = run.seed_script()
    pools = {}
    for s, gen_id, target in ((0, "halab-generator-1", "slot-0-only:19100"),
                              (1, "halab-generator-2", "slot-1-only:19101"),
                              (2, "halab-generator-3", "slot-2-only:19102")):
        pools[s] = _create_slot_pool(run, f"s09-slot{s}", s, [(gen_id, target)])
    t0_id = _start_pinned_run(run, "s09-slot0", 0, pools[0], duration=85, groups=1, vusers=4, set_watched=True)
    t1_id = _start_pinned_run(run, "s09-slot1", 1, pools[1], duration=85, groups=1, vusers=4)
    t2_id = _start_pinned_run(run, "s09-slot2", 2, pools[2], duration=85, groups=1, vusers=4)
    run.notes["s09_slot_tests"] = {"0": t0_id, "1": t1_id, "2": t2_id}
    run.t0 = time.time()
    for s in (2, 1, 0):
        cur_holders = _wait_slot_holders(run, (0, 1, 2), timeout=90)
        victim = cur_holders[s]
        if s == 0:
            run.mark("leader_loss", controller=victim, slot=0)
        faults.term(victim, grace=35)
        new_h = run.wait_new_slot_holder(s, victim, timeout=90)
        if not new_h:
            run.failures.append(f"slot {s} lost holder {victim} and got no successor during rolling upgrade")
        faults.start(victim)
        # Wait briefly for restarted replica to rejoin as standby before next rolling step.
        time.sleep(5)
    for tid in (t0_id, t1_id, t2_id):
        if run.wait_terminal(120, tid) not in ("COMPLETE", "COMPLETED"):
            run.failures.append(f"s09 run {tid[:8]} failed to complete after 3-slot rolling upgrade")
    _assert_combined_archives(run, [t0_id, t1_id, t2_id])


register(Scenario(
    "S09", "Rolling restart across 3 active slots + 1 standby with continue-policy runs",
    s09_three_slot_rolling_upgrade, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=3, standbys=1, controllers=4, generators=SCALEOUT_3SLOT_GENS),
    load={"duration": 85, "fault_at": 15, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_3SLOT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": True,
            "watched_slot": 0, "failover_slots": [0, 1, 2], "dual_loss": True},
))


# S10: Kill a worker hosting replay/debug sessions -> sessions end cleanly and leases are freed.
def s10_worker_session_loss(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    primary, worker = holders[0], holders[1]
    # Drive slot 0 load score to 1.0 via a brief pinned slot-0 run so pickSessionCreateTarget
    # deterministically places all interactive sessions onto worker slot 1.
    _update_settings(run, lambda s: s.setdefault("controller_scaling", {}).update({
        "placement_threshold": 0.25, "scale_out_threshold": 0.30, "release_hysteresis": 0.05,
        "max_active_metric_streams_per_slot": 1, "scale_out_cooldown_seconds": 0, "scale_in_cooldown_seconds": 60,
    }))
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s10-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    t0_id = _start_pinned_run(run, "s10-slot0-busy", 0, p0, duration=65, groups=1, vusers=2, set_watched=True)
    run.t0 = time.time()
    deadline_sat = time.time() + 15
    while time.time() < deadline_sat:
        slot0_score = halab.psql("SELECT COALESCE(max(load_score_milli),0) FROM controller_instances WHERE execution_slot = 0 AND expires_at > clock_timestamp()")
        if slot0_score.isdigit() and int(slot0_score) >= 250:
            break
        time.sleep(0.5)
    sess_ids = []
    debug_ids = []
    demo_script = {
        "name": "s10-sess", "version": "1.0.0", "protocol": "http",
        "config": {"base_url": "http://target:8090"},
        "actions": [
            {"name": "step1", "type": "request", "method": "GET", "target": "/"},
            {"name": "step2", "type": "request", "method": "GET", "target": "/"},
        ],
    }
    for i in range(2):
        st, body = run.api("POST", "/api/v1/scripts/replay/sessions", {
            "script": {**demo_script, "name": f"s10-replay-{i}"},
            "start_paused": True,
        }, via=primary, timeout=10)
        sid = ((body.get("session") or {}).get("id")) if isinstance(body, dict) else ""
        if st not in (200, 201) or not sid:
            raise LabError(f"start replay session {i} via {primary} failed: HTTP {st} {str(body)[:200]}")
        slot_row = halab.psql(f"SELECT execution_slot FROM replay_session_leases WHERE session_id = '{sid}'")
        sess_ids.append(("replay", sid, int(slot_row) if slot_row.isdigit() else None))
    for i in range(2):
        st, body = run.api("POST", "/api/v1/scripts/debug/sessions", {
            "script": {**demo_script, "name": f"s10-debug-{i}"},
            "start_paused": True,
        }, via=primary, timeout=10)
        sid = (body.get("debug_session_id") or "") if isinstance(body, dict) else ""
        if st not in (200, 201) or not sid:
            raise LabError(f"start script-debug session {i} via {primary} failed: HTTP {st} {str(body)[:200]}")
        slot_row = halab.psql(f"SELECT execution_slot FROM replay_session_leases WHERE session_id = '{sid}'")
        sess_ids.append(("debug", sid, int(slot_row) if slot_row.isdigit() else None))
        debug_ids.append(sid)
    run.notes["created_sessions"] = sess_ids
    on_slot1 = halab.psql("SELECT count(*) FROM replay_session_leases WHERE execution_slot = 1 AND state = 'active'")
    if on_slot1 != "4":
        run.failures.append(f"expected all 4 replay+debug sessions placed on slot 1 before faults, got {on_slot1}: {sess_ids}")
    # Fail over slot 0 primary while slot 1 worker stays alive: forwarded debug GET+step must keep working!
    faults.term(primary, grace=5)
    new_primary, _ = run.wait_new_leader(primary, timeout=90)
    if not new_primary:
        run.failures.append("slot 0 did not fail over to standby during S10")
    else:
        faults.start(primary)
        st_get, b_get = run.api("GET", f"/api/v1/script-debug/sessions/{debug_ids[0]}", via=new_primary, timeout=10)
        st_step, b_step = run.api("POST", f"/api/v1/script-debug/sessions/{debug_ids[0]}/step", {}, via=new_primary, timeout=10)
        run.notes["s10_debug_after_primary_failover"] = {"get": st_get, "step": st_step}
        if st_get != 200 or st_step != 200:
            run.failures.append(f"slot 1 script-debug session lost after primary failover: get={st_get}({str(b_get)[:120]}) step={st_step}({str(b_step)[:120]})")
    # Now kill worker holding slot 1 -> its sessions are swept (0 active rows) and the
    # controller answers 410 session_host_lost, or 404 once swept.
    gen1_before = _slot_generation(1)
    faults.kill(worker)
    deadline = time.time() + 45
    remaining = "-1"
    while time.time() < deadline:
        remaining = halab.psql("SELECT count(*) FROM replay_session_leases WHERE state = 'active'")
        if remaining == "0":
            break
        time.sleep(1)
    check_via = new_primary or halab.active_controllers()[0]
    st_gone, b_gone = run.api("GET", f"/api/v1/script-debug/sessions/{debug_ids[0]}", via=check_via, timeout=10)
    # Standby reserve (#536): slot 1 held only sessions, so the reserved standby must not
    # take it while the controller count is short. Wait for the dead worker's lease to
    # lapse, then watch slot 1 for 15 s, longer than one 10 s contention tick of the
    # standby, and fail if any controller takes it.
    lapse_deadline = time.time() + 45
    while time.time() < lapse_deadline and any(r["slot"] == 1 and r.get("expires_in", 0) > 0 for r in lab.slot_leases()):
        time.sleep(0.5)
    held1: list = []
    watch_until = time.time() + 15
    while time.time() < watch_until and not held1:
        held1 = [r for r in lab.slot_leases() if r["slot"] == 1 and r.get("expires_in", 0) > 0 and r.get("holder")]
        time.sleep(0.5)
    run.notes["s10_slot1_while_short"] = held1
    if held1:
        run.failures.append(f"reserved standby took empty worker slot 1 while a controller was missing: {held1}")
    # A Deployment restarts the killed pod; with the replica count back, slot 1 is held again.
    faults.start(worker)
    new_worker = _wait_new_slot_term(run, 1, gen1_before, timeout=90)
    if not new_worker:
        run.failures.append("slot 1 was not held again after the killed worker restarted")
    run.notes["replay_session_leases_after"] = remaining
    run.notes["s10_debug_after_worker_kill"] = {"http": st_gone, "body": str(b_gone)[:160]}
    if remaining != "0":
        run.failures.append(f"replay_session_leases still has {remaining} rows after worker crash + sweep")
    if st_gone != 410 and not (st_gone == 404 and remaining == "0"):
        run.failures.append(f"GET script-debug session after worker kill returned HTTP {st_gone} {str(b_gone)[:160]}, want 410 session_host_lost (or 404 post-sweep)")
    if run.wait_terminal(90, t0_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("s10 slot 0 helper run did not complete cleanly")
    else:
        _wait_archive_csv(run, t0_id, timeout=45.0)


register(Scenario(
    "S10", "Kill worker hosting replay/debug sessions: leases swept and freed cleanly; the reserved standby leaves the emptied slot",
    s10_worker_session_loss, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 65, "fault_at": 10, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "any", "leader_loss": False, "dual_loss": True},
))


# S11: Owner changes while a forwarded request is in flight -> one retryable answer, zero forwarding loops.
#
# The request has to reach the old owner after the owner changed. The worker is frozen (docker
# pause, a stalled pod) and the PATCH is sent through the primary while the worker still holds slot
# 1: the primary forwards it, and it waits in the frozen worker's socket while the worker's lease
# lapses and the standby takes slot 1. The peer header timeout is raised so the primary keeps
# waiting; when the old worker thaws it reads the request as a forwarded one (hop 1), finds that it
# no longer owns the test, and may not forward again.
S11_PEER_HEADER_TIMEOUT = "90s"


def s11_inflight_owner_change(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    primary, worker = holders[0], holders[1]
    run.script_id = run.seed_script()
    p1 = _create_slot_pool(run, "s11-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t1_id = _start_pinned_run(run, "s11-inflight", 1, p1, duration=80, set_watched=True)
    run.t0 = time.time()
    # Past the initial-ramp barrier, so the only reason for a refusal is the owner change.
    ready_deadline = time.time() + 25
    st_ready = 0
    while time.time() < ready_deadline:
        st_ready, _ = run.api("PATCH", f"/api/v1/tests/{t1_id}/vusers", {"group": "g1", "target_vusers": 4}, via=primary, timeout=10)
        if st_ready == 200:
            break
        time.sleep(0.4)
    if st_ready != 200:
        raise LabError(f"s11 run did not clear its load-ready barrier: last HTTP {st_ready}")
    gen_before = _slot_generation(1)
    import threading
    import uuid as _uuid
    request_id = "s11-inflight-" + _uuid.uuid4().hex[:12]
    resp: dict = {}

    def _patch() -> None:
        resp["sent"] = time.time()
        resp["out"] = halab.http("PATCH", halab.controller_url(primary) + f"/api/v1/tests/{t1_id}/vusers",
                                 {"group": "g1", "target_vusers": 5}, timeout=150, headers={"X-Request-ID": request_id})
        resp["answered"] = time.time()
    run.mark("leader_loss", controller=worker, slot=1, at="docker pause with a forwarded request in flight")
    paused_at = time.time()
    faults.pause(worker)
    th = threading.Thread(target=_patch)
    th.start()
    new_holder = _wait_new_slot_term(run, 1, gen_before, timeout=75)
    new_term_at = time.time()
    answered_before_change = "answered" in resp
    faults.unpause(worker)
    th.join(60)
    final1 = run.wait_terminal(120, t1_id)
    if final1 in ("COMPLETE", "COMPLETED"):
        _wait_archive_csv(run, t1_id, timeout=45.0)
    st_code, headers, raw = resp.get("out") or (0, {}, b"")
    try:
        body = json.loads(raw) if raw else None
    except ValueError:
        body = raw.decode("utf-8", "replace")
    code = body.get("code") if isinstance(body, dict) else ""
    retry_after = next((v for k, v in (headers or {}).items() if k.lower() == "retry-after"), "")
    # Every controller that handled the request logs it under its request ID: the primary once (hop
    # 0), the old owner at most once (hop 1), and the new owner only if the primary retried there
    # once after an owner-mismatch answer.
    handled = {c: _log_lines([c], paused_at - 2, '"msg":"http request"', request_id) for c in halab.active_controllers()}
    counts = {c: len(v) for c, v in handled.items()}
    run.notes["inflight_response_http"] = st_code
    run.notes["inflight_response"] = {
        "http": st_code, "code": code, "retry_after": retry_after, "body": str(body)[:200], "request_id": request_id,
        "new_slot1_holder": new_holder, "slot1_generation_before": gen_before,
        "owner_change_after_send_s": round(new_term_at - resp.get("sent", new_term_at), 2),
        "answered_before_owner_change": answered_before_change,
        "answer_after_owner_change_s": round(resp["answered"] - new_term_at, 2) if "answered" in resp else None,
        "handled_by": counts, "handled_lines": {c: [x[:260] for x in v[:2]] for c, v in handled.items() if v}}
    if not new_holder:
        run.failures.append(f"slot 1's owner did not change while the request was in flight (generation stayed {gen_before})")
    elif new_holder == worker:
        run.failures.append(f"slot 1 went back to the frozen worker {worker}, not to a new owner")
    if "out" not in resp:
        run.failures.append("the forwarded request got no answer within 150 s")
    elif answered_before_change:
        run.failures.append(f"the forwarded request was answered (HTTP {st_code} {code!r}) before the owner changed, "
                            "so it was not in flight across the change")
    # One answer, and a retryable one: 503 with Retry-After from the forwarding path (or the one-hop
    # limit), or 200 when the primary retried once at the new owner after the old owner's mismatch.
    if st_code == 503:
        if not retry_after or code not in ("owner_controller_unavailable", "primary_controller_unavailable", "controller_routing_loop"):
            run.failures.append(f"in-flight owner change: 503 without a retryable forwarding answer: code={code!r} Retry-After={retry_after!r}")
    elif st_code != 200:
        run.failures.append(f"in-flight owner change did not end in one retryable answer: HTTP {st_code} code={code!r} body={str(body)[:160]}")
    # No loop: the primary handled it once, nobody handled it twice, at most one other controller took
    # it as a forward, and the new owner only when the primary's answer came from its one retry.
    if counts.get(primary, 0) != 1:
        run.failures.append(f"the primary {primary} handled the request {counts.get(primary, 0)} times, want 1: {counts}")
    if any(n > 1 for n in counts.values()):
        run.failures.append(f"a controller handled the in-flight request more than once (forwarding loop): {counts}")
    others = [c for c, n in counts.items() if n and c != primary]
    if len(others) > (2 if st_code == 200 else 1) or (new_holder in others and st_code != 200):
        run.failures.append(f"the in-flight request was forwarded beyond one hop: handled by {counts}")


register(Scenario(
    "S11", "Owner changes while forwarded request is in flight: retryable status, no forwarding loop",
    s11_inflight_owner_change, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3, HALAB_PEER_HEADER_TIMEOUT=S11_PEER_HEADER_TIMEOUT),
    load={"duration": 80, "fault_at": 12, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": True, "watched_slot": 1},
))


# S12: Mixed-version rolling upgrade (legacy 68daa63d6 left running + upgraded controllers on 103..112).
def _s12_up(run) -> None:
    legacy_image = "apexload-halab-controller:68daa63d6"
    if not halab.run(["docker", "image", "inspect", legacy_image], check=False).stdout.strip():
        raise LabError(f"S12 requires local legacy image {legacy_image}")
    set_image_override(run, "HALAB_CONTROLLER_IMAGE_3", legacy_image)
    # Phase A: Boot postgres, redis, generators, target, sinks, edge + ONLY legacy controller-3 with scale_out=false.
    os.environ["HALAB_SCALE_OUT"] = "false"
    halab.compose("up", "-d", "--no-build", "--quiet-pull",
                  "postgres", "redis", "target", "sinks", "edge",
                  "generator-1", "generator-2", "generator-3", "generator-4",
                  "toxiproxy-3", "controller-3", timeout=300)
    # Wait for legacy controller-3 to acquire slot 0 on baseline schema 100.
    deadline = time.time() + 90
    while time.time() < deadline:
        st, _, _ = halab.http("GET", halab.controller_url("controller-3") + "/api/v1/system/execution-readiness", timeout=2)
        if st == 200:
            break
        time.sleep(1)
    # Keep HALAB_SCALE_OUT=true in process env so observer.py starts with scaleout_enabled=True.
    os.environ["HALAB_SCALE_OUT"] = "true"


def s12_mixed_version_trigger_guard(run) -> None:
    # Phase B: Partition controller-3 from PG so its slot 0 lease expires without stopping controller-3!
    cut("controller-3:pg")
    time.sleep(33)
    # Phase C: Start upgraded controller-1 and controller-2 with scale_out=true (applies migrations 103..112!).
    os.environ["HALAB_SCALE_OUT"] = "true"
    os.environ["HALAB_MAX_SLOTS"] = "2"
    os.environ["HALAB_GENERATORS"] = SCALEOUT_DEFAULT_GENS
    halab.compose("up", "-d", "--no-build", "--quiet-pull",
                  "toxiproxy-1", "toxiproxy-2", "controller-1", "controller-2", timeout=300)
    holders = _wait_slot_holders(run, (0, 1), timeout=90)
    if not run.wait_edge(30):
        raise LabError("edge did not become ready after Phase C controller-1/2 start")
    # Heal controller-3's PG link so the live old build starts trying to contend for slot 0 again!
    faults.heal("controller-3")
    # Phase D: Run a worker test on slot 1, then kill upgraded primary slot 0 holder -> slot 1 keeps running, old build controller-3 MUST be blocked from taking slot 0!
    run.script_id = run.seed_script()
    p1 = _create_slot_pool(run, "s12-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t1_id = _start_pinned_run(run, "s12-worker-under-mixed", 1, p1, duration=70, set_watched=True)
    run.t0 = time.time()
    # The legacy build tries to write a worker's test row: moving the running slot-1 test into a
    # folder is a follower write in 68daa63d6 (no leader check), one UPDATE of tests. The row guard
    # (apexload_guard_tests_slot) must refuse it, and the row must stay as it was.
    project_id = run.test(t1_id).get("project_id") or "default"
    st_f, b_f = run.api("POST", f"/api/v1/projects/{project_id}/folders", {"name": "s12-legacy-move", "category": "general"},
                        via=holders[0], timeout=10)
    folder_id = b_f.get("id") if isinstance(b_f, dict) else ""
    if st_f not in (200, 201) or not folder_id:
        raise LabError(f"S12 folder create failed: HTTP {st_f} {str(b_f)[:200]}")
    row_sql = (f"SELECT execution_slot, execution_generation, placement_state, COALESCE(folder_id, 'none') "
               f"FROM tests WHERE id = '{t1_id}'")
    row_before = halab.psql(row_sql)
    move_at = time.time()
    st_mv, b_mv = run.api("PATCH", f"/api/v1/tests/{t1_id}/move", {"folder_id": folder_id}, via="controller-3", timeout=15)
    time.sleep(1)
    row_after = halab.psql(row_sql)
    guard_refusal = [line for line in _log_lines(["postgres"], move_at - 1, "requires a slot-aware controller build") if t1_id in line]
    run.notes["legacy_worker_row_write"] = {"http": st_mv, "body": str(b_mv)[:240], "row_before": row_before,
                                            "row_after": row_after, "guard_refusal": guard_refusal[:2], "folder_id": folder_id}
    if 200 <= st_mv < 300:
        run.failures.append(f"legacy controller-3 moved worker-slot test {t1_id[:8]}: HTTP {st_mv} {str(b_mv)[:200]}")
    if not guard_refusal:
        run.failures.append(f"no tests-row guard refusal logged for legacy controller-3's write of worker-slot test {t1_id[:8]} "
                            f"(HTTP {st_mv} {str(b_mv)[:160]})")
    if not row_before or row_after != row_before or folder_id in row_after:
        run.failures.append(f"worker-slot test {t1_id[:8]}'s row changed under legacy controller-3's write: {row_before!r} -> {row_after!r}")
    dead_primary = holders[0]
    run.mark("leader_loss", controller=dead_primary, slot=0)
    killed_at = time.time()
    faults.kill(dead_primary)
    # Wait past full 30s LEASE_TTL until slot 0's DB lease actually expires while legacy controller-3 contends!
    deadline = time.time() + 45
    row0 = lab.lease_row()
    while time.time() < deadline:
        row0 = lab.lease_row()
        if not row0 or float(row0.get("expires_in", 1)) <= 0:
            break
        time.sleep(1)
    # Hold past expiry until the legacy controller has tried to take the expired slot-0 lease and the
    # database refused it (its followers try about every 10 s), for at most 30 s.
    refusal_needle = "non-slot-aware controller cannot acquire controller-execution-leader"
    refusals: list[str] = []
    refusal_deadline = time.time() + 30
    time.sleep(4)
    while time.time() < refusal_deadline:
        refusals = _log_lines(["postgres", "controller-3"], killed_at, refusal_needle)
        if refusals:
            break
        time.sleep(2)
    row0 = lab.lease_row()
    run.notes["slot0_lease_with_legacy_running"] = row0
    run.notes["legacy_slot0_refusal"] = refusals[:3]
    holder0 = (str(row0.get("owner") or "").split("/", 1)[0]) if isinstance(row0, dict) else ""
    if not row0 or float(row0.get("expires_in", 1)) > 0 or holder0 == "controller-3":
        run.failures.append(f"Invariant 10 violated or slot-0 lease did not expire with legacy controller-3 contending: {row0}")
    if not refusals:
        run.failures.append("legacy controller-3 made no refused attempt on the expired slot-0 lease within 30 s of its expiry")
    # The refused acquisition wrote nothing: the guard still records a slot-aware primary.
    guard = halab.psql("SELECT slot_aware FROM controller_slot_guard_state WHERE id = 1")
    run.notes["slot_guard_state_after_refusal"] = guard
    if guard != "t":
        run.failures.append(f"controller_slot_guard_state.slot_aware is {guard!r} after the legacy attempt, want t")
    # Restart upgraded primary controller so slot 0 recovers and run finishes cleanly!
    faults.start(dead_primary)
    lab.wait_for_leader(90)
    if run.wait_terminal(120, t1_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("s12 worker run did not complete under mixed-version guard")
    else:
        _wait_archive_csv(run, t1_id, timeout=45.0)
    # No generator carries a claim from it. (68daa63d6 cannot resolve the templated HALAB_GENERATORS
    # entries, so it never dials a generator; this and the checker's S10 rule are the generator half.)
    for gen in ("generator-1", "generator-2", "generator-3", "generator-4"):
        epoch = _generator_epoch(gen)
        if str(epoch.get("owner", "")).startswith("controller-3/"):
            run.failures.append(f"{gen} carries a claim from legacy controller-3: {epoch}")


register(Scenario(
    "S12", "Mixed-version upgrade (68daa63d6 left running + upgraded controllers): Invariant 10 DB guard blocks legacy slot-0 takeover",
    s12_mixed_version_trigger_guard, policies=("continue",), reps=1, needs_run=False, custom_up=_s12_up, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3, standbys=0),
    load={"duration": 70, "fault_at": 12, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS, "docker_heavy": True,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False,
            "watched_slot": 1, "forbidden_slot0_controller": "controller-3"},
))


# S13: Redis outage with multiple slots -> runs continue, forwarding unaffected.
def _ws_handshake_status(service: str, path: str = "/api/v1/ws", timeout: float = 5) -> int:
    """Status of a WebSocket opening handshake against one controller (101 when it upgrades); 0 when it gives no answer."""
    parsed = urllib.parse.urlsplit(halab.controller_url(service))
    key = base64.b64encode(os.urandom(16)).decode()
    request = (f"GET {path} HTTP/1.1\r\nHost: {parsed.netloc}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
               f"Sec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n")
    try:
        with socket.create_connection((parsed.hostname, parsed.port or 80), timeout=timeout) as sock:
            sock.sendall(request.encode())
            line = sock.makefile("rb").readline(256).decode("latin-1")
    except OSError:
        return 0
    parts = line.split()
    return int(parts[1]) if len(parts) >= 2 and parts[1].isdigit() else 0


def s13_multi_slot_redis_outage(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s13-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    p1 = _create_slot_pool(run, "s13-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t0_id = _start_pinned_run(run, "s13-slot0", 0, p0, duration=45)
    t1_id = _start_pinned_run(run, "s13-slot1", 1, p1, duration=45, set_watched=True)
    run.t0 = time.time()
    run.at(10)
    faults.redis_stop()
    # Owner-routed mutation from non-owner standby during Redis outage must still forward & succeed!
    standby = next(c for c in halab.active_controllers() if c not in holders.values())
    st_fwd, _ = run.api("PATCH", f"/api/v1/tests/{t1_id}/vusers", {"group": "g1", "target_vusers": 5}, via=standby, timeout=10)
    run.notes["forward_during_redis_outage"] = st_fwd
    if st_fwd != 200:
        run.failures.append(f"1-hop owner forward during Redis outage returned HTTP {st_fwd}, want 200")
    # SO-17: with scale-out the shared /api/v1/ws stays open on a non-owner during the
    # outage (it serves that controller's own events until fan-out resumes) instead of
    # refusing with 503. Per-test streams are forwarded to the owning controller.
    ws_statuses = []
    ws_deadline = time.time() + 8.0
    while time.time() < ws_deadline:
        ws_statuses.append(_ws_handshake_status(standby))
        time.sleep(1.0)
    run.notes["ws_during_redis_outage"] = {"handshake_statuses": ws_statuses}
    if not ws_statuses or any(code != 101 for code in ws_statuses):
        run.failures.append(f"non-owner /api/v1/ws did not upgrade during the Redis outage (statuses {ws_statuses}, want 101)")
    # Fan-out outage detection: a non-owner must not serve a per-test stream from the dead
    # fan-out. Eight seconds into the outage it has noticed, so owner routing forwards the
    # stream to the owning controller and frames keep arriving. A 503 here is a failed
    # forward ("slot peer unavailable"), not detection, so it fails like any other error.
    try:
        frame = _read_ws_test_frame(halab.controller_url(standby), t1_id, timeout=10.0)
        stream_result = {"bytes": len(frame)}
        if not frame:
            run.failures.append("non-owner per-test stream sent no frames during the Redis outage")
    except LabError as err:
        stream_result = {"error": str(err)[:200]}
        run.failures.append(f"non-owner per-test stream failed during the Redis outage: {err}")
    except OSError as err:
        stream_result = {"error": str(err)[:200]}
        run.failures.append(f"non-owner per-test stream gave no answer during the Redis outage: {err}")
    run.notes["stream_during_redis_outage"] = stream_result
    time.sleep(10)
    faults.redis_start()
    if run.wait_terminal(120, t0_id) not in ("COMPLETE", "COMPLETED") or run.wait_terminal(120, t1_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("runs did not complete cleanly across Redis outage")
    _assert_combined_archives(run, [t0_id, t1_id])


register(Scenario(
    "S13", "Redis outage across multiple slots: runs continue and 1-hop forwarding works",
    s13_multi_slot_redis_outage, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 45, "fault_at": 10, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False,
            "leader_stable": True, "ready_without_redis": True},
))


# S14: PostgreSQL outage spanning lease renewal across multiple slots -> behave as single leader does.
def s14_multi_slot_pg_outage(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s14-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    p1 = _create_slot_pool(run, "s14-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t0_id = _start_pinned_run(run, "s14-slot0", 0, p0, duration=85)
    t1_id = _start_pinned_run(run, "s14-slot1", 1, p1, duration=85, set_watched=True)
    run.t0 = time.time()
    run.at(12)
    run.mark("leader_loss", controller=holders[1], slot=1, at="pg_stop")
    run.mark("fault_begin", service="postgres")
    faults.pg_stop()
    time.sleep(36)
    faults.pg_start()
    _wait_slot_holders(run, (0, 1), timeout=90)
    if run.wait_terminal(120, t0_id) not in ("COMPLETE", "COMPLETED") or run.wait_terminal(120, t1_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("runs did not survive 36s PG outage across 2 slots")
    _assert_combined_archives(run, [t0_id, t1_id])


register(Scenario(
    "S14", "PostgreSQL 36s outage across 2 slots: slots step down and adopt cleanly",
    s14_multi_slot_pg_outage, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 85, "fault_at": 12, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": True,
            "watched_slot": 1, "dual_loss": True},
))


# S15: Disabling scale-out refused while worker slot is held; accepted once worker slot drained cleanly.
def _s15_disabled_startup(wait: float = 25) -> tuple[int | None, str]:
    """Start a one-shot controller with APEXLOAD_CONTROLLER_SCALE_OUT=false against the lab database.

    Returns (exit code, output). The exit code is None when the controller was accepted: it was still
    running after `wait` seconds. The container is always removed, so an accepted one never lingers."""
    import uuid as _uuid
    env = halab.load_env()
    name = f"{halab.PROJECT}-s15-disabled-{_uuid.uuid4().hex[:8]}"
    try:
        res = halab.run([
            "docker", "run", "--rm", "--name", name,
            "--network", halab.network("backend"),
            "-e", "APEXLOAD_ENV=development",
            "-e", "APEXLOAD_STORE=postgres",
            "-e", f"APEXLOAD_DATABASE_URL=postgres://apexload:{env['HALAB_POSTGRES_PASSWORD']}@postgres:5432/apexload?sslmode=disable",
            "-e", "APEXLOAD_CONTROLLER_HA=true",
            "-e", "APEXLOAD_CONTROLLER_SCALE_OUT=false",
            "-e", f"APEXLOAD_WRAPPING_MASTER_KEY={env['HALAB_WRAPPING_KEY']}",
            "--label", f"com.docker.compose.project={halab.PROJECT}",
            lab.image_setting("HALAB_CONTROLLER_IMAGE", env),
        ], check=False, timeout=wait)
        return res.returncode, (res.stdout + res.stderr).lower()
    except LabError as exc:
        if "timed out" not in str(exc):
            raise
        logs = halab.run(["docker", "logs", name], check=False, timeout=20)
        return None, ("still running after %ss (accepted)\n" % wait + logs.stdout + logs.stderr).lower()
    finally:
        halab.run(["docker", "rm", "-f", name], check=False, timeout=30)


def s15_disable_gate(run) -> None:
    _wait_slot_holders(run, (0, 1))
    # Phase A0: a worker runs a test -> disabling scale-out MUST be refused, naming that test as the blocker.
    run.script_id = run.seed_script()
    p1 = _create_slot_pool(run, "s15-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    w_id = _start_pinned_run(run, "s15-worker-run", 1, p1, duration=20, vusers=2)
    # Not compared with the target: the baseline run below is the one whose load and archive are checked.
    run.extra_tests.remove(w_id)
    rc_running, out_running = _s15_disabled_startup()
    run.notes["disable_while_worker_runs"] = {"rc": rc_running, "test_id": w_id, "status": _placement(w_id).get("status"),
                                              "out": out_running[-400:]}
    if rc_running is None:
        run.failures.append(f"a controller with scale-out disabled was accepted while a worker runs a test (still running after 25 s): "
                            f"{out_running[-300:]}")
    elif rc_running == 0 or "apexload_controller_scale_out" not in out_running or "active or bound worker-slot tests" not in out_running:
        run.failures.append(f"disabling scale-out while a worker runs a test was not refused for that test: rc={rc_running} out={out_running[-300:]}")
    w_final = run.wait_terminal(90, w_id)
    w_ended = time.time()
    if w_final not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"s15 worker run ended {w_final}")
    else:
        _wait_archive_csv(run, w_id, timeout=45.0)
    # A slot-1 pool is worker-owned state too: remove it so only the live worker slot blocks Phase A.
    st_del, b_del = run.api("DELETE", f"/api/v1/fleet/pools/{p1}", timeout=10)
    if st_del not in (200, 204):
        raise LabError(f"S15 delete slot-1 pool failed: HTTP {st_del} {str(b_del)[:200]}")
    # Phase A: Spawn a one-shot controller container with APEXLOAD_CONTROLLER_SCALE_OUT=false while slot 1 is held -> MUST exit non-zero with refusal!
    rc_held, combined_out = _s15_disabled_startup()
    run.notes["disable_while_active"] = {"rc": rc_held, "out": combined_out[-300:]}
    if rc_held is None:
        run.failures.append(f"a controller with scale-out disabled was accepted while slot 1 is held (still running after 25 s): "
                            f"{combined_out[-250:]}")
    elif rc_held == 0 or "apexload_controller_scale_out" not in combined_out:
        run.failures.append(f"disabling scale-out while slot 1 held should fail startup: rc={rc_held} out={combined_out[-250:]}")
    # Phase B: Lower max_slots=1 and cleanly drain slot 1 until manual/retired lists clear & desired_slots == 1,
    # then restart all 3 controllers with SCALE_OUT=false and run a baseline test cleanly!
    _update_settings(run, lambda s: s.setdefault("controller_scaling", {}).update({"max_slots": 1}))
    st_drain, b_drain = run.api("POST", "/api/v1/system/controllers/slots/1/drain", {}, timeout=10)
    if st_drain != 200:
        raise LabError(f"S15 drain slot 1 failed: HTTP {st_drain} {str(b_drain)[:200]}")
    deadline = time.time() + 45
    post_desired = 0
    while time.time() < deadline:
        slot1_active = any(r["slot"] == 1 and r.get("expires_in", 0) > 0 for r in lab.slot_leases())
        st_c, b_c = run.api("GET", "/api/v1/system/controllers", timeout=5)
        scale_st = (b_c.get("scale_state") or {}) if isinstance(b_c, dict) else {}
        ctrls = (b_c.get("controllers") or []) if isinstance(b_c, dict) else []
        worker_insts = [c for c in ctrls if isinstance(c, dict) and (c.get("execution_slot") or 0) >= 1]
        post_desired = int(scale_st.get("desired_slots") or 0)
        if (not slot1_active and post_desired == 1 and not worker_insts
                and not scale_st.get("draining_slots") and not scale_st.get("manual_drain_slots")
                and not scale_st.get("retired_slots")):
            break
        time.sleep(0.5)
    if post_desired != 1 or any(r["slot"] == 1 and r.get("expires_in", 0) > 0 for r in lab.slot_leases()):
        run.failures.append(f"slot 1 did not drain cleanly before scale-out disable: desired_slots={post_desired}")
    halab.compose("stop", "controller-1", "controller-2", "controller-3", timeout=60)
    os.environ["HALAB_SCALE_OUT"] = "false"
    os.environ["HALAB_MAX_SLOTS"] = "1"
    os.environ["HALAB_CONTROLLERS"] = "3"
    os.environ["HALAB_GENERATORS"] = "gen-1:9091,gen-2:9092,gen-3:9093,gen-4:9094"
    halab.compose("up", "-d", "--no-build", "--force-recreate",
                  "edge", "controller-1", "controller-2", "controller-3", timeout=120)
    lab.wait_for_leader(90)
    disabled_at = time.time()
    if not run.wait_edge(30):
        raise LabError("edge did not recover after restarting with APEXLOAD_CONTROLLER_SCALE_OUT=false")
    # The target's counts are read from 30 s before the baseline starts: keep the worker run's load out of them.
    time.sleep(max(0.0, 33 - (time.time() - w_ended)))
    run.script_id = run.seed_script()
    baseline_id = run.create_test("s15-disabled-baseline", duration=15, vusers=2, groups=2)
    _set_watched(run, baseline_id)
    st_b, b_b = run.start_test(baseline_id)
    run.t0 = time.time()
    final_b = run.wait_terminal(90, baseline_id) if st_b in (200, 202) else f"START_{st_b}"
    if final_b in ("COMPLETE", "COMPLETED"):
        _wait_archive_csv(run, baseline_id, timeout=45.0)
    else:
        run.failures.append(f"baseline test after clean scale-out disable failed: start={st_b}({str(b_b)[:120]}) final={final_b}")
    run.notes["s15_disable_cycle"] = {
        "refused_rc": rc_held,
        "refused_while_running_rc": rc_running if "active or bound worker-slot tests" in out_running else 0,
        "post_drain_desired_slots": post_desired,
        "baseline_final": final_b,
        "disabled_at": disabled_at,
    }


register(Scenario(
    "S15", "Scale-out disable refusal while worker slot active; accepted once drained",
    s15_disable_gate, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 15, "fault_at": 5, "quiet": 5},
    expect={"scaleout": True, "leader_loss": False, "load": "any", "terminal": ["COMPLETE", "COMPLETED"],
            "s9_baseline_verified": True, "docker_heavy": True, "allow_scaleout_disable": True},
))


# S16: Worker killed right around start grant -> never runs twice, returns cleanly / recovers on successor.
# The known cause of S16 phase 2's FAILED ending: pkg/api/persistence.go, an in-window run whose
# execution ownership was interrupted before dispatch.
S16_NOT_RESUMED_CAUSE = "this run could not be resumed"


def _s16_phase2_outcome(final_status: str, running_episodes: int, load: dict | None, error: str) -> tuple[str, str]:
    """Judge S16 phase 2's ending: (outcome, problem), where problem is "" for an allowed ending.

    Section 12 row 16 allows a test that starts once (from its slot, stamped, or from the queue,
    unstamped, after a retry). FAILED is none of these; today the product fails an in-window run
    interrupted between its first commit and dispatch ("could not be resumed"), and that ending is
    accepted only with that cause, without having run, and with no load measured at the target
    (pending a product decision). Every other ending is a problem."""
    if final_status in ("COMPLETE", "COMPLETED"):
        if running_episodes == 1:
            return "started_once", ""
        return "not_allowed", f"completed after {running_episodes} RUNNING episodes, want exactly 1"
    if final_status == "FAILED":
        if running_episodes:
            return "not_allowed", f"FAILED after {running_episodes} RUNNING episode(s)"
        if load is None:
            return "not_allowed", "FAILED without running, but the target load was not measured"
        if sum(load.values()):
            return "not_allowed", f"FAILED without running, yet the target received load: {load}"
        if S16_NOT_RESUMED_CAUSE not in (error or ""):
            return "not_allowed", f"FAILED for another cause than {S16_NOT_RESUMED_CAUSE!r}: {(error or '')[:200]!r}"
        return "failed_not_resumed (accepted pending a product decision)", ""
    return "not_allowed", (f"ended {final_status or 'without a terminal status'}; allowed: started once, "
                           f"or FAILED ({S16_NOT_RESUMED_CAUSE!r}) without running or load, pending a product decision")


def s16_kill_at_grant_boundary(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    primary, worker1 = holders[0], holders[1]
    w1_idx = halab.controller_index(worker1)
    run.script_id = run.seed_script()
    p1 = _create_slot_pool(run, "s16-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    import threading

    # Phase 1: Kill worker between Primary grant write ('granted') and worker's first DB commit.
    t1_id = run.create_test("s16-grant-before-commit", duration=30, vusers=4, groups=2, assignment={"mode": "pool", "pool_id": p1, "failover_policy": "continue"})
    _set_watched(run, t1_id)
    faults.latency(f"{primary}:peer-{w1_idx}", 1500, 0)
    res1: dict = {}
    th1 = threading.Thread(target=lambda: res1.update(start=run.start_test(t1_id)))
    gen1_before = _slot_generation(1)
    run.t0 = time.time()
    # Watched from before the start, so every episode of the test is seen.
    watch1 = _RunsOnceWatch(t1_id, "s16 phase 1")
    th1.start()
    seen1 = _wait_placement_in_db(t1_id, "granted", 10)
    kill1_state = f"{seen1['status']}:granted" if seen1 else ""
    run.mark("leader_loss", controller=worker1, slot=1, at=f"phase1_granted:{kill1_state or 'timeout'}")
    kill1_at = time.time()
    faults.kill(worker1)
    faults.heal(primary)
    # The requeue clears the grant, so slot 1 is empty and the reserved standby leaves
    # it until the replica count is back: restart the killed pod, as a Deployment would.
    faults.start(worker1)
    th1.join(25)
    if not kill1_state.endswith(":granted"):
        run.failures.append(f"s16 phase1 did not catch :granted state before kill: got {kill1_state!r}")
    worker2 = _wait_new_slot_term(run, 1, gen1_before, timeout=90)
    if not worker2:
        run.failures.append("no replacement worker took slot 1 after phase1 grant kill")
    # Before any retry: the grant comes back to the queue unstamped (no grant, no term, no
    # reservation), or the test was stamped to slot 1 under the killed term (to its slot).
    p1_row = _placement(t1_id)
    back_deadline = time.time() + 45
    while time.time() < back_deadline and not (_unstamped_in_queue(p1_row) or p1_row.get("execution_slot") == 1):
        time.sleep(0.5)
        p1_row = _placement(t1_id)
    run.notes["s16_phase1_after_new_term"] = p1_row
    run.notes["s16_phase1_grant_seen"] = seen1
    if not (_unstamped_in_queue(p1_row) or p1_row.get("execution_slot") == 1):
        run.failures.append(f"s16 phase1 grant neither returned to the queue unstamped nor stayed with slot 1 after the new term: {p1_row}")
    if run.test(t1_id).get("status") in ("QUEUED", "PENDING"):
        run.start_test(t1_id)
    final1 = watch1.finish(run, 120)
    if final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"s16 phase1 run did not complete cleanly: {final1} (res={res1})")
    else:
        _wait_archive_csv(run, t1_id, timeout=45.0)
        r1 = run.test(t1_id)
        fo1 = _failovers(r1)
        exec_gen1 = int(((r1.get("continuity") or {}).get("execution_generation")) or 0)
        run.notes["s16_phase1_continuity"] = r1.get("continuity")
        if _unstamped_in_queue(p1_row) and (fo1 or exec_gen1 <= gen1_before):
            run.failures.append(f"s16 phase1 test returned to the queue but did not start once under the new term "
                                f"(term before {gen1_before}): continuity={r1.get('continuity')}")
    # The generators saw one dispatch: none while the test was back in the queue (from the kill until
    # its first commit under the new term), and none after it ended.
    phase1_end = watch1.terminal_at
    load1: dict = {}
    # Control: the same reader sees phase 1's own load while it runs, so a zero below means no load.
    if watch1.running_at and phase1_end:
        load1["while_running"] = _target_load(watch1.running_at[0] + 1, phase1_end - 1)
        if not sum(load1["while_running"].values()):
            run.failures.append("s16: the target load reader saw no load while phase 1 ran, so its no-load checks prove nothing")
    if watch1.first_stamped_at and watch1.first_stamped_at > kill1_at + 3:
        load1["queued_window"] = [round(kill1_at + 1, 1), round(watch1.first_stamped_at - 1, 1)]
        load1["queued"] = _target_load(kill1_at + 1, watch1.first_stamped_at - 1)
        if sum(load1["queued"].values()):
            run.failures.append(f"s16 phase1: the target received load while the test was back in the queue "
                                f"(before its first commit under the new term): {load1['queued']}")
    run.notes["s16_phase1_load"] = load1

    # Phase 2: Wait for a warm standby (worker1 restarted) and accepting slot 1 worker, then kill worker2
    # between first 'in_window' commit (INITIALIZING:in_window) and generator dispatch completion (RUNNING).
    sb_deadline = time.time() + 45
    while time.time() < sb_deadline:
        st_c, body_c = run.api("GET", "/api/v1/system/controllers", timeout=5)
        ctrls = (body_c.get("controllers") or []) if st_c == 200 and isinstance(body_c, dict) else []
        has_standby = any(isinstance(c, dict) and c.get("execution_slot") is None and c.get("state") == "standby" for c in ctrls)
        has_accepting_worker = any(isinstance(c, dict) and c.get("execution_slot") == 1 and c.get("state") == "accepting" for c in ctrls)
        if has_standby and has_accepting_worker:
            break
        time.sleep(0.5)
    t2_id = run.create_test("s16-commit-before-dispatch", duration=25, vusers=4, groups=2, assignment={"mode": "pool", "pool_id": p1, "failover_policy": "continue"})
    if phase1_end:
        after1 = _target_load(phase1_end + 3, time.time())
        run.notes["s16_phase1_load"]["after_end"] = after1
        if sum(after1.values()):
            run.failures.append(f"s16 phase1: the target received load after the test ended (a second dispatch): {after1}")
    faults.latency(f"{worker2}:all-slot-gen", 450, 0)
    res2: dict = {}
    th2 = threading.Thread(target=lambda: res2.update(start=run.start_test(t2_id)))
    watch2 = _RunsOnceWatch(t2_id, "s16 phase 2")
    t2_start_at = time.time()
    th2.start()
    kill2_state = ""
    poll_deadline2 = time.time() + 20
    while time.time() < poll_deadline2:
        row_state = halab.psql(f"SELECT status || ':' || COALESCE(placement_state,'') FROM tests WHERE id = '{t2_id}'").strip()
        if row_state.endswith(":in_window") and not row_state.startswith("RUNNING:"):
            kill2_state = row_state
            break
        if row_state.startswith("RUNNING:"):
            kill2_state = row_state
            break
        time.sleep(0.01)
    run.mark("fault_begin", service=worker2, slot=1, at=f"phase2_in_window:{kill2_state or 'timeout'}")
    faults.kill(worker2)
    faults.heal(worker2)
    th2.join(25)
    if not (kill2_state.endswith(":in_window") and not kill2_state.startswith("RUNNING:")):
        run.failures.append(f"s16 phase2 did not catch pre-RUNNING :in_window state before kill: got {kill2_state!r}")
    worker3 = run.wait_new_slot_holder(1, worker2, timeout=90)
    faults.start(worker2)
    if not worker3:
        run.failures.append("no replacement worker took slot 1 after phase2 commit-to-dispatch kill")
    if run.test(t2_id).get("status") in ("QUEUED", "PENDING"):
        run.start_test(t2_id)
    final2 = watch2.finish(run, 120)
    load2: dict | None = None
    if final2 not in ("COMPLETE", "COMPLETED") and watch2.episodes == 0:
        # It never ran: no generator may have sent its load either.
        time.sleep(5)
        load2 = _target_load(t2_start_at, (watch2.terminal_at or time.time()) + 5)
        run.notes["s16_phase2_load"] = load2
        if sum(load2.values()):
            run.failures.append(f"s16 phase2 ended {final2} without running, yet the target received load: {load2}")
    error2 = halab.psql(f"SELECT COALESCE(error, '') FROM tests WHERE id = '{t2_id}'").strip()
    run.notes["s16_phase2_error"] = error2[:300]
    run.notes["s16_phase2_outcome_decision"] = "pending"
    phase2_outcome, phase2_problem = _s16_phase2_outcome(final2, watch2.episodes, load2, error2)
    run.notes["s16_phase2_outcome"] = phase2_outcome
    if phase2_problem:
        run.failures.append(f"s16 phase2: {phase2_problem} (statuses {watch2.seen})")
    if final2 in ("COMPLETE", "COMPLETED"):
        _wait_archive_csv(run, t2_id, timeout=45.0)
        run.extra_tests.append(t2_id)
    t2_row = run.test(t2_id)
    leaked_res = halab.psql("SELECT COUNT(*) FROM test_quota_reservations").strip()
    run.notes["s16_phase1_res"] = str(res1)[:200]
    run.notes["s16_kill1_state"] = kill1_state
    run.notes["s16_phase1_final"] = final1
    run.notes["s16_phase2_res"] = str(res2)[:200]
    run.notes["s16_kill2_state"] = kill2_state
    run.notes["s16_phase2_final"] = final2
    run.notes["s16_phase2_slot"] = t2_row.get("execution_slot")
    run.notes["s16_leaked_quota_reservations"] = leaked_res
    if t2_row.get("execution_slot") != 1:
        run.failures.append(f"s16 phase2 run lost slot stamp: slot={t2_row.get('execution_slot')}, want 1")
    if final2 not in ("FAILED", "COMPLETE", "COMPLETED"):
        run.failures.append(f"s16 phase2 run ended in unexpected status after commit-to-dispatch kill: {final2} (res={res2})")
    if leaked_res != "0":
        run.failures.append(f"s16 leaked test_quota_reservations: {leaked_res}")


register(Scenario(
    "S16", "Worker SIGKILL around start grant: single start execution, no duplicate run "
           "(phase 2: FAILED accepted, pending a product decision)",
    s16_kill_at_grant_boundary, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 45, "fault_at": 1, "quiet": 5},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"],
            "load": "any", "leader_loss": True, "watched_slot": 1},
))


# S17: Trusted-header sign-in forwarded via non-owner instance preserves identity; forged internal identity refused.
def s17_trusted_header_forwarding(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    primary, worker = holders[0], holders[1]
    standby = next(c for c in halab.active_controllers() if c not in holders.values())
    secret = os.environ.get("HALAB_PROXY_SECRET", "halab-s17-proxy-secret")
    run.script_id = run.seed_script()
    # 1. Onboard alice while still in dev auth mode, then switch auth.mode -> trusted_headers gated by HALAB_PROXY_SECRET.
    st_on, b_on = run.api("POST", "/api/v1/auth/users/onboard", {
        "subject": "alice@halab.local", "display_name": "Alice", "email": "alice@halab.local",
        "bindings": [{"scope_type": "global", "role": "system_admin"}],
    }, timeout=10)
    if st_on not in (200, 201):
        raise LabError(f"onboard alice failed: HTTP {st_on} {str(b_on)[:200]}")
    _update_settings(run, lambda s: s.setdefault("auth", {}).update({
        "mode": "trusted_headers",
        "trusted_proxy_secret_env_var": "HALAB_PROXY_SECRET",
        "trusted_proxy_cidrs": [],
        "user_header": "X-Auth-Request-User",
        "roles_header": "X-APEXLoad-Roles",
    }))
    time.sleep(2)
    proxy_headers = {"X-APEXLoad-Proxy-Secret": secret, "X-Auth-Request-User": "alice@halab.local"}
    # 2. Create and stop session via non-owner standby WITH valid trusted proxy secret -> forwards across peer HMAC envelope!
    st_ok, b_ok = run.api("POST", "/api/v1/scripts/replay/sessions", {
        "script": {"name": "s17-alice", "version": "1.0.0", "protocol": "http",
                   "config": {"base_url": "http://target:8090"},
                   "actions": [{"name": "a", "type": "request", "method": "GET", "target": "/"}]},
        "start_paused": True,
    }, via=standby, headers=proxy_headers, timeout=10)
    sid = ((b_ok.get("session") or {}).get("id")) if isinstance(b_ok, dict) else ""
    run.notes["trusted_forward_create"] = {"http": st_ok, "id": sid, "via": standby}
    if st_ok not in (200, 201) or not sid:
        run.failures.append(f"trusted-header forwarded session create failed: HTTP {st_ok} {str(b_ok)[:200]}")
    else:
        run.api("POST", f"/api/v1/replay/sessions/{sid}/stop", {}, via=standby, headers=proxy_headers, timeout=10)
    # 3. Direct request carrying forged X-Apexload-Authenticated-Principal / X-Auth-Request-User WITHOUT proxy secret or HMAC envelope -> MUST reject (401/403)!
    st_forged, _ = run.api("POST", "/api/v1/scripts/replay/sessions", {
        "script": {"name": "s17-forged", "version": "1.0.0", "protocol": "http",
                   "config": {"base_url": "http://target:8090"},
                   "actions": [{"name": "a", "type": "request", "method": "GET", "target": "/"}]},
        "start_paused": True,
    }, via=worker, headers={"X-Auth-Request-User": "alice@halab.local", "X-Apexload-Authenticated-Principal": "eyJzdWIiOiJhbGljZSJ9"}, timeout=10)
    run.notes["forged_direct_http"] = st_forged
    if st_forged not in (401, 403):
        run.failures.append(f"forged trusted/principal headers accepted on {worker}: HTTP {st_forged}")
    # 4. Identity is preserved across the hop: a test created through the standby (forwarded to the
    #    primary inside the peer envelope) records alice as its creator.
    st_t, b_t = run.api("POST", "/api/v1/tests", run.test_payload("s17-alice-test", duration=10, vusers=1, groups=1),
                        via=standby, headers=proxy_headers, timeout=15)
    t_id = b_t.get("id") if isinstance(b_t, dict) else ""
    st_r, rec = run.api("GET", f"/api/v1/tests/{t_id}", via=primary, headers=proxy_headers, timeout=10) if t_id else (0, None)
    creator = rec.get("created_by_subject") if isinstance(rec, dict) else None
    run.notes["trusted_forward_identity"] = {"create_http": st_t, "via": standby, "read_http": st_r, "created_by_subject": creator}
    if st_t not in (200, 201) or not t_id:
        run.failures.append(f"trusted-header test create through {standby} failed: HTTP {st_t} {str(b_t)[:200]}")
    elif creator != "alice@halab.local":
        run.failures.append(f"identity not preserved across the forward: test created through {standby} records creator {creator!r}")
    if t_id:
        run.api("DELETE", f"/api/v1/tests/{t_id}", via=primary, headers=proxy_headers, timeout=10)
    # 5. A pod inside the cluster sends identity headers straight to the worker: without the proxy
    #    secret, and again inside a forged peer envelope. Both are refused.
    body = json.dumps({"script": {"name": "s17-pod", "version": "1.0.0", "protocol": "http", "config": {"base_url": "http://target:8090"},
                                  "actions": [{"name": "a", "type": "request", "method": "GET", "target": "/"}]},
                       "start_paused": True})
    url = f"http://{worker}:8080/api/v1/scripts/replay/sessions"
    identity = ["-H", "Content-Type: application/json", "-H", "X-Auth-Request-User: alice@halab.local",
                "-H", "X-APEXLoad-Roles: system_admin", "-H", "X-Apexload-Authenticated-Principal: eyJzdWIiOiJhbGljZSJ9"]
    st_pod, body_pod = _probe_from_pod("front", "-X", "POST", *identity, "--data", body, url)
    envelope = ["-H", "X-APEXLoad-Peer-Hop: 1", "-H", f"X-APEXLoad-Peer-Timestamp: {int(time.time())}",
                "-H", "X-APEXLoad-Peer-Key-ID: active", "-H", f"X-APEXLoad-Peer-Source-Controller: {primary}/forged",
                "-H", f"X-APEXLoad-Peer-Target-Controller: {worker}/forged", "-H", "X-APEXLoad-Peer-Sender-Role: primary",
                "-H", "X-APEXLoad-Peer-Orig-Remote-Addr: 10.0.0.1:1234", "-H", "X-APEXLoad-Peer-Orig-Proto: http",
                "-H", f"X-APEXLoad-Peer-Nonce: {'n' * 32}", "-H", f"X-APEXLoad-Peer-Signature: {'0' * 64}"]
    st_env, body_env = _probe_from_pod("front", "-X", "POST", *identity, *envelope, "--data", body, url)
    run.notes["pod_identity_headers"] = {"no_envelope": st_pod, "no_envelope_body": body_pod[:160],
                                         "forged_envelope": st_env, "forged_envelope_body": body_env[:160]}
    if st_pod not in (401, 403):
        run.failures.append(f"identity headers from a pod without the proxy secret or an envelope were not refused by {worker}: HTTP {st_pod} {body_pod[:160]}")
    if st_env not in (401, 403):
        run.failures.append(f"identity headers from a pod inside a forged peer envelope were not refused by {worker}: HTTP {st_env} {body_env[:160]}")
    # Switch auth mode back to dev before observer/cleanup reads
    _update_settings(run, lambda s: s.setdefault("auth", {}).update({"mode": "dev"}), headers=proxy_headers)


register(Scenario(
    "S17", "Trusted-header identity forwarded across instances; unsigned principal header refused",
    s17_trusted_header_forwarding, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3, HALAB_PROXY_SECRET="halab-s17-proxy-secret"),
    expect={"scaleout": True, "leader_loss": False, "skip": ["I2"]},
))


# S18: Create with Idempotency-Key through non-owner + retry across another controller -> 1 test, 1 reservation.
def s18_non_owner_idempotent_create(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    worker = holders[1]
    standby = next(c for c in halab.active_controllers() if c not in holders.values())
    run.script_id = run.seed_script()
    key = f"s18-idemp-{run.seed}-{run.rep}"
    payload = run.test_payload("s18-keyed-run", duration=15, vusers=2, groups=1)
    st1, b1 = run.api("POST", "/api/v1/tests", payload, via=worker, headers={"Idempotency-Key": key}, timeout=10)
    st2, b2 = run.api("POST", "/api/v1/tests", payload, via=standby, headers={"Idempotency-Key": key}, timeout=10)
    id1 = b1.get("id") if isinstance(b1, dict) else ""
    id2 = b2.get("id") if isinstance(b2, dict) else ""
    rows = halab.psql("SELECT count(*) FROM tests WHERE name = 's18-keyed-run'")
    run.notes["s18_idempotency"] = {"st1": st1, "st2": st2, "id1": id1, "id2": id2, "db_rows": rows}
    if not id1 or id1 != id2 or rows != "1":
        run.failures.append(f"cross-controller Idempotency-Key failed: st1={st1} st2={st2} id1={id1} id2={id2} rows={rows}")
    if id1:
        _set_watched(run, id1)
        run.start_test(id1)
        run.t0 = time.time()
        if run.wait_terminal(60, id1) in ("COMPLETE", "COMPLETED"):
            _wait_archive_csv(run, id1, timeout=45.0)


register(Scenario(
    "S18", "Create request with Idempotency-Key via non-owner + retry: exactly one resource",
    s18_non_owner_idempotent_create, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 15, "fault_at": 5, "quiet": 5},
    expect={"scaleout": True, "leader_loss": False, "load": "any", "terminal": ["COMPLETE", "COMPLETED"], "skip": ["I2"]},
))


# S19: Kill a controller relaying live test streams -> stream reconnects via edge, worker load generator tunnel/run continues.
def s19_stream_relay_failover(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    standby = next(c for c in halab.active_controllers() if c not in holders.values())
    run.script_id = run.seed_script()
    p1 = _create_slot_pool(run, "s19-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t1_id = _start_pinned_run(run, "s19-stream-run", 1, p1, duration=40, set_watched=True)
    run.t0 = time.time()
    gens = ("generator-1", "generator-2", "generator-3", "generator-4")
    leases_before = {slot: (_slot_lease(slot).get("owner"), _slot_lease(slot).get("generation")) for slot in (0, 1)}
    epochs_before = {g: _generator_epoch(g) for g in gens}
    # Read WebSocket frame from standby relay first, then kill standby relay mid-stream.
    chunk1 = _read_ws_test_frame(halab.controller_url(standby), t1_id, timeout=10.0)
    run.notes["stream_before_relay_kill_bytes"] = len(chunk1)
    faults.kill(standby)
    # Reconnect stream via primary/edge immediately -> must succeed and stream while worker run finishes!
    chunk2 = _read_ws_test_frame(halab.controller_url(holders[0]), t1_id, timeout=10.0)
    run.notes["stream_after_relay_kill_bytes"] = len(chunk2)
    if len(chunk1) == 0 or len(chunk2) == 0:
        run.failures.append(f"live stream failed across relay kill: before={len(chunk1)} after={len(chunk2)}")
    # No generator lost its connection to its owner: every epoch and every slot term is unchanged.
    time.sleep(5)
    leases_after = {slot: (_slot_lease(slot).get("owner"), _slot_lease(slot).get("generation")) for slot in (0, 1)}
    epochs_after = {g: _generator_epoch(g) for g in gens}
    run.notes["s19_terms_and_epochs"] = {"leases_before": leases_before, "leases_after": leases_after,
                                         "epochs_before": epochs_before, "epochs_after": epochs_after}
    if leases_after != leases_before:
        run.failures.append(f"a slot changed term when the relaying instance died: before={leases_before} after={leases_after}")
    if epochs_after != epochs_before or not all(e.get("owner") for e in epochs_before.values()):
        run.failures.append(f"a generator's epoch changed or was unowned when the relaying instance died: before={epochs_before} after={epochs_after}")
    if run.wait_terminal(90, t1_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("worker run failed when stream relay controller died")
    else:
        _wait_archive_csv(run, t1_id, timeout=45.0)
    if _failovers(run.test(t1_id)):
        run.failures.append(f"worker run recorded a failover when only the relaying instance died: {run.test(t1_id).get('continuity')}")


register(Scenario(
    "S19", "Kill instance relaying live streams: stream reconnects and worker generator run completes",
    s19_stream_relay_failover, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 40, "fault_at": 10, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False, "watched_slot": 1},
))


# S20: Worker lease generation exceeds primary generation -> active Service stays slot 0, generators stay isolated.
def s20_worker_generation_ahead(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    # Rotate worker slot 1 several times until slot 1 generation exceeds slot 0 generation.
    cur_worker = holders[1]
    for _ in range(3):
        faults.term(cur_worker, grace=2)
        nxt = run.wait_new_slot_holder(1, cur_worker, timeout=60)
        if not nxt:
            raise LabError("failed rotating slot 1 holder during S20")
        faults.start(cur_worker)
        cur_worker = nxt
    rows = {r["slot"]: r for r in lab.slot_leases()}
    g0, g1 = rows[0]["generation"], rows[1]["generation"]
    run.notes["s20_generations"] = {"slot0": g0, "slot1": g1}
    if g1 <= g0:
        raise LabError(f"expected slot 1 generation > slot 0 generation in S20, got slot0={g0} slot1={g1}")
    # Only primary slot 0 holder must answer 200 on execution-readiness!
    admitted = lab.admitted_leaders()
    if admitted != [holders[0]]:
        run.failures.append(f"expected only {holders[0]} on execution-readiness with slot 1 gen ahead, got {admitted}")

    def _edge_served_by() -> list:
        served = []
        for _ in range(6):
            st_e, headers_e, _ = halab.http("GET", f"http://127.0.0.1:{halab.port('edge')}/api/v1/system/execution-readiness", timeout=3)
            served.append((st_e, next((v for k, v in (headers_e or {}).items() if k.lower() == "x-halab-served-by"), None)))
            time.sleep(0.2)
        return served

    def _slot0_generators(label: str) -> None:
        owner0 = _slot_lease(0).get("owner")
        epochs = {g: _generator_epoch(g) for g in ("generator-1", "generator-2")}
        run.notes.setdefault("s20_slot0_generator_epochs", {})[label] = {"slot0_owner": owner0, "slot0_generation": g0, "epochs": epochs}
        for g, e in epochs.items():
            if not owner0 or e.get("owner") != owner0 or e.get("generation") != g0:
                run.failures.append(f"{g} ({label}) does not carry slot 0's term (owner {owner0}, generation {g0}): {e}")

    # What each controller publishes for slot 0. On Kubernetes the slot-0 holder writes the
    # apexload-controller-active EndpointSlice; the Compose lab sets no APEXLOAD_ACTIVE_ENDPOINT_SLICE,
    # so no controller has a publisher (endpoint_routing_configured is false) and the slice itself
    # cannot be observed here. What can be: each controller's own record of slot 0 (its readiness
    # answer and its view of slot 0's lease, the term a publisher would write), which must name the
    # primary at slot 0's generation on every controller, the worker with the higher generation included.
    slot0_owner = _slot_lease(0)["owner"]
    primary_identity = slot0_owner.rsplit("/", 2)[0]
    published: dict = {}
    for ctrl in halab.active_controllers():
        # The last rotation restarted a controller: wait until it answers with a slot-0 lease state
        # (booting, it has none yet), then judge that first answer.
        answer_deadline = time.time() + 45
        st_r, body_r = _readiness(ctrl)
        while time.time() < answer_deadline and not (st_r and (body_r.get("execution_lease") or {}).get("state")):
            time.sleep(0.5)
            st_r, body_r = _readiness(ctrl)
        lease_v = body_r.get("execution_lease") or {}
        published[ctrl] = {"http": st_r, "execution_leader": body_r.get("execution_leader"),
                           "endpoint_routing_configured": body_r.get("endpoint_routing_configured"),
                           "endpoint_published": body_r.get("endpoint_published"),
                           "lease": {k: lease_v.get(k) for k in ("state", "holder", "holder_is_self", "generation")}}
        is_primary = ctrl == holders[0]
        if bool(body_r.get("execution_leader")) != is_primary or (body_r.get("endpoint_published") and not is_primary):
            run.failures.append(f"{ctrl} reports slot 0 leadership/publication it does not hold (primary {holders[0]}): {published[ctrl]}")
        if (lease_v.get("state") != "held" or lease_v.get("holder") != primary_identity
                or int(lease_v.get("generation") or 0) != g0 or bool(lease_v.get("holder_is_self")) != is_primary):
            run.failures.append(f"{ctrl}'s record of slot 0 does not name the primary {primary_identity} at generation {g0}: {lease_v}")
    run.notes["s20_slot0_published"] = published
    # The edge's active backend (HAProxy health-checks the same readiness) routes only to the primary.
    served = _edge_served_by()
    run.notes["s20_edge_served_by"] = served
    if any(st_e != 200 or by != holders[0] for st_e, by in served):
        run.failures.append(f"slot 0's Service did not route only to the primary {holders[0]} with slot 1's generation ahead: {served}")
    _slot0_generators("after slot 1 rotations")
    # Also run on slot 0 to verify slot 0's generators work and never accept claims from higher-gen slot 1.
    run.script_id = run.seed_script()
    p0 = _create_slot_pool(run, "s20-slot0", 0, [("halab-generator-1", "slot-0-a:19001"), ("halab-generator-2", "slot-0-b:19002")])
    t0_id = _start_pinned_run(run, "s20-primary-run", 0, p0, duration=30, set_watched=True)
    run.t0 = time.time()
    if run.wait_terminal(90, t0_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("slot 0 run failed while slot 1 held higher generation")
    else:
        _wait_archive_csv(run, t0_id, timeout=45.0)
    _slot0_generators("after the slot 0 run")


register(Scenario(
    "S20", "Worker lease generation exceeds primary: slot 0 record and generators remain the primary's "
           "(Compose: no EndpointSlice publisher; each controller's slot-0 record and the edge are checked)",
    s20_worker_generation_ahead, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3, standbys=0),
    load={"duration": 30, "fault_at": 10, "quiet": 5},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False, "watched_slot": 0},
))


# S21: Worker acquires slot 1 while primary runs -> primary test is never reconciled/adopted/fenced.
def s21_worker_joins_mid_primary_run(run) -> None:
    _wait_slot_holders(run, (0, 1))
    # Drain slot 1 first so only slot 0 holds a lease when the test starts.
    run.api("POST", "/api/v1/system/controllers/slots/1/drain", {}, timeout=10)
    deadline = time.time() + 30
    while time.time() < deadline:
        if not any(r["slot"] == 1 and r["expires_in"] > 0 for r in lab.slot_leases()):
            break
        time.sleep(0.5)
    run.script_id = run.seed_script()
    t0_id = _start_pinned_run(run, "s21-primary-run", 0, None, duration=40, set_watched=True)
    run.t0 = time.time()
    run.at(10)
    # Resume slot 1 mid-run -> standby acquires slot 1 while slot 0 runs.
    run.api("POST", "/api/v1/system/controllers/slots/1/resume", {}, timeout=10)
    new_w = run.slot_holder(1, timeout=45)
    if not new_w:
        run.failures.append("standby did not acquire slot 1 after resume")
    if run.wait_terminal(90, t0_id) not in ("COMPLETE", "COMPLETED"):
        run.failures.append("slot 0 run failed after slot 1 joined mid-run")
    else:
        _wait_archive_csv(run, t0_id, timeout=45.0)
    r0 = run.test(t0_id)
    if len(((r0.get("continuity") or {}).get("failovers")) or []) != 0:
        run.failures.append(f"slot 0 run saw spurious failover after worker joined: {r0.get('continuity')}")


register(Scenario(
    "S21", "Worker acquires slot 1 mid-primary run: primary run untouched",
    s21_worker_joins_mid_primary_run, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 40, "fault_at": 10, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False, "watched_slot": 0},
))


def _wait_grant_left(test_id: str, grant_generation: int, seconds: float) -> dict:
    """Block inside PostgreSQL until the test no longer holds a grant under `grant_generation`, and return
    the test row and slot 1's lease row as one snapshot saw them at that moment ({} if it never left)."""
    loops = max(1, int(seconds * 100))
    raw = halab.psql(
        "DO $$ DECLARE r text; BEGIN PERFORM set_config('halab.left', '', false); "
        f"FOR i IN 1..{loops} LOOP "
        "SELECT concat_ws(',', t.status, t.placement_state, t.grant_generation, COALESCE(t.execution_generation, 0), "
        "l.owner_id, l.generation, (l.expires_at > clock_timestamp())) INTO r "
        "FROM tests t, scheduler_leases l "
        f"WHERE t.id = '{test_id}' AND l.name = 'controller-execution-slot-1' "
        f"AND NOT (t.placement_state = 'granted' AND t.grant_generation = {int(grant_generation)}); "
        "IF r IS NOT NULL THEN PERFORM set_config('halab.left', r, false); RETURN; END IF; "
        "PERFORM pg_sleep(0.01); END LOOP; END $$; SELECT current_setting('halab.left', true)",
        timeout=seconds + 15)
    cols = raw.split(",")
    if len(cols) < 7:
        return {}
    return {"status": cols[0], "placement_state": cols[1], "grant_generation": int(cols[2] or 0),
            "execution_generation": int(cols[3] or 0), "lease_owner": cols[4], "lease_generation": int(cols[5] or 0),
            "lease_live": cols[6] == "t"}


# S22: A live worker changes its term while it holds a grant -> it refuses the grant, the test is
# granted again under the new term and starts once.
#
# The product changes a live worker's term in place only to recover a load generator whose epoch
# lapsed (rotateLapsedExecutionTermLocked, or an idle release and reacquire), and the worker refuses
# its outstanding grants inside that same transaction (refuseGrantedTestsForTermTx). So: cut one of
# the worker's generators until its epoch lapses (one lease TTL; the worker keeps its lease through
# its other generator), hold a grant at the worker by slowing the primary's peer link, then reconnect
# the generator so the worker's next keeper pass changes its term while the grant is outstanding.
def s22_grant_term_rotation(run) -> None:
    holders = _wait_slot_holders(run, (0, 1))
    worker = holders[1]
    w_idx = halab.controller_index(worker)
    primary = holders[0]
    run.script_id = run.seed_script()
    # The test runs on generator-4 only; generator-3 is the one whose epoch lapses.
    p1 = _create_slot_pool(run, "s22-slot1", 1, [("halab-generator-4", "slot-1-b:19012")])
    t1_id = run.create_test("s22-term-rotate", duration=30, vusers=4, groups=2, assignment={"mode": "pool", "pool_id": p1})
    _set_watched(run, t1_id)
    lease_before = _slot_lease(1)
    gen_before, owner_before = int(lease_before["generation"]), lease_before["owner"]
    # 1. Lapse generator-3's epoch: refuse the worker's link to it for longer than one lease TTL.
    lapse_from = time.time()
    run.mark("fault_begin", service=worker, slot=1, at="generator-3 link refused until its epoch lapses")
    faults.partition(f"{worker}:slot-1-a", mode="refuse")
    time.sleep(36)
    lease_cut = _slot_lease(1)
    if lease_cut["owner"] != owner_before or int(lease_cut["generation"]) != gen_before:
        raise LabError(f"S22: the worker's term changed while generator-3 was only cut: {lease_before} -> {lease_cut}")
    # 2. Hold a grant at the worker: the grant RPC crawls over the slowed peer link.
    faults.latency(f"{primary}:peer-{w_idx}", 3000, 0)
    import threading
    res: dict = {}
    th = threading.Thread(target=lambda: res.update(start=run.start_test(t1_id)))
    watch = _RunsOnceWatch(t1_id, "s22")
    run.t0 = time.time()
    th.start()
    grant_seen = _wait_placement_in_db(t1_id, "granted", 15)
    saw_granted = bool(grant_seen)
    # 3. Reconnect generator-3: the worker's keeper finds its epoch lapsed and changes the term.
    heal_at = time.time()
    faults.heal(worker)
    left = _wait_grant_left(t1_id, gen_before, 30) if saw_granted else {}
    th.join(40)
    faults.heal(primary)
    new_holder = _wait_new_slot_term(run, 1, gen_before, timeout=60)
    lease_after = _slot_lease(1)
    run.notes["s22_terms"] = {"before": {"owner": owner_before, "generation": gen_before},
                              "after": {"owner": lease_after.get("owner"), "generation": lease_after.get("generation")},
                              "new_holder": new_holder, "cut_for_s": round(heal_at - lapse_from, 1)}
    run.notes["s22_grant_seen"] = grant_seen
    run.notes["s22_grant_left"] = left
    if not saw_granted:
        run.failures.append("s22 did not observe durable 'granted' placement state before the term change")
    elif (grant_seen.get("grant_slot") != 1 or grant_seen.get("grant_generation") != gen_before
          or grant_seen.get("grant_owner_id") != owner_before or grant_seen.get("execution_generation")):
        run.failures.append(f"s22 grant was not an unstamped slot-1 grant under the worker's term {gen_before}: {grant_seen}")
    # The grant ended together with the old term, and nothing was committed under it.
    if saw_granted and not left:
        run.failures.append(f"s22: the grant under term {gen_before} did not end within 30 s of reconnecting generator-3")
    elif left:
        old_term_live = left["lease_owner"] == owner_before and left["lease_generation"] == gen_before and left["lease_live"]
        if old_term_live:
            run.failures.append(f"s22: the grant ended while the worker's term {gen_before} was still live, so it was not "
                                f"refused by a term change: {left}")
        if left["execution_generation"] == gen_before or left["placement_state"] in ("in_window", "bound_idle", "completed"):
            run.failures.append(f"s22: the test was committed under the old grant (term {gen_before}): {left}")
    # The live worker ended its own term (it logs the rotation, or the idle release whose term any
    # controller may then acquire; with the grant refused the worker's map may still call it idle).
    run.notes["s22_terms"]["same_process"] = (new_holder == worker and str(lease_after.get("owner", "")).rsplit("/", 1)[0]
                                              == owner_before.rsplit("/", 1)[0])
    if not new_holder:
        run.failures.append(f"s22: no new slot-1 term after the worker's term {gen_before} ended")
    change_log = [line for line in (_log_lines([worker], heal_at - 2, "execution generation rotated to rebind generators")
                                    + _log_lines([worker], heal_at - 2, "idle execution generation released to recover expired generators"))
                  if _log_field_is(line, "generation", gen_before) or _log_field_is(line, "previous_generation", gen_before)]
    run.notes["s22_term_change_log"] = [line[:300] for line in change_log[:2]]
    if not change_log:
        run.failures.append(f"worker {worker} logged no term change for its lapsed generator from generation {gen_before}")
    # The grant RPC, slowed on the peer link, reached the worker after its term had ended, and the
    # worker refused to execute under the old grant (execution_term_ended, which the primary reports
    # as a retryable start answer for this test).
    late_refusal = [line for line in _log_lines([primary], heal_at - 1, t1_id)
                    if "not the active execution leader" in line or "execution_term_ended" in line or "worker slot is stepping down" in line]
    run.notes["s22_worker_refused_old_grant"] = [line[:300] for line in late_refusal[:2]]
    if saw_granted and not late_refusal:
        run.failures.append(f"no sign that worker {worker} refused to execute test {t1_id[:8]} under the old grant (term {gen_before}) "
                            f"when the grant reached it; start answer {str(res)[:160]}")
    # The primary did not void it: the worker's own term change refused it.
    voids = [line for line in _log_lines(["controller-1", "controller-2", "controller-3"], run.t0 - 5, "voided stale worker start grant")
             if t1_id in line]
    run.notes["s22_primary_void_log"] = [line[:300] for line in voids[:2]]
    if voids:
        run.failures.append(f"the primary voided test {t1_id[:8]}'s grant instead of the worker refusing it: {voids[0][:200]}")
    if run.test(t1_id).get("status") in ("QUEUED", "PENDING"):
        run.start_test(t1_id)
    final1 = watch.finish(run, 90)
    rec1 = run.test(t1_id)
    exec_gen = int(((rec1.get("continuity") or {}).get("execution_generation")) or 0)
    leaked_res = halab.psql("SELECT COUNT(*) FROM test_quota_reservations").strip()
    run.notes["s22_continuity"] = rec1.get("continuity")
    run.notes["s22_start_res"] = str(res)[:200]
    run.notes["s22_leaked_quota_reservations"] = leaked_res
    if final1 not in ("COMPLETE", "COMPLETED"):
        run.failures.append(f"s22 run did not complete: {final1} (res={res})")
    else:
        _wait_archive_csv(run, t1_id, timeout=45.0)
        if _failovers(rec1) or exec_gen <= gen_before:
            run.failures.append(f"s22 test did not start once under the new term (old term {gen_before}): continuity={rec1.get('continuity')}")
    if leaked_res != "0":
        run.failures.append(f"s22 leaked test_quota_reservations: {leaked_res}")


register(Scenario(
    "S22", "Live worker's term changes in place (generator-epoch lapse, the product's only trigger) while it holds a grant: "
           "refused in the term change and by the worker, granted again, starts once "
           "(gap: timing picks a same-process rotation or an idle release and reacquire; neither is forced)",
    s22_grant_term_rotation, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    load={"duration": 30, "fault_at": 1, "quiet": 5},
    expect={"scaleout": True, "generator_slots": SCALEOUT_DEFAULT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "any", "leader_loss": False,
            "watched_slot": 1},
))


# S23: Two workers scale runs of one project up at the same moment while a third start is admitted -> project & pool limits hold strictly.
def s23_concurrent_quota_race(run) -> None:
    _wait_slot_holders(run, (0, 1, 2), timeout=120)
    p0 = _create_slot_pool(run, "s23-slot0", 0, [("halab-generator-1", "slot-0-only:19100")])
    p1 = _create_slot_pool(run, "s23-slot1", 1, [("halab-generator-2", "slot-1-only:19101")])
    p2 = _create_slot_pool(run, "s23-slot2", 2, [("halab-generator-3", "slot-2-only:19102")])
    # Set unassigned default project max_vusers = 30 and explicit pool_quotas caps.
    st_p, b_p = run.api("GET", "/api/v1/projects/unassigned", timeout=10)
    if st_p != 200 or not isinstance(b_p, dict):
        raise LabError(f"GET /api/v1/projects/unassigned failed: HTTP {st_p}")
    proj = dict(b_p)
    proj.setdefault("settings", {})["max_vusers"] = 30
    proj["settings"]["pool_quotas"] = {
        p0: {"max_concurrent_tests": 1, "max_vusers": 15},
        p1: {"max_concurrent_tests": 1, "max_vusers": 20},
        p2: {"max_concurrent_tests": 1, "max_vusers": 20},
    }
    st_put, _ = run.api("PUT", "/api/v1/projects/unassigned", proj, timeout=10)
    if st_put != 200:
        raise LabError(f"PUT /api/v1/projects/unassigned max_vusers=30/pool_quotas failed: HTTP {st_put}")
    run.script_id = run.seed_script()
    t1_id = _start_pinned_run(run, "s23-worker1", 1, p1, duration=45, groups=1, vusers=10, set_watched=True, ramp_up="0s")
    t2_id = _start_pinned_run(run, "s23-worker2", 2, p2, duration=45, groups=1, vusers=10, ramp_up="0s")
    # Wait past distributed StartedAt barrier (testLoadReadyLocked) on both worker runs before concurrent scaling.
    ready_deadline = time.time() + 25
    for tid in (t1_id, t2_id):
        ready = False
        st_r, b_r = 0, None
        while time.time() < ready_deadline:
            st_r, b_r = run.api("PATCH", f"/api/v1/tests/{tid}/vusers", {"group": "g1", "target_vusers": 10}, timeout=10)
            if st_r == 200:
                ready = True
                break
            time.sleep(0.4)
        if not ready:
            raise LabError(f"{tid} did not clear load-ready barrier within 25s (last HTTP {st_r} {str(b_r)[:200]})")
    t3_id = run.create_test("s23-start-race", duration=25, groups=1, vusers=10, ramp_up="0s", assignment={"mode": "pool", "pool_id": p0})
    run.extra_tests.append(t3_id)
    t4_id = run.create_test("s23-pool-cap", duration=20, groups=1, vusers=5, ramp_up="0s", assignment={"mode": "pool", "pool_id": p1})
    run.extra_tests.append(t4_id)
    run.t0 = time.time()
    import threading
    results: dict = {}
    threads = [
        threading.Thread(target=lambda: results.update(scale1=run.api("PATCH", f"/api/v1/tests/{t1_id}/vusers", {"group": "g1", "target_vusers": 20}, timeout=10))),
        threading.Thread(target=lambda: results.update(scale2=run.api("PATCH", f"/api/v1/tests/{t2_id}/vusers", {"group": "g1", "target_vusers": 20}, timeout=10))),
        threading.Thread(target=lambda: results.update(start3=run.start_test(t3_id))),
        threading.Thread(target=lambda: results.update(start4=run.start_test(t4_id))),
    ]
    for th in threads:
        th.start()
    for th in threads:
        th.join(15)
    # Count committed reserved VUsers against limit 30 and assert pool concurrency + pool max_vusers limits hold strictly.
    ok_20_count = sum(1 for k in ("scale1", "scale2") if results[k][0] == 200)
    ramp_409 = [k for k in ("scale1", "scale2") if results[k][0] == 409]
    def _is_admitted(resp: tuple) -> bool:
        code, body = resp
        stat = str((body.get("status") if isinstance(body, dict) else "") or "").lower()
        t_stat = str((((body.get("test") or {}).get("status")) if isinstance(body, dict) else "") or "").upper()
        return (code in (200, 202)) and (stat != "pending" and t_stat != "PENDING")
    start3_admitted = _is_admitted(results["start3"])
    start4_admitted = _is_admitted(results["start4"])
    committed = 20 + ok_20_count * 10 + (10 if start3_admitted else 0)
    st_over, b_over = run.api("PATCH", f"/api/v1/tests/{t1_id}/vusers", {"group": "g1", "target_vusers": 25}, timeout=10)
    run.notes["s23_quota_race"] = {
        "results": {k: v[0] for k, v in results.items()},
        "start3_admitted": start3_admitted,
        "start4_admitted": start4_admitted,
        "committed_vusers": committed,
        "pool_over_cap_status": st_over,
    }
    if ramp_409:
        run.failures.append(f"scale-up calls hit 409 unexpectedly: {ramp_409} ({results})")
    if committed != 30 or (ok_20_count + (1 if start3_admitted else 0)) != 1:
        run.failures.append(f"project max_vusers=30 race invariant failed: ok_20={ok_20_count} start3_admitted={start3_admitted} committed={committed} results={results}")
    if start4_admitted:
        run.failures.append(f"pool max_concurrent_tests=1 failed to hold for p1: start4={results['start4']}")
    if st_over != 400:
        run.failures.append(f"pool max_vusers=20 allowed or failed unexpectedly on target_vusers=25: HTTP {st_over} {str(b_over)[:200]}")
    if not start3_admitted:
        run.api("POST", f"/api/v1/tests/{t3_id}/stop", {}, timeout=10)
        run.api("DELETE", f"/api/v1/tests/{t3_id}", timeout=10)
        if t3_id in run.extra_tests:
            run.extra_tests.remove(t3_id)
    if not start4_admitted:
        run.api("POST", f"/api/v1/tests/{t4_id}/stop", {}, timeout=10)
        run.api("DELETE", f"/api/v1/tests/{t4_id}", timeout=10)
        if t4_id in run.extra_tests:
            run.extra_tests.remove(t4_id)
    run.wait_terminal(90, t1_id)
    run.wait_terminal(90, t2_id)
    if start3_admitted:
        run.wait_terminal(90, t3_id)
    if start4_admitted:
        run.wait_terminal(90, t4_id)
    _assert_combined_archives(run, [t1_id, t2_id] + ([t3_id] if start3_admitted else []))


register(Scenario(
    "S23", "Concurrent scale-ups across two slots + third start: project max_vusers holds strictly",
    s23_concurrent_quota_race, policies=("continue",), reps=1, needs_run=False,
    prepare=prepare_scaleout(max_slots=3, standbys=0, controllers=3, generators=SCALEOUT_3SLOT_GENS),
    load={"duration": 45, "fault_at": 8, "quiet": 8},
    expect={"scaleout": True, "generator_slots": SCALEOUT_3SLOT_GEN_SLOTS,
            "terminal": ["COMPLETE", "COMPLETED"], "load": "continuous", "leader_loss": False,
            "watched_slot": 1},
))


# S24: Delete, move/edit, and annotate a finished test whose slot has been retired.
def s24_retired_slot_post_mutations(run) -> None:
    _wait_slot_holders(run, (0, 1))
    run.script_id = run.seed_script()
    p1 = _create_slot_pool(run, "s24-slot1", 1, [("halab-generator-3", "slot-1-a:19011"), ("halab-generator-4", "slot-1-b:19012")])
    t1_id = _start_pinned_run(run, "s24-retire-target", 1, p1, duration=15, groups=1, vusers=2)
    run.t0 = time.time()
    if run.wait_terminal(60, t1_id) not in ("COMPLETE", "COMPLETED"):
        raise LabError("s24 worker test did not complete")
    run.api("POST", "/api/v1/system/controllers/slots/1/drain", {}, timeout=10)
    deadline = time.time() + 30
    while time.time() < deadline:
        if not any(r["slot"] == 1 and r["expires_in"] > 0 for r in lab.slot_leases()):
            break
        time.sleep(0.5)
    if any(r["slot"] == 1 and r["expires_in"] > 0 for r in lab.slot_leases()):
        raise LabError("slot 1 did not retire in S24")
    # Annotate, move, and delete the finished slot-1 run AFTER slot 1 is retired!
    st_note, b_note = run.api("POST", f"/api/v1/tests/{t1_id}/notes", {"body": "post-retirement note"}, timeout=10)
    st_folder, b_folder = run.api("POST", "/api/v1/projects/unassigned/folders", {"name": f"s24-folder-{run.seed}", "category": "results"}, timeout=10)
    folder_id = (b_folder.get("id") if isinstance(b_folder, dict) else "") or ""
    if st_folder not in (200, 201) or not folder_id:
        st_patch, b_patch = st_folder, b_folder
    else:
        st_patch, b_patch = run.api("PATCH", f"/api/v1/tests/{t1_id}/move", {"folder_id": folder_id}, timeout=10)
    st_del, b_del = run.api("DELETE", f"/api/v1/tests/{t1_id}", timeout=10)
    run.notes["s24_mutations"] = {"note": st_note, "move": st_patch, "delete": st_del}
    if st_note not in (200, 201) or st_patch != 200 or st_del not in (200, 204):
        run.failures.append(f"post-retirement mutations failed: note={st_note}({str(b_note)[:120]}) move={st_patch}({str(b_patch)[:120]}) del={st_del}({str(b_del)[:120]})")


register(Scenario(
    "S24", "Annotate, move, and delete a finished test whose worker slot has retired",
    s24_retired_slot_post_mutations, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=2, controllers=3),
    expect={"scaleout": True, "leader_loss": False, "skip": ["I2"]},
))
