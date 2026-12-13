#!/usr/bin/env python3
"""T02 - Readiness and backend reporting (local certification matrix, workstream 3, kind E4).

Pass when:
  - healthy: both controllers ready; the report names a PostgreSQL store, a Redis cache,
    the object archive backend and a secured gRPC transport;
  - each outage (PostgreSQL, Redis, object store, all generators; one at a time) is
    reported against the right check, and readiness returns to ready afterwards without
    a restart;
  - liveness stays healthy throughout: no controller restarts.

  CERT_KIND_CONFIG=/private/config.json t02_readiness.py [--reps 3] [--first-rep 1] [--no-reset]
"""
from __future__ import annotations

import argparse
import sys
import threading
import time

import certlab
import kindlab
from kindlab import LabError

OUTAGES = [
    # (name, kind/resource, check expected to report it)
    ("postgres", "statefulset/apexload-postgres", "metadata_store"),
    ("redis", "statefulset/apexload-redis", "cache_backend"),
    ("object_store", "deployment/apexload-s3", "archive_writer"),
    ("generators", "networkpolicy/apexload-generator-ingress", "generator_rpc"),
]


def readiness(kind: kindlab.Kind) -> dict:
    out = {}
    for pod in kind.pods("apexload-controller"):
        name = pod["metadata"]["name"]
        status, body = kind.api_on(name, "GET", "system/readiness", timeout=10)
        checks = {c.get("name"): {"status": c.get("status"), "message": str(c.get("message"))[:160],
                                  "details": c.get("details")}
                  for c in (body.get("checks") or [])} if isinstance(body, dict) else {}
        out[name] = {"http": status, "status": body.get("status") if isinstance(body, dict) else None,
                     "checks": checks}
    return out


def restarts(kind: kindlab.Kind) -> dict:
    return {p["metadata"]["name"]: sum(c.get("restartCount", 0) for c in p.get("status", {}).get("containerStatuses", []))
            for p in kind.pods("apexload-controller")}


class LivenessWatch(threading.Thread):
    """Samples /system/health on every controller every 2 s (liveness, not readiness)."""

    def __init__(self, kind: kindlab.Kind) -> None:
        super().__init__(daemon=True)
        self.kind = kind
        self.failures: list[dict] = []
        self.samples = 0
        self._stop = threading.Event()

    def run(self) -> None:
        while not self._stop.is_set():
            try:
                for pod in self.kind.pods("apexload-controller"):
                    name = pod["metadata"]["name"]
                    status, _ = self.kind.api_on(name, "GET", "system/health", timeout=5)
                    self.samples += 1
                    if status != 200:
                        self.failures.append({"t": round(time.time(), 1), "pod": name, "http": status})
            except Exception as err:
                self.failures.append({"t": round(time.time(), 1), "error": str(err)[:120]})
            self._stop.wait(2)

    def stop(self) -> None:
        self._stop.set()
        self.join(timeout=15)


SAVED_POLICIES: dict[str, dict] = {}


def take_down(kind: kindlab.Kind, resource: str) -> None:
    if resource.startswith("networkpolicy/"):
        # All generators unreachable without pod churn: removing the policy that admits the
        # controllers leaves the namespace's default-deny ingress in force. (Scaling the
        # StatefulSet to zero strands KEDA at zero and re-pins local-path volumes.)
        policy = kind.get(resource)
        for key in ("resourceVersion", "uid", "creationTimestamp", "generation", "managedFields"):
            policy["metadata"].pop(key, None)
        SAVED_POLICIES[resource] = policy
        kind.kubectl("delete", resource)
        return
    kind.kubectl("scale", resource, "--replicas=0")
    wait_replicas(kind, resource, 0, 180)


def bring_back(kind: kindlab.Kind, resource: str) -> None:
    if resource.startswith("networkpolicy/"):
        import json as _json
        kind.kubectl("apply", "-f", "-", input_text=_json.dumps(SAVED_POLICIES.pop(resource)))
    else:
        kind.kubectl("scale", resource, "--replicas=1")
        kind.kubectl("rollout", "status", resource, "--timeout=300s", timeout=330)


def wait_replicas(kind: kindlab.Kind, workload: str, wanted: int, timeout: float) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        item = kind.get(workload)
        if item.get("status", {}).get("replicas", 0) == wanted and (wanted or not item["status"].get("readyReplicas")):
            app = item["spec"]["selector"]["matchLabels"].get("app.kubernetes.io/name")
            if wanted or not [p for p in kind.pods(app) if not p["metadata"].get("deletionTimestamp")]:
                return
        time.sleep(2)
    raise LabError(f"{workload} did not reach {wanted} replicas")


def wait_ready_pods(kind: kindlab.Kind, app: str, wanted: int, timeout: float) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        ready = [p for p in kind.pods(app) if any(c.get("type") == "Ready" and c.get("status") == "True"
                                                    for c in p.get("status", {}).get("conditions", []))]
        if len(ready) >= wanted:
            return
        time.sleep(3)
    raise LabError(f"{app}: fewer than {wanted} ready pods")


def wait_ready(kind: kindlab.Kind, timeout: float) -> tuple[float | None, dict]:
    started = time.time()
    last = {}
    while time.time() - started < timeout:
        last = readiness(kind)
        if last and all(v["http"] == 200 and v["status"] == "ready" for v in last.values()):
            return round(time.time() - started, 1), last
        time.sleep(3)
    return None, last


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("T02", "kind-e4", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"t02-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    watch = LivenessWatch(kind)
    try:
        rep.meta.update({"namespace_uid": kind.namespace_uid(), "cluster": kind.cluster,
                         "images": config["images"], "leader": kind.leader()})
        probe.start()
        restarts_before = restarts(kind)
        rep.meta["controller_restarts_before"] = restarts_before

        # Healthy report.
        took, healthy = wait_ready(kind, 120)
        rep.save_raw("healthy_readiness.json", healthy)
        lead = healthy.get(kind.leader()["pod"], {}).get("checks", {})
        named = {
            "postgres_store": (lead.get("metadata_store", {}).get("details") or {}).get("store_type") == "postgres",
            "redis_cache": (lead.get("cache_backend", {}).get("details") or {}).get("cache_backend") == "redis",
            "object_archive": (lead.get("archive_writer", {}).get("details") or {}).get("archive_backend") == "s3",
            "secured_grpc": (lead.get("generator_rpc", {}).get("details") or {}).get("grpc_transport") == "mtls+token-auth",
        }
        rep.verdict("healthy_ready_and_named", took is not None and all(named.values()),
                    f"both controllers ready: {took is not None}; backends named: {named}")
        watch.start()

        for name, resource, check in OUTAGES:
            take_down(kind, resource)
            down_at = time.time()
            time.sleep(25)  # let probes and caches notice
            during = readiness(kind)
            rep.save_raw(f"{name}_down_readiness.json", during)
            reported = {pod: (v["checks"].get(check, {}).get("status"), v["status"], v["http"])
                        for pod, v in during.items()}
            flagged = bool(during) and all(state not in ("ready", None) for state, _, _ in reported.values())
            others = {pod: [c for c, d in v["checks"].items() if d.get("status") != "ready" and c != check]
                      for pod, v in during.items()}
            rep.verdict(f"{name}_outage_reported", flagged,
                        f"check {check} during the outage: {reported}; other non-ready checks: {others}")
            bring_back(kind, resource)
            back_at = time.time()
            took, after = wait_ready(kind, 300)
            rep.save_raw(f"{name}_after_readiness.json", after)
            rep.verdict(f"{name}_recovers_without_restart", took is not None and restarts(kind) == restarts_before,
                        f"ready again {took} s after the dependency returned "
                        f"(outage {round(back_at - down_at)} s); controller restarts {restarts(kind)} "
                        f"vs {restarts_before} before")

        watch.stop()
        rep.save_raw("liveness_failures.json", watch.failures)
        rep.verdict("liveness_throughout", not watch.failures and restarts(kind) == restarts_before,
                    f"{watch.samples} liveness samples, {len(watch.failures)} failures; "
                    f"restarts {restarts_before} -> {restarts(kind)}")
    finally:
        for resource in list(SAVED_POLICIES):
            try:
                bring_back(kind, resource)
            except Exception as err:
                print(f"could not restore {resource}: {err}", file=sys.stderr)
        if watch.is_alive():
            watch.stop()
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
    parser.add_argument("--no-reset", action="store_true", help="use the current stack for the first repetition")
    args = parser.parse_args()
    config = kindlab.load_config()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(config, n, reset=not (args.no_reset and n == args.first_rep)))
        except (LabError, Exception) as err:
            print(f"rep {n}: error: {type(err).__name__}: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T02 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
