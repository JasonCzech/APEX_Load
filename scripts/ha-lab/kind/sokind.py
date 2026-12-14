"""Scale-out lab helpers on the owned kind cluster: state samples, pure judges, evidence.

`Lab` extends scripts/cert-local/kindlab.Kind (owned kubeconfig/context/namespace, API
through a loopback port-forward to the slot-0 primary bound via the
apexload-controller-active EndpointSlice, trusted-header credentials, psql in
apexload-postgres-0). A sample is one PostgreSQL snapshot (slot leases, scale state,
controller registry, the scenario's tests) plus one Kubernetes listing (controller pods
with readiness, gate and pod-deletion-cost; the controller Deployment; its KEDA HPA).

The judge functions are pure and unit-tested (test_sokind.py). Evidence is meta.json and
verdicts.json only, in the shape of docs/qa/ha-audit/evidence-2026-12-12/multi-slot-reps,
and is scanned for every private credential before it is written.
"""
from __future__ import annotations

import csv
import io
import json
import re
import subprocess
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
sys.path.insert(0, str(REPO / "scripts" / "cert-local"))

import kindlab  # noqa: E402
from kindlab import LabError  # noqa: E402

GATE_CONDITION = "lab.apexload.io/ready"
DELETION_COST_KEY = "controller.kubernetes.io/pod-deletion-cost"
RETIRING_COST = "-2147483647"
TERMINAL = frozenset({"COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED"})
COMPLETE = ("COMPLETE", "COMPLETED")
RENEW_INTERVAL = 10.0  # defaultExecutionLeaseRenew (pkg/api/execution_leadership.go)


def lease_slot(name: str) -> int | None:
    if name == "controller-execution-leader":
        return 0
    match = re.fullmatch(r"controller-execution-slot-([0-9]+)", name or "")
    return int(match.group(1)) if match else None


def lease_holder_identity(token: str) -> str:
    """Controller ID inside `<controller ID>/<nonce>/<attempt>` (the ID may contain "/")."""
    rest, sep, attempt = (token or "").rpartition("/")
    if not sep or not attempt.isdigit():
        return ""
    controller, sep, nonce = rest.rpartition("/")
    if not sep or not controller or not nonce:
        return ""
    return controller


def pod_of(instance_id: str) -> str:
    """Controller IDs are `<pod name>/<uuid>` in Kubernetes (hostname = pod name)."""
    return (instance_id or "").split("/", 1)[0]


def slot_list(raw) -> list[int]:
    if isinstance(raw, str):
        try:
            raw = json.loads(raw) if raw.strip() else []
        except ValueError:
            return []
    return sorted(int(x) for x in raw or [] if isinstance(x, int))


def k8s_time(value: str | None) -> float | None:
    if not value:
        return None
    return datetime.strptime(value, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc).timestamp()


def pod_view(pod: dict) -> dict:
    meta, status = pod.get("metadata", {}), pod.get("status", {})
    conditions = {c.get("type"): c for c in status.get("conditions", []) or []}
    return {
        "name": meta.get("name"), "uid": meta.get("uid"), "created": k8s_time(meta.get("creationTimestamp")),
        "deleting": k8s_time(meta.get("deletionTimestamp")), "phase": status.get("phase"), "ip": status.get("podIP"),
        "ready": conditions.get("Ready", {}).get("status") == "True",
        "containers_ready": conditions.get("ContainersReady", {}).get("status") == "True",
        "gate": conditions.get(GATE_CONDITION, {}).get("status"),
        "deletion_cost": (meta.get("annotations") or {}).get(DELETION_COST_KEY),
        "node": pod.get("spec", {}).get("nodeName"),
        "restarts": sum(c.get("restartCount", 0) for c in status.get("containerStatuses", []) or []),
    }


def snapshot_sql(test_ids: list[str]) -> str:
    ids = ",".join("'" + t.replace("'", "''") + "'" for t in test_ids if re.fullmatch(r"[0-9a-f-]{36}", t))
    tests = (f"(SELECT coalesce(json_agg(json_build_object('id',id,'status',status,'slot',execution_slot,"
             f"'placement',placement_state)),'[]') FROM tests WHERE id IN ({ids}))") if ids else "'[]'::json"
    return (
        "SELECT json_build_object("
        "'db_now', extract(epoch from clock_timestamp()),"
        "'leases', (SELECT coalesce(json_agg(json_build_object('name',name,'owner',owner_id,'generation',generation,"
        "'acquired',extract(epoch from acquired_at),'live',expires_at > clock_timestamp())),'[]') FROM scheduler_leases "
        "WHERE name='controller-execution-leader' OR name LIKE 'controller-execution-slot-%'),"
        "'scale', (SELECT row_to_json(s) FROM (SELECT desired_slots, draining_slots_json AS draining, "
        "manual_drain_slots_json AS manual, retired_slots_json AS retired, retiring_instance_id AS retiring, "
        "held_desired_replicas AS held, extract(epoch from last_scale_out_at) AS last_scale_out_at, "
        "extract(epoch from last_scale_in_at) AS last_scale_in_at, revision FROM controller_scale_state WHERE id = 1) s),"
        "'instances', (SELECT coalesce(json_agg(json_build_object('id',id,'slot',execution_slot,'state',state,"
        "'load',load_score_milli,'started',extract(epoch from started_at))),'[]') FROM controller_instances "
        "WHERE expires_at > clock_timestamp()),"
        # Slot 1's pending archive work, as CheckWorkerSlotEmptinessContext counts it
        # (pkg/storage/scaleout_scale_state.go): an unclaimed finalization job or an
        # unresolved, unexhausted collection intent of a test run on slot 1.
        "'slot1_pending_archives', (SELECT COUNT(*) FROM tests t WHERE t.execution_slot = 1 AND ("
        "EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = t.id AND COALESCE(j.refresh_token, '') = '') "
        "OR EXISTS (SELECT 1 FROM run_archive_collection_intents c WHERE c.test_id = t.id AND c.project_id = t.project_id "
        "AND c.test_start_time = t.start_time AND c.resolved::text NOT IN ('1','true') "
        "AND c.exhausted::text NOT IN ('1','true')))),"
        "'tests', " + tests + ")"
    )


def normalize_db(raw: dict) -> dict:
    leases = {}
    for row in raw.get("leases") or []:
        slot = lease_slot(row.get("name"))
        if slot is not None:
            leases[slot] = {"owner": row.get("owner"), "holder": lease_holder_identity(row.get("owner") or ""),
                            "generation": row.get("generation"), "acquired": row.get("acquired"), "live": bool(row.get("live"))}
    scale = raw.get("scale") or {}
    scale = {**scale, "draining": slot_list(scale.get("draining")), "manual": slot_list(scale.get("manual")),
             "retired": slot_list(scale.get("retired"))}
    return {"db_now": raw.get("db_now"), "leases": leases, "scale": scale, "instances": raw.get("instances") or [],
            "slot1_pending_archives": raw.get("slot1_pending_archives"),
            "tests": {t["id"]: t for t in raw.get("tests") or []}}


class Lab(kindlab.Kind):
    def __init__(self, config: dict) -> None:
        super().__init__(config)
        self.test_ids: list[str] = []

    def db(self) -> dict:
        return normalize_db(json.loads(self.psql(snapshot_sql(self.test_ids), timeout=15)))

    def cluster_objects(self) -> dict:
        items = self.get("pods,deployments,hpa", timeout=20)["items"]
        pods = [pod_view(i) for i in items if i["kind"] == "Pod"
                and i["metadata"].get("labels", {}).get("app.kubernetes.io/name") == "apexload-controller"]
        deployment = next((i for i in items if i["kind"] == "Deployment" and i["metadata"]["name"] == "apexload-controller"), {})
        hpa = next((i for i in items if i["kind"] == "HorizontalPodAutoscaler"
                    and i.get("spec", {}).get("scaleTargetRef", {}).get("name") == "apexload-controller"), {})
        return {"pods": pods, "replicas": deployment.get("spec", {}).get("replicas"),
                "ready_replicas": deployment.get("status", {}).get("readyReplicas"),
                "hpa_desired": hpa.get("status", {}).get("desiredReplicas"),
                "hpa_metric": _hpa_metric(hpa)}

    def sample(self) -> dict:
        t = time.time()
        out = {"t": round(t, 3)}
        try:
            out.update(self.db())
        except (LabError, subprocess.TimeoutExpired, ValueError) as err:
            out["db_error"] = str(err)[:160]
        try:
            out.update(self.cluster_objects())
        except (LabError, subprocess.TimeoutExpired, ValueError) as err:
            out["k8s_error"] = str(err)[:160]
        return out

    def primary_pod(self) -> str:
        return self.leader()["pod"]

    def readiness(self, pod: str) -> tuple[int, object]:
        address = self.forward(pod, 8080)
        status, body = self.http("GET", f"http://{address}/api/v1/system/readiness", timeout=5)
        if status == 0:
            self.drop_forward(pod, 8080)
        return status, body

    def update_scaling_settings(self, values: dict) -> dict:
        """GET + PUT /api/v1/system/settings with If-Match, changing controller_scaling only."""
        pod = self.primary_pod()
        address = self.forward(pod, 8080)
        url = f"http://{address}/api/v1/system/settings"
        request = kindlab.urllib.request.Request(url, headers=self.api_headers())
        with self.opener.open(request, timeout=15) as response:
            etag = response.headers.get("ETag", "")
            body = json.loads(response.read())
        settings = body.get("settings") if isinstance(body.get("settings"), dict) else dict(body)
        payload = dict(settings)
        payload.setdefault("controller_scaling", {}).update(values)
        revision = body.get("revision") or settings.get("revision") or etag.strip('"')
        if revision:
            payload["expected_revision"] = revision
        headers = {**self.api_headers(), "If-Match": etag or f'"{revision}"'}
        status, updated = self.http("PUT", url, payload, headers, timeout=15)
        if status != 200 or not isinstance(updated, dict):
            raise LabError(f"PUT /api/v1/system/settings failed: HTTP {status} {str(updated)[:200]}")
        got = (updated.get("settings") or updated).get("controller_scaling", {})
        return {k: got.get(k) for k in values}

    def archive_csv(self, test_id: str, timeout: float = 120.0) -> tuple[int, str]:
        """The run's engineer archive report as CSV (the Compose lab's _wait_archive_csv), polled until 200."""
        deadline = time.time() + timeout
        status, text = 0, ""
        while time.time() < deadline:
            address = self.forward(self.primary_pod(), 8080)
            url = f"http://{address}/api/v1/tests/{test_id}/archive/report?profile=engineer&format=csv"
            request = kindlab.urllib.request.Request(url, headers=self.api_headers())
            try:
                with self.opener.open(request, timeout=20) as response:
                    status, text = response.status, response.read(16 * 1024 * 1024).decode("utf-8", "replace")
            except kindlab.urllib.error.HTTPError as err:
                status, text = err.code, ""
            except Exception:  # connection reset, timeout: retry
                status, text = 0, ""
            if status == 200 and text:
                return status, text
            time.sleep(2)
        return status, text

    def slot_generators(self, slot: int) -> dict[str, str]:
        """The slot's generator pods (StatefulSet apexload-generator for slot 0, apexload-generator-slot-N
        otherwise) as {pod name: "<pod IP>:9090"}, the addresses the archive names its sources by."""
        pattern = re.compile(r"apexload-generator-[0-9]+" if slot == 0 else rf"apexload-generator-slot-{slot}-[0-9]+")
        return {p["metadata"]["name"]: f"{p['status'].get('podIP')}:9090" for p in self.get("pods", timeout=20)["items"]
                if pattern.fullmatch(p["metadata"]["name"]) and p["status"].get("podIP")}

    def archive_facts(self, test_id: str, slot: int) -> dict:
        status, text = self.archive_csv(test_id)
        record_status, record = self.api("GET", f"tests/{test_id}", timeout=15)
        return summarize_archive(status, text, record if record_status == 200 and isinstance(record, dict) else {},
                                 self.slot_generators(slot))

    def create_and_start(self, name: str, duration: int, vusers: int = 4, groups: int = 2) -> tuple[str, int, object]:
        test_id = self.create_run(name, vusers, f"{duration}s", policy="continue", groups=groups)
        self.test_ids.append(test_id)
        status, body = self.start_run(test_id)
        return test_id, status, body


def _hpa_metric(hpa: dict):
    for metric in hpa.get("status", {}).get("currentMetrics", []) or []:
        external = metric.get("external") or {}
        current = external.get("current") or {}
        return current.get("averageValue") or current.get("value")
    return None


# --- pure judges ---------------------------------------------------------------------------

def check(cid: str, title: str, ok: bool | None, detail: str = "", **metrics) -> dict:
    status = "NA" if ok is None else ("PASS" if ok else "FAIL")
    return {"id": cid, "title": title, "status": status, "detail": "" if ok else detail, "metrics": metrics}


def first(samples: list[dict], predicate, after: float | None = None) -> dict | None:
    for s in samples:
        if after is not None and s["t"] < after:
            continue
        try:
            if predicate(s):
                return s
        except (KeyError, TypeError, AttributeError):
            continue
    return None


def test_state(sample: dict, test_id: str) -> dict:
    return (sample.get("tests") or {}).get(test_id) or {}


def live_pods(sample: dict) -> dict[str, dict]:
    return {p["name"]: p for p in sample.get("pods") or [] if p.get("phase") not in ("Failed", "Succeeded")}


def removed_pods(samples: list[dict]) -> list[dict]:
    """Pods that disappeared or were marked for deletion, each with when it was first seen deleting/gone."""
    seen: dict[str, dict] = {}
    gone: dict[str, dict] = {}
    for s in samples:
        if "pods" not in s:
            continue
        current = {p["uid"]: p for p in s["pods"]}
        for uid, pod in current.items():
            seen[uid] = pod
            if pod.get("deleting") and uid not in gone:
                gone[uid] = {"name": pod["name"], "uid": uid, "deletion_at": pod["deleting"], "seen_at": s["t"]}
        for uid, pod in seen.items():
            if uid not in current and uid not in gone:
                gone[uid] = {"name": pod["name"], "uid": uid, "deletion_at": None, "seen_at": s["t"]}
    return list(gone.values())


def summarize_archive(http: int, csv_text: str, record: dict, expected: dict[str, str]) -> dict:
    """The parts of a run's archive report and record that the archive invariant judges.

    Rows are (section, key, field, value); `archive_source` rows name every generator whose
    results were collected (scripts/ha-lab/scenarios_scaleout_extra.parse_archive_sources).
    `expected` is the run's slot generator set from Kubernetes ({pod name: "IP:9090"}); the
    runs are auto-assigned, so the record carries no assignment.selected_targets, and
    live_metrics.generator_resources (the generators that streamed) is the cross-check.
    """
    rows: dict[tuple[str, str, str], str] = {}
    sources: dict[str, dict] = {}
    for row in csv.reader(io.StringIO(csv_text or "")):
        if len(row) < 4:
            continue
        rows.setdefault((row[0], row[1], row[2]), row[3])
        if row[0] == "archive_source" and row[1]:
            entry = sources.setdefault(row[1], {"generator_id": "", "collected": "", "groups": []})
            if row[2] in ("generator_id", "collected"):
                entry[row[2]] = row[3]
            elif row[2] == "groups":
                entry["groups"] = sorted(g.strip() for g in row[3].split(";") if g.strip())
    try:
        actions = int(float(rows.get(("metric_populations", "action", "count"), "nan")))
    except ValueError:
        actions = None
    groups = sorted(str(g.get("name")) for g in record.get("groups") or [] if isinstance(g, dict) and g.get("name"))
    streamed = {str(name): str((snap or {}).get("target", ""))
                for name, snap in ((record.get("live_metrics") or {}).get("generator_resources") or {}).items()}
    return {"http": http, "csv_bytes": len(csv_text or ""),
            "completeness": rows.get(("overview", "", "completeness_status"), ""), "action_count": actions,
            "sources": sources, "expected_generators": dict(sorted(expected.items())),
            "streamed_generators": dict(sorted(streamed.items())), "groups": groups,
            "record_status": record.get("status"), "record_slot": record.get("execution_slot")}


def archive_problems(archive: dict | None) -> list[str]:
    """Complete archive: CSV present, completeness complete/needs_review, actions counted, a
    collected source from every generator of the run's slot (and none from another), the same
    generators that streamed live metrics, and every group covered."""
    if not archive:
        return ["archive not fetched"]
    problems = []
    if archive.get("http") != 200 or not archive.get("csv_bytes"):
        problems.append(f"archive/report CSV HTTP {archive.get('http')} ({archive.get('csv_bytes')} bytes)")
    if archive.get("completeness") not in ("complete", "needs_review"):
        problems.append(f"completeness_status {archive.get('completeness')!r}")
    if not archive.get("action_count"):
        problems.append(f"action count {archive.get('action_count')!r}")
    sources = archive.get("sources") or {}
    if not sources:
        problems.append("no archive_source rows")
    for target, entry in sorted(sources.items()):
        if entry.get("collected") != "true":
            problems.append(f"source {target} collected={entry.get('collected')!r}")
        if not entry.get("generator_id"):
            problems.append(f"source {target} names no generator")
    expected = archive.get("expected_generators") or {}
    if not expected:
        problems.append("the run's slot has no generator pods to compare with")
    for name, target in sorted(expected.items()):
        entry = sources.get(target)
        if entry is None:
            problems.append(f"no archive source for slot generator {name} at {target}")
        elif entry.get("generator_id") != name:
            problems.append(f"source {target} names generator {entry.get('generator_id')!r}, want {name}")
    foreign = sorted(set(sources) - set(expected.values()))
    if foreign:
        problems.append(f"archive sources from generators outside the run's slot: {foreign}")
    streamed = archive.get("streamed_generators") or {}
    if streamed != expected:
        problems.append(f"generators that streamed {sorted(streamed)} differ from the slot's {sorted(expected)}")
    groups = archive.get("groups") or []
    covered = {g for e in sources.values() for g in e.get("groups") or []}
    if not groups:
        problems.append("the run record lists no groups")
    elif sorted(set(groups) - covered):
        problems.append(f"groups {sorted(set(groups) - covered)} have no archived source")
    return problems


def archive_metrics(archive: dict | None) -> dict:
    archive = archive or {}
    return {"archive_http": archive.get("http"), "archive_completeness": archive.get("completeness"),
            "archive_action_count": archive.get("action_count"), "archive_sources": len(archive.get("sources") or {}),
            "archive_generators": sorted({e.get("generator_id", "") for e in (archive.get("sources") or {}).values()}),
            "slot_generators": len(archive.get("expected_generators") or {})}


def judge_s07(samples: list[dict], facts: dict) -> list[dict]:
    """Section 12 row 7 on Kubernetes.

    facts: primary, standby (pod names before the scenario), initial_uids, saturate_id,
    waiting_id, waiting_started_at, waiting_start_http, slot0_generation, placement_threshold,
    new_standby_bound.
    """
    out = []
    w_start = facts["waiting_started_at"]
    before = [s for s in samples if s["t"] <= w_start and "scale" in s]
    pre = before[-1] if before else {}
    pre_slots = (pre.get("scale") or {}).get("desired_slots")
    slot1_before = (pre.get("leases") or {}).get(1, {}).get("live")
    load0 = next((i.get("load") for i in pre.get("instances", []) if i.get("slot") == 0), None)
    saturated = load0 is not None and load0 >= facts["placement_threshold"] * 1000
    out.append(check("K7.1", "Slot 0 saturated and slot 1 closed when the waiting run was started",
                     saturated and pre_slots == 1 and not slot1_before,
                     f"slot-0 load {load0} milli, desired_slots {pre_slots}, slot-1 lease live {slot1_before}",
                     slot0_load_milli=load0, desired_slots=pre_slots))
    # The waiting run must be seen PENDING while slot 1 is still closed (desired_slots 1, no
    # live slot-1 lease), and its start must have been accepted.
    waited = first(samples, lambda s: test_state(s, facts["waiting_id"]).get("status") == "PENDING"
                   and s["scale"]["desired_slots"] == 1 and not s["leases"].get(1, {}).get("live"), after=w_start - 1)
    scaled = first(samples, lambda s: s["scale"]["desired_slots"] >= 2, after=w_start - 30)
    scale_out_at = (scaled or {}).get("scale", {}).get("last_scale_out_at")
    start_http = facts.get("waiting_start_http")
    scale_out_after = round(scale_out_at - w_start, 2) if scale_out_at else None
    out.append(check("K7.2", "The waiting run was accepted and PENDING while slot 1 was closed; then the autoscaler "
                     "opened slot 1 (desired_slots 1 -> 2)",
                     bool(scaled is not None and scale_out_at is not None and waited is not None and waited["t"] <= scaled["t"]
                          and start_http in (200, 202) and scale_out_after is not None and scale_out_after >= -1.0),
                     f"start HTTP {start_http}, pending-with-slot-1-closed seen {waited is not None}, desired_slots 2 seen "
                     f"{scaled is not None}, scale-out {scale_out_after} s after the waiting start",
                     scale_out_at=scale_out_at, scale_out_after_waiting_start_s=scale_out_after,
                     waiting_pending_before_scale_out=waited is not None and scaled is not None and waited["t"] <= scaled["t"],
                     waiting_start_http=start_http))
    held1 = first(samples, lambda s: s["leases"][1]["live"], after=w_start - 30)
    lease1 = (held1 or {}).get("leases", {}).get(1, {})
    holder = pod_of(lease1.get("holder", ""))
    take = round(lease1["acquired"] - scale_out_at, 2) if lease1.get("acquired") and scale_out_at else None
    out.append(check("K7.3", "A standby took slot 1 within one lease renewal interval",
                     take is not None and 0 <= take <= RENEW_INTERVAL and holder == facts["standby"],
                     f"slot 1 taken {take} s after the scale-out by {holder!r} (standby was {facts['standby']!r})",
                     slot1_taken_after_scale_out_s=take, slot1_holder=holder, renew_interval_s=RENEW_INTERVAL))
    running = first(samples, lambda s: test_state(s, facts["waiting_id"]).get("status") == "RUNNING", after=w_start - 1)
    w_slot = test_state(running or {}, facts["waiting_id"]).get("slot")
    end = samples[-1] if samples else {}
    w_final = test_state(end, facts["waiting_id"]).get("status")
    started_after_take = round(running["t"] - held1["t"], 1) if running and held1 else None
    out.append(check("K7.4", "The waiting run started on slot 1 and completed",
                     w_slot == 1 and w_final in COMPLETE,
                     f"waiting run slot {w_slot}, final {w_final}", slot=w_slot, final=w_final,
                     running_after_slot1_sample_s=started_after_take))
    initial = set(facts["initial_uids"])
    new_pods = {}
    for s in samples:
        for p in s.get("pods") or []:
            if p["uid"] not in initial and p["uid"] not in new_pods:
                new_pods[p["uid"]] = p
    new_ready = None
    new_pod = None
    for uid, pod in new_pods.items():
        ready = first(samples, lambda s, u=uid: any(p["uid"] == u and p["ready"] for p in s.get("pods") or []))
        if ready:
            new_pod, new_ready = pod, ready
            break
    standby_row = None
    if new_pod:
        standby_row = first(samples, lambda s: any(pod_of(i["id"]) == new_pod["name"] and i.get("slot") is None
                                                   for i in s.get("instances", [])))
    created_after = round(new_pod["created"] - scale_out_at, 1) if new_pod and scale_out_at else None
    ready_after = round(new_ready["t"] - new_pod["created"], 1) if new_ready else None
    max_replicas = max((s.get("replicas") or 0) for s in samples) if samples else 0
    out.append(check("K7.5", "KEDA scaled the controller Deployment to 3 and a new standby arrived",
                     bool(new_pod and new_ready and standby_row and max_replicas == 3
                          and created_after is not None and 0 <= created_after <= facts["new_standby_bound"]),
                     f"new pod {new_pod and new_pod['name']}, created {created_after} s after scale-out, ready "
                     f"{ready_after} s after creation, registered standby {standby_row is not None}, max replicas {max_replicas}",
                     new_pod=new_pod and new_pod["name"], pod_created_after_scale_out_s=created_after,
                     pod_ready_after_created_s=ready_after, max_replicas=max_replicas,
                     standby_registered_after_created_s=round(standby_row["t"] - new_pod["created"], 1) if standby_row else None))
    gone = [g for g in removed_pods(samples) if g["uid"] in initial]
    gen0 = {s["leases"][0]["generation"] for s in samples if 0 in s.get("leases", {})}
    out.append(check("K7.6", "No controller pod was removed and slot 0 kept its term",
                     not gone and gen0 == {facts["slot0_generation"]},
                     f"removed {gone}, slot-0 generations {sorted(gen0)}", removed=len(gone), slot0_generations=sorted(gen0)))
    problems = archive_problems(facts.get("waiting_archive"))
    out.append(check("K7.7", "The waiting run's archive is complete: CSV, combined sources from every dispatched "
                     "generator, every group covered", not problems, "; ".join(problems[:6]),
                     **archive_metrics(facts.get("waiting_archive"))))
    a_final = test_state(end, facts["saturate_id"])
    out.append(check("OUT", "Run outcome", a_final.get("status") in COMPLETE and a_final.get("slot") == 0 and w_final in COMPLETE,
                     f"saturating run {a_final}, waiting run {w_final}", saturating=a_final.get("status"), waiting=w_final))
    return out


def judge_s08(samples: list[dict], facts: dict) -> list[dict]:
    """Section 12 row 8 on Kubernetes (pod removal half included).

    facts: primary (pod), busy_id (slot-0 run), drained_id (slot-1 run), slot1_owner,
    slot1_generation, slot0_generation, drain_http, drain_manual, drain_at,
    not_ready_from, not_ready_until, retiring_readiness (list of (t, http, body)),
    hold_min_s, removal_bound_s, retake_watch_s.
    """
    out = []
    out.append(check("K8.1", "Drain of slot 1 accepted", facts["drain_http"] == 200 and 1 in (facts.get("drain_manual") or []),
                     f"HTTP {facts['drain_http']} manual={facts.get('drain_manual')}", http=facts["drain_http"]))
    after = [s for s in samples if s["t"] >= facts["drain_at"] and "leases" in s]
    problems = []
    terminal_at = released_at = None
    for s in after:
        status = test_state(s, facts["drained_id"]).get("status", "")
        lease = s["leases"].get(1, {})
        live = bool(lease.get("live"))
        if status in TERMINAL and terminal_at is None:
            terminal_at = s["t"]
        if released_at is None:
            if live and (lease.get("owner") != facts["slot1_owner"] or lease.get("generation") != facts["slot1_generation"]):
                problems.append(f"slot 1 changed term while drained at {s['t']}")
            if not live:
                if terminal_at is None:
                    problems.append(f"slot 1 released while its run was {status or 'unknown'} at {s['t']}")
                released_at = s["t"]
        elif live:
            problems.append(f"slot 1 taken again at {s['t']} by {lease.get('holder')}")
        if 1 in s["scale"]["retired"] and terminal_at is None:
            problems.append(f"slot 1 retired while its run was {status} at {s['t']}")
    watched = round(after[-1]["t"] - released_at, 1) if released_at and after else 0.0
    out.append(check("K8.2", "Slot 1 kept its term until its run ended, was released only then and never re-taken",
                     not problems and terminal_at is not None and released_at is not None and watched >= facts["retake_watch_s"],
                     "; ".join(problems[:4]) or f"terminal_at={terminal_at} released_at={released_at} watched={watched}",
                     released_after_end_s=round(released_at - terminal_at, 1) if released_at and terminal_at else None,
                     watched_after_release_s=watched))
    retiring_sample = first(after, lambda s: bool(s["scale"].get("retiring")))
    retiring_id = (retiring_sample or {}).get("scale", {}).get("retiring") or ""
    retiring_pod = pod_of(retiring_id)
    holders = {pod_of(l.get("holder", "")) for s in after for l in s["leases"].values() if l.get("live")}
    cost = first(after, lambda s: live_pods(s)[retiring_pod]["deletion_cost"] == RETIRING_COST) if retiring_pod else None
    not_ready = first(after, lambda s: not live_pods(s)[retiring_pod]["ready"]) if retiring_pod else None
    retiring_uids = {p["uid"] for s in after for n, p in live_pods(s).items() if n == retiring_pod} if retiring_pod else set()
    # Only answers from the retiring pod itself (name and UID) count.
    probes = [p for p in facts.get("retiring_readiness") or []
              if p.get("http") == 503 and "retiring" in str(p.get("reason", "")).lower()
              and p.get("pod") == retiring_pod and p.get("uid") in retiring_uids]
    foreign = [p for p in facts.get("retiring_readiness") or [] if p.get("pod") != retiring_pod or p.get("uid") not in retiring_uids]
    out.append(check("K8.3", "A surplus standby became retiring: deletion cost set, readiness 503 (retiring) from that pod, not ready",
                     bool(retiring_pod and retiring_pod != facts["primary"] and retiring_pod not in holders and cost and not_ready
                          and probes and len(retiring_uids) == 1),
                     f"retiring={retiring_id!r} cost_seen={cost is not None} not_ready_seen={not_ready is not None} "
                     f"503_probes_from_retiring_pod={len(probes)} other_probes={len(foreign)} uids={len(retiring_uids)} "
                     f"holders={sorted(holders)}",
                     retiring_pod=retiring_pod, retiring_pod_uid=next(iter(retiring_uids), None) if len(retiring_uids) == 1 else None,
                     retiring_after_release_s=round(retiring_sample["t"] - released_at, 1)
                     if retiring_sample and released_at else None, readiness_503_probes=len(probes),
                     readiness_probes_from_other_pods=len(foreign)))
    # Q2: while the busy primary was held not ready, nothing may be removed and the replica count may not drop.
    # The product's own decision is held_desired_replicas: it must stay >= 3 in every hold sample
    # and drop below 3 only after the primary is ready again. Deployment replicas lag behind it
    # (Prometheus scrape, KEDA poll, HPA stabilization), so they are a secondary check only.
    until = facts["not_ready_until"]
    hold_from = max(facts["not_ready_from"], not_ready["t"]) if not_ready else None
    # Strict: a sample stamped at `until` was taken after the release (both are rounded to ms).
    hold = [s for s in samples if hold_from and hold_from <= s["t"] < until and "pods" in s and "scale" in s]
    not_held = [(s["t"], s["scale"].get("held")) for s in hold if (s["scale"].get("held") or 0) < 3]
    dropped = first(samples, lambda s: (s["scale"].get("held") or 0) < 3, after=hold_from) if hold_from else None
    drop_after = round(dropped["t"] - until, 1) if dropped else None
    # The drop must be seen with the primary Ready, not merely after the harness released its gate:
    # the kubelet marks the pod Ready a moment later, and a drop in that gap is still a drop while
    # the primary was not ready. `dropped` is the first sample below 3, so this covers every one.
    drop_primary_ready = bool(dropped and live_pods(dropped).get(facts["primary"], {}).get("ready"))
    # The first sample at or after `until` is the first one taken after the release; anything the
    # product did in the last interval before the release shows there first, so it must still show
    # the hold (held >= 3, 3 replicas, the retiring pod present and not deleting).
    post = first(samples, lambda s: "scale" in s and "pods" in s, after=until)
    post_pod = live_pods(post).get(retiring_pod, {}) if post and retiring_pod else {}
    post_ok = bool(post and (post["scale"].get("held") or 0) >= 3 and (post.get("replicas") or 0) >= 3
                   and post_pod and not post_pod.get("deleting"))
    # Replicas and removals are judged over the whole not-ready window, from not_ready_from.
    q2 = [s for s in samples if facts["not_ready_from"] <= s["t"] < until and "pods" in s]
    lowered = [s["t"] for s in q2 if (s.get("replicas") or 0) < 3]
    removed_in_hold = [g for g in removed_pods(samples) if facts["not_ready_from"] <= g["seen_at"] < until]
    primary_not_ready = [s for s in hold if not live_pods(s).get(facts["primary"], {}).get("ready", True)]
    held_s = round(hold[-1]["t"] - hold[0]["t"], 1) if hold else 0.0
    out.append(check("K8.4", "Q2: with the busy primary not ready, the autoscaler held 3 replicas (held_desired_replicas), "
                     "dropped the hold only after the primary was ready, and nothing was removed",
                     bool(hold) and not not_held and dropped is not None and drop_after is not None and drop_after > 0
                     and drop_primary_ready
                     and post_ok and not lowered and not removed_in_hold and held_s >= facts["hold_min_s"]
                     and len(primary_not_ready) == len(hold),
                     f"hold {held_s} s, held<3 in hold at {not_held[:2]}, hold dropped {drop_after} s after the gate release "
                     f"with the primary ready={drop_primary_ready}, "
                     f"first post-release sample held={(post or {}).get('scale', {}).get('held')} "
                     f"replicas={(post or {}).get('replicas')} retiring pod present={bool(post_pod)}, "
                     f"replicas lowered at {lowered[:2]}, removed {removed_in_hold}, primary not ready in "
                     f"{len(primary_not_ready)}/{len(hold)} samples", hold_s=held_s, samples_in_hold=len(hold),
                     min_held_in_hold=min(((s["scale"].get("held") or 0) for s in hold), default=None),
                     held_dropped_after_primary_ready_s=drop_after,
                     first_post_release_after_s=round(post["t"] - until, 3) if post else None,
                     first_post_release_held=(post or {}).get("scale", {}).get("held"),
                     first_post_release_replicas=(post or {}).get("replicas"),
                     first_post_release_retiring_present=bool(post_pod) and not post_pod.get("deleting"),
                     min_replicas_in_hold=min(((s.get("replicas") or 0) for s in hold), default=None)))
    removed = [g for g in removed_pods(samples) if g["seen_at"] >= facts["drain_at"]]
    removal = removed[0] if len(removed) == 1 else None
    lowered_after = first(samples, lambda s: (s.get("replicas") or 9) <= 2, after=facts["not_ready_until"])
    # deletionTimestamp is the request time plus the grace period; the first sample that
    # shows the pod deleting (or gone) dates the removal request.
    removal_s = round(removal["seen_at"] - facts["not_ready_until"], 1) if removal else None
    out.append(check("K8.5", "Scale-in removed exactly the retiring pod after the primary was ready again",
                     bool(removal and removal["name"] == retiring_pod and lowered_after and removal_s is not None
                          and 0 < removal_s <= facts["removal_bound_s"]),
                     f"removed {[g['name'] for g in removed]}, retiring {retiring_pod!r}, removal {removal_s} s after ready",
                     removed=[g["name"] for g in removed], removal_after_primary_ready_s=removal_s,
                     replicas_lowered_after_primary_ready_s=round(lowered_after["t"] - facts["not_ready_until"], 1) if lowered_after else None))
    # Invariant 7: the removed pod hosted no slot and no work; the primary and its run were untouched.
    removed_holder = [s["t"] for s in samples if removal and any(pod_of(l.get("holder", "")) == removal["name"] and l.get("live")
                                                                 for l in (s.get("leases") or {}).values())
                      and s["t"] >= (released_at or 0) + 15]
    gen0 = {s["leases"][0]["generation"] for s in samples if 0 in s.get("leases", {})}
    primary_uids = {live_pods(s)[facts["primary"]]["uid"] for s in samples if facts["primary"] in live_pods(s)}
    end = samples[-1] if samples else {}
    busy = test_state(end, facts["busy_id"])
    out.append(check("K8.6", "Invariant 7: the removed pod held no slot or run; slot 0 and its run were undisturbed",
                     not removed_holder and gen0 == {facts["slot0_generation"]} and len(primary_uids) == 1
                     and busy.get("slot") == 0,
                     f"removed pod held a slot at {removed_holder[:2]}, slot-0 generations {sorted(gen0)}, primary uids "
                     f"{len(primary_uids)}, busy run slot {busy.get('slot')}", slot0_generations=sorted(gen0)))
    problems = archive_problems(facts.get("drained_archive"))
    # Each sample is one PostgreSQL statement, so the slot-1 lease and slot 1's pending archive
    # work are read at the same instant. The release snapshot (first sample with the lease no
    # longer live) and every later one must show no pending work: a released slot never
    # coexists with archive work. (Release sets expires_at = updated_at, so the exact release
    # instant is not recorded; samples are 1.5 s apart, 0.25 s around the drained run's end.)
    pending = [(s["t"], s.get("slot1_pending_archives")) for s in after]
    # Every sample since the drain, including ones whose database read failed: an unread sample
    # could hide the true release snapshot or the pending work just before it.
    unread = [s["t"] for s in samples if s["t"] >= facts["drain_at"]
              and ("db_error" in s or "leases" not in s or s.get("slot1_pending_archives") is None)]
    at_release = next((n for t, n in pending if released_at is not None and t == released_at), None)
    last_busy = max((t for t, n in pending if n and (released_at is None or t < released_at)), default=None)
    previous = max((t for t, _ in pending if released_at is not None and t < released_at), default=None)
    if released_at is None:
        problems.append("slot 1 was never released")
    elif at_release != 0:
        problems.append(f"slot 1's pending archive work in the release snapshot: {at_release}")
    elif last_busy is not None and last_busy == previous:
        problems.append(f"slot 1 still had archive work in the sample just before the release snapshot "
                        f"({round(released_at - last_busy, 1)} s earlier): indistinguishable from release while pending")
    near = [t for t in unread if released_at is not None and abs(t - released_at) <= 5.0]
    if near:
        problems.append(f"database unreadable within 5 s of the release at {near[:2]}")
    late = [(t, n) for t, n in pending if released_at is not None and t > released_at and n]
    if late:
        problems.append(f"slot 1 had archive work after its release: {late[:2]}")
    if unread:
        problems.append(f"slot 1's pending archive work unreadable in {len(unread)} samples since the drain")
    out.append(check("K8.7", "The drained run's archive is complete (CSV, combined sources from every slot-1 generator) "
                     "and slot 1 held no archive work at or after its release", not problems, "; ".join(problems[:6]),
                     max_slot1_pending_archives=max((n or 0 for _, n in pending), default=None),
                     slot1_pending_archives_at_release=at_release, unread_samples_since_drain=len(unread),
                     last_pending_archive_before_release_s=round(released_at - last_busy, 1)
                     if last_busy is not None and released_at is not None else None,
                     **archive_metrics(facts.get("drained_archive"))))
    drained = test_state(end, facts["drained_id"]).get("status")
    out.append(check("OUT", "Run outcome", drained in COMPLETE and busy.get("status") in COMPLETE,
                     f"drained run {drained}, busy run {busy.get('status')}", drained=drained, busy=busy.get("status")))
    return out


# --- evidence ------------------------------------------------------------------------------

def find_secrets(text: str, values: list[str]) -> list[str]:
    """Names (indexes) of private values present in text, plus generic credential shapes."""
    hits = [f"private value #{i}" for i, v in enumerate(values) if v and len(v) >= 12 and v in text]
    for label, pattern in (("pem", r"-----BEGIN [A-Z ]*(PRIVATE KEY|CERTIFICATE)-----"),
                           ("bearer", r"(?i)bearer\s+[A-Za-z0-9._-]{16,}"),
                           ("aws-key", r"AKIA[0-9A-Z]{16}")):
        if re.search(pattern, text):
            hits.append(label)
    return hits


def write_evidence(directory: Path, meta: dict, verdicts: dict, private_values: list[str]) -> None:
    texts = {name: json.dumps(value, indent=1, sort_keys=True, default=str) + "\n"
             for name, value in (("meta.json", meta), ("verdicts.json", verdicts))}
    for name, text in texts.items():
        hits = find_secrets(text, private_values)
        if hits:
            raise LabError(f"refusing to write {name}: it contains {hits}")
    directory.mkdir(parents=True, exist_ok=False)
    for name, text in texts.items():
        (directory / name).write_text(text, encoding="utf-8")


def utc_iso(t: float) -> str:
    return datetime.fromtimestamp(t, timezone.utc).isoformat(timespec="milliseconds")


def _int_keys_shallow(leases: dict) -> dict:
    """Undo JSON's string keys on a lease map keyed by slot number (ASCII digits only)."""
    return {(int(k) if isinstance(k, str) and re.fullmatch(r"-?[0-9]+", k) else k): v for k, v in leases.items()}


def load_raw(path) -> dict:
    """Load a saved judge input (scenario, rep, facts, samples) so it judges exactly as in the run.

    Only the samples' lease maps are keyed by slot number; nothing else is converted."""
    raw = json.loads(Path(path).read_text())
    for sample in raw.get("samples") or []:
        if isinstance(sample.get("leases"), dict):
            sample["leases"] = _int_keys_shallow(sample["leases"])
    raw.setdefault("facts", {})
    raw.setdefault("samples", [])
    return raw


def judge_raw(raw: dict) -> list[dict]:
    judge = {"S07": judge_s07, "S08": judge_s08}.get(raw.get("scenario"))
    if judge is None:
        raise ValueError(f"unknown scenario {raw.get('scenario')!r}")
    return judge(raw["samples"], raw["facts"])


def result_of(invariants: list[dict]) -> str:
    """PASS only when there is at least one invariant and none failed or was left unjudged."""
    if not invariants:
        return "FAIL"
    return "PASS" if all(i["status"] == "PASS" for i in invariants) else "FAIL"
