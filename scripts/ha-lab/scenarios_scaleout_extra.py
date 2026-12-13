"""Scale-out qualification scenarios that run in fixed mode on the Compose lab.

S08F  Section 12 row 8, drain half. The highest worker slot is drained while it
      runs a long test and another busy instance is deliberately not ready. The
      slot must keep its lease until its run ends, be released only then, stay
      empty (no standby takes it) until it is resumed, and be taken again after
      the resume. Autoscaling is off, so there is no retiring standby and no pod
      removal: "the removed pod is the retiring one" needs Kubernetes and stays
      with S08, which the lab skips.
SL1   WP 5.2 soak. Back-to-back pinned runs, HALAB_SOAK_RUNS_PER_SLOT (default 3)
      on each of slots 0, 1 and 2 (fixed mode, four controllers, one standby
      reserved), for HALAB_SOAK_SECONDS (default 7200). Each round gets one seeded
      round type: kill or term a worker, kill the primary, cut a controller off
      PostgreSQL, stop Redis, or drain a busy worker slot and resume it (the
      scale-in/scale-out cycle fixed mode can do). Every run must complete on its
      pinned slot, on its own slot's generator (from its dispatch targets and its
      archive), with one failover if the round's fault hit its slot's holder and
      none otherwise. Slots must be held again within the bounds the lease timings
      give, nothing may be left open or reserved, no slot lease may belong to a
      dead process at the end, and no load generator may be claimed by the term
      of a slot it does not belong to (checked on the observer's once-a-second
      samples of every generator's epoch file and every slot lease). Autoscaled
      scale decisions and the D5 scale are out of reach of the Compose lab.

run_scenario.py imports this module after scenarios.py, which registers both.
"""
from __future__ import annotations

import csv
import io
import json
import os
import re
import threading
import time
from pathlib import Path
from typing import Iterable

import faults
import halab
import lab
from halab import LabError
from scenarios import (
    SCALEOUT_3SLOT_GEN_SLOTS,
    SCALEOUT_3SLOT_GENS,
    Scenario,
    _create_slot_pool,
    _start_pinned_run,
    _wait_archive_csv,
    _wait_new_slot_term,
    _wait_slot_holders,
    prepare_scaleout,
    register,
)

TERMINAL = frozenset({"COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED"})
COMPLETE = ("COMPLETE", "COMPLETED")
# One generator per slot (SCALEOUT_3SLOT_GENS): generator-N serves slot N-1 only.
SLOT_POOL_MEMBERS = {
    0: ("halab-generator-1", "slot-0-only:19100"),
    1: ("halab-generator-2", "slot-1-only:19101"),
    2: ("halab-generator-3", "slot-2-only:19102"),
}
_UUID = re.compile(r"^[0-9a-fA-F-]{8,64}$")


def lease_name(slot: int) -> str:
    return "controller-execution-leader" if slot == 0 else f"controller-execution-slot-{slot}"


def lease_holder_identity(token: str) -> str:
    """The controller ID inside a lease owner token `<controller ID>/<nonce>/<attempt>`.

    Mirrors executionLeaseHolderIdentity (pkg/api/execution_lease_observation.go):
    the controller ID may itself contain "/", so the last two parts are cut off.
    Returns "" for a token that does not have that shape.
    """
    rest, sep, attempt = (token or "").rpartition("/")
    if not sep or not attempt.isdigit():
        return ""
    controller, sep, nonce = rest.rpartition("/")
    if not sep or not controller or not nonce or nonce.strip("0123456789abcdeft"):
        return ""
    return controller


def parse_slot_list(raw: object) -> list[int]:
    if isinstance(raw, list):
        return [int(x) for x in raw if isinstance(x, int)]
    if isinstance(raw, str) and raw.strip():
        try:
            decoded = json.loads(raw)
        except ValueError:
            return []
        if isinstance(decoded, list):
            return [int(x) for x in decoded if isinstance(x, int)]
    return []


def _unique(items: Iterable[str], cap: int = 12) -> list[str]:
    out: list[str] = []
    for item in items:
        if item not in out:
            out.append(item)
    return out[:cap]


def _test_id(value: str) -> str:
    if not _UUID.match(value or ""):
        raise LabError(f"unexpected test id {value!r}")
    return value


def read_record(run, test_id: str, attempts: int = 5) -> dict:
    """The run's record from whichever controller answers, retried; {} when no controller can serve it."""
    for attempt in range(attempts):
        for via in ("edge", *halab.active_controllers()):
            record = run.test(test_id, via=via)
            if record.get("status"):
                return record
        if attempt + 1 < attempts:
            time.sleep(2)
    return {}


def record_continuity_problems(record: dict, *, label: str, want_slot: int, want_failovers: int | None) -> list[str]:
    """A finished continue-policy run's record must be readable, on the pinned slot, with its continuity
    block present (it always is for such runs, failovers or not) and `want_failovers` failovers."""
    if not record.get("status"):
        return [f"{label}: the run's record could not be read, so its slot and failovers cannot be judged"]
    problems: list[str] = []
    if record.get("execution_slot") != want_slot:
        problems.append(f"{label}: ran on execution_slot {record.get('execution_slot')!r}, pinned to slot {want_slot}")
    continuity = record.get("continuity")
    if not isinstance(continuity, dict) or continuity.get("policy") != "continue":
        problems.append(f"{label}: the record has no continue-policy continuity block ({continuity!r:.120}), "
                        "so its failovers cannot be judged")
    elif want_failovers is not None:
        failovers = continuity.get("failovers") or []
        if len(failovers) != want_failovers:
            problems.append(f"{label}: recorded {len(failovers)} failover(s), want {want_failovers}: {failovers[:2]}")
    return problems


def _readiness(service: str) -> tuple[int, list[str]]:
    status, body = halab.http_json("GET", halab.controller_url(service) + "/api/v1/system/readiness", timeout=3.2)
    checks = [c.get("name") for c in (body.get("checks") or []) if isinstance(c, dict) and c.get("status") == "not_ready"] \
        if isinstance(body, dict) else []
    return status, checks


# --- S08F: drain the highest slot in fixed mode ----------------------------------------------

DRAIN_SLOT = 2
BUSY_SLOT = 1
DRAINED_RUN_SECONDS = 100
BUSY_RUN_SECONDS = 220
DRAIN_AT = 20             # seconds after both runs started
RELEASE_BOUND = 150       # seconds from the drained run's end to the slot's release
RETAKE_WATCH = 30         # seconds watched after the release; standbys contend every few seconds
REGISTRY_GRACE = 12       # the released holder republishes its registry row within two 5 s heartbeats
NOT_READY_REFUSE_SECONDS = 12
NOT_READY_HEAL_SECONDS = 6
NOT_READY_MIN_FRACTION = 0.3


class NotReadyCycler:
    """Keeps one controller not ready while leaving it its slot and its run.

    With scale-out a readiness probe that is merely slow answers from its last
    completed result (plan section 4.7), so latency cannot make an instance not
    ready. A failure that completes does: the controller's PostgreSQL link is
    refused (its toxiproxy stops listening, so pooled connections reset and new
    ones are refused at once) and the metadata_store probe fails, which makes
    /api/v1/system/readiness answer 503. Each refusal lasts 12 s and is followed
    by 6 s with the link back, so lease renewals (every 10 s, retried every 2 s,
    30 s TTL) keep succeeding: the longest gap between two renewals is about
    20 s, under the 15 s outage plus a renewal interval that F1T shows is kept.
    """

    def __init__(self, controller: str, refuse_seconds: float = NOT_READY_REFUSE_SECONDS,
                 heal_seconds: float = NOT_READY_HEAL_SECONDS) -> None:
        self.controller = controller
        self.refuse_seconds = refuse_seconds
        self.heal_seconds = heal_seconds
        self.stop_event = threading.Event()
        self.windows: list[tuple[float, float]] = []
        self.errors: list[str] = []
        self.thread: threading.Thread | None = None

    def start(self) -> None:
        self.thread = threading.Thread(target=self._loop, name=f"not-ready-{self.controller}", daemon=True)
        self.thread.start()

    def _loop(self) -> None:
        link = f"{self.controller}:pg"
        while not self.stop_event.is_set():
            began = time.time()
            try:
                # No traffic probe here: starting a throwaway container can take longer than the
                # window. The proxy state is verified, and the readiness answers show the effect.
                if not faults.partition(link, "refuse").get("verified"):
                    self.errors.append(f"{link} was not refused (toxiproxy still lists it enabled)")
                self.stop_event.wait(max(0.0, self.refuse_seconds - (time.time() - began)))
            except Exception as err:  # recorded; the scenario judges the windows it got
                self.errors.append(f"{type(err).__name__}: {str(err)[:200]}")
            finally:
                try:
                    faults.heal(self.controller)
                except Exception as err:
                    self.errors.append(f"heal: {type(err).__name__}: {str(err)[:200]}")
                self.windows.append((round(began, 3), round(time.time(), 3)))
            if self.stop_event.wait(self.heal_seconds):
                break

    def stop(self) -> None:
        self.stop_event.set()
        if self.thread is not None:
            self.thread.join(timeout=self.refuse_seconds + 60)
        faults.heal(self.controller)


def _parse_lease_field(raw: str) -> dict | None:
    if not raw:
        return None
    owner, generation, live = raw.rsplit("|", 2)
    return {"owner": owner, "generation": int(generation), "live": live == "1"}


def drain_sample(drained_id: str, busy_id: str, drain_slot: int = DRAIN_SLOT, busy_slot: int = BUSY_SLOT) -> dict:
    """One consistent reading (one statement, one snapshot) of everything the drain is judged on."""
    lease = ("COALESCE((SELECT owner_id || '|' || generation || '|' || CASE WHEN expires_at > clock_timestamp() "
             "THEN 1 ELSE 0 END FROM scheduler_leases WHERE name = '{name}'), '')")
    sql = ("SELECT " + lease.format(name=lease_name(drain_slot)) + ", " + lease.format(name=lease_name(busy_slot))
           + f", COALESCE((SELECT status FROM tests WHERE id = '{_test_id(drained_id)}'), '')"
           + f", COALESCE((SELECT status FROM tests WHERE id = '{_test_id(busy_id)}'), '')"
           + ", COALESCE((SELECT manual_drain_slots_json::text FROM controller_scale_state WHERE id = 1), '')"
           + ", COALESCE((SELECT retired_slots_json::text FROM controller_scale_state WHERE id = 1), '')"
           + f", (SELECT count(*) FROM controller_instances WHERE execution_slot = {int(drain_slot)} AND expires_at > clock_timestamp())")
    now = time.time()
    fields = halab.psql(sql).split("\t")
    if len(fields) != 7:
        raise LabError(f"unexpected drain sample: {fields!r}")
    return {
        "t": round(now, 3), "utc": halab.utc_iso(now),
        "drained": _parse_lease_field(fields[0]), "busy": _parse_lease_field(fields[1]),
        "drained_status": fields[2], "busy_status": fields[3],
        "manual": parse_slot_list(fields[4]), "retired": parse_slot_list(fields[5]),
        "slot_instances": int(fields[6] or 0),
    }


def evaluate_drain(samples: list[dict], *, slot: int, owner: str, generation: int,
                   busy_owner: str | None = None, busy_generation: int | None = None, min_watch: float = RETAKE_WATCH,
                   registry_grace: float = REGISTRY_GRACE) -> dict:
    """Judge a fixed-mode drain from samples taken from the drain request until after the release.

    The drained slot must keep the same term (owner token and generation) while its
    run is not terminal, must not be retired before the run is terminal, must be
    released after that, and must then stay unheld for at least `min_watch` seconds,
    with no live instance registered on it once `registry_grace` seconds have passed
    (the released holder's row names the slot until its next heartbeat). The drain
    mark must stay set throughout.
    When `busy_owner` is given, the busy (not ready) instance must keep its own
    slot's term while its run lasts.
    """
    problems: list[str] = []
    terminal_at = retired_at = released_at = None
    final_status = ""
    last_t = None
    for s in samples:
        t, utc, status = s["t"], s.get("utc", ""), s.get("drained_status", "")
        last_t = t
        done = status in TERMINAL
        if done and terminal_at is None:
            terminal_at, final_status = t, status
        lease = s.get("drained")
        live = bool(lease and lease.get("live"))
        same_term = live and lease.get("owner") == owner and lease.get("generation") == generation
        if slot not in s.get("manual", []):
            problems.append(f"{utc}: slot {slot} lost its drain mark (manual_drain_slots={s.get('manual')})")
        if slot in s.get("retired", []) and retired_at is None:
            retired_at = t
            if not done:
                problems.append(f"{utc}: slot {slot} was retired while its run was {status or 'unknown'}")
        if released_at is None:
            if live and not same_term:
                problems.append(f"{utc}: slot {slot} changed term while drained (owner {lease.get('owner')} "
                                f"generation {lease.get('generation')}, was {owner} generation {generation})")
            elif not live:
                if not done:
                    problems.append(f"{utc}: slot {slot} lost its lease while its run was {status or 'unknown'}")
                else:
                    released_at = t
        else:
            if live:
                problems.append(f"{utc}: slot {slot} was taken again while drained (owner {lease.get('owner')})")
            if s.get("slot_instances", 0) and t - released_at > registry_grace:
                problems.append(f"{utc}: {s['slot_instances']} live instance(s) registered slot {slot} while it was drained")
        busy = s.get("busy")
        if busy_owner is not None and s.get("busy_status", "") not in TERMINAL:
            if not (busy and busy.get("live") and busy.get("owner") == busy_owner and busy.get("generation") == busy_generation):
                problems.append(f"{utc}: the busy instance lost its own slot's term while its run was "
                                f"{s.get('busy_status') or 'unknown'} ({busy})")
    if terminal_at is None:
        problems.append(f"the drained run never ended (last status {samples[-1].get('drained_status') if samples else 'unknown'})")
    elif released_at is None:
        problems.append(f"slot {slot} was never released after its run ended")
    if terminal_at is not None and final_status not in COMPLETE:
        problems.append(f"the drained run ended {final_status}, not COMPLETE")
    watched = round(last_t - released_at, 1) if released_at is not None and last_t is not None else 0.0
    if released_at is not None and watched < min_watch:
        problems.append(f"slot {slot} was watched for only {watched} s after its release (want {min_watch} s)")
    return {
        "problems": _unique(problems), "samples": len(samples), "final_status": final_status,
        "terminal_at": terminal_at, "retired_at": retired_at, "released_at": released_at,
        "retired_after_end_s": round(retired_at - terminal_at, 1) if retired_at and terminal_at else None,
        "released_after_end_s": round(released_at - terminal_at, 1) if released_at and terminal_at else None,
        "watched_after_release_s": watched,
    }


def s08f_drain_fixed_mode(run) -> None:
    try:
        _s08f_body(run)
    except BaseException:
        # Never leave slot 2 drained behind a scenario that broke (it would stay empty under
        # --keep-stack). Resuming a slot that is not drained changes nothing.
        try:
            run.api("POST", f"/api/v1/system/controllers/slots/{DRAIN_SLOT}/resume", {}, timeout=10)
        except Exception:
            pass  # the original error is the one to report
        raise


def _s08f_body(run) -> None:
    holders = _wait_slot_holders(run, (0, 1, 2), timeout=120)
    busy, drained_holder = holders[BUSY_SLOT], holders[DRAIN_SLOT]
    run.script_id = run.seed_script()
    pool_busy = _create_slot_pool(run, "s08f-slot1", BUSY_SLOT, [SLOT_POOL_MEMBERS[BUSY_SLOT]])
    pool_drained = _create_slot_pool(run, "s08f-slot2", DRAIN_SLOT, [SLOT_POOL_MEMBERS[DRAIN_SLOT]])
    busy_id = _start_pinned_run(run, "s08f-busy-slot1", BUSY_SLOT, pool_busy, duration=BUSY_RUN_SECONDS, vusers=3)
    drained_id = _start_pinned_run(run, "s08f-drained-slot2", DRAIN_SLOT, pool_drained, duration=DRAINED_RUN_SECONDS,
                                   vusers=3, set_watched=True)
    run.t0 = time.time()
    run.mark("run_started", drained=drained_id, busy=busy_id, holders=holders)
    leases = {r["slot"]: r for r in lab.slot_leases()}
    term = leases[DRAIN_SLOT]
    busy_term = leases[BUSY_SLOT]
    if term["holder"] != drained_holder or busy_term["holder"] != busy:
        raise LabError(f"slot holders moved before the drain: {holders} -> {{1: {busy_term['holder']}, 2: {term['holder']}}}")
    run.notes["s08f_terms"] = {"drained": {"holder": drained_holder, "owner": term["owner"], "generation": term["generation"]},
                               "busy": {"holder": busy, "owner": busy_term["owner"], "generation": busy_term["generation"]},
                               "primary": holders[0]}

    # The busy slot-1 instance is made not ready before the drain and kept so until the
    # drained slot has been released and watched.
    run.mark("fault_begin", controller=busy, how="PostgreSQL link refused 12 s of every 18 s: metadata_store not ready")
    cycler = NotReadyCycler(busy)
    cycler.start()
    readiness: list[tuple[float, int, list[str]]] = []
    samples: list[dict] = []
    drain_at = None
    try:
        while run.elapsed() < DRAIN_AT - 1:
            status, checks = _readiness(busy)
            readiness.append((time.time(), status, checks))
            if status == 503:
                break
            time.sleep(0.5)
        run.at(DRAIN_AT)
        st_drain, b_drain = run.api("POST", f"/api/v1/system/controllers/slots/{DRAIN_SLOT}/drain", {}, timeout=10)
        drain_at = time.time()
        run.mark("drain_requested", slot=DRAIN_SLOT, http=st_drain)
        run.notes["s08f_drain_response"] = {"http": st_drain, "manual_drain_slots": (b_drain or {}).get("manual_drain_slots")
                                            if isinstance(b_drain, dict) else str(b_drain)[:200]}
        if st_drain != 200 or not isinstance(b_drain, dict) or DRAIN_SLOT not in (b_drain.get("manual_drain_slots") or []):
            run.failures.append(f"drain slot {DRAIN_SLOT} answered HTTP {st_drain}: {str(b_drain)[:200]}")
        end_by = run.t0 + DRAINED_RUN_SECONDS + 120  # the drained run must have ended by then
        terminal_at = released_at = None
        while True:
            sample = drain_sample(drained_id, busy_id)
            status, checks = _readiness(busy)
            sample["busy_ready"], sample["busy_not_ready_checks"] = status, checks
            readiness.append((sample["t"], status, checks))
            samples.append(sample)
            now = sample["t"]
            lease = sample["drained"]
            if terminal_at is None and sample["drained_status"] in TERMINAL:
                terminal_at = now
                run.mark("terminal", status=sample["drained_status"], test_id=drained_id)
            if released_at is None and terminal_at is not None and not (lease and lease["live"]):
                released_at = now
                run.mark("slot_released", slot=DRAIN_SLOT, seconds_after_end=round(now - terminal_at, 1))
            if released_at is not None and now - released_at >= RETAKE_WATCH + 2:
                break
            if terminal_at is None and now > end_by:
                break
            if terminal_at is not None and released_at is None and now - terminal_at > RELEASE_BOUND:
                break
            time.sleep(max(0.0, 1.0 - (time.time() - now)))
    finally:
        cycler.stop()
    run.mark("fault_end", controller=busy)
    verdict = evaluate_drain(samples, slot=DRAIN_SLOT, owner=term["owner"], generation=term["generation"],
                             busy_owner=busy_term["owner"], busy_generation=busy_term["generation"])
    run.notes["s08f_drain"] = verdict
    run.failures.extend(verdict["problems"])

    # Evidence that the busy instance really was not ready, from the first refusal to the end of the watch.
    answered = [(t, st, ch) for t, st, ch in readiness if st]
    not_ready = [(t, ch) for t, st, ch in answered if st == 503]
    in_drain = [t for t, _ in not_ready if drain_at and t >= drain_at and (verdict["released_at"] is None or t <= verdict["released_at"])]
    fraction = round(len(not_ready) / len(answered), 3) if answered else 0.0
    run.notes["s08f_not_ready"] = {
        "controller": busy, "readiness_answers": len(answered), "answered_503": len(not_ready), "fraction_503": fraction,
        "answered_503_between_drain_and_release": len(in_drain),
        "not_ready_checks": sorted({c for _, ch in not_ready for c in ch}),
        "refusal_windows": len(cycler.windows), "errors": cycler.errors[:5],
    }
    if not not_ready or not in_drain or fraction < NOT_READY_MIN_FRACTION:
        run.mark("fault_not_as_intended", detail=f"{busy} answered readiness 503 in {len(not_ready)} of {len(answered)} polls "
                                                 f"({len(in_drain)} between drain and release); want at least {NOT_READY_MIN_FRACTION:.0%}")
    if cycler.errors:
        run.failures.append(f"the not-ready fault on {busy} did not apply cleanly: {cycler.errors[:3]}")

    # Resume: the slot is open again and a controller takes it at a new generation.
    ready_again = False
    deadline = time.time() + 45
    while time.time() < deadline:
        if _readiness(busy)[0] == 200:
            ready_again = True
            break
        time.sleep(1)
    run.notes["s08f_busy_ready_after_heal"] = ready_again
    if not ready_again:
        run.failures.append(f"{busy} did not answer readiness 200 within 45 s of its PostgreSQL link being restored")
    st_resume, b_resume = run.api("POST", f"/api/v1/system/controllers/slots/{DRAIN_SLOT}/resume", {}, timeout=10)
    run.mark("resume_requested", slot=DRAIN_SLOT, http=st_resume)
    resume_view = b_resume if isinstance(b_resume, dict) else {}
    run.notes["s08f_resume_response"] = {"http": st_resume, "manual_drain_slots": resume_view.get("manual_drain_slots"),
                                         "retired_slots": resume_view.get("retired_slots")}
    if st_resume != 200 or DRAIN_SLOT in (resume_view.get("manual_drain_slots") or []) or DRAIN_SLOT in (resume_view.get("retired_slots") or []):
        run.failures.append(f"resume slot {DRAIN_SLOT} answered HTTP {st_resume}: {str(b_resume)[:200]}")
    retaken_by = _wait_new_slot_term(run, DRAIN_SLOT, term["generation"], timeout=90)
    run.notes["s08f_retaken_by"] = retaken_by
    if not retaken_by:
        run.failures.append(f"no controller took slot {DRAIN_SLOT} within 90 s of the resume")
    else:
        # The resumed slot takes placements again.
        try:
            after_id = _start_pinned_run(run, "s08f-after-resume", DRAIN_SLOT, pool_drained, duration=20, vusers=2)
            final_after = run.wait_terminal(120, after_id)
            if final_after not in COMPLETE:
                run.failures.append(f"the run started on slot {DRAIN_SLOT} after the resume ended {final_after}")
        except LabError as err:
            run.failures.append(f"no run could start on slot {DRAIN_SLOT} after the resume: {err}")
    final_busy = run.wait_terminal(BUSY_RUN_SECONDS + 150, busy_id)
    if final_busy not in COMPLETE:
        run.failures.append(f"the busy not-ready instance's run ended {final_busy}")
    for label, tid, want_slot in (("the drained run", drained_id, DRAIN_SLOT), ("the busy run", busy_id, BUSY_SLOT)):
        run.failures.extend(record_continuity_problems(read_record(run, tid), label=label, want_slot=want_slot, want_failovers=0))


register(Scenario(
    "S08F", "Drain the highest slot (fixed mode) while it runs, with a busy instance not ready: held until empty, "
            "released, not re-taken, taken again on resume (pod removal is Kubernetes-only: not tested)",
    s08f_drain_fixed_mode, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=2,
    prepare=prepare_scaleout(max_slots=3, standbys=1, controllers=4, generators=SCALEOUT_3SLOT_GENS),
    load={"duration": DRAINED_RUN_SECONDS, "fault_at": DRAIN_AT, "quiet": 5},
    expect={"scaleout": True, "generator_slots": SCALEOUT_3SLOT_GEN_SLOTS, "terminal": list(COMPLETE),
            "load": "continuous", "leader_loss": False, "leader_stable": True, "healthy_keeps_lease": True,
            "watched_slot": DRAIN_SLOT, "allowed_open_statuses": []},
))


# --- SL1: multi-slot soak ---------------------------------------------------------------------

SOAK_SLOTS = (0, 1, 2)
SOAK_RUN_SECONDS = 90
SOAK_GROUPS = 2
# One seeded round type per round: a fault on one slot's holder, a Redis outage, or a fixed-mode
# drain-and-resume of a worker slot (the scale-in/scale-out cycle fixed mode can do).
SOAK_FAULTS = ("kill_worker", "term_worker", "kill_primary", "pg_cut", "redis_stop", "drain_cycle")
HOLDER_FAULTS = ("kill_worker", "term_worker", "kill_primary", "pg_cut")
SOAK_PG_CUT_SECONDS = 40      # over the 30 s TTL: the cut controller steps down and its slot is adopted
SOAK_REDIS_DOWN_SECONDS = 20
SOAK_RESTART_DELAY = 5        # a Deployment replaces a killed pod after a few seconds
# MaxConcurrentTests is installation-wide (D5) and defaults to 10 (cmd/controller/main.go); the lab
# generators accept 1000 VUsers each (APEXLOAD_GENERATOR_MAX_VUSERS), so the installation limit is
# what caps concurrency: three runs on each of the three slots.
INSTALLATION_MAX_CONCURRENT_TESTS = 10
DEFAULT_RUNS_PER_SLOT = 3
# A new test is QUEUED (pkg/api/testcreation.go); RESERVED and SCHEDULED are the launch-window
# variants. A start that is refused leaves the test in one of these.
PRE_START_STATUSES = ("QUEUED", "RESERVED", "SCHEDULED")
START_ATTEMPTS = 4
UNATTRIBUTED_LIMIT = 5        # consecutive generator readings naming an owner no slot lease ever had

# Recovery bounds, from the lease timings in pkg/api/execution_leadership.go.
LEASE_TTL = 30                # defaultExecutionLeaseTTL
CONTEND_TICK = 10             # defaultExecutionLeaseRenew: a controller without a lease contends once per tick
ACQUIRE_ATTEMPT = 5           # one acquire call is bounded by a sixth of the TTL
SAMPLE_PERIOD = 1             # the observer reads every lease once a second
# From a fault on a slot's holder to a new live term on that slot: the holder may have renewed just
# before the fault, so its lease runs a full TTL; a standby that just missed the expiry waits one
# tick and one attempt. The restart a Deployment does adds nothing: with four controllers and three
# slots a standby is always there to contend, and a killed controller re-registers about 5 s after
# its kill, before its old lease can have expired (at least 20 s after the kill).
TAKEOVER_BOUND = LEASE_TTL + CONTEND_TICK + ACQUIRE_ATTEMPT                      # 45 s
# Any stretch with no live lease on a slot (outside a deliberate drain): once a lease is gone, a
# standby takes it on its next tick.
UNHELD_BOUND = CONTEND_TICK + ACQUIRE_ATTEMPT + SAMPLE_PERIOD                    # 16 s
DRAIN_RELEASE_BOUND = 120     # liveness: the drained slot is released this long after its last run ended
DRAIN_WATCH = 15              # seconds the drained slot is watched after its release (one and a half ticks)


def slot_address(slot: int) -> str:
    return SLOT_POOL_MEMBERS[slot][1]


def slot_generator(slot: int) -> str:
    return SLOT_POOL_MEMBERS[slot][0]


def runs_per_slot() -> int:
    raw = os.environ.get("HALAB_SOAK_RUNS_PER_SLOT", "").strip()
    try:
        value = int(raw) if raw else DEFAULT_RUNS_PER_SLOT
    except ValueError as err:
        raise LabError(f"HALAB_SOAK_RUNS_PER_SLOT must be a whole number, got {raw!r}") from err
    if value < 1 or value * len(SOAK_SLOTS) > INSTALLATION_MAX_CONCURRENT_TESTS:
        raise LabError(f"HALAB_SOAK_RUNS_PER_SLOT={value}: {len(SOAK_SLOTS)} slots x {value} runs must stay within "
                       f"the installation-wide MaxConcurrentTests of {INSTALLATION_MAX_CONCURRENT_TESTS}")
    return value


def soak_seconds(run) -> int:
    raw = os.environ.get("HALAB_SOAK_SECONDS", "").strip()
    if raw:
        try:
            value = int(raw)
        except ValueError as err:
            raise LabError(f"HALAB_SOAK_SECONDS must be a whole number of seconds, got {raw!r}") from err
        if value <= 0:
            raise LabError(f"HALAB_SOAK_SECONDS must be positive, got {value}")
        return value
    return int(run.profile.get("soak_seconds", 7200))


def read_timeline(path: Path) -> list[dict]:
    records: list[dict] = []
    try:
        with open(path, encoding="utf-8") as handle:
            for line in handle:
                try:
                    records.append(json.loads(line))
                except ValueError:
                    continue  # the line the observer is writing
    except OSError:
        pass
    return records


def generator_claim_violations(records: Iterable[dict], generator_slots: dict[str, int],
                               unattributed_limit: int = UNATTRIBUTED_LIMIT) -> dict:
    """Was any load generator claimed by the term of a slot other than its own?

    A generator's durable epoch file names the lease owner token that claimed it
    and the generation it claimed at. Every slot lease row the observer sampled
    names a term (owner token, generation) of one slot. A generator reading is
    attributed to the slot whose term has that owner (and, when that generation
    of the slot was sampled, that generation). It is a violation when the
    attributed slot is not the generator's own slot, when a reading's generation
    of that slot belonged to another owner, when one owner token is the term of
    two slots at the claimed generation, when a generator without a configured
    slot switches slots, or when a generator names an owner that no slot lease
    ever had for `unattributed_limit` readings in a row.
    """
    records = list(records)
    owner_slots: dict[str, set[int]] = {}
    generation_owners: dict[tuple[int, int], set[str]] = {}
    lease_rows = 0
    for record in records:
        scaleout = record.get("scaleout")
        rows = scaleout.get("slot_leases") if isinstance(scaleout, dict) else None
        if not isinstance(rows, list):
            continue
        for row in rows:
            if not isinstance(row, dict) or row.get("slot") is None:
                continue
            owner = str(row.get("owner") or row.get("owner_id") or "")
            if not owner:
                continue
            slot = int(row["slot"])
            lease_rows += 1
            owner_slots.setdefault(owner, set()).add(slot)
            if isinstance(row.get("generation"), int):
                generation_owners.setdefault((slot, row["generation"]), set()).add(owner)
    problems: list[str] = []
    seen: set[tuple[str, object]] = set()
    readings = claimed = unattributed = 0
    unattributed_run: dict[str, int] = {}
    last_slot: dict[str, int] = {}
    claimed_by: dict[str, set[int]] = {}
    for record in records:
        generators = record.get("generators")
        if not isinstance(generators, dict):
            continue
        utc = record.get("utc", "")
        for name, state in sorted(generators.items()):
            if not isinstance(state, dict) or "error" in state:
                continue
            key = (name, state.get("at"))
            if key in seen:
                continue  # the same reading repeated in a later record
            seen.add(key)
            readings += 1
            owner = str(state.get("owner") or "")
            if not owner:
                continue
            claimed += 1
            generation = state.get("generation")
            slots = owner_slots.get(owner, set())
            if not slots:
                unattributed += 1
                unattributed_run[name] = unattributed_run.get(name, 0) + 1
                if unattributed_run[name] == unattributed_limit:
                    problems.append(f"{utc}: {name} was claimed by {owner}, the owner of no sampled slot lease, "
                                    f"for {unattributed_limit} readings in a row")
                continue
            unattributed_run[name] = 0
            candidates = {s for s in slots
                          if not isinstance(generation, int) or owner in generation_owners.get((s, generation), {owner})}
            if not candidates:
                others = {s: sorted(generation_owners.get((s, generation), set())) for s in sorted(slots)}
                problems.append(f"{utc}: {name} holds generation {generation} for {owner}, but that generation belonged to {others}")
                continue
            if len(candidates) > 1:
                problems.append(f"{utc}: {name} was claimed by {owner}, the term of slots {sorted(candidates)} at once")
                continue
            slot = next(iter(candidates))
            claimed_by.setdefault(name, set()).add(slot)
            configured = generator_slots.get(name)
            if configured is not None and slot != configured:
                problems.append(f"{utc}: {name} (a slot {configured} generator) was claimed by slot {slot}'s term "
                                f"{owner} at generation {generation}")
            elif configured is None and name in last_slot and last_slot[name] != slot:
                problems.append(f"{utc}: {name} moved from slot {last_slot[name]}'s lineage to slot {slot}'s")
            last_slot[name] = slot
    return {"problems": _unique(problems), "violations": len(problems), "readings": readings, "claimed_readings": claimed,
            "unattributed_readings": unattributed, "slot_lease_rows": lease_rows,
            "claimed_by": {name: sorted(slots) for name, slots in sorted(claimed_by.items())}}


def parse_archive_sources(csv_text: str) -> dict[str, dict]:
    """The `archive_source` rows of a run's archive report: every generator whose results the run's
    archive collected, keyed by its target, with the generator ID it reported and the groups it ran."""
    sources: dict[str, dict] = {}
    for row in csv.reader(io.StringIO(csv_text or "")):
        if len(row) < 4 or row[0] != "archive_source" or not row[1]:
            continue
        entry = sources.setdefault(row[1], {"generator_id": "", "collected": "", "groups": []})
        if row[2] == "generator_id":
            entry["generator_id"] = row[3]
        elif row[2] == "collected":
            entry["collected"] = row[3]
        elif row[2] == "groups":
            entry["groups"] = [g.strip() for g in row[3].split(";") if g.strip()]
    return sources


def run_target_violations(runs: Iterable[dict]) -> list[str]:
    """Each run must have been dispatched to, and run only on, its own slot's generator.

    Every run is judged on what the product recorded about where it went:
    `assignment.selected_targets` on the run's record (the targets the run was
    dispatched to), and the run's archive (`archive_source` rows, one per
    generator whose results were collected, with the generator ID that generator
    reported and the groups it ran). When the archive cannot be read, the
    generators that streamed metrics for the run (`live_metrics.generator_resources`,
    keyed by the generator ID each one reported) stand in. A run for which none of
    this can be read fails: its targets cannot be determined, and a check that
    passes on missing data cannot catch a run sent to another slot's generator.
    `generator_shards`, when the record has them, must agree.
    """
    problems: list[str] = []
    for item in runs:
        slot, record = item["slot"], item.get("record") or {}
        label = f"run {str(item.get('test_id', ''))[:8]} (slot {slot})"
        address, generator = slot_address(slot), slot_generator(slot)
        if not record.get("status"):
            problems.append(f"{label}: record unreadable, its targets cannot be determined")
            continue
        selected = (record.get("assignment") or {}).get("selected_targets")
        if not selected:
            problems.append(f"{label}: no assignment.selected_targets, its dispatch targets cannot be determined")
        elif sorted(set(selected)) != [address]:
            problems.append(f"{label}: dispatched to {sorted(set(selected))}, want only {address}")
        archive = item.get("archive")
        if archive:
            sources = {target: (entry.get("generator_id", ""), entry.get("groups", [])) for target, entry in archive.items()}
            evidence = "archive"
        else:
            reported = ((record.get("live_metrics") or {}).get("generator_resources") or {})
            sources = {str((snap or {}).get("target", "")): (gid, None) for gid, snap in reported.items()}
            evidence = "live metrics"
        if not sources:
            problems.append(f"{label}: neither its archive nor its live metrics name a generator, "
                            "so where it ran cannot be determined")
            continue
        covered: set[str] = set()
        for target, (gid, groups) in sorted(sources.items()):
            if target != address or gid != generator:
                problems.append(f"{label}: its {evidence} names generator {gid or '?'} at {target or '?'}, "
                                f"want {generator} at {address}")
            covered.update(groups or [])
        if evidence == "archive":
            wanted = {str(g.get("name")) for g in record.get("groups") or [] if isinstance(g, dict) and g.get("name")}
            missing = sorted(wanted - covered)
            if not wanted:
                problems.append(f"{label}: the record lists no groups, so the archive's coverage cannot be judged")
            elif missing:
                problems.append(f"{label}: groups {missing} have no archived source")
        for shard in record.get("generator_shards") or []:
            target = str((shard or {}).get("target", ""))
            if target and target != address:
                problems.append(f"{label}: generator_shards sent group {shard.get('group')} to {target}")
    return _unique(problems, cap=20)


def _lease_rows(record: dict) -> dict[int, dict] | None:
    scaleout = record.get("scaleout")
    rows = scaleout.get("slot_leases") if isinstance(scaleout, dict) else None
    if not isinstance(rows, list):
        return None
    return {int(r["slot"]): r for r in rows if isinstance(r, dict) and r.get("slot") is not None}


def slot_availability(records: Iterable[dict], *, slots: Iterable[int], holder_faults: list[dict],
                      drains: list[dict], until: float | None = None) -> dict:
    """Judge slot availability from the observer's once-a-second lease samples.

    - Outside a drain window (from its drain request to its resume) a slot may go
      without a live lease for at most UNHELD_BOUND seconds.
    - After a fault on a slot's holder ({"slot", "t", "owner"}), a new term (a live
      lease with another owner token) must appear on that slot within TAKEOVER_BOUND.
    - A slot's term may change only after a fault on that slot's holder or after a
      resume of that slot, within TAKEOVER_BOUND: any other change means a fault
      spread to a slot it was not aimed at.
    """
    records = sorted((r for r in records if (until is None or r.get("t", 0) <= until)), key=lambda r: r.get("t", 0))
    problems: list[str] = []
    longest: dict[int, float] = {}
    takeovers: list[dict] = []
    samples = [(r["t"], r.get("utc", ""), rows) for r in records if (rows := _lease_rows(r)) is not None]

    def excused(slot: int, t: float) -> bool:
        return any(d["slot"] == slot and d["from"] <= t <= (d.get("to") or float("inf")) for d in drains)

    def explained(slot: int, t: float) -> bool:
        starts = [f["t"] for f in holder_faults if f["slot"] == slot] + [d["to"] for d in drains if d["slot"] == slot and d.get("to")]
        return any(start <= t <= start + TAKEOVER_BOUND + SAMPLE_PERIOD for start in starts)

    for slot in slots:
        unheld_from: tuple[float, str] | None = None
        last_owner = ""
        worst = 0.0
        for t, utc, rows in samples:
            row = rows.get(slot) or {}
            owner = str(row.get("owner") or "")
            live = bool(owner) and float(row.get("expires_in") or 0) > 0
            if not live:
                if unheld_from is None and not excused(slot, t):
                    unheld_from = (t, utc)
                continue
            if unheld_from is not None:
                gap = round(t - unheld_from[0], 1)
                worst = max(worst, gap)
                if gap > UNHELD_BOUND:
                    problems.append(f"{unheld_from[1]}: slot {slot} had no live lease for {gap} s (bound {UNHELD_BOUND} s)")
                unheld_from = None
            if last_owner and owner != last_owner and not explained(slot, t):
                problems.append(f"{utc}: slot {slot} changed term ({last_owner} -> {owner}) with no fault on its holder "
                                "and no resume: a fault spread to it")
            last_owner = owner
        if unheld_from is not None and samples:
            gap = round(samples[-1][0] - unheld_from[0], 1)
            worst = max(worst, gap)
            if gap > UNHELD_BOUND:
                problems.append(f"{unheld_from[1]}: slot {slot} had no live lease for {gap} s at the end (bound {UNHELD_BOUND} s)")
        longest[slot] = worst
    for fault in holder_faults:
        delay = None
        for t, _, rows in samples:
            if t <= fault["t"]:
                continue
            row = rows.get(fault["slot"]) or {}
            owner = str(row.get("owner") or "")
            if owner and owner != fault["owner"] and float(row.get("expires_in") or 0) > 0:
                delay = round(t - fault["t"], 1)
                break
        takeovers.append({"slot": fault["slot"], "fault": fault.get("fault"), "round": fault.get("round"), "seconds": delay})
        if delay is None:
            problems.append(f"round {fault.get('round')}: slot {fault['slot']} never got a new term after {fault.get('fault')}")
        elif delay > TAKEOVER_BOUND:
            problems.append(f"round {fault.get('round')}: slot {fault['slot']} took {delay} s to get a new term after "
                            f"{fault.get('fault')} (bound {TAKEOVER_BOUND} s)")
    if not samples:
        problems.append("the observer recorded no slot lease samples: slot availability cannot be judged")
    return {"problems": _unique(problems, cap=20), "longest_unheld_s": longest, "takeovers": takeovers, "samples": len(samples)}


def run_failover_violations(outcomes: Iterable[dict]) -> list[str]:
    """Every run must end on its pinned slot. A run on the slot whose holder the round's fault hit must
    record exactly one failover (it was adopted once); every other run must record none."""
    problems: list[str] = []
    for o in outcomes:
        if not o.get("test_id"):
            continue
        want = 1 if o.get("holder_fault_slot") == o["slot"] else 0
        label = f"round {o['round']} slot {o['slot']} run {o['test_id'][:8]} ({o.get('fault')})"
        problems.extend(record_continuity_problems(o.get("record") or {}, label=label, want_slot=o["slot"], want_failovers=want))
    return _unique(problems, cap=20)


def end_state_violations(lease_rows: list[tuple[int, str, bool]], live_instances: set[str], running: set[str],
                         slots: Iterable[int]) -> list[str]:
    """At the end every slot is held, and only by a live process: one with a live registry row and a running container."""
    problems: list[str] = []
    held: set[int] = set()
    for slot, owner, live in lease_rows:
        if not live:
            continue
        held.add(slot)
        identity = lease_holder_identity(owner)
        service = (identity or owner).split("/", 1)[0]
        if identity not in live_instances:
            problems.append(f"slot {slot} lease is held by {owner}, whose controller {identity or '?'} has no live registry row")
        if service not in running:
            problems.append(f"slot {slot} lease is held by {owner}, whose container {service} is not running")
    for slot in slots:
        if slot not in held:
            problems.append(f"slot {slot} has no live lease at the end")
    return problems


def next_fault(rng, bag: list[str], faults_: tuple[str, ...] = SOAK_FAULTS) -> str:
    """The next seeded round type: a shuffled bag of every kind, refilled when empty, so a short soak still covers them all."""
    if not bag:
        bag.extend(faults_)
        rng.shuffle(bag)
    return bag.pop()


def _live_terms() -> dict[int, dict]:
    return {r["slot"]: r for r in lab.slot_leases() if r.get("expires_in", 0) > 0 and r.get("holder")}


def _restart_stopped() -> list[str]:
    started = []
    for name in halab.active_controllers():
        if not halab.container_state(name).get("running"):
            faults.start(name)
            started.append(name)
    return started


def _end_state() -> dict:
    rows = []
    for line in halab.psql("SELECT name, owner_id, CASE WHEN expires_at > clock_timestamp() THEN 1 ELSE 0 END FROM scheduler_leases "
                           "WHERE name = 'controller-execution-leader' OR name LIKE 'controller-execution-slot-%' ORDER BY name").splitlines():
        name, owner, live = line.split("\t")
        slot = 0 if name == "controller-execution-leader" else int(name.rsplit("-", 1)[1])
        rows.append((slot, owner, live == "1"))
    instances = set(halab.psql("SELECT id FROM controller_instances WHERE expires_at > clock_timestamp()").split())
    running = {name for name in halab.active_controllers() if halab.container_state(name).get("running")}
    return {"leases": rows, "instances": sorted(instances), "running": sorted(running),
            "problems": end_state_violations(rows, instances, running, SOAK_SLOTS)}


def _db_statuses(test_ids: list[str]) -> dict[str, str]:
    if not test_ids:
        return {}
    ids = ", ".join(f"'{_test_id(t)}'" for t in test_ids)
    out = {}
    for line in halab.psql(f"SELECT id, COALESCE(status, '') FROM tests WHERE id IN ({ids})").splitlines():
        if "\t" in line:
            tid, status = line.split("\t", 1)
            out[tid] = status
    return out


def aggregate_slot_status(busy_on_slot: int, statuses: Iterable[str]) -> str:
    """One status for a drained slot's runs: RUNNING while any test still executes on the slot, else the
    first run that did not complete, else COMPLETE."""
    statuses = list(statuses)
    if busy_on_slot > 0 or not statuses or any(s not in TERMINAL for s in statuses):
        return "RUNNING"
    return next((s for s in statuses if s not in COMPLETE), "COMPLETE")


def drain_sample_slot(slot: int, test_ids: list[str]) -> dict:
    """One reading of a drained slot: its lease, how many tests still execute on it, its runs' statuses,
    the drain and retired marks, and live instances registered on it."""
    lease = ("COALESCE((SELECT owner_id || '|' || generation || '|' || CASE WHEN expires_at > clock_timestamp() "
             f"THEN 1 ELSE 0 END FROM scheduler_leases WHERE name = '{lease_name(slot)}'), '')")
    ids = ", ".join(f"'{_test_id(t)}'" for t in test_ids) or "''"
    sql = ("SELECT " + lease
           + f", (SELECT count(*) FROM tests WHERE execution_slot = {int(slot)} AND (status IS NULL OR status NOT IN "
           "('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED')))"
           + f", COALESCE((SELECT string_agg(COALESCE(status, ''), ',') FROM tests WHERE id IN ({ids})), '')"
           + ", COALESCE((SELECT manual_drain_slots_json::text FROM controller_scale_state WHERE id = 1), '')"
           + ", COALESCE((SELECT retired_slots_json::text FROM controller_scale_state WHERE id = 1), '')"
           + f", (SELECT count(*) FROM controller_instances WHERE execution_slot = {int(slot)} AND expires_at > clock_timestamp())")
    now = time.time()
    fields = halab.psql(sql).split("\t")
    if len(fields) != 6:
        raise LabError(f"unexpected drain sample: {fields!r}")
    statuses = [s for s in fields[2].split(",") if s] if fields[2] else []
    if len(statuses) != len(test_ids):
        statuses += [""] * (len(test_ids) - len(statuses))  # a run not found counts as not ended
    return {
        "t": round(now, 3), "utc": halab.utc_iso(now), "drained": _parse_lease_field(fields[0]),
        "busy_on_slot": int(fields[1] or 0), "drained_status": aggregate_slot_status(int(fields[1] or 0), statuses),
        "manual": parse_slot_list(fields[3]), "retired": parse_slot_list(fields[4]), "slot_instances": int(fields[5] or 0),
    }


def _start_soak_run(run, name: str, slot: int, pool_id: str) -> tuple[str, str, list[str]]:
    """Create and start one run pinned to `slot`; (test id, status once started, refusals).

    A refused start leaves the test QUEUED (or ends it): the start of a still-QUEUED test is retried, a
    test the refusal ended is replaced, and a test that never started is deleted so it is not left open.
    A test that moved past QUEUED although its start was answered with an error was taken, and is
    followed like any started run.
    """
    refusals: list[str] = []
    test_id = ""
    started = False
    for _ in range(START_ATTEMPTS):
        run.wait_edge(30)
        if not test_id:
            try:
                test_id = run.create_test(name, duration=SOAK_RUN_SECONDS, vusers=3, groups=SOAK_GROUPS,
                                          assignment={"mode": "pool", "pool_id": pool_id, "failover_policy": "continue"})
            except LabError as err:
                refusals.append(f"create: {str(err)[:120]}")
                time.sleep(5)
                continue
        status, body = run.start_test(test_id)
        if status in (200, 202):
            started = True
            break
        refusals.append(f"start HTTP {status}: {str(body)[:120]}")
        after = run.status_anywhere(test_id)
        if after in PRE_START_STATUSES or after == "":
            time.sleep(5)          # still not started (or unreadable for now): retry the same test's start
            continue
        if after in TERMINAL:
            run.extra_tests.append(test_id)   # the refusal ended it: judged with the rest, and replaced
            test_id = ""
            time.sleep(5)
            continue
        started = True             # taken despite the error answer
        break
    if not started:
        if test_id:
            run.api("DELETE", f"/api/v1/tests/{test_id}", timeout=10)
            if run.status_anywhere(test_id) != "":
                run.extra_tests.append(test_id)  # could not be removed: left open, so judged as such
                refusals.append(f"delete of the never-started test {test_id[:8]} did not remove it")
        return "", "NOT_STARTED", refusals
    run.extra_tests.append(test_id)
    deadline = time.time() + 45
    record = run.test(test_id)
    while time.time() < deadline and (record.get("status") != "RUNNING" or record.get("execution_slot") != slot):
        if record.get("status") in TERMINAL:
            break
        time.sleep(0.5)
        record = run.test(test_id)
    return test_id, str(record.get("status") or ""), refusals


def _inject_soak_fault(run, fault: str, round_index: int, slot: int) -> dict:
    """Inject one fault; the event names the holder's term before it, for the takeover check.

    Every paired fault restores in a finally (Redis started, the controller started, its links
    healed), so an error or an interrupt between the pair never leaves the lab broken for the next
    round, or, under --keep-stack, for the next scenario.
    """
    term = _live_terms().get(slot)
    victim = term["holder"] if term else None
    event = {"fault": fault, "slot": slot, "target": victim, "t": time.time(),
             "owner": term["owner"] if term else "", "round": round_index}
    if fault == "redis_stop":
        event.update(slot=None, target="redis", owner="")
        run.mark("soak_fault", **{k: v for k, v in event.items() if k != "t"})
        try:
            faults.redis_stop()
            time.sleep(SOAK_REDIS_DOWN_SECONDS)
        finally:
            faults.redis_start()
        return event
    if not victim:
        event["skipped"] = f"slot {slot} had no live holder"
        run.mark("soak_fault", **{k: v for k, v in event.items() if k != "t"})
        return event
    run.mark("soak_fault", **{k: v for k, v in event.items() if k != "t"})
    if fault in ("kill_worker", "kill_primary"):
        try:
            faults.kill(victim)
            time.sleep(SOAK_RESTART_DELAY)
        finally:
            faults.start(victim)
    elif fault == "term_worker":
        try:
            faults.term(victim, grace=35)
        finally:
            faults.start(victim)
    elif fault == "pg_cut":
        try:
            faults.partition(f"{victim}:pg")
            time.sleep(SOAK_PG_CUT_SECONDS)
        finally:
            faults.heal(victim)
    return event


def _drain_cycle(run, slot: int, test_ids: list[str], round_index: int, deadline: float) -> dict:
    """Drain a busy worker slot, judge it as S08F does, then resume it and wait for a controller to take it."""
    term = _live_terms().get(slot)
    out: dict = {"round": round_index, "slot": slot, "problems": []}
    if not term:
        out["problems"].append(f"round {round_index}: slot {slot} had no live holder to drain")
        return out
    run.mark("soak_drain", round=round_index, slot=slot, holder=term["holder"])
    out["from"] = time.time()  # the drain window opens with the request, whatever it answers
    try:
        status, body = run.api("POST", f"/api/v1/system/controllers/slots/{slot}/drain", {}, timeout=10)
        if status != 200 or not isinstance(body, dict) or slot not in (body.get("manual_drain_slots") or []):
            out["problems"].append(f"round {round_index}: drain slot {slot} answered HTTP {status}: {str(body)[:160]}")
        samples: list[dict] = []
        terminal_at = released_at = None
        while time.time() < deadline:
            sample = drain_sample_slot(slot, test_ids)
            samples.append(sample)
            lease = sample["drained"]
            if terminal_at is None and sample["drained_status"] in TERMINAL:
                terminal_at = sample["t"]
            if released_at is None and terminal_at is not None and not (lease and lease["live"]):
                released_at = sample["t"]
                run.mark("soak_drain_released", round=round_index, slot=slot, seconds_after_end=round(released_at - terminal_at, 1))
            if released_at is not None and sample["t"] - released_at >= DRAIN_WATCH + 1:
                break
            if terminal_at is not None and released_at is None and sample["t"] - terminal_at > DRAIN_RELEASE_BOUND:
                break
            time.sleep(max(0.0, 1.0 - (time.time() - sample["t"])))
        verdict = evaluate_drain(samples, slot=slot, owner=term["owner"], generation=term["generation"],
                                 min_watch=DRAIN_WATCH, registry_grace=REGISTRY_GRACE)
        out["verdict"] = {k: v for k, v in verdict.items() if k != "problems"}
        out["problems"].extend(f"round {round_index} drain: {p}" for p in verdict["problems"])
    finally:
        # The slot is resumed whatever happened above: a slot left drained would stay empty
        # for the rest of the soak, and under --keep-stack for the next scenario.
        status, body = run.api("POST", f"/api/v1/system/controllers/slots/{slot}/resume", {}, timeout=10)
        out["to"] = time.time()
    run.mark("soak_resume", round=round_index, slot=slot, http=status)
    view = body if isinstance(body, dict) else {}
    if status != 200 or slot in (view.get("manual_drain_slots") or []) or slot in (view.get("retired_slots") or []):
        out["problems"].append(f"round {round_index}: resume slot {slot} answered HTTP {status}: {str(body)[:160]}")
    retaken = None
    while time.time() < out["to"] + UNHELD_BOUND:
        now_term = _live_terms().get(slot)
        if now_term and now_term["owner"] != term["owner"]:
            retaken = round(time.time() - out["to"], 1)
            out["retaken_by"] = now_term["holder"]
            break
        time.sleep(0.5)
    out["retaken_after_s"] = retaken
    if retaken is None:
        out["problems"].append(f"round {round_index}: no controller took slot {slot} within {UNHELD_BOUND} s of its resume")
    return out


def _wait_round(test_ids: list[str], deadline: float) -> dict[str, str]:
    statuses: dict[str, str] = {}
    while True:
        try:
            statuses = _db_statuses(test_ids)
        except LabError:
            pass  # PostgreSQL is briefly unreachable from the host: read again
        if all(statuses.get(t) in TERMINAL for t in test_ids) or time.time() > deadline:
            return statuses
        time.sleep(2)


def sl1_soak(run) -> None:
    """Back-to-back pinned runs on every slot, one seeded round type per round, for HALAB_SOAK_SECONDS."""
    seconds = soak_seconds(run)
    per_slot = runs_per_slot()
    run.notes.update({"soak_seconds": seconds, "soak_runs_per_slot": per_slot,
                      "soak_bounds": {"takeover_s": TAKEOVER_BOUND, "unheld_s": UNHELD_BOUND,
                                      "drain_release_s": DRAIN_RELEASE_BOUND, "drain_watch_s": DRAIN_WATCH}})
    _wait_slot_holders(run, SOAK_SLOTS, timeout=150)
    run.script_id = run.seed_script()
    pools = {slot: _create_slot_pool(run, f"sl1-slot{slot}", slot, [SLOT_POOL_MEMBERS[slot]]) for slot in SOAK_SLOTS}
    end = time.time() + seconds
    outcomes: list[dict] = []
    rounds: list[dict] = []
    holder_faults: list[dict] = []
    drains: list[dict] = []
    bag: list[str] = []
    index = 0
    stuck = 0
    while time.time() < end:
        index += 1
        restarted = _restart_stopped()
        faults.heal("all")
        try:
            run.leader(90)
            holders = _wait_slot_holders(run, SOAK_SLOTS, timeout=TAKEOVER_BOUND)
            stuck = 0
        except LabError as err:
            # The previous round's runs have all ended, so its fault is at least a run length old:
            # every slot should have been held again long before this.
            run.failures.append(f"round {index}: no admitted primary or not every slot held at the start of the round: {err}")
            rounds.append({"round": index, "error": str(err)[:200], "restarted": restarted})
            stuck += 1
            if stuck >= 3:
                break
            time.sleep(30)
            continue
        started = time.time()
        fault = next_fault(run.rng, bag)
        offset = run.rng.uniform(20, 45)
        if fault == "kill_primary":
            fault_slot = 0
        elif fault in ("kill_worker", "term_worker", "drain_cycle"):
            fault_slot = run.rng.choice((1, 2))
        else:
            fault_slot = run.rng.choice(SOAK_SLOTS)
        this_round: list[dict] = []
        for slot in SOAK_SLOTS:
            for k in range(per_slot):
                test_id, status, refusals = _start_soak_run(run, f"sl1-r{index}-s{slot}-{k + 1}", slot, pools[slot])
                this_round.append({"round": index, "slot": slot, "test_id": test_id, "start_status": status, "refusals": refusals})
        round_ids = [o["test_id"] for o in this_round if o["test_id"]]
        deadline = started + SOAK_RUN_SECONDS + 300
        event: dict = {"fault": "none"}
        drain: dict = {}
        if round_ids:
            time.sleep(max(0.0, started + offset - time.time()))
            if fault == "drain_cycle":
                event = {"fault": fault, "slot": fault_slot, "round": index}
                drain = _drain_cycle(run, fault_slot, [o["test_id"] for o in this_round if o["test_id"] and o["slot"] == fault_slot],
                                     index, deadline)
                if "from" in drain:
                    drains.append({"slot": fault_slot, "from": drain["from"], "to": drain.get("to")})
                run.failures.extend(drain["problems"])
            else:
                event = _inject_soak_fault(run, fault, index, fault_slot)
                if fault in HOLDER_FAULTS and event.get("owner") and not event.get("skipped"):
                    holder_faults.append({"slot": fault_slot, "t": event["t"], "owner": event["owner"], "fault": fault, "round": index})
        statuses = _wait_round(round_ids, deadline)
        holder_fault_slot = fault_slot if fault in HOLDER_FAULTS and event.get("owner") and not event.get("skipped") else None
        for outcome in this_round:
            outcome.update(fault=event.get("fault"), fault_slot=event.get("slot"), fault_target=event.get("target"),
                           holder_fault_slot=holder_fault_slot)
            if not outcome["test_id"]:
                outcome["status"] = "NOT_STARTED"
                continue
            final = statuses.get(outcome["test_id"], "")
            outcome["status"] = final if final in TERMINAL else f"NOT_TERMINAL({final or 'unknown'})"
        rounds.append({"round": index, "holders": holders, "restarted": restarted,
                       **{k: v for k, v in event.items() if k != "t"}, **({"drain": drain} if drain else {})})
        outcomes.extend(this_round)
        faults.heal("all")
    soak_end = time.time()

    # --- end of soak: converge, then judge ------------------------------------------------
    restarted = _restart_stopped()
    faults.heal("all")
    late = [o["test_id"] for o in outcomes if o["test_id"] and o["status"] not in TERMINAL]
    if late:
        statuses = _wait_round(late, time.time() + 120)
        for o in outcomes:
            if o["test_id"] in statuses and o["status"] not in TERMINAL:
                final = statuses[o["test_id"]]
                o["status"] = final if final in TERMINAL else f"NOT_TERMINAL({final or 'unknown'})"
    target_items = []
    judged, judge_started = 0, time.time()
    to_judge = sum(1 for o in outcomes if o["test_id"])
    for outcome in outcomes:
        if not outcome["test_id"]:
            continue
        one_started = time.time()
        record = read_record(run, outcome["test_id"])
        record_s = time.time() - one_started
        outcome["record"] = record
        outcome["execution_slot"] = record.get("execution_slot")
        outcome["failovers"] = len(((record.get("continuity") or {}).get("failovers")) or []) if record else None
        outcome["error"] = str(record.get("error") or "")[:160]
        http_status, raw = _wait_archive_csv(run, outcome["test_id"], timeout=30)
        archive = parse_archive_sources(raw.decode("utf-8", "replace")) if http_status == 200 and raw else {}
        judged += 1
        one_s = time.time() - one_started
        if one_s > 5 or judged % 50 == 0:
            # Judging reads every run's record and archive one by one; a slow one is worth seeing.
            print(f"{halab.utc_iso()} SL1 judged {judged}/{to_judge} in {time.time() - judge_started:.0f}s; "
                  f"{outcome['test_id'][:8]} record {record_s:.1f}s ({'ok' if record else 'missing'}), "
                  f"archive http {http_status} {one_s - record_s:.1f}s", flush=True)
        outcome["archive_sources"] = {t: e.get("generator_id") for t, e in archive.items()}
        target_items.append({"test_id": outcome["test_id"], "slot": outcome["slot"], "record": record, "archive": archive})
    end_state: dict = {}
    deadline = time.time() + 150
    while True:
        end_state = _end_state()
        if not end_state["problems"] or time.time() > deadline:
            break
        time.sleep(3)
    open_tests = [line.split("\t") for line in halab.psql(
        "SELECT id, COALESCE(status, 'NULL') FROM tests WHERE status IS NULL OR status NOT IN "
        "('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED') ORDER BY id").splitlines() if line.strip()]
    reservations = "?"
    deadline = time.time() + 30
    while time.time() < deadline:
        reservations = halab.psql("SELECT count(*) FROM test_quota_reservations").strip()
        if reservations == "0":
            break
        time.sleep(2)
    timeline = read_timeline(run.raw / "timeline.jsonl")
    claims = generator_claim_violations(timeline, SCALEOUT_3SLOT_GEN_SLOTS)
    targets = run_target_violations(target_items)
    availability = slot_availability(timeline, slots=SOAK_SLOTS, holder_faults=holder_faults, drains=drains, until=soak_end)
    failover_problems = run_failover_violations(outcomes)

    summary: dict = {}
    for outcome in outcomes:
        bucket = summary.setdefault(str(outcome.get("fault")), {})
        bucket[outcome["status"]] = bucket.get(outcome["status"], 0) + 1
    for outcome in outcomes:
        outcome.pop("record", None)  # the full records are collected as test-<id>.json
    drain_cycles = [r["drain"] for r in rounds if r.get("drain")]
    run.notes.update({
        "soak_runs": outcomes, "soak_rounds": rounds, "soak_summary": summary,
        "soak_end_state": end_state, "soak_open_tests": open_tests, "soak_quota_reservations": reservations,
        "soak_generator_claims": claims, "soak_run_target_problems": targets, "soak_final_restarts": restarted,
        "soak_availability": availability, "soak_failover_problems": failover_problems,
    })
    not_complete = [o for o in outcomes if o["status"] not in COMPLETE]
    report = {"rounds": len(rounds), "runs": len(outcomes), "runs_per_slot": per_slot,
              "complete": len(outcomes) - len(not_complete), "by_fault": summary,
              "refused_starts": sum(len(o["refusals"]) for o in outcomes),
              "takeover_s": [t["seconds"] for t in availability["takeovers"]],
              "longest_unheld_s": availability["longest_unheld_s"],
              "drain_cycles": [{"slot": d["slot"], "released_after_end_s": (d.get("verdict") or {}).get("released_after_end_s"),
                                "retaken_after_s": d.get("retaken_after_s")} for d in drain_cycles],
              "generator_readings": claims["claimed_readings"], "generator_violations": claims["violations"],
              "target_problems": len(targets), "failover_problems": len(failover_problems)}
    run.notes["soak_report"] = report
    run.mark("soak_done", **report)
    print(f"{halab.utc_iso()} SL1 soak: {json.dumps(report, sort_keys=True)}", flush=True)

    not_terminal = [o for o in outcomes if o["status"] not in TERMINAL]
    if not_terminal:
        run.failures.append(f"{len(not_terminal)} of {len(outcomes)} soak runs did not end in a terminal state: "
                            + "; ".join(f"round {o['round']} slot {o['slot']} after {o['fault']}: {o['status']}" for o in not_terminal[:6]))
    ended_badly = [o for o in not_complete if o["status"] in TERMINAL]
    if ended_badly:
        run.failures.append(f"{len(ended_badly)} of {len(outcomes)} soak runs ended without completing: "
                            + "; ".join(f"round {o['round']} slot {o['slot']} after {o['fault']}: {o['status']} {o.get('error', '')[:60]}"
                                        for o in ended_badly[:6]))
    refused = [o for o in outcomes if len(o["refusals"]) > 2]
    if refused:
        # As in L2: an installation that turns starts away after each fault must not soak clean.
        run.failures.append(f"{len(refused)} soak runs were refused more than twice before they started: "
                            + "; ".join(f"round {o['round']} slot {o['slot']}: {o['refusals'][-1]}" for o in refused[:6]))
    if open_tests:
        run.failures.append(f"{len(open_tests)} tests left non-terminal: " + ", ".join(f"{tid[:8]}={status}" for tid, status in open_tests[:8]))
    if reservations != "0":
        run.failures.append(f"test_quota_reservations still has {reservations} rows after the soak")
    if end_state.get("problems"):
        run.failures.append("slot leases at the end: " + "; ".join(end_state["problems"][:4]))
    if claims["claimed_readings"] == 0:
        run.failures.append("no generator claim was sampled: the double-claim check saw nothing")
    if claims["problems"]:
        run.failures.append(f"{claims['violations']} generator claim violation(s): " + "; ".join(claims["problems"][:4]))
    if targets:
        run.failures.append(f"{len(targets)} run target problem(s): " + "; ".join(targets[:4]))
    if availability["problems"]:
        run.failures.append("slot availability: " + "; ".join(availability["problems"][:4]))
    if failover_problems:
        run.failures.append(f"{len(failover_problems)} run slot/failover problem(s): " + "; ".join(failover_problems[:4]))


register(Scenario(
    "SL1", "Soak: back-to-back pinned runs (3 per slot) on slots 0-2 in fixed mode (4 controllers, 1 standby), one seeded "
           "fault or drain/resume cycle per round (autoscaled scale decisions and pod removal need Kubernetes, and the D5 "
           "scale of 50-100 runs on 4-8 slots exceeds the 4-controller lab: not tested)",
    sl1_soak, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, settle=5,
    prepare=prepare_scaleout(max_slots=3, standbys=1, controllers=4, generators=SCALEOUT_3SLOT_GENS),
    load={"soak_seconds": 7200},
    expect={"scaleout": True, "generator_slots": SCALEOUT_3SLOT_GEN_SLOTS, "runs_must_end": True, "tolerate_stalls": True,
            "allowed_open_statuses": []},
    converge_bound=180,
))
