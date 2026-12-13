#!/usr/bin/env python3
"""T17 - Autoscaler holds the fleet through a failover (local certification matrix, workstream 3).

KEDA (Prometheus trigger, accelerated HPA timings) scales the generator StatefulSet between a
floor of 2 and a ceiling of 4. A continue-policy run of 320 VUsers in four groups of 80 needs
four generators. Once it runs on four, the leader pod is killed; replicas, HPA, demand and
generator pods are sampled once a second through the gap and for ten minutes after. Pass when:
  - the replica count never falls below four while the run is active;
  - no generator that holds part of the run is terminated;
  - after the run ends the fleet scales back to its floor.

  CERT_KIND_CONFIG=/private/config.json t17_autoscaler_failover.py [--reps 3] [--first-rep 1] [--no-reset]
"""
from __future__ import annotations

import argparse
import sys
import threading
import time
import urllib.parse

import certlab
import kindlab
from kindlab import LabError

RUN_MINUTES = 13
WATCH_AFTER_KILL = 600
DEMAND_QUERY = ('max(apexload_fleet_autoscaling{fleet="%s",signal="total_vusers"}'
                ' and on(fleet,job,instance) (apexload_fleet_autoscaling_valid_until > time()))')


class FleetSampler(threading.Thread):
    def __init__(self, kind: kindlab.Kind) -> None:
        super().__init__(daemon=True)
        self.kind = kind
        self.samples: list[dict] = []
        self._stop = threading.Event()

    def demand(self) -> float | None:
        pods = [p for p in self.kind.pods("apexload-fault-prometheus") if not p["metadata"].get("deletionTimestamp")]
        if not pods:
            return None
        address = self.kind.forward(pods[0]["metadata"]["name"], 9090)
        query = urllib.parse.quote(DEMAND_QUERY % self.kind.run_id)
        status, body = self.kind.http("GET", f"http://{address}/api/v1/query?query={query}", timeout=5)
        try:
            return float(body["data"]["result"][0]["value"][1])
        except (TypeError, KeyError, IndexError, ValueError):
            return None

    def run(self) -> None:
        while not self._stop.is_set():
            t = time.time()
            row: dict = {"t": round(t, 2)}
            try:
                sts = self.kind.get("statefulset/apexload-generator")
                hpa = self.kind.get("hpa/keda-hpa-apexload-generator")
                row.update({"spec_replicas": sts["spec"].get("replicas"),
                            "ready_replicas": sts["status"].get("readyReplicas", 0),
                            "hpa_desired": hpa.get("status", {}).get("desiredReplicas"),
                            "hpa_current": hpa.get("status", {}).get("currentReplicas"),
                            "generators": [{"name": p["metadata"]["name"], "ip": p.get("status", {}).get("podIP"),
                                            "deleting": bool(p["metadata"].get("deletionTimestamp"))}
                                           for p in self.kind.pods("apexload-generator")],
                            "demand": self.demand()})
            except Exception as err:
                row["error"] = str(err)[:120]
            self.samples.append(row)
            self._stop.wait(max(0.0, 1.0 - (time.time() - t)))

    def stop(self) -> list[dict]:
        self._stop.set()
        self.join(timeout=20)
        return self.samples


def slow_script(kind: kindlab.Kind, config: dict) -> str:
    """The seeded script (scripts/fault_harness/seed_scenario.py) with a 2 s pacing interval
    instead of 100 ms. 320 VUsers still demand four generators, but each generator's archive
    stays well inside the harness profile's 256 MiB per-run allowance for the whole run."""
    status, created = kind.api("POST", "scripts", {"project_id": config["project_id"], "script": {
        "name": "t17-slow-paced", "version": "1.0.0", "protocol": "http",
        "config": {"base_url": "https://apexload-fault-target.apexload-fault.svc",
                   "pacing": {"type": "fixed_interval", "interval_ms": 2000},
                   "http": {"connect_timeout_ms": 2000, "request_timeout_ms": 5000}},
        "actions": [{"type": "http", "name": "counter", "method": "GET", "target": "/load",
                     "headers": {"Authorization": "Bearer {{secret.fault_load}}",
                                 "X-Apexload-Fault-Run": kind.run_id,
                                 "X-Apexload-Fault-Test": "{{run.id}}"}}]}})
    if status not in (200, 201) or not isinstance(created, dict) or not created.get("id"):
        raise LabError(f"slow script create failed: HTTP {status} {str(created)[:300]}")
    return created["id"]


START_EARLY = False


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("T17", "kind-e4-start-early" if START_EARLY else "kind-e4", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"t17-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    sampler = None
    try:
        rep.meta.update({"namespace_uid": kind.namespace_uid(), "cluster": kind.cluster, "images": config["images"],
                         "leader": kind.leader()})
        probe.start()
        # Start from the floor.
        deadline = time.time() + 300
        while time.time() < deadline and kind.get("statefulset/apexload-generator")["spec"].get("replicas") != 2:
            time.sleep(5)
        sampler = FleetSampler(kind)
        sampler.start()
        # A created (QUEUED) run counts as queued demand in the KEDA signal, so the fleet scales
        # before dispatch; placement needs a generator with room for each 80-VUser group.
        test_id = kind.create_run("t17-scale", 320, f"{RUN_MINUTES}m", "continue", groups=4,
                                  script_id=slow_script(kind, config))
        created = time.time()
        rep.meta["test_id"] = test_id
        deadline = time.time() + 420
        while time.time() < deadline:
            row = sampler.samples[-1] if sampler.samples else {}
            if row.get("ready_replicas") == 4:
                break
            time.sleep(3)
        # Ready pods are not yet placement targets: the controller discovers generators through
        # DNS on an interval. Wait until its inventory lists four (scaling_readiness's gate).
        while time.time() < deadline:
            status, inventory = kind.api("GET", "system/inventory")
            # Listed AND placed: a start before the controller has the new pods' Kubernetes
            # placement answers HTTP 500 ("archive source ... lacks current Kubernetes placement").
            # --start-early starts as soon as the targets are listed, placement or not: the
            # controller must wait for the placement itself rather than refuse the start.
            listed = [g for g in (inventory.get("generators") or [])
                      if g.get("target") and (START_EARLY or g.get("pod_placement"))] \
                if isinstance(inventory, dict) else []
            if len(listed) >= 4:
                break
            time.sleep(3)
        scaled_after = round(time.time() - created, 1)
        status, body = kind.start_run(test_id)
        if status not in (200, 202):
            raise LabError(f"start failed after scale-up: HTTP {status} {str(body)[:300]}")
        started = time.time()
        if kind.wait_status(test_id, {"RUNNING"}, 120) != "RUNNING":
            raise LabError("run never reached RUNNING")
        shards = {s.get("target") for s in (kind.run(test_id).get("generator_shards") or [])}
        rep.verdict("scaled_to_four_and_running", sampler.samples[-1].get("ready_replicas") == 4,
                    f"4 ready generators {scaled_after} s after the run was queued; RUNNING; shards on {sorted(shards)}")
        time.sleep(30)

        leader = kind.leader()
        killed_at = time.time()
        kind.kubectl("delete", "pod", leader["pod"], "--grace-period=0", "--force", "--wait=false")
        rep.meta["killed_leader"] = leader
        while time.time() - killed_at < WATCH_AFTER_KILL:
            time.sleep(10)
        status_after = kind.run(test_id).get("status")
        ended = kind.wait_status(test_id, kindlab.TERMINAL, RUN_MINUTES * 60 + 300)
        ended_at = time.time()
        record_end = kind.run(test_id).get("ended_at")
        if record_end:
            import datetime as dt
            ended_at = min(ended_at, dt.datetime.fromisoformat(record_end.replace("Z", "+00:00")).timestamp())
        active_after_kill = round(ended_at - killed_at)
        deadline = time.time() + 420
        floor_at = None
        while time.time() < deadline:
            row = sampler.samples[-1]
            if row.get("spec_replicas") == 2 and row.get("ready_replicas") == 2:
                floor_at = round(time.time() - ended_at, 1)
                break
            time.sleep(5)
        samples = sampler.stop()
        rep.save_raw("fleet_samples.json", samples)
        rep.save_raw("run.json", kind.run(test_id))

        active = [s for s in samples if killed_at - 30 <= s["t"] <= ended_at and "error" not in s]
        lowest = min((s.get("spec_replicas", 0) for s in active), default=None)
        lowest_ready = min((s.get("ready_replicas", 0) for s in active), default=None)
        demand_gap = [s["t"] for s in active if s.get("demand") is None]
        rep.verdict("never_below_four_while_active", lowest is not None and lowest >= 4
                    and active_after_kill >= WATCH_AFTER_KILL - 30,
                    f"while the run was active ({round(ended_at - killed_at)} s after the kill): lowest replica spec "
                    f"{lowest}, lowest ready {lowest_ready}; seconds without a fresh demand metric: {len(demand_gap)}; "
                    f"run status 10 min after the kill: {status_after}, final {ended}")
        shard_ips = {t.rsplit(':', 1)[0].strip('[]') for t in shards if t}
        terminated = sorted({g["name"] for s in active for g in s.get("generators", [])
                             if g["deleting"] and g.get("ip") in shard_ips})
        rep.verdict("no_shard_generator_terminated", not terminated,
                    f"generators carrying the run that were terminated while it was active: {terminated or 'none'}")
        rep.verdict("scales_back_to_floor", floor_at is not None,
                    f"back to 2 replicas {floor_at} s after the run ended ({ended})")
    finally:
        if sampler and sampler.is_alive():
            sampler.stop()
        try:
            kind.save_logs(rep)
        except Exception as err:
            print(f"log capture failed: {err}", file=sys.stderr)
        samples = probe.stop() if probe.is_alive() else probe.samples
        rep.health([v["api"] for _, v in samples if isinstance(v, dict) and "api" in v], probe.late)
        kind.close()
    return rep.finish()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--reps", type=int, default=3)
    parser.add_argument("--first-rep", type=int, default=1)
    parser.add_argument("--no-reset", action="store_true")
    parser.add_argument("--start-early", action="store_true",
                        help="start once four targets are listed, before their pod placement (variant kind-e4-start-early)")
    args = parser.parse_args()
    global START_EARLY
    START_EARLY = args.start_early
    config = kindlab.load_config()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(config, n, reset=not (args.no_reset and n == args.first_rep)))
        except Exception as err:
            print(f"rep {n}: error: {type(err).__name__}: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T17 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
