#!/usr/bin/env python3
"""T08 - Safety-exit journal survives restarts (local certification matrix, workstream 1).

A single controller (HA off, PostgreSQL) runs a script whose VUsers will not
stop within the generator's 5 s abandon drain: each VUser's teardown step is a
request the target holds open for 25 s. Teardown runs on its own 30 s context
that a hard stop does not cancel (pkg/engine/teardown.go), which is the
realistic case of a logout call to a hung server. The controller's
link to the generator is cut, so run supervision cannot renew. The generator must
expire supervision, escalate because the VUser does not stop, record a safety
exit and exit non-zero. After the link is restored and both processes restart,
the inventory must still show the exact safety exit; after a second incident,
both. The generator's state volume is kept throughout one repetition.

The card names reason controller_supervision_lost, which is what generation-zero
run supervision records. A controller holding a positive execution generation
(HA, or a single controller with the standalone execution term) usually lets
the generator's execution epoch lapse first, and the safety exit then records
execution_fence_unquiesced. Both are accepted and the observed one is recorded.
`--ha` runs the same test with HA on.

  t08_safety_exit_journal.py [--reps 3] [--first-rep 1]
"""
from __future__ import annotations

import argparse
import json
import subprocess
import sys
import time

import certlab
import faults
from certlab import LabError, halab

OVERLAYS = [halab.LAB_DIR / "compose.single-controller.yaml"]
ENV = {"HALAB_GENERATORS": "gen-1:9091", "CERT_CONTROLLER_HA": "false"}
SERVICES = ["postgres", "redis", "toxiproxy-1", "target", "generator-1", "controller-1"]
TEARDOWN_HOLD_MS = 25_000


def generator_log() -> str:
    result = halab.run(["docker", "logs", "--timestamps", halab.container("generator-1")], check=False, timeout=60)
    return result.stdout + result.stderr


def watch_die_events() -> subprocess.Popen:
    """Subscribe to the generator's die events from now on.

    Docker keeps only a bounded event history, and the lab's health-check exec events push a
    die event out of it within minutes, so a query after the fact can miss the exit."""
    return subprocess.Popen(["docker", "events", "--filter", f"container={halab.container('generator-1')}",
                             "--filter", "event=die", "--format", "{{json .}}"],
                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)


def die_events(watcher: subprocess.Popen) -> list[dict]:
    watcher.terminate()
    try:
        stdout, _ = watcher.communicate(timeout=10)
    except subprocess.TimeoutExpired:
        watcher.kill()
        stdout, _ = watcher.communicate()
    out = []
    for line in stdout.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        out.append({"t": event.get("time"), "exit_code": event.get("Actor", {}).get("Attributes", {}).get("exitCode")})
    return out


def inventory_exits() -> list[dict]:
    status, body = certlab.api("GET", "/api/v1/system/inventory", timeout=15)
    if status != 200 or not isinstance(body, dict):
        return [{"http": status}]
    exits = []
    for generator in body.get("generators") or []:
        for entry in generator.get("safety_exits") or []:
            exits.append(dict(entry, generator=generator.get("generator_id") or generator.get("target")))
    return exits


# What the generator logs when it loses its controller, and when the drain escalates, by path:
# generation-zero run supervision, or a positive generation's execution epoch.
LOST_MARKERS = ("generator_run_supervision_expired", "generator_execution_epoch_expired")
ESCALATED_MARKERS = ("generator_run_abandon_escalated", "generator_execution_drain_escalated")
# Safety-exit reasons that record a lost controller (run_supervision.go).
LOST_CONTROLLER_REASONS = {"controller_supervision_lost", "execution_fence_unquiesced"}


def generator_lines_since(since: float) -> list[str]:
    """Generator log lines stamped at or after `since` (Docker's own --timestamps prefix).

    Selecting by time, not by offset into the text, stays correct across container restarts and
    when stdout and stderr interleave."""
    import datetime as dt
    out = []
    for line in generator_log().splitlines():
        stamp = line.split(" ", 1)[0]
        try:
            when = dt.datetime.fromisoformat(stamp[:26].rstrip("Z") + "+00:00").timestamp()
        except ValueError:
            continue
        if when >= since:
            out.append(line)
    return out


def wait_any(markers: tuple[str, ...], since: float, timeout: float) -> str:
    deadline = time.time() + timeout
    while time.time() < deadline:
        text = "\n".join(generator_lines_since(since))
        for marker in markers:
            if marker in text:
                return marker
        time.sleep(2)
    return ""


def restart_both(rep: certlab.Rep, label: str) -> None:
    # The generator's restart policy may already have brought it back after its safety exit;
    # restart it again so this step is an explicit restart of both processes.
    halab.run(["docker", "restart", "-t", "10", halab.container("generator-1")], timeout=120)
    halab.run(["docker", "restart", "-t", "30", halab.container("controller-1")], timeout=120)
    rep.meta.setdefault("restarts", []).append({"label": label, "ready_s": round(certlab.wait_ready(), 1)})
    # Give discovery time to reconnect and read the generator's inventory.
    deadline = time.time() + 60
    while time.time() < deadline and not [e for e in inventory_exits() if "test_id" in e]:
        time.sleep(2)


def incident(rep: certlab.Rep, n: int, script_id: str) -> dict:
    """One run whose VUsers hang, a cut link, and the generator's safety exit."""
    status, body = certlab.create_test({"name": f"t08-incident-{n}", "duration": "600s",
                                        "groups": [{"name": "g1", "script_id": script_id, "vusers": 2, "ramp_up": "0s"}]})
    if status not in (200, 201):
        raise LabError(f"create failed: {status} {body}")
    test_id = body["id"]
    status, body = certlab.start_test(test_id)
    if status not in (200, 202):
        rep.verdict(f"incident_{n}_started", False, f"start HTTP {status}: {str(body)[:240]}")
        rep.save_raw(f"incident-{n}-start.json", body)
        return {"test_id": test_id, "started": False}
    if certlab.wait_status(test_id, {"RUNNING"}, 60) != "RUNNING":
        raise LabError("run never reached RUNNING")
    time.sleep(15)
    record = certlab.get_test(test_id)
    watcher = watch_die_events()
    time.sleep(1)
    cut_at = time.time()
    faults.partition("controller-1:gen-1", "blackhole")
    # With a positive execution generation (HA, or the standalone execution term) the generator's
    # epoch usually lapses before run supervision; either way the controller is gone for it.
    expired = wait_any(LOST_MARKERS, cut_at, 120)
    escalated = wait_any(ESCALATED_MARKERS, cut_at, 30)
    time.sleep(8)
    dies = die_events(watcher)
    faults.heal("controller-1")
    result = {"test_id": test_id, "cut_at": cut_at, "controller_loss": expired, "escalation": escalated,
              "die_events": dies,
              "execution_generation_reported": record.get("execution_generation")}
    rep.save_raw(f"incident-{n}.json", result)
    nonzero = [d for d in dies if str(d.get("exit_code")) not in ("0", "None")]
    rep.verdict(f"incident_{n}_expired_and_escalated", bool(expired and escalated),
                f"controller loss seen as {expired or 'nothing'}; escalation logged as {escalated or 'nothing'}")
    rep.verdict(f"incident_{n}_nonzero_exit", bool(nonzero), f"generator die events after the cut: {dies}")
    return result


def settle_run(rep: certlab.Rep, test_id: str, label: str) -> str:
    """Let the incident run reach a terminal state; a single controller may hold it STOPPING (see T06)."""
    final = certlab.wait_status(test_id, certlab.TERMINAL, 120)
    if final not in certlab.TERMINAL:
        status, _ = certlab.api("POST", f"/api/v1/tests/{test_id}/interrupted-stop/resolve",
                                {"attestation": "all-generator-processes-stopped",
                                 "note": "T08 local certification: generator recorded a safety exit"})
        final = certlab.wait_status(test_id, certlab.TERMINAL, 30)
        rep.note(f"{label}_admin_resolve", f"run was held; resolve HTTP {status}; now {final}")
    return final


def matches(exits: list[dict], incident_result: dict) -> list[dict]:
    return [e for e in exits if e.get("test_id") == incident_result["test_id"]
            and e.get("lifecycle_state") == "FAILED" and e.get("reason") in LOST_CONTROLLER_REASONS]


def run_rep(rep_no: int) -> str:
    rep = certlab.Rep("T08", "ha-on" if ENV["CERT_CONTROLLER_HA"] == "true" else "ha-off", rep_no)
    certlab.down(OVERLAYS, ENV)
    if certlab.leftovers():
        raise LabError(f"lab not clean: {certlab.leftovers()[:3]}")
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    try:
        certlab.compose(OVERLAYS, "up", "-d", "--no-build", "--quiet-pull", *SERVICES, env=ENV)
        rep.meta["ready_s"] = round(certlab.wait_ready(), 1)
        rep.meta["images"] = certlab.image_digests(["controller-1", "generator-1"])
        probe.start()
        # Prerequisite named in the plan: the target can hold a response open (target.py /__hold).
        started = time.time()
        status, _, _ = halab.http("GET", f"{certlab.target_url()}/__hold?ms=1500", timeout=10)
        rep.verdict("target_holds_requests", status == 200 and time.time() - started >= 1.4,
                    f"/__hold?ms=1500 answered {status} after {time.time() - started:.2f} s")
        script = certlab.http_script("T08_Slow_Teardown", "/t08", think_ms=500)
        script["script"]["teardown"] = [{"name": "Hung_Logout", "type": "GET", "target": f"/__hold?ms={TEARDOWN_HOLD_MS}",
                                         "timeout_ms": TEARDOWN_HOLD_MS + 30_000}]
        script_id = certlab.seed_script(script)

        first = incident(rep, 1, script_id)
        restart_both(rep, "after-incident-1")
        settle_run(rep, first["test_id"], "incident_1")
        exits = inventory_exits()
        rep.save_raw("inventory-exits-after-incident-1.json", exits)
        hit = matches(exits, first)
        rep.verdict("incident_1_journal_after_restart", bool(hit),
                    f"inventory safety_exits for run 1: {hit or exits}")
        if hit:
            rep.meta["incident_1_entry"] = hit[0]

        # No revival: run 1 stays terminal and nothing reaches the target before run 2 starts.
        quiet_from = int(time.time())
        time.sleep(30)
        stray = sum(sum(c.values()) for c in certlab.target_stats(quiet_from).values())
        run1 = certlab.get_test(first["test_id"]).get("status")
        rep.verdict("incident_1_not_revived", stray == 0 and run1 in certlab.TERMINAL,
                    f"run 1 status {run1}; {stray} target requests in 30 s after both restarts")

        second = incident(rep, 2, script_id)
        if not second.get("started", True):
            return rep.finish()
        restart_both(rep, "after-incident-2")
        settle_run(rep, second["test_id"], "incident_2")
        exits = inventory_exits()
        rep.save_raw("inventory-exits-after-incident-2.json", exits)
        hit1, hit2 = matches(exits, first), matches(exits, second)
        gens = {(e.get("test_id"), e.get("execution_generation")) for e in hit1 + hit2}
        rep.verdict("both_entries_after_second_restart", bool(hit1) and bool(hit2),
                    f"run 1 entry present={bool(hit1)}, run 2 entry present={bool(hit2)}; keys {sorted(map(str, gens))}")
        if hit1 and "incident_1_entry" in rep.meta:
            rep.verdict("entry_1_unchanged", hit1[0] == rep.meta["incident_1_entry"],
                        "run 1's entry is byte-for-byte the one first reported")
        status, metrics, _ = halab.http("GET", f"http://127.0.0.1:{halab.port('metrics-1')}/metrics", timeout=10)
        counters = [line for line in _.decode("utf-8", "replace").splitlines()
                    if line.startswith("apexload_generator_run_supervision_")] if status == 200 else []
        rep.save_raw("supervision_counters.txt", "\n".join(counters))
        rep.note("safety_counters", "; ".join(counters) or f"metrics HTTP {status}")
    finally:
        samples = probe.stop() if probe.is_alive() else probe.samples
        rep.health([v["api"] for _, v in samples if isinstance(v, dict) and "api" in v], probe.late)
        try:
            faults.heal("controller-1")
        except Exception:
            pass
        rep.logs(["controller-1", "generator-1"], OVERLAYS)
        certlab.down(OVERLAYS, ENV)
    return rep.finish()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--reps", type=int, default=3)
    parser.add_argument("--first-rep", type=int, default=1)
    parser.add_argument("--ha", action="store_true", help="run the single controller with HA on")
    args = parser.parse_args()
    ENV["CERT_CONTROLLER_HA"] = "true" if args.ha else "false"
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(n))
        except LabError as err:
            print(f"rep {n}: lab error: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T08 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
