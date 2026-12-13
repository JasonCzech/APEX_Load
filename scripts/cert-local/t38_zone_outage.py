#!/usr/bin/env python3
"""T38 - Zone outage, logic only (local certification matrix, workstream 3, kind E4).

Each worker is labelled as its own zone and the controllers get a static generator list in which
every generator pod carries its worker's zone (`|region=`). A zone-weighted fail-policy run and a
continue-policy run that tolerates generator loss are started, then the worker hosting the leader
is stopped: one controller and half the generators at once. Pass when:
  - behaviour matches T13 plus generator loss: one leader at all times, a strictly higher lease
    generation, and the runs fail closed (a generator lost while no controller leads fails the
    run, by design) or, where recovery applies, continue;
  - the run record names the lost generators and their zone.
The worker is started again afterwards; runs still held then are resolved by the documented
administrator attestation, and whether they resolved without it is recorded separately. Storage, inter-zone partitions and more than three nodes
are not represented: this rehearses the procedure.

  CERT_KIND_CONFIG=/private/config.json t38_zone_outage.py [--reps 3] [--first-rep 1] [--no-reset]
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
from t13_leader_node_loss import ClusterSampler

ZONES = {"-worker": "zone-a", "-worker2": "zone-b"}


def zone_of(kind: kindlab.Kind, node: str) -> str:
    return ZONES[node.removeprefix(kind.cluster)]


def configure_zones(kind: kindlab.Kind) -> dict[str, str]:
    """Label the workers and give the controllers a per-pod, per-zone static generator list."""
    kindlab.hold_fleet_at(kind, 4)
    for suffix, zone in ZONES.items():
        kind.kubectl("label", "node", kind.cluster + suffix, f"topology.kubernetes.io/zone={zone}", "--overwrite",
                     namespaced=False)
    targets = {}
    for pod in kind.pods("apexload-generator"):
        ip, node = pod.get("status", {}).get("podIP"), pod["spec"].get("nodeName")
        if ip and node and not pod["metadata"].get("deletionTimestamp"):
            # Pod IPs, as DNS discovery yields: the controller ties a target to its StatefulSet
            # (needed for KEDA archive holds) by matching the address to a pod.
            targets[f"{ip}:9090"] = zone_of(kind, node)
    if set(targets.values()) != set(ZONES.values()):
        raise LabError(f"need generators in both zones: {targets}")
    value = ",".join(f"{t}|region={z}" for t, z in sorted(targets.items()))
    kind.kubectl("patch", "configmap", "apexload-data-platform", "--type=merge",
                 "-p", json.dumps({"data": {"APEXLOAD_GENERATORS": value}}))
    # The fleet is held at four (hold_fleet_at), so KEDA adds no generator the static list misses.
    kind.kubectl("rollout", "restart", "deployment/apexload-controller")
    kind.kubectl("rollout", "status", "deployment/apexload-controller", "--timeout=300s", timeout=330)
    deadline = time.time() + 180
    while time.time() < deadline:
        try:
            status, inventory = kind.api("GET", "system/inventory")
            gens = inventory.get("generators") if isinstance(inventory, dict) else None
            if gens and {g.get("region") for g in gens} >= set(ZONES.values()):
                return targets
        except Exception:
            pass
        time.sleep(5)
    raise LabError("controllers did not report the zoned generators")


DNS_DISCOVERY = False

# The opt-in node-read rule (deployments/k8s/aks/node-read.optional.yaml): the controller names a
# generator's zone from its node's topology.kubernetes.io/zone label (LC-16).
NODE_READ = f"""apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: apexload-fault-node-read
rules:
  - apiGroups: [""]
    resources: ["nodes"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: apexload-fault-node-read
subjects:
  - kind: ServiceAccount
    name: apexload-controller
    namespace: {kindlab.NAMESPACE}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: apexload-fault-node-read
"""


def configure_dns_zones(kind: kindlab.Kind) -> dict[str, str]:
    """Keep the profile's dns:// discovery (as a KEDA fleet runs), label the workers as zones and
    grant node read; return each generator pod's address and zone. Runs are then pinned to one pod
    per zone, because dns:// targets carry no region (LC-17)."""
    kindlab.hold_fleet_at(kind, 4)
    for suffix, zone in ZONES.items():
        kind.kubectl("label", "node", kind.cluster + suffix, f"topology.kubernetes.io/zone={zone}", "--overwrite",
                     namespaced=False)
    kind.kubectl("apply", "-f", "-", namespaced=False, input_text=NODE_READ)
    targets = {}
    for pod in kind.pods("apexload-generator"):
        ip, node = pod.get("status", {}).get("podIP"), pod["spec"].get("nodeName")
        if ip and node and not pod["metadata"].get("deletionTimestamp"):
            targets[f"{ip}:9090"] = zone_of(kind, node)
    if set(targets.values()) != set(ZONES.values()):
        raise LabError(f"need generators in both zones: {targets}")
    deadline = time.time() + 180
    while time.time() < deadline:
        try:
            status, inventory = kind.api("GET", "system/inventory")
            gens = {g.get("target"): g for g in (inventory.get("generators") or [])} if isinstance(inventory, dict) else {}
            if all(t in gens and (gens[t].get("pod_placement") or {}).get("uid") for t in targets):
                return targets
        except Exception:
            pass
        time.sleep(5)
    raise LabError("controllers did not place the discovered generators")


def create_pinned_run(kind: kindlab.Kind, name: str, policy: str, hosts: list[str], tolerate: bool) -> str:
    """A run with one group pinned to each of hosts (one per zone)."""
    assignment = {"failover_policy": policy, **({"tolerate_generator_loss": True} if tolerate else {})}
    body = {"name": name, "duration": "6m", "project_id": kind.config["project_id"], "assignment": assignment,
            "groups": [{"name": f"g{i + 1}", "script_id": kind.config["script_id"], "vusers": 40, "ramp_up": "5s",
                        "assignment": {"mode": "specific_hosts", "selected_targets": [host]}}
                       for i, host in enumerate(hosts)]}
    status, created = kind.api("POST", "tests", body)
    if status not in (200, 201) or not isinstance(created, dict) or not created.get("id"):
        raise LabError(f"create run failed: HTTP {status} {str(created)[:300]}")
    return created["id"]


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("T38", "kind-e4-dns" if DNS_DISCOVERY else "kind-e4", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"t38-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    sampler = None
    container = None
    try:
        targets = configure_dns_zones(kind) if DNS_DISCOVERY else configure_zones(kind)
        leader = kind.leader()
        lease_before = kind.lease()
        lost_node = leader["node"]
        lost_zone = zone_of(kind, lost_node)
        lost_targets = sorted(t for t, z in targets.items() if z == lost_zone)
        rep.meta.update({"namespace_uid": kind.namespace_uid(), "cluster": kind.cluster, "images": config["images"],
                         "zones": targets, "leader": leader, "lease_before": lease_before,
                         "lost_node": lost_node, "lost_zone": lost_zone, "lost_targets": lost_targets})
        probe.start()
        if DNS_DISCOVERY:
            by_zone = {z: sorted(t for t, tz in targets.items() if tz == z) for z in ZONES.values()}
            fail_id = create_pinned_run(kind, "t38-fail", "fail", [by_zone["zone-a"][0], by_zone["zone-b"][0]], False)
            cont_id = create_pinned_run(kind, "t38-continue", "continue", [by_zone["zone-a"][-1], by_zone["zone-b"][-1]], True)
        else:
            weighted = {"mode": "load_zone_weighted", "load_zone_weights": {"zone-a": 50, "zone-b": 50}}
            fail_id = kind.create_run("t38-fail", 80, "6m", "fail", groups=2, extra_assignment=weighted)
            cont_id = kind.create_run("t38-continue", 80, "6m", "continue", groups=2,
                                      extra_assignment={**weighted, "tolerate_generator_loss": True})
        for test_id in (fail_id, cont_id):
            status, body = kind.start_run(test_id)
            if status not in (200, 202):
                raise LabError(f"start failed: HTTP {status} {str(body)[:300]}")
        rep.meta.update({"fail_test_id": fail_id, "continue_test_id": cont_id})
        for test_id in (fail_id, cont_id):
            if kind.wait_status(test_id, {"RUNNING"}, 90) != "RUNNING":
                raise LabError(f"{test_id} never reached RUNNING")
        time.sleep(45)
        placed = {name: sorted({s.get("target") for s in (kind.run(tid).get("generator_shards") or [])})
                  for name, tid in (("fail", fail_id), ("continue", cont_id))}
        rep.save_raw("placement.json", placed)
        in_lost_zone = {name: [t for t in ts if t in lost_targets] for name, ts in placed.items()}
        rep.verdict("runs_span_both_zones", all(in_lost_zone.values()) and all(len(v) >= 2 for v in placed.values()),
                    f"placement: {placed}; on the zone to be lost ({lost_zone}): {in_lost_zone}")

        sampler = ClusterSampler(kind, lost_node)
        sampler.start()
        time.sleep(3)
        container = kind.node_container(lost_node)
        stopped_at = time.time()
        # SIGKILL at once: `docker stop -t 0` lets the node's systemd SIGTERM its pods first, so the
        # controllers shut down gracefully instead of disappearing (seen in T13 repetitions 2-3).
        subprocess.run(["docker", "kill", "--signal", "KILL", container], check=True, capture_output=True, timeout=60)
        # While the zone is down its generators cannot prove the run's work stopped, so the runs
        # are held STOPPING ("pending FAILED cleanup proof") - fail-closed by design.
        time.sleep(240)
        held = {name: kind.run(tid) for name, tid in (("fail", fail_id), ("continue", cont_id))}
        rep.save_raw("runs_zone_down.json", held)
        samples = sampler.stop()
        rep.save_raw("cluster_samples.json", samples)
        gens = [s["lease"]["generation"] for s in samples if s.get("lease")]
        published = [len((s.get("endpoint") or {}).get("addresses") or []) for s in samples]
        takeover = next((round(s["t"] - stopped_at, 1) for s in samples if s.get("lease")
                         and s["lease"]["owner"] != lease_before["owner"]), None)
        rep.verdict("one_leader_generation_rises",
                    gens and all(b >= a for a, b in zip(gens, gens[1:])) and max(gens) > lease_before["generation"]
                    and max(published, default=0) <= 1,
                    f"lease generation {lease_before['generation']} -> {max(gens) if gens else None}; takeover "
                    f"{takeover} s after the zone was lost; most addresses published at once {max(published, default=0)}")
        def closed(record: dict) -> bool:
            return record.get("status") == "FAILED" or (record.get("status") == "STOPPING"
                                                         and "pending FAILED" in str(record.get("error")))
        rep.verdict("runs_fail_closed_while_zone_down", all(closed(r) for r in held.values()),
                    f"4 min after the zone was lost: { {n: (r.get('status'), str(r.get('error'))[:90]) for n, r in held.items()} }")

        # The zone returns. Automatic resolution needs each generator the run reached to answer at
        # the address the run recorded; a restarted pod gets a new IP, so this lab (static pod-IP
        # targets, one per zone) records whether that happened and then takes the documented
        # recovery: an administrator attests the generators are stopped and the runs end FAILED.
        subprocess.run(["docker", "start", container], check=True, capture_output=True, timeout=120)
        restored_at = time.time()
        container = None
        deadline = time.time() + 240
        while time.time() < deadline and kind.node_ready(lost_node) != "True":
            time.sleep(5)
        returned: list[str] = []
        deadline = time.time() + 300
        while time.time() < deadline:
            pods = [q for q in kind.pods("apexload-generator") if q["spec"].get("nodeName") == lost_node]
            ready = [q for q in pods if any(c.get("type") == "Ready" and c.get("status") == "True"
                                            for c in q.get("status", {}).get("conditions", []))]
            if pods and len(ready) == len(pods):
                returned = sorted(f"{q['status']['podIP']}:9090" for q in ready)
                break
            time.sleep(5)
        readdressed = [t for t in lost_targets if t not in returned]
        rep.note("returned_generators", f"generators on {lost_node} ready again at {returned}; recorded addresses "
                 f"no longer served: {readdressed}", returned=returned, readdressed=readdressed)
        final: dict[str, str] = {}
        deadline = time.time() + 300
        while time.time() < deadline and len(final) < 2:
            for name, tid in (("fail", fail_id), ("continue", cont_id)):
                status = kind.run(tid).get("status")
                if name not in final and status in kindlab.TERMINAL:
                    final[name] = status
            time.sleep(5)
        automatic = dict(final)
        rep.verdict("runs_resolve_automatically_after_zone_returns",
                    automatic.get("fail") == "FAILED" and automatic.get("continue") == "FAILED",
                    f"{round(time.time() - restored_at)} s after the zone returned: {automatic or 'both still held'}; "
                    f"recorded generator addresses no longer served: {readdressed}")
        attested: dict[str, object] = {}
        for name, tid in (("fail", fail_id), ("continue", cont_id)):
            if name in final:
                continue
            code, body = kind.api("POST", f"tests/{tid}/interrupted-stop/resolve",
                                  {"attestation": "all-generator-processes-stopped",
                                   "note": "T38: zone restored; generators restarted on new addresses"})
            attested[name] = code if code in (200, 202, 204) else (code, str(body)[:160])
        deadline = time.time() + 90
        while time.time() < deadline and len(final) < 2:
            for name, tid in (("fail", fail_id), ("continue", cont_id)):
                status = kind.run(tid).get("status")
                if name not in final and status in kindlab.TERMINAL:
                    final[name] = status
            time.sleep(3)
        records = {name: kind.run(tid) for name, tid in (("fail", fail_id), ("continue", cont_id))}
        rep.save_raw("runs.json", records)
        rep.verdict("runs_end_failed_after_zone_returns", final.get("fail") == "FAILED" and final.get("continue") == "FAILED",
                    f"fail-policy {final.get('fail')}, continue-policy with generator-loss tolerance "
                    f"{final.get('continue')}; automatic {automatic}, attested {attested} (a generator lost while "
                    f"no controller leads fails the run, by design)")
        named = {}
        for name, record in {**{f"{n}_held": r for n, r in held.items()}, **records}.items():
            reason = str(record.get("error") or "")
            named[name] = {"lost_generator": any(t in reason or t.split(":")[0] in reason for t in lost_targets),
                           "lost_zone": lost_zone in reason}
        rep.verdict("report_names_lost_generators_and_zone",
                    all(any(v["lost_generator"] and v["lost_zone"] for k, v in named.items() if k.startswith(n))
                        for n in ("fail", "continue")),
                    f"reasons naming the lost generator / its zone: {named}; final reasons: "
                    f"{ {n: str(r.get('error'))[:200] for n, r in records.items()} }")
    finally:
        if sampler and sampler.is_alive():
            sampler.stop()
        if container:
            subprocess.run(["docker", "start", container], capture_output=True, timeout=120)
            deadline = time.time() + 240
            while time.time() < deadline and kind.node_ready(rep.meta.get("lost_node", "")) != "True":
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
    parser.add_argument("--discovery", choices=("static", "dns"), default="static",
                        help="dns: keep dns:// discovery and pin one group per zone (variant kind-e4-dns)")
    args = parser.parse_args()
    global DNS_DISCOVERY
    DNS_DISCOVERY = args.discovery == "dns"
    config = kindlab.load_config()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(config, n, reset=not (args.no_reset and n == args.first_rep)))
        except Exception as err:
            print(f"rep {n}: error: {type(err).__name__}: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T38 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
