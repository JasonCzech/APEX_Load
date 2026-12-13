"""Mixed-version rolling upgrade on the Compose lab (plan WP 5.3, invariant 10).

U1  From the previous release (main at de1609661: images tagged main-de1609661)
    to this branch's build (the lab's current images, HALAB_CONTROLLER_IMAGE and
    HALAB_GENERATOR_IMAGE in lab.env), continue policy:
    1. every controller and generator starts on the old images, scale-out on,
       controller_scaling.max_slots = 1, controllers 2..4 standbys;
    2. a long continue-policy run starts on slot 0;
    3. the standbys are replaced one at a time by new-image controllers. The
       first one applies migrations 117-120 while the old primary leads the
       run. The old primary must keep its lease (same owner token and
       generation, renewed after the migrations committed), the run must keep
       sending load, and PostgreSQL must log no error from an old controller;
    3b. the procedure violated: the runbook drains to one slot before the roll,
       but an operator can raise max_slots mid-roll. With the standbys new and
       the old primary still on slot 0, max_slots goes to 3. Recorded: whether
       new controllers take worker slots, what a pinned start on slot 1 does,
       and which peer commands each side refuses (main cuts the sender's lease
       owner at the first "/", so an old receiver refuses primary/worker-role
       commands). Asserted: no run starts twice, the old primary keeps slot 0,
       the long run's own generators keep their load, only the slot-1 worker
       writes the slot-1 run's row inside its window (apart from the primary
       writes the plan lists), the run enters that window and completes on
       slot 1, nothing is left stuck, no quota reservation is left. Then
       max_slots = 1, every worker slot drained, and the fleet waited back to
       one slot;
    4. the old primary gets SIGTERM, as a rolling update sends it: a new
       controller takes slot 0 and adopts the run (claims its generator), and
       the run completes having started exactly once, with one failover
       recorded for each term that adopted it;
    5. with no run active the generators are replaced, then max_slots goes to
       3 (one standby reserved): new workers take slots 1 and 2, and a pinned
       run on each completes;
    6. rollback probe: one more controller on the OLD image starts against the
       migrated database. The old build reads the migration ledger at start and
       refuses a database a later build created (refuseSchemaStart with
       SchemaRefusalNewerBuild, pkg/storage/schema_baseline.go at de1609661), so
       that refusal is asserted. Its log lines and the ledger rows are recorded,
       and it is removed.
    Throughout: no test is left open, no quota reservation is left behind, and
    no generator is claimed by the term of a slot other than its own.

How the images are swapped. compose.ha-lab.yaml has an image variable for each
controller but none for generators 1..3, and it sets
APEXLOAD_CONTROLLER_PEER_ADDR=api, which the new build reads as "serve the peer
hop on the API listener" and the old build rejects (it accepts only host:port;
empty means the API listener). The old fleet is therefore started with a second
compose file, written into the repetition's raw directory: the old image for
every controller and generator, and PEER_ADDR empty. A service is upgraded by
stopping it (SIGTERM) and recreating it from the lab compose file alone
(--no-deps --force-recreate), which gives it the new image and PEER_ADDR=api.
Either way the peer hop is served on :8080, where the peer-N toxiproxy links
point, so old and new controllers reach each other.

Peer TLS. The lab runs APEXLOAD_ENV=development. The new build requires TLS on
the peer hop only in production (unless APEXLOAD_CONTROLLER_PEER_MESH_MTLS=true)
and elsewhere logs a warning, so both versions use the plain-HTTP hop
authenticated with the shared HMAC peer key, as every lab scenario does.

run_scenario.py imports this module after scenarios.py, which registers U1.
"""
from __future__ import annotations

import datetime as _dt
import json
import os
import re
import statistics
import subprocess
import threading
import time
from pathlib import Path
from typing import Iterable

import faults
import halab
import lab
from halab import LabError
from scenarios import (
    _SO_PRE_EXECUTION,
    SCALEOUT_3SLOT_GEN_SLOTS,
    SCALEOUT_3SLOT_GENS,
    Scenario,
    _RunsOnceWatch,
    _create_slot_pool,
    _generator_epoch,
    _log_lines,
    _logs_since,
    _update_settings,
    _wait_archive_csv,
    _wait_new_slot_term,
    _wait_slot_holders,
    prepare_scaleout,
    register,
)
from scenarios_scaleout_extra import (
    COMPLETE,
    SLOT_POOL_MEMBERS,
    TERMINAL,
    end_state_violations,
    generator_claim_violations,
    read_timeline,
)

OLD_TAG = "main-de1609661"
OLD_CONTROLLER_IMAGE = f"apexload-halab-controller:{OLD_TAG}"
OLD_GENERATOR_IMAGE = f"apexload-halab-generator:{OLD_TAG}"
OLD_SCHEMA_VERSION = 116      # newest migration main has at de1609661
NEW_MIGRATIONS = (117, 118, 119, 120)  # archive-collection-source-processes, scaleout-backfilled-quota-resize, scaleout-slot-guard-reset, scaleout-slot-guard-cost
PEER_ADDR_ENV = "APEXLOAD_CONTROLLER_PEER_ADDR"
PRIMARY = "controller-1"      # started first, so it takes slot 0
STANDBYS = ("controller-2", "controller-3", "controller-4")
PROBE_HOSTNAME = "controller-rollback"
U1_DURATION = 330             # three standby swaps, the mixed-slot phase (step 3b), the primary's handoff
                              # and a minute of steady load after it
MIXED_SLOT_WAIT = 45          # step 3b: how long new controllers get to take worker slots under the old primary
MIXED_RUN_SECONDS = 20        # step 3b: the pinned run on slot 1
DRAIN_BOUND = 60              # step 3b: back to one slot, as the runbook's step 1 waits for it
HANDOFF_RESERVE = 80          # step 4 needs this much of the long run left
ERROR_SEVERITIES = ("ERROR", "FATAL", "PANIC")
_TEST_ID = re.compile(r"^[0-9a-fA-F-]{8,64}$")


# --- pure helpers (unit tested in test_scenarios_upgrade.py) ---------------------------------

def override_document(controller_image: str, generator_image: str, controllers: Iterable[str],
                      generators: Iterable[str]) -> dict:
    """The second compose file that starts the old fleet.

    Every controller runs `controller_image` with APEXLOAD_CONTROLLER_PEER_ADDR empty (the old
    build rejects the lab's `api`; empty is its spelling of "the API listener"), and every
    generator runs `generator_image`. JSON is YAML, so the document is written as JSON.
    """
    services: dict[str, dict] = {}
    for name in controllers:
        services[name] = {"image": controller_image, "environment": {PEER_ADDR_ENV: ""}}
    for name in generators:
        services[name] = {"image": generator_image}
    return {"services": services}


SAMPLE_FIELDS = ("owner", "generation", "live", "slot0_slot_aware", "renewed_at", "status", "started_at",
                 "execution_generation", "execution_slot", "live_workers", "schema_version", "guard_slot_aware",
                 "quota_reservations", "db_now")


def parse_sample(line: str, received: float) -> dict | None:
    """One row of the once-a-second PostgreSQL sample (SAMPLE_SQL), or None for any other line."""
    parts = line.rstrip("\n").split("\t")
    if len(parts) != 1 + len(SAMPLE_FIELDS) or parts[0] != "U":
        return None
    raw = dict(zip(SAMPLE_FIELDS, parts[1:]))
    try:
        return {
            "t": round(received, 3), "owner": raw["owner"], "generation": int(raw["generation"]),
            "live": raw["live"] == "1", "slot0_slot_aware": raw["slot0_slot_aware"] == "1",
            "renewed_at": float(raw["renewed_at"]), "status": raw["status"], "started_at": raw["started_at"],
            "execution_generation": int(raw["execution_generation"]), "execution_slot": int(raw["execution_slot"]),
            "live_workers": int(raw["live_workers"]), "schema_version": int(raw["schema_version"]),
            "guard_slot_aware": int(raw["guard_slot_aware"]), "quota_reservations": int(raw["quota_reservations"]),
            "db_now": float(raw["db_now"]),
        }
    except ValueError:
        return None


def _clock(t: float) -> str:
    return time.strftime("%H:%M:%S", time.gmtime(t)) if t else "?"


def lease_kept_problems(samples: list[dict], owner: str, generation: int, start: float, end: float, *,
                        renewed_after: float | None = None, min_renewals: int = 2, max_gap: float = 5.0) -> list[str]:
    """Did slot 0 stay with `owner` at `generation`, live, through [start, end]?

    Every sample in the window must name that owner token and generation and a live lease;
    the window must be sampled without a gap longer than `max_gap` (a lost term could hide
    in one), and, when `renewed_after` is given, the owner must have renewed the lease at
    least `min_renewals` times after it (a row that is merely not yet expired proves little).
    """
    window = [s for s in samples if start <= s["t"] <= end]
    if not window:
        return [f"slot 0 was never sampled between {_clock(start)} and {_clock(end)}"]
    problems: list[str] = []
    if window[0]["t"] - start > max_gap:
        problems.append(f"slot 0 not sampled for {window[0]['t'] - start:.1f} s after {_clock(start)}")
    if end - window[-1]["t"] > max_gap:
        problems.append(f"slot 0 not sampled for the last {end - window[-1]['t']:.1f} s before {_clock(end)}")
    for prev, cur in zip(window, window[1:]):
        if cur["t"] - prev["t"] > max_gap:
            problems.append(f"slot 0 not sampled for {cur['t'] - prev['t']:.1f} s from {_clock(prev['t'])}")
            break
    other = next((s for s in window if s["owner"] != owner), None)
    if other:
        problems.append(f"slot 0 was held by {other['owner'] or 'nobody'} at {_clock(other['t'])}, not {owner}")
    moved = next((s for s in window if s["generation"] != generation), None)
    if moved:
        problems.append(f"slot 0 generation was {moved['generation']} at {_clock(moved['t'])}, not {generation}")
    expired = next((s for s in window if not s["live"]), None)
    if expired:
        problems.append(f"slot 0 lease was not live at {_clock(expired['t'])}")
    if renewed_after is not None:
        renewals = {s["renewed_at"] for s in window if s["owner"] == owner and s["renewed_at"] > renewed_after}
        if len(renewals) < min_renewals:
            problems.append(f"{owner} renewed slot 0 {len(renewals)} time(s) after {_clock(renewed_after)} "
                            f"(at least {min_renewals} expected in the window)")
    return problems


def status_problems(samples: list[dict], start: float, end: float, want: str = "RUNNING") -> list[str]:
    """The run's status must be `want` in every sample of [start, end]."""
    window = [s for s in samples if start <= s["t"] <= end]
    if not window:
        return [f"the run was never sampled between {_clock(start)} and {_clock(end)}"]
    off = next((s for s in window if s["status"] != want), None)
    return [f"the run was {off['status'] or 'missing'} at {_clock(off['t'])}, not {want}"] if off else []


def progress_problems(totals: dict[int, int], baseline: range, window: range, *, floor: float = 0.5,
                      max_dip: int = 5) -> tuple[list[str], dict]:
    """Load at the target through `window` against the median of `baseline` (seconds -> requests).

    A second without a request fails, and so does a run of `max_dip` seconds or more under
    `floor` of the baseline (the lab's I4 rule, applied to one window).
    """
    base_values = [totals.get(s, 0) for s in baseline]
    if not base_values or not list(window):
        return ["no baseline or window seconds to compare"], {}
    base = statistics.median(base_values)
    if base <= 0:
        return [f"no load at the target before the window (baseline {base})"], {"baseline_rps": base}
    values = [(s, totals.get(s, 0)) for s in window]
    zeros = [s for s, n in values if n == 0]
    longest = current = 0
    longest_from = None
    for second, n in values:
        if n < floor * base:
            current += 1
            if current > longest:
                longest, longest_from = current, second - current + 1
        else:
            current = 0
    problems = []
    if zeros:
        problems.append(f"{len(zeros)} second(s) without a request at the target (first at {_clock(zeros[0])})")
    if longest >= max_dip:
        problems.append(f"load stayed under {floor:.0%} of the {base} req/s baseline for {longest} s from {_clock(longest_from)}")
    metrics = {"baseline_rps": base, "window_seconds": len(values), "zero_seconds": len(zeros),
               "min_ratio": round(min(n for _, n in values) / base, 3), "longest_dip_seconds": longest}
    return problems, metrics


def single_start_problems(samples: list[dict]) -> tuple[list[str], dict]:
    """The run must enter RUNNING once: never a second RUNNING episode, never back to a
    pre-execution status after it ran, never a different start time while running."""
    problems: list[str] = []
    statuses: list[str] = []
    episodes = 0
    prev = ""
    first_start = ""
    for sample in samples:
        status = sample.get("status") or ""
        if not status:
            continue
        if not statuses or statuses[-1] != status:
            statuses.append(status)
        if status == "RUNNING" and prev != "RUNNING":
            episodes += 1
        if episodes and status in _SO_PRE_EXECUTION and not any("went back" in p for p in problems):
            problems.append(f"the run went back to {status} at {_clock(sample['t'])} after it had run")
        if status == "RUNNING" and sample.get("started_at"):
            if not first_start:
                first_start = sample["started_at"]
            elif sample["started_at"] != first_start and not any("start time" in p for p in problems):
                problems.append(f"the run's start time changed at {_clock(sample['t'])}: {first_start} -> {sample['started_at']}")
        prev = status
    if episodes == 0:
        problems.append("the run was never seen RUNNING")
    elif episodes > 1:
        problems.append(f"the run entered RUNNING {episodes} times (statuses {statuses})")
    terms = sorted({s["generation"] for s in samples if s.get("status") == "RUNNING" and s.get("generation")})
    return problems, {"statuses": statuses, "running_episodes": episodes, "started_at": first_start,
                      "slot0_generations_while_running": terms}


def transitions(samples: list[dict], keys: tuple[str, ...]) -> list[dict]:
    """The samples at which any of `keys` changed (the first sample included)."""
    out: list[dict] = []
    last: tuple | None = None
    for sample in samples:
        value = tuple(sample.get(k) for k in keys)
        if value != last:
            out.append({"t": sample["t"], "utc": _clock(sample["t"]), **{k: sample.get(k) for k in keys}})
            last = value
    return out


_PG_LINE = re.compile(
    r"^(?P<stamp>\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z)\s+"
    r"(?P<pgtime>\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)?) (?P<tz>\S+) \[(?P<pid>\d+)\] "
    r"(?:(?P<host>[0-9A-Fa-f.:]+)\(\d+\) |\[local\] )?\s*"
    r"(?P<severity>[A-Z]+[0-9]?):\s+(?P<message>.*)$")


def docker_time(stamp: str) -> float | None:
    """Unix time of a `docker logs --timestamps` stamp (RFC 3339, nanoseconds, Z)."""
    try:
        whole, _, rest = stamp.rstrip("Z").partition(".")
        base = _dt.datetime.strptime(whole, "%Y-%m-%dT%H:%M:%S").replace(tzinfo=_dt.timezone.utc).timestamp()
        return base + (float("0." + rest) if rest.isdigit() else 0.0)
    except ValueError:
        return None


def pg_time(stamp: str, zone: str) -> float | None:
    """Unix time of PostgreSQL's own %m stamp ("2026-12-12 05:37:46.012 UTC"); None outside UTC."""
    if zone not in ("UTC", "GMT"):
        return None
    try:
        return _dt.datetime.strptime(stamp, "%Y-%m-%d %H:%M:%S.%f" if "." in stamp else "%Y-%m-%d %H:%M:%S").replace(
            tzinfo=_dt.timezone.utc).timestamp()
    except ValueError:
        return None


def parse_pg_line(line: str) -> dict | None:
    """A PostgreSQL log line under log_line_prefix '%m [%p] %r ', as `docker logs --timestamps` prints it.
    `t` is docker's stamp (host clock); `pg_t` the server's own, the clock ROW_SQL's db_now reads."""
    match = _PG_LINE.match(line.strip())
    if not match:
        return None
    return {"t": docker_time(match["stamp"]), "pg_t": pg_time(match["pgtime"], match["tz"]), "pid": int(match["pid"]),
            "host": match["host"] or "", "severity": match["severity"], "message": match["message"], "line": line.strip()}


def pg_errors(lines: Iterable[str], windows: dict[str, list[tuple[float, float]]]) -> list[dict]:
    """ERROR, FATAL and PANIC lines whose client address is a key of `windows` and whose time
    falls inside one of that address's (start, end) windows."""
    out = []
    for line in lines:
        entry = parse_pg_line(line)
        if not entry or entry["severity"] not in ERROR_SEVERITIES or entry["host"] not in windows or entry["t"] is None:
            continue
        if any(start <= entry["t"] <= end for start, end in windows[entry["host"]]):
            out.append(entry)
    return out


def classify_rollback_probe(running: bool, exit_code: int | None, log_text: str) -> str:
    """What the old-image controller did against the migrated database.

    refused_schema_version  it exited naming a database a later build created (newer_build);
    started                 it is still running at the end of the probe window;
    exited_error            it exited non-zero for another reason;
    exited                  it exited zero.
    """
    if running:
        return "started"
    text = log_text.lower()
    if "newer than supported version" in text or '"cause":"newer_build"' in text:
        return "refused_schema_version"
    if exit_code not in (None, 0):
        return "exited_error"
    return "exited"


def adopting_generations(samples: list[dict]) -> list[int]:
    """The run row's execution generations while it was RUNNING, in order, each once. The term
    that adopts a run stamps its generation on the row, so each one after the first is an adoption."""
    out: list[int] = []
    for sample in samples:
        generation = sample.get("execution_generation") or 0
        if sample.get("status") == "RUNNING" and generation and (not out or out[-1] != generation):
            out.append(generation)
    return out


def failover_problems(failovers: list, generations: list[int]) -> list[str]:
    """The run's failovers (continuity.failovers: prior_generation -> generation, one per adoption)
    must chain from the first execution generation the run ran under to the last, naming every
    adopting term sampled on the row. A slot-0 term that never adopted the run needs no entry, and
    an adoption too brief to be sampled is allowed as a link of the chain.

    `generations` comes from adopting_generations.
    """
    entries = [f for f in failovers if isinstance(f, dict)]
    chain = [(int(f.get("prior_generation") or 0), int(f.get("generation") or 0)) for f in entries]
    problems: list[str] = []
    if len(failovers) != len(entries):
        problems.append(f"{len(failovers) - len(entries)} failover entr(y/ies) the record cannot read")
    if len(generations) <= 1:
        if chain:
            problems.append(f"the run records {len(chain)} failover(s) but no term adopted it "
                            f"(execution generation {generations[0] if generations else 'never seen'} throughout)")
        return problems
    if not chain:
        return problems + [f"terms {generations[1:]} adopted the run (execution generation {generations[0]} -> "
                           f"{generations[-1]}) but it records no failover"]
    recorded = [g for _, g in chain]
    for generation in generations[1:]:
        if generation not in recorded:
            problems.append(f"term {generation} adopted the run but the run records no failover for it (failovers {chain})")
    if chain[0][0] and chain[0][0] != generations[0]:
        problems.append(f"the first failover starts from generation {chain[0][0]}, but the run first ran under {generations[0]}")
    for (prior, _), (_, previous) in zip(chain[1:], chain):
        if prior and prior != previous:
            problems.append(f"failover chain broken: {chain}")
            break
    if recorded[-1] != generations[-1]:
        problems.append(f"the last failover names generation {recorded[-1]}, but the run ended under {generations[-1]}")
    return problems


ROW_FIELDS = ("id", "status", "placement_state", "execution_slot", "execution_generation", "grant_slot", "grant_owner_id",
              "grant_generation", "started_at", "reservations", "slot_owner", "slot_generation", "db_now")


def parse_row(line: str) -> dict | None:
    """One row of ROW_SQL: a test's placement and ownership columns and its slot's lease, at the
    database's clock_timestamp() (`t`), the clock PostgreSQL stamps its log lines with."""
    parts = line.rstrip("\n").split("\t")
    if len(parts) != 1 + len(ROW_FIELDS) or parts[0] != "P":
        return None
    row: dict = dict(zip(ROW_FIELDS, parts[1:]))
    try:
        for key in ("execution_slot", "execution_generation", "grant_slot", "grant_generation", "reservations", "slot_generation"):
            row[key] = int(row[key])
        row["t"] = round(float(row.pop("db_now")), 3)
    except ValueError:
        return None
    return row


WINDOW_STATES = ("granted", "in_window")
# The pre-execution statuses the primary may reclaim inside a window, once the stamping worker
# term has ended (README section 4.2: "the reclaim of a pre-execution row (SHAKEOUT or
# INITIALIZING) whose stamping worker term has ended").
RECLAIMABLE = ("SHAKEOUT", "INITIALIZING")
ROW_AUDIT_FIELDS = ("at", "tx_now", "xid", "client", "op", "test_id", "watch_slot", "old_status", "new_status",
                    "old_placement", "new_placement", "old_slot", "new_slot", "old_grant_slot", "new_grant_slot",
                    "old_generation", "new_generation", "new_grant_owner", "new_grant_generation", "slot_owner",
                    "slot_generation", "slot_expires", "slot_acquired", "slot_updated", "slot_xmin", "primary_owner", "primary_generation", "primary_expires", "changed",
                    "query")
_AUDIT_INTS = ("watch_slot", "old_slot", "new_slot", "old_grant_slot", "new_grant_slot", "old_generation",
               "new_generation", "new_grant_generation", "slot_generation", "primary_generation")
_AUDIT_FLOATS = ("at", "tx_now", "slot_expires", "slot_acquired", "slot_updated", "primary_expires")
# The timeslot statements the primary runs over every row (pkg/storage): the bulk clear of a
# timeslot's bindings (sqlite_timeslots.go, deleteCapacityReservationsTx) and the binding repair
# (sqlite_capacity_bindings.go, `SET timeslot_id = ? WHERE id = ?` plus its slot guard). The
# single-row bind and release (`... capacity_window_end_at = ? WHERE id = ? AND timeslot_id IS
# NULL`, `... WHERE id = ? AND timeslot_id = ?`) belong to the slot and are not listed.
_TIMESLOT_STATEMENTS = (
    re.compile(r"^UPDATE tests SET timeslot_id = NULL, capacity_window_start_at = NULL, capacity_window_end_at = NULL "
               r"WHERE (timeslot_id = \$1 AND )?COALESCE\(placement_state, 'unbound'\) <> 'granted' ", re.I),
    re.compile(r"^UPDATE tests SET timeslot_id = \$1 WHERE id = \$2( AND .*)?$", re.I),
)
TIMESLOT_COLUMNS = frozenset({"timeslot_id", "capacity_window_start_at", "capacity_window_end_at"})


def parse_row_audit(line: str) -> dict | None:
    """One row the lab's audit trigger on `tests` recorded (ROW_AUDIT_SQL): a committed change of a
    watched row, with the client address it came from, the watched slot's lease and the primary's
    lease at that moment, and the columns the write changed."""
    parts = line.rstrip("\n").split("\t")
    if len(parts) != 1 + len(ROW_AUDIT_FIELDS) or parts[0] != "W":
        return None
    row: dict = dict(zip(ROW_AUDIT_FIELDS, parts[1:]))
    try:
        for key in _AUDIT_FLOATS:
            row[key] = float(row[key]) if row[key] not in ("", "\\N") else None
        for key in _AUDIT_INTS:
            row[key] = int(row[key]) if row[key] not in ("", "\\N") else None
    except ValueError:
        return None
    if row["at"] is None:
        return None
    row["changed"] = sorted(c for c in (row.get("changed") or "").split(",") if c)
    return row


def _host(owner: str | None) -> str:
    return (owner or "").split("/", 1)[0]


def _tx_time(row: dict) -> float:
    """The statement's transaction start (the trigger records it as tx_now), else the trigger time."""
    return row["tx_now"] if row.get("tx_now") is not None else row["at"]


def reclaim_term_ended(row: dict) -> bool:
    """The product's test for the reclaim (sqlite_tests.go workerSlotTermEndedInTransaction): the
    worker term that stamped the row (its execution generation before the write) has ended when
    the slot's lease row is gone or names no owner, or carries another generation. A term that
    only expired is not ended; the product ends one past the fence headroom in the same
    transaction (owner '', generation + 1), which the trigger sees as an empty owner."""
    if not (row.get("slot_owner") or "").strip():
        return True
    stamped = row.get("old_generation")
    return bool(stamped) and row.get("slot_generation") != stamped


def owner_write_problem(row: dict, writer: str, term: tuple[str, int] | None) -> str:
    """"" when `row` is the window owner's write: made from the slot holder's host, while its
    lease was unexpired at the statement's transaction start, by the holder and generation that
    hold the window. Otherwise why not (or "not the holder" when the writer is someone else)."""
    if not row.get("slot_owner") or writer != _host(row.get("slot_owner")):
        return "not the holder"
    expires = row.get("slot_expires")
    if expires is None or expires <= _tx_time(row):
        return "the slot lease had expired at the transaction start"
    if term is not None and (row.get("slot_owner") or "") != term[0]:
        return "the slot lease is another term of the holder (owner token differs from the window's)"
    if term is not None and row.get("slot_generation") != term[1]:
        return f"the slot lease is generation {row.get('slot_generation')}, not the window's {term[1]}"
    return ""


def primary_write_problem(row: dict, writer: str) -> str:
    """"" when `row` came from the primary (the slot-0 holder's host) while its lease was
    unexpired at the statement's transaction start; otherwise why not."""
    if not row.get("primary_owner") or writer != _host(row.get("primary_owner")):
        return "not the primary"
    expires = row.get("primary_expires")
    if expires is None or expires <= _tx_time(row):
        return "the primary's lease had expired at the transaction start"
    return ""


# The primary's statement-level writes inside a window, matched exactly (after the PostgreSQL
# placeholder rewrite) and judged by the columns the write changed (the trigger's record).
_QUOTA_STATEMENT = re.compile(r"^UPDATE tests SET reserved_vusers = \$1 WHERE id = \$2$", re.I)
QUOTA_COLUMNS = frozenset({"reserved_vusers"})
# The reclaim of a SHAKEOUT or INITIALIZING row whose stamping worker term has ended
# (sqlite_tests.go: the lease-fenced terminal write and updateMaterializationTestStatus): the
# terminal status write with its summary and placement assignments, fenced on the worker slot,
# the stamping generation and the two reclaimable statuses.
_RECLAIM_STATEMENT = re.compile(r"^UPDATE tests SET status = \$1, end_time = \$2, error = \$3[, ].* WHERE id = \$\d+ AND "
                                r"(TRIM\(COALESCE\(materialization_key, ''\)\) = \$\d+ AND )?execution_slot = \$\d+ AND ", re.I)
_RECLAIM_TAIL = re.compile(r"COALESCE\(execution_generation, 0\) = \$\d+ .*AND status IN \('SHAKEOUT', 'INITIALIZING'\)$", re.I)
RECLAIM_COLUMNS = frozenset({"status", "end_time", "error", "terminal_summary_json", "intended_slot", "placement_state",
                             "grant_slot", "grant_owner_id", "grant_generation", "grant_id", "reserved_vusers"})
_PLACEMENT_RELEASE = ("placement_state = 'completed', grant_slot = 0, grant_owner_id = '', grant_generation = 0, "
                      "grant_id = '', reserved_vusers = 0")
_IN_WINDOW_ON_SLOT = r"WHERE id = \$\d+ AND execution_slot = \$\d+ AND COALESCE\(placement_state, 'unbound'\) = 'in_window'$"
RELEASE_COLUMNS = frozenset({"placement_state", "grant_slot", "grant_owner_id", "grant_generation", "grant_id",
                             "reserved_vusers"})
# Primary writes on a terminal row whose slot is vacant: its lease expired or ended at the
# statement's transaction start (no term is ended for these; archive_finalization_outbox.go).
# sqlite_tests.go ReleaseVacantWorkerTerminalPlacementIfLeaseHeld (also the close after a
# reclaim), and moveTestTx's two forms (folder only while archive work is left, or folder plus
# the close).
_VACANT_SLOT_STATEMENTS = (
    (re.compile(r"^UPDATE tests SET " + re.escape(_PLACEMENT_RELEASE) + " " + _IN_WINDOW_ON_SLOT, re.I),
     RELEASE_COLUMNS, "vacant-slot window close"),
    (re.compile(r"^UPDATE tests SET folder_id = \$1 " + _IN_WINDOW_ON_SLOT, re.I),
     frozenset({"folder_id"}), "move on a vacant slot"),
    (re.compile(r"^UPDATE tests SET folder_id = \$1, " + re.escape(_PLACEMENT_RELEASE) + " " + _IN_WINDOW_ON_SLOT, re.I),
     RELEASE_COLUMNS | {"folder_id"}, "move and close on a vacant slot"),
)
# The archive-finalization takeover, once the worker's term has ended exactly: the move of the
# terminal row to slot 0 (sqlite_tests.go adoptWorkerArchiveRowToPrimaryTx), then the
# finalization (sqlite_archive_finalization.go: checkpoint clear, window close; and the
# archive-failure checkpoint clear, run_archive_failure.go).
_TAKEOVER_MOVE = re.compile(r"^UPDATE tests SET execution_slot = 0, intended_slot = \$1 WHERE id = \$2 "
                            r"AND execution_slot = \$3 AND status IN \(", re.I)
TAKEOVER_MOVE_COLUMNS = frozenset({"execution_slot", "intended_slot"})
TAKEOVER_MOVE_RULE = "archive takeover to slot 0"
_ARCHIVE_STATEMENTS = (
    (re.compile(r"^UPDATE tests SET placement_state = 'completed', reserved_vusers = 0 WHERE id = \$1 "
                r"AND COALESCE\(placement_state, 'unbound'\) = 'in_window'$", re.I),
     frozenset({"placement_state", "reserved_vusers"})),
    (re.compile(r"^UPDATE tests SET telemetry_checkpoint_json = NULL WHERE id = \$1 AND telemetry_checkpoint_json IS NOT NULL "
                r"AND status IN \(", re.I),
     frozenset({"telemetry_checkpoint_json"})),
    (re.compile(r"^UPDATE tests SET telemetry_checkpoint_json = NULL WHERE id = \$1 AND telemetry_checkpoint_json IS NOT NULL$",
                re.I),
     frozenset({"telemetry_checkpoint_json"})),
)


def lease_changed_during_statement(row: dict) -> bool:
    """The watched slot's lease was acquired or renewed after the statement's transaction began
    (acquire and renew both stamp updated_at with the database clock; acquired_at moves on a new
    holder). The product reads the lease without a lock, so its own check may have seen the
    earlier state, which the lease row no longer shows. Limit: a lease upsert whose statement
    ran before tx_now but committed after it is not detected (scheduler_leases has no commit
    time; xmin is recorded for the notes)."""
    tx = _tx_time(row)
    return any(row.get(key) is not None and row[key] > tx for key in ("slot_acquired", "slot_updated"))


def inconclusive_lease_write(row: dict, term: tuple[str, int] | None) -> str:
    """The rule a lease-dependent primary write would pass with the slot vacant and its term
    ended, when the lease changed during the statement; "" otherwise. Such a write is judged
    inconclusive, not a violation."""
    if not lease_changed_during_statement(row):
        return ""
    return allowed_primary_write({**row, "slot_owner": "", "slot_expires": None}, term)


def _archive_statement(row: dict) -> bool:
    sql = " ".join((row.get("query") or "").split())
    changed = set(row.get("changed") or [])
    return any(changed <= columns and pattern.search(sql) for pattern, columns in _ARCHIVE_STATEMENTS)


def slot_term_ended_exactly(row: dict) -> bool:
    """The product's test for an ended worker term (sqlite_tests.go workerSlotTermEndedInTx): the
    slot's lease row is missing or its owner is empty. A live new holder is not an ended term.
    (The trigger records a missing lease row as an empty owner.)"""
    return not (row.get("slot_owner") or "").strip()


def slot_vacant(row: dict) -> bool:
    """The product's test for a vacant slot (schedulerLeaseUnexpiredInTx is false): the slot's
    lease row is missing or expired. Judged at the trigger time (`at`, the statement's
    clock_timestamp after its locks), as the product checks expires_at > clock_timestamp()."""
    expires = row.get("slot_expires")
    return expires is None or expires <= row["at"]


def allowed_primary_write(row: dict, term: tuple[str, int] | None = None) -> str:
    """The plan's list of the primary's writes inside a slot window (README section 4.2, "Inside
    the window the primary writes the row only through a listed set of statements"), by the
    statement and the columns it changed; "" for any other write. Move and notes edits commit on
    the slot, so they are the owner's writes, not the primary's. `term` is the (owner,
    generation) that holds the window, for the rules that need the term to have ended."""
    if row.get("op") != "UPDATE":
        return ""
    old_placement, new_placement = row.get("old_placement") or "", row.get("new_placement") or ""
    old_status, new_status = row.get("old_status") or "", row.get("new_status") or ""
    sql = " ".join((row.get("query") or "").split())
    changed = set(row.get("changed") or [])
    if new_placement == "granted" and old_placement not in WINDOW_STATES:
        return "grant"
    if old_placement == "granted" and new_placement not in WINDOW_STATES and not row.get("new_grant_slot"):
        return "grant void"
    if changed <= TIMESLOT_COLUMNS and any(p.search(sql) for p in _TIMESLOT_STATEMENTS):
        return "timeslot binding maintenance"
    if changed <= QUOTA_COLUMNS and _QUOTA_STATEMENT.search(sql):
        return "quota reservation write"
    if (old_status in RECLAIMABLE and new_status in TERMINAL and old_placement == "in_window"
            and changed <= RECLAIM_COLUMNS and _RECLAIM_STATEMENT.search(sql) and _RECLAIM_TAIL.search(sql)
            and reclaim_term_ended(row)):
        return "reclaim of a pre-execution row"
    if old_status in TERMINAL and new_status == old_status:
        if old_placement == "in_window" and slot_vacant(row):
            for pattern, columns, rule in _VACANT_SLOT_STATEMENTS:
                if changed <= columns and pattern.search(sql):
                    return rule
        if slot_term_ended_exactly(row):
            if changed <= TAKEOVER_MOVE_COLUMNS and _TAKEOVER_MOVE.search(sql) and row.get("new_slot") == 0:
                return TAKEOVER_MOVE_RULE
            # The finalization writes only once the takeover moved the row to slot 0.
            if row.get("old_slot") == 0 and row.get("new_slot") == 0:
                for pattern, columns in _ARCHIVE_STATEMENTS:
                    if changed <= columns and pattern.search(sql):
                        return "archive finalization takeover"
    return ""


def _opens_window(row: dict, slot: int) -> bool:
    return (row.get("op") != "DELETE" and (row.get("new_placement") or "") in WINDOW_STATES
            and slot in (row.get("new_grant_slot"), row.get("new_slot")))


def _closes_window(row: dict) -> bool:
    return row.get("op") == "DELETE" or (row.get("new_placement") or "") not in WINDOW_STATES


def window_writes(audit: list[dict], slot: int, names: dict[str, str]) -> dict:
    """Who wrote a test row inside each of its windows on `slot`, from the audit trigger's rows
    (committed changes only: a statement that failed, was refused or matched no row leaves none).

    A window opens with a grant to `slot` (or the first write that puts the row in its window on
    `slot`) and closes with the first write that takes placement_state out of 'granted' and
    'in_window' (archive work resolved, the grant voided, or a requeue). Every window is judged,
    so a retry after a voided grant is a second window. The window's term is the (owner,
    generation) its grant names, or the slot holder and execution generation that stamped it.
    Inside it a write is the owner's only when it came from that term's holder, with an unexpired
    lease, at that generation; any other write is a violation unless it is the primary (the
    holder of slot 0) making a write allowed_primary_write names. A write that moves the row off
    `slot` or out of the window is judged the same way, so a non-owner cannot end a window
    unseen. `names` maps client addresses to controller hostnames.
    """
    out: dict = {"opened_at": None, "closed_at": None, "windows": [], "owner_writes": 0, "allowed_primary_writes": [],
                 "violations": [], "inconclusive": [], "writes_outside": 0, "problems": []}
    i = 0
    while i < len(audit):
        start = next((k for k in range(i, len(audit)) if _opens_window(audit[k], slot)), None)
        if start is None:
            out["writes_outside"] += len(audit) - i
            break
        out["writes_outside"] += start - i
        end = next((k for k in range(start + 1, len(audit)) if _closes_window(audit[k])), None)
        inside = audit[start:(end + 1 if end is not None else len(audit))]
        opening = audit[start]
        if (opening.get("new_placement") or "") == "granted" and opening.get("new_grant_owner"):
            term = (opening["new_grant_owner"], opening.get("new_grant_generation"))
        else:
            term = (opening.get("slot_owner") or "", opening.get("new_generation"))
        window = {"opened_at": opening["at"], "closed_at": audit[end]["at"] if end is not None else None,
                  "term_owner": _host(term[0]) or "nobody", "term_generation": term[1], "owner_writes": 0,
                  "allowed_primary_writes": [], "violations": [], "inconclusive": []}
        out["windows"].append(window)
        label = f"slot-{slot} window opened {_clock(opening['at'])}"
        if end is None:
            out["problems"].append(f"the row's {label} had not closed when the audit stopped")
        stamped = None
        taken_over = False  # after an allowed takeover the row is on slot 0 and its writes are the primary's
        for k, row in enumerate(inside):
            writer = names.get(row.get("client") or "", row.get("client") or "unknown")
            moved = (row.get("op") == "DELETE" or (k > 0 and slot not in (row.get("new_slot"), row.get("new_grant_slot")))
                     or (k > 0 and _closes_window(row) and (row.get("new_placement") or "") != "completed"))
            what = {"utc": _clock(row["at"]), "tx_start": _clock(_tx_time(row)), "writer": writer, "owner": _host(row.get("slot_owner")) or "nobody",
                    "change": f"{row.get('old_status')}/{row.get('old_placement')} -> {row.get('new_status')}/{row.get('new_placement')}"
                              + (f" (slot {row.get('new_slot')}, grant slot {row.get('new_grant_slot')})" if moved else ""),
                    "sql": " ".join((row.get("query") or "").split())[:200]}
            owner_problem = owner_write_problem(row, writer, term)
            primary_problem = primary_write_problem(row, writer)
            rule = allowed_primary_write(row, term)
            if taken_over and not primary_problem:
                label_rule = rule or ("archive finalization takeover" if _archive_statement(row)
                                      else "primary write after the takeover")
                window["allowed_primary_writes"].append({**what, "rule": label_rule,
                                                         "primary_generation": row.get("primary_generation")})
            elif not taken_over and not owner_problem:
                window["owner_writes"] += 1
            elif not primary_problem and rule:
                window["allowed_primary_writes"].append({**what, "rule": rule,
                                                         "primary_generation": row.get("primary_generation")})
            else:
                if owner_problem != "not the holder":
                    what["why"] = owner_problem
                elif rule and primary_problem != "not the primary":
                    what["why"] = primary_problem
                maybe = "" if primary_problem else inconclusive_lease_write(row, term)
                if maybe:
                    window["inconclusive"].append({**what, "rule": maybe, "slot_xmin": row.get("slot_xmin"),
                                                   "why": "inconclusive: lease changed during the statement"})
                    rule = maybe
                else:
                    window["violations"].append(what)
            if not taken_over and rule == TAKEOVER_MOVE_RULE and not primary_problem:
                taken_over = True
                window["taken_over_at"] = row["at"]
                continue
            if taken_over:
                if row.get("op") != "DELETE" and (row.get("new_placement") or "") == "in_window" and row.get("new_slot") != 0:
                    out["problems"].append(f"the row moved to slot {row.get('new_slot')} at {_clock(row['at'])} after the "
                                           f"archive takeover of its {label}")
                continue
            if row.get("op") != "DELETE" and (row.get("new_placement") or "") == "in_window":
                if row.get("new_slot") != slot:
                    out["problems"].append(f"the row moved to slot {row.get('new_slot')} at {_clock(row['at'])} inside its {label}")
                elif stamped is None:
                    stamped = row.get("new_generation")
                    if term[1] is not None and stamped != term[1]:
                        out["problems"].append(f"the row was stamped at generation {stamped}, not its grant's {term[1]}, "
                                               f"at {_clock(row['at'])} inside its {label}")
                elif row.get("new_generation") != stamped:
                    out["problems"].append(f"the row's execution generation changed {stamped} -> {row.get('new_generation')} "
                                           f"at {_clock(row['at'])} inside its {label}")
                    stamped = row.get("new_generation")
        for v in window["violations"]:
            out["problems"].append(f"{v['writer']} wrote the row at {v['utc']} inside its {label} "
                                   f"(owner {v['owner']}{'; ' + v['why'] if v.get('why') else ''}; {v['change']}): {v['sql'][:120]}")
        out["owner_writes"] += window["owner_writes"]
        out["allowed_primary_writes"] += window["allowed_primary_writes"]
        out["violations"] += window["violations"]
        out["inconclusive"] += window["inconclusive"]
        if end is None:
            break
        i = end + 1
    if not out["windows"]:
        out["problems"].append(f"the row never entered a window on slot {slot}")
    else:
        out["opened_at"] = out["windows"][0]["opened_at"]
        out["closed_at"] = out["windows"][-1]["closed_at"]
    return out


def long_run_load_problems(series: dict[int, dict[str, int]], alone: range, baseline: range,
                           window: range) -> tuple[list[str], dict]:
    """The long run's load through `window`, from its own generators only: the sources that sent
    while it ran alone (`alone`), so another run's load cannot hide a stall. The same rule as
    progress_problems (no empty second, no 5-second stretch under half of `baseline`'s median)."""
    sources = sources_sending(series, alone)
    if not sources:
        return [f"no generator sent load while the long run ran alone ({_clock(alone.start)}..{_clock(alone.stop)})"], {}
    problems, metrics = progress_problems(source_totals(series, sources), baseline, window)
    return problems, {**metrics, "sources": sorted(sources)}


def sources_sending(series: dict[int, dict[str, int]], seconds: Iterable[int]) -> set[str]:
    return {src for second in seconds for src, n in series.get(second, {}).items() if n}


def source_totals(series: dict[int, dict[str, int]], sources: set[str]) -> dict[int, int]:
    """Requests per second from `sources` only (another run's generators left out)."""
    return {second: sum(n for src, n in by_source.items() if src in sources) for second, by_source in series.items()}


def lost_sources(series: dict[int, dict[str, int]], before: Iterable[int], after: Iterable[int]) -> list[str]:
    """Load sources that sent in some second of `before` and in no second of `after`: the checker's
    I4 rule ("generators that stopped sending"), over windows chosen by the caller."""
    sent_before = {src for second in before for src, n in series.get(second, {}).items() if n}
    sent_after = {src for second in after for src, n in series.get(second, {}).items() if n}
    return sorted(sent_before - sent_after)


REJECTED = "internal peer command rejected"


def peer_rejections(lines: Iterable[str], cap: int = 10) -> list[dict]:
    """`internal peer command rejected` lines (as scenarios._log_lines returns them, "service: stamp
    {json}"), grouped by receiver, command, sender and reason, with the first line of each group."""
    groups: dict[tuple, dict] = {}
    for line in lines:
        service, _, rest = line.partition(": ")
        _, _, payload = rest.partition(" ")
        try:
            entry = json.loads(payload)
        except ValueError:
            continue
        if not isinstance(entry, dict) or entry.get("msg") != REJECTED:
            continue
        key = (service, str(entry.get("command") or ""), str(entry.get("sender_role") or ""),
               str(entry.get("source_controller") or "").split("/", 1)[0], str(entry.get("reason") or ""))
        group = groups.setdefault(key, {"receiver": key[0], "command": key[1], "sender_role": key[2], "sender": key[3],
                                        "reason": key[4], "count": 0, "first": line.strip()[:500]})
        group["count"] += 1
    return sorted(groups.values(), key=lambda g: -g["count"])[:cap]


AUDIT_FIELDS = ("command", "outcome", "sender", "sender_role", "sender_slot", "receiver", "http_status", "reason", "count", "first")


def parse_audit_row(line: str) -> dict | None:
    """One row of AUDIT_SQL: audited peer commands grouped by command, outcome, sender and receiver."""
    parts = line.rstrip("\n").split("\t")
    if len(parts) != 1 + len(AUDIT_FIELDS) or parts[0] != "C":
        return None
    row: dict = dict(zip(AUDIT_FIELDS, parts[1:]))
    try:
        row["count"] = int(row["count"])
        row["first"] = float(row["first"])
    except ValueError:
        return None
    return row


def command_directions(rows: list[dict], versions: dict[str, str]) -> dict[str, dict[str, int]]:
    """Audited peer commands per direction ("<sender role> <old|new> -> <old|new>") and outcome.

    `versions` names each controller hostname's build during the window; a name it lacks counts as "?".
    """
    out: dict[str, dict[str, int]] = {}
    for row in rows:
        direction = (f"{row['sender_role'] or 'unknown'} {versions.get(row['sender'], '?')} -> "
                     f"{versions.get(row['receiver'], '?')}")
        outcomes = out.setdefault(direction, {})
        outcomes[row["outcome"] or "unknown"] = outcomes.get(row["outcome"] or "unknown", 0) + row["count"]
    return out


RETRYABLE_START = (429, 503)


def mixed_start_outcome(attempts: list[int], statuses: list[str], episodes: int, final: str,
                        worker_live: bool = True) -> str:
    """What a pinned start did while the old primary led with worker slots up.

    completed_once         a start was accepted and the run completed with one RUNNING episode;
    started_twice          it entered RUNNING more than once;
    ended_<status>         it ended otherwise (FAILED, STOPPED, ...);
    stuck                  it was accepted, its slot had a live worker, and it had not ended
                           when the watch gave up;
    queued_without_worker  it was accepted and is waiting, but its slot never had a worker;
    refused_retryable      every start was refused with 429/503 and the run never ran;
    refused                a start was refused otherwise and the run never ran.
    """
    accepted = any(code in (200, 202) for code in attempts)
    if episodes > 1:
        return "started_twice"
    if episodes == 1 or "RUNNING" in statuses:
        if final in COMPLETE:
            return "completed_once"
        return f"ended_{final.lower()}" if final in TERMINAL else "stuck"
    if accepted:
        if final in TERMINAL:
            return f"ended_{final.lower()}"
        return "stuck" if worker_live else "queued_without_worker"
    if attempts and all(code in RETRYABLE_START for code in attempts):
        return "refused_retryable"
    return "refused"


def controller_pg_address(service: str) -> str:
    """The address PostgreSQL sees controller-N's connections from: its toxiproxy on the backend network."""
    return f"10.{halab.NET}.0.1{halab.controller_index(service)}"


# --- lab plumbing ------------------------------------------------------------------------------

def _compose_with(override: Path, *args: str, timeout: float = 600) -> subprocess.CompletedProcess:
    """halab.compose with the old-fleet file layered over the lab compose file."""
    base = ["docker", "compose", "-p", halab.PROJECT, "-f", str(halab.COMPOSE_FILE), "-f", str(override)]
    if os.environ.get("HALAB_CONTROLLERS", "") == "4" and "--profile" not in args:
        base += ["--profile", "scaleout-4"]
    if halab.ENV_FILE.exists():
        base += ["--env-file", str(halab.ENV_FILE)]
    env = dict(os.environ, HALAB_NET=str(halab.NET), HALAB_PORT_PREFIX=halab.PORT_PREFIX)
    return halab.run(base + list(args), timeout=timeout, env=env)


def _image_id(ref: str) -> str:
    res = halab.run(["docker", "image", "inspect", "--format", "{{.Id}}", ref], check=False, timeout=20)
    return res.stdout.strip() if res.returncode == 0 else ""


def _container_image_id(service: str) -> str:
    return str((halab.inspect(service) or {}).get("Image") or "")


def _save_logs(run, service: str, label: str) -> str:
    path = run.raw / "logs" / f"{service}.{label}.log"
    path.parent.mkdir(parents=True, exist_ok=True)
    res = subprocess.run(["docker", "logs", "--timestamps", halab.container(service)], stdout=subprocess.PIPE,
                         stderr=subprocess.STDOUT, text=True, timeout=120, check=False)
    path.write_text(halab._redact(res.stdout or ""), encoding="utf-8")
    return path.name


def _build_of(service: str) -> dict:
    status, body = halab.http_json("GET", halab.controller_url(service) + "/api/v1/system/health", timeout=3)
    if status != 200 or not isinstance(body, dict):
        return {"http": status}
    return {k: body.get(k) for k in ("version", "commit", "revision", "build_time")}


def _live_instances() -> list[str]:
    try:
        return halab.psql("SELECT id FROM controller_instances WHERE expires_at > clock_timestamp() ORDER BY id").split()
    except LabError:
        return []


def _db_snapshot() -> dict:
    """Rows worth keeping when a step fails: leases, live instances, open tests, guard, ledger."""
    queries = {
        "leases": "SELECT name, owner_id, generation, expires_at > clock_timestamp(), slot_aware FROM scheduler_leases "
                  "WHERE name = 'controller-execution-leader' OR name LIKE 'controller-execution-slot-%' ORDER BY name",
        "instances": "SELECT id, COALESCE(execution_slot::text, 'null'), state, build_version, build_commit FROM controller_instances "
                     "WHERE expires_at > clock_timestamp() ORDER BY id",
        "open_tests": "SELECT id, status, placement_state, COALESCE(execution_slot, 0), COALESCE(execution_generation, 0) FROM tests "
                      "WHERE status NOT IN ('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED') ORDER BY id",
        "guard": "SELECT id, slot_aware FROM controller_slot_guard_state",
        "ledger": "SELECT version, name, applied_at FROM schema_migrations ORDER BY version DESC LIMIT 4",
        "quota_reservations": "SELECT count(*) FROM test_quota_reservations",
    }
    out: dict = {}
    for key, sql in queries.items():
        try:
            out[key] = [line.split("\t") for line in halab.psql(sql).splitlines()]
        except LabError as err:
            out[key] = {"error": str(err)[-200:]}
    return out


def _wait_controller_ready(service: str, previous: set[str], timeout: float = 150) -> tuple[str, dict]:
    """(new controller instance ID, build) once the recreated controller is live and registered."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        status, _, _ = halab.http("GET", halab.controller_url(service) + "/api/v1/system/health", timeout=2)
        if status == 200:
            fresh = [i for i in _live_instances() if i.startswith(service + "/") and i not in previous]
            if fresh:
                return fresh[0], _build_of(service)
        time.sleep(1)
    return "", {}


def _recreate(service: str) -> None:
    """Recreate one service from the lab compose file alone: the new image (and PEER_ADDR=api)."""
    halab.compose("up", "-d", "--no-build", "--no-deps", "--force-recreate", service, timeout=240)


def _upgrade_controller(run, ctx: dict, service: str, *, stopped: bool = False) -> dict:
    previous = set(_live_instances())
    step: dict = {"service": service}
    if not stopped:
        step["stop"] = {k: v for k, v in faults.term(service, grace=90).items() if k in ("utc", "stop_seconds", "verified")}
    step["old_log"] = _save_logs(run, service, OLD_TAG)
    began = time.time()
    _recreate(service)
    running_image = _container_image_id(service)
    instance, build = _wait_controller_ready(service, previous)
    verified = bool(instance) and running_image == ctx["new_controller_id"]
    halab.record_event("fault", fault="upgrade", service=service, verified=verified, from_image=OLD_CONTROLLER_IMAGE,
                       to_image=ctx["new_controller"], instance=instance, seconds=round(time.time() - began, 1))
    run.mark("controller_upgraded", service=service, instance=instance)
    step.update({"recreated_at": round(began, 3), "ready_seconds": round(time.time() - began, 1), "instance": instance,
                 "image_is_new": running_image == ctx["new_controller_id"], "build": build})
    if not verified:
        step["db"] = _db_snapshot()
        step["log_tail"] = [halab._redact(l)[:400] for l in _log_lines([service], began, "")[-15:]]
        ctx["notes"].setdefault("failed_upgrades", []).append(step)
        raise LabError(f"{service} did not come up on {ctx['new_controller']} within 150 s "
                       f"(image new: {running_image == ctx['new_controller_id']}, instance: {instance or 'none'})")
    return step


def _upgrade_generator(run, ctx: dict, service: str) -> dict:
    stop = faults.term(service, grace=30)
    log = _save_logs(run, service, OLD_TAG)
    began = time.time()
    _recreate(service)
    started = []
    deadline = time.time() + 60
    while time.time() < deadline:
        started = _log_lines([service], began, "apexload generator starting")
        if started and halab.container_state(service).get("running"):
            break
        time.sleep(1)
    image_new = _container_image_id(service) == ctx["new_generator_id"]
    verified = bool(started) and image_new and bool(halab.container_state(service).get("running"))
    halab.record_event("fault", fault="upgrade", service=service, verified=verified, from_image=OLD_GENERATOR_IMAGE,
                       to_image=ctx["new_generator"], seconds=round(time.time() - began, 1))
    if not verified:
        raise LabError(f"{service} did not start on {ctx['new_generator']} (image new: {image_new}, start line: {bool(started)})")
    return {"service": service, "stop_seconds": stop.get("stop_seconds"), "old_log": log,
            "ready_seconds": round(time.time() - began, 1)}


def _wait_edge_ready(timeout: float) -> bool:
    """With scale-out on, the edge sends every path outside the slot routes (settings among them)
    to its `ready` backend, which admits a controller only once its readiness probe passes."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        status, _, _ = halab.http("GET", f"http://127.0.0.1:{halab.port('edge')}/api/v1/system/readiness", timeout=2)
        if status == 200:
            return True
        time.sleep(1)
    return False


def _call(target: str, method: str, path: str, body: dict | None = None, *, timeout: float = 15,
          headers: dict | None = None) -> tuple[int, dict, object]:
    """One API call to a named controller or the edge: (HTTP status, response headers, parsed body)."""
    base = f"http://127.0.0.1:{halab.port('edge')}" if target == "edge" else halab.controller_url(target)
    status, resp_headers, raw = halab.http(method, base + path, body, timeout=timeout, headers=headers)
    try:
        parsed = json.loads(raw) if raw else None
    except ValueError:
        parsed = raw.decode("utf-8", "replace")[:300]
    return status, {k.lower(): v for k, v in (resp_headers or {}).items()}, parsed


def _max_slots(value: int):
    return lambda s: s.setdefault("controller_scaling", {}).update({"max_slots": value})


ROW_SQL = (
    "SELECT 'P', t.id, t.status, COALESCE(t.placement_state, ''), COALESCE(t.execution_slot, 0), "
    "COALESCE(t.execution_generation, 0), COALESCE(t.grant_slot, 0), COALESCE(t.grant_owner_id, ''), "
    "COALESCE(t.grant_generation, 0), COALESCE(t.started_at::text, ''), "
    "(SELECT count(*) FROM test_quota_reservations q WHERE q.test_id = t.id), COALESCE(l.owner_id, ''), COALESCE(l.generation, 0), "
    "extract(epoch from clock_timestamp()) "
    "FROM tests t LEFT JOIN scheduler_leases l ON l.name = CASE WHEN COALESCE(t.execution_slot, 0) = 0 "
    "THEN 'controller-execution-leader' ELSE 'controller-execution-slot-' || t.execution_slot::text END "
    "WHERE t.id IN (@IDS@)"
)


def _poll_rows(test_ids: Iterable[str], seconds: float) -> dict[str, list[dict]]:
    """Each test's ROW_SQL row about twice a second, for `seconds` or until every one has ended and
    left its slot window (placement_state out of 'granted' and 'in_window': archive work resolved)."""
    ids = [i for i in test_ids if _TEST_ID.match(i)]
    out: dict[str, list[dict]] = {i: [] for i in ids}
    if not ids:
        return out
    sql = ROW_SQL.replace("@IDS@", ", ".join(f"'{i}'" for i in ids))
    deadline = time.time() + seconds
    while time.time() < deadline:
        try:
            raw = halab.psql(sql)
        except LabError:
            time.sleep(1)
            continue
        for line in raw.splitlines():
            row = parse_row(line)
            if row and row["id"] in out:
                out[row["id"]].append(row)
        if all(rows and rows[-1]["status"] in TERMINAL and rows[-1]["placement_state"] not in WINDOW_STATES
               for rows in out.values()):
            break
        time.sleep(0.5)
    return out


ROW_AUDIT_TABLE = "halab_u1_row_audit"
ROW_AUDIT_FAILURE_MARK = "halab_u1_row_audit: audit row dropped"
ROW_AUDIT_INSTALL = """
CREATE TABLE IF NOT EXISTS halab_u1_row_audit (
    at double precision, tx_now double precision, xid text, client text, op text, test_id text, watch_slot bigint,
    old_status text, new_status text, old_placement text, new_placement text, old_slot bigint, new_slot bigint,
    old_grant_slot bigint, new_grant_slot bigint, old_generation bigint, new_generation bigint, new_grant_owner text,
    new_grant_generation bigint, slot_owner text, slot_generation bigint, slot_expires double precision,
    slot_acquired double precision, slot_updated double precision, slot_xmin text,
    primary_owner text, primary_generation bigint, primary_expires double precision, changed text, query text);
CREATE TABLE IF NOT EXISTS halab_u1_row_audit_failures (n bigint NOT NULL, last_error text);
INSERT INTO halab_u1_row_audit_failures SELECT 0, NULL WHERE NOT EXISTS (SELECT 1 FROM halab_u1_row_audit_failures);
CREATE OR REPLACE FUNCTION halab_u1_row_audit_fn() RETURNS trigger LANGUAGE plpgsql AS $fn$
DECLARE
    v_rid text;
    v_watch bigint;
    v_slot_owner text;
    v_slot_generation bigint;
    v_slot_expires double precision;
    v_slot_acquired double precision;
    v_slot_updated double precision;
    v_slot_xmin text;
    v_primary_owner text;
    v_primary_generation bigint;
    v_primary_expires double precision;
    v_changed text;
BEGIN
    IF TG_OP = 'DELETE' THEN v_rid := OLD.id; ELSE v_rid := NEW.id; END IF;
    v_watch := CASE v_rid @WATCH@ ELSE NULL END;
    IF v_watch IS NOT NULL THEN
        BEGIN  -- never fail the controller's write: a broken audit row is counted and warned, not raised
            -- The watched slot's lease, not the slot the write puts the row on.
            SELECT l.owner_id, l.generation, extract(epoch from l.expires_at), extract(epoch from l.acquired_at),
                    extract(epoch from l.updated_at), l.xmin::text
                INTO v_slot_owner, v_slot_generation, v_slot_expires, v_slot_acquired, v_slot_updated, v_slot_xmin
                FROM scheduler_leases l WHERE l.name = CASE WHEN v_watch = 0
                THEN 'controller-execution-leader' ELSE 'controller-execution-slot-' || v_watch::text END;
            SELECT l.owner_id, l.generation, extract(epoch from l.expires_at)
                INTO v_primary_owner, v_primary_generation, v_primary_expires
                FROM scheduler_leases l WHERE l.name = 'controller-execution-leader';
            IF TG_OP = 'UPDATE' THEN
                SELECT string_agg(n.key, ',' ORDER BY n.key) INTO v_changed FROM jsonb_each(to_jsonb(NEW)) n
                    WHERE (to_jsonb(OLD) -> n.key) IS DISTINCT FROM n.value;
            END IF;
            IF TG_OP = 'INSERT' THEN
                INSERT INTO halab_u1_row_audit VALUES (extract(epoch from clock_timestamp()), extract(epoch from now()),
                    txid_current()::text, host(inet_client_addr()), TG_OP, v_rid, v_watch, NULL, NEW.status, NULL,
                    NEW.placement_state, NULL, NEW.execution_slot, NULL, NEW.grant_slot, NULL, NEW.execution_generation,
                    NEW.grant_owner_id, NEW.grant_generation, v_slot_owner, v_slot_generation, v_slot_expires, v_slot_acquired, v_slot_updated, v_slot_xmin,
                    v_primary_owner, v_primary_generation, v_primary_expires, NULL, left(current_query(), 1500));
            ELSIF TG_OP = 'UPDATE' THEN
                INSERT INTO halab_u1_row_audit VALUES (extract(epoch from clock_timestamp()), extract(epoch from now()),
                    txid_current()::text, host(inet_client_addr()), TG_OP, v_rid, v_watch, OLD.status, NEW.status,
                    OLD.placement_state, NEW.placement_state, OLD.execution_slot, NEW.execution_slot, OLD.grant_slot,
                    NEW.grant_slot, OLD.execution_generation, NEW.execution_generation, NEW.grant_owner_id,
                    NEW.grant_generation, v_slot_owner, v_slot_generation, v_slot_expires, v_slot_acquired, v_slot_updated, v_slot_xmin, v_primary_owner,
                    v_primary_generation, v_primary_expires, v_changed,
                    left(current_query(), 1500));
            ELSE
                INSERT INTO halab_u1_row_audit VALUES (extract(epoch from clock_timestamp()), extract(epoch from now()),
                    txid_current()::text, host(inet_client_addr()), TG_OP, v_rid, v_watch, OLD.status, NULL,
                    OLD.placement_state, NULL, OLD.execution_slot, NULL, OLD.grant_slot, NULL, OLD.execution_generation,
                    NULL, NULL, NULL, v_slot_owner, v_slot_generation, v_slot_expires, v_slot_acquired, v_slot_updated, v_slot_xmin, v_primary_owner,
                    v_primary_generation, v_primary_expires, NULL,
                    left(current_query(), 1500));
            END IF;
        EXCEPTION WHEN OTHERS THEN
            BEGIN
                UPDATE halab_u1_row_audit_failures SET n = n + 1, last_error = left(SQLERRM, 300);
                RAISE WARNING 'halab_u1_row_audit: audit row dropped for %: %', v_rid, SQLERRM;
            EXCEPTION WHEN OTHERS THEN
                RAISE WARNING 'halab_u1_row_audit: audit row dropped (and not counted) for %: %', v_rid, SQLERRM;
            END;
        END;
    END IF;
    RETURN NULL;
END
$fn$;
DROP TRIGGER IF EXISTS halab_u1_row_audit ON tests;
CREATE TRIGGER halab_u1_row_audit AFTER INSERT OR UPDATE OR DELETE ON tests
    FOR EACH ROW EXECUTE FUNCTION halab_u1_row_audit_fn();
"""
ROW_AUDIT_SQL = (
    "SELECT 'W', at, COALESCE(tx_now::text, ''), xid, COALESCE(client, ''), op, test_id, watch_slot, "
    "COALESCE(old_status, ''), COALESCE(new_status, ''), COALESCE(old_placement, ''), COALESCE(new_placement, ''), "
    "COALESCE(old_slot::text, ''), COALESCE(new_slot::text, ''), COALESCE(old_grant_slot::text, ''), "
    "COALESCE(new_grant_slot::text, ''), COALESCE(old_generation::text, ''), COALESCE(new_generation::text, ''), "
    "COALESCE(new_grant_owner, ''), COALESCE(new_grant_generation::text, ''), COALESCE(slot_owner, ''), "
    "COALESCE(slot_generation::text, ''), COALESCE(slot_expires::text, ''), COALESCE(slot_acquired::text, ''), "
    "COALESCE(slot_updated::text, ''), COALESCE(slot_xmin, ''), COALESCE(primary_owner, ''), "
    "COALESCE(primary_generation::text, ''), COALESCE(primary_expires::text, ''), "
    "COALESCE(changed, ''), translate(COALESCE(query, ''), E'\\t\\n\\r', '   ') "
    "FROM halab_u1_row_audit ORDER BY at"
)
ROW_AUDIT_FAILURES_SQL = "SELECT COALESCE(sum(n), 0), COALESCE(max(last_error), '') FROM halab_u1_row_audit_failures"
ROW_AUDIT_REMOVE = ("DROP TRIGGER IF EXISTS halab_u1_row_audit ON tests; DROP FUNCTION IF EXISTS halab_u1_row_audit_fn(); "
                    "DROP TABLE IF EXISTS halab_u1_row_audit; DROP TABLE IF EXISTS halab_u1_row_audit_failures")
ROW_AUDIT_PRESENT_SQL = (
    "SELECT (SELECT count(*) FROM pg_trigger WHERE tgname = 'halab_u1_row_audit') || ' ' || "
    "(SELECT count(*) FROM pg_proc WHERE proname = 'halab_u1_row_audit_fn') || ' ' || "
    "(SELECT count(*) FROM pg_class WHERE relname IN ('halab_u1_row_audit', 'halab_u1_row_audit_failures'))"
)


def row_audit_watch_case(watch: dict[str, int]) -> str:
    """The `WHEN '<test id>' THEN <slot>` arms of the trigger's watched-slot CASE; ids are
    checked against _TEST_ID, so nothing else reaches the SQL."""
    arms = [f"WHEN '{tid}' THEN {int(slot)}" for tid, slot in watch.items() if _TEST_ID.match(tid)]
    if not arms:
        raise LabError("row audit: no valid test id")
    return " ".join(arms)


# The audit's DDL takes an ACCESS EXCLUSIVE lock on `tests`. Waiting for it would queue every
# controller's write on `tests` behind it, so the DDL gives up quickly instead (same session).
AUDIT_DDL_GUARD = "SET lock_timeout = '5s'; SET statement_timeout = '20s'; "
AUDIT_DDL_MARK = "/* halab_u1_row_audit_ddl */"
AUDIT_DDL_WAITERS_SQL = (
    "SELECT pid, pg_cancel_backend(pid), COALESCE(wait_event_type, ''), round(extract(epoch from clock_timestamp() - query_start)::numeric, 1) "
    "FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND state = 'active' "
    "AND position('" + AUDIT_DDL_MARK + "' in query) > 0"
)


def _audit_ddl(sql: str, what: str, attempts_log: list[dict], tries: int = 3) -> bool:
    """Run the audit's DDL with a short lock and statement timeout in the same session. Before a
    retry, cancel any earlier attempt still running (waiting for its lock), so a retry never
    queues a second lock behind it. Each attempt is recorded. True when one succeeded."""
    for attempt in range(tries):
        cancelled: list[str] = []
        if attempt:
            try:
                cancelled = [line for line in halab.psql(AUDIT_DDL_WAITERS_SQL, timeout=15).splitlines() if line]
            except LabError as err:
                cancelled = [f"unknown: {halab._redact(str(err))[:200]}"]
        error = ""
        try:
            halab.psql(AUDIT_DDL_GUARD + AUDIT_DDL_MARK + " " + sql, timeout=30)
        except LabError as err:
            error = halab._redact(str(err))[:300]
        attempts_log.append({"utc": halab.utc_iso(), "what": what, "error": error, "cancelled_earlier": cancelled})
        if not error:
            return True
        time.sleep(2)
    return False


def _row_audit_install(watch: dict[str, int], notes: dict) -> None:
    """A lab-only AFTER trigger on `tests` that records every committed change of the watched rows
    (test id -> the slot whose window is judged): client address, old and new placement and slot,
    that slot's lease (holder, generation, expiry) and the primary's at that moment, the columns
    changed and the statement. A failed audit insert is counted, not raised. It is removed by
    _row_audit_remove before any controller starts again (a starting controller compares the
    schema with its own)."""
    sql = ROW_AUDIT_INSTALL.replace("@WATCH@", row_audit_watch_case(watch))
    if not _audit_ddl(sql, "install", notes.setdefault("row_audit_ddl", [])):
        raise LabError(f"row audit: install failed: {notes['row_audit_ddl'][-1]}")


def _row_audit_read() -> tuple[list[dict], dict]:
    """The audit rows, and the failed audit inserts: the trigger's counter plus the warnings
    PostgreSQL logged (the fallback when even the counter could not be written)."""
    raw = halab.psql(ROW_AUDIT_SQL, timeout=30)
    rows = [row for row in (parse_row_audit(line) for line in raw.splitlines()) if row]
    counted, last_error = (halab.psql(ROW_AUDIT_FAILURES_SQL, timeout=30).strip().split("\t") + [""])[:2]
    warned = [line for line in _postgres_log() if ROW_AUDIT_FAILURE_MARK in line]
    return rows, {"counted": int(counted or 0), "last_error": halab._redact(last_error)[:300],
                  "logged": len(warned), "log_lines": [halab._redact(x)[:300] for x in warned[:5]]}


def row_audit_failure_problems(failures: dict) -> list[str]:
    if failures.get("counted") or failures.get("logged"):
        return [f"the row audit dropped writes ({failures.get('counted')} counted, {failures.get('logged')} logged; "
                f"last error {failures.get('last_error') or (failures.get('log_lines') or [''])[0]}), so the row's "
                f"writes were not all seen"]
    return []


def _row_audit_present() -> str:
    """'' when no part of the audit is left in the database, else what is (or why it is unknown)."""
    try:
        counts = halab.psql(ROW_AUDIT_PRESENT_SQL, timeout=30).strip()
    except LabError as err:
        return f"unknown ({halab._redact(str(err))[:200]})"
    return "" if counts == "0 0 0" else f"trigger/function/tables left: {counts}"


def _row_audit_remove(notes: dict) -> bool:
    """Drop the audit, retrying, and record each attempt in notes['row_audit_removal']. True
    when nothing of it is left."""
    attempts = notes.setdefault("row_audit_removal", [])
    for _ in range(3):
        _audit_ddl(ROW_AUDIT_REMOVE, "remove", attempts, tries=2)
        left = _row_audit_present()
        attempts.append({"utc": halab.utc_iso(), "left": left})
        if not left:
            return True
    return False


def _controller_names() -> dict[str, str]:
    """Client address PostgreSQL sees -> controller hostname."""
    return {controller_pg_address(name): name for name in halab.ALL_CONTROLLERS}


AUDIT_SQL = (
    "SELECT 'C', COALESCE(resource_id, ''), COALESCE(d->>'outcome', ''), split_part(COALESCE(d->>'source_controller', ''), '/', 1), "
    "COALESCE(d->>'sender_role', ''), COALESCE(d->>'sender_slot', ''), split_part(COALESCE(d->>'target_controller', ''), '/', 1), "
    "COALESCE(d->>'http_status', ''), translate(COALESCE(d->>'reason', ''), E'\\t\\n', '  '), count(*), "
    "round(min(extract(epoch from created_at))::numeric, 3) "
    "FROM (SELECT resource_id, created_at, details_json::jsonb AS d FROM audit_events "
    "WHERE action = 'system.peer_command' AND extract(epoch from created_at) BETWEEN @FROM@ AND @TO@) x "
    "GROUP BY 2, 3, 4, 5, 6, 7, 8, 9 ORDER BY 11"
)


def _audited_commands(start: float, end: float) -> list[dict]:
    """Peer commands the receivers audited (pkg/api auditInternalPeerCommand) in [start, end]."""
    try:
        raw = halab.psql(AUDIT_SQL.replace("@FROM@", f"{start:.3f}").replace("@TO@", f"{end:.3f}"), timeout=20)
    except LabError as err:
        return [{"error": str(err)[:200]}]
    return [row for row in (parse_audit_row(line) for line in raw.splitlines()) if row]


def _target_series(since: int) -> dict[int, dict[str, int]]:
    """Requests the target received per second and source address."""
    status, body = halab.http_json("GET", f"http://127.0.0.1:{halab.port('target')}/__stats?since={since}", timeout=10)
    if status != 200 or not isinstance(body, dict):
        return {}
    return {int(s): {src: int(n) for src, n in (c or {}).items()} for s, c in (body.get("seconds") or {}).items()}


def _rejection_lines(services: Iterable[str], since: float) -> list[str]:
    """Whole `internal peer command rejected` lines ("service: stamp {json}"; _log_lines cuts them at 400 characters)."""
    return [f"{service}: {line}" for service in services for line in _logs_since(service, since).splitlines() if REJECTED in line]


def _target_totals(since: int) -> dict[int, int]:
    status, body = halab.http_json("GET", f"http://127.0.0.1:{halab.port('target')}/__stats?since={since}", timeout=10)
    if status != 200 or not isinstance(body, dict):
        return {}
    return {int(s): sum(c.values()) for s, c in (body.get("seconds") or {}).items()}


def _postgres_log() -> list[str]:
    res = halab.run(["docker", "logs", "--timestamps", halab.container("postgres")], check=False, timeout=60)
    return ((res.stdout or "") + "\n" + (res.stderr or "")).splitlines()


def _redacted(entries: list[dict], cap: int = 20) -> list[str]:
    return [halab._redact(e["line"])[:400] for e in entries[:cap]]


SAMPLE_SQL = (
    "SELECT 'U', COALESCE(l.owner_id, ''), COALESCE(l.generation, 0), "
    "CASE WHEN l.expires_at > clock_timestamp() THEN 1 ELSE 0 END, CASE WHEN l.slot_aware THEN 1 ELSE 0 END, "
    "COALESCE(extract(epoch from l.updated_at), 0), "
    "COALESCE(t.status, ''), COALESCE(t.started_at::text, ''), COALESCE(t.execution_generation, 0), COALESCE(t.execution_slot, 0), "
    "(SELECT count(*) FROM scheduler_leases w WHERE w.name LIKE 'controller-execution-slot-%' AND w.expires_at > clock_timestamp()), "
    "COALESCE((SELECT max(version) FROM schema_migrations), 0), "
    "COALESCE((SELECT CASE WHEN g.slot_aware THEN 1 ELSE 0 END FROM controller_slot_guard_state g WHERE g.id = 1), -1), "
    "(SELECT count(*) FROM test_quota_reservations), extract(epoch from clock_timestamp()) "
    "FROM (SELECT 1) AS one LEFT JOIN scheduler_leases l ON l.name = 'controller-execution-leader' "
    "LEFT JOIN tests t ON t.id = '@TEST_ID@'"
)


class Sampler:
    """Once a second, straight from PostgreSQL: slot 0's lease, the watched run's row, live worker
    leases, the ledger's newest version, the slot guard and the quota reservation count.

    One `docker exec` running psql's \\watch for the whole run (the observer's approach), not one
    exec per sample. Every row is kept (raw/u1_samples.jsonl) for the step evaluations.
    """

    def __init__(self, test_id: str, out: Path) -> None:
        if not _TEST_ID.match(test_id):
            raise LabError(f"unexpected test id {test_id!r}")
        self.sql = SAMPLE_SQL.replace("@TEST_ID@", test_id)
        self.out = out
        self.rows: list[dict] = []
        self.lock = threading.Lock()
        self.stopped = threading.Event()
        self.process: subprocess.Popen | None = None
        self.thread = threading.Thread(target=self._loop, daemon=True)
        self.thread.start()

    def _loop(self) -> None:
        with open(self.out, "a", encoding="utf-8") as journal:
            while not self.stopped.is_set():
                try:
                    self.process = subprocess.Popen(
                        ["docker", "exec", "-i", halab.container("postgres"), "sh", "-c",
                         'PGPASSWORD="$POSTGRES_PASSWORD" PGCONNECT_TIMEOUT=3 psql -h 127.0.0.1 -U apexload -d apexload -qAt -F "\t"'],
                        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
                    self.process.stdin.write(self.sql + " \\watch 1\n")
                    self.process.stdin.close()
                    for line in self.process.stdout:
                        sample = parse_sample(line, time.time())
                        if sample:
                            with self.lock:
                                self.rows.append(sample)
                            journal.write(json.dumps(sample, sort_keys=True) + "\n")
                            journal.flush()
                        if self.stopped.is_set():
                            break
                    self.process.wait(timeout=5)
                except (OSError, subprocess.TimeoutExpired, ValueError):
                    pass
                self.stopped.wait(1.0)

    def samples(self) -> list[dict]:
        with self.lock:
            return list(self.rows)

    def stop(self) -> None:
        self.stopped.set()
        if self.process is not None and self.process.poll() is None:
            self.process.kill()
        self.thread.join(timeout=10)


# --- the scenario ------------------------------------------------------------------------------

def _u1_up(run) -> None:
    """Step 1: the whole fleet on the old images, slot 0 on controller-1, max_slots = 1."""
    # The new images are named as the lab resolves them (lab.image_setting: the shell over lab.env),
    # so the images U1 upgrades to are the ones images_under_test records.
    env = halab.load_env()
    ctx = {"new_controller": lab.image_setting("HALAB_CONTROLLER_IMAGE", env),
           "new_generator": lab.image_setting("HALAB_GENERATOR_IMAGE", env)}
    if not ctx["new_controller"] or not ctx["new_generator"]:
        raise LabError("U1 needs HALAB_CONTROLLER_IMAGE and HALAB_GENERATOR_IMAGE (shell or lab.env)")
    ids = {"old_controller_id": _image_id(OLD_CONTROLLER_IMAGE), "old_generator_id": _image_id(OLD_GENERATOR_IMAGE),
           "new_controller_id": _image_id(ctx["new_controller"]), "new_generator_id": _image_id(ctx["new_generator"])}
    missing = [k for k, v in ids.items() if not v]
    if missing:
        raise LabError(f"U1 needs local images it cannot find: {missing}")
    if ids["old_controller_id"] == ids["new_controller_id"] or ids["old_generator_id"] == ids["new_generator_id"]:
        raise LabError("U1: the old and new images are the same image")
    ctx.update(ids)
    override = run.raw / "compose.u1-old-fleet.yaml"
    override.write_text(json.dumps(override_document(OLD_CONTROLLER_IMAGE, OLD_GENERATOR_IMAGE, halab.ALL_CONTROLLERS,
                                                     halab.GENERATORS), indent=1), encoding="utf-8")
    ctx["override"] = override
    notes = run.notes.setdefault("u1", {})
    ctx["notes"] = notes
    notes["images"] = {"old": {"controller": OLD_CONTROLLER_IMAGE, "generator": OLD_GENERATOR_IMAGE,
                               "controller_id": ids["old_controller_id"], "generator_id": ids["old_generator_id"]},
                       "new": {"controller": ctx["new_controller"], "generator": ctx["new_generator"],
                               "controller_id": ids["new_controller_id"], "generator_id": ids["new_generator_id"]}}
    notes["peer_transport"] = ("APEXLOAD_ENV=development on both versions: plain-HTTP peer hop with the shared HMAC key on the "
                               "API port (old build: PEER_ADDR empty; new build: PEER_ADDR=api); no peer TLS on either")
    run.u1 = ctx

    _compose_with(override, "up", "-d", "--no-build", "--wait", "postgres", "redis", timeout=180)
    # Client addresses in every log line, so an error can be traced to the controller that caused it
    # (controller-N reaches PostgreSQL through toxiproxy-N, 10.<net>.0.1N); lock waits are logged too.
    halab.psql("ALTER SYSTEM SET log_line_prefix = '%m [%p] %r '")
    halab.psql("ALTER SYSTEM SET log_lock_waits = on")
    halab.psql("SELECT pg_reload_conf()")
    _compose_with(override, "up", "-d", "--no-build", "target", "sinks", "edge",
                  "toxiproxy-1", "toxiproxy-2", "toxiproxy-3", "toxiproxy-4",
                  *halab.GENERATORS, PRIMARY, timeout=300)
    leader = lab.wait_for_leader(180)
    if leader != PRIMARY:
        raise LabError(f"U1: expected {PRIMARY} to lead the old fleet, got {leader}")
    if not run.wait_edge(30) or not _wait_edge_ready(60):
        raise LabError("U1: the edge did not route to the old primary within 90 s")
    _update_settings(run, lambda s: s.setdefault("controller_scaling", {}).update({"max_slots": 1}))
    _compose_with(override, "up", "-d", "--no-build", *STANDBYS, timeout=300)
    deadline = time.time() + 120
    while time.time() < deadline:
        live = _live_instances()
        if all(any(i.startswith(name + "/") for i in live) for name in halab.ALL_CONTROLLERS):
            break
        time.sleep(1)
    time.sleep(8)  # a standby that would take a worker slot does so within one contention round
    leases = lab.slot_leases()
    workers = [r for r in leases if r["slot"] >= 1 and r["expires_in"] > 0]
    slot0 = next((r for r in leases if r["slot"] == 0 and r["expires_in"] > 0), None)
    images = {name: _container_image_id(name) == ids["old_controller_id"] for name in halab.ALL_CONTROLLERS}
    images.update({name: _container_image_id(name) == ids["old_generator_id"] for name in halab.GENERATORS})
    notes["step1"] = {"slot0_holder": slot0 and slot0["holder"], "worker_leases": [r["name"] for r in workers],
                      "instances": _live_instances(), "on_old_image": images,
                      "builds": {name: _build_of(name) for name in halab.ALL_CONTROLLERS}}
    if not slot0 or slot0["holder"] != PRIMARY or workers or not all(images.values()):
        raise LabError(f"U1 step 1: old fleet not as intended: slot 0 {slot0 and slot0['holder']}, workers {workers}, "
                       f"old images {images}")
    halab.record_event("lab", action="ready", leader=leader)


class _Via:
    """A run whose API calls go straight to one controller instead of the edge."""

    def __init__(self, run, via: str) -> None:
        self.run, self.via = run, via

    def api(self, method: str, path: str, body: dict | None = None, timeout: float = 10, headers: dict | None = None, **_):
        return self.run.api(method, path, body, via=self.via, timeout=timeout, headers=headers)


def _through_edge_or(run, phase: dict, key: str, action, fallback: str = PRIMARY):
    """Do `action(run_like)` through the edge, as an operator would; if that fails, record why and
    do it against `fallback` directly (the old primary), so that a cross-version forward that
    fails is a finding rather than the end of the repetition."""
    try:
        result = action(run)
        phase.setdefault("api_paths", {})[key] = "edge"
        return result
    except LabError as err:
        phase.setdefault("api_paths", {})[key] = f"edge failed ({halab._redact(str(err))[:200]}); sent to {fallback}"
        return action(_Via(run, fallback))


def _scale_view() -> dict:
    """GET /api/v1/system/controllers through the edge: scale state and the controllers on worker slots."""
    code, _, body = _call("edge", "GET", "/api/v1/system/controllers", timeout=5)
    body = body if isinstance(body, dict) else {}
    state = body.get("scale_state") if isinstance(body.get("scale_state"), dict) else {}
    workers = [c.get("id") for c in body.get("controllers") or [] if isinstance(c, dict) and (c.get("execution_slot") or 0) >= 1]
    return {"http": code, "desired_slots": state.get("desired_slots"), "draining_slots": state.get("draining_slots") or [],
            "manual_drain_slots": state.get("manual_drain_slots") or [], "retired_slots": state.get("retired_slots") or [],
            "worker_instances": workers}


def _wait_one_slot(deadline: float) -> tuple[bool, dict]:
    """The runbook's wait after `max_slots = 1` and the drains: no live worker lease, desired_slots 1,
    no draining, manually drained or retired slot, and no controller on a worker slot."""
    view: dict = {}
    while True:
        workers = [r["name"] for r in lab.slot_leases() if r["slot"] >= 1 and r["expires_in"] > 0]
        view = {**_scale_view(), "live_worker_leases": workers}
        if (not workers and view["desired_slots"] == 1 and not view["draining_slots"] and not view["manual_drain_slots"]
                and not view["retired_slots"] and not view["worker_instances"]):
            return True, view
        if time.time() >= deadline:
            return False, view
        time.sleep(1)


def _other_reservations(test_id: str) -> int:
    return int(halab.psql(f"SELECT count(*) FROM test_quota_reservations WHERE test_id <> '{test_id}'") or 0)


def _mixed_slots_phase(run, sampler: "Sampler", long_test: str, old_owner: str, old_generation: int,
                       deadline: float) -> dict:
    """Step 3b, the procedure violated. The runbook drains to one slot before the roll; an operator
    who skips that, or raises max_slots mid-roll, puts worker slots on new controllers under an
    old primary. Raise max_slots to 3 with the standbys on the new image and the old primary on
    slot 0, record whether new controllers take worker slots and what a pinned start on slot 1
    does, assert that nothing unsafe happens, then go back to one slot as the runbook says.

    Unsafe, and asserted against: the long run or the slot-1 run entering RUNNING twice; the old
    primary losing slot 0; the long run's own generators falling under the load floor or going
    silent (judged per source, without the slot-1 run's load); any controller but the slot-1
    worker writing the slot-1 run's row inside its window, from the grant until its archive work
    is resolved, other than the primary's writes the plan lists (window_writes, from a lab-only
    audit trigger that sees committed changes only); the row changing slot or term inside it; a
    run or a worker slot left stuck; a quota reservation left behind. A slot-1 run that never
    enters its window fails the phase, since then nothing above was tried. A generator claimed by
    two slots is judged over the whole repetition by _final_checks.
    """
    phase: dict = {"versions": {name: ("old" if name == PRIMARY else "new") for name in halab.ALL_CONTROLLERS}}
    run.u1["notes"]["step3b"] = phase  # kept if the phase raises
    versions = phase["versions"]
    phase_start = run.u1["mixed_from"] = time.time()
    run.mark("mixed_slots_begin", deadline_in=round(deadline - phase_start, 1))
    mixed_id = pool_id = None
    rows: list[dict] = []
    try:
        if not _wait_edge_ready(30):
            raise LabError("U1 step 3b: the edge has no ready backend")
        _through_edge_or(run, phase, "max_slots_3", lambda r: _update_settings(r, _max_slots(3)))
        raised_at = time.time()
        run.mark("mixed_max_slots_raised", max_slots=3)
        taken: dict[int, dict] = {}
        while time.time() < min(deadline, raised_at + MIXED_SLOT_WAIT) and not {1, 2} <= set(taken):
            for row in lab.slot_leases():
                if row["slot"] >= 1 and row["expires_in"] > 0 and row["slot"] not in taken:
                    taken[row["slot"]] = {"holder": row["holder"], "build": versions.get(row["holder"], "?"),
                                          "generation": row["generation"], "seconds_after_raise": round(time.time() - raised_at, 1)}
            time.sleep(1)
        phase["worker_slots_taken"] = {str(k): v for k, v in sorted(taken.items())}

        pool_id = _through_edge_or(run, phase, "create_pool",
                                   lambda r: _create_slot_pool(r, "u1-mixed-slot1", 1, [SLOT_POOL_MEMBERS[1]]))
        mixed_id = run.create_test("u1-mixed-slot1-run", duration=MIXED_RUN_SECONDS, vusers=4, groups=2,
                                   assignment={"failover_policy": run.policy, "mode": "pool", "pool_id": pool_id})
        phase["test_id"] = mixed_id
        _row_audit_install({mixed_id: 1}, phase)  # before the start, so the grant is recorded
        watch = _RunsOnceWatch(mixed_id, "U1 step 3b (pinned run on slot 1 under the old primary)")
        attempts: list[dict] = []
        for _ in range(3):  # a client retries a retryable refusal
            code, headers, body = _call("edge", "POST", f"/api/v1/tests/{mixed_id}/start", {}, timeout=30)
            run.mark("start_requested", test_id=mixed_id, http=code)
            text = body if isinstance(body, str) else json.dumps(body)
            attempts.append({"utc": halab.utc_iso(), "http": code, "served_by": headers.get("x-halab-served-by"),
                             "retry_after": headers.get("retry-after"), "body": halab._redact(text or "")[:300]})
            if code in (200, 202) or code not in RETRYABLE_START:
                break
            time.sleep(5)
        phase["start_attempts"] = attempts
        accepted = any(a["http"] in (200, 202) for a in attempts)
        bound = min(MIXED_RUN_SECONDS + 70.0, deadline - DRAIN_BOUND - time.time()) if accepted else 5.0
        rows = _poll_rows([mixed_id], max(5.0, bound)).get(mixed_id, [])
        final = rows[-1]["status"] if rows else ""
        watch_final = watch.finish(run, 5)
        outcome = mixed_start_outcome([a["http"] for a in attempts], watch.seen, watch.episodes, final or watch_final,
                                      worker_live=1 in taken)
        rec = run.test(mixed_id)
        phase.update({"outcome": outcome, "final_status": final, "statuses": watch.seen, "running_episodes": watch.episodes,
                      "pending_reason": rec.get("pending_reason"), "error": halab._redact(str(rec.get("error") or ""))[:300],
                      "execution_slot": rec.get("execution_slot"),
                      "row_first": rows[0] if rows else None, "row_last": rows[-1] if rows else None})
        if watch.episodes:
            run.extra_tests.append(mixed_id)  # it sent load: its archive is part of the repetition's results
        if outcome == "stuck":
            run.failures.append(f"U1 step 3b: the slot-1 run was accepted but had not ended {MIXED_RUN_SECONDS + 70} s later "
                                f"(statuses {watch.seen}, pending {rec.get('pending_reason')})")
        if final in COMPLETE:
            phase["archive_csv_http"] = _wait_archive_csv(run, mixed_id, timeout=45)[0]
            if rec.get("execution_slot") != 1:
                run.failures.append(f"U1 step 3b: the slot-1 run completed on slot {rec.get('execution_slot')}, not slot 1")

        # Who wrote the slot-1 run's row inside its window, from the grant until its archive work is resolved.
        audit_rows, audit_failures = _row_audit_read()
        judged = window_writes(audit_rows, 1, _controller_names())
        phase["row_writes"] = {**judged, "opened_at": judged["opened_at"] and _clock(judged["opened_at"]),
                               "closed_at": judged["closed_at"] and _clock(judged["closed_at"]),
                               "windows": [{**w, "opened_at": _clock(w["opened_at"]),
                                            "closed_at": w["closed_at"] and _clock(w["closed_at"])} for w in judged["windows"]],
                               "audit_failures": audit_failures}
        for problem in row_audit_failure_problems(audit_failures):
            run.failures.append(f"U1 step 3b (slot-1 row ownership): {problem}")
        if judged["opened_at"] is None:
            run.failures.append(f"U1 step 3b checked nothing: the slot-1 run never entered a window on slot 1 "
                                f"(outcome {outcome}, statuses {watch.seen}, worker slots taken {sorted(taken)}, "
                                f"start HTTP {[a['http'] for a in attempts]})")
        else:
            for problem in judged["problems"]:
                run.failures.append(f"U1 step 3b (slot-1 row ownership): {problem}")
            for doubt in judged["inconclusive"]:
                # A write the lab cannot judge is not a pass: the rep fails and says why, so it is re-run.
                run.failures.append(f"U1 step 3b (slot-1 row ownership) inconclusive: {doubt['writer']} wrote the row "
                                    f"at {doubt.get('utc')} while slot 1's lease changed ({doubt.get('rule')})")

        # Clean up what did not run, and the slot-1 pool (worker-owned state), before the drain.
        if final not in TERMINAL:
            if not watch.episodes and final in ("", "DRAFT", "CREATED", "READY"):
                code, _, body = _call("edge", "DELETE", f"/api/v1/tests/{mixed_id}", timeout=15)
                after = "deleted" if code in (200, 204) else run.status_anywhere(mixed_id)
            else:
                code, _, body = _call("edge", "POST", f"/api/v1/tests/{mixed_id}/stop", {}, timeout=15)
                after = run.wait_terminal(45, mixed_id)
            phase["cleanup"] = {"status_before": final, "http": code, "body": str(body)[:200], "after": after}
            if after != "deleted" and after not in TERMINAL:
                run.failures.append(f"U1 step 3b: the slot-1 run is left {after or 'open'} after the cleanup (HTTP {code})")
        code, _, body = _call("edge", "DELETE", f"/api/v1/fleet/pools/{pool_id}", timeout=15)
        phase["pool_delete_http"] = code
        if code not in (200, 204):
            run.failures.append(f"U1 step 3b: deleting the slot-1 pool answered HTTP {code}: {str(body)[:160]}")

        # Back to one slot the way the runbook says: max_slots = 1, drain every worker slot, wait.
        _through_edge_or(run, phase, "max_slots_1", lambda r: _update_settings(r, _max_slots(1)))
        lowered_at = time.time()
        run.mark("mixed_max_slots_lowered", max_slots=1)
        drains = {}
        for slot in (1, 2):
            code, headers, body = _call("edge", "POST", f"/api/v1/system/controllers/slots/{slot}/drain", {}, timeout=10)
            drains[str(slot)] = {"http": code, "served_by": headers.get("x-halab-served-by"), "body": str(body)[:200]}
            if code in (0, 502, 503, 504):  # not answered through the edge: ask the old primary itself
                code, _, body = _call(PRIMARY, "POST", f"/api/v1/system/controllers/slots/{slot}/drain", {}, timeout=10)
                drains[str(slot)]["direct"] = {"http": code, "body": str(body)[:200]}
        phase["drain_requests"] = drains
        one_slot, view = _wait_one_slot(lowered_at + DRAIN_BOUND)
        phase["one_slot"] = {"reached": one_slot, "seconds": round(time.time() - lowered_at, 1), "view": view}
        if not one_slot:
            run.failures.append(f"U1 step 3b: the fleet was not back to one slot {time.time() - lowered_at:.0f} s after "
                                f"max_slots = 1 and the drains: {view}")
        quota_deadline = time.time() + 20
        leftover = _other_reservations(long_test)
        while leftover and time.time() < quota_deadline:
            time.sleep(1)
            leftover = _other_reservations(long_test)
        phase["other_quota_reservations"] = leftover
        if leftover:
            run.failures.append(f"U1 step 3b: {leftover} quota reservation(s) of other runs left after the slot-1 run ended")
    finally:
        if not _row_audit_remove(phase):
            run.failures.append(f"U1 step 3b: the row audit could not be removed: {phase['row_audit_removal'][-1]}")
        phase_end = time.time()
        run.mark("mixed_slots_end")
        phase["window"] = [halab.utc_iso(phase_start), halab.utc_iso(phase_end)]
        # Peer commands across versions, as the receivers audited and logged them.
        audited = _audited_commands(phase_start - 1, phase_end + 1)
        phase["peer_commands"] = {"by_direction": command_directions([r for r in audited if "error" not in r], versions),
                                  "audited": [{**r, "first": _clock(r["first"])} if "first" in r else r for r in audited][:30],
                                  "rejections": peer_rejections(_rejection_lines(halab.ALL_CONTROLLERS, phase_start))}

    samples = sampler.samples()
    for problem in lease_kept_problems(samples, old_owner, old_generation, phase_start, phase_end):
        run.failures.append(f"U1 step 3b (old primary keeps slot 0): {problem}")
    for problem in status_problems(samples, phase_start, phase_end):
        run.failures.append(f"U1 step 3b (the long run keeps running): {problem}")
    load_problems, phase["long_run_load"] = long_run_load_problems(
        _target_series(int(run.t0) - 5), range(int(run.t0) + 12, int(phase_start)),
        range(int(run.t0) + 12, int(run.u1.get("upgrade_window_start") or phase_start)),
        range(int(phase_start) + 1, int(phase_end)))
    for problem in load_problems:
        run.failures.append(f"U1 step 3b (the long run's own load): {problem}")
    return phase


def u1_rolling_upgrade(run) -> None:
    ctx = run.u1
    notes = ctx["notes"]
    sampler: Sampler | None = None
    try:
        # Step 2: a long continue-policy run on slot 0 (no pool: slot 0's own generator, generator-1).
        run.script_id = run.seed_script()
        test_id = run.create_test("u1-rolling-upgrade", duration=U1_DURATION)
        run.test_id = test_id
        (run.raw / "test_id").write_text(test_id, encoding="utf-8")
        sampler = Sampler(test_id, run.raw / "u1_samples.jsonl")
        status, body = run.start_test(test_id)
        if status not in (200, 202):
            raise LabError(f"U1 start failed: HTTP {status} {str(body)[:250]}")
        started = time.time()
        rec = run.test(test_id)
        while time.time() - started < 30 and (rec.get("status") != "RUNNING" or (rec.get("execution_slot") or 0) != 0):
            time.sleep(0.3)
            rec = run.test(test_id)
        if rec.get("status") != "RUNNING":
            raise LabError(f"U1 run did not reach RUNNING within 30 s: {rec.get('status')} {rec.get('pending_reason')}")
        run.t0 = started
        run.mark("run_started", test_id=test_id, policy=run.policy)
        old_lease = lab.lease_row() or {}
        old_owner, old_generation = old_lease.get("owner", ""), int(old_lease.get("generation") or 0)
        notes["step2"] = {"test_id": test_id, "slot0_owner": old_owner, "slot0_generation": old_generation}

        # Step 3: replace the standbys one at a time while the old primary leads the run.
        run.at(20)
        window_start = ctx["upgrade_window_start"] = time.time()
        run.mark("upgrade_window_begin")
        swaps = []
        stopped_at: dict[str, float] = {}
        migrated_at = None
        for index, service in enumerate(STANDBYS):
            stopped_at[service] = time.time()
            swaps.append(_upgrade_controller(run, ctx, service))
            if index == 0:
                ledger = halab.psql("SELECT version, name, extract(epoch from applied_at) FROM schema_migrations "
                                    f"WHERE version >= {OLD_SCHEMA_VERSION} ORDER BY version")
                rows = [line.split("\t") for line in ledger.splitlines()]
                applied = {int(r[0]): float(r[2]) for r in rows if len(r) == 3}
                migrated_at = max((applied[v] for v in NEW_MIGRATIONS if v in applied), default=None)
                notes["migrations"] = {
                    "ledger": [[r[0], r[1], halab.utc_iso(float(r[2]))] for r in rows if len(r) == 3],
                    "applied_by": service,
                    "log_lines": [l[:300] for l in _log_lines([service], swaps[0]["recreated_at"], "applied schema migration")],
                    "peer_warning": [l[:300] for l in _log_lines([service], swaps[0]["recreated_at"], "peer hop is plain HTTP")][:1],
                }
                missing = [v for v in NEW_MIGRATIONS if v not in applied]
                if missing:
                    run.failures.append(f"U1 step 3: the first new controller did not apply migration(s) {missing}")
                time.sleep(15)  # the old primary renews on the migrated schema before the next swap
            else:
                time.sleep(5)
        window_end = time.time()
        run.mark("upgrade_window_end")
        samples = sampler.samples()
        step3: dict = {"swaps": swaps, "window": [halab.utc_iso(window_start), halab.utc_iso(window_end)]}
        lease_problems = lease_kept_problems(samples, old_owner, old_generation, window_start, window_end,
                                             renewed_after=migrated_at)
        run_problems = status_problems(samples, window_start, window_end)
        totals = _target_totals(int(run.t0) - 5)
        load_problems, load_metrics = progress_problems(
            totals, range(int(run.t0) + 12, int(window_start)), range(int(window_start) + 1, int(window_end)))
        windows = {controller_pg_address(PRIMARY): [(window_start, window_end)]}
        for service in STANDBYS[1:]:
            windows.setdefault(controller_pg_address(service), []).append((window_start, stopped_at[service]))
        pg_log = _postgres_log()
        old_errors = pg_errors(pg_log, windows)
        new_windows = {controller_pg_address(s): [(stopped_at[s], window_end)] for s in STANDBYS}
        step3.update({
            "lease_problems": lease_problems, "run_problems": run_problems, "load": load_metrics, "load_problems": load_problems,
            "old_controller_pg_errors": _redacted(old_errors),
            "new_controller_pg_errors": _redacted(pg_errors(pg_log, new_windows)),
            "lock_waits": [halab._redact(l)[:300] for l in pg_log if "still waiting for" in l or "acquired ExclusiveLock" in l][:10],
            "old_primary_error_logs": [l[:400] for l in _log_lines([PRIMARY], window_start, '"level":"ERROR"')][:10],
            "renewals_after_migration": len({s["renewed_at"] for s in samples
                                             if migrated_at and window_start <= s["t"] <= window_end
                                             and s["owner"] == old_owner and s["renewed_at"] > migrated_at}),
            "builds": {name: _build_of(name) for name in halab.ALL_CONTROLLERS},
        })
        notes["step3"] = step3
        for problem in lease_problems:
            run.failures.append(f"U1 step 3 (old primary keeps its lease): {problem}")
        for problem in run_problems + load_problems:
            run.failures.append(f"U1 step 3 (run keeps making progress): {problem}")
        if old_errors:
            run.failures.append(f"U1 step 3: PostgreSQL logged {len(old_errors)} error(s) from old controllers, first: "
                                f"{halab._redact(old_errors[0]['message'])[:200]}")

        # Step 3b, the procedure violated: worker slots under the old primary, then drained back to one.
        _mixed_slots_phase(run, sampler, test_id, old_owner, old_generation, deadline=run.t0 + U1_DURATION - HANDOFF_RESERVE)

        # The audit trigger must be gone before any controller restarts (it compares the schema).
        left = _row_audit_present()
        if left:
            notes.setdefault("step3b", {})["row_audit_before_step4"] = left
            raise LabError(f"U1: the step 3b row audit is still in the database before step 4: {left}")

        # Step 4: SIGTERM the old primary; a new controller takes slot 0 and adopts the run.
        remaining = run.t0 + U1_DURATION - time.time()
        if run.status_anywhere(test_id) != "RUNNING" or remaining < 60:
            raise LabError(f"U1: the run is not RUNNING with a minute to go before the handoff ({remaining:.0f} s left)")
        run.mark("leader_loss", controller=PRIMARY, slot=0)
        term_at = time.time()
        stop = faults.term(PRIMARY, grace=90)
        new_holder = _wait_new_slot_term(run, 0, old_generation, timeout=120)
        new_lease = lab.lease_row() or {}
        step4: dict = {"term": {k: stop.get(k) for k in ("utc", "stop_seconds", "verified")}, "new_holder": new_holder,
                       "new_owner": new_lease.get("owner"), "new_generation": new_lease.get("generation")}
        notes["step4"] = step4
        if not new_holder:
            step4["db"] = _db_snapshot()
            raise LabError("U1 step 4: no controller took slot 0 within 120 s of the old primary's SIGTERM")
        step4["new_holder_on_new_image"] = _container_image_id(new_holder) == ctx["new_controller_id"]
        if not step4["new_holder_on_new_image"]:
            run.failures.append(f"U1 step 4: slot 0 went to {new_holder}, which does not run the new image")
        claimed = {}
        deadline = time.time() + 90
        while time.time() < deadline:
            claimed = _generator_epoch("generator-1")
            if claimed.get("owner") == new_lease.get("owner"):
                break
            time.sleep(1)
        step4["generator_1_epoch"] = claimed
        step4["adopted_seconds"] = round(time.time() - term_at, 1)
        if claimed.get("owner") != new_lease.get("owner"):
            run.failures.append(f"U1 step 4: the new primary did not claim the run's generator within 90 s "
                                f"(generator-1 names {claimed.get('owner') or 'nobody'})")
        old_pg_shutdown = pg_errors(_postgres_log(), {controller_pg_address(PRIMARY): [(term_at, time.time())]})
        step4["old_primary_pg_errors_during_shutdown"] = _redacted(old_pg_shutdown)
        step4["controller_1"] = _upgrade_controller(run, ctx, PRIMARY, stopped=True)
        final = run.wait_terminal(max(60.0, run.t0 + U1_DURATION - time.time()) + 170, test_id)
        terminal_at = time.time()
        time.sleep(2)
        sampler.stop()
        samples = sampler.samples()
        once_problems, once = single_start_problems(samples)
        record = run.test(test_id)
        failovers = (record.get("continuity") or {}).get("failovers") or []
        step4.update({"final_status": final, "runs_once": once, "failovers": len(failovers),
                      "failover_generations": [f.get("generation") for f in failovers if isinstance(f, dict)]})
        for problem in once_problems:
            run.failures.append(f"U1 step 4 (exactly one start): {problem}")
        step4["adopting_generations"] = adopting_generations(samples)
        if len(once["slot0_generations_while_running"]) > 1 and len(step4["adopting_generations"]) < 2:
            run.failures.append(f"U1 step 4: slot 0 changed term ({once['slot0_generations_while_running']}) while the run "
                                f"ran, but no term adopted it (execution generations {step4['adopting_generations']})")
        for problem in failover_problems(failovers, step4["adopting_generations"]):
            run.failures.append(f"U1 step 4 (failover recorded): {problem}")
        # The checker's I4 source rule, kept for the long run's own generators (U1 sets
        # sources_may_change because step 3b's slot-1 run starts and ends inside the window).
        end = int(min(terminal_at, run.t0 + U1_DURATION)) - 3
        before = range(int(run.t0) + 12, int(ctx.get("mixed_from") or term_at))
        lost = lost_sources(_target_series(int(run.t0) - 5), before, range(end - 9, end + 1))
        step4["long_run_sources_lost"] = lost
        if lost:
            run.failures.append(f"U1 step 4: the long run's generator(s) {lost} stopped sending before the run ended")
        if final not in COMPLETE:
            run.failures.append(f"U1 step 4: the run ended {final or 'without a terminal status'}, not COMPLETE")
        notes["guard_timeline"] = transitions(samples, ("schema_version", "guard_slot_aware", "slot0_slot_aware", "generation"))

        # Step 5: generators onto the new image with no run active, then three slots.
        csv_status, _ = _wait_archive_csv(run, test_id, timeout=90)
        open_runs = halab.psql("SELECT count(*) FROM tests WHERE status NOT IN "
                               "('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED')")
        step5: dict = {"archive_csv_http": csv_status, "open_runs_before": int(open_runs or 0)}
        notes["step5"] = step5
        if int(open_runs or 0):
            raise LabError(f"U1 step 5: {open_runs} run(s) still open before the generator upgrade")
        step5["generators"] = [_upgrade_generator(run, ctx, name) for name in halab.GENERATORS]
        _wait_edge_ready(60)
        step5["scale_state_before"] = _scale_view()
        _update_settings(run, _max_slots(3))
        run.mark("max_slots_raised", max_slots=3)
        try:
            holders = _wait_slot_holders(run, (0, 1, 2), timeout=150)
        except LabError as err:
            step5["db"] = _db_snapshot()
            raise LabError(f"U1 step 5: {err}") from err
        step5["slot_holders"] = holders
        if len(set(holders.values())) != 3:
            run.failures.append(f"U1 step 5: slots 0..2 are not held by three controllers: {holders}")
        standbys = [n for n in halab.ALL_CONTROLLERS if n not in holders.values()]
        step5["standbys"] = standbys
        if len(standbys) != 1:
            run.failures.append(f"U1 step 5: expected one standby in reserve, got {standbys}")
        # The same row audit as step 3b, for comparison (recorded, not judged): who writes a
        # worker's row inside its window when every controller runs the new build?
        pinned, watches = {}, {}
        for slot in (1, 2):
            pool = _create_slot_pool(run, f"u1-slot{slot}", slot, [SLOT_POOL_MEMBERS[slot]])
            pinned[slot] = run.create_test(f"u1-slot{slot}-run", duration=30, vusers=4, groups=2,
                                           assignment={"failover_policy": run.policy, "mode": "pool", "pool_id": pool})
            run.extra_tests.append(pinned[slot])
        try:
            _row_audit_install({tid: slot for slot, tid in pinned.items()}, step5)
            for slot in (1, 2):
                watches[slot] = _start_pinned(run, pinned[slot], f"u1-slot{slot}-run", slot)
            _poll_rows(pinned.values(), 120)
            results = {slot: watches[slot].finish(run, 30) for slot in pinned}
            audit, step5["audit_failures"] = _row_audit_read()
        finally:
            if not _row_audit_remove(step5):
                run.failures.append(f"U1 step 5: the row audit could not be removed: {step5['row_audit_removal'][-1]}")
        names = _controller_names()
        step5["all_new_row_writes"] = {
            str(slot): {k: v for k, v in window_writes([r for r in audit if r["test_id"] == tid], slot, names).items()
                        if k in ("owner_writes", "allowed_primary_writes", "violations", "problems")}
            for slot, tid in pinned.items()}
        for problem in row_audit_failure_problems(step5["audit_failures"]):
            run.failures.append(f"U1 step 5 (row ownership): {problem}")
        for slot, judged5 in step5["all_new_row_writes"].items():
            for problem in judged5.get("problems", []):
                run.failures.append(f"U1 step 5 (slot-{slot} row ownership): {problem}")
        step5["pinned_runs"] = {str(slot): {"test_id": pinned[slot], "status": results[slot]} for slot in pinned}
        for slot, final_status in results.items():
            if final_status not in COMPLETE:
                run.failures.append(f"U1 step 5: the pinned run on slot {slot} ended {final_status or 'open'}, not COMPLETE")
            else:
                _wait_archive_csv(run, pinned[slot], timeout=60)
        step5["builds"] = {name: _build_of(name) for name in halab.ALL_CONTROLLERS}

        # Step 6: an old-image controller against the migrated database.
        notes["rollback_probe"] = _rollback_probe(run, ctx)

        _final_checks(run, ctx)
    finally:
        if sampler is not None:
            sampler.stop()


def _start_pinned(run, test_id: str, name: str, slot: int) -> _RunsOnceWatch:
    """Start a run created on `slot`'s pool, watched for a second start from before its first."""
    watch = _RunsOnceWatch(test_id, f"u1-slot{slot}")
    status, body = run.start_test(test_id)
    if status not in (200, 202):
        raise LabError(f"start {name} failed: HTTP {status} {str(body)[:250]}")
    deadline = time.time() + 45
    rec = run.test(test_id)
    while time.time() < deadline and (rec.get("status") != "RUNNING" or rec.get("execution_slot") != slot):
        time.sleep(0.5)
        rec = run.test(test_id)
    if rec.get("status") != "RUNNING" or rec.get("execution_slot") != slot:
        raise LabError(f"U1 step 5: {name} did not reach RUNNING on slot {slot} within 45 s: status={rec.get('status')} "
                       f"slot={rec.get('execution_slot')} reason={rec.get('pending_reason')}")
    return watch


def _rollback_probe(run, ctx: dict) -> dict:
    """Start one controller on the OLD image against the migrated database and record what it does."""
    env = halab.load_env()
    name = f"{halab.PROJECT}-u1-rollback-probe"
    net = halab.NET
    peer_key = Path(os.environ.get("HALAB_PEER_KEY_FILE") or halab.STATE_DIR / "peer.key")
    secrets = {
        "APEXLOAD_DATABASE_URL": f"postgres://apexload:{env['HALAB_POSTGRES_PASSWORD']}@postgres:5432/apexload?sslmode=disable",
        "APEXLOAD_REDIS_URL": f"redis://:{env['HALAB_REDIS_PASSWORD']}@redis:6379/0",
        "APEXLOAD_WRAPPING_MASTER_KEY": env["HALAB_WRAPPING_KEY"],
    }
    plain = {
        "APEXLOAD_ENV": "development", "APEXLOAD_ADDR": "0.0.0.0:8080", "APEXLOAD_METRICS_ADDR": ":9091",
        "APEXLOAD_CONTROLLER_HA": "true", "APEXLOAD_CONTROLLER_SCALE_OUT": "true", "APEXLOAD_CONTROLLER_AUTOSCALING": "false",
        "APEXLOAD_CONTROLLER_MAX_SLOTS": os.environ.get("HALAB_MAX_SLOTS", "3"),
        "APEXLOAD_CONTROLLER_STANDBYS": os.environ.get("HALAB_STANDBYS", "1"),
        "APEXLOAD_CONTROLLER_PEER_KEY_FILE": "/run/secrets/peer_key", "APEXLOAD_CONTROLLER_PEER_HEADER_TIMEOUT": "4s",
        "APEXLOAD_CONTROLLER_INTERNAL_ADDR": f"10.{net}.10.40:8080",
        "APEXLOAD_STORE": "postgres", "APEXLOAD_DATABASE_MAX_OPEN_CONNS": "32", "APEXLOAD_DATABASE_MAX_IDLE_CONNS": "10",
        "APEXLOAD_CACHE_BACKEND": "redis", "APEXLOAD_REDIS_KEY_PREFIX": "apexload:halab", "APEXLOAD_REDIS_TIMEOUT": "2s",
        "APEXLOAD_REDIS_FANOUT_CHANNEL": "telemetry:fanout",
        "APEXLOAD_GENERATORS": os.environ.get("HALAB_GENERATORS", SCALEOUT_3SLOT_GENS), "APEXLOAD_GENERATOR_TIMEOUT": "5s",
        "APEXLOAD_ARCHIVE_DIR": "/data/archives", "APEXLOAD_ARCHIVE_STAGING_DIR": "/data/archives/_object_staging",
        "APEXLOAD_EXPORT_DIR": "/data/exports", "APEXLOAD_ARCHIVE_READER_CACHE_DIR": "/tmp/apexload-archive-read-cache",
        "APEXLOAD_FLEET_ID": "halab", "APEXLOAD_ALLOW_PRIVATE_WEBHOOKS": "true", "APEXLOAD_NOTIFICATIONS_ALLOW_INSECURE_HTTP": "true",
    }
    ledger_sql = "SELECT version, name, applied_at FROM schema_migrations ORDER BY version DESC LIMIT 3"
    probe: dict = {"image": OLD_CONTROLLER_IMAGE, "hostname": PROBE_HOSTNAME,
                   "ledger_before": [l.split("\t") for l in halab.psql(ledger_sql).splitlines()],
                   "leases_before": {r["slot"]: [r["owner"], r["generation"]] for r in lab.slot_leases() if r["expires_in"] > 0}}
    args = ["docker", "create", "--name", name, "--hostname", PROBE_HOSTNAME,
            "--label", f"com.docker.compose.project={halab.PROJECT}", "--label", "halab.u1=rollback-probe",
            "--init", "--user", "65532:65532", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
            "--tmpfs", "/tmp", "--network", halab.network("backend"), "--ip", f"10.{net}.0.40",
            "-v", f"{halab.PROJECT}_controller-shared:/data", "-v", f"{peer_key}:/run/secrets/peer_key:ro"]
    for key, value in plain.items():
        args += ["-e", f"{key}={value}"]
    for key in secrets:
        args += ["-e", key]  # the value comes from this process's environment, never the argument list
    args.append(OLD_CONTROLLER_IMAGE)
    halab.run(["docker", "rm", "-f", name], check=False, timeout=30)
    try:
        halab.run(args, env=dict(os.environ, **secrets), timeout=60)
        halab.run(["docker", "network", "connect", "--ip", f"10.{net}.10.40", halab.network("front"), name], timeout=30)
        halab.run(["docker", "network", "connect", "--ip", f"10.{net}.1.40", halab.network("ctl-1"), name], timeout=30)
        started = time.time()
        halab.run(["docker", "start", name], timeout=30)
        run.mark("rollback_probe_started", image=OLD_CONTROLLER_IMAGE)
        running, exit_code = True, None
        while time.time() - started < 45:
            res = halab.run(["docker", "inspect", "--format", "{{.State.Running}} {{.State.ExitCode}}", name], check=False, timeout=15)
            state, _, code = res.stdout.strip().partition(" ")
            running = state == "true"
            exit_code = int(code) if code.lstrip("-").isdigit() else None
            if not running:
                break
            time.sleep(1)
        logs = subprocess.run(["docker", "logs", "--timestamps", name], stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                              text=True, timeout=60, check=False).stdout or ""
        logs = halab._redact(logs)
        (run.raw / "logs").mkdir(exist_ok=True)
        (run.raw / "logs" / f"{PROBE_HOSTNAME}.{OLD_TAG}.log").write_text(logs, encoding="utf-8")
        outcome = classify_rollback_probe(running, exit_code, logs)
        lines = logs.splitlines()
        probe.update({
            "outcome": outcome, "running_after_s": round(time.time() - started, 1), "exit_code": exit_code,
            "log_lines": [l[:600] for l in lines if '"level":"ERROR"' in l or "refused" in l.lower()][:8] or [l[:600] for l in lines[-6:]],
            "instances": [i for i in _live_instances() if i.startswith(PROBE_HOSTNAME + "/")],
            "leases_after": {r["slot"]: [r["owner"], r["generation"]] for r in lab.slot_leases() if r["expires_in"] > 0},
            "pg_errors": _redacted(pg_errors(_postgres_log(), {f"10.{net}.0.40": [(started - 1, time.time())]})),
            "ledger_after": [l.split("\t") for l in halab.psql(ledger_sql).splitlines()],
        })
    finally:
        halab.run(["docker", "rm", "-f", name], check=False, timeout=30)
        run.mark("rollback_probe_removed")
    # The old build's start-up ledger check (de1609661 schema_baseline.go) refuses a database whose
    # newest migration is above its own (116): that is the outcome the code makes certain.
    newest = max((int(r[0]) for r in probe["ledger_after"] if r and r[0].isdigit()), default=0)
    if probe["outcome"] != "refused_schema_version":
        run.failures.append(f"U1 step 6: an old-image controller against schema {newest} did not refuse to start "
                            f"(outcome {probe['outcome']}, exit {probe['exit_code']})")
    elif not any(f"version {newest} is newer than supported version {OLD_SCHEMA_VERSION}" in l for l in probe["log_lines"]):
        run.failures.append(f"U1 step 6: the refusal does not name schema {newest} against {OLD_SCHEMA_VERSION}: {probe['log_lines'][:2]}")
    if probe["instances"]:
        run.failures.append(f"U1 step 6: the old-image controller registered {probe['instances']}")
    if probe["leases_after"] != probe["leases_before"]:
        run.failures.append(f"U1 step 6: slot leases changed while the old-image controller ran: "
                            f"{probe['leases_before']} -> {probe['leases_after']}")
    return probe


def _final_checks(run, ctx: dict) -> None:
    notes = ctx["notes"]
    final: dict = {}
    open_tests = [l.split("\t") for l in halab.psql(
        "SELECT id, status FROM tests WHERE status NOT IN ('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED')"
    ).splitlines() if l.strip()]
    final["open_tests"] = open_tests
    if open_tests:
        run.failures.append(f"U1: {len(open_tests)} test(s) left open: {open_tests[:3]}")
    reservations = -1
    deadline = time.time() + 30
    while time.time() < deadline:
        reservations = int(halab.psql("SELECT count(*) FROM test_quota_reservations") or 0)
        if reservations == 0:
            break
        time.sleep(1)
    final["quota_reservations"] = reservations
    if reservations:
        run.failures.append(f"U1: {reservations} quota reservation(s) left behind")
    claims = generator_claim_violations(read_timeline(run.raw / "timeline.jsonl"), SCALEOUT_3SLOT_GEN_SLOTS)
    final["generator_claims"] = {k: claims[k] for k in ("violations", "readings", "claimed_readings", "claimed_by", "problems")}
    for problem in claims["problems"]:
        run.failures.append(f"U1 generator lineage: {problem}")
    if not claims["claimed_readings"]:
        run.failures.append("U1 generator lineage: no generator epoch was ever read with an owner (nothing proven)")
    rows = []
    for line in halab.psql("SELECT name, owner_id, CASE WHEN expires_at > clock_timestamp() THEN 1 ELSE 0 END FROM scheduler_leases "
                           "WHERE name = 'controller-execution-leader' OR name LIKE 'controller-execution-slot-%' ORDER BY name").splitlines():
        lease, owner, live = line.split("\t")
        slot = 0 if lease == "controller-execution-leader" else int(lease.rsplit("-", 1)[1])
        rows.append((slot, owner, live == "1"))
    running = {name for name in halab.ALL_CONTROLLERS if halab.container_state(name).get("running")}
    end_problems = end_state_violations(rows, set(_live_instances()), running, (0, 1, 2))
    final["end_state"] = {"leases": rows, "running": sorted(running), "problems": end_problems}
    for problem in end_problems:
        run.failures.append(f"U1 end state: {problem}")
    final["all_on_new_image"] = {name: _container_image_id(name) == (ctx["new_controller_id"] if name.startswith("controller")
                                                                     else ctx["new_generator_id"])
                                 for name in (*halab.ALL_CONTROLLERS, *halab.GENERATORS)}
    if not all(final["all_on_new_image"].values()):
        run.failures.append(f"U1: services not on the new image at the end: "
                            f"{[n for n, ok in final['all_on_new_image'].items() if not ok]}")
    notes["final"] = final


# sources_may_change: step 3b's slot-1 run (generator-2) starts and ends inside the long run's
# window, which I4 would report as a generator that stopped sending; step 4 applies the same rule
# to the long run's own generators (lost_sources).
# No forbidden_slot0_controller, so the checker's S10 reports NA. S10 judges an earlier build that is
# not slot-aware (S12's 68daa63d6), which the database guard keeps off slot 0 while worker slots live.
# U1 has no such controller: de1609661 is slot-aware, and in step 3b it holds slot 0 with workers live
# by design, which U1 judges itself; the rollback probe exits at its schema check before it reaches a
# lease or a generator, so naming it would make S10 pass without anything to contend.
register(Scenario(
    "U1", "Mixed-version rolling upgrade from main (de1609661): old primary leads through migrations 117-120, "
          "worker slots under the old primary (procedure violated, then drained), handoff to the new build, "
          "generators, three slots, old-image rollback probe",
    u1_rolling_upgrade, policies=("continue",), reps=1, needs_run=False, watch_quiet=False, custom_up=_u1_up,
    settle=5, load={"duration": U1_DURATION, "quiet": 5},
    prepare=prepare_scaleout(max_slots=3, standbys=1, controllers=4, generators=SCALEOUT_3SLOT_GENS),
    expect={"scaleout": True, "generator_slots": SCALEOUT_3SLOT_GEN_SLOTS, "terminal": list(COMPLETE),
            "load": "continuous", "leader_loss": True, "watched_slot": 0, "docker_heavy": True,
            "allowed_open_statuses": [], "sources_may_change": True},
))
