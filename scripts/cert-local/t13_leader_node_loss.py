#!/usr/bin/env python3
"""T13 - Loss of the node hosting the leader (local certification matrix, workstream 3, kind E4).

Two controllers on separate workers. One fail-policy and one continue-policy run, both pinned
(specific_hosts) to the generator on the *other* worker, so this test loses the leader's node
without losing a generator that carries load (that combination is T38). The kind worker that
hosts the leader is stopped (docker stop of its immutable container ID) and started again after
both runs end. Pass when:
  - one leader at all times; the new lease generation is strictly higher;
  - the fail-policy run ends FAILED with load stopped within 30 s of the node loss;
  - the continue-policy run completes;
  - no write from the old leader is accepted when its node returns (the lease generation never
    falls back and no run state changes after the node returns);
  - takeover, NotReady, eviction and reschedule times are recorded.

  CERT_KIND_CONFIG=/private/config.json t13_leader_node_loss.py [--reps 3] [--first-rep 1] [--no-reset]
"""
from __future__ import annotations

import argparse
import subprocess
import sys
import threading
import time

import certlab
import kindlab
from kindlab import LabError

# Short enough that each run's generator archive stays inside the harness profile's 256 MiB
# per-run allowance (APEXLOAD_GENERATOR_ARCHIVE_MAX_BYTES), long enough to outlast takeover.
RUN_SECONDS = 240
# Keep the node down past the default 300 s not-ready toleration, so eviction is observed.
NODE_DOWN_AT_LEAST = 400
STEADY = 60


class ClusterSampler(threading.Thread):
    """Once a second: lease row, EndpointSlice, node readiness, controller pods."""

    def __init__(self, kind: kindlab.Kind, node: str) -> None:
        super().__init__(daemon=True)
        self.kind, self.node = kind, node
        self.samples: list[dict] = []
        self._stop = threading.Event()

    def run(self) -> None:
        while not self._stop.is_set():
            t = time.time()
            row: dict = {"t": round(t, 2)}
            try:
                row["lease"] = self.kind.lease()
                row["endpoint"] = self.kind.endpoint_slice()
                row["node_ready"] = self.kind.node_ready(self.node)
                row["controllers"] = [{"name": p["metadata"]["name"], "node": p["spec"].get("nodeName"),
                                       "phase": p.get("status", {}).get("phase"),
                                       "deleting": bool(p["metadata"].get("deletionTimestamp")),
                                       "ready": any(c.get("type") == "Ready" and c.get("status") == "True"
                                                    for c in p.get("status", {}).get("conditions", []))}
                                      for p in self.kind.pods("apexload-controller")]
            except Exception as err:
                row["error"] = str(err)[:120]
            self.samples.append(row)
            self._stop.wait(max(0.0, 1.0 - (time.time() - t)))

    def stop(self) -> list[dict]:
        self._stop.set()
        self.join(timeout=20)
        return self.samples


def generator_targets_by_node(kind: kindlab.Kind) -> dict[str, list[str]]:
    status, inventory = kind.api("GET", "system/inventory")
    if status != 200 or not isinstance(inventory, dict):
        raise LabError(f"inventory unavailable: HTTP {status}")
    ip_node = {p.get("status", {}).get("podIP"): p["spec"].get("nodeName") for p in kind.pods("apexload-generator")}
    out: dict[str, list[str]] = {}
    for gen in inventory.get("generators") or []:
        target = str(gen.get("target") or "")
        host = target.rsplit(":", 1)[0].strip("[]")
        node = ip_node.get(host)
        if node:
            out.setdefault(node, []).append(target)
    return out


def first_time(samples: list[dict], since: float, predicate) -> float | None:
    for row in samples:
        if row["t"] >= since and predicate(row):
            return round(row["t"] - since, 1)
    return None


def last_load_second(snapshot: dict) -> int | None:
    seconds = [int(s) for s, n in (snapshot.get("per_second_requests") or {}).items() if n > 0]
    return max(seconds) if seconds else None


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("T13", "kind-e4", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"t13-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    sampler = None
    container = None
    try:
        leader = kind.leader()
        lease_before = kind.lease()
        node = leader["node"]
        survivor = next(n for n in (kind.cluster + "-worker", kind.cluster + "-worker2") if n != node)
        targets = generator_targets_by_node(kind).get(survivor) or []
        if not targets:
            raise LabError(f"no generator on the surviving worker {survivor}")
        rep.meta.update({"namespace_uid": kind.namespace_uid(), "cluster": kind.cluster, "images": config["images"],
                         "leader": leader, "lease_before": lease_before, "lost_node": node,
                         "surviving_node": survivor, "pinned_targets": targets[:1]})
        probe.start()
        pin = {"mode": "specific_hosts", "selected_targets": targets[:1]}
        fail_id = kind.create_run("t13-fail", 40, f"{RUN_SECONDS}s", "fail", extra_assignment=pin)
        cont_id = kind.create_run("t13-continue", 40, f"{RUN_SECONDS}s", "continue", extra_assignment=pin)
        for test_id in (fail_id, cont_id):
            status, body = kind.start_run(test_id)
            if status not in (200, 202):
                raise LabError(f"start failed: HTTP {status} {str(body)[:200]}")
        started = time.time()
        rep.meta.update({"fail_test_id": fail_id, "continue_test_id": cont_id})
        for test_id in (fail_id, cont_id):
            if kind.wait_status(test_id, {"RUNNING"}, 60) != "RUNNING":
                raise LabError(f"{test_id} never reached RUNNING")
        time.sleep(max(0, STEADY - (time.time() - started)))
        before = {name: kind.target_snapshot(tid).get("target_requests") for name, tid in
                  (("fail", fail_id), ("continue", cont_id))}
        rep.verdict("load_before_fault", all(v and v > 0 for v in before.values()),
                    f"target requests before the fault: {before}")

        sampler = ClusterSampler(kind, node)
        sampler.start()
        time.sleep(3)
        container = kind.node_container(node)
        stopped_at = time.time()
        # SIGKILL at once: `docker stop -t 0` lets the node's systemd SIGTERM its pods first, so the
        # controllers shut down gracefully instead of disappearing (seen in T13 repetitions 2-3).
        subprocess.run(["docker", "kill", "--signal", "KILL", container], check=True, capture_output=True, timeout=60)
        rep.meta["node_stopped_at"] = stopped_at

        # Wait for both runs to end (the continue-policy run lasts its full duration).
        deadline = started + RUN_SECONDS + 300
        final: dict[str, str] = {}
        while time.time() < deadline and len(final) < 2:
            for name, tid in (("fail", fail_id), ("continue", cont_id)):
                if name not in final:
                    status = kind.run(tid).get("status")
                    if status in kindlab.TERMINAL:
                        final[name] = status
            time.sleep(5)
        ended_at = time.time()
        snaps = {name: kind.target_snapshot(tid) for name, tid in (("fail", fail_id), ("continue", cont_id))}
        records = {name: kind.run(tid) for name, tid in (("fail", fail_id), ("continue", cont_id))}

        # Node returns (after eviction); watch for stale writes for two minutes.
        time.sleep(max(0.0, stopped_at + NODE_DOWN_AT_LEAST - time.time()))
        subprocess.run(["docker", "start", container], check=True, capture_output=True, timeout=120)
        restored_at = time.time()
        rep.meta["node_restored_at"] = restored_at
        deadline = time.time() + 180
        while time.time() < deadline and kind.node_ready(node) != "True":
            time.sleep(3)
        time.sleep(120)
        samples = sampler.stop()
        rep.save_raw("cluster_samples.json", samples)
        rep.save_raw("target_snapshots.json", snaps)
        rep.save_raw("runs.json", records)
        after = {name: kind.run(tid).get("status") for name, tid in (("fail", fail_id), ("continue", cont_id))}

        # One leader at all times; generation only rises; strictly higher after takeover.
        gens = [s["lease"]["generation"] for s in samples if s.get("lease")]
        rising = all(b >= a for a, b in zip(gens, gens[1:]))
        published = [len((s.get("endpoint") or {}).get("addresses") or []) for s in samples]
        new_gen = max(gens) if gens else None
        rep.verdict("one_leader_generation_rises",
                    rising and max(published, default=0) <= 1 and new_gen and new_gen > lease_before["generation"],
                    f"lease generation {lease_before['generation']} -> {new_gen}, never decreasing: {rising}; "
                    f"most addresses ever published on the active EndpointSlice at once: {max(published, default=0)}")

        old_owner = lease_before["owner"]
        takeover = first_time(samples, stopped_at, lambda r: r.get("lease") and r["lease"]["owner"] != old_owner)
        not_ready = first_time(samples, stopped_at, lambda r: r.get("node_ready") not in ("True", None))
        evicted = first_time(samples, stopped_at, lambda r: any(c["name"] == leader["pod"] and c["deleting"]
                                                                for c in r.get("controllers") or []))
        rescheduled = first_time(samples, stopped_at, lambda r: any(c["name"] != leader["pod"] and c["ready"]
                                                                    and c["node"] == node
                                                                    for c in r.get("controllers") or []))
        timings = {"takeover_s": takeover, "node_not_ready_s": not_ready, "old_pod_evicted_s": evicted,
                   "replacement_ready_on_returned_node_s": rescheduled}
        rep.meta["timings"] = timings
        rep.note("timings", f"after the node stopped: {timings}")

        stop_second = last_load_second(snaps["fail"])
        stop_after = round(stop_second + 1 - stopped_at, 1) if stop_second else None
        rep.verdict("fail_policy_failed_load_stopped", final.get("fail") == "FAILED" and stop_after is not None
                    and stop_after <= 30,
                    f"fail-policy run {final.get('fail')}; its load stopped {stop_after} s after the node stopped; "
                    f"reason: {str(records['fail'].get('error'))[:200]}")
        rep.verdict("continue_policy_completed", final.get("continue") in ("COMPLETE", "COMPLETED"),
                    f"continue-policy run {final.get('continue')}; {snaps['continue'].get('target_requests')} requests; "
                    f"reason: {str(records['continue'].get('error'))[:160]}")
        stale = {name: (final.get(name), after[name]) for name in final if final.get(name) != after[name]}
        overlap = {name: snap.get("duplicate_generation_overlap") for name, snap in snaps.items()}
        late = {name: [s for s in (snap.get("per_second_requests") or {}) if int(s) >= int(restored_at)]
                for name, snap in snaps.items()}
        rep.verdict("no_stale_write_after_return", not stale and not any(overlap.values()) and not any(late.values()),
                    f"run states changed after the node returned: {stale or 'none'}; duplicate generation overlap "
                    f"{overlap}; target requests after the node returned: {late}")
    finally:
        if sampler and sampler.is_alive():
            sampler.stop()
        if container:
            subprocess.run(["docker", "start", container], capture_output=True, timeout=120)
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
    args = parser.parse_args()
    config = kindlab.load_config()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(config, n, reset=not (args.no_reset and n == args.first_rep)))
        except Exception as err:
            print(f"rep {n}: error: {type(err).__name__}: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T13 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
