#!/usr/bin/env python3
"""Render and deploy the autoscaled multi-controller scale-out stack on an owned kind cluster.

This reuses the disposable fault-harness stack (scripts/fault_harness: private inputs,
PostgreSQL, Redis, S3, target, Prometheus, KEDA) and swaps its application base from
`deployments/k8s/onprem-ha` to the shipped `deployments/k8s/onprem-scaleout` overlay. The
scale-out pieces that overlay leaves to the operator come from the shipped Helm chart,
rendered with `helm template`, so the lab exercises real manifests:

- the controller `ScaledObject` (`templates/controller-keda.yaml`: the
  `apexload_controller_autoscaling{signal="desired_replicas"}` query, min/max replicas and
  HPA scale-down behaviour as the chart renders them for maxSlots=2, standbys=1);
- the pod verbs the chart grants the controller with autoscaling on
  (`templates/restart-controls.yaml`: `pods: patch` for pod-deletion-cost).

Lab-only changes, all listed in `LAB_CHANGES` and recorded with the evidence:

- `APEXLOAD_CONTROLLER_AUTOSCALING=true` (what the chart sets with autoscaling on);
- the peer TLS server name is the namespace's controller name, and the peer TLS Secret
  reuses the private controller certificate (it carries that DNS SAN and serverAuth);
- worker slot 1's generator StatefulSet gets the same small-cluster sizing, private CA,
  storage class and worker-node placement the harness gives slot 0's generators;
- controller anti-affinity is preferred instead of required (three controllers on two
  worker nodes);
- a pod readiness gate (`GATE_CONDITION`) that the harness's gatekeeper keeps True, so
  a scenario can hold one controller not ready without disturbing the process (scenario
  8's "another busy instance deliberately not ready"). The product reads pod readiness
  from the Kubernetes API, which includes the gate.

Standard library only (plus the kubectl, helm and kustomize binaries the harness uses).
"""
from __future__ import annotations

import base64
import json
import os
import re
import secrets
import subprocess
import sys
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
sys.path.insert(0, str(REPO / "scripts" / "fault_harness"))

import deploy_stack  # noqa: E402
from render_target import RenderError, read_input  # noqa: E402

NAMESPACE = "apexload-fault"
GATE_CONDITION = "lab.apexload.io/ready"
MAX_SLOTS = 2
STANDBYS = 1
PROMETHEUS = f"http://apexload-fault-prometheus.{NAMESPACE}.svc:9090"
PEER_SERVER_NAME = f"apexload-controller.{NAMESPACE}.svc"
CHART = REPO / "deployments" / "helm" / "apexload"
SCALEOUT_OVERLAY = REPO / "deployments" / "k8s" / "onprem-scaleout"
AKS_SLOT_SCALEDOBJECTS = REPO / "deployments" / "k8s" / "aks-scaleout" / "slot-keda-scaledobjects.yaml"
LAB_CHANGES = [
    "application base deployments/k8s/onprem-scaleout instead of onprem-ha",
    "controller ScaledObject and pod RBAC verbs rendered from the Helm chart (controller.scaleOut.autoscaling.enabled=true, maxSlots=2, standbys=1)",
    "APEXLOAD_CONTROLLER_AUTOSCALING=true",
    "peer TLS: private controller certificate, server name apexload-controller.apexload-fault.svc",
    "slot-1 generators: harness sizing, private CA, storage class standard, worker nodes",
    "slot-1 generator ScaledObject from deployments/k8s/aks-scaleout (lab Prometheus, min = max = 2), so KEDA owns both slots' fleets",
    "controller pod anti-affinity preferred (3 controllers, 2 worker nodes)",
    "controller readinessGates " + GATE_CONDITION + " held True by the harness gatekeeper unless a scenario holds a pod not ready",
    "thin lab images: controller/generator binaries cross-compiled (CGO off, no analytics_duckdb, no Chromium) from the branch commit on alpine:3.24",
]

# The helm values the chart's own render tests use for its required (cloud) fields.
# They only satisfy the schema; nothing but the two templates below is used.
CHART_PLACEHOLDERS = (
    "image.registry=registry.example.net", "ingress.host=apexload.example.net",
    "dataPlatform.azureStorageAccount=apexloadstorage", "dataPlatform.keyVaultUrl=https://apexload.vault.azure.net",
    "workloadIdentity.controllerClientId=00000000-0000-0000-0000-000000000001",
    "workloadIdentity.generatorClientId=00000000-0000-0000-0000-000000000002",
    "importAssets.persistence.existingClaim=apexload-import-assets",
)


def chart_command(fleet_id: str) -> list[str]:
    values = list(CHART_PLACEHOLDERS) + [
        "namespace.name=" + NAMESPACE, "keda.fleetID=" + fleet_id,
        "controller.ha.enabled=true", "controller.scaleOut.enabled=true",
        "controller.scaleOut.autoscaling.enabled=true",
        "controller.scaleOut.autoscaling.prometheusServerAddress=" + PROMETHEUS,
        f"controller.scaleOut.maxSlots={MAX_SLOTS}", f"controller.scaleOut.standbys={STANDBYS}",
        # Peer transport is not rendered from the chart (the overlay's peer TLS is used);
        # the attestation only lets the chart render.
        "controller.scaleOut.peerMeshMTLS=true",
    ]
    command = ["helm", "template", "apexload", str(CHART), "--namespace", NAMESPACE]
    for value in values:
        command += ["--set", value]
    return command + ["--show-only", "templates/controller-keda.yaml", "--show-only", "templates/restart-controls.yaml"]


def parse_chart_output(text: str, fleet_id: str) -> tuple[str, list[str]]:
    """Split the chart render into the controller ScaledObject document and the pod verbs
    of the apexload-restart-controls Role, checking the parts the scenarios depend on."""
    documents = [d.strip() for d in re.split(r"(?m)^---\s*$", text) if d.strip()]
    scaled = [d for d in documents if re.search(r"(?m)^kind: ScaledObject$", d)]
    roles = [d for d in documents if re.search(r"(?m)^kind: Role$", d)
             and re.search(r"(?m)^  name: apexload-restart-controls$", d)]
    if len(scaled) != 1 or len(roles) != 1:
        raise RenderError("chart render did not yield one controller ScaledObject and one restart-controls Role")
    doc = scaled[0]
    for needle in ("  name: apexload-controller\n", "    kind: Deployment\n",
                   f'fleet="{fleet_id}",signal="desired_replicas"', "serverAddress: " + PROMETHEUS,
                   f"  maxReplicaCount: {MAX_SLOTS + STANDBYS}\n", "  minReplicaCount: 2\n"):
        if needle not in doc + "\n":
            raise RenderError("unexpected chart controller ScaledObject: missing " + needle.strip())
    match = re.search(r'resources: \["pods"\]\s*\n\s*verbs: \[([^\]]*)\]', roles[0])
    if not match:
        raise RenderError("chart restart-controls Role has no pods rule")
    verbs = [v.strip().strip('"') for v in match.group(1).split(",") if v.strip()]
    if "patch" not in verbs or "list" not in verbs:
        raise RenderError("chart does not grant pods list/patch with autoscaling")
    return doc + "\n", verbs


def render_chart(fleet_id: str) -> tuple[str, list[str]]:
    result = subprocess.run(chart_command(fleet_id), capture_output=True, text=True, timeout=60)
    if result.returncode:
        raise RenderError("helm template failed: " + result.stderr.strip()[-300:])
    return parse_chart_output(result.stdout, fleet_id)


def _container_patch(kind: str, name: str, spec: dict) -> dict:
    return {"patch": json.dumps({"apiVersion": "apps/v1", "kind": kind, "metadata": {"name": name}, "spec": spec})}


def scaleout_patches(run_id: str, cluster: str, generator_image: str, pod_verbs: list[str],
                     pod_capacity: int = 100) -> list[dict]:
    """Kustomize patches appended after the fault harness's own (pure; unit-tested)."""
    workers = {"nodeAffinity": {"requiredDuringSchedulingIgnoredDuringExecution": {"nodeSelectorTerms": [
        {"matchExpressions": [{"key": "kubernetes.io/hostname", "operator": "In",
                               "values": [cluster + "-worker", cluster + "-worker2"]}]}]}}}
    controller = {"template": {"spec": {
        "readinessGates": [{"conditionType": GATE_CONDITION}],
        "affinity": {"podAntiAffinity": {"$patch": "replace", "preferredDuringSchedulingIgnoredDuringExecution": [
            {"weight": 100, "podAffinityTerm": {"labelSelector": {"matchLabels": {
                "app.kubernetes.io/name": "apexload-controller"}}, "topologyKey": "kubernetes.io/hostname"}}]}},
        "containers": [{"name": "controller", "env": [
            {"name": "APEXLOAD_CONTROLLER_AUTOSCALING", "value": "true"},
            {"name": "APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME", "value": PEER_SERVER_NAME}]}]}}}
    mib = 1024 ** 2
    slot1 = {"template": {"metadata": {"labels": {"apexload.io/fault-run": run_id}}, "spec": {
        "affinity": workers,
        "containers": [{"name": "generator", "image": generator_image, "resources": {"$patch": "replace",
            "requests": {"cpu": "100m", "memory": "128Mi", "ephemeral-storage": "128Mi"},
            "limits": {"cpu": "1", "memory": "512Mi", "ephemeral-storage": "2Gi"}},
            "env": [{"name": "APEXLOAD_GENERATOR_MAX_VUSERS", "value": str(pod_capacity)},
                    {"name": "APEXLOAD_GENERATOR_ARCHIVE_BACKLOG_MAX_BYTES", "value": str(768 * mib)},
                    {"name": "APEXLOAD_GENERATOR_ARCHIVE_MAX_BYTES", "value": str(256 * mib)},
                    {"name": "APEXLOAD_GENERATOR_ARCHIVE_MIN_FREE_BYTES", "value": str(64 * mib)},
                    {"name": "SSL_CERT_FILE", "value": "/etc/apexload/grpc-tls/ca.crt"}]}],
        "volumes": [{"name": "grpc-tls", "secret": {"defaultMode": 0o440}},
                    {"name": "tmp", "emptyDir": {"sizeLimit": "128Mi"}}]},
    }, "volumeClaimTemplates": [{"metadata": {"name": "generator-state"}, "spec": {
        "accessModes": ["ReadWriteOnce"], "storageClassName": "standard",
        "resources": {"requests": {"storage": "1Gi"}}}}]}
    return [
        {"patch": json.dumps({"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "apexload-data-platform"},
                              "data": {"APEXLOAD_GENERATORS": f"dns://apexload-generator-slot-{{slot}}.{NAMESPACE}.svc:9090"}})},
        _container_patch("Deployment", "apexload-controller", controller),
        _container_patch("StatefulSet", "apexload-generator-slot-1", slot1),
        {"target": {"kind": "Role", "name": "apexload-restart-controls"},
         "patch": json.dumps([{"op": "test", "path": "/rules/0/resources", "value": ["pods"]},
                              {"op": "replace", "path": "/rules/0/verbs", "value": pod_verbs}])},
    ]


def slot_scaledobject(text: str, run_id: str, slot: int = 1, replicas: int = 2) -> str:
    """The shipped aks-scaleout ScaledObject for one worker slot's generators, pointed at the
    lab Prometheus and the installation's fleet ID, with the fleet pinned at `replicas`
    (as the harness pins slot 0's). KEDA must own every slot's generator StatefulSet once
    APEXLOAD_GENERATOR_AUTOSCALING_OWNER=keda: a worker slot whose fleet has no autoscaler
    fails every run start ("KEDA archive source hold requires identified autoscaling workload")."""
    documents = [d for d in re.split(r"(?m)^---\s*$", text) if re.search(r"(?m)^kind: ScaledObject$", d)]
    wanted = [d for d in documents if re.search(rf"(?m)^  name: apexload-generator-slot-{slot}$", d)]
    if len(wanted) != 1 or wanted[0].count("${APEXLOAD_FLEET_ID}") < 1:
        raise RenderError(f"aks-scaleout has no single slot-{slot} generator ScaledObject")
    doc = wanted[0].replace("${APEXLOAD_FLEET_ID}", run_id)
    doc, servers = re.subn(r"serverAddress: \S+", "serverAddress: " + PROMETHEUS, doc)
    doc, mins = re.subn(r"(?m)^  minReplicaCount: [0-9]+$", f"  minReplicaCount: {replicas}", doc)
    doc, maxs = re.subn(r"(?m)^  maxReplicaCount: [0-9]+$", f"  maxReplicaCount: {replicas}", doc)
    if not servers or mins != 1 or maxs != 1 or f'fleet="{run_id}-slot-{slot}"' not in doc:
        raise RenderError("unexpected aks-scaleout slot ScaledObject shape")
    return doc.strip() + "\n"


def peer_secrets(run_id: str, peer_key: str, cert: str, key: str, ca: str) -> list[dict]:
    labels = {"apexload.io/fault-run": run_id}

    def secret(name: str, data: dict) -> dict:
        return {"apiVersion": "v1", "kind": "Secret", "metadata": {"name": name, "namespace": NAMESPACE, "labels": labels},
                "immutable": True, "type": "Opaque", "stringData": data}
    return [secret("apexload-controller-peer", {"peer.key": peer_key}),
            secret("apexload-controller-peer-tls", {"tls.crt": cert, "tls.key": key, "ca.crt": ca})]


def swap_base(resources: list[str]) -> list[str]:
    """Point the application kustomization at onprem-scaleout instead of onprem-ha."""
    swapped = [re.sub(r"(^|/)onprem-ha$", r"\1onprem-scaleout", r) for r in resources]
    if sum(1 for a, b in zip(resources, swapped) if a != b) != 1:
        raise RenderError("expected exactly one onprem-ha base in the application kustomization")
    return swapped


def _write_private(path: Path, content: str) -> None:
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as stream:
        stream.write(content)


class Gatekeeper(threading.Thread):
    """Keeps the lab readiness gate True on every controller pod, except pods a scenario holds.

    Runs inside the harness process (a thread, not a background process). `events` records
    every gate change with the pod name, UID and time."""

    def __init__(self, kube: list[str], interval: float = 1.0) -> None:
        super().__init__(name="gatekeeper", daemon=True)
        self.kube = kube + ["-n", NAMESPACE]
        self.interval = interval
        self.held: set[str] = set()
        self.lock = threading.Lock()
        self.stop_event = threading.Event()
        self.events: list[dict] = []
        self.errors: list[str] = []

    def hold(self, pod: str) -> None:
        with self.lock:
            self.held.add(pod)
        self.tick()

    def release(self, pod: str) -> None:
        with self.lock:
            self.held.discard(pod)
        self.tick()

    def tick(self) -> None:
        result = subprocess.run(self.kube + ["get", "pods", "-l", "app.kubernetes.io/name=apexload-controller",
                                             "-o", "json"], capture_output=True, text=True, timeout=20)
        if result.returncode:
            self.errors.append("pod list failed")
            return
        with self.lock:
            held = set(self.held)
        for name, uid, want in gate_actions(json.loads(result.stdout)["items"], held):
            body = {"status": {"conditions": [{"type": GATE_CONDITION, "status": want,
                                               "lastTransitionTime": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}]}}
            patched = subprocess.run(self.kube + ["patch", "pod", name, "--subresource=status", "--type=strategic",
                                                  "-p", json.dumps(body)], capture_output=True, text=True, timeout=20)
            if patched.returncode:
                self.errors.append(f"gate patch {name} failed")
            else:
                self.events.append({"pod": name, "uid": uid, "gate": want, "at": round(time.time(), 3)})

    def run(self) -> None:
        while not self.stop_event.is_set():
            try:
                self.tick()
            except Exception as err:  # recorded; the scenarios judge pod readiness themselves
                self.errors.append(type(err).__name__)
            self.stop_event.wait(self.interval)

    def stop(self) -> None:
        self.stop_event.set()
        self.join(timeout=30)


def gate_actions(pods: list[dict], held: set[str]) -> list[tuple[str, str, str]]:
    """(pod, uid, wanted status) for every live controller pod whose gate differs from what it should be."""
    out = []
    for pod in pods:
        meta = pod.get("metadata", {})
        if meta.get("deletionTimestamp") or pod.get("status", {}).get("phase") in ("Failed", "Succeeded"):
            continue
        want = "False" if meta.get("name") in held else "True"
        current = next((c.get("status") for c in pod.get("status", {}).get("conditions", []) or []
                        if c.get("type") == GATE_CONDITION), None)
        if current != want:
            out.append((meta.get("name"), meta.get("uid"), want))
    return out


class ScaleOutDeployment(deploy_stack.StackDeployment):
    """The fault harness deployment with the scale-out application and chart-rendered autoscaling."""

    def __init__(self, inputs, images, output, pod_capacity: int = 100) -> None:
        # Slot 0's generator fleet stays at two pods (KEDA min = max = 2), like slot 1's.
        super().__init__(inputs, images, output, minimum=2, maximum=2, pod_capacity=pod_capacity, accelerated=True)
        scaled_object, pod_verbs = render_chart(self.run_id)
        app_dir = self.output / "stack" / "application"
        overlay = json.loads((app_dir / "kustomization.yaml").read_text())
        overlay["resources"] = swap_base(overlay["resources"])
        if not (app_dir / overlay["resources"][0]).resolve() == SCALEOUT_OVERLAY.resolve():
            raise RenderError("scale-out overlay path does not resolve")
        overlay["patches"].extend(scaleout_patches(self.run_id, self.cluster, images["generator"], pod_verbs, pod_capacity))
        (app_dir / "kustomization.yaml").write_text(json.dumps(overlay, indent=2) + "\n")
        resources = json.loads((app_dir / "application-resources.json").read_text())
        peer_key = base64.b64encode(secrets.token_bytes(32)).decode()
        resources["items"].extend(peer_secrets(self.run_id, peer_key, read_input(self.inputs, "controller.crt"),
                                               read_input(self.inputs, "controller.key"), read_input(self.inputs, "ca.crt")))
        (app_dir / "application-resources.json").write_text(json.dumps(resources, indent=2) + "\n")
        autoscaling = self.output / "monitoring" / "autoscaling"
        _write_private(autoscaling / "controller-scaledobject.yaml", scaled_object)
        _write_private(autoscaling / "slot1-generator-scaledobject.yaml",
                       slot_scaledobject(AKS_SLOT_SCALEDOBJECTS.read_text(encoding="utf-8"), self.run_id))
        monitoring = json.loads((autoscaling / "kustomization.yaml").read_text())
        monitoring["resources"].extend(["controller-scaledobject.yaml", "slot1-generator-scaledobject.yaml"])
        (autoscaling / "kustomization.yaml").write_text(json.dumps(monitoring, indent=2) + "\n")
        _write_private(self.output / "lab-changes.json", json.dumps({"changes": LAB_CHANGES, "pod_verbs": pod_verbs}, indent=2))
        self.gatekeeper = Gatekeeper(self.k[:5])

    def run(self) -> None:
        self.gatekeeper.start()
        try:
            super().run()
            self.execute(self.k + ["wait", "--for=condition=Ready", "scaledobject/apexload-controller",
                                   "scaledobject/apexload-generator-slot-1", "--timeout=120s"], timeout=125)
        finally:
            self.gatekeeper.stop()
