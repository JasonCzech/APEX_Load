#!/usr/bin/env python3
"""The root-cause reference-system lab on kind: create it, remove it, look at it.

    rcalab.py preflight | up | agent | status | manifests | down

`up` writes an ownership record before it creates anything: the random run ID, the
Docker engine, the cluster, its node container and the image tags made for it. Every
later command acts on what that record names and on nothing else. Nothing is pulled:
preflight lists the images that are missing, for you to fetch.

Standard library only. See README.md beside this file.
"""
from __future__ import annotations

import argparse
import concurrent.futures
import contextlib
import datetime
import fcntl
import json
import os
import re
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[1]
sys.path.insert(0, str(REPO / "scripts" / "fault_harness"))

from load_image import stream_import  # noqa: E402

import rcamanifests  # noqa: E402

SCHEMA = "apexload.rca_lab_ownership.v1"
JOURNAL_SCHEMA = "apexload.rca_fault_journal.v1"
CLUSTER_LABEL = "io.x-k8s.kind.cluster"
GIB = 1024 ** 3
# Estimates, to be measured on the first run.
MIN_CPUS, MIN_MEMORY, MIN_DISK = 6, 10 * GIB, 20 * GIB
WARM_MS = 150  # a warm system answers faster than this
DEFAULT_PORTS = {"gateway": 18480, "prometheus": 18490}
ARCHITECTURES = {"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "amd64": "amd64"}
CPU_PERIOD_US, LEAST_QUOTA_US = 100_000, 1_000  # the kernel's own, and the least it takes
PINNED = re.compile(r"[a-z0-9][a-z0-9./_-]*@sha256:[a-f0-9]{64}")


class LabError(RuntimeError):
    pass


def shown(argv: list[str]) -> str:
    """What a command was, for a message: not which of the operator's files it was given."""
    words, options = [], {"--kubeconfig", "--context", "--namespace"}
    for before, word in zip(["", *argv], argv):
        if word not in options and before not in options:
            words.append(word)
    return " ".join(words[:4])


def without_paths(text: str, names: dict | None = None) -> str:
    """A text to be shared: this host's own directories are no part of it."""
    for path, name in ({**(names or {}), REPO: "<repository>", Path.home(): "~"}).items():
        text = text.replace(str(path), name)
    return text


def run(argv: list[str], *, timeout: float = 60, check: bool = True, text: str | None = None, env: dict | None = None,
        cwd: Path | None = None) -> subprocess.CompletedProcess:
    try:
        result = subprocess.run(argv, input=text, capture_output=True, text=True, timeout=timeout, env=env, cwd=cwd)
    except subprocess.TimeoutExpired:
        raise LabError(f"timed out after {timeout:.0f} s: {shown(argv)}") from None
    except OSError as err:
        raise LabError(f"cannot run {argv[0]}: {err.strerror}") from None
    if check and result.returncode:
        raise LabError(f"{shown(argv)} failed ({result.returncode}): {result.stderr.strip()[-600:]}")
    return result


def utc(at: float | None = None) -> str:
    moment = datetime.datetime.fromtimestamp(time.time() if at is None else at, datetime.timezone.utc)
    return moment.isoformat(timespec="milliseconds").replace("+00:00", "Z")


def write_json(path: Path, value: dict) -> None:
    """Replace a file whole, so that a reader never sees part of one."""
    fd, name = tempfile.mkstemp(dir=path.parent, prefix="." + path.name)
    try:
        with os.fdopen(fd, "w") as stream:
            json.dump(value, stream, indent=2)
            stream.write("\n")
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(name, path)
    except BaseException:
        Path(name).unlink(missing_ok=True)
        raise


def read_images(path: Path = HERE / "images.json") -> dict:
    images = json.loads(path.read_text())
    if set(images) != {"node", *rcamanifests.THIRD_PARTY}:
        raise LabError(f"{path.name} must name node, {', '.join(rcamanifests.THIRD_PARTY)}")
    for name, reference in images.items():
        if reference is not None and not (isinstance(reference, str) and PINNED.fullmatch(reference)):
            raise LabError(f"{path.name}: {name} must be pinned as repository@sha256:digest")
    return images


class Lab:
    def __init__(self, state: Path | None = None, execute=run) -> None:
        self.state = Path(state or os.environ.get("RCALAB_STATE_DIR") or HERE / ".state").absolute()
        self.ownership_file, self.kubeconfig = self.state / "ownership.json", self.state / "kubeconfig"
        self.execute = execute
        # The lab is on this host: no proxy is asked for it.
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        self._ownership: dict | None = None

    # --- ownership ------------------------------------------------------------------

    @contextlib.contextmanager
    def lock(self):
        """One command at a time changes the lab."""
        self.state.mkdir(parents=True, exist_ok=True, mode=0o700)
        with open(self.state / "lock", "w") as handle:
            try:
                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise LabError("another command is changing this lab") from None
            yield

    @property
    def owned(self) -> dict:
        if self._ownership is None:
            self._ownership = self.read_ownership()
        return self._ownership

    def read_ownership(self) -> dict:
        try:
            record = json.loads(self.ownership_file.read_text())
        except FileNotFoundError:
            raise LabError(f"no lab: {self.ownership_file} does not exist") from None
        except ValueError:
            raise LabError("the ownership record cannot be read; nothing was touched") from None
        run_id = record.get("run_id") if isinstance(record, dict) else None
        if (not isinstance(run_id, str) or not re.fullmatch(r"[a-f0-9]{12}", run_id) or record.get("schema") != SCHEMA
                or record.get("cluster") != "apexrca-lab-" + run_id
                or not isinstance(record.get("engine_id"), str) or not record["engine_id"]
                or not isinstance(record.get("images"), dict)
                or any(not re.fullmatch(r"apexrca-lab/[a-z-]+:" + run_id, tag) for tag in record["images"])
                or not (record.get("node_id") is None or re.fullmatch(r"[a-f0-9]{64}", str(record["node_id"])))):
            raise LabError("the ownership record does not describe one lab; nothing was touched")
        return record

    def save(self) -> None:
        write_json(self.ownership_file, self.owned)

    def engine(self) -> dict:
        info = json.loads(self.execute(["docker", "info", "--format", "{{json .}}"]).stdout)
        if not info.get("ID"):
            raise LabError("Docker is not running: " + "; ".join(info.get("ServerErrors") or ["no engine answered"]))
        return info

    def nodes(self) -> list[str]:
        """The cluster's containers, refusing any that the record does not name."""
        if self.engine()["ID"] != self.owned["engine_id"]:
            raise LabError("this is not the Docker engine the lab was made on; nothing was touched")
        cluster = self.owned["cluster"]
        found = self.execute(["docker", "ps", "--all", "--no-trunc", "--filter", f"label={CLUSTER_LABEL}={cluster}", "--format", "{{.ID}}"]).stdout.split()
        if self.owned["node_id"] and any(c != self.owned["node_id"] for c in found):
            raise LabError(f"cluster {cluster} has a container the ownership record does not name; nothing was touched")
        return found

    # --- acting on the lab -------------------------------------------------------------

    def kubectl(self, *args: str, text: str | None = None, timeout: float = 60, check: bool = True) -> str:
        if not self.kubeconfig.is_file():
            raise LabError("the lab's kubeconfig is missing")
        return self.execute(["kubectl", "--kubeconfig", str(self.kubeconfig), "--context", "kind-" + self.owned["cluster"],
                             "--namespace", rcamanifests.NAMESPACE, *args], text=text, timeout=timeout, check=check).stdout

    def node(self, *args: str, timeout: float = 30) -> str:
        """Run a command in the lab's node, by its container's ID."""
        if not self.owned["node_id"]:
            raise LabError("the lab was not finished: run down, then up")
        return self.execute(["docker", "exec", self.owned["node_id"], *args], timeout=timeout).stdout

    def clock_skew_ms(self) -> float:
        """How far the node's clock, which Prometheus stamps its samples with, is ahead of
        this host's. On Docker Desktop they are two, and part when the host sleeps."""
        began = time.time()
        there = float(self.node("date", "+%s.%N"))
        return (there - (began + time.time()) / 2) * 1000

    def pod(self, app: str) -> dict:
        """The app's one pod that is not on its way out."""
        pods = [p for p in json.loads(self.kubectl("get", "pods", "-l", "app=" + app, "-o", "json"))["items"]
                if not p["metadata"].get("deletionTimestamp")]
        if len(pods) != 1:
            raise LabError(f"{app} has {len(pods)} pods, not 1")
        return pods[0]

    def containers(self) -> dict[str, list[str]]:
        """Which containers each app runs in now: one that was restarted has another."""
        return {p["metadata"]["labels"]["app"]: [c.get("containerID", "") for c in p["status"].get("containerStatuses") or []]
                for p in json.loads(self.kubectl("get", "pods", "-l", "app", "-o", "json"))["items"] if not p["metadata"].get("deletionTimestamp")}

    def pid(self, app: str) -> int:
        """The app's process, as the node numbers it."""
        statuses = self.pod(app)["status"].get("containerStatuses") or []
        container = statuses[0].get("containerID", "").removeprefix("containerd://") if statuses else ""
        if not re.fullmatch(r"[a-f0-9]{64}", container):
            raise LabError(f"{app} is not running")
        pid = json.loads(self.node("crictl", "inspect", container))["info"]["pid"]
        if not isinstance(pid, int) or pid <= 1:
            raise LabError(f"{app} is not running")
        return pid

    def admin(self, app: str, *args: str) -> dict:
        """Read or change an app's fault settings, from inside its pod: the port is on its loopback address."""
        return json.loads(self.kubectl("exec", self.pod(app)["metadata"]["name"], "--", "/apexrca-sut", "admin", *args, timeout=30))

    def psql(self, sql: str) -> str:
        return self.kubectl("exec", "postgres-0", "--", "psql", "-U", "apexrca", "-d", "apexrca", "-qAtX", "-v", "ON_ERROR_STOP=1", "-c", sql, timeout=20).strip()

    def scrape(self, app: str) -> str:
        name = self.pod(app)["metadata"]["name"]
        return self.kubectl("get", "--raw", f"/api/v1/namespaces/{rcamanifests.NAMESPACE}/pods/{name}:8080/proxy/metrics", timeout=20)

    def request(self, method: str, path: str) -> tuple[int, float, int]:
        """One request to the gateway: its status (0 for none), milliseconds and bytes."""
        url = f"http://127.0.0.1:{self.owned['ports']['gateway']}{path}"
        began = time.monotonic()
        try:
            with self.opener.open(urllib.request.Request(url, method=method), timeout=40) as response:
                status, size = response.status, len(response.read())
        except urllib.error.HTTPError as err:
            status, size = err.code, len(err.read())
        except OSError:
            status, size = 0, 0
        return status, (time.monotonic() - began) * 1000, size

    def burst(self, method: str, path: str, requests: int, concurrency: int) -> dict:
        """What a client sees of so many requests: no part of the product measures it."""
        with concurrent.futures.ThreadPoolExecutor(concurrency) as pool:
            results = list(pool.map(lambda _: self.request(method, path), range(requests)))
        statuses: dict[str, int] = {}
        for status, _, _ in results:
            statuses[str(status)] = statuses.get(str(status), 0) + 1
        good = sorted((ms, size) for status, ms, size in results if status == 200)
        return {"statuses": statuses,
                "median_ms": round(good[len(good) // 2][0], 1) if good else None,
                "mean_bytes": round(sum(size for _, size in good) / len(good)) if good else None}

    # --- the load generator, which is not the lab's -------------------------------------

    def generator(self) -> dict:
        """The load generator's container: the one a generator fault that is not over was
        put into, or the one the operator names. It is the only thing the lab did not make
        that it changes, and only its CPU limit."""
        limited = [f["evidence"]["before"]["container"] for f in self.journal() if f["kind"] == "generator" and "clear_verified_at" not in f]
        name = limited[-1] if limited else os.environ.get("RCALAB_GENERATOR", "")
        if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", name):
            raise LabError("name the load generator's container in RCALAB_GENERATOR")
        found = json.loads(self.execute(["docker", "container", "inspect", name]).stdout)[0]
        if CLUSTER_LABEL in (found["Config"].get("Labels") or {}):
            raise LabError(f"{name} is a kind cluster's node, not a load generator")
        if not found["State"].get("Running"):
            raise LabError(f"the load generator {name} is not running")
        limits = found["HostConfig"]
        if limits.get("NanoCpus"):
            raise LabError(f"{name} was started with a CPU limit of its own (--cpus), which the lab would not know how to put back")
        return {"id": found["Id"], "started_at": found["State"]["StartedAt"], "quota_us": max(limits.get("CpuQuota") or 0, 0)}

    def generator_cpu(self, container: str) -> dict[str, int]:
        """The kernel's own counters of the generator's CPU."""
        lines = self.execute(["docker", "exec", container, "cat", "/sys/fs/cgroup/cpu.stat"], timeout=30).stdout.splitlines()
        return {key: int(value) for key, value in (line.split() for line in lines if line)}

    def limit_generator(self, container: str, quota_us: int) -> None:
        """Give the generator so much CPU in every tenth of a second, or with 0 all it wants."""
        self.execute(["docker", "update", "--cpu-period", str(CPU_PERIOD_US), "--cpu-quota", str(quota_us or -1), container])
        if self.generator()["quota_us"] != quota_us:
            raise LabError("Docker did not change the load generator's CPU limit")

    def free_generator(self) -> None:
        """Lift the limit of a generator fault that is still in force, if its container is there."""
        for fault in self.journal():
            if fault["kind"] == "generator" and fault["cleared_at"] is None:
                container = fault["evidence"]["before"]["container"]
                found = self.execute(["docker", "container", "inspect", "--format", "{{.Id}}", container], check=False)
                if found.returncode == 0:
                    self.execute(["docker", "update", "--cpu-quota", "-1", container])
                elif "no such container" not in found.stderr.lower():
                    raise LabError(f"cannot look for the load generator's container: {found.stderr.strip()[-300:]}")

    # --- preflight, up and down ---------------------------------------------------------

    def preflight(self, ports: dict, images: dict) -> tuple[dict, list[str]]:
        """What the host has, and every reason not to start."""
        problems = [f"{tool} is not installed" for tool in ("docker", "kind", "kubectl", "go") if not shutil.which(tool)]
        if "docker is not installed" in problems:
            return {}, problems
        engine = self.engine()
        disk = shutil.disk_usage(self.state if self.state.exists() else REPO).free
        for name, have, need, unit in (("CPUs for Docker", engine.get("NCPU", 0), MIN_CPUS, 1), ("memory for Docker", engine.get("MemTotal", 0), MIN_MEMORY, GIB),
                                       ("free disk", disk, MIN_DISK, GIB)):
            if have < need:
                problems.append(f"{name}: {have / unit:.1f}{'' if unit == 1 else ' GiB'}, and the lab needs {need // unit}{'' if unit == 1 else ' GiB'}")
        if engine.get("OSType") != "linux" or engine.get("Architecture") not in ARCHITECTURES:
            problems.append("Docker must run Linux containers on arm64 or amd64")
        for name, reference in images.items():
            if reference is None:
                problems.append(f"{name} has no pinned image: put its repository@sha256:digest in {HERE / 'images.json'}")
            elif self.execute(["docker", "image", "inspect", reference], check=False).returncode:
                problems.append(f"the {name} image is not on this host: docker pull {reference}")
        for name, port in ports.items():
            with socket.socket() as probe:
                try:
                    probe.bind(("127.0.0.1", port))
                except OSError:
                    problems.append(f"port {port} for the {name} is in use")
        return engine, problems

    def up(self, ports: dict, say=print) -> None:
        with self.lock():
            if os.path.lexists(self.ownership_file):
                raise LabError(f"a lab is already recorded in {self.ownership_file}: run down first")
            images = read_images()
            engine, problems = self.preflight(ports, images)
            if problems:
                raise LabError("not started:\n  " + "\n  ".join(problems))
            run_id = secrets.token_hex(6)
            tags = {name: f"apexrca-lab/{name}:{run_id}" for name in ("sut", *rcamanifests.THIRD_PARTY)}
            arch = ARCHITECTURES[engine["Architecture"]]
            # Everything that may come to exist is named first, so that down finds
            # what an interrupted up has left.
            self._ownership = {"schema": SCHEMA, "run_id": run_id, "cluster": "apexrca-lab-" + run_id, "engine_id": engine["ID"],
                               "created_at": utc(), "ready": False, "node_id": None, "ports": ports, "images": dict.fromkeys(tags.values())}
            self.save()
            say(f"building the system under test for linux/{arch}")
            self.build(tags["sut"], arch)
            for name in rcamanifests.THIRD_PARTY:
                self.execute(["docker", "image", "tag", images[name], tags[name]])
            for tag in tags.values():
                self.owned["images"][tag] = self.image_id(tag)
            self.save()
            say("creating cluster " + self.owned["cluster"])
            env = {**os.environ, "KIND_EXPERIMENTAL_PROVIDER": "docker"}
            self.execute(["kind", "create", "cluster", "--name", self.owned["cluster"], "--image", images["node"], "--config", "-",
                          "--kubeconfig", str(self.kubeconfig), "--wait", "180s"], text=json.dumps(rcamanifests.kind_config(ports)), timeout=420, env=env)
            nodes = self.nodes()
            if len(nodes) != 1:
                raise LabError(f"the new cluster has {len(nodes)} containers, not 1")
            self.owned["node_id"] = nodes[0]
            self.save()
            say("loading images")
            with open(self.state / "images.log", "wb") as log:
                for tag in tags.values():
                    stream_import(tag, arch, nodes[0], log)
            say("starting the system")
            objects = rcamanifests.objects(tags, secrets.token_urlsafe(24))
            self.kubectl("apply", "-f", "-", text=json.dumps({"apiVersion": "v1", "kind": "List", "items": objects}), timeout=120)
            for item in objects:
                if item["kind"] in ("Deployment", "StatefulSet"):
                    self.kubectl("rollout", "status", f"{item['kind'].lower()}/{item['metadata']['name']}", "--timeout=240s", timeout=250)
            self.wait_until_answering()
            self.owned["ready"] = True
            self.save()
        say(f"ready: gateway http://127.0.0.1:{ports['gateway']}, Prometheus http://127.0.0.1:{ports['prometheus']}")

    def agent(self, controller_port: int, collector_id: str, public_key: str, token: str, say=print) -> None:
        """Run the product's collector agent in the cluster, for a controller on this host."""
        with self.lock():
            if not self.nodes() or not self.owned["ready"]:
                raise LabError("the lab is not running: rcalab.py up")
            tag = f"apexrca-lab/{rcamanifests.AGENT}:{self.owned['run_id']}"
            arch = ARCHITECTURES[self.engine()["Architecture"]]
            say(f"building the collector agent for linux/{arch}")
            # Every time, as the source may have changed since. The image before it goes
            # first, or it would stay behind without a name.
            if tag in self.owned["images"] and (left := self.remove_image(tag)):
                raise LabError(left)
            # Named before it is made, so that down finds it; one agent image for each lab.
            self.owned["images"][tag] = None
            self.save()
            self.build(tag, arch, "apexload-collector-agent", HERE / "collector-agent.Dockerfile")
            self.owned["images"][tag] = self.image_id(tag)
            self.save()
            with open(self.state / "images.log", "ab") as log:
                stream_import(tag, arch, self.owned["node_id"], log)
            # Docker Desktop's name for the host reaches its loopback address too.
            objects = rcamanifests.agent_objects(tag, f"http://host.docker.internal:{controller_port}", collector_id, public_key, token)
            # A pod reads its token when it starts, so another token takes another pod.
            # Of two --namespace options kubectl takes the last.
            place = ("--namespace", rcamanifests.AGENT_NAMESPACE)
            self.kubectl("delete", "deployment", rcamanifests.AGENT, *place, "--ignore-not-found", "--wait", timeout=90)
            self.kubectl("apply", *place, "-f", "-", text=json.dumps({"apiVersion": "v1", "kind": "List", "items": objects}), timeout=60)
            self.kubectl("rollout", "status", "deployment/" + rcamanifests.AGENT, *place, "--timeout=60s", timeout=70)
        say(f"the collector agent runs; its Prometheus is {rcamanifests.PROMETHEUS_ORIGIN}, in {rcamanifests.SERVICE_RANGE}")

    def build(self, tag: str, arch: str, program: str = "apexrca-sut", dockerfile: Path = REPO / "cmd/apexrca-sut/Dockerfile") -> None:
        # From the module cache only: the lab fetches nothing by itself.
        env = {**os.environ, "CGO_ENABLED": "0", "GOOS": "linux", "GOARCH": arch, "GOPROXY": "off"}
        with tempfile.TemporaryDirectory() as context:
            self.execute(["go", "build", "-trimpath", "-o", str(Path(context) / program), "./cmd/" + program], timeout=600, env=env, cwd=REPO)
            self.execute(["docker", "build", "--platform", "linux/" + arch, "--file", str(dockerfile), "--tag", tag, context], timeout=300)

    def image_id(self, tag: str) -> str | None:
        result = self.execute(["docker", "image", "inspect", "--format", "{{.Id}}", tag], check=False)
        if result.returncode == 0:
            return result.stdout.strip()
        if "no such image" in result.stderr.lower():
            return None
        raise LabError(f"cannot look for image {tag}: {result.stderr.strip()[-300:]}")

    def remove_image(self, tag: str) -> str | None:
        """Remove a tag of the record's, unless it is another image now. Says why it was left."""
        current = self.image_id(tag)
        if current is None:
            return None
        if self.owned["images"][tag] not in (None, current):
            return f"{tag} is now another image"
        # Without force: an image something uses stays, and so does one with other tags.
        result = self.execute(["docker", "image", "rm", tag], check=False)
        return f"{tag}: {result.stderr.strip()[-200:]}" if result.returncode else None

    def wait_until_answering(self, timeout: float = 180) -> None:
        """Every route answers, as fast as it does once the service is warm."""
        deadline = time.monotonic() + timeout
        while True:
            seen = {path: self.burst(method, path, 5, 1) for method, path in (("GET", "/catalog"), ("POST", "/orders"), ("POST", "/fulfil"))}
            if all(b["statuses"] == {"200": 5} and b["median_ms"] < WARM_MS for b in seen.values()):
                return
            if time.monotonic() > deadline:
                raise LabError(f"the system does not answer as it should: {json.dumps(seen)}")
            time.sleep(2)

    def down(self, say=print) -> None:
        """Delete the recorded cluster and image tags, and only those."""
        with self.lock():
            owned = self.owned
            running = self.nodes()
            self.free_generator()
            if running:
                say("deleting cluster " + owned["cluster"])
                self.execute(["kind", "delete", "cluster", "--name", owned["cluster"], "--kubeconfig", str(self.kubeconfig)], timeout=180,
                             env={**os.environ, "KIND_EXPERIMENTAL_PROVIDER": "docker"})
                if self.nodes():
                    raise LabError("the cluster is still there; the ownership record was kept")
            self.close_journal()
            kept = [left for tag in owned["images"] if (left := self.remove_image(tag))]
            if kept:
                raise LabError("the cluster is gone, but these images were left and the ownership record kept:\n  " + "\n  ".join(kept))
            self.kubeconfig.unlink(missing_ok=True)
            self.ownership_file.unlink()
            self._ownership = None
        say("removed; the fault journals were kept")

    # --- the fault journal ----------------------------------------------------------------

    @property
    def journal_file(self) -> Path:
        return self.state / f"journal-{self.owned['run_id']}.json"

    def journal(self) -> list[dict]:
        try:
            journal = json.loads(self.journal_file.read_text())
        except FileNotFoundError:
            return []
        if journal.get("schema") != JOURNAL_SCHEMA:
            raise LabError(f"{self.journal_file} is not a fault journal")
        return journal["faults"]

    def save_fault(self, entry: dict) -> None:
        """Add a fault, or replace the entry with its ID."""
        faults = self.journal()
        ids = [f["id"] for f in faults]
        if entry["id"] in ids:
            faults[ids.index(entry["id"])] = entry
        else:
            faults.append(entry)
        write_json(self.journal_file, {"schema": JOURNAL_SCHEMA, "lab": self.owned["run_id"], "faults": faults})

    def close_journal(self) -> None:
        for fault in self.journal():
            if fault["cleared_at"] is None:
                self.save_fault({**fault, "cleared_at": utc(), "error": "the lab was removed while the fault was in force"})


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    for name, text in (("preflight", "say whether the lab can start"), ("up", "create the lab"),
                       ("agent", "run a collector agent in the lab; its token is in APEXLOAD_COLLECTOR_TOKEN"), ("status", "show the lab"),
                       ("manifests", "print the lab's objects, applying nothing"), ("down", "remove the lab")):
        command = commands.add_parser(name, help=text)
        if name in ("preflight", "up"):
            for port, default in DEFAULT_PORTS.items():
                command.add_argument(f"--{port}-port", type=int, default=default)
        if name == "agent":
            command.add_argument("--controller-port", type=int, default=8080, help="the controller's, on this host (%(default)s)")
            command.add_argument("--collector-id", required=True)
            command.add_argument("--monitor-public-key", required=True, help="base64 of the public half of APEXLOAD_MONITOR_SIGNING_SEED")
    args = parser.parse_args()
    lab = Lab()
    try:
        if args.command in ("preflight", "up"):
            ports = {name: getattr(args, name + "_port") for name in DEFAULT_PORTS}
        if args.command == "preflight":
            _, problems = lab.preflight(ports, read_images())
            if problems:
                raise LabError("the lab cannot start:\n  " + "\n  ".join(problems))
            print("the lab can start")
        elif args.command == "up":
            lab.up(ports)
        elif args.command == "agent":
            token = os.environ.get("APEXLOAD_COLLECTOR_TOKEN", "").strip()
            if not token:
                raise LabError("set APEXLOAD_COLLECTOR_TOKEN to the token the controller gave when the collector was registered")
            lab.agent(args.controller_port, args.collector_id, args.monitor_public_key, token)
        elif args.command == "down":
            lab.down()
        elif args.command == "manifests":
            tags = {name: f"apexrca-lab/{name}:example" for name in ("sut", *rcamanifests.THIRD_PARTY)}
            print(json.dumps({"apiVersion": "v1", "kind": "List", "items": rcamanifests.objects(tags, "example")}, indent=2))
        else:
            running = lab.nodes()
            print(json.dumps({**lab.owned, "running": bool(running), "open_faults": [f for f in lab.journal() if f["cleared_at"] is None]}, indent=2))
    except RuntimeError as err:
        hint = " (what was made is recorded: run down to remove it)" if args.command == "up" and lab._ownership else ""
        raise SystemExit(f"rcalab: {err}{hint}") from None


if __name__ == "__main__":
    main()
