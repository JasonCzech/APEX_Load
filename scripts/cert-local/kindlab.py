"""Shared helpers for the workstream 3 tests on the owned kind fault cluster (E4).

The cluster, stack and private inputs come from scripts/fault_harness (prepare_inputs,
bootstrap_cluster, load_image, deploy_stack, seed_scenario). This module only reads and
acts on that owned installation:

- every kubectl call names the private kubeconfig, the owned context and namespace;
- API calls go through a loopback port-forward to the current execution leader
  (bound through the apexload-controller-active EndpointSlice) with the private
  trusted-header credentials, exactly as seed_scenario.py does;
- the independent target's per-test counter is read with its observer token;
- node faults act on the owned kind node containers by immutable ID.

The lab config is a private JSON file (never committed) holding the inputs directory,
the seeded project/script IDs and the pinned image references, so a repetition can
redeploy a fresh stack (`reset`).

Standard library only. Evidence uses certlab.Rep (docs/qa/cert-local/evidence).
"""
from __future__ import annotations

import json
import os
import re
import select
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
sys.path.insert(0, str(REPO / "scripts" / "fault_harness"))

from observe_run import NoRedirect, bind_leader  # noqa: E402
from render_target import read_json, read_ownership  # noqa: E402

NAMESPACE = "apexload-fault"
TERMINAL = {"COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED"}


class LabError(RuntimeError):
    pass


def load_config(path: str | None = None) -> dict:
    path = path or os.environ.get("CERT_KIND_CONFIG")
    if not path:
        raise LabError("set CERT_KIND_CONFIG to the private lab config JSON")
    return json.loads(Path(path).read_text(encoding="utf-8"))


class Kind:
    def __init__(self, config: dict) -> None:
        self.config = config
        self.inputs = Path(config["inputs"])
        self.run_id, self.cluster = read_ownership(self.inputs)
        self.credentials = read_json(self.inputs, "credentials.json")
        self.kube = ["kubectl", "--kubeconfig", str(self.inputs / "kubeconfig"),
                     "--context", "kind-" + self.cluster]
        self.forwards: dict[tuple[str, int], tuple[subprocess.Popen, str]] = {}
        self.api_pod: str | None = None
        ca = ssl.create_default_context(cafile=str(self.inputs / "ca.crt"))
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect(),
                                                  urllib.request.HTTPSHandler(context=ca))

    # --- kubectl ------------------------------------------------------------------
    def kubectl(self, *args: str, namespaced: bool = True, timeout: float = 30, check: bool = True,
                input_text: str | None = None) -> subprocess.CompletedProcess:
        cmd = self.kube + (["-n", NAMESPACE] if namespaced else []) + list(args)
        result = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout, input=input_text)
        if check and result.returncode:
            raise LabError(f"kubectl {' '.join(args[:3])} failed: {result.stderr.strip()[-300:]}")
        return result

    def get(self, *args: str, namespaced: bool = True, timeout: float = 20) -> dict:
        return json.loads(self.kubectl("get", *args, "-o", "json", namespaced=namespaced, timeout=timeout).stdout)

    def namespace_uid(self) -> str:
        ns = self.get("namespace", NAMESPACE, namespaced=False)["metadata"]
        if ns.get("labels", {}).get("apexload.io/fault-run") != self.run_id:
            raise LabError("namespace is not owned by this run")
        return ns["uid"]

    def pods(self, app: str | None = None) -> list[dict]:
        args = ["pods"] + (["-l", f"app.kubernetes.io/name={app}"] if app else [])
        return self.get(*args)["items"]

    def leader(self) -> dict:
        """The admitted leader as the active EndpointSlice publishes it."""
        endpoint = self.get("endpointslice", "apexload-controller-active")
        pods = self.pods("apexload-controller")
        pod = bind_leader(endpoint, pods, self.run_id)
        generation = endpoint["metadata"].get("annotations", {}).get("apexload.io/execution-lease-generation")
        return {"pod": pod["metadata"]["name"], "uid": pod["metadata"]["uid"], "node": pod["spec"].get("nodeName"),
                "generation": int(generation) if generation and generation.isdigit() else None}

    def endpoint_slice(self) -> dict:
        """The active EndpointSlice: published addresses and lease generation (may be empty)."""
        try:
            endpoint = self.get("endpointslice", "apexload-controller-active")
        except LabError as err:
            return {"error": str(err)[:120]}
        addresses = [a for e in endpoint.get("endpoints") or [] for a in e.get("addresses", [])]
        annotations = endpoint["metadata"].get("annotations", {})
        return {"addresses": addresses, "generation": annotations.get("apexload.io/execution-lease-generation"),
                "owner": annotations.get("apexload.io/execution-lease-owner")}

    def psql(self, sql: str, timeout: float = 10) -> str:
        result = self.kubectl("exec", "apexload-postgres-0", "--", "psql", "-U", "apexload", "-d", "apexload",
                              "-qAtX", "-F", "\t", "-c", sql, timeout=timeout, check=False)
        if result.returncode:
            raise LabError("psql failed: " + result.stderr.strip()[-200:])
        return result.stdout.strip()

    def lease(self) -> dict | None:
        try:
            raw = self.psql("SELECT owner_id, generation, extract(epoch from expires_at), "
                            "extract(epoch from clock_timestamp()) FROM scheduler_leases "
                            "WHERE name='controller-execution-leader'")
        except (LabError, subprocess.TimeoutExpired):
            return None
        if not raw:
            return None
        owner, generation, expires, now = raw.split("\t")
        return {"owner": owner, "generation": int(generation), "expires_in": round(float(expires) - float(now), 3)}

    # --- port-forwards and HTTP --------------------------------------------------------
    def forward(self, pod: str, port: int, timeout: float = 15) -> str:
        key = (pod, port)
        existing = self.forwards.get(key)
        if existing and existing[0].poll() is None:
            return existing[1]
        process = subprocess.Popen(self.kube + ["-n", NAMESPACE, "port-forward", "pod/" + pod, "0:" + str(port),
                                                "--address", "127.0.0.1"],
                                   stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        deadline = time.monotonic() + timeout
        while process.poll() is None and time.monotonic() < deadline:
            if select.select([process.stdout], [], [], 1)[0]:
                line = process.stdout.readline(2048)
                match = re.match(rb"Forwarding from (127\.0\.0\.1:[0-9]+) ->", line)
                if match:
                    stream = process.stdout
                    threading.Thread(target=lambda: [None for _ in iter(lambda: stream.read(4096), b"")],
                                     daemon=True).start()
                    address = match[1].decode("ascii")
                    self.forwards[key] = (process, address)
                    return address
        process.kill()
        raise LabError(f"port-forward to {pod}:{port} unavailable")

    def drop_forward(self, pod: str, port: int) -> None:
        existing = self.forwards.pop((pod, port), None)
        if existing and existing[0].poll() is None:
            existing[0].kill()

    def close(self) -> None:
        for process, _ in self.forwards.values():
            if process.poll() is None:
                process.kill()
        self.forwards.clear()

    def http(self, method: str, url: str, body: dict | None = None, headers: dict | None = None,
             timeout: float = 15) -> tuple[int, object]:
        data = json.dumps(body).encode() if body is not None else None
        request = urllib.request.Request(url, data=data, method=method, headers=dict(headers or {}))
        if data is not None:
            request.add_header("Content-Type", "application/json")
        try:
            with self.opener.open(request, timeout=timeout) as response:
                raw = response.read(8 * 1024 * 1024)
                status = response.status
        except urllib.error.HTTPError as err:
            raw, status = err.read(1024 * 1024), err.code
        except Exception as err:  # connection refused, reset, timeout
            return 0, {"error": type(err).__name__}
        try:
            return status, json.loads(raw) if raw else None
        except ValueError:
            return status, raw.decode("utf-8", "replace")[:500]

    def api_headers(self) -> dict:
        return {"X-Auth-Request-User": "fault-" + self.run_id, "X-APEXLoad-Proxy-Secret": self.credentials["http"]}

    def api_on(self, pod: str, method: str, path: str, body: dict | None = None, timeout: float = 15):
        address = self.forward(pod, 8080)
        status, payload = self.http(method, f"http://{address}/api/v1/{path}", body, self.api_headers(), timeout)
        if status == 0:
            self.drop_forward(pod, 8080)
        return status, payload

    def api(self, method: str, path: str, body: dict | None = None, timeout: float = 15, attempts: int = 3):
        """Call the current leader; re-bind to a new leader if the old one is gone.

        During a failover the EndpointSlice can still name a leader whose pod or node is
        gone; a failed forward is retried like any other transient failure."""
        last = (0, None)
        for _ in range(attempts):
            try:
                pod = self.leader()["pod"]
                last = self.api_on(pod, method, path, body, timeout)
            except Exception as err:
                last = (0, {"error": f"leader unavailable: {err}"[:200]})
                time.sleep(2)
                continue
            if last[0] != 0 and last[0] != 503:
                return last
            time.sleep(2)
        return last

    def target_snapshot(self, test_id: str) -> dict:
        pods = [p for p in self.pods("apexload-fault-target") if not p["metadata"].get("deletionTimestamp")]
        if len(pods) != 1:
            raise LabError("target pod unavailable")
        address = self.forward(pods[0]["metadata"]["name"], 8090)
        status, body = self.http("GET", f"https://{address}/snapshot",
                                 headers={"Authorization": "Bearer " + self.credentials["target_observer"],
                                          "X-Apexload-Fault-Test": test_id}, timeout=10)
        if status != 200 or not isinstance(body, dict):
            self.drop_forward(pods[0]["metadata"]["name"], 8090)
            raise LabError(f"target snapshot HTTP {status}")
        return body

    # --- runs ---------------------------------------------------------------------------
    def create_run(self, name: str, vusers: int, duration: str, policy: str = "fail", groups: int = 1,
                   extra_assignment: dict | None = None, script_id: str | None = None) -> str:
        per_group = max(1, vusers // groups)
        assignment = {"failover_policy": policy, **(extra_assignment or {})}
        body = {"name": name, "duration": duration, "project_id": self.config["project_id"], "assignment": assignment,
                "groups": [{"name": f"g{i + 1}", "script_id": script_id or self.config["script_id"], "vusers": per_group,
                            "ramp_up": "5s"} for i in range(groups)]}
        status, created = self.api("POST", "tests", body)
        if status not in (200, 201) or not isinstance(created, dict) or not created.get("id"):
            raise LabError(f"create run failed: HTTP {status} {str(created)[:300]}")
        return created["id"]

    def start_run(self, test_id: str) -> tuple[int, object]:
        return self.api("POST", f"tests/{test_id}/start", {}, timeout=60)

    def run(self, test_id: str) -> dict:
        status, body = self.api("GET", f"tests/{test_id}", timeout=10, attempts=5)
        return body if status == 200 and isinstance(body, dict) else {"http": status}

    def wait_status(self, test_id: str, wanted: set[str], timeout: float) -> str:
        deadline = time.time() + timeout
        status = ""
        while time.time() < deadline:
            status = str(self.run(test_id).get("status") or "")
            if status in wanted:
                return status
            time.sleep(2)
        return status

    def active_runs(self) -> list[dict]:
        status, body = self.api("GET", "tests?summary=true&limit=2000&offset=0", timeout=15)
        items = body.get("tests") if isinstance(body, dict) else body
        if status != 200 or not isinstance(items, list):
            raise LabError(f"test list unavailable: HTTP {status}")
        return [t for t in items if str(t.get("status", "")).upper() in
                {"RUNNING", "STOPPING", "PAUSED", "INITIALIZING", "STARTING", "QUEUED_STARTING"}]

    def save_logs(self, rep, apps: tuple[str, ...] = ("apexload-controller", "apexload-generator")) -> None:
        """Copy current and previous container logs of the given pods into the repetition's raw/."""
        for app in apps:
            for pod in self.pods(app):
                name = pod["metadata"]["name"]
                for previous in (False, True):
                    args = ["logs", name] + (["--previous"] if previous else [])
                    result = self.kubectl(*args, timeout=60, check=False)
                    if result.returncode == 0 and result.stdout:
                        rep.save_raw(f"logs-{name}{'-previous' if previous else ''}.log", result.stdout[-4_000_000:])

    # --- nodes ---------------------------------------------------------------------------
    def node_container(self, node: str) -> str:
        if node not in (self.cluster + "-worker", self.cluster + "-worker2"):
            raise LabError(f"refusing to act on non-worker node {node!r}")
        result = subprocess.run(["docker", "inspect", node, "--format",
                                 '{{.Id}} {{index .Config.Labels "io.x-k8s.kind.cluster"}}'],
                                capture_output=True, text=True, timeout=20)
        container_id, _, cluster = result.stdout.strip().partition(" ")
        if result.returncode or cluster != self.cluster or not re.fullmatch(r"[a-f0-9]{64}", container_id):
            raise LabError(f"{node} is not an owned kind worker")
        return container_id

    def node_ready(self, node: str) -> str:
        try:
            item = self.get("node", node, namespaced=False)
        except LabError:
            return "absent"
        for condition in item.get("status", {}).get("conditions", []):
            if condition.get("type") == "Ready":
                return condition.get("status", "Unknown")
        return "Unknown"



def hold_fleet_at(kind: kindlab.Kind, replicas: int, timeout: float = 420) -> None:
    """Fix the generator fleet at `replicas` without pausing KEDA: a paused ScaledObject leaves the
    controller unable to identify the autoscaling workload, and every run start answers HTTP 500."""
    import json as _json
    kind.kubectl("patch", "scaledobject", "apexload-generator", "--type=merge",
                 "-p", _json.dumps({"spec": {"minReplicaCount": replicas, "maxReplicaCount": replicas}}))
    deadline = time.time() + timeout
    while time.time() < deadline:
        sts = kind.get("statefulset/apexload-generator")
        if sts["spec"].get("replicas") == replicas and sts["status"].get("readyReplicas") == replicas:
            return
        time.sleep(5)
    raise LabError(f"generator fleet did not settle at {replicas}")


# --- fresh stack per repetition ----------------------------------------------------------

def _step(name: str, cmd: list[str], **kwargs) -> None:
    """Run one harness step; on failure raise LabError with the end of its error output (the
    harness scripts write private values only to their --output directories)."""
    result = subprocess.run(cmd, capture_output=True, text=True, **kwargs)
    if result.returncode != 0:
        tail = (result.stderr or result.stdout or "").strip()[-600:]
        raise LabError(f"{name} exited {result.returncode}: {tail}")


def reset_stack(config: dict, label: str) -> dict:
    """Delete the owned namespace and redeploy a fresh stack, bucket probe and scenario.

    Returns the new seed IDs. Deployment evidence goes to new private directories under
    the config's `private_root`; deploy_stack.py refuses to reuse them."""
    kind = Kind(config)
    try:
        if kind.kubectl("get", "namespace", NAMESPACE, namespaced=False, check=False).returncode == 0:
            kind.namespace_uid()  # ownership check before deleting
            kind.kubectl("delete", "namespace", NAMESPACE, "--wait=true", "--timeout=300s",
                         namespaced=False, timeout=330)
        # local-path volumes of the deleted claims are reclaimed asynchronously
        deadline = time.time() + 180
        while time.time() < deadline:
            pvs = kind.get("pv", namespaced=False)["items"]
            if not [p for p in pvs if p["spec"].get("claimRef", {}).get("namespace") == NAMESPACE]:
                break
            time.sleep(3)
    finally:
        kind.close()
    root = Path(config["private_root"])
    stamp = f"{label}-{int(time.time())}"
    images = config["images"]
    scripts = REPO / "scripts" / "fault_harness"
    _step("deploy_stack", [sys.executable, str(scripts / "deploy_stack.py"), "--inputs", config["inputs"],
                    "--output", str(root / f"deploy-{stamp}"),
                    "--controller-image", images["controller"], "--generator-image", images["generator"],
                    "--target-image", images["target"], "--postgres-image", images["postgres"],
                    "--redis-image", images["redis"], "--s3-image", images["s3"],
                    "--prometheus-image", images["prometheus"], "--minimum", "2", "--maximum", "4",
                    "--pod-capacity", "100", "--accelerated"], timeout=1800)
    kind = Kind(config)
    try:
        address = None
        pf = subprocess.Popen(kind.kube + ["-n", NAMESPACE, "port-forward", "svc/apexload-s3", "0:8333",
                                           "--address", "127.0.0.1"], stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline and address is None:
            if select.select([pf.stdout], [], [], 1)[0]:
                match = re.match(rb"Forwarding from (127\.0\.0\.1:[0-9]+) ->", pf.stdout.readline(2048))
                if match:
                    address = match[1].decode()
        if address is None:
            raise LabError("S3 port-forward unavailable")
        time.sleep(5)
        _step("fault_s3_probe", ["go", "run", "./scripts/fault_s3_probe", "--inputs", config["inputs"], "--address",
                                 address, "--mode", "seed", "--output", str(root / f"s3-{stamp}")], cwd=REPO, timeout=600)
        pf.kill()
    finally:
        kind.close()
    seed_dir = root / f"seed-{stamp}"
    seed = [sys.executable, str(scripts / "seed_scenario.py"), "--inputs", config["inputs"], "--output", str(seed_dir)]
    try:
        _step("seed_scenario", seed, timeout=600)
    except LabError as err:
        # A controller that has just rolled out can refuse the first API calls; try once more.
        print(f"seed retry after: {err}", file=sys.stderr)
        time.sleep(20)
        _step("seed_scenario", seed, timeout=600)
    result = json.loads((seed_dir / "result.json").read_text(encoding="utf-8"))
    config.update({"project_id": result["project_id"], "script_id": result["script_id"]})
    return result
