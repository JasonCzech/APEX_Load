"""Unit tests for the pure parts of the kind scale-out harness (no cluster, no helm)."""
from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import render_scaleout as rs  # noqa: E402
import sokind  # noqa: E402

RUN = "0123456789abcdef"
CLUSTER = "apexload-fault-" + RUN
GEN_IMAGE = "docker.io/library/apexload-so-generator@sha256:" + "a" * 64

CHART_OUTPUT = f"""---
# Source: apexload/templates/controller-keda.yaml
apiVersion: keda.sh/v1alpha1
kind: ScaledObject
metadata:
  name: apexload-controller
  namespace: apexload-fault
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: apexload-controller
  minReplicaCount: 2
  maxReplicaCount: 3
  triggers:
    - type: prometheus
      metadata:
        serverAddress: {rs.PROMETHEUS}
        query: max(apexload_controller_autoscaling{{fleet="{RUN}",signal="desired_replicas"}})
---
# Source: apexload/templates/restart-controls.yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: apexload-restart-controls
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list", "delete", "patch"]
---
kind: RoleBinding
metadata:
  name: apexload-restart-controls
"""


class RenderTests(unittest.TestCase):
    def test_parse_chart_output(self):
        doc, verbs = rs.parse_chart_output(CHART_OUTPUT, RUN)
        self.assertIn("kind: ScaledObject", doc)
        self.assertEqual(verbs, ["get", "list", "delete", "patch"])

    def test_parse_chart_output_refuses_other_fleet_or_missing_patch(self):
        with self.assertRaises(rs.RenderError):
            rs.parse_chart_output(CHART_OUTPUT, "other")
        with self.assertRaises(rs.RenderError):
            rs.parse_chart_output(CHART_OUTPUT.replace('"delete", "patch"', '"delete"'), RUN)

    def test_shipped_chart_renders_when_helm_is_present(self):
        import shutil
        if not shutil.which("helm"):
            self.skipTest("helm not installed")
        doc, verbs = rs.render_chart(RUN)
        self.assertIn("patch", verbs)
        self.assertIn(f'fleet="{RUN}",signal="desired_replicas"', doc)

    def test_swap_base(self):
        self.assertEqual(rs.swap_base(["../../x/deployments/k8s/onprem-ha", "application-resources.json"]),
                         ["../../x/deployments/k8s/onprem-scaleout", "application-resources.json"])
        with self.assertRaises(rs.RenderError):
            rs.swap_base(["../onprem", "application-resources.json"])

    def test_scaleout_patches(self):
        patches = rs.scaleout_patches(RUN, CLUSTER, GEN_IMAGE, ["get", "list", "patch"])
        by_kind = {}
        for p in patches:
            body = json.loads(p["patch"])
            key = p.get("target", {}).get("kind") or body["kind"]
            by_kind[key] = body
        self.assertEqual(by_kind["ConfigMap"]["data"]["APEXLOAD_GENERATORS"],
                         "dns://apexload-generator-slot-{slot}.apexload-fault.svc:9090")
        spec = by_kind["Deployment"]["spec"]["template"]["spec"]
        self.assertEqual(spec["readinessGates"], [{"conditionType": rs.GATE_CONDITION}])
        env = {e["name"]: e["value"] for e in spec["containers"][0]["env"]}
        self.assertEqual(env["APEXLOAD_CONTROLLER_AUTOSCALING"], "true")
        self.assertEqual(env["APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME"], "apexload-controller.apexload-fault.svc")
        self.assertNotIn("requiredDuringSchedulingIgnoredDuringExecution", spec["affinity"]["podAntiAffinity"])
        slot1 = by_kind["StatefulSet"]["spec"]
        self.assertEqual(slot1["template"]["spec"]["containers"][0]["image"], GEN_IMAGE)
        self.assertEqual(slot1["volumeClaimTemplates"][0]["spec"]["storageClassName"], "standard")
        role = by_kind["Role"]
        self.assertEqual(role[0], {"op": "test", "path": "/rules/0/resources", "value": ["pods"]})
        self.assertEqual(role[1]["value"], ["get", "list", "patch"])

    def test_slot_scaledobject_from_shipped_overlay(self):
        doc = rs.slot_scaledobject(rs.AKS_SLOT_SCALEDOBJECTS.read_text(encoding="utf-8"), RUN)
        self.assertIn("name: apexload-generator-slot-1\n", doc)
        self.assertNotIn("apexload-generator-slot-2", doc)
        self.assertIn(f'fleet="{RUN}-slot-1"', doc)
        self.assertIn("  minReplicaCount: 2\n", doc)
        self.assertIn("  maxReplicaCount: 2\n", doc)
        self.assertNotIn("prometheus-operated", doc)

    def test_peer_secrets(self):
        items = rs.peer_secrets(RUN, "k" * 44, "CERT", "KEY", "CA")
        self.assertEqual([i["metadata"]["name"] for i in items], ["apexload-controller-peer", "apexload-controller-peer-tls"])
        self.assertTrue(all(i["immutable"] and i["metadata"]["labels"]["apexload.io/fault-run"] == RUN for i in items))

    def test_gate_actions(self):
        def pod(name, gate=None, deleting=False):
            conditions = [{"type": rs.GATE_CONDITION, "status": gate}] if gate else []
            meta = {"name": name, "uid": name + "-uid"}
            if deleting:
                meta["deletionTimestamp"] = "2026-12-14T00:00:00Z"
            return {"metadata": meta, "status": {"phase": "Running", "conditions": conditions}}
        pods = [pod("a"), pod("b", "True"), pod("c", "True"), pod("d", "False", deleting=True)]
        self.assertEqual(rs.gate_actions(pods, {"c"}), [("a", "a-uid", "True"), ("c", "c-uid", "False")])
        self.assertEqual(rs.gate_actions([pod("c", "False")], set()), [("c", "c-uid", "True")])


class ParseTests(unittest.TestCase):
    def test_lease_identity_and_slots(self):
        self.assertEqual(sokind.lease_slot("controller-execution-leader"), 0)
        self.assertEqual(sokind.lease_slot("controller-execution-slot-3"), 3)
        self.assertIsNone(sokind.lease_slot("other"))
        self.assertEqual(sokind.lease_holder_identity("pod-a/uuid-1/abc123/7"), "pod-a/uuid-1")
        self.assertEqual(sokind.lease_holder_identity("garbage"), "")
        self.assertEqual(sokind.pod_of("pod-a/uuid-1"), "pod-a")
        self.assertEqual(sokind.slot_list("[2, 1]"), [1, 2])
        self.assertEqual(sokind.slot_list(""), [])

    def test_snapshot_sql_quotes_only_uuids(self):
        sql = sokind.snapshot_sql(["11111111-2222-3333-4444-555555555555", "x'); DROP TABLE tests; --"])
        self.assertIn("'11111111-2222-3333-4444-555555555555'", sql)
        self.assertNotIn("DROP", sql)
        self.assertIn("'[]'::json", sokind.snapshot_sql([]))

    def test_normalize_db(self):
        raw = {"db_now": 1.0, "leases": [{"name": "controller-execution-slot-1", "owner": "p/u/n/2", "generation": 2,
                                          "acquired": 5.0, "live": True}],
               "scale": {"desired_slots": 2, "manual": "[1]", "retired": None, "draining": []},
               "instances": [], "tests": [{"id": "t", "status": "RUNNING", "slot": 1}]}
        db = sokind.normalize_db(raw)
        self.assertEqual(db["leases"][1]["holder"], "p/u")
        self.assertEqual(db["scale"]["manual"], [1])
        self.assertEqual(db["scale"]["retired"], [])
        self.assertEqual(db["tests"]["t"]["slot"], 1)

    def test_pod_view(self):
        view = sokind.pod_view({"metadata": {"name": "p", "uid": "u", "creationTimestamp": "2026-12-14T00:00:10Z",
                                             "annotations": {sokind.DELETION_COST_KEY: sokind.RETIRING_COST}},
                                "status": {"phase": "Running", "conditions": [{"type": "Ready", "status": "False"},
                                                                              {"type": sokind.GATE_CONDITION, "status": "True"}]}})
        self.assertFalse(view["ready"])
        self.assertEqual(view["gate"], "True")
        self.assertEqual(view["deletion_cost"], sokind.RETIRING_COST)
        self.assertEqual(view["created"], 1797206410.0)


ARCHIVE_CSV = "\n".join([
    "section,key,field,value",
    "overview,,completeness_status,complete",
    "metric_populations,action,count,1234",
    "archive_source,10.0.0.1:9090,generator_id,gen-slot-1-0",
    "archive_source,10.0.0.1:9090,collected,true",
    "archive_source,10.0.0.1:9090,groups,g1",
    "archive_source,10.0.0.2:9090,generator_id,gen-slot-1-1",
    "archive_source,10.0.0.2:9090,collected,true",
    "archive_source,10.0.0.2:9090,groups,g2",
]) + "\n"
ARCHIVE_RECORD = {"status": "COMPLETE", "execution_slot": 1, "groups": [{"name": "g1"}, {"name": "g2"}],
                  "assignment": {"mode": "auto"},
                  "live_metrics": {"generator_resources": {"gen-slot-1-0": {"target": "10.0.0.1:9090"},
                                                           "gen-slot-1-1": {"target": "10.0.0.2:9090"}}}}
SLOT1_GENERATORS = {"gen-slot-1-0": "10.0.0.1:9090", "gen-slot-1-1": "10.0.0.2:9090"}


def good_archive():
    return sokind.summarize_archive(200, ARCHIVE_CSV, ARCHIVE_RECORD, SLOT1_GENERATORS)


def pod(name, uid=None, ready=True, created=0.0, deleting=None, cost=None):
    return {"name": name, "uid": uid or name, "ready": ready, "created": created, "deleting": deleting,
            "deletion_cost": cost, "phase": "Running"}


def lease(holder, gen, live=True, acquired=0.0):
    return {"owner": f"{holder}/u/n/{gen}", "holder": f"{holder}/u", "generation": gen, "live": live, "acquired": acquired}


def s07_samples():
    base_pods = [pod("p0"), pod("p1")]
    out = []
    for t in range(0, 10):  # slot 0 saturated, slot 1 closed
        out.append({"t": 100.0 + t, "leases": {0: lease("p0", 2)}, "scale": {"desired_slots": 1, "last_scale_out_at": None},
                    "instances": [{"id": "p0/u", "slot": 0, "load": 1000}, {"id": "p1/u", "slot": None, "load": 0}],
                    "pods": base_pods, "replicas": 2,
                    "tests": {"A": {"status": "RUNNING", "slot": 0}}})
    out.append({"t": 111.0, "leases": {0: lease("p0", 2)}, "scale": {"desired_slots": 1, "last_scale_out_at": None},
                "instances": [{"id": "p0/u", "slot": 0, "load": 1000}], "pods": base_pods, "replicas": 2,
                "tests": {"A": {"status": "RUNNING", "slot": 0}, "W": {"status": "PENDING", "slot": None}}})
    out.append({"t": 113.0, "leases": {0: lease("p0", 2), 1: lease("p1", 1, acquired=112.5)},
                "scale": {"desired_slots": 2, "last_scale_out_at": 112.2},
                "instances": [{"id": "p0/u", "slot": 0, "load": 1000}, {"id": "p1/u", "slot": 1, "load": 0}],
                "pods": base_pods + [pod("p2", created=118.0, ready=False)], "replicas": 3,
                "tests": {"A": {"status": "RUNNING", "slot": 0}, "W": {"status": "RUNNING", "slot": 1}}})
    out.append({"t": 125.0, "leases": {0: lease("p0", 2), 1: lease("p1", 1, acquired=112.5)},
                "scale": {"desired_slots": 2, "last_scale_out_at": 112.2},
                "instances": [{"id": "p0/u", "slot": 0}, {"id": "p1/u", "slot": 1}, {"id": "p2/u", "slot": None}],
                "pods": base_pods + [pod("p2", created=118.0)], "replicas": 3,
                "tests": {"A": {"status": "COMPLETE", "slot": 0}, "W": {"status": "COMPLETE", "slot": 1}}})
    facts = {"primary": "p0", "standby": "p1", "initial_uids": ["p0", "p1"], "saturate_id": "A", "waiting_id": "W",
             "waiting_started_at": 110.5, "waiting_start_http": 200, "slot0_generation": 2,
             "placement_threshold": 0.25, "new_standby_bound": 120, "waiting_archive": good_archive()}
    return out, facts


class JudgeS07Tests(unittest.TestCase):
    def test_pass(self):
        samples, facts = s07_samples()
        verdict = {i["id"]: i for i in sokind.judge_s07(samples, facts)}
        self.assertEqual({k: v["status"] for k, v in verdict.items()},
                         {k: "PASS" for k in ("K7.1", "K7.2", "K7.3", "K7.4", "K7.5", "K7.6", "K7.7", "OUT")})
        self.assertTrue(verdict["K7.2"]["metrics"]["waiting_pending_before_scale_out"])
        self.assertEqual(sokind.result_of(list(verdict.values())), "PASS")
        self.assertEqual(verdict["K7.3"]["metrics"]["slot1_taken_after_scale_out_s"], 0.3)
        self.assertEqual(verdict["K7.5"]["metrics"]["pod_created_after_scale_out_s"], 5.8)

    def test_slow_take_and_wrong_holder_fail(self):
        samples, facts = s07_samples()
        for s in samples[-2:]:
            s["leases"][1] = lease("p0", 1, acquired=130.0)
        verdict = {i["id"]: i for i in sokind.judge_s07(samples, facts)}
        self.assertEqual(verdict["K7.3"]["status"], "FAIL")

    def test_removed_initial_pod_fails(self):
        samples, facts = s07_samples()
        samples[-1]["pods"] = [pod("p0"), pod("p2", created=118.0)]
        verdict = {i["id"]: i for i in sokind.judge_s07(samples, facts)}
        self.assertEqual(verdict["K7.6"]["status"], "FAIL")
        self.assertEqual(verdict["K7.6"]["metrics"]["removed"], 1)

    def verdict(self, samples, facts):
        return {i["id"]: i for i in sokind.judge_s07(samples, facts)}

    def test_slot0_not_saturated_fails(self):
        samples, facts = s07_samples()
        for s in samples:
            for i in s["instances"]:
                if i.get("slot") == 0:
                    i["load"] = 100
        self.assertEqual(self.verdict(samples, facts)["K7.1"]["status"], "FAIL")

    def test_slot1_already_open_fails(self):
        samples, facts = s07_samples()
        samples[9]["leases"][1] = lease("p1", 1)
        self.assertEqual(self.verdict(samples, facts)["K7.1"]["status"], "FAIL")

    def test_waiting_run_never_pending_fails(self):
        samples, facts = s07_samples()
        samples[10]["tests"]["W"]["status"] = "RUNNING"
        self.assertEqual(self.verdict(samples, facts)["K7.2"]["status"], "FAIL")

    def test_waiting_run_pending_only_after_slot1_opened_fails(self):
        samples, facts = s07_samples()
        samples[10]["scale"]["desired_slots"] = 2
        self.assertEqual(self.verdict(samples, facts)["K7.2"]["status"], "FAIL")

    def test_waiting_start_rejected_fails(self):
        samples, facts = s07_samples()
        facts["waiting_start_http"] = 409
        self.assertEqual(self.verdict(samples, facts)["K7.2"]["status"], "FAIL")

    def test_no_scale_out_fails(self):
        samples, facts = s07_samples()
        for s in samples:
            s["scale"] = {"desired_slots": 1, "last_scale_out_at": None}
        self.assertEqual(self.verdict(samples, facts)["K7.2"]["status"], "FAIL")

    def test_pod_created_before_scale_out_does_not_count(self):
        samples, facts = s07_samples()
        for s in samples:
            for p in s["pods"]:
                if p["name"] == "p2":
                    p["created"] = 105.0
        self.assertEqual(self.verdict(samples, facts)["K7.5"]["status"], "FAIL")

    def test_new_pod_too_late_or_never_ready_fails(self):
        samples, facts = s07_samples()
        facts["new_standby_bound"] = 5
        self.assertEqual(self.verdict(samples, facts)["K7.5"]["status"], "FAIL")
        samples, facts = s07_samples()
        samples[-1]["pods"] = samples[-1]["pods"][:2] + [pod("p2", created=118.0, ready=False)]
        self.assertEqual(self.verdict(samples, facts)["K7.5"]["status"], "FAIL")

    def test_incomplete_waiting_archive_fails(self):
        samples, facts = s07_samples()
        facts["waiting_archive"] = sokind.summarize_archive(200, ARCHIVE_CSV.replace("10.0.0.2:9090,collected,true",
                                                                                     "10.0.0.2:9090,collected,false"),
                                                            ARCHIVE_RECORD, SLOT1_GENERATORS)
        self.assertEqual(self.verdict(samples, facts)["K7.7"]["status"], "FAIL")
        facts.pop("waiting_archive")
        self.assertEqual(self.verdict(samples, facts)["K7.7"]["status"], "FAIL")

    def test_saturating_run_failed_fails_outcome(self):
        samples, facts = s07_samples()
        samples[-1]["tests"]["A"]["status"] = "FAILED"
        self.assertEqual(self.verdict(samples, facts)["OUT"]["status"], "FAIL")

    def test_empty_samples_fail_everything_without_raising(self):
        _, facts = s07_samples()
        verdict = self.verdict([], facts)
        self.assertEqual({v["status"] for k, v in verdict.items() if k != "K7.7"}, {"FAIL"})
        self.assertEqual(sokind.result_of(list(verdict.values())), "FAIL")

    def test_waiting_run_on_wrong_slot_fails(self):
        samples, facts = s07_samples()
        for s in samples:
            if "W" in s["tests"]:
                s["tests"]["W"]["slot"] = 0
        verdict = {i["id"]: i for i in sokind.judge_s07(samples, facts)}
        self.assertEqual(verdict["K7.4"]["status"], "FAIL")


def s08_samples(remove="p2", lower_during_hold=False, retake=False, held_drop_at=None, pending_after_release=0):
    owner1 = lease("p1", 3)
    samples = []

    def add(t, slot1, retiring, pods, replicas, c_status, retired=()):
        held = 3 if retiring and t < 235 else (2 if retiring and t < 300 else 0)
        if held_drop_at is not None and retiring and t >= held_drop_at:
            held = min(held, 2)
        samples.append({"t": t, "leases": {0: lease("p0", 2), **({1: slot1} if slot1 else {})},
                        "scale": {"desired_slots": 2 if not retired else 1, "manual": [1], "retired": list(retired),
                                  "retiring": retiring, "held": held},
                        "instances": [], "pods": pods, "replicas": replicas,
                        "slot1_pending_archives": 1 if t < 160 else (pending_after_release if t > 163 else 0),
                        "tests": {"B": {"status": "RUNNING", "slot": 0}, "C": {"status": c_status, "slot": 1}}})
    p0_nr = pod("p0", ready=False)
    for t in range(100, 160, 5):  # drained run still running, primary held not ready from 95
        add(t, owner1, "", [p0_nr, pod("p1"), pod("p2")], 3, "RUNNING")
    add(160, owner1, "", [p0_nr, pod("p1"), pod("p2")], 3, "COMPLETE")
    add(163, {**owner1, "live": False}, "p2/u", [p0_nr, pod("p1"), pod("p2", cost=sokind.RETIRING_COST)], 3, "COMPLETE", [1])
    for t in range(170, 230, 5):  # retiring pod not ready, primary still held: Q2 must hold
        add(t, lease("p2", 4) if retake and t == 200 else {**owner1, "live": False}, "p2/u",
            [p0_nr, pod("p1"), pod("p2", ready=False, cost=sokind.RETIRING_COST)],
            2 if lower_during_hold and t == 200 else 3, "COMPLETE", [1])
    for t in range(230, 330, 5):  # primary ready again; scale-in
        gone = t >= 300
        pods = [pod("p0"), pod("p1")] + ([] if gone else [pod("p2", ready=False, cost=sokind.RETIRING_COST,
                                                              deleting=295.0 if t >= 295 else None)])
        if remove != "p2" and gone:
            pods = [pod("p0"), pod("p2", ready=False)]
        add(t, {**owner1, "live": False}, "p2/u", pods, 2 if t >= 290 else 3, "COMPLETE", [1])
    samples[-1]["tests"]["B"]["status"] = "COMPLETE"
    facts = {"primary": "p0", "busy_id": "B", "drained_id": "C", "slot1_owner": owner1["owner"], "slot1_generation": 3,
             "slot0_generation": 2, "drain_http": 200, "drain_manual": [1], "drain_at": 99.0, "not_ready_from": 95.0,
             "not_ready_until": 228.0, "hold_min_s": 30, "removal_bound_s": 150, "retake_watch_s": 30,
             "retiring_readiness": [{"t": 175.0, "http": 503, "reason": "retiring", "pod": "p2", "uid": "p2"}],
             "drained_archive": good_archive()}
    return samples, facts


class JudgeS08Tests(unittest.TestCase):
    def verdict(self, **kwargs):
        samples, facts = s08_samples(**kwargs)
        return {i["id"]: i for i in sokind.judge_s08(samples, facts)}

    def test_pass(self):
        verdict = self.verdict()
        self.assertEqual({k: v["status"] for k, v in verdict.items()},
                         {k: "PASS" for k in ("K8.1", "K8.2", "K8.3", "K8.4", "K8.5", "K8.6", "K8.7", "OUT")}, verdict)
        self.assertEqual(verdict["K8.4"]["metrics"]["held_dropped_after_primary_ready_s"], 7.0)
        self.assertEqual(verdict["K8.7"]["metrics"]["slot1_pending_archives_at_release"], 0)
        self.assertEqual(verdict["K8.7"]["metrics"]["last_pending_archive_before_release_s"], 8.0)
        self.assertEqual(verdict["K8.5"]["metrics"]["removal_after_primary_ready_s"], 67.0)
        self.assertEqual(verdict["K8.2"]["metrics"]["released_after_end_s"], 3.0)

    def test_lowering_replicas_while_another_pod_is_not_ready_fails(self):
        self.assertEqual(self.verdict(lower_during_hold=True)["K8.4"]["status"], "FAIL")

    def test_removing_a_pod_other_than_the_retiring_one_fails(self):
        self.assertEqual(self.verdict(remove="p1")["K8.5"]["status"], "FAIL")

    def test_retaking_the_drained_slot_fails(self):
        self.assertEqual(self.verdict(retake=True)["K8.2"]["status"], "FAIL")

    def judged(self, samples, facts):
        return {i["id"]: i for i in sokind.judge_s08(samples, facts)}

    def test_rejected_drain_fails(self):
        samples, facts = s08_samples()
        facts["drain_http"] = 409
        self.assertEqual(self.judged(samples, facts)["K8.1"]["status"], "FAIL")
        samples, facts = s08_samples()
        facts["drain_manual"] = []
        self.assertEqual(self.judged(samples, facts)["K8.1"]["status"], "FAIL")

    def test_503_from_another_pod_does_not_count(self):
        samples, facts = s08_samples()
        facts["retiring_readiness"] = [{"t": 175.0, "http": 503, "reason": "retiring", "pod": "p1", "uid": "p1"}]
        verdict = self.judged(samples, facts)
        self.assertEqual(verdict["K8.3"]["status"], "FAIL")
        self.assertEqual(verdict["K8.3"]["metrics"]["readiness_probes_from_other_pods"], 1)
        facts["retiring_readiness"] = [{"t": 175.0, "http": 503, "reason": "retiring", "pod": "p2", "uid": "old-p2"}]
        self.assertEqual(self.judged(samples, facts)["K8.3"]["status"], "FAIL")
        facts["retiring_readiness"] = [{"t": 175.0, "http": 200, "reason": "ready", "pod": "p2", "uid": "p2"}]
        self.assertEqual(self.judged(samples, facts)["K8.3"]["status"], "FAIL")

    def test_primary_as_retiring_pod_fails(self):
        samples, facts = s08_samples()
        facts["primary"] = "p2"
        self.assertEqual(self.judged(samples, facts)["K8.3"]["status"], "FAIL")

    def test_hold_dropped_while_primary_not_ready_fails(self):
        verdict = self.verdict(held_drop_at=200)
        self.assertEqual(verdict["K8.4"]["status"], "FAIL")
        self.assertEqual(verdict["K8.4"]["metrics"]["min_held_in_hold"], 2)

    def test_hold_dropped_before_the_primary_is_ready_fails(self):
        samples, facts = s08_samples()
        live = sokind.judge_s08(samples, facts)
        self.assertEqual(sokind.result_of(live), "PASS")
        dropped = next(s for s in samples if s["t"] >= facts["not_ready_until"] and (s["scale"].get("held") or 0) < 3)
        dropped["pods"] = [dict(p, ready=False) if p["name"] == "p0" else p for p in dropped["pods"]]
        self.assertEqual(self.judged(samples, facts)["K8.4"]["status"], "FAIL")

    def test_sample_at_the_release_instant_is_outside_the_hold(self):
        samples, facts = s08_samples()
        primary_ready = {**samples[-1], "t": facts["not_ready_until"], "pods": [pod("p0"), pod("p1"),
                         pod("p2", ready=False, cost=sokind.RETIRING_COST)], "replicas": 3}
        primary_ready["scale"] = {**primary_ready["scale"], "held": 3}
        samples.append(primary_ready)
        samples.sort(key=lambda s: s["t"])
        self.assertEqual(self.judged(samples, facts)["K8.4"]["status"], "PASS")

    def at_until(self, **changes):
        """Insert the first post-release sample exactly at not_ready_until, changed as given."""
        samples, facts = s08_samples()
        base = next(x for x in samples if x["t"] == 225)
        sample = {**base, "t": facts["not_ready_until"], "scale": dict(base["scale"]),
                  "pods": [pod("p0"), pod("p1"), pod("p2", ready=False, cost=sokind.RETIRING_COST)]}
        if "held" in changes:
            sample["scale"]["held"] = changes["held"]
        if "replicas" in changes:
            sample["replicas"] = changes["replicas"]
        if changes.get("retiring_deleting"):
            sample["pods"] = [pod("p0"), pod("p1"), pod("p2", ready=False, cost=sokind.RETIRING_COST, deleting=228.0)]
        samples.append(sample)
        samples.sort(key=lambda x: x["t"])
        return self.judged(samples, facts)

    def test_drop_seen_in_the_first_post_release_sample_fails(self):
        verdict = self.at_until(held=2)
        self.assertEqual(verdict["K8.4"]["status"], "FAIL")
        self.assertEqual(verdict["K8.4"]["metrics"]["first_post_release_held"], 2)
        self.assertEqual(verdict["K8.4"]["metrics"]["first_post_release_after_s"], 0.0)
        self.assertEqual(self.at_until(replicas=2)["K8.4"]["status"], "FAIL")
        self.assertEqual(self.at_until(retiring_deleting=True)["K8.4"]["status"], "FAIL")
        self.assertEqual(self.at_until()["K8.4"]["status"], "PASS")

    def test_removal_seen_at_the_release_instant_fails(self):
        samples, facts = s08_samples()
        facts["not_ready_until"] = 295.0  # removal first seen (deleting) in the t == until sample
        self.assertEqual(self.judged(samples, facts)["K8.5"]["status"], "FAIL")

    def test_replicas_lowered_before_the_retiring_pod_was_not_ready_fails(self):
        samples, facts = s08_samples()
        next(x for x in samples if x["t"] == 110)["replicas"] = 2  # after not_ready_from (95), before retiring
        self.assertEqual(self.judged(samples, facts)["K8.4"]["status"], "FAIL")

    def test_removal_before_the_retiring_pod_was_not_ready_fails(self):
        samples, facts = s08_samples()
        for x in samples:
            if 120 <= x["t"] < 160:
                x["pods"] = [p for p in x["pods"] if p["name"] != "p1"]
        self.assertEqual(self.judged(samples, facts)["K8.4"]["status"], "FAIL")

    def test_pending_work_in_the_sample_just_before_release_fails(self):
        samples, facts = s08_samples()
        next(x for x in samples if x["t"] == 160)["slot1_pending_archives"] = 1
        verdict = self.judged(samples, facts)
        self.assertEqual(verdict["K8.7"]["status"], "FAIL")
        self.assertIn("indistinguishable", verdict["K8.7"]["detail"])

    def test_db_error_near_the_release_fails(self):
        samples, facts = s08_samples()
        samples.append({"t": 161.5, "db_error": "timeout", "pods": samples[12]["pods"], "replicas": 3})
        samples.sort(key=lambda x: x["t"])
        verdict = self.judged(samples, facts)
        self.assertEqual(verdict["K8.7"]["status"], "FAIL")
        self.assertIn("within 5 s", verdict["K8.7"]["detail"])
        self.assertEqual(verdict["K8.7"]["metrics"]["unread_samples_since_drain"], 1)

    def test_db_error_far_from_the_release_still_fails_unread(self):
        samples, facts = s08_samples()
        samples.append({"t": 250.5, "db_error": "timeout"})
        samples.sort(key=lambda x: x["t"])
        verdict = self.judged(samples, facts)
        self.assertEqual(verdict["K8.7"]["status"], "FAIL")
        self.assertIn("unreadable in 1 samples", verdict["K8.7"]["detail"])

    def test_hold_never_dropped_fails(self):
        samples, facts = s08_samples()
        for s in samples:
            if s["scale"]["retiring"]:
                s["scale"]["held"] = 3
        self.assertEqual(self.judged(samples, facts)["K8.4"]["status"], "FAIL")

    def test_short_hold_fails(self):
        samples, facts = s08_samples()
        facts["hold_min_s"] = 120
        self.assertEqual(self.judged(samples, facts)["K8.4"]["status"], "FAIL")

    def test_removal_outside_the_time_bound_fails(self):
        samples, facts = s08_samples()
        facts["removal_bound_s"] = 30
        self.assertEqual(self.judged(samples, facts)["K8.5"]["status"], "FAIL")
        samples, facts = s08_samples()
        facts["not_ready_until"] = 296.0  # removal seen before the primary was ready again
        self.assertEqual(self.judged(samples, facts)["K8.5"]["status"], "FAIL")

    def test_slot0_term_change_or_busy_run_moved_fails(self):
        samples, facts = s08_samples()
        samples[-1]["leases"][0] = lease("p0", 5)
        self.assertEqual(self.judged(samples, facts)["K8.6"]["status"], "FAIL")
        samples, facts = s08_samples()
        samples[-1]["tests"]["B"]["slot"] = 1
        self.assertEqual(self.judged(samples, facts)["K8.6"]["status"], "FAIL")
        samples, facts = s08_samples()
        samples[-1]["pods"] = [pod("p0", uid="p0-new"), pod("p1")]
        self.assertEqual(self.judged(samples, facts)["K8.6"]["status"], "FAIL")

    def test_archive_work_at_release_or_incomplete_archive_fails(self):
        samples, facts = s08_samples()
        samples[13]["slot1_pending_archives"] = 1  # t=163, the release snapshot
        self.assertEqual(self.judged(samples, facts)["K8.7"]["status"], "FAIL")
        self.assertEqual(self.verdict(pending_after_release=1)["K8.7"]["status"], "FAIL")
        samples, facts = s08_samples()
        facts["drained_archive"] = sokind.summarize_archive(404, "", {}, SLOT1_GENERATORS)
        self.assertEqual(self.judged(samples, facts)["K8.7"]["status"], "FAIL")
        samples, facts = s08_samples()
        samples[5]["slot1_pending_archives"] = None
        self.assertEqual(self.judged(samples, facts)["K8.7"]["status"], "FAIL")

    def test_drained_run_failed_fails_outcome(self):
        samples, facts = s08_samples()
        samples[-1]["tests"]["C"]["status"] = "FAILED"
        self.assertEqual(self.judged(samples, facts)["OUT"]["status"], "FAIL")

    def test_empty_samples_fail_without_raising(self):
        _, facts = s08_samples()
        verdict = self.judged([], facts)
        for cid in ("K8.2", "K8.3", "K8.4", "K8.5", "K8.7", "OUT"):
            self.assertEqual(verdict[cid]["status"], "FAIL", cid)
        self.assertEqual(sokind.result_of(list(verdict.values())), "FAIL")

    def test_release_before_the_run_ends_fails(self):
        samples, facts = s08_samples()
        samples[3]["leases"][1] = {**samples[3]["leases"][1], "live": False}
        verdict = {i["id"]: i for i in sokind.judge_s08(samples, facts)}
        self.assertEqual(verdict["K8.2"]["status"], "FAIL")


class ArchiveTests(unittest.TestCase):
    def test_summarize_and_pass(self):
        archive = good_archive()
        self.assertEqual(archive["completeness"], "complete")
        self.assertEqual(archive["action_count"], 1234)
        self.assertEqual(sorted(archive["sources"]), ["10.0.0.1:9090", "10.0.0.2:9090"])
        self.assertEqual(sokind.archive_problems(archive), [])

    def test_failures(self):
        def problems(csv_text=ARCHIVE_CSV, record=ARCHIVE_RECORD, http=200, expected=SLOT1_GENERATORS):
            return sokind.archive_problems(sokind.summarize_archive(http, csv_text, record, expected))
        self.assertTrue(problems(http=404, csv_text=""))
        self.assertTrue(problems(csv_text=ARCHIVE_CSV.replace("complete", "incomplete")))
        self.assertTrue(problems(csv_text=ARCHIVE_CSV.replace("action,count,1234", "action,count,0")))
        # a dispatched generator with no archived source
        self.assertTrue(problems(csv_text="\n".join(l for l in ARCHIVE_CSV.splitlines() if "10.0.0.2" not in l)))
        self.assertTrue(problems(record={**ARCHIVE_RECORD, "groups": [{"name": "g1"}, {"name": "g3"}]}))
        # a generator of the slot absent from the archive, or one from another slot present
        self.assertTrue(problems(expected={**SLOT1_GENERATORS, "gen-slot-1-2": "10.0.0.3:9090"}))
        self.assertTrue(problems(expected={"gen-slot-1-0": "10.0.0.1:9090"}))
        self.assertTrue(problems(expected={}))
        # the archive names a different generator at a slot address
        self.assertTrue(problems(expected={"gen-slot-1-0": "10.0.0.1:9090", "gen-slot-0-0": "10.0.0.2:9090"}))
        # streamed generators differ from the slot's
        self.assertTrue(problems(record={**ARCHIVE_RECORD, "live_metrics": {}}))
        self.assertTrue(problems(record={**ARCHIVE_RECORD, "groups": []}))
        self.assertTrue(problems(csv_text=ARCHIVE_CSV.replace("generator_id,gen-slot-1-1", "generator_id,")))
        self.assertTrue(sokind.archive_problems(None))


class RawRoundTripTests(unittest.TestCase):
    """Saved raw judge inputs must judge exactly as the live run did (JSON turns int keys into strings)."""

    def _round_trip(self, scenario, samples, facts):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "raw.json"
            path.write_text(json.dumps({"scenario": scenario, "rep": 1, "facts": facts, "samples": samples}))
            return sokind.judge_raw(sokind.load_raw(path))

    def test_s07_round_trip_matches_live_judgement(self):
        samples, facts = s07_samples()
        live = sokind.judge_s07(samples, facts)
        self.assertEqual(sokind.result_of(live), "PASS")
        self.assertEqual(self._round_trip("S07", samples, facts), live)

    def test_s08_round_trip_matches_live_judgement(self):
        samples, facts = s08_samples()
        live = sokind.judge_s08(samples, facts)
        self.assertEqual(sokind.result_of(live), "PASS")
        self.assertEqual(self._round_trip("S08", samples, facts), live)

    def test_s08_round_trip_keeps_a_failure(self):
        samples, facts = s08_samples(retake=True)
        live = sokind.judge_s08(samples, facts)
        self.assertEqual(sokind.result_of(live), "FAIL")
        self.assertEqual(self._round_trip("S08", samples, facts), live)

    def test_only_lease_maps_are_converted(self):
        samples, facts = s08_samples()
        samples[0]["tests"] = {"123": {"status": "RUNNING"}}
        facts["drain_manual"] = {"7": True}
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "raw.json"
            path.write_text(json.dumps({"scenario": "S08", "rep": 1, "facts": facts, "samples": samples}))
            raw = sokind.load_raw(path)
        self.assertIn("123", raw["samples"][0]["tests"])
        self.assertIn("7", raw["facts"]["drain_manual"])
        self.assertIn(0, raw["samples"][0]["leases"])

    def test_unknown_scenario_is_refused(self):
        with self.assertRaises(ValueError):
            sokind.judge_raw({"scenario": "S99", "facts": {}, "samples": []})


class RunnerHelperTests(unittest.TestCase):
    def test_file_embeds(self):
        import run_kind
        commit = "fe12bdc7b967a330840e073b675c34cc91365400"
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "bin"
            path.write_bytes(b"x" * 13 + commit.encode() + b"y" * 50)
            for chunk in (7, 16, 41, 1024):  # the needle straddles chunk boundaries
                self.assertTrue(run_kind.file_embeds(str(path), commit, chunk=chunk), chunk)
            self.assertFalse(run_kind.file_embeds(str(path), commit[:-1] + "1", chunk=16))

    def test_go_command(self):
        import os
        import run_kind
        saved = os.environ.pop(run_kind.GO_WRAPPER_ENV, None)
        try:
            self.assertEqual(run_kind.go_command({}), ["go"])
            self.assertEqual(run_kind.go_command({"go_wrapper": "/x/slot run.sh"}), ["/x/slot", "run.sh", "go"])
            self.assertEqual(run_kind.go_command({"go_wrapper": "'/x/slot run.sh'"}), ["/x/slot run.sh", "go"])
            os.environ[run_kind.GO_WRAPPER_ENV] = "/env/wrap"
            self.assertEqual(run_kind.go_command({"go_wrapper": "/x/w"}), ["/env/wrap", "go"])
        finally:
            os.environ.pop(run_kind.GO_WRAPPER_ENV, None)
            if saved is not None:
                os.environ[run_kind.GO_WRAPPER_ENV] = saved

    def test_images_under_test_requires_full_commit(self):
        import run_kind
        with self.assertRaises(sokind.LabError):
            run_kind.images_under_test({"binary_commit": "fe12bdc7b", "image_tags": {}, "images": {}})


class EvidenceTests(unittest.TestCase):
    def test_result_of(self):
        self.assertEqual(sokind.result_of([]), "FAIL")
        self.assertEqual(sokind.result_of([sokind.check("a", "a", True)]), "PASS")
        self.assertEqual(sokind.result_of([sokind.check("a", "a", True), sokind.check("b", "b", None)]), "FAIL")
        self.assertEqual(sokind.result_of([sokind.check("a", "a", False)]), "FAIL")

    def test_find_secrets(self):
        self.assertEqual(sokind.find_secrets("nothing here", ["s3cr3t-value-123456"]), [])
        self.assertEqual(sokind.find_secrets("x s3cr3t-value-123456 y", ["s3cr3t-value-123456"]), ["private value #0"])
        self.assertIn("pem", sokind.find_secrets("-----BEGIN PRIVATE KEY-----", []))
        self.assertIn("bearer", sokind.find_secrets("Authorization: Bearer abcdefghijklmnopqrstu", []))

    def test_write_evidence_refuses_secrets_and_writes_two_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / "S07" / "rep-1"
            with self.assertRaises(sokind.LabError):
                sokind.write_evidence(target, {"x": "credential-abcdefghijkl"}, {}, ["credential-abcdefghijkl"])
            self.assertFalse(target.exists())
            sokind.write_evidence(target, {"scenario": "S07"}, {"result": "PASS"}, ["credential-abcdefghijkl"])
            self.assertEqual(sorted(p.name for p in target.iterdir()), ["meta.json", "verdicts.json"])

    def test_removed_pods(self):
        samples = [{"t": 1, "pods": [pod("a"), pod("b")]}, {"t": 2, "pods": [pod("a", deleting=1.5), pod("b")]},
                   {"t": 3, "pods": [pod("b")]}]
        self.assertEqual(sokind.removed_pods(samples), [{"name": "a", "uid": "a", "deletion_at": 1.5, "seen_at": 2}])


if __name__ == "__main__":
    unittest.main()
