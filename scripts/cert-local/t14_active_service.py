#!/usr/bin/env python3
"""T14 - Active Service follows the lease (local certification matrix, workstream 3, kind E4).

An in-cluster client (an observer-labelled pod running the controller image's Node.js) calls a
leader-only route five times a second through the apexload-controller-active Service. The
leader pod is killed (forced, grace 0); after recovery the new leader is stopped gracefully.
The active EndpointSlice and the lease row are sampled once a second. Pass when:
  - the EndpointSlice never names a controller that does not hold the lease (empty is allowed);
  - the new leader publishes itself only after its listener is bound (no connection-refused
    answers from an address the slice already published for the new generation);
  - the client-visible error window is recorded for the crash and for the graceful stop.

  CERT_KIND_CONFIG=/private/config.json t14_active_service.py [--reps 3] [--first-rep 1] [--no-reset]
"""
from __future__ import annotations

import argparse
import json
import subprocess
import sys
import threading
import time

import certlab
import kindlab
from kindlab import LabError

# Answered 200 only by the admitted execution leader (503 on followers).
ROUTE = "/api/v1/system/execution-readiness"
CLIENT = "apexload-fault-observer-t14"

CLIENT_JS = r"""
const url = 'http://apexload-controller-active:8080' + process.env.ROUTE;
const headers = {'X-Auth-Request-User': process.env.SUBJECT, 'X-APEXLoad-Proxy-Secret': process.env.PROXY_SECRET};
async function once() {
  const t = Date.now(); let status = 0, err = '';
  try {
    const ctl = new AbortController(); const timer = setTimeout(() => ctl.abort(), 2000);
    const res = await fetch(url, {headers, signal: ctl.signal}); clearTimeout(timer);
    status = res.status; await res.arrayBuffer();
  } catch (e) { err = (e.cause && e.cause.code) || e.name || 'error'; }
  console.log(JSON.stringify({t: t / 1000, ms: Date.now() - t, status, err}));
}
setInterval(once, 200);
"""


def client_manifest(kind: kindlab.Kind, image: str, node: str) -> dict:
    return {
        "apiVersion": "v1", "kind": "Pod",
        "metadata": {"name": CLIENT, "namespace": kindlab.NAMESPACE,
                     "labels": {"app.kubernetes.io/name": "apexload-fault-observer",
                                "apexload.io/fault-run": kind.run_id}},
        "spec": {
            "nodeSelector": {"kubernetes.io/hostname": node},
            "automountServiceAccountToken": False, "restartPolicy": "Never",
            "securityContext": {"runAsNonRoot": True, "runAsUser": 65532, "runAsGroup": 65532,
                                "seccompProfile": {"type": "RuntimeDefault"}},
            "containers": [{
                "name": "client", "image": image, "imagePullPolicy": "IfNotPresent",
                "command": ["node", "-e", CLIENT_JS],
                "env": [{"name": "ROUTE", "value": ROUTE}, {"name": "SUBJECT", "value": "fault-" + kind.run_id},
                        {"name": "PROXY_SECRET", "valueFrom": {"secretKeyRef": {
                            "name": "apexload-data-platform", "key": "APEXLOAD_FAULT_PROXY_SECRET"}}}],
                "resources": {"requests": {"cpu": "50m", "memory": "64Mi"}, "limits": {"cpu": "500m", "memory": "192Mi"}},
                "securityContext": {"allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True,
                                    "capabilities": {"drop": ["ALL"]}}}]}}


class SliceSampler(threading.Thread):
    def __init__(self, kind: kindlab.Kind) -> None:
        super().__init__(daemon=True)
        self.kind = kind
        self.samples: list[dict] = []
        # Addresses seen for each controller pod, kept after the pod object is gone: a
        # force-deleted leader still holds its lease (and the slice) until it expires.
        self.ip_pod: dict[str, str] = {}
        self._stop = threading.Event()

    def run(self) -> None:
        while not self._stop.is_set():
            t = time.time()
            try:
                for p in self.kind.pods("apexload-controller"):
                    if p.get("status", {}).get("podIP"):
                        self.ip_pod[p["status"]["podIP"]] = p["metadata"]["name"]
                first = self.kind.endpoint_slice()
                lease = self.kind.lease()
                second = self.kind.endpoint_slice()
                ip_pod = self.ip_pod
                self.samples.append({"t": round(t, 2), "slice": first, "slice_again": second, "lease": lease,
                                     "published_pods": [ip_pod.get(a) for a in first.get("addresses") or []]})
            except Exception as err:
                self.samples.append({"t": round(t, 2), "error": str(err)[:120]})
            self._stop.wait(max(0.0, 1.0 - (time.time() - t)))

    def stop(self) -> list[dict]:
        self._stop.set()
        self.join(timeout=20)
        return self.samples


def stale_samples(samples: list[dict]) -> list[dict]:
    """Samples where the slice (unchanged across both reads) names a pod that does not own the lease."""
    stale = []
    for row in samples:
        if "error" in row or not row.get("lease"):
            continue
        a, b = row["slice"], row["slice_again"]
        if not a.get("addresses") or a.get("addresses") != b.get("addresses") or a.get("generation") != b.get("generation"):
            continue
        owner_pod = row["lease"]["owner"].split("/", 1)[0]
        if row["published_pods"] != [owner_pod] or str(row["lease"]["generation"]) != str(a.get("generation")):
            stale.append({"t": row["t"], "published": row["published_pods"], "slice_generation": a.get("generation"),
                          "lease_owner": owner_pod, "lease_generation": row["lease"]["generation"]})
    return stale


def error_window(lines: list[dict], since: float, until: float) -> dict:
    window = [l for l in lines if since <= l["t"] <= until]
    bad = [l for l in window if l["status"] != 200]
    if not bad:
        return {"requests": len(window), "errors": 0, "window_s": 0.0}
    return {"requests": len(window), "errors": len(bad), "first_error_s": round(bad[0]["t"] - since, 2),
            "window_s": round(bad[-1]["t"] - bad[0]["t"] + 0.2, 2),
            "kinds": sorted({(l["status"], l["err"]) for l in bad}, key=str)[:6]}


def wait_new_leader(kind: kindlab.Kind, old_uid: str, timeout: float = 180) -> dict:
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            leader = kind.leader()
            if leader["uid"] != old_uid:
                return leader
        except Exception:
            pass
        time.sleep(1)
    raise LabError("no new leader published")


def crash_controller(kind: kindlab.Kind, pod_name: str) -> None:
    """SIGKILL the controller process inside its node: a real crash. (A forced pod delete is not
    one: the kubelet still sends SIGTERM, so the controller often hands over gracefully.)"""
    pod = kind.get("pod", pod_name)
    node = pod["spec"]["nodeName"]
    container_id = pod["status"]["containerStatuses"][0]["containerID"].split("://", 1)[1]
    kind.node_container(node)  # ownership check: an owned kind worker
    pid = subprocess.run(["docker", "exec", node, "crictl", "inspect", "-o", "go-template", "--template",
                          "{{.info.pid}}", container_id], capture_output=True, text=True, timeout=30, check=True).stdout.strip()
    if not pid.isdigit():
        raise LabError(f"no PID for controller container {container_id[:12]}")
    subprocess.run(["docker", "exec", node, "kill", "-KILL", pid], check=True, capture_output=True, timeout=30)


def wait_new_term(kind: kindlab.Kind, old_generation: int, timeout: float = 180) -> dict:
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            leader = kind.leader()
            if leader.get("generation") and leader["generation"] > old_generation:
                return leader
        except Exception:
            pass
        time.sleep(1)
    raise LabError("no new lease term published")


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("T14", "kind-e4-sigkill", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"t14-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    sampler = None
    try:
        leader = kind.leader()
        follower = next(p["metadata"]["name"] for p in kind.pods("apexload-controller")
                        if p["metadata"]["uid"] != leader["uid"])
        rep.meta.update({"namespace_uid": kind.namespace_uid(), "cluster": kind.cluster, "images": config["images"],
                         "leader": leader, "route": ROUTE})
        probe.start()
        status_leader, _ = kind.api_on(leader["pod"], "GET", ROUTE.removeprefix("/api/v1/"))
        status_follower, _ = kind.api_on(follower, "GET", ROUTE.removeprefix("/api/v1/"))
        rep.verdict("route_is_leader_only", status_leader == 200 and status_follower == 503,
                    f"{ROUTE}: leader HTTP {status_leader}, follower HTTP {status_follower}")

        client_node = next(n for n in (kind.cluster + "-worker", kind.cluster + "-worker2") if n != leader["node"])
        kind.kubectl("delete", "pod", CLIENT, "--ignore-not-found", "--wait=true")
        kind.kubectl("apply", "-f", "-", input_text=json.dumps(client_manifest(kind, config["images"]["controller"], client_node)))
        kind.kubectl("wait", "--for=condition=Ready", f"pod/{CLIENT}", "--timeout=120s", timeout=150)
        sampler = SliceSampler(kind)
        sampler.start()
        time.sleep(20)

        crash_at = time.time()
        crash_controller(kind, leader["pod"])
        second = wait_new_term(kind, leader["generation"] or 0)
        time.sleep(60)
        graceful_at = time.time()
        kind.kubectl("delete", "pod", second["pod"], "--wait=false")
        third = wait_new_term(kind, second["generation"] or 0)
        time.sleep(60)
        end_at = time.time()
        samples = sampler.stop()
        logs = kind.kubectl("logs", CLIENT, timeout=60).stdout.splitlines()
        lines = [json.loads(l) for l in logs if l.startswith("{")]
        rep.save_raw("slice_samples.json", samples)
        rep.save_raw("client_log.json", lines)
        rep.meta.update({"second_leader": second, "third_leader": third})

        stale = stale_samples(samples)
        empty = sum(1 for s in samples if "slice" in s and not s["slice"].get("addresses"))
        rep.verdict("slice_never_stale", not stale and len(samples) > 60,
                    f"{len(samples)} slice samples; {empty} empty; stale owner samples: {stale[:3] or 'none'}")

        def refused_after_publish(since: float, until: float, uid_pod: str, generation) -> list[dict]:
            # The new term's publication: this pod AND the new generation. (A crashed leader that
            # restarts in place and re-acquires stays in the slice under its old generation first.)
            published_at = next((s["t"] for s in samples if since <= s["t"] <= until
                                 and s.get("published_pods") == [uid_pod]
                                 and str(s["slice"].get("generation")) == str(generation)), None)
            if published_at is None:
                return [{"error": "new leader never published"}]
            return [l for l in lines if published_at + 1.0 <= l["t"] <= until and l["err"] in ("ECONNREFUSED",)]

        refused = refused_after_publish(crash_at, graceful_at, second["pod"], second.get("generation")) + \
            refused_after_publish(graceful_at, end_at, third["pod"], third.get("generation"))
        rep.verdict("publishes_after_listener_bound", not refused,
                    f"connection-refused answers after the new leader was published: {len(refused)} {refused[:2]}")
        crash = error_window(lines, crash_at, graceful_at)
        graceful = error_window(lines, graceful_at, end_at)
        rep.meta["error_windows"] = {"crash": crash, "graceful": graceful}
        steady = error_window(lines, crash_at - 20, crash_at)
        rep.verdict("error_windows_recorded", steady["errors"] == 0 and crash["requests"] > 0 and graceful["requests"] > 0,
                    f"client errors before the fault: {steady['errors']}; crash: {crash}; graceful stop: {graceful}")
    finally:
        if sampler and sampler.is_alive():
            sampler.stop()
        try:
            kind.kubectl("delete", "pod", CLIENT, "--ignore-not-found", "--wait=false")
        except Exception:
            pass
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
    print("T14 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
