#!/usr/bin/env python3
"""T34 - Permanent node loss (local certification matrix, workstream 3, kind E4).

A fail-policy run with one group pinned to a generator on each worker. One worker is removed
"for good": its kind container is stopped and its Node object deleted. After the run is terminal,
the lost generator's pod and volume claim are deleted so a replacement starts with empty state.
Pass when:
  - the run ends FAILED under the default policy, naming the lost generator;
  - the replacement generator joins with fresh state and is accepted only under a current
    execution generation;
  - a new run places work on it, and nothing from the old run revives.
The worker is started again at the end (it re-registers as a new Node) so the next repetition
can redeploy; that return is not part of the test.

  CERT_KIND_CONFIG=/private/config.json t34_permanent_node_loss.py [--reps 3] [--first-rep 1] [--no-reset]
"""
from __future__ import annotations

import argparse
import json
import subprocess
import sys
import time

import certlab
import kindlab
from kindlab import LabError
from t13_leader_node_loss import generator_targets_by_node


def generator_pods(kind: kindlab.Kind) -> dict[str, dict]:
    return {p["metadata"]["name"]: p for p in kind.pods("apexload-generator")}


AUTOSCALED = False


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("T34", "kind-e4-autoscaled" if AUTOSCALED else "kind-e4", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"t34-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    container = None
    try:
        # A static fleet: autoscaling is not under test here, and a scale-in that removes the
        # replacement (observed in the first attempt) would confound it. Hold the fleet at four, the
        # fresh stack's size: local-path volumes can pin ordinals 0 and 1 to one worker, so four
        # is the size that reliably puts generators on both workers.
        kindlab.hold_fleet_at(kind, 4)
        deadline = time.time() + 120
        while time.time() < deadline and len(generator_targets_by_node(kind)) < 2:
            time.sleep(5)
        leader = kind.leader()
        # Lose the worker that does NOT host the leader: this test is about the generator, not takeover.
        lost = next(n for n in (kind.cluster + "-worker", kind.cluster + "-worker2") if n != leader["node"])
        by_node = generator_targets_by_node(kind)
        survivor = leader["node"]
        if not by_node.get(lost) or not by_node.get(survivor):
            raise LabError(f"need a generator on each worker: {by_node}")
        lost_target, kept_target = by_node[lost][0], by_node[survivor][0]
        lost_ip = lost_target.rsplit(":", 1)[0].strip("[]")
        lost_pod = next(n for n, p in generator_pods(kind).items() if p.get("status", {}).get("podIP") == lost_ip)
        rep.meta.update({"namespace_uid": kind.namespace_uid(), "cluster": kind.cluster, "images": config["images"],
                         "leader": leader, "lost_node": lost, "lost_generator": {"pod": lost_pod, "target": lost_target},
                         "kept_target": kept_target})
        probe.start()
        status, body = kind.api("POST", "tests", {
            "name": "t34-node-loss", "duration": "6m", "project_id": config["project_id"],
            "assignment": {"failover_policy": "fail"},
            "groups": [{"name": "on-lost", "script_id": config["script_id"], "vusers": 30, "ramp_up": "5s",
                        "assignment": {"mode": "specific_hosts", "selected_targets": [lost_target]}},
                       {"name": "on-kept", "script_id": config["script_id"], "vusers": 30, "ramp_up": "5s",
                        "assignment": {"mode": "specific_hosts", "selected_targets": [kept_target]}}]})
        if status not in (200, 201):
            raise LabError(f"create failed: HTTP {status} {str(body)[:300]}")
        test_id = body["id"]
        status, body = kind.start_run(test_id)
        if status not in (200, 202):
            raise LabError(f"start failed: HTTP {status} {str(body)[:300]}")
        rep.meta["test_id"] = test_id
        if kind.wait_status(test_id, {"RUNNING"}, 90) != "RUNNING":
            raise LabError("run never reached RUNNING")
        time.sleep(45)
        before = kind.target_snapshot(test_id).get("target_requests")

        container = kind.node_container(lost)
        lost_at = time.time()
        # SIGKILL at once: `docker stop -t 0` lets the node's systemd SIGTERM its pods first, so the
        # controllers shut down gracefully instead of disappearing (seen in T13 repetitions 2-3).
        subprocess.run(["docker", "kill", "--signal", "KILL", container], check=True, capture_output=True, timeout=60)
        kind.kubectl("delete", "node", lost, "--wait=false", namespaced=False)
        rep.meta["node_removed_at"] = lost_at
        if AUTOSCALED:
            # Hand the fleet back to KEDA (minimum 2): demand falls once the old run fails, so KEDA
            # may scale in while the replacement carries the new run. The run's archive replica
            # floor must keep the replacement's ordinal.
            kind.kubectl("patch", "scaledobject", "apexload-generator", "--type=merge",
                         "-p", json.dumps({"spec": {"minReplicaCount": 2, "maxReplicaCount": 4}}))
            rep.meta["fleet_released_to_keda_at"] = time.time()

        final = kind.wait_status(test_id, kindlab.TERMINAL, 600)
        record = kind.run(test_id)
        reason = str(record.get("error") or "")
        rep.save_raw("run_after_loss.json", record)
        names_lost = any(token and token in reason for token in (lost_target, lost_ip, lost_pod))
        rep.verdict("run_failed_naming_lost_generator", final == "FAILED" and names_lost,
                    f"run {final} {round(time.time() - lost_at)} s after the node loss; {before} requests before it; "
                    f"reason names the lost generator: {names_lost}; reason: {reason[:260]}")

        # Replacement with empty state: the lost pod and its claim are force-deleted (the node is gone).
        claim = f"generator-state-{lost_pod}"
        claims = [c["metadata"]["name"] for c in kind.get("pvc")["items"] if c["metadata"]["name"].endswith(lost_pod)]
        kind.kubectl("delete", "pod", lost_pod, "--grace-period=0", "--force", "--wait=false")
        for name in claims:
            kind.kubectl("patch", "pvc", name, "--type=merge", "-p", '{"metadata":{"finalizers":null}}', check=False)
            kind.kubectl("delete", "pvc", name, "--wait=false")
        rep.meta["deleted_claims"] = claims or [claim]
        replacement = None
        deadline = time.time() + 420
        while time.time() < deadline:
            pod = generator_pods(kind).get(lost_pod)
            if pod and pod["metadata"].get("uid") and pod.get("status", {}).get("podIP") != lost_ip and any(
                    c.get("type") == "Ready" and c.get("status") == "True" for c in pod.get("status", {}).get("conditions", [])):
                replacement = pod
                break
            time.sleep(5)
        events = kind.kubectl("get", "events", "--field-selector", f"involvedObject.name={lost_pod}", "-o",
                              "custom-columns=REASON:.reason,MSG:.message", "--no-headers", check=False).stdout
        rep.save_raw("replacement_events.txt", events[-4000:])
        if not replacement:
            rep.verdict("replacement_joins_fresh", False,
                        f"no Ready replacement for {lost_pod} within 420 s; events: {events.strip()[-300:]}")
            return rep.finish()
        new_target = f"{replacement['status']['podIP']}:9090"
        # A Ready pod reaches the controller's inventory through DNS discovery and the inventory
        # cache: allow up to 90 s and record how long it took.
        ready_at, row = time.time(), {}
        while time.time() < ready_at + 90:
            status, inventory = kind.api("GET", "system/inventory")
            row = next((g for g in (inventory.get("generators") or []) if str(g.get("target", "")).startswith(
                replacement["status"]["podIP"] + ":")), {}) if isinstance(inventory, dict) else {}
            if row:
                break
            time.sleep(2)
        rep.meta["replacement_in_inventory_after_ready_s"] = round(time.time() - ready_at, 1) if row else None
        rep.note("replacement_inventory_delay",
                 f"replacement listed in the inventory {rep.meta['replacement_in_inventory_after_ready_s']} s after it was Ready")
        rep.save_raw("replacement_inventory.json", row)
        leader_now = kind.leader()
        fresh = not row.get("safety_exits") and not row.get("last_safety_exit")
        rep.verdict("replacement_joins_fresh", bool(row) and fresh,
                    f"replacement {lost_pod} on {replacement['spec'].get('nodeName')} at {new_target}; in inventory: "
                    f"{bool(row)}; no inherited safety exits: {fresh}; current lease generation "
                    f"{leader_now.get('generation')}; inventory fields: {sorted(row)[:12]}")

        # A new run is placed on it; the old run stays dead.
        quiet_from = time.time()
        status, body = kind.api("POST", "tests", {
            "name": "t34-after", "duration": "45s", "project_id": config["project_id"],
            "assignment": {"failover_policy": "fail"},
            "groups": [{"name": "on-replacement", "script_id": config["script_id"], "vusers": 20, "ramp_up": "2s",
                        "assignment": {"mode": "specific_hosts", "selected_targets": [new_target]}}]})
        new_id = body.get("id") if isinstance(body, dict) else None
        new_final = "create failed"
        if new_id:
            status, _ = kind.start_run(new_id)
            new_final = kind.wait_status(new_id, kindlab.TERMINAL, 240) if status in (200, 202) else f"start HTTP {status}"
        new_load = kind.target_snapshot(new_id).get("target_requests") if new_id else 0
        new_record = kind.run(new_id) if new_id else {}
        rep.save_raw("new_run.json", new_record)
        shards = {s.get("target") for s in (new_record.get("generator_shards") or [])}
        rep.verdict("new_run_on_replacement", new_final in ("COMPLETE", "COMPLETED") and new_target in shards and new_load,
                    f"new run {new_final} on {sorted(shards)}; {new_load} requests; "
                    f"reason: {str(new_record.get('error') or '')[:240]}")
        old = kind.target_snapshot(test_id)
        revived = [s for s in (old.get("per_second_requests") or {}) if int(s) >= int(quiet_from)]
        old_status = kind.run(test_id).get("status")
        rep.verdict("old_run_not_revived", old_status == "FAILED" and not revived,
                    f"old run {old_status}; its requests after the replacement joined: {len(revived)} seconds with load")
    finally:
        if container:
            subprocess.run(["docker", "start", container], capture_output=True, timeout=120)
            deadline = time.time() + 240
            while time.time() < deadline and kind.node_ready(lost) != "True":
                time.sleep(5)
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
    parser.add_argument("--autoscaled", action="store_true",
                        help="release the fleet to KEDA after the node loss (variant kind-e4-autoscaled)")
    args = parser.parse_args()
    global AUTOSCALED
    AUTOSCALED = args.autoscaled
    config = kindlab.load_config()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(config, n, reset=not (args.no_reset and n == args.first_rep)))
        except Exception as err:
            print(f"rep {n}: error: {type(err).__name__}: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T34 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
