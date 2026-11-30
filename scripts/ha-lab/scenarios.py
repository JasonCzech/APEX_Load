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
import os
import time
from dataclasses import dataclass, field
from typing import Callable

import faults
import halab
import lab
from halab import LabError

OVERRIDES = ("HALAB_WRAPPING_KEY_1", "HALAB_WRAPPING_KEY_2", "HALAB_WRAPPING_KEY_3", "HALAB_CONTROLLER_ID", "HALAB_GENERATOR_IMAGE_4")
SURVIVES = {"terminal": ["COMPLETE", "COMPLETED"], "load": "continuous"}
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
    settle: float = 5
    converge_bound: float = 90
    wait_archive: float = 75
    watch_quiet: bool = True
    extra_wait: float = 170
    headline: bool = False
    prepare: Callable | None = None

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
    for follower in run.followers():
        faults.restart(follower)
        time.sleep(15)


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
    counts as wrong on purpose: the start gate is meant to answer the no-usable-generator state
    with 503 before placement can report "0 available VUsers". Attempts the lab itself could not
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
            attempts.append(dict(state, seconds_after_links_restored=since, http=status, test_status_before=before, test_status_after=after,
                                 code=code, phase=phase, test_id=attempt_test, answer="" if status in (200, 202) else str(body)[:160]))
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
        # A refusal is acceptable only as a 503 that leaves the test untouched. A start request that got
        # no answer at all (HTTP 0 in the start phase: hung or reset) is a failure too; only attempts the
        # lab could not set up (HTTP 0 while creating the test) are left unjudged.
        # The pre-start status comes from a read, or else from the create answer. If neither is known,
        # the refused test must at least be unchanged between the answer and the end of the watch and
        # never have started.
        # A new test is QUEUED (or RESERVED/SCHEDULED for a reserved or scheduled one) until it starts;
        # DRAFT and PENDING are the other statuses a test has before it has ever run.
        not_started = {"QUEUED", "RESERVED", "SCHEDULED", "DRAFT", "PENDING"}

        def refused_wrongly(a: dict) -> bool:
            if a["http"] != 503:
                return True
            before, after, at_end = a.get("test_status_before"), a["test_status_after"], a.get("test_status_at_end")
            if not after and not at_end:
                # Neither read after the answer succeeded: nothing to judge the status by.
                return False
            if before:
                # A status that could not be read is judged by the other one alone.
                return any(seen not in ("", before) for seen in (after, at_end))
            return any(seen not in ("",) and seen not in not_started for seen in (after, at_end)) or \
                (after and at_end and after != at_end)

        wrong = [a for a in refused if not (a["http"] == 0 and a.get("phase") == "create") and refused_wrongly(a)]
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
                        "--tmpfs", "/tmp", env["HALAB_CONTROLLER_IMAGE"]], check=False, timeout=60)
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


def k3_mismatched(run) -> None:
    run.at(run.profile["fault_at"])
    leader = lose(run, faults.kill)
    run.wait_new_leader(leader, 240)


register(Scenario("K3", "Each controller has a different wrapping key", k3_mismatched, policies=("continue",),
                  prepare=keys("different"),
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
register(Scenario("J5c", "Run-completion webhook across a graceful leader stop", with_webhook(c1_sigterm),
                  expect=lambda p: graceful_loss(p, **ONE_EVENT)))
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
    os.environ["HALAB_GENERATOR_IMAGE_4"] = image
    run.notes["generator_4_image"] = {"tag": image, "id_and_created": described}


register(Scenario("H4", "Mixed fleet: generator-4 runs an older image, leader SIGKILL", b3_steady_kill, prepare=old_generator,
                  expect=lambda p: {"terminal": ["FAILED", "COMPLETE", "COMPLETED"], "load": "any", "leader_loss": True, "skip": ["I6", "I7"]}))

SOAK_FAULTS = ("kill_leader", "pause_leader_35", "pause_leader_10", "pg_down_15", "pg_down_40", "redis_down_30",
               "leader_pg_cut_40", "kill_follower", "term_leader", "leader_gen_latency")


def l2_soak(run) -> None:
    """Back-to-back continue-policy runs, one seeded random fault in each, for the profile's soak time."""
    run.script_id = run.seed_script()
    end = time.time() + run.profile.get("soak_seconds", 7200)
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
