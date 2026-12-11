#!/usr/bin/env python3
"""T06 - Controller restart with HA off (local certification matrix, workstream 1).

A single controller (HA off, PostgreSQL store) dies mid-run with `docker kill`.
The generator is left alone. Pass when:
  - load stops by itself within about 73 s of the last supervision renewal;
  - after restart the run ends FAILED and nothing is RUNNING or STOPPING five minutes later;
  - a new run starts and completes;
  - the generator did not restart and accepts the new run.

  t06_restart_ha_off.py [--reps 3] [--first-rep 1]
"""
from __future__ import annotations

import argparse
import re
import sys
import time
from pathlib import Path

import certlab
from certlab import LabError, halab

OVERLAYS = [halab.LAB_DIR / "compose.single-controller.yaml"]
ENV = {"HALAB_GENERATORS": "gen-1:9091"}
SERVICES = ["postgres", "redis", "toxiproxy-1", "target", "generator-1", "controller-1"]
GEN_ADDR = f"10.{halab.NET}.0.21"
RENEW_INTERVAL = 10.0
STOP_BOUND = 73.0  # 60 s TTL + 5 s drain + slack, measured from the last renewal


def load_series(since: int) -> dict[int, int]:
    return {s: c.get(GEN_ADDR, 0) for s, c in certlab.target_stats(since).items()}


def last_load_second(series: dict[int, int], after: float) -> int | None:
    seconds = [s for s, c in series.items() if c > 0 and s >= int(after)]
    return max(seconds) if seconds else None


def generator_log_times(pattern: str) -> list[float]:
    """UTC epoch seconds of generator log lines matching `pattern` (docker --timestamps)."""
    out = halab.run(["docker", "logs", "--timestamps", halab.container("generator-1")], check=False).stdout
    out += halab.run(["docker", "logs", "--timestamps", halab.container("generator-1")], check=False).stderr
    times = []
    for line in out.splitlines():
        if re.search(pattern, line):
            stamp = line.split(" ", 1)[0]
            times.append(_parse_ts(stamp))
    return sorted(t for t in times if t)


def _parse_ts(stamp: str) -> float | None:
    import datetime as dt
    match = re.match(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?Z", stamp)
    if not match:
        return None
    base = dt.datetime.strptime(match.group(1), "%Y-%m-%dT%H:%M:%S").replace(tzinfo=dt.timezone.utc).timestamp()
    return base + float(match.group(2) or 0)


def new_run(payload: dict, name: str, rep, raw_name: str) -> tuple[str, int, int]:
    status, body = certlab.create_test(dict(payload, name=name, duration="60s"))
    new_id = body.get("id") if isinstance(body, dict) else None
    if not new_id:
        rep.save_raw(raw_name, body)
        return f"create HTTP {status}", 0, status
    status, body = certlab.start_test(new_id)
    started = time.time()
    if status not in (200, 202):
        rep.save_raw(raw_name, body)
        return f"start refused: {str(body)[:200]}", 0, status
    final = certlab.wait_status(new_id, certlab.TERMINAL, 200)
    rep.save_raw(raw_name, certlab.get_test(new_id))
    return final, sum(load_series(int(started)).values()), status


def run_rep(rep_no: int) -> str:
    rep = certlab.Rep("T06", "ha-off", rep_no)
    certlab.down(OVERLAYS, ENV)
    if certlab.leftovers():
        raise LabError(f"lab not clean: {certlab.leftovers()[:3]}")
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    try:
        certlab.compose(OVERLAYS, "up", "-d", "--no-build", "--quiet-pull", *SERVICES, env=ENV)
        rep.meta["ready_s"] = round(certlab.wait_ready(), 1)
        rep.meta["images"] = certlab.image_digests(["controller-1", "generator-1"])
        probe.start()
        gen_before = halab.container_state("generator-1")

        script_id = certlab.seed_script(certlab.http_script("T06_Target", "/t06", think_ms=200))
        payload = {"name": "t06-ha-off", "duration": "300s",
                   "groups": [{"name": "g1", "script_id": script_id, "vusers": 10, "ramp_up": "5s"}]}
        status, body = certlab.create_test(payload)
        if status not in (200, 201):
            raise LabError(f"create failed: {status} {body}")
        test_id = body["id"]
        status, body = certlab.start_test(test_id)
        if status not in (200, 202):
            raise LabError(f"start failed: {status} {body}")
        started = time.time()
        rep.meta["test_id"] = test_id
        if certlab.wait_status(test_id, {"RUNNING"}, 60) != "RUNNING":
            raise LabError("run never reached RUNNING")
        time.sleep(max(0, 60 - (time.time() - started)))
        steady = load_series(int(started))
        rep.verdict("load_before_fault", sum(steady.values()) > 0,
                    f"{sum(steady.values())} requests from the generator in the first 60 s")

        # Fault: kill the controller, leave the generator alone.
        killed_at = time.time()
        halab.run(["docker", "kill", halab.container("controller-1")])
        halab.record_event("fault", action="kill", service="controller-1")

        # Watch the target until load has been zero for 20 s (or 150 s pass).
        stop_second = None
        deadline = killed_at + 150
        while time.time() < deadline:
            series = load_series(int(killed_at) - 5)
            last = last_load_second(series, killed_at - 5)
            if last is not None and time.time() - last >= 20:
                stop_second = last + 1
                break
            time.sleep(2)
        rep.save_raw("target_after_kill.json", load_series(int(started)))
        expiry = [t for t in generator_log_times("generator_run_supervision_expired") if t >= killed_at]
        rep.meta["generator_supervision_expired_at"] = expiry[:1]
        if stop_second is None:
            rep.verdict("load_stops_by_itself", False, "load still flowing 150 s after the kill")
        else:
            after_kill = round(stop_second - killed_at, 1)
            # The last renewal was at most one renew interval before the kill. With the generator's own
            # expiry record we can bound it from the other side: renewal = expiry - TTL.
            renewal_bound = (expiry[0] - 60.0) if expiry else killed_at - RENEW_INTERVAL
            since_renewal = round(stop_second - renewal_bound, 1)
            rep.verdict("load_stops_by_itself", since_renewal <= STOP_BOUND,
                        f"load stopped {after_kill} s after the kill, {since_renewal} s after the last supervision "
                        f"renewal ({'from the generator expiry record' if expiry else 'conservative bound'})",
                        stop_after_kill_s=after_kill, stop_after_renewal_s=since_renewal)

        # Restart the controller and read the run.
        halab.run(["docker", "start", halab.container("controller-1")])
        restarted_at = time.time()
        rep.meta["restart_ready_s"] = round(certlab.wait_ready(), 1)
        final = certlab.wait_status(test_id, certlab.TERMINAL, 180)
        record = certlab.get_test(test_id)
        rep.save_raw("run_after_restart.json", record)
        reason = str(record.get("error") or record.get("status_reason") or "")
        rep.meta["run_status_after_restart"] = {"status": record.get("status"), "reason": reason[:600]}
        rep.verdict("run_failed_after_restart", final == "FAILED",
                    f"run status 180 s after restart: {record.get('status') or record.get('http')}; reason: {reason[:220]}")
        status, inventory = certlab.api("GET", "/api/v1/system/inventory")
        rep.save_raw("inventory_after_restart.json", inventory)

        # A new run on the same generator, before anyone touches the old one.
        new_final, new_load, new_http = new_run(payload, "t06-after-restart", rep, "new_run.json")
        rep.verdict("new_run_completes", new_final in {"COMPLETE", "COMPLETED"} and new_load > 0,
                    f"new run: {new_final} (start HTTP {new_http}); {new_load} requests from the generator")

        gen_after = halab.container_state("generator-1")
        same = (gen_after.get("started_at") == gen_before.get("started_at")
                and gen_after.get("restart_count") == gen_before.get("restart_count") and gen_after.get("running"))
        rep.verdict("generator_not_restarted", bool(same),
                    f"generator started_at {gen_before.get('started_at')} -> {gen_after.get('started_at')}, "
                    f"restarts {gen_before.get('restart_count')} -> {gen_after.get('restart_count')}")

        # Nothing RUNNING or STOPPING five minutes after the restart.
        time.sleep(max(0, restarted_at + 300 - time.time()))
        active = certlab.active_tests()
        rep.save_raw("active_after_5min.json", active)
        rep.verdict("nothing_stuck_after_5min", not active,
                    "no run RUNNING or STOPPING five minutes after restart" if not active
                    else f"still active: {[(t.get('id'), t.get('status')) for t in active]}")

        # Not part of the pass criteria: if the run is held, show the documented way out and whether
        # the generator then takes new work.
        if certlab.get_test(test_id).get("status") not in certlab.TERMINAL:
            status, body = certlab.api("POST", f"/api/v1/tests/{test_id}/interrupted-stop/resolve",
                                       {"attestation": "all-generator-processes-stopped",
                                        "note": "T06 local certification: generator supervision expired; target shows no load"})
            after = certlab.get_test(test_id)
            rep.note("admin_resolve", f"POST interrupted-stop/resolve -> HTTP {status}; run now {after.get('status')}",
                     http=status)
            if new_final not in {"COMPLETE", "COMPLETED"}:
                retry_final, retry_load, retry_http = new_run(payload, "t06-after-resolve", rep, "new_run_after_resolve.json")
                rep.note("new_run_after_resolve", f"{retry_final} (start HTTP {retry_http}); {retry_load} requests")
    finally:
        samples = probe.stop() if probe.is_alive() else probe.samples
        rep.health([v["api"] for _, v in samples if isinstance(v, dict) and "api" in v], probe.late)
        rep.logs(["controller-1", "generator-1"], OVERLAYS)
        certlab.down(OVERLAYS, ENV)
    return rep.finish()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--reps", type=int, default=3)
    parser.add_argument("--first-rep", type=int, default=1)
    args = parser.parse_args()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(n))
        except LabError as err:
            print(f"rep {n}: lab error: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T06 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
