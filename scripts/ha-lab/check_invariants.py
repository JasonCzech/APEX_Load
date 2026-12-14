#!/usr/bin/env python3
"""Invariant checker for one HA lab repetition.

  check_invariants.py <rep-dir> [--expect-policy fail|continue] [--write]

Reads the evidence a repetition left behind (meta.json and raw/) and evaluates
every invariant that applies. Each verdict is PASS, FAIL, NA (does not apply to
this scenario) or INCONCLUSIVE (the evidence needed is missing), with the
numbers behind it. A repetition measured while the lab itself was overloaded
is INVALID as a whole (see environment_health) and must be rerun. Nothing here asks a controller what happened: the inputs are
the PostgreSQL lease row, Docker's container state, the generators' durable
epoch files, the target's own request counts, the sink journal and the final
archive.

--expect-policy re-evaluates the repetition against the other policy's
expectations. It exists to prove the checker can fail: a fail-policy run judged
as a continue-policy run must be reported as broken.

Standard library only.
"""
from __future__ import annotations

import argparse
import csv
import io
import json
import re
import statistics
import sys
from datetime import datetime
from pathlib import Path

LEASE_TTL = 30.0
RENEW = 10.0
STOP_TOLERANCE = 12.0      # generator soft drain 5 s + hard 1 s + exit 2 s + 1 s sampling, rounded up
ROUTING_BOUND = 5.0        # seconds for the edge to follow a new admitted leader
ARCHIVE_TOLERANCE_PCT = 1.0
TERMINAL = {"COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED"}
EXPECT_BY_POLICY = {
    "continue": {"terminal": ["COMPLETE", "COMPLETED"], "load": "continuous"},
    "fail": {"terminal": ["FAILED"], "load": "stops"},
}


def verdict(identifier: str, title: str, status: str, detail: str = "", **metrics) -> dict:
    return {"id": identifier, "title": title, "status": status, "detail": detail, "metrics": metrics}


# --- loading -----------------------------------------------------------------------

def read_jsonl(path: Path) -> list[dict]:
    if not path.exists():
        return []
    rows = []
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        try:
            rows.append(json.loads(line))
        except ValueError:
            continue
    return rows


def read_json(path: Path, default=None):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return default


class Evidence:
    def __init__(self, rep_dir: Path) -> None:
        raw = rep_dir / "raw"
        self.dir = rep_dir
        self.meta = read_json(rep_dir / "meta.json", {}) or {}
        self.timeline = read_jsonl(raw / "timeline.jsonl")
        self.events = read_jsonl(raw / "events.jsonl")
        self.final_test = read_json(raw / "final_test.json", {}) or {}
        self.target = read_json(raw / "target.json", {}) or {}
        sinks = read_json(raw / "sinks.json", None)
        self.sinks_collected = isinstance(sinks, dict) and isinstance(sinks.get("calls"), list)
        self.sinks = sinks.get("calls", []) if self.sinks_collected else []
        self.database = read_json(raw / "database.json", {}) or {}
        self.report_csv = (raw / "report.csv").read_text(encoding="utf-8", errors="replace") if (raw / "report.csv").exists() else ""
        self.extra_tests = [
            data for p in sorted(raw.glob("test-*.json"))
            if isinstance((data := read_json(p, None)), dict)
        ]
        self.extra_reports = {
            p.stem[len("report-"):]: p.read_text(encoding="utf-8", errors="replace")
            for p in sorted(raw.glob("report-*.csv"))
        }
        self.logs = raw / "logs"
        self.expect = dict(self.meta.get("expect") or {})
        self.t0 = float(self.meta.get("t0") or 0)

    def marks(self, name: str) -> list[dict]:
        return [e for e in self.events if e.get("kind") == "mark" and e.get("name") == name]

    def mark_time(self, name: str, last: bool = False) -> float | None:
        found = self.marks(name)
        if name == "terminal":  # other runs of the same repetition also record terminal marks
            watched = self.meta.get("test_id")
            found = [m for m in found if not m.get("test_id") or m.get("test_id") == watched]
        if not found:
            return None
        return float(found[-1 if last else 0]["t"])

    def final_status(self) -> str | None:
        """The watched run's final status: from the API if a controller answered, else from its database row."""
        status = self.final_test.get("status")
        if status:
            return status
        watched = self.meta.get("test_id")
        rows = self.database.get("tests")
        if watched and isinstance(rows, list):
            for row in rows:
                if len(row) >= 2 and row[0] == watched:
                    return row[1]
        return None

    def run_status(self, test_id: str) -> str | None:
        """The final status of another run of the repetition: its collected record, else its database row."""
        for record in self.extra_tests:
            if record.get("id") == test_id and record.get("status"):
                return record["status"]
        rows = self.database.get("tests")
        if isinstance(rows, list):
            for row in rows:
                if len(row) >= 2 and row[0] == test_id:
                    return row[1]
        return None

    def faults(self, *names: str) -> list[dict]:
        return [e for e in self.events if e.get("kind") == "fault" and (not names or e.get("fault") in names)]

    def touched_controllers(self) -> set[str]:
        """Controllers a fault was aimed at; their own health is not judged."""
        touched = set()
        for event in self.faults():
            for key in ("service", "controller"):
                value = event.get(key)
                if isinstance(value, str) and value.startswith("controller-"):
                    touched.add(value)
            link = event.get("link")
            if isinstance(link, str) and link.startswith("controller-"):
                touched.add(link.split(":", 1)[0])
        for event in self.marks("leader_loss"):
            if event.get("controller"):
                touched.add(event["controller"])
        return touched

    def target_series(self) -> dict[int, dict[str, int]]:
        return {int(s): c for s, c in (self.target.get("seconds") or {}).items()}


FRESH = 3.0  # a poll result older than this says nothing about "now"


def fresh(sample: dict, controller: dict, field: str) -> bool:
    at = controller.get(field + "_at")
    return at is None or sample["t"] - at <= FRESH


def admitted(sample: dict) -> list[str]:
    return sorted(name for name, c in (sample.get("controllers") or {}).items()
                  if c.get("execution") == 200 and fresh(sample, c, "execution"))


# --- invariants ----------------------------------------------------------------------

def outcome(ev: Evidence) -> dict:
    wanted = ev.expect.get("terminal")
    if not wanted:
        return verdict("OUT", "Run outcome", "NA", "scenario has no run outcome expectation")
    status = ev.final_status()
    if not status:
        return verdict("OUT", "Run outcome", "INCONCLUSIVE", "neither a controller nor the database row gave the run's final status")
    ok = status in wanted
    return verdict("OUT", "Run outcome", "PASS" if ok else "FAIL",
                   f"final status {status}; expected one of {wanted}", final_status=status,
                   error=(ev.final_test.get("error") or "")[:300])


def i1_single_leader(ev: Evidence) -> dict:
    """One leader at a time.

    Two kinds of evidence. Durable: the lease row's generation never goes back
    and its owner never changes without a higher generation. Polled: no two
    controllers answer "admitted" to polls that started within a second of each
    other; one such pair may straddle a handoff, a second pair from fresh polls
    may not. A poll result is counted once, however many records repeat it.
    """
    durable: list[str] = []
    polled: list[str] = []
    previous = None
    mismatch_run = 0
    owners_by_generation: dict[int, set[str]] = {}
    generations: list[int] = []
    counted: set[tuple] = set()
    overlaps = 0
    lease_readings_mismatched: set[float] = set()
    allowance_used = False
    for sample in ev.timeline:
        lease = sample.get("lease") or {}
        leaders = admitted(sample)
        controllers = sample.get("controllers") or {}
        if len(leaders) <= 1:
            allowance_used = False  # the handoff is over; the next one may straddle one pair again
        for i, first in enumerate(leaders):
            for second in leaders[i + 1:]:
                at_first, at_second = controllers[first].get("execution_at"), controllers[second].get("execution_at")
                key = (first, at_first, second, at_second)
                if at_first is None or at_second is None or key in counted or abs(at_first - at_second) > 1.0:
                    continue
                # Neither poll may have been counted in an earlier pair: each overlap needs two fresh answers.
                if any(k[0] == first and k[1] == at_first or k[2] == second and k[3] == at_second for k in counted):
                    continue
                counted.add(key)
                overlaps += 1
                # One straddling pair per handoff is expected; a second fresh pair before any
                # record shows a single leader again is not.
                if allowance_used:
                    polled.append(f"{sample['utc']}: {first} and {second} both answered as admitted leader, twice, to polls under 1 s apart")
                allowance_used = True
        if lease.get("present"):
            generation = lease["generation"]
            generations.append(generation)
            owners_by_generation.setdefault(generation, set()).add(lease["owner"])
            if previous is not None:
                if generation < previous["generation"]:
                    durable.append(f"{sample['utc']}: lease generation went backwards {previous['generation']} -> {generation}")
                if lease["owner"] != previous["owner"] and generation <= previous["generation"]:
                    durable.append(f"{sample['utc']}: lease owner changed without a higher generation ({generation})")
            previous = lease
            if leaders and lease["holder"] not in leaders and not ev.expect.get("identity_shared"):
                # Counted per distinct lease reading: one slow reading repeated in several records is one reading.
                if lease.get("at", sample["t"]) not in lease_readings_mismatched:
                    lease_readings_mismatched.add(lease.get("at", sample["t"]))
                    mismatch_run += 1
                    if mismatch_run == 3:
                        polled.append(f"{sample['utc']}: {leaders} admitted while the lease row names {lease['holder']}")
            else:
                mismatch_run = 0
    for generation, owners in owners_by_generation.items():
        if len(owners) > 1:
            durable.append(f"generation {generation} was held by {len(owners)} different owner tokens")
    if not ev.timeline:
        return verdict("I1", "Single leader", "INCONCLUSIVE", "no timeline")
    if not generations:
        return verdict("I1", "Single leader", "INCONCLUSIVE", "the lease row was never read")
    if ev.expect.get("leader_stable") and len(set(generations)) > 1:
        polled.append(f"leadership changed although this fault must not cost the leader its lease: generations {sorted(set(generations))}")
    problems = durable + polled
    return verdict("I1", "Single leader", "FAIL" if problems else "PASS", "; ".join(problems[:6]),
                   generations_seen=sorted(set(generations)), double_admitted_samples=overlaps, durable_problems=len(durable))


def i2_stale_generation(ev: Evidence) -> dict:
    if ev.expect.get("scaleout"):
        return _i2_scaleout_stale_generation(ev)
    problems: list[str] = []
    last: dict[str, int] = {}
    ahead_run: dict[str, int] = {}
    ahead_reading: dict[str, float | None] = {}
    owners: dict[int, str] = {}
    max_generator_generation = 0
    for sample in ev.timeline:
        lease = sample.get("lease") or {}
        if lease.get("present"):
            owners[lease["generation"]] = lease["owner"]
        for name, state in (sample.get("generators") or {}).items():
            generation = state.get("generation")
            if not isinstance(generation, int):
                continue
            max_generator_generation = max(max_generator_generation, generation)
            if generation < last.get(name, 0):
                problems.append(f"{sample['utc']}: {name} epoch went backwards {last[name]} -> {generation}")
            last[name] = generation
            if lease.get("present") and generation > lease["generation"]:
                if lease.get("at", sample["t"]) == ahead_reading.get(name):
                    continue  # the same lease reading again: not new evidence
                ahead_reading[name] = lease.get("at", sample["t"])
                ahead_run[name] = ahead_run.get(name, 0) + 1
                if ahead_run[name] == 3:
                    problems.append(f"{sample['utc']}: {name} epoch {generation} is ahead of lease generation {lease['generation']}")
            else:
                ahead_run[name] = 0
            known = owners.get(generation)
            if known and state.get("owner") and state["owner"] != known:
                problems.append(f"{sample['utc']}: {name} holds generation {generation} for {state['owner']}, the lease row had {known}")
    if not last:
        return verdict("I2", "Stale-generation rejection", "INCONCLUSIVE", "no generator epoch samples")
    return verdict("I2", "Stale-generation rejection", "FAIL" if problems else "PASS", "; ".join(sorted(set(problems))[:6]),
                   generator_generations=last, max_generator_generation=max_generator_generation)


def _scaleout_slot_leases(sample: dict) -> list[dict]:
    so = sample.get("scaleout") or {}
    rows = so.get("slot_leases")
    return rows if isinstance(rows, list) else []


def _infer_slot_from_leases(owner: str, slot_leases: dict[int, dict]) -> int | None:
    if not owner:
        return None
    for slot, row in slot_leases.items():
        if row.get("owner") == owner:
            return slot
    holder_matches: list[tuple[bool, int]] = []
    for slot, row in slot_leases.items():
        holder = row.get("holder")
        if holder and owner.startswith(holder + "/"):
            exp = row.get("expires_in")
            live = isinstance(exp, (int, float)) and exp > 0
            holder_matches.append((live, slot))
    if not holder_matches:
        return None
    live_slots = [slot for live, slot in holder_matches if live]
    if len(live_slots) == 1:
        return live_slots[0]
    if len(holder_matches) == 1:
        return holder_matches[0][1]
    return live_slots[0] if live_slots else holder_matches[0][1]


def _scaleout_disabled_to_slot0(sample: dict, slot_leases: dict[int, dict], owner: str) -> bool:
    """Return True when slot >= 1 has drained/expired and owner belongs to live slot 0."""
    if not owner:
        return False
    slot0 = slot_leases.get(0) or {}
    if slot0.get("owner") != owner:
        return False
    exp0 = slot0.get("expires_in")
    if isinstance(exp0, (int, float)) and exp0 <= 0:
        return False
    for s, row in slot_leases.items():
        if s >= 1:
            exp = row.get("expires_in")
            if isinstance(exp, (int, float)) and exp > 0:
                return False
    instances = (sample.get("scaleout") or {}).get("instances") or []
    return not any(isinstance(inst, dict) and (inst.get("slot") or 0) >= 1 for inst in instances)


def _i2_scaleout_stale_generation(ev: Evidence) -> dict:
    problems: list[str] = []
    last: dict[str, int] = {}
    owners_by_slot_gen: dict[tuple[int, int], str] = {}
    inferred_slot: dict[str, int] = dict(ev.expect.get("generator_slots") or {})
    allow_disable = bool(ev.expect.get("allow_scaleout_disable"))
    ahead_run: dict[str, int] = {}
    ahead_reading: dict[str, float | None] = {}
    max_generator_generation = 0
    for sample in ev.timeline:
        so = sample.get("scaleout") or {}
        slot_leases = {int(r["slot"]): r for r in _scaleout_slot_leases(sample) if isinstance(r, dict) and r.get("slot") is not None}
        for slot, row in slot_leases.items():
            gen = row.get("generation")
            owner = row.get("owner")
            if isinstance(gen, int) and owner:
                owners_by_slot_gen[(slot, gen)] = owner
        for name, state in (sample.get("generators") or {}).items():
            generation = state.get("generation")
            if not isinstance(generation, int):
                continue
            max_generator_generation = max(max_generator_generation, generation)
            if generation < last.get(name, 0):
                problems.append(f"{sample['utc']}: {name} epoch went backwards {last[name]} -> {generation}")
            last[name] = generation
            owner = state.get("owner") or ""
            gen_slot = inferred_slot.get(name)
            if gen_slot is None and owner:
                gen_slot = _infer_slot_from_leases(owner, slot_leases)
                if gen_slot is not None:
                    inferred_slot[name] = gen_slot
            elif gen_slot is not None and gen_slot >= 1 and allow_disable and _scaleout_disabled_to_slot0(sample, slot_leases, owner):
                gen_slot = 0
                inferred_slot[name] = 0
                ahead_run[name] = 0
            if gen_slot is None or gen_slot not in slot_leases:
                continue
            lease = slot_leases[gen_slot]
            if isinstance(lease.get("generation"), int) and generation > lease["generation"]:
                snap_at = so.get("at", sample["t"])
                if snap_at == ahead_reading.get(name):
                    continue
                ahead_reading[name] = snap_at
                ahead_run[name] = ahead_run.get(name, 0) + 1
                if ahead_run[name] == 3:
                    problems.append(f"{sample['utc']}: {name} (slot {gen_slot}) epoch {generation} is ahead of slot lease generation {lease['generation']}")
            else:
                ahead_run[name] = 0
            known = owners_by_slot_gen.get((gen_slot, generation))
            if known and owner and owner != known:
                problems.append(f"{sample['utc']}: {name} (slot {gen_slot}) holds generation {generation} for {owner}, slot lease had {known}")
    if not last:
        return verdict("I2", "Stale-generation rejection", "INCONCLUSIVE", "no generator epoch samples")
    return verdict("I2", "Stale-generation rejection", "FAIL" if problems else "PASS", "; ".join(sorted(set(problems))[:6]),
                   generator_generations=last, max_generator_generation=max_generator_generation, inferred_slots=inferred_slot)


def i3_follower_writes(ev: Evidence) -> dict:
    if ev.expect.get("scaleout"):
        return _i3_scaleout_internal_auth(ev)
    """A replica that is not the admitted leader must answer an execution write with 503.

    The write probe and the execution-readiness poll are separate requests, so
    a probe is only judged against real execution-readiness answers taken within
    FRESH seconds of it: excused if any of them says "admitted", ignored if the
    controller answered none of them (it is down or frozen), a violation otherwise.
    """
    history: dict[str, list[tuple[float, int]]] = {}
    for sample in ev.timeline:
        for name, c in (sample.get("controllers") or {}).items():
            if c.get("execution_at") is not None and c.get("execution") is not None:
                series = history.setdefault(name, [])
                if not series or series[-1][0] != c["execution_at"]:
                    series.append((c["execution_at"], c["execution"]))
    violations: list[str] = []
    seen: set[tuple[str, float]] = set()
    probes = 0
    for sample in ev.timeline:
        for name, c in (sample.get("controllers") or {}).items():
            probe, at = c.get("write_probe"), c.get("write_probe_at")
            if probe in (None, 0) or at is None or (name, at) in seen:
                continue
            seen.add((name, at))
            near = [status for when, status in history.get(name, []) if abs(when - at) <= FRESH and status]
            if not near or 200 in near:
                continue
            probes += 1
            if probe != 503:
                violations.append(f"{sample['utc']}: {name} (not admitted) answered an execution write with HTTP {probe}")
    if probes == 0:
        return verdict("I3", "Follower write rejection", "INCONCLUSIVE", "no follower probes recorded")
    return verdict("I3", "Follower write rejection", "FAIL" if violations else "PASS", "; ".join(violations[:6]),
                   follower_probes=probes, violations=len(violations))


def _i3_scaleout_internal_auth(ev: Evidence) -> dict:
    """In scale-out mode, client test writes forward 1 hop to Primary; internal peer
    command endpoints must still reject every unauthenticated external request (401/403)."""
    violations: list[str] = []
    probes = 0
    seen: set[tuple[str, float]] = set()
    legacy_controller = ev.expect.get("forbidden_slot0_controller")
    for sample in ev.timeline:
        for name, c in (sample.get("controllers") or {}).items():
            status = c.get("internal_probe")
            at = c.get("internal_probe_at")
            if status in (None, 0) or at is None or (name, at) in seen:
                continue
            seen.add((name, at))
            probes += 1
            allowed = (401, 403, 404, 405) if name == legacy_controller else (401, 403)
            if status not in allowed:
                violations.append(f"{sample['utc']}: {name} answered unauthenticated internal peer command with HTTP {status}")
    if probes == 0:
        return verdict("I3", "Internal peer auth enforcement", "INCONCLUSIVE", "no unauthenticated internal_probe samples recorded")
    return verdict("I3", "Internal peer auth enforcement", "FAIL" if violations else "PASS", "; ".join(violations[:6]),
                   probes=probes, violations=len(violations))


def load_numbers(ev: Evidence) -> dict:
    """Ground-truth load figures from the target's per-second counts."""
    series = ev.target_series()
    duration = float((ev.meta.get("load") or {}).get("duration") or 0)
    if not series or not ev.t0 or not duration:
        return {}
    loss = ev.mark_time("leader_loss") or ev.mark_time("fault_begin")
    terminal = ev.mark_time("terminal")
    start = int(ev.t0) + 12
    end = int(min(terminal or 1e18, ev.t0 + duration)) - 3
    totals = {second: sum(series.get(second, {}).values()) for second in range(int(ev.t0), int(ev.t0 + duration) + 30)}
    baseline_end = int(loss) - 2 if loss else start + 15
    baseline_window = [totals.get(s, 0) for s in range(start, max(baseline_end, start + 3))]
    staged = bool((ev.meta.get("load") or {}).get("stages"))
    if staged and loss:
        # A staged run is still ramping at the fault. Judge it from the fault on, against the
        # level it had reached just before: a controller-driven ramp may hold, it must not fall.
        baseline_window = [totals.get(s, 0) for s in range(int(loss) - 5, int(loss))]
        start = int(loss)
    baseline = statistics.median(baseline_window) if baseline_window else 0
    window = [(s, totals.get(s, 0)) for s in range(start, end + 1)]
    out = {"baseline_rps": baseline, "window_seconds": len(window), "totals": totals, "loss_t": loss}
    if window and baseline:
        near = freeze_seconds(ev)
        low = float(ev.expect.get("load_floor", 0.5)) * baseline
        out["low_seconds_near_freeze"] = sum(1 for sec, n in window if sec in near and n < low)
    if window and baseline:
        floor = float(ev.expect.get("load_floor", 0.5)) * baseline
        out["zero_seconds"] = sum(1 for _, n in window if n == 0)
        out["dip_seconds"] = sum(1 for _, n in window if n < floor)
        out["min_ratio"] = round(min(n for _, n in window) / baseline, 3)
        longest = current = 0
        for _, n in window:
            current = current + 1 if n < floor else 0
            longest = max(longest, current)
        out["longest_dip_seconds"] = longest
    if loss:
        stop = None
        for second in range(int(loss), int(ev.t0 + duration) + 25):
            if all(totals.get(second + k, 0) == 0 for k in range(5)):
                stop = second
                break
        out["stop_delay"] = round(stop - loss, 1) if stop is not None else None
    sources = {}
    for second in range(start, end + 1):
        for source, count in series.get(second, {}).items():
            sources.setdefault(source, []).append(count)
    out["sources"] = {source: len(counts) for source, counts in sources.items()}
    # Generators that were sending before the fault and are silent in the last 10 s of the window.
    before = {src for second in range(start, max(baseline_end, start + 3)) for src, n in series.get(second, {}).items() if n}
    after = {src for second in range(max(start, end - 9), end + 1) for src, n in series.get(second, {}).items() if n}
    out["sources_lost"] = sorted(before - after)
    tail = [totals.get(s, 0) for s in range(max(start, end - 14), end + 1)]
    out["tail_ratio"] = round(statistics.mean(tail) / baseline, 3) if tail and baseline else None
    return out


# How long after the leader-loss mark the last progress may be for a gap that runs
# into the end of the run to count as the failover gap (observer sampling lag).
# Limit: a holder that keeps advancing its view more than this long after the mark
# (a graceful term with a long grace, or a database cut it serves through) ends a
# trailing gap that is not counted, so I7 under-measures it. No S scenario does this.
UNOBSERVED_TAIL_SLACK_SECONDS = 5.0


def unobserved_window(ev: Evidence) -> float | None:
    """Longest stretch during the run in which no controller's view of it advanced."""
    duration = float((ev.meta.get("load") or {}).get("duration") or 0)
    if not ev.t0 or not duration:
        return None
    terminal = ev.mark_time("terminal") or (ev.t0 + duration)
    loss = ev.mark_time("leader_loss")
    last_seen: dict[str, object] = {}
    last_progress = None
    last_sample = None
    tail_end = None
    longest = 0.0
    for sample in ev.timeline:
        t = sample["t"]
        if t < ev.t0 + 10 or t > terminal:
            continue
        last_sample = t
        progressed = False
        left_running = False
        for name, view in (sample.get("tests") or {}).items():
            stamp = (view.get("run_total_requests"), view.get("live_timestamp"))
            if view.get("http") == 200 and view.get("status") in ("RUNNING", "PAUSED") and stamp != (None, None) and stamp != last_seen.get(name):
                progressed = True
            if view.get("http") == 200 and view.get("status") and view.get("status") not in ("RUNNING", "PAUSED"):
                left_running = True
            last_seen[name] = stamp
        if progressed:
            if last_progress is not None:
                longest = max(longest, t - last_progress)
            last_progress = t
            tail_end = None
        elif left_running and last_progress is not None and tail_end is None:
            tail_end = t
    # A gap that began at the leader loss and ran into the end of the run counts
    # too: an adopted run whose load finished during the gap goes terminal without
    # advancing again. A run's ordinary wind-down (STOPPING, frozen final metrics)
    # does not start at the fault, so it is not counted.
    if last_progress is not None and loss is not None and last_progress <= loss + UNOBSERVED_TAIL_SLACK_SECONDS:
        end = tail_end if tail_end is not None else last_sample
        if end is not None:
            longest = max(longest, end - last_progress)
    return round(longest, 1) if last_progress is not None else None


def load_continuous(ev: Evidence, numbers: dict) -> bool:
    """The I4 rule: no empty second, no five-second dip, no generator lost, and the load back where required."""
    lost = [] if ev.expect.get("sources_may_change") else numbers["sources_lost"]
    recovered = not ev.expect.get("load_recovers") or (numbers.get("tail_ratio") or 0) >= 0.9
    return numbers["zero_seconds"] == 0 and numbers["longest_dip_seconds"] < 5 and not lost and recovered


def i4_i5_load(ev: Evidence) -> list[dict]:
    mode = ev.expect.get("load")
    numbers = load_numbers(ev)
    public = {k: v for k, v in numbers.items() if k not in ("totals",)}
    out = []
    if mode == "continuous":
        if not numbers or "zero_seconds" not in numbers:
            out.append(verdict("I4", "Load continuity", "INCONCLUSIVE", "no target series or no baseline load"))
        else:
            lost = [] if ev.expect.get("sources_may_change") else numbers["sources_lost"]
            recovered = not ev.expect.get("load_recovers") or (numbers.get("tail_ratio") or 0) >= 0.9
            ok = load_continuous(ev, numbers)
            out.append(verdict("I4", "Load continuity", "PASS" if ok else "FAIL",
                               f"{numbers['zero_seconds']} zero-load seconds; lowest second was {numbers['min_ratio']:.0%} of baseline; "
                               f"longest stretch below the floor {numbers['longest_dip_seconds']} s"
                               + (f"; generators that stopped sending: {', '.join(lost)}" if lost else "")
                               + ("" if recovered else f"; load ended at {numbers.get('tail_ratio')} of baseline, the lost generator's share was not moved"),
                               unobserved_seconds=unobserved_window(ev), **public))
    else:
        out.append(verdict("I4", "Load continuity", "NA", "load is not expected to continue in this scenario"))
    if mode == "stops":
        if not numbers or numbers.get("loss_t") is None:
            out.append(verdict("I5", "Load stop", "INCONCLUSIVE", "no leader-loss mark or no target series"))
        else:
            delay = numbers.get("stop_delay")
            bound = float(ev.expect.get("stop_bound", LEASE_TTL + STOP_TOLERANCE))
            fence = generator_fence_events(ev)
            ok = delay is not None and delay <= bound
            out.append(verdict("I5", "Load stop", "PASS" if ok else "FAIL",
                               f"target load reached zero {delay} s after leader loss (bound {bound} s); "
                               f"generator stop events logged: {sum(fence.values())}", fence_events=fence, **public))
    else:
        out.append(verdict("I5", "Load stop", "NA", "load is not expected to stop in this scenario"))
    return out


def generator_fence_events(ev: Evidence) -> dict[str, int]:
    names = ("generator_execution_epoch_expired", "generator_test_execution_lease_expired", "generator_run_supervision_expired",
             "generator_run_adoption_timeout", "generator_runs_orphaned")
    counts = {name: 0 for name in names}
    if ev.logs.exists():
        for path in ev.logs.glob("generator-*.log"):
            text = path.read_text(encoding="utf-8", errors="replace")
            for name in names:
                counts[name] += text.count(name)
    return counts


def parse_report(text: str) -> dict[tuple[str, str, str], str]:
    rows: dict[tuple[str, str, str], str] = {}
    if not text or text.startswith("HTTP "):
        return rows
    for row in csv.reader(io.StringIO(text)):
        if len(row) >= 4 and row[0] != "section":
            rows[(row[0], row[1], row[2])] = row[3]
    return rows


# Completeness deductions, as pkg/api/archive_report.go (buildRunArchiveCompletenessScoreFromCounts) and
# archive_source_coverage.go make them. Each finding is exported twice in the report CSV: as a
# "findings" row titled "Evidence coverage: <dimension label>" with the message as its observed text,
# and as "completeness_finding,<dimension>,..." rows (keyed by dimension, so two findings of one
# dimension collapse there). Penalties are not exported; they are matched by message here.
COVERAGE_TITLE_PREFIX = "Evidence coverage: "
RUN_ERROR_FINDING_PREFIX = "The run ended with an error, so its evidence may stop short"
RUN_ERROR_PENALTY = 25.0
# Deductions inherent to a run that failover cut short, that are not a data-loss signal:
# - every known generator source was collected, on a best-effort basis (collection after a takeover
#   cannot require sources the new leader never placed; a source that was not collected is a
#   different, critical finding);
# - a script's values that run-evidence redaction could not cover (penalty 0: hidden, not lost).
FAILOVER_INHERENT_DEDUCTIONS = (
    ("generator sources", "generator_sources", re.compile(r"All \d+ known generator archive sources were collected on a best-effort basis"), 10.0),
    ("redaction", "redaction", re.compile(r"Run-evidence redaction of script values was not applied"), 0.0),
)


def coverage_findings(report: dict[tuple[str, str, str], str]) -> list[tuple[str, str]]:
    """The report's completeness findings as (dimension label, message), from its findings rows."""
    out = []
    for (section, key, metric), title in sorted(report.items()):
        if section == "findings" and metric == "title" and title.startswith(COVERAGE_TITLE_PREFIX):
            out.append((title[len(COVERAGE_TITLE_PREFIX):], report.get(("findings", key, "observed"), "")))
    return out


def run_error_explains_incomplete(status: str | None, report: dict[tuple[str, str, str], str]) -> bool:
    """An archive of a run that failover ended in error may score "incomplete".

    The run error alone deducts 25 (75 is needs_review), so "incomplete" always means another
    deduction. It is accepted only when the run did end FAILED or ABORTED, the report names the run
    error, every other deduction is one inherent to a cut-short run (FAILOVER_INHERENT_DEDUCTIONS),
    and the score is exactly 100 less those deductions: an unlisted deduction (a truncated or missing
    interval archive, a source not collected, dropped telemetry, a missing output) fails it.
    """
    if status not in ("FAILED", "ABORTED"):
        return False
    try:
        score = float(report.get(("overview", "", "completeness_score_pct"), "nan"))
    except ValueError:
        return False
    allowed_dimensions = {"archive_writer"} | {dimension for _, dimension, _, _ in FAILOVER_INHERENT_DEDUCTIONS}
    if any(section == "completeness_finding" and key not in allowed_dimensions for (section, key, _metric) in report):
        return False
    run_errors = 0
    deducted = 0.0
    for label, message in coverage_findings(report):
        if label == "run error" and message.startswith(RUN_ERROR_FINDING_PREFIX):
            run_errors += 1
            deducted += RUN_ERROR_PENALTY
            continue
        for allowed_label, _dimension, pattern, penalty in FAILOVER_INHERENT_DEDUCTIONS:
            if label == allowed_label and pattern.match(message):
                deducted += penalty
                break
        else:
            return False
    return run_errors == 1 and abs(score + deducted - 100.0) < 0.01


def i6_result_fidelity(ev: Evidence) -> dict:
    if not ev.expect.get("terminal") or "I6" in ev.expect.get("skip", []):
        return verdict("I6", "Result fidelity", "NA", "no archive expected")
    # Each report is judged by its own run's final status.
    reports: list[tuple[str, str | None, dict[tuple[str, str, str], str]]] = []
    if primary_report := parse_report(ev.report_csv):
        reports.append(("watched", ev.final_status(), primary_report))
    for tid, csv_text in sorted(ev.extra_reports.items()):
        if parsed := parse_report(csv_text):
            reports.append((tid[:8], ev.run_status(tid), parsed))
    if not reports:
        return verdict("I6", "Result fidelity", "INCONCLUSIVE" if ev.final_status() in ("COMPLETE", "COMPLETED") else "NA",
                       "no archive report was available")
    series = ev.target_series()
    received = sum(sum(c.values()) for c in series.values())
    archived = 0
    bad_completeness: list[str] = []
    completeness = ""
    score = ""
    first_report = reports[0][2]
    for label, run_status, report in reports:
        try:
            archived += int(float(report.get(("metric_populations", "action", "count"), "nan")))
        except ValueError:
            return verdict("I6", "Result fidelity", "INCONCLUSIVE", f"archive report ({label}) has no action count")
        comp = report.get(("overview", "", "completeness_status"), "")
        if not completeness:
            completeness = comp
            score = report.get(("overview", "", "completeness_score_pct"), "")
        if comp not in ("complete", "needs_review") and not (comp == "incomplete" and run_error_explains_incomplete(run_status, report)):
            # A report whose run's own status is unknown cannot be excused by a run error.
            bad_completeness.append(f"{label}={comp or 'unstated'}" + ("" if run_status else " (run status unknown)"))
    delta = round(100.0 * (archived - received) / received, 3) if received else None
    ok = delta is not None and abs(delta) <= ARCHIVE_TOLERANCE_PCT and not bad_completeness
    detail = f"archive counts {archived} requests, the target received {received} ({delta}%); completeness {completeness or 'unstated'} {score}"
    if bad_completeness:
        detail += "; invalid completeness_status: " + ", ".join(bad_completeness)
    return verdict("I6", "Result fidelity", "PASS" if ok else "FAIL",
                   detail,
                   archive_requests=archived, target_requests=received, delta_pct=delta, completeness_status=completeness,
                   completeness_score=score, reports_counted=len(reports),
                   p95_ms=first_report.get(("metric_populations", "action", "p95_ms")),
                   errors=first_report.get(("metric_populations", "action", "errors")))


def observed_takeover(ev: Evidence) -> dict:
    """Seconds from the leader-loss mark to the successor holding the lease and to it being admitted.

    Each figure uses the time its own reading was taken (the lease stream's
    arrival time, the execution-readiness poll's start), not the record's.
    """
    loss = ev.mark_time("leader_loss")
    if loss is None:
        return {}
    mark0 = ev.marks("leader_loss")[0]
    lost = mark0.get("controller")
    watched_slot = ev.expect.get("watched_slot")
    if not isinstance(watched_slot, int):
        watched_slot = mark0.get("slot")
    out: dict = {"lost_leader": lost}
    worker_slot = bool(ev.expect.get("scaleout") and isinstance(watched_slot, int) and watched_slot >= 1)
    for sample in ev.timeline:
        if sample["t"] < loss:
            continue
        if worker_slot:
            so = sample.get("scaleout") or {}
            snap_at = float(so.get("at") or sample["t"])
            for row in _scaleout_slot_leases(sample):
                if (isinstance(row, dict) and row.get("slot") == watched_slot and float(row.get("expires_in") or 0) > 0
                        and "lease_takeover_seconds" not in out and row.get("holder") != lost
                        and not ev.expect.get("identity_shared") and snap_at >= loss):
                    out["lease_takeover_seconds"] = max(0.0, round(snap_at - loss, 1))
                    out["successor"] = row.get("holder")
                    break
            if "takeover_seconds" not in out:
                for inst in (so.get("instances") or []):
                    if not isinstance(inst, dict) or inst.get("slot") != watched_slot:
                        continue
                    inst_id = str(inst.get("id") or "")
                    holder = inst_id.split("/", 1)[0]
                    if holder and holder != lost and inst.get("state") in ("accepting", "saturated"):
                        out["takeover_seconds"] = max(0.0, round(sample["t"] - loss, 1))
                        out["admitted_successor"] = holder
                        break
        else:
            lease = sample.get("lease") or {}
            lease_at = float(lease.get("at") or sample["t"])
            if ("lease_takeover_seconds" not in out and lease.get("present") and lease.get("holder") != lost
                    and not ev.expect.get("identity_shared") and lease_at >= loss):
                out["lease_takeover_seconds"] = max(0.0, round(lease_at - loss, 1))
                out["successor"] = lease.get("holder")
            others = [name for name in admitted(sample) if name != lost]
            if others and "takeover_seconds" not in out:
                at = (sample["controllers"][others[0]].get("execution_at")) or sample["t"]
                if at >= loss:
                    out["takeover_seconds"] = max(0.0, round(at - loss, 1))
                    out["admitted_successor"] = others[0]
        if "takeover_seconds" in out and ("lease_takeover_seconds" in out or ev.expect.get("identity_shared")
                                          or sample["t"] - loss > out["takeover_seconds"] + 5):
            break
    return out


def i7_report_truth(ev: Evidence) -> dict:
    if not ev.expect.get("leader_loss") or (ev.expect.get("load") != "continuous" and not ev.expect.get("expect_failover_report")):
        return verdict("I7", "Report truthfulness", "NA", "no adopted failover expected")
    if not ev.final_test.get("status"):
        return verdict("I7", "Report truthfulness", "INCONCLUSIVE", "no controller returned the run's record at collection")
    continuity = ev.final_test.get("continuity") or {}
    failovers = continuity.get("failovers") or []
    report = parse_report(ev.report_csv)
    section = [key for key in report if "failover" in key[0].lower()]
    if not failovers:
        return verdict("I7", "Report truthfulness", "FAIL", "the run survived a leader loss but its record lists no failover",
                       continuity=continuity)
    problems = []
    watched_slot = ev.expect.get("watched_slot")
    if watched_slot is None and ev.expect.get("scaleout"):
        watched_slot = ev.final_test.get("execution_slot")
    if ev.expect.get("scaleout") and isinstance(watched_slot, int) and watched_slot >= 1:
        slot_gens = [
            int(r["generation"])
            for s in ev.timeline
            for r in _scaleout_slot_leases(s)
            if isinstance(r, dict) and r.get("slot") == watched_slot and isinstance(r.get("generation"), int)
        ]
        final_generation = max(slot_gens) if slot_gens else 0
    else:
        final_generation = max((s.get("lease") or {}).get("generation", 0) for s in ev.timeline) if ev.timeline else 0
    expected = int(ev.expect.get("failovers_min", 1))
    if len(failovers) < expected:
        problems.append(f"{len(failovers)} failovers recorded, at least {expected} happened")
    last = failovers[-1]
    if ev.expect.get("stable_after_failover", True) and last.get("generation") != final_generation:
        problems.append(f"record says generation {last.get('generation')}, the lease row ended at {final_generation}")
    unobserved = unobserved_window(ev)
    gap = last.get("gap_seconds")
    if len(failovers) == 1 and unobserved is not None:
        if not isinstance(gap, (int, float)) or not last.get("last_observed_at"):
            problems.append(f"record gives no unobserved gap, observers saw {unobserved:.0f} s without progress")
        elif (ev.mark_time("leader_loss") or 0) >= ev.t0 + 10 and abs(gap - unobserved) > 10:
            problems.append(f"record says a {gap:.0f} s gap, observers saw {unobserved:.0f} s without progress")
    if report and not section:
        problems.append("archive report has no controller-failover section")
    failover_slots = ev.expect.get("failover_slots")
    if isinstance(failover_slots, list):
        all_recs = [ev.final_test, *ev.extra_tests]
        for expected_slot in failover_slots:
            matched = [rec for rec in all_recs if isinstance(rec, dict) and rec.get("execution_slot") == expected_slot]
            if not matched:
                problems.append(f"missing test record for failover slot {expected_slot}")
                continue
            for rec in matched:
                rec_failovers = ((rec.get("continuity") or {}).get("failovers")) or []
                if not rec_failovers:
                    problems.append(f"slot {expected_slot} test {str(rec.get('id',''))[:8]} recorded zero failovers")
                tid = str(rec.get("id") or "")
                if tid and tid in ev.extra_reports:
                    extra_rep = parse_report(ev.extra_reports[tid])
                    if extra_rep and not [k for k in extra_rep if "failover" in k[0].lower()]:
                        problems.append(f"slot {expected_slot} archive report missing controller-failover section")
    return verdict("I7", "Report truthfulness", "FAIL" if problems else "PASS", "; ".join(problems),
                   failovers=failovers, observed_unobserved_seconds=unobserved, final_lease_generation=final_generation,
                   report_failover_rows=len(section))


def i8_side_effects(ev: Evidence) -> dict:
    wanted = ev.expect.get("sinks")
    # A subscription hears only the events it names: where the scenario allows more than one final
    # status, the expected calls can depend on which one the run reached.
    by_status = ev.expect.get("sinks_by_status") or {}
    if ev.final_status() in by_status:
        wanted = by_status[ev.final_status()]
    counts: dict[str, int] = {}
    for call in ev.sinks:
        counts[call.get("sink", "other")] = counts.get(call.get("sink", "other"), 0) + 1
    if not wanted:
        return verdict("I8", "Exactly-once side effects", "NA", "no side-effect expectation in this scenario", sink_calls=counts)
    if not ev.sinks_collected:
        return verdict("I8", "Exactly-once side effects", "INCONCLUSIVE", "the sink journal was not collected")
    problems = [f"{sink}: {counts.get(sink, 0)} calls, expected {n}" for sink, n in wanted.items() if counts.get(sink, 0) != n]
    return verdict("I8", "Exactly-once side effects", "FAIL" if problems else "PASS", "; ".join(problems), sink_calls=counts)


def i9_hygiene(ev: Evidence) -> dict:
    db = ev.database
    if not db or isinstance(db.get("tests"), dict):
        return verdict("I9", "Resource hygiene", "INCONCLUSIVE", "no database snapshot")
    problems = []
    stuck = [row for row in db.get("tests", []) if len(row) >= 2 and row[1] not in TERMINAL and row[1] not in ev.expect.get("allowed_open_statuses", ["CREATED", "READY", "PENDING", "QUEUED", "SCHEDULED"])]
    if stuck and (ev.expect.get("terminal") or ev.expect.get("runs_must_end")):
        problems.append("runs left open: " + ", ".join(f"{row[0][:8]}={row[1]}" for row in stuck))
    counts = {}
    # archive_finalization_jobs is reported, not judged: a pending job is retried once a minute.
    for table in ("pod_capacity_reservations", "test_quota_reservations", "replay_session_leases", "deployment_leases", "archive_finalization_jobs"):
        rows = db.get(table)
        try:
            counts[table] = int(rows[0][0])
        except (TypeError, IndexError, ValueError, KeyError):
            continue
        if counts[table] and table != "archive_finalization_jobs" and table not in ev.expect.get("allowed_leftovers", []):
            problems.append(f"{table} still has {counts[table]} rows")
    # Reported, not judged: every continue-policy run keeps its checkpoint after it ends
    # (audit finding HA-16), so failing on it here would only mask the other checks.
    checkpoints = [row[0][:8] for row in db.get("tests", []) if len(row) >= 4 and row[1] in TERMINAL and row[3] not in ("0", "")]
    return verdict("I9", "Resource hygiene", "FAIL" if problems else "PASS", "; ".join(problems), leftovers=counts,
                   terminal_runs_holding_a_checkpoint=len(checkpoints),
                   test_statuses=[row[1] for row in db.get("tests", []) if len(row) >= 2])


def i10_routing(ev: Evidence) -> dict:
    if not ev.timeline:
        return verdict("I10", "Routing", "INCONCLUSIVE", "no timeline")
    problems = []
    slowest = 0.0
    pending_since = None
    wrong_run = 0
    for sample in ev.timeline:
        leaders = admitted(sample)
        edge = sample.get("edge") or {}
        served = edge.get("served_by") if edge.get("status") == 200 else None
        if len(leaders) == 1:
            if served == leaders[0]:
                if pending_since is not None:
                    slowest = max(slowest, sample["t"] - pending_since)
                pending_since = None
            elif pending_since is None:
                pending_since = sample["t"]
            elif sample["t"] - pending_since > ROUTING_BOUND:
                problems.append(f"{sample['utc']}: edge has not reached leader {leaders[0]} for {sample['t'] - pending_since:.0f} s (serving {served})")
                pending_since = sample["t"]
        else:
            pending_since = None
        answer = ((sample.get("controllers") or {}).get(served) or {}) if served else {}
        # Only a controller that itself answered "not the leader" counts. A probe that got no
        # answer (the observer's own request failed) says nothing about who is admitted.
        refused = isinstance(answer.get("execution"), int) and answer["execution"] >= 400 and fresh(sample, answer, "execution")
        if served and served not in leaders and refused:
            wrong_run += 1
            if wrong_run == 3:
                problems.append(f"{sample['utc']}: leader-only route served by {served}, which is not admitted")
        else:
            wrong_run = 0
    return verdict("I10", "Routing", "FAIL" if problems else "PASS", "; ".join(problems[:5]), slowest_follow_seconds=round(slowest, 1))


def outage_windows(ev: Evidence, service: str) -> list[tuple[float, float]]:
    windows = []
    begin = None
    for event in ev.events:
        if event.get("kind") != "fault" or event.get("service") != service:
            continue
        if event.get("fault") in ("kill", "term", "pause") and begin is None:
            begin = event["t"]
        elif event.get("fault") in ("start", "restart", "unpause") and begin is not None:
            windows.append((begin, event["t"]))
            begin = None
    if begin is not None and ev.timeline:
        windows.append((begin, ev.timeline[-1]["t"]))
    return windows


def i11_health(ev: Evidence) -> dict:
    if not ev.timeline:
        return verdict("I11", "Health semantics", "INCONCLUSIVE", "no timeline")
    touched = ev.touched_controllers()
    problems = []
    restarts = {}
    longest_unhealthy: dict[str, float] = {}
    run_start: dict[str, float | None] = {}
    seen_containers: set[str] = set()
    for sample in ev.timeline:
        containers = sample.get("containers") or {}
        for name, state in containers.items():
            if name.startswith("controller-"):
                seen_containers.add(name)
                restarts[name] = max(restarts.get(name, 0), state.get("restarts", 0))
        for name, c in (sample.get("controllers") or {}).items():
            if c.get("health") == 200:
                seen_containers.add(name)
            if name in touched or name not in seen_containers:
                continue
            if c.get("health") is None:
                continue  # no liveness poll has finished yet
            if c.get("health") != 200:
                run_start.setdefault(name, sample["t"])
                if run_start[name] is None:
                    run_start[name] = sample["t"]
                longest_unhealthy[name] = max(longest_unhealthy.get(name, 0), sample["t"] - run_start[name] + 1)
            else:
                run_start[name] = None
    for name, seconds in longest_unhealthy.items():
        if seconds >= 10:  # shorter blips are reported in the metrics, not failed
            problems.append(f"{name} failed its liveness probe for {seconds:.0f} s without being a fault target"
                            + (" (a kubelet would restart it: 3 failures at 20 s)" if seconds >= 60 else ""))
    allowed = set(ev.expect.get("restarts_allowed", []))
    for name, count in restarts.items():
        if count and name not in allowed:
            problems.append(f"{name} restarted {count} time(s)")
    readiness: dict[str, dict] = {}
    for service in ("postgres", "redis"):
        for begin, end in outage_windows(ev, service):
            seen = total = 0
            for sample in ev.timeline:
                if begin + (15 if service == "postgres" else 3) <= sample["t"] <= end:
                    for name, c in (sample.get("controllers") or {}).items():
                        if name in touched or c.get("readiness") in (None, 0):
                            continue
                        total += 1
                        seen += 1 if c.get("readiness") == 503 else 0
            if total:
                readiness[service] = {"seconds": round(end - begin, 1), "not_ready_fraction": round(seen / total, 3), "samples": total}
                if service == "postgres" and total >= 15 and seen / total < 0.9:
                    problems.append(f"readiness was 503 in only {seen / total:.0%} of samples during the PostgreSQL outage")
                # Redis is not on the lease path: a scenario may require the controllers to stay ready without it.
                if service == "redis" and ev.expect.get("ready_without_redis") and total >= 15 and seen / total > 0.1:
                    problems.append(f"readiness was 503 in {seen / total:.0%} of samples during a Redis-only outage, "
                                    "although the lease store was healthy and the run went on")
    return verdict("I11", "Health semantics", "FAIL" if problems else "PASS", "; ".join(problems), controller_restarts=restarts,
                   readiness_during_outage=readiness, longest_unhealthy_seconds=longest_unhealthy)


# The two log lines with which a leader ends its own term to rebind generators whose epoch lapsed
# (HA-20): an idle release followed by its own reacquisition, or an in-place rotation. Either takes
# the lease one generation higher under a new owner token of the same replica.
OWN_TERM_ROTATION_MESSAGES = {
    "idle execution generation released to recover expired generators": "generation",
    "execution generation rotated to rebind generators whose epoch lapsed": "previous_generation",
}


_ISO_FRACTION = re.compile(r"\.(\d+)")


def _isoformat_for_python(text: str) -> str:
    """An RFC 3339 time as every supported Python's fromisoformat reads it: "Z" as +00:00 and the
    fraction as exactly 6 digits (Go and docker write 9; Python before 3.11 reads only 3 or 6)."""
    text = text.replace("Z", "+00:00")
    return _ISO_FRACTION.sub(lambda m: "." + m.group(1)[:6].ljust(6, "0"), text, count=1)


def log_record_time(record: dict, line: str) -> float | None:
    """Epoch seconds of a JSON log record: its own "time", else the docker timestamp prefixing the line."""
    for text in (record.get("time"), line.split(" ", 1)[0]):
        if not isinstance(text, str) or not text:
            continue
        try:
            return datetime.fromisoformat(_isoformat_for_python(text)).timestamp()
        except ValueError:
            continue
    return None


def own_term_rotations(ev: Evidence, holder: str) -> list[tuple[int, float]]:
    """The generations `holder` logged ending itself to rebind lapsed generators, with when it did.

    A line whose time cannot be read is left out: it could not be placed against the timeline."""
    path = ev.logs / f"{holder}.log"
    ended: list[tuple[int, float]] = []
    if not path.exists():
        return ended
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        if not any(message in line for message in OWN_TERM_ROTATION_MESSAGES):
            continue
        start = line.find("{")
        try:
            record = json.loads(line[start:]) if start >= 0 else {}
        except ValueError:
            continue
        key = OWN_TERM_ROTATION_MESSAGES.get(record.get("msg", ""))
        at = log_record_time(record, line)
        if key and isinstance(record.get(key), int) and at is not None:
            ended.append((record[key], at))
    return ended


# Slack on both ends of a rotation log line's window: the controller's log clock and the
# observer's sampling clock are different clocks, and a reading is taken some time after the
# change it shows. The observer's typical (median) measured clock offset widens it when that is
# larger, up to ROTATION_LOG_TOLERANCE_CAP: one wild reading must not open the window wide.
ROTATION_LOG_TOLERANCE = 2.0
ROTATION_LOG_TOLERANCE_CAP = 5.0

# Own-term rotations I12 accepts after the settle mark by default: one per heal of a cut.
OWN_TERM_ROTATIONS_ALLOWED = 1


def rotation_log_tolerance(ev: Evidence) -> float:
    offsets = [abs(v) for s in ev.timeline for v in ((s.get("lease") or {}).get("clock_offset"), (s.get("target") or {}).get("clock_offset"))
               if isinstance(v, (int, float))]
    if not offsets:
        return ROTATION_LOG_TOLERANCE
    return max(ROTATION_LOG_TOLERANCE, min(ROTATION_LOG_TOLERANCE_CAP, statistics.median(offsets)))


def first_reading_of_term(ev: Evidence, holder: str | None, generation: int | None) -> float | None:
    """When the timeline first shows ``holder`` holding lease ``generation`` (any phase of the rep)."""
    if not holder or generation is None:
        return None
    for sample in ev.timeline:
        lease = sample.get("lease") or {}
        if lease.get("present") and lease.get("holder") == holder and lease.get("generation") == generation:
            return sample["t"]
    return None


def i12_convergence(ev: Evidence) -> dict:
    settle = ev.mark_time("settle_begin", last=True)
    if settle is None or not ev.timeline:
        return verdict("I12", "Convergence", "INCONCLUSIVE", "the repetition did not reach its settle phase")
    bound = float(ev.expect.get("convergence_bound", 90))
    converged_at = None
    leader_after = None
    changes = 0
    rotations = 0
    generation_after = None
    holder_after = None
    rotated_by: dict[str, list[tuple[int, float]]] = {}  # read once per holder
    tolerance = rotation_log_tolerance(ev)
    for sample in ev.timeline:
        if sample["t"] < settle:
            continue
        leaders = admitted(sample)
        lease = sample.get("lease") or {}
        if converged_at is None:
            if len(leaders) == 1:
                converged_at = sample["t"]
                leader_after = leaders[0]
                if lease.get("present") and (lease.get("holder") == leader_after or ev.expect.get("identity_shared")):
                    generation_after = lease["generation"]  # otherwise taken from the first reading that names this leader
                    holder_after = lease.get("holder")
            continue
        if len(leaders) == 1 and leaders[0] != leader_after:
            changes += 1
            leader_after = leaders[0]
        if lease.get("present") and generation_after is None:
            if lease.get("holder") == leader_after or ev.expect.get("identity_shared"):
                generation_after = lease["generation"]  # the first reading that names the converged leader
                holder_after = lease.get("holder")
        elif lease.get("present") and lease["generation"] != generation_after:
            # The leader ending its own term to rebind generators whose epoch lapsed while they were cut
            # off (HA-20) is recovery, not a change of leadership: the same replica holds the next
            # generation, and its log names the generation it ended. Anything else is a change.
            # The log line must fall inside the ended term: after the first reading that shows this
            # replica holding that generation and before the reading that shows the next one. A line
            # from another term (or another slot's counter) cannot excuse this change. The release
            # may be logged a moment before the settle mark, since it reacts to the heal itself.
            # Both ends allow rotation_log_tolerance for the clocks involved.
            holder = lease.get("holder")
            if holder and holder not in rotated_by:
                rotated_by[holder] = own_term_rotations(ev, holder)
            term_began = first_reading_of_term(ev, holder, generation_after)
            if holder and holder == holder_after and lease["generation"] == generation_after + 1 and term_began is not None and \
                    any(generation == generation_after and term_began - tolerance <= at <= sample["t"] + tolerance
                        for generation, at in rotated_by[holder]):
                rotations += 1
            else:
                changes += 1
            generation_after = lease["generation"]
            holder_after = holder
    if converged_at is None:
        return verdict("I12", "Convergence", "FAIL", "no single admitted leader after every fault was healed")
    took = round(converged_at - settle, 1)
    watched = round(ev.timeline[-1]["t"] - converged_at, 1)
    problems = []
    if took > bound:
        problems.append(f"took {took} s to return to one admitted leader (bound {bound} s)")
    if changes:
        problems.append(f"leadership changed {changes} time(s) in the {watched} s watched after convergence")
    # One own-term rotation rebinds the generators the heal left lapsed; the term it starts holds
    # them. Another one after it means the rebind did not hold (a rotation loop), unless the
    # scenario expects more (expect own_term_rotations_allowed).
    allowed_rotations = int(ev.expect.get("own_term_rotations_allowed", OWN_TERM_ROTATIONS_ALLOWED))
    if rotations > allowed_rotations:
        problems.append(f"the leader ended its own term {rotations} times in the {watched} s watched after convergence "
                        f"(allowed {allowed_rotations}): the generator rebind did not hold")
    # A fault confined to one replica may cost that replica the lease. A replica the fault never
    # touched must keep a lease it holds: losing it to another replica means the fault spread.
    generations = [s["lease"]["generation"] for s in ev.timeline if (s.get("lease") or {}).get("present")]
    terms = max(generations) - min(generations) + 1 if generations else 0
    if ev.expect.get("healthy_keeps_lease"):
        touched = ev.touched_controllers()
        held: list[tuple[int, str]] = []
        for sample in ev.timeline:
            lease = sample.get("lease") or {}
            if lease.get("present") and lease.get("holder") and (not held or held[-1][0] != lease["generation"]):
                held.append((lease["generation"], lease["holder"]))
        # The generation rises only when a new owner token takes the row, and a token is minted only
        # by a replica that is not leading: any change under an untouched holder is a lost term,
        # even if the same replica gets the lease back.
        for (generation, holder), (next_generation, successor) in zip(held, held[1:]):
            if holder in touched and next_generation - generation > 1:
                problems.append(f"generation(s) between {generation} and {next_generation} were never sampled; "
                                "whether a healthy replica held and lost the lease in between cannot be told")
            if holder not in touched:
                unseen = f" (generation{'s' if next_generation - generation > 2 else ''} in between not sampled)" if next_generation - generation > 1 else ""
                problems.append(f"{holder}, which the fault never touched, lost the lease it held at generation {generation}; "
                                f"generation {next_generation} was held by {successor}{unseen}")
    return verdict("I12", "Convergence", "FAIL" if problems else "PASS", "; ".join(problems), convergence_seconds=took,
                   quiet_seconds_watched=watched, leadership_changes_after=changes, own_term_rotations_after=rotations,
                   lease_terms=terms)


def i13_leader_metrics(ev: Evidence) -> dict:
    if ev.expect.get("scaleout"):
        return _i13_scaleout_metrics(ev)
    stale: list[str] = []
    seen = 0
    stale_run: dict[str, int] = {}
    for sample in ev.timeline:
        metrics = sample.get("metrics")
        if not metrics:
            continue
        leaders = admitted(sample)
        for name, view in metrics.items():
            series = [key for key in (view.get("series") or {}) if key.startswith("apexload_fleet_autoscaling")]
            if series:
                seen += 1
            if series and name not in leaders:
                stale_run[name] = stale_run.get(name, 0) + 1
                if stale_run[name] == 2:
                    stale.append(f"{sample['utc']}: {name} still exports fleet demand while not admitted")
            else:
                stale_run[name] = 0
    if not seen:
        return verdict("I13", "Leader metrics", "NA", "no fleet demand series were exported in this repetition")
    return verdict("I13", "Leader metrics", "FAIL" if stale else "PASS", "; ".join(stale[:5]), demand_samples=seen)


def _metric_label(series_key: str, label: str) -> str:
    prefix = f'{label}="'
    idx = series_key.find(prefix)
    if idx < 0:
        return ""
    rest = series_key[idx + len(prefix):]
    end = rest.find('"')
    return rest[:end] if end >= 0 else ""


def _i13_scaleout_metrics(ev: Evidence) -> dict:
    stale: list[str] = []
    seen = 0
    stale_primary_run: dict[str, int] = {}
    for sample in ev.timeline:
        metrics = sample.get("metrics")
        if not metrics:
            continue
        leaders = admitted(sample)
        emitters_by_fleet: dict[str, set[str]] = {}
        for name, view in metrics.items():
            series_map = view.get("series") or {}
            ctrl_autoscaling = [k for k in series_map if k.startswith("apexload_controller_autoscaling")]
            if ctrl_autoscaling:
                seen += 1
                if name not in leaders:
                    stale_primary_run[name] = stale_primary_run.get(name, 0) + 1
                    if stale_primary_run[name] == 2:
                        stale.append(f"{sample['utc']}: {name} exports apexload_controller_autoscaling while not primary")
                else:
                    stale_primary_run[name] = 0
            else:
                stale_primary_run[name] = 0
            for key, raw_val in series_map.items():
                if not key.startswith("apexload_fleet_autoscaling_active_demand{"):
                    continue
                seen += 1
                fleet = _metric_label(key, "fleet")
                if not fleet:
                    continue
                try:
                    val = float(raw_val)
                except (TypeError, ValueError):
                    val = 0.0
                if val > 0:
                    emitters_by_fleet.setdefault(fleet, set()).add(name)
        for fleet, emitters in emitters_by_fleet.items():
            if len(emitters) > 1:
                stale.append(f"{sample['utc']}: fleet {fleet!r} had multiple positive emitters {sorted(emitters)}")
    if not seen:
        return verdict("I13", "Scale-out metrics uniqueness", "NA", "no scale-out demand series were exported in this repetition")
    return verdict("I13", "Scale-out metrics uniqueness", "FAIL" if stale else "PASS", "; ".join(stale[:5]), demand_samples=seen)


def _parse_slot_list(raw: object) -> list[int]:
    if isinstance(raw, list):
        return [int(x) for x in raw if isinstance(x, int) or (isinstance(x, str) and x.isdigit())]
    if isinstance(raw, str) and raw.strip():
        try:
            decoded = json.loads(raw)
            if isinstance(decoded, list):
                return [int(x) for x in decoded if isinstance(x, int)]
        except ValueError:
            pass
    return []


def scaleout_invariants(ev: Evidence) -> list[dict]:
    """Evaluate Section 4.9 Invariants S1..S10 for multi-controller scale-out runs."""
    if not ev.expect.get("scaleout"):
        return [verdict(f"S{i}", title, "NA", "scale-out not enabled in this scenario")
                for i, title in (
                    (1, "Single active owner per slot & monotonic terms"),
                    (2, "Immutable test-to-slot affinity"),
                    (3, "Single-slot generator lineage"),
                    (4, "Primary-only quota reservations"),
                    (5, "Slot-fenced row isolation"),
                    (6, "Loss isolation across primary/workers/deps"),
                    (7, "Safe scale-in emptiness gate"),
                    (8, "One-hop forwarding & authenticated internal commands"),
                    (9, "Baseline equivalence when scale-out disabled"),
                    (10, "Mixed-version non-slot-aware DB trigger guard"),
                )]

    # S1: Slot lease monotonicity and single owner per (slot, generation)
    s1_problems: list[str] = []
    prev_by_slot: dict[int, tuple[int, str]] = {}
    owners_by_slot_gen: dict[tuple[int, int], set[str]] = {}
    slot_samples = 0
    for sample in ev.timeline:
        rows = _scaleout_slot_leases(sample)
        seen_slots_in_sample: set[int] = set()
        for row in rows:
            if not isinstance(row, dict) or row.get("slot") is None:
                continue
            slot = int(row["slot"])
            gen = int(row.get("generation") or 0)
            owner = str(row.get("owner") or "")
            if not owner or gen <= 0:
                continue
            slot_samples += 1
            if slot in seen_slots_in_sample:
                s1_problems.append(f"{sample['utc']}: duplicate lease rows for slot {slot}")
            seen_slots_in_sample.add(slot)
            owners_by_slot_gen.setdefault((slot, gen), set()).add(owner)
            if slot in prev_by_slot:
                prev_gen, prev_owner = prev_by_slot[slot]
                if gen < prev_gen:
                    s1_problems.append(f"{sample['utc']}: slot {slot} generation regressed {prev_gen} -> {gen}")
                elif owner != prev_owner and gen <= prev_gen:
                    s1_problems.append(f"{sample['utc']}: slot {slot} owner changed without higher generation ({gen})")
            prev_by_slot[slot] = (gen, owner)
    for (slot, gen), owners in owners_by_slot_gen.items():
        if len(owners) > 1:
            s1_problems.append(f"slot {slot} generation {gen} held by multiple owner tokens: {sorted(owners)}")
    s1 = verdict("S1", "Single active owner per slot & monotonic terms",
                 "INCONCLUSIVE" if slot_samples == 0 else ("FAIL" if s1_problems else "PASS"),
                 "; ".join(s1_problems[:5]), slot_lease_samples=slot_samples, slots_observed=sorted(prev_by_slot))

    # S2: Slot affinity (stamped/in-window tests keep their execution_slot)
    s2_problems: list[str] = []
    stamped_slot: dict[str, int] = {}
    for sample in ev.timeline:
        so = sample.get("scaleout") or {}
        for row in (so.get("tests") or []):
            if not isinstance(row, dict) or not row.get("id"):
                continue
            tid = str(row["id"])
            slot = int(row.get("slot") or 0)
            ps = str(row.get("placement_state") or "")
            if ps in ("bound_idle", "in_window") or slot >= 1:
                if tid in stamped_slot and stamped_slot[tid] != slot:
                    s2_problems.append(f"{sample['utc']}: test {tid[:8]} changed execution_slot {stamped_slot[tid]} -> {slot}")
                stamped_slot[tid] = slot
    for row in (ev.database.get("tests_scaleout") or []):
        if isinstance(row, list) and len(row) >= 3:
            tid, slot_str, ps = row[0], row[1], row[2]
            if slot_str.isdigit():
                slot = int(slot_str)
                if (ps in ("bound_idle", "in_window") or slot >= 1) and tid in stamped_slot and stamped_slot[tid] != slot:
                    s2_problems.append(f"db end: test {tid[:8]} changed execution_slot {stamped_slot[tid]} -> {slot}")
    wanted_slot = ev.expect.get("watched_slot")
    if isinstance(wanted_slot, int) and ev.final_test.get("status"):
        got_slot = ev.final_test.get("execution_slot", 0)
        if got_slot != wanted_slot:
            s2_problems.append(f"watched test final execution_slot={got_slot}, want {wanted_slot}")
    s2 = verdict("S2", "Immutable test-to-slot affinity", "FAIL" if s2_problems else "PASS",
                 "; ".join(s2_problems[:5]), tracked_tests=len(stamped_slot))

    # S3: Generator lineage belongs to at most one slot. The slot that claimed a generator is
    # the slot whose lease row named the exact owner token in the generator's epoch file. The
    # configured slot (expect generator_slots) is what that observed slot is held to; it is
    # never used as the observation itself, which would compare the configuration with itself.
    s3_problems: list[str] = []
    gen_slot_seen: dict[str, int] = {}
    expected_slots = dict(ev.expect.get("generator_slots") or {})
    allow_disable = bool(ev.expect.get("allow_scaleout_disable"))
    token_slots: dict[str, set[int]] = {}
    for sample in ev.timeline:
        for row in _scaleout_slot_leases(sample):
            if isinstance(row, dict) and row.get("slot") is not None and row.get("owner"):
                token_slots.setdefault(str(row["owner"]), set()).add(int(row["slot"]))
    # One owner token is one slot's term: a token that two slot leases named is a single term in two
    # slots, and a generator claimed under a token that no slot lease ever named carries a term the
    # lab never saw held. Both readings are problems, not merely unattributed ones.
    for token, slots in sorted(token_slots.items()):
        if len(slots) > 1:
            s3_problems.append(f"owner token {token} was named by the leases of slots {sorted(slots)}")
    attributed = 0
    unattributed = 0
    unseen_reported: set[tuple[str, str]] = set()
    for sample in ev.timeline:
        slot_leases = {int(r["slot"]): r for r in _scaleout_slot_leases(sample) if isinstance(r, dict) and r.get("slot") is not None}
        for gname, gstate in (sample.get("generators") or {}).items():
            owner = str(gstate.get("owner") or "")
            if not owner:
                continue
            slots = token_slots.get(owner)
            slot = next(iter(slots)) if slots is not None and len(slots) == 1 else None
            if slot is None:
                unattributed += 1
                if slots is None and (gname, owner) not in unseen_reported:
                    unseen_reported.add((gname, owner))
                    s3_problems.append(f"{sample['utc']}: generator {gname} carries owner token {owner}, which no slot lease named")
                continue
            attributed += 1
            disabled_to_slot0 = allow_disable and slot == 0 and _scaleout_disabled_to_slot0(sample, slot_leases, owner)
            want = expected_slots.get(gname)
            if want is not None and slot != want and not (want >= 1 and disabled_to_slot0):
                s3_problems.append(f"{sample['utc']}: generator {gname} (configured for slot {want}) carries slot {slot}'s owner token")
            if gname in gen_slot_seen and gen_slot_seen[gname] != slot:
                if gen_slot_seen[gname] >= 1 and disabled_to_slot0:
                    gen_slot_seen[gname] = 0
                else:
                    s3_problems.append(f"{sample['utc']}: generator {gname} switched slot {gen_slot_seen[gname]} -> {slot}")
                    gen_slot_seen[gname] = slot
            else:
                gen_slot_seen[gname] = slot
    if s3_problems:
        s3_status = "FAIL"
    elif attributed == 0:
        s3_status = "INCONCLUSIVE"
    else:
        s3_status = "PASS"
    s3 = verdict("S3", "Single-slot generator lineage", s3_status,
                 "; ".join(s3_problems[:5]) or ("" if attributed else "no generator epoch named an observed slot lease owner"),
                 generator_slots=gen_slot_seen, attributed_samples=attributed, unattributed_samples=unattributed)

    # S4: Quota reservations cleaned up cleanly + concurrent race checks
    s4_problems: list[str] = []
    qr_rows = ev.database.get("test_quota_reservations")
    qr_count = None
    if isinstance(qr_rows, list) and qr_rows and isinstance(qr_rows[0], list) and qr_rows[0]:
        try:
            qr_count = int(qr_rows[0][0])
        except ValueError:
            pass
    if qr_count is not None and qr_count != 0 and not ev.expect.get("allow_quota_reservations"):
        s4_problems.append(f"test_quota_reservations leaked {qr_count} rows")
    s23_note = (ev.meta.get("notes") or {}).get("s23_quota_race")
    if isinstance(s23_note, dict):
        s23_results = s23_note.get("results") or {}
        if any(s23_results.get(k) == 409 for k in ("scale1", "scale2")):
            s4_problems.append(f"S23 scale-up hit 409 ErrInitialRampInProgress: {s23_results}")
        committed_v = s23_note.get("committed_vusers")
        if isinstance(committed_v, (int, float)) and committed_v > 30:
            s4_problems.append(f"S23 committed_vusers={committed_v} exceeded max_vusers=30")
    s4 = verdict("S4", "Primary-only quota reservations", "FAIL" if s4_problems else "PASS",
                 "; ".join(s4_problems[:5]), quota_reservations_at_end=qr_count)

    # S5: Slot-fenced row isolation & monotonic execution_generation per test
    s5_problems = list(s2_problems)
    gen_by_test: dict[str, int] = {}
    for sample in ev.timeline:
        so = sample.get("scaleout") or {}
        for row in (so.get("tests") or []):
            if not isinstance(row, dict) or not row.get("id"):
                continue
            tid = str(row["id"])
            eg = int(row.get("execution_generation") or 0)
            if eg > 0:
                if tid in gen_by_test and eg < gen_by_test[tid]:
                    s5_problems.append(f"{sample['utc']}: test {tid[:8]} execution_generation regressed {gen_by_test[tid]} -> {eg}")
                gen_by_test[tid] = eg
    for row in (ev.database.get("tests_scaleout") or []):
        if isinstance(row, list) and len(row) >= 9:
            tid = str(row[0])
            if row[8].isdigit():
                eg = int(row[8])
                if eg > 0 and tid in gen_by_test and eg < gen_by_test[tid]:
                    s5_problems.append(f"db end: test {tid[:8]} execution_generation regressed {gen_by_test[tid]} -> {eg}")
    s5 = verdict("S5", "Slot-fenced row isolation", "FAIL" if s5_problems else "PASS", "; ".join(s5_problems[:5]))

    # S6: Fault isolation across primary/workers/deps
    s6_problems: list[str] = []
    s6_applies = bool(ev.expect.get("leader_loss") and not ev.expect.get("dual_loss") and isinstance(wanted_slot, int))
    if s6_applies:
        slot_gens_seen: dict[int, set[int]] = {}
        for sample in ev.timeline:
            for row in _scaleout_slot_leases(sample):
                if isinstance(row, dict) and row.get("slot") is not None and isinstance(row.get("generation"), int) and row.get("generation") > 0:
                    slot_gens_seen.setdefault(int(row["slot"]), set()).add(int(row["generation"]))
        if wanted_slot >= 1 and len(slot_gens_seen.get(0, set())) > 1:
            s6_problems.append(f"worker slot {wanted_slot} loss unexpectedly rotated slot 0 lease generation: {sorted(slot_gens_seen[0])}")
        for extra_rec in ev.extra_tests:
            ex_slot = extra_rec.get("execution_slot")
            if isinstance(ex_slot, int) and ex_slot != wanted_slot:
                ex_status = extra_rec.get("status")
                if ex_status not in ("COMPLETE", "COMPLETED"):
                    s6_problems.append(f"healthy slot {ex_slot} test {str(extra_rec.get('id',''))[:8]} disturbed: status={ex_status}")
                ex_failovers = ((extra_rec.get("continuity") or {}).get("failovers")) or []
                if len(slot_gens_seen.get(ex_slot, set())) <= 1 and ex_failovers:
                    s6_problems.append(f"healthy slot {ex_slot} test {str(extra_rec.get('id',''))[:8]} recorded spurious failover")
    if s6_applies:
        s6 = verdict("S6", "Loss isolation across primary/workers/deps", "FAIL" if s6_problems else "PASS", "; ".join(s6_problems[:5]))
    else:
        s6 = verdict("S6", "Loss isolation across primary/workers/deps", "NA",
                     "no single-slot controller loss with a watched slot in this scenario")

    # S7: Safe scale-in: retired slots & retiring controllers never host active/bound work or hold slots
    s7_problems: list[str] = []
    s7_applies = False
    for sample in ev.timeline:
        so = sample.get("scaleout") or {}
        st = so.get("scale_state") or {}
        retired = set(_parse_slot_list(st.get("retired_slots")))
        retiring_id = str(st.get("retiring_instance_id") or "")
        retiring_holder = retiring_id.split("/", 1)[0] if retiring_id else ""
        if retired or retiring_id:
            s7_applies = True
        if retired:
            for row in (so.get("tests") or []):
                if isinstance(row, dict) and int(row.get("slot") or 0) in retired:
                    s7_problems.append(f"{sample['utc']}: retired slot {row.get('slot')} still holds open test {str(row.get('id'))[:8]}")
        if retiring_id:
            for row in _scaleout_slot_leases(sample):
                if not isinstance(row, dict) or float(row.get("expires_in") or 0) <= 0:
                    continue
                row_owner = str(row.get("owner_id") or row.get("owner") or "")
                row_holder = str(row.get("holder") or row_owner.split("/", 1)[0])
                if row_owner == retiring_id or (retiring_holder and row_holder == retiring_holder):
                    s7_problems.append(f"{sample['utc']}: retiring controller {retiring_id} still holds slot {row.get('slot')}")
    if s7_applies:
        s7 = verdict("S7", "Safe scale-in emptiness gate", "FAIL" if s7_problems else "PASS", "; ".join(s7_problems[:5]))
    else:
        s7 = verdict("S7", "Safe scale-in emptiness gate", "NA", "no retired slot or retiring controller observed")

    # S8: Authenticated internal commands
    i3_so = _i3_scaleout_internal_auth(ev)
    s8 = verdict("S8", "One-hop forwarding & authenticated internal commands", i3_so["status"], i3_so["detail"])

    # S9 & S10: Baseline equivalence & mixed-version trigger assertions
    s9_problems: list[str] = []
    s9_applies = bool(ev.expect.get("s9_baseline_verified"))
    if s9_applies:
        if s1_problems:
            s9_problems.extend(s1_problems[:2])
        s15_note = (ev.meta.get("notes") or {}).get("s15_disable_cycle")
        if not isinstance(s15_note, dict):
            s9_problems.append("missing s15_disable_cycle note verifying clean disable & baseline run")
        else:
            if not s15_note.get("refused_rc"):
                s9_problems.append(f"scale-out disable while active was not refused cleanly: {s15_note}")
            if not s15_note.get("refused_while_running_rc"):
                s9_problems.append(f"scale-out disable while a worker ran a test was not refused: {s15_note}")
            if s15_note.get("baseline_final") not in ("COMPLETE", "COMPLETED"):
                s9_problems.append(f"post-disable baseline test failed: {s15_note}")
            disabled_at = s15_note.get("disabled_at")
            if isinstance(disabled_at, (int, float)):
                for sample in ev.timeline:
                    if sample.get("t", 0) < disabled_at:
                        continue
                    live = [r for r in _scaleout_slot_leases(sample) if isinstance(r, dict) and int(r.get("slot") or 0) >= 1
                            and isinstance(r.get("expires_in"), (int, float)) and r["expires_in"] > 0]
                    if live:
                        s9_problems.append(f"{sample['utc']}: worker slot lease live after scale-out was disabled: "
                                           f"slot {live[0].get('slot')} held by {live[0].get('holder')}")
                        break
    if s9_applies:
        s9 = verdict("S9", "Baseline equivalence when scale-out disabled", "FAIL" if s9_problems else "PASS", "; ".join(s9_problems[:5]))
    else:
        s9 = verdict("S9", "Baseline equivalence when scale-out disabled", "NA", "scale-out is not disabled in this scenario")
    s10_problems: list[str] = []
    excluded_slot0 = ev.expect.get("forbidden_slot0_controller")
    if excluded_slot0:
        for sample in ev.timeline:
            for row in _scaleout_slot_leases(sample):
                if isinstance(row, dict) and row.get("slot") == 0 and row.get("holder") == excluded_slot0:
                    # Only disallowed while worker slots/tests exist (checked after migration/worker start)
                    if any(int(r.get("slot") or 0) >= 1 for r in _scaleout_slot_leases(sample) if isinstance(r, dict) and r.get("slot") is not None):
                        s10_problems.append(f"{sample['utc']}: legacy controller {excluded_slot0} acquired slot 0 while worker slot was active")
        # No generator accepts a new claim from the earlier build once a worker slot has been live:
        # a generator's epoch file must never change to an owner token of that controller.
        workers_seen = False
        last_owner: dict[str, str] = {}
        for sample in ev.timeline:
            if any(isinstance(r, dict) and int(r.get("slot") or 0) >= 1 and isinstance(r.get("expires_in"), (int, float))
                   and r["expires_in"] > 0 for r in _scaleout_slot_leases(sample)):
                workers_seen = True
            for gname, gstate in (sample.get("generators") or {}).items():
                owner = str(gstate.get("owner") or "")
                if not owner:
                    continue
                changed = owner != last_owner.get(gname)
                last_owner[gname] = owner
                if changed and workers_seen and owner.split("/", 1)[0] == excluded_slot0:
                    s10_problems.append(f"{sample['utc']}: generator {gname} accepted a claim from earlier-build controller {excluded_slot0}")
        legacy_row0 = (ev.meta.get("notes") or {}).get("slot0_lease_with_legacy_running")
        if isinstance(legacy_row0, dict):
            expires_in = float(legacy_row0.get("expires_in", 1) or 0)
            legacy_holder = str(legacy_row0.get("holder") or str(legacy_row0.get("owner") or "").split("/", 1)[0])
            if expires_in > 0:
                s10_problems.append(f"S12 checked slot-0 lease before TTL expiry (expires_in={expires_in})")
            if legacy_holder == excluded_slot0:
                s10_problems.append(f"legacy controller {excluded_slot0} held slot-0 lease at expiry probe")
    if excluded_slot0:
        s10 = verdict("S10", "Mixed-version non-slot-aware DB trigger guard", "FAIL" if s10_problems else "PASS", "; ".join(s10_problems[:5]))
    else:
        s10 = verdict("S10", "Mixed-version non-slot-aware DB trigger guard", "NA", "no earlier-build controller in this scenario")

    return [s1, s2, s3, s4, s5, s6, s7, s8, s9, s10]


MAX_TOLERATED_STALL = 8.0  # seconds; a longer freeze threatens a 10 s lease renewal and always invalidates
STALL_MARGIN = 2            # seconds on each side of a freeze in which a load dip may be the lab's


def _freeze_ticks(ev: Evidence) -> list[tuple[float, str, float, float, float]]:
    """Per observer tick: (host time, UTC text, seconds the Docker poll is late, seconds the observer skipped, Docker call seconds).

    The once-a-second poll stamps its reading when the call *starts*, so a healthy reading is
    already up to one second old; "late" is measured beyond that second.
    """
    out = []
    previous_t = None
    for index, sample in enumerate(ev.timeline):
        containers = sample.get("containers") or {}
        at = containers.get("at")
        call = containers.get("_docker_seconds")
        late = max(0.0, sample["t"] - at - 1.0) if isinstance(at, (int, float)) else 0.0
        skipped = sample["t"] - previous_t if previous_t is not None else 0.0
        previous_t = sample["t"]
        if index >= 5:
            out.append((sample["t"], sample.get("utc", ""), late, skipped, call if isinstance(call, (int, float)) else 0.0))
    return out


def lab_stalls(ev: Evidence) -> list[tuple[float, float, float, str]]:
    """Moments at which the whole lab (or the host) froze: (begin, end, seconds, UTC text of the first tick).

    A stall is the once-a-second Docker poll running more than 1 s late (its reading more than
    2 s old), or the observer itself skipping more than 2.5 s. A frozen lab also freezes the
    generators and the target, so the target shows a dip nobody under test caused. Ticks within
    5 s of each other are one stall. Scenarios that are Docker-heavy by design opt out.
    """
    stalls: list[tuple[float, float, float, str]] = []
    if ev.expect.get("docker_heavy"):
        return stalls
    for t, utc, late, skipped, _ in _freeze_ticks(ev):
        if late > 1.0 or skipped > 2.5:
            size = round(max(late + 1.0, skipped), 1)
            begin = t - size
            if stalls and t - stalls[-1][1] <= 5:
                first_begin, _, seconds, first_utc = stalls[-1]
                stalls[-1] = (min(first_begin, begin), t, max(seconds, size), first_utc)
            else:
                stalls.append((begin, t, size, utc))
    return stalls


def lab_hiccups(ev: Evidence) -> list[tuple[float, float]]:
    """Freezes too short to invalidate a repetition: (begin, end) in host time.

    One Docker call slower than 1 s (they normally take 50 ms), or the poll or the observer
    running most of a second late. Unrelated lab instances show the same one-to-two-second dip
    at these moments, so a dip of that size at that moment is the lab's.
    """
    hiccups: list[tuple[float, float]] = []
    if ev.expect.get("docker_heavy"):
        return hiccups
    for t, _, late, skipped, call in _freeze_ticks(ev):
        size = max(call if call > 1.0 else 0.0, late + 1.0 if late > 0.9 else 0.0, skipped if skipped > 1.8 else 0.0)
        if size:
            hiccups.append((t - size, t))
    return hiccups


def freeze_seconds(ev: Evidence) -> set[int]:
    """Target seconds in which a load dip may be the lab's own doing: around every short hiccup
    and every stall. They change no verdict; a failed load check that has low seconds among them
    carries a note saying so (see `check`)."""
    spans = lab_hiccups(ev)  # every tick of a stall is also a hiccup, so stalls are covered
    out: set[int] = set()
    for begin, end in spans:
        out.update(range(int(begin) - STALL_MARGIN, int(end) + STALL_MARGIN + 1))
    return out


def environment_health(ev: Evidence) -> dict:
    """Was the lab itself healthy enough for this repetition to count?

    Every observer tick times one plain Docker API call. On an overloaded
    Docker Desktop those calls take seconds, containers miss probes for reasons
    that have nothing to do with the system under test, and fault timing
    drifts. Such a repetition is INVALID: it is neither a pass nor a failure,
    and it is run again.
    """
    seconds = [(s.get("containers") or {}).get("_docker_seconds") for s in ev.timeline]
    seen = sorted(v for v in seconds if isinstance(v, (int, float)))
    if not ev.timeline:
        return verdict("ENV", "Lab health", "INVALID", "no timeline was recorded")
    missing = len(seconds) - len(seen)
    if not seen:
        return verdict("ENV", "Lab health", "INVALID", "the observer never completed a Docker API call")
    ended = ev.mark_time("observation_end", last=True)
    began = ev.mark_time("scenario_started") or ev.mark_time("run_started")
    covered = ev.timeline[-1]["t"] - ev.timeline[0]["t"]
    lease_readings = sum(1 for s in ev.timeline if (s.get("lease") or {}).get("present") is not None)
    p95 = seen[max(0, int(len(seen) * 0.95) - 1)]
    offsets = [abs(v) for s in ev.timeline for v in ((s.get("lease") or {}).get("clock_offset"), (s.get("target") or {}).get("clock_offset"))
               if isinstance(v, (int, float))]
    worst_offset = max(offsets) if offsets else None
    stalls = lab_stalls(ev)
    tolerated = [stall for stall in stalls if ev.expect.get("tolerate_stalls") and stall[2] <= MAX_TOLERATED_STALL]
    stalls = [stall for stall in stalls if stall not in tolerated]
    problems = []
    if stalls:
        problems.append("the lab stalled " + ", ".join(f"for {seconds} s at {utc[11:19]}" for _, _, seconds, utc in stalls[:4]))
    void = ev.marks("fault_not_as_intended")
    if void:
        problems.append("the scenario could not inject its fault as intended: " + str(void[0].get("detail", ""))[:200])
    if p95 > 1.0:
        problems.append(f"Docker API p95 latency {p95:.2f} s")
    if ended and began and covered < 0.9 * (ended - began):
        problems.append(f"the observer covered {covered:.0f} s of a {ended - began:.0f} s repetition")
    if lease_readings == 0:
        problems.append("the observer never read the lease row")
    if worst_offset is not None and worst_offset > 2.0:
        problems.append(f"lab clocks differ from the host by up to {worst_offset:.1f} s (target counts and marks use different clocks)")
    # The first tick or two can precede the first Docker answer; that says nothing about lab health.
    if missing > 2 and missing / len(seconds) > 0.05:
        problems.append(f"{missing} of {len(seconds)} ticks had no Docker reading")
    note = (f"{len(tolerated)} lab stalls (longest {max(stall[2] for stall in tolerated)} s) tolerated in this long repetition"
            if tolerated else "")
    return verdict("ENV", "Lab health", "INVALID" if problems else "PASS", "; ".join(problems) or note,
                   docker_api_p50=seen[len(seen) // 2], docker_api_p95=p95, docker_api_max=seen[-1], ticks=len(ev.timeline),
                   worst_clock_offset=worst_offset, stalls=len(stalls) + len(tolerated), stalls_tolerated=len(tolerated),
                   hiccups=len(lab_hiccups(ev)))


def faults_in_effect(ev: Evidence) -> dict:
    """Every fault the scenario injected must have been verified by the primitive that injected it."""
    injected = ev.faults()
    unverified = [f"{e.get('fault')} {e.get('service') or e.get('link') or e.get('controller') or ''}".strip()
                  for e in injected if not e.get("verified")]
    cut_but_answering = []
    names = ("pg", "redis", "gen-1", "gen-2", "gen-3", "gen-4",
             "peer-1", "peer-2", "peer-3", "peer-4",
             "slot-0-a", "slot-0-b", "slot-1-a", "slot-1-b",
             "slot-0-only", "slot-1-only", "slot-2-only", "slot-3-only")
    cut: dict[str, set[str]] = {}
    for event in ev.events:
        if event.get("kind") == "fault" and event.get("fault") == "partition":
            controller, _, link = event.get("link", "").partition(":")
            if link == "all":
                proxies = set(names)
            elif link == "all-gen":
                proxies = {n for n in names if n.startswith("gen-")}
            elif link == "all-slot-gen":
                proxies = {n for n in names if n.startswith("slot-")}
            elif link == "all-peer":
                proxies = {n for n in names if n.startswith("peer-")}
            else:
                proxies = {link}
            cut.setdefault(controller, set()).update(proxies)
        elif event.get("kind") == "fault" and event.get("fault") == "heal":
            if event.get("controller") in (None, "all"):
                cut.clear()
            else:
                cut.pop(event["controller"], None)
        elif event.get("kind") == "probe":
            controller = event.get("link", "").partition(":")[0]
            cut_but_answering += [f"{controller}:{proxy}" for proxy, up in (event.get("answers") or {}).items()
                                  if up and proxy in cut.get(controller, set())]
    problems = []
    if unverified:
        problems.append("not verified: " + ", ".join(sorted(set(unverified))))
    if cut_but_answering:
        problems.append("still answering through a cut link: " + ", ".join(sorted(set(cut_but_answering))))
    if not injected:
        return verdict("FLT", "Faults took effect", "NA", "no fault was injected")
    return verdict("FLT", "Faults took effect", "FAIL" if problems else "PASS", "; ".join(problems), faults=len(injected))


# Invariants whose INCONCLUSIVE verdict means the repetition proved nothing about what it set out to test.
MUST_BE_CONCLUSIVE = ("OUT", "I1", "I2", "I4", "I5", "I8")


def check(ev: Evidence) -> dict:
    invariants = [faults_in_effect(ev), outcome(ev), i1_single_leader(ev), i2_stale_generation(ev), i3_follower_writes(ev), *i4_i5_load(ev),
                  i6_result_fidelity(ev), i7_report_truth(ev), i8_side_effects(ev), i9_hygiene(ev), i10_routing(ev),
                  i11_health(ev), i12_convergence(ev), i13_leader_metrics(ev), *scaleout_invariants(ev)]
    skip = set(ev.expect.get("skip", []))
    for item in invariants:
        if item["id"] in skip and item["status"] != "NA":
            item["detail"] = f"skipped by the scenario ({item['status']}: {item['detail']})"
            item["status"] = "NA"
    numbers = load_numbers(ev)
    measurements = {
        "final_status": ev.final_status(),
        "unobserved_seconds": unobserved_window(ev),
        "baseline_rps": numbers.get("baseline_rps"),
        "min_ratio": numbers.get("min_ratio"),
        "zero_seconds": numbers.get("zero_seconds"),
        "stop_delay": numbers.get("stop_delay"),
        **observed_takeover(ev),
    }
    if ev.meta.get("runner_error"):
        invariants.insert(0, verdict("RUN", "Scenario execution", "FAIL", ev.meta["runner_error"]))
    known = (ev.meta.get("notes") or {}).get("known_limitation_stale_inventory_409")
    if known:
        # Not a pass or a fail: a pre-existing product limitation the scenario recorded instead of
        # failing on (see scenarios.stale_inventory_refusal). Shown so a PASS does not hide it.
        latest = max((a.get("seconds_after_links_restored") or 0) for a in known)
        invariants.append(verdict("KL", "Known limitation", "NA",
                                  f"{len(known)} start(s) got the known stale-inventory 409 generator_placement_conflict "
                                  f"within {latest} s of the links returning (open product work)", count=len(known)))
    health = environment_health(ev)
    load = next((i for i in invariants if i["id"] == "I4"), None)
    if load and load["status"] == "FAIL" and load["metrics"].get("low_seconds_near_freeze"):
        # The verdict is not changed: a load failure stands. But some of its low seconds lie beside
        # a lab freeze, which also pauses the generators and the target, so say so. The repetition
        # should be run again before the dip is held against the product.
        load["detail"] += (f"; note: {load['metrics']['low_seconds_near_freeze']} of the low-load seconds lie within {STALL_MARGIN} s of a lab freeze "
                           "(a freeze pauses generators and target too): if the failure rests on those seconds, rerun before treating it as the product's")
    invariants.insert(0, health)
    failed = [i["id"] for i in invariants if i["status"] == "FAIL"]
    conclusive = set(MUST_BE_CONCLUSIVE)
    if ev.expect.get("scaleout"):
        conclusive.update(("S1", "S3"))
    if ev.final_status() in ("COMPLETE", "COMPLETED"):
        conclusive.add("I6")  # a run reported complete must have an archive to compare
    unproven = [i["id"] for i in invariants if i["status"] == "INCONCLUSIVE" and i["id"] in conclusive]
    by_id = {i["id"]: i for i in invariants}
    if health["status"] == "INVALID":
        # An overloaded lab does not excuse what the lease row and the generators' own files show,
        # nor a scenario that broke before the observer ever started.
        durable = by_id["I1"]["metrics"].get("durable_problems") or by_id["I2"]["status"] == "FAIL"
        broke_by_itself = not ev.timeline and ev.meta.get("runner_error") and not ev.meta.get("lab_error")
        result = "FAIL" if durable or broke_by_itself else "INVALID"
    else:
        result = "FAIL" if failed else ("INCONCLUSIVE" if unproven else "PASS")
    return {
        "scenario": ev.meta.get("scenario"), "policy": ev.meta.get("policy"), "rep": ev.meta.get("rep"),
        "expect": ev.expect, "samples": len(ev.timeline), "invariants": invariants,
        "measurements": {k: v for k, v in measurements.items() if v is not None},
        "result": result,
    }


def check_rep(rep_dir: Path, expect_policy: str = "") -> dict:
    ev = Evidence(Path(rep_dir))
    if expect_policy:
        ev.expect.update(EXPECT_BY_POLICY[expect_policy])
        ev.expect["leader_loss"] = True
    return check(ev)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Evaluate every invariant for one HA lab repetition.")
    parser.add_argument("rep_dir")
    parser.add_argument("--expect-policy", default="", choices=("", "fail", "continue"))
    parser.add_argument("--write", action="store_true", help="write verdicts.json into the repetition directory")
    args = parser.parse_args(argv)
    result = check_rep(Path(args.rep_dir), args.expect_policy)
    if args.write and not args.expect_policy:
        (Path(args.rep_dir) / "verdicts.json").write_text(json.dumps(result, indent=1, sort_keys=True), encoding="utf-8")
    print(json.dumps(result, indent=1, sort_keys=True))
    return {"PASS": 0, "FAIL": 1}.get(result["result"], 2)


if __name__ == "__main__":
    sys.exit(main())
