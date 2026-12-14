#!/usr/bin/env python3
"""Scale-out qualification scenarios 7 and 8 (plan section 12) on an owned kind cluster.

Setup (once; private paths outside the repository):

  python3 scripts/fault_harness/prepare_inputs.py /abs/private/inputs
  python3 scripts/fault_harness/bootstrap_cluster.py ...      # kind + KEDA 2.21.0
  python3 scripts/fault_harness/load_image.py ...             # every image, workers and control-plane

The private lab config (JSON, never committed) names `inputs`, `private_root`, `images`
(digest references for controller, generator, target, postgres, redis, s3, prometheus),
`image_tags` (controller and generator local tags), `binary_commit` (the full commit the
controller and generator binaries were built from; checked against each image's
`io.apexload.commit` label, the commit the binary embeds via -X pkg/buildinfo.Commit and
GET /system/version), optionally `go_wrapper`
(a command prefix for host Go invocations such as a build-slot wrapper; the
APEXLOAD_KIND_GO_WRAPPER environment variable overrides it; unset runs `go` directly) and
`environment` (kind version, node image, KEDA chart). Then, per repetition:

  python3 run_kind.py --config CFG clear          # delete the owned namespace (ownership-checked)
  python3 run_kind.py --config CFG deploy --label repN
  python3 run_kind.py --config CFG s07 --rep N --evidence DIR
  python3 run_kind.py --config CFG s08 --rep N --evidence DIR   # starts from S07's end state
  python3 run_kind.py rejudge RAW.json [RAW.json ...]          # judge saved samples again, no cluster

S07 leaves slots 0 and 1 held with one standby (three pods); S08 starts from that state.
Each scenario writes DIR/S07/rep-N (or S08) with meta.json and verdicts.json only.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import select
import shlex
import shutil
import tempfile
import subprocess
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import render_scaleout  # noqa: E402
import sokind  # noqa: E402
from sokind import LabError, first, live_pods, pod_of, test_state  # noqa: E402

REPO = sokind.REPO
GO_WRAPPER_ENV = "APEXLOAD_KIND_GO_WRAPPER"
SCALING = {"placement_threshold": 0.25, "scale_out_threshold": 0.30, "release_hysteresis": 0.05,
           "max_active_metric_streams_per_slot": 1, "scale_out_cooldown_seconds": 0,
           # Keep slot 1 open after S07 so S08 can drain it; S08's drain is manual.
           "scale_in_cooldown_seconds": 3600}
S07_SATURATE_S, S07_WAITING_S, S07_NEW_STANDBY_BOUND = 150, 60, 120
S08_BUSY_S, S08_DRAINED_S, S08_DRAIN_AFTER = 360, 75, 15
S08_HOLD_S, S08_REMOVAL_BOUND, S08_RETAKE_WATCH = 45, 150, 30
S08_RELEASE_TICK = 0.25  # one full sample takes about 0.15 s on the kind lab
# What this harness does not demonstrate; stated in every meta.json and verdicts.json.
NOT_COVERED = [
    "Q2's zero-Pending-pods branch: the lab uses preferred (not required) pod anti-affinity, so no controller "
    "pod is ever Pending and only the all-other-pods-Ready branch of retiringPodReadyToTerminateQ2 is exercised",
    "automatic scale-in from sustained low load: S08's drain is manual (POST /system/controllers/slots/1/drain) "
    "and scale_in_cooldown_seconds is 3600",
    "production Dockerfile images: the controller and generator are thin lab images (cross-compiled binaries on "
    "alpine), not the shipped Dockerfile builds",
    "the not-ready primary is produced by a lab readiness gate (lab.apexload.io/ready), not by a real controller fault",
]
IMAGE_BINARY = "/usr/local/bin/app"
TOOLING_IDENTITY = ("The harness is identified by tooling_sha256: the SHA-256 (first 16 hex digits) of "
                    "scripts/ha-lab/kind/*.py concatenated in name order. tooling_commit and tooling_dirty only "
                    "describe the checkout the run came from; the harness may be committed after the run.")


def go_command(config: dict) -> list[str]:
    """Host `go` invocation: APEXLOAD_KIND_GO_WRAPPER, else the lab config's go_wrapper, else plain `go`."""
    wrapper = os.environ.get(GO_WRAPPER_ENV) or config.get("go_wrapper") or ""
    return shlex.split(wrapper) + ["go"]


def load_config(path: str) -> dict:
    return json.loads(Path(path).read_text(encoding="utf-8"))


def save_config(path: str, config: dict) -> None:
    Path(path).write_text(json.dumps(config, indent=2) + "\n", encoding="utf-8")


# --- stack lifecycle ---------------------------------------------------------------------------

def clear(config: dict) -> None:
    kind = sokind.kindlab.Kind(config)
    try:
        if kind.kubectl("get", "namespace", sokind.kindlab.NAMESPACE, namespaced=False, check=False).returncode == 0:
            kind.namespace_uid()  # ownership check before deleting
            kind.kubectl("delete", "namespace", sokind.kindlab.NAMESPACE, "--wait=true", "--timeout=300s",
                         namespaced=False, timeout=330)
        deadline = time.time() + 180
        while time.time() < deadline:
            pvs = kind.get("pv", namespaced=False)["items"]
            if not [p for p in pvs if p["spec"].get("claimRef", {}).get("namespace") == sokind.kindlab.NAMESPACE]:
                return
            time.sleep(3)
        raise LabError("persistent volumes of the deleted namespace remain")
    finally:
        kind.close()


def deploy(config_path: str, label: str) -> None:
    config = load_config(config_path)
    root = Path(config["private_root"])
    stamp = f"{label}-{int(time.time())}"
    out = root / f"deploy-{stamp}"
    render_scaleout.ScaleOutDeployment(config["inputs"], config["images"], out).run()
    kind = sokind.kindlab.Kind(config)
    try:
        pf = subprocess.Popen(kind.kube + ["-n", sokind.kindlab.NAMESPACE, "port-forward", "svc/apexload-s3", "0:8333",
                                           "--address", "127.0.0.1"], stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        address = None
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline and address is None:
            if select.select([pf.stdout], [], [], 1)[0]:
                match = re.match(rb"Forwarding from (127\.0\.0\.1:[0-9]+) ->", pf.stdout.readline(2048))
                if match:
                    address = match[1].decode()
        if address is None:
            raise LabError("S3 port-forward unavailable")
        time.sleep(3)
        sokind.kindlab._step("fault_s3_probe", go_command(config) + ["run", "./scripts/fault_s3_probe", "--inputs", config["inputs"],
                                                 "--address", address, "--mode", "seed", "--output", str(root / f"s3-{stamp}")],
                             cwd=REPO, timeout=540)
        pf.kill()
    finally:
        kind.close()
    seed_dir = root / f"seed-{stamp}"
    seed = [sys.executable, str(REPO / "scripts" / "fault_harness" / "seed_scenario.py"), "--inputs", config["inputs"],
            "--output", str(seed_dir)]
    try:
        sokind.kindlab._step("seed_scenario", seed, timeout=300)
    except LabError as err:
        print(f"seed retry after: {err}", file=sys.stderr)
        time.sleep(20)
        sokind.kindlab._step("seed_scenario", seed, timeout=300)
    result = json.loads((seed_dir / "result.json").read_text(encoding="utf-8"))
    config.update({"project_id": result["project_id"], "script_id": result["script_id"], "deploy_dir": str(out)})
    save_config(config_path, config)
    print(f"deployed {out.name}")


# --- scenario plumbing ---------------------------------------------------------------------------

class Recorder:
    def __init__(self, lab: sokind.Lab) -> None:
        self.lab = lab
        self.samples: list[dict] = []

    def tick(self, period: float = 1.5) -> dict:
        began = time.time()
        sample = self.lab.sample()
        self.samples.append(sample)
        time.sleep(max(0.0, period - (time.time() - began)))
        return sample

    def until(self, predicate, timeout: float, what: str) -> dict:
        deadline = time.time() + timeout
        while time.time() < deadline:
            sample = self.tick()
            try:
                if predicate(sample):
                    return sample
            except (KeyError, TypeError, AttributeError):
                pass
        raise LabError(f"timed out after {timeout:.0f} s waiting for {what}")


def ready_pods(sample: dict) -> list[str]:
    return sorted(n for n, p in live_pods(sample).items() if p["ready"] and not p["deleting"])


def slot_load(sample: dict, slot: int):
    return next((i.get("load") for i in sample.get("instances", []) if i.get("slot") == slot), None)


def private_values(config: dict) -> list[str]:
    values = list(json.loads((Path(config["inputs"]) / "credentials.json").read_text()).values())
    deploy_dir = config.get("deploy_dir")
    if deploy_dir:
        resources = json.loads((Path(deploy_dir) / "stack/application/application-resources.json").read_text())
        for item in resources["items"]:
            if item.get("kind") == "Secret":
                values.extend(v for v in item.get("stringData", {}).values() if isinstance(v, str) and len(v) < 200)
    return [v for v in values if isinstance(v, str)]


def tooling() -> dict:
    files = sorted(HERE.glob("*.py"))
    digest = hashlib.sha256(b"".join(f.read_bytes() for f in files)).hexdigest()[:16]
    commit = subprocess.run(["git", "rev-parse", "--short=9", "HEAD"], cwd=REPO, capture_output=True, text=True).stdout.strip()
    dirty = bool(subprocess.run(["git", "status", "--porcelain", "--", str(HERE)], cwd=REPO, capture_output=True,
                                text=True).stdout.strip())
    return {"tooling_commit": commit, "tooling_dirty": dirty, "tooling_sha256": digest}


def file_embeds(path: str, needle: str, chunk: int = 8 * 1024 * 1024) -> bool:
    """True when the file's bytes contain needle (read in overlapping chunks)."""
    data = needle.encode()
    tail = b""
    with open(path, "rb") as handle:
        while True:
            block = handle.read(chunk)
            if not block:
                return False
            window = tail + block
            if data in window:
                return True
            tail = window[-(len(data) - 1):] if len(data) > 1 else b""


def images_under_test(config: dict) -> dict:
    """Image ID, digest reference, commit label and the binary's embedded commit, per role.

    The lab binaries are built with -buildvcs=false and -X pkg/buildinfo.Commit=<full commit>
    (the value GET /api/v1/system/version serves). Go's own vcs.revision is not used: for a
    worktree nested inside the main checkout, Go stamps the outer checkout's HEAD.
    Raises LabError when an image cannot be inspected, the deployed digest reference does not
    name it, or its io.apexload.commit label or the binary's embedded commit is not binary_commit.
    """
    want = config.get("binary_commit", "")
    if not re.fullmatch(r"[0-9a-f]{40}", want):
        raise LabError("lab config binary_commit must be a full commit hash")
    out = {}
    for role in ("controller", "generator"):
        tag = config["image_tags"][role]
        inspected = subprocess.run(["docker", "image", "inspect", tag, "--format",
                                    '{{.Id}} {{.Created}} {{index .Config.Labels "io.apexload.commit"}}'],
                                   capture_output=True, text=True, timeout=30)
        fields = inspected.stdout.split()
        if inspected.returncode != 0 or len(fields) < 2 or not fields[0].startswith("sha256:"):
            raise LabError(f"docker image inspect {tag} failed: {inspected.stderr.strip()[:200]}")
        image_id, created = fields[0], fields[1]
        label = fields[2] if len(fields) > 2 else ""
        if not config["images"][role].endswith("@" + image_id):
            raise LabError(f"{role}: deployed reference {config['images'][role]} does not name image {image_id}")
        if label != want:
            raise LabError(f"{role}: image label io.apexload.commit={label!r}, want {want}")
        if not binary_embeds(tag, want):
            raise LabError(f"{role}: {IMAGE_BINARY} in {tag} does not embed commit {want}")
        out[role] = {"tag": tag, "id": image_id, "created": created, "reference": config["images"][role],
                     "label_commit": label, "binary_embeds_commit": want, "binary_path": IMAGE_BINARY}
    return out


def binary_embeds(tag: str, commit: str) -> bool:
    """Copy the image's binary out (docker create + cp) and look for the ldflags-injected commit."""
    created = subprocess.run(["docker", "create", tag], capture_output=True, text=True, timeout=60)
    if created.returncode != 0:
        raise LabError(f"docker create {tag} failed: {created.stderr.strip()[:200]}")
    container = created.stdout.strip()
    scratch = tempfile.mkdtemp(prefix="sokind-bin-")
    try:
        copied = subprocess.run(["docker", "cp", f"{container}:{IMAGE_BINARY}", os.path.join(scratch, "app")],
                                capture_output=True, text=True, timeout=120)
        if copied.returncode != 0:
            raise LabError(f"docker cp from {tag} failed: {copied.stderr.strip()[:200]}")
        return file_embeds(os.path.join(scratch, "app"), commit)
    finally:
        subprocess.run(["docker", "rm", "-f", container], capture_output=True, timeout=60)
        shutil.rmtree(scratch, ignore_errors=True)


def emit(config: dict, evidence: Path, scenario: str, title: str, rep: int, started: float, t0: float, test_id: str,
         extra: list[str], invariants: list[dict], measurements: dict, notes: dict, expect: dict, load: dict,
         samples: list[dict], runner_error: str = "", facts: dict | None = None) -> str:
    # The judge's full input stays private (outside the repository) so a rep can be re-judged later.
    raw = Path(config["private_root"]) / "raw" / f"{scenario}-rep-{rep}-{int(started)}.json"
    raw.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    raw.write_text(json.dumps({"scenario": scenario, "rep": rep, "facts": facts or {}, "samples": samples,
                               "runner_error": runner_error},
                              default=str) + "\n", encoding="utf-8")
    raw.chmod(0o600)
    try:
        images = images_under_test(config)
    except (LabError, subprocess.TimeoutExpired, OSError) as err:
        images = {"error": str(err)[:300]}
        runner_error = (runner_error + "; " if runner_error else "") + f"images under test not verified: {str(err)[:200]}"
    result = "FAIL" if runner_error else sokind.result_of(invariants)
    meta = {"scenario": scenario, "title": title, "rep": rep, "policy": "continue", "profile": "kind",
            "instance": 1, "started_utc": sokind.utc_iso(started), "finished_utc": sokind.utc_iso(time.time()),
            "t0": t0, "test_id": test_id, "extra_tests": extra, "images_under_test": images,
            "environment": config.get("environment", {}), "lab_changes": render_scaleout.LAB_CHANGES,
            "notes": notes, "expect": expect, "load": load, "runner_error": runner_error, "not_covered": NOT_COVERED,
            "tooling_identity": TOOLING_IDENTITY, **tooling()}
    verdicts = {"scenario": scenario, "rep": rep, "policy": "continue", "result": result, "samples": len(samples),
                "expect": expect, "invariants": invariants, "measurements": measurements, "not_covered": NOT_COVERED}
    sokind.write_evidence(evidence / scenario / f"rep-{rep}", meta, verdicts, private_values(config))
    return result


def metrics_of(invariants: list[dict]) -> dict:
    out = {}
    for inv in invariants:
        for key, value in inv["metrics"].items():
            if isinstance(value, (int, float)) and not isinstance(value, bool):
                out[f"{inv['id']}.{key}"] = value
    return out


def served_version(lab: sokind.Lab, config: dict) -> dict:
    """GET /api/v1/system/version from the primary; its full `revision` must be binary_commit."""
    status, body = lab.api("GET", "system/version", timeout=15)
    revision = body.get("revision") if isinstance(body, dict) else None
    if status != 200 or revision != config["binary_commit"]:
        raise LabError(f"controller /system/version: HTTP {status} revision {revision!r}, want {config['binary_commit']}")
    return {"revision": revision, "commit": body.get("commit"), "version": body.get("version"),
            "build_time": body.get("build_time"), "go_version": body.get("go_version")}


def gatekeeper(lab: sokind.Lab) -> render_scaleout.Gatekeeper:
    gk = render_scaleout.Gatekeeper(lab.kube)
    gk.start()
    return gk


# --- S07 ---------------------------------------------------------------------------------------

def s07(config: dict, rep: int, evidence: Path) -> str:
    images_under_test(config)  # fail fast, before any run, when the images are not the ones under test
    lab = sokind.Lab(config)
    gk = gatekeeper(lab)
    rec = Recorder(lab)
    started = time.time()
    facts: dict = {"placement_threshold": SCALING["placement_threshold"], "new_standby_bound": S07_NEW_STANDBY_BOUND}
    notes: dict = {}
    invariants: list[dict] = []
    runner_error = ""
    a_id = w_id = ""
    t0 = 0.0
    try:
        base = rec.until(lambda s: s["leases"][0]["live"] and s["scale"]["desired_slots"] == 1
                         and not s["leases"].get(1, {}).get("live") and len(ready_pods(s)) == 2 and s["replicas"] == 2,
                         240, "slot 0 held, desired_slots 1, two ready controllers")
        primary = lab.primary_pod()
        standby = next(n for n in ready_pods(base) if n != primary)
        facts.update(primary=primary, standby=standby, initial_uids=[p["uid"] for p in base["pods"]],
                     slot0_generation=base["leases"][0]["generation"])
        notes["controller_version"] = served_version(lab, config)
        notes["settings"] = lab.update_scaling_settings(SCALING)
        a_id, st, body = lab.create_and_start("s07-saturate-slot0", S07_SATURATE_S)
        facts["saturate_id"] = a_id
        notes["saturate_start_http"] = st
        rec.until(lambda s: test_state(s, a_id).get("status") == "RUNNING" and test_state(s, a_id).get("slot") == 0,
                  60, "the saturating run RUNNING on slot 0")
        sat = rec.until(lambda s: (slot_load(s, 0) or 0) >= SCALING["placement_threshold"] * 1000, 60, "slot 0 saturated")
        notes["slot0_load_milli_at_saturation"] = slot_load(sat, 0)
        w_id = lab.create_run("s07-waiting", 4, f"{S07_WAITING_S}s", policy="continue", groups=2)
        lab.test_ids.append(w_id)
        facts["waiting_id"] = w_id
        facts["waiting_started_at"] = t0 = time.time()
        st, body = lab.start_run(w_id)
        facts["waiting_start_http"] = st
        notes["waiting_start_response"] = {k: body.get(k) for k in ("status", "pending_reason", "execution_slot")} \
            if isinstance(body, dict) else str(body)[:200]
        rec.until(lambda s: all(test_state(s, t).get("status") in sokind.TERMINAL for t in (a_id, w_id))
                  and len(ready_pods(s)) == 3, S07_SATURATE_S + 180, "both runs terminal and three ready controllers")
        for _ in range(5):  # a few samples after the end: the new standby's registry row and steady state
            rec.tick()
        facts["waiting_archive"] = lab.archive_facts(w_id, 1)
        invariants = sokind.judge_s07(rec.samples, facts)
    except Exception as err:  # recorded as the runner error; the samples so far are judged
        runner_error = f"{type(err).__name__}: {str(err)[:300]}"
        if "waiting_id" in facts and "saturate_id" in facts:
            invariants = sokind.judge_s07(rec.samples, facts)
    finally:
        gk.stop()
        lab.close()
    notes["facts"] = {k: v for k, v in facts.items() if k not in ("initial_uids", "waiting_archive")}
    notes["waiting_archive"] = _archive_note(facts.get("waiting_archive"))
    notes["gate_errors"] = gk.errors[:5]
    notes["timeline"] = _s07_timeline(rec.samples, facts)
    return emit(config, evidence, "S07", "Saturate slot 0: the autoscaler opens slot 1, a standby takes it, the waiting run "
                "starts there, and KEDA adds a new standby pod (Kubernetes)", rep, started, t0, w_id, [a_id],
                invariants, metrics_of(invariants), notes,
                {"scaleout": True, "autoscaling": True, "max_slots": 2, "standbys": 1, "watched_slot": 1,
                 "terminal": list(sokind.COMPLETE), "renew_interval_s": sokind.RENEW_INTERVAL,
                 "new_standby_bound_s": S07_NEW_STANDBY_BOUND},
                {"saturating_duration": S07_SATURATE_S, "waiting_duration": S07_WAITING_S, "vusers": 4, "groups": 2},
                rec.samples, runner_error, facts)


def _s07_timeline(samples: list[dict], facts: dict) -> list[dict]:
    """Change points only: desired slots, slot-1 holder, replicas, controller pod set and readiness."""
    out, last = [], None
    for s in samples:
        if "scale" not in s or "pods" not in s:
            continue
        view = {"desired_slots": s["scale"].get("desired_slots"), "held": s["scale"].get("held"),
                "slot1": pod_of(s["leases"].get(1, {}).get("holder", "")) if s["leases"].get(1, {}).get("live") else "",
                "replicas": s.get("replicas"), "hpa_desired": s.get("hpa_desired"),
                "pods": {p["name"]: ("ready" if p["ready"] else "not-ready") for p in s["pods"]},
                "slot1_pending_archives": s.get("slot1_pending_archives"),
                "waiting": test_state(s, facts.get("waiting_id", "")).get("status")}
        if view != last:
            out.append({"t": s["t"], **view})
            last = view
    return out[:80]


# --- S08 ---------------------------------------------------------------------------------------

def s08(config: dict, rep: int, evidence: Path) -> str:
    images_under_test(config)
    lab = sokind.Lab(config)
    gk = gatekeeper(lab)
    rec = Recorder(lab)
    started = time.time()
    facts: dict = {"hold_min_s": 30, "removal_bound_s": S08_REMOVAL_BOUND, "retake_watch_s": S08_RETAKE_WATCH,
                   "retiring_readiness": []}
    notes: dict = {}
    invariants: list[dict] = []
    runner_error = ""
    b_id = c_id = ""
    t0 = 0.0
    primary = ""
    try:
        base = rec.until(lambda s: s["leases"][0]["live"] and s["leases"][1]["live"] and s["scale"]["desired_slots"] == 2
                         and len(ready_pods(s)) == 3 and not s["scale"].get("retiring") and not s["scale"]["manual"],
                         180, "slots 0 and 1 held and three ready controllers (S07's end state)")
        primary = lab.primary_pod()
        facts.update(primary=primary, slot0_generation=base["leases"][0]["generation"],
                     slot1_holder=pod_of(base["leases"][1]["holder"]))
        notes["pods_at_start"] = ready_pods(base)
        notes["controller_version"] = served_version(lab, config)
        notes["settings"] = lab.update_scaling_settings(SCALING)
        b_id, st, _ = lab.create_and_start("s08-busy-slot0", S08_BUSY_S)
        facts["busy_id"] = b_id
        rec.until(lambda s: test_state(s, b_id).get("status") == "RUNNING", 60, "the busy run RUNNING")
        rec.until(lambda s: (slot_load(s, 0) or 0) >= SCALING["placement_threshold"] * 1000, 60, "slot 0 saturated")
        c_id, st, body = lab.create_and_start("s08-drained-slot1", S08_DRAINED_S)
        facts["drained_id"] = c_id
        running = rec.until(lambda s: test_state(s, c_id).get("status") == "RUNNING", 60, "the drained run RUNNING")
        if test_state(running, c_id).get("slot") != 1 or test_state(running, b_id).get("slot") != 0:
            raise LabError(f"runs not on the intended slots: busy {test_state(running, b_id)} drained {test_state(running, c_id)}")
        t0 = running["t"]
        lease1 = running["leases"][1]
        facts.update(slot1_owner=lease1["owner"], slot1_generation=lease1["generation"])
        while time.time() < t0 + S08_DRAIN_AFTER - 4:
            rec.tick()
        # Another busy instance (the primary, running the busy run) is held not ready before the drain.
        gk.hold(primary)
        facts["not_ready_from"] = time.time()
        rec.until(lambda s: not live_pods(s)[primary]["ready"], 30, "the primary pod not ready")
        status, body = lab.api("POST", "system/controllers/slots/1/drain", {}, timeout=15)
        facts["drain_at"] = time.time()
        facts["drain_http"] = status
        facts["drain_manual"] = body.get("manual_drain_slots") if isinstance(body, dict) else None
        retiring_not_ready_at = None
        released_at = None
        last_probe = 0.0
        deadline = time.time() + 520
        s = {}
        while time.time() < deadline:
            # Dense sampling from shortly before the drained run's planned end until slot 1 is
            # released: the run's end, its archive finalization and the release can all fall in
            # one 1.5 s gap, and K8.7 must tell the release snapshot apart from the last snapshot
            # with pending archive work.
            near_release = (time.time() >= t0 + S08_DRAINED_S - 5
                            and (s.get("leases") or {}).get(1, {}).get("live"))
            s = rec.tick(S08_RELEASE_TICK if near_release else 1.5)
            retiring = pod_of((s.get("scale") or {}).get("retiring") or "")
            pods = live_pods(s)
            if retiring and retiring in pods and time.time() - last_probe >= 5:
                last_probe = time.time()
                code, rbody = lab.readiness(retiring)
                facts["retiring_readiness"].append({"t": round(last_probe, 3), "http": code, "reason": _reason(rbody),
                                                    "pod": retiring, "uid": pods[retiring]["uid"]})
            if retiring and retiring in pods and not pods[retiring]["ready"] and retiring_not_ready_at is None:
                retiring_not_ready_at = s["t"]
            if "not_ready_until" not in facts and (
                    (retiring_not_ready_at and s["t"] - retiring_not_ready_at >= S08_HOLD_S)
                    or time.time() - facts["drain_at"] > 330):
                gk.release(primary)
                facts["not_ready_until"] = round(time.time(), 3)  # same precision as sample times
            if released_at is None and s.get("leases") and not s["leases"].get(1, {}).get("live"):
                released_at = s["t"]
            if ("not_ready_until" in facts and test_state(s, b_id).get("status") in sokind.TERMINAL
                    and test_state(s, c_id).get("status") in sokind.TERMINAL
                    and (s.get("replicas") == 2 or time.time() - facts["not_ready_until"] > S08_REMOVAL_BOUND + 30)
                    and released_at and s["t"] - released_at >= S08_RETAKE_WATCH + 2):
                break
        else:
            runner_error = "timed out waiting for the drain, scale-in and both runs to end"
        facts["drained_archive"] = lab.archive_facts(c_id, 1)
        invariants = sokind.judge_s08(rec.samples, facts)
    except Exception as err:
        runner_error = f"{type(err).__name__}: {str(err)[:300]}"
        if {"drain_at", "not_ready_until", "busy_id", "drained_id", "slot1_owner"} <= set(facts):
            invariants = sokind.judge_s08(rec.samples, facts)
    finally:
        if primary:
            gk.release(primary)
        gk.stop()
        lab.close()
    notes["facts"] = {k: v for k, v in facts.items() if k not in ("retiring_readiness", "drained_archive")}
    notes["drained_archive"] = _archive_note(facts.get("drained_archive"))
    notes["retiring_readiness_probes"] = facts["retiring_readiness"][:20]
    notes["gate_events"] = gk.events[-12:]
    notes["gate_errors"] = gk.errors[:5]
    notes["timeline"] = _s08_timeline(rec.samples, facts)
    return emit(config, evidence, "S08", "Drain the highest slot while it runs, with the busy primary held not ready: held "
                "until empty, released, not re-taken; a standby retires (503) and scale-in removes exactly that pod "
                "(Kubernetes)", rep, started, t0, c_id, [b_id], invariants, metrics_of(invariants), notes,
                {"scaleout": True, "autoscaling": True, "max_slots": 2, "standbys": 1, "watched_slot": 1,
                 "terminal": list(sokind.COMPLETE), "q2_hold_min_s": 30, "removal_bound_s": S08_REMOVAL_BOUND,
                 "retake_watch_s": S08_RETAKE_WATCH},
                {"busy_duration": S08_BUSY_S, "drained_duration": S08_DRAINED_S, "drain_after_s": S08_DRAIN_AFTER,
                 "not_ready_hold_s": S08_HOLD_S, "vusers": 4, "groups": 2},
                rec.samples, runner_error, facts)


def _archive_note(archive: dict | None) -> dict:
    if not archive:
        return {}
    return {k: archive.get(k) for k in ("http", "csv_bytes", "completeness", "action_count", "sources", "expected_generators",
                                        "streamed_generators", "groups", "record_status", "record_slot")}


def _reason(body) -> str:
    if isinstance(body, dict):
        return str(body.get("reason") or body.get("status") or "")[:60]
    return str(body)[:60]


def _s08_timeline(samples: list[dict], facts: dict) -> list[dict]:
    out, last = [], None
    for s in samples:
        if "scale" not in s or "pods" not in s:
            continue
        sc = s["scale"]
        view = {"desired_slots": sc.get("desired_slots"), "manual": sc.get("manual"), "retired": sc.get("retired"),
                "retiring": pod_of(sc.get("retiring") or ""), "held": sc.get("held"),
                "slot1": pod_of(s["leases"].get(1, {}).get("holder", "")) if s["leases"].get(1, {}).get("live") else "",
                "replicas": s.get("replicas"), "hpa_desired": s.get("hpa_desired"),
                "pods": {p["name"]: ("deleting" if p["deleting"] else "ready" if p["ready"] else "not-ready")
                         + ("/retiring-cost" if p["deletion_cost"] == sokind.RETIRING_COST else "") for p in s["pods"]},
                "slot1_pending_archives": s.get("slot1_pending_archives"),
                "drained": test_state(s, facts.get("drained_id", "")).get("status"),
                "busy": test_state(s, facts.get("busy_id", "")).get("status")}
        if view != last:
            out.append({"t": s["t"], **view})
            last = view
    return out[:120]


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--config")
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("clear")
    d = sub.add_parser("deploy")
    d.add_argument("--label", required=True)
    for name in ("s07", "s08"):
        p = sub.add_parser(name)
        p.add_argument("--rep", type=int, required=True)
        p.add_argument("--evidence", required=True)
    r = sub.add_parser("rejudge")
    r.add_argument("raw", nargs="+")
    args = parser.parse_args()
    if args.command == "rejudge":
        worst = 0
        print("judge-only: the image check is not stored in raw files, and raw files written before "
              "2026-12-14 lack the runner error; the recorded verdicts.json reflects both")
        for path in args.raw:
            raw = sokind.load_raw(path)
            invariants = sokind.judge_raw(raw)
            result = sokind.result_of(invariants)
            if raw.get("runner_error"):
                result = "FAIL"
                print(f"    runner error: {raw['runner_error']}")
            print(f"{result} {path}")
            for inv in invariants:
                if inv["status"] != "PASS":
                    print(f"    {inv['id']} {inv['status']}: {inv['detail']}")
            worst = worst or (0 if result == "PASS" else 1)
        return worst
    if not args.config:
        parser.error("--config is required for " + args.command)
    config = load_config(args.config)
    if args.command == "clear":
        clear(config)
    elif args.command == "deploy":
        deploy(args.config, args.label)
    else:
        result = (s07 if args.command == "s07" else s08)(config, args.rep, Path(args.evidence))
        print(f"{args.command.upper()} rep-{args.rep}: {result}")
        return 0 if result == "PASS" else 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
