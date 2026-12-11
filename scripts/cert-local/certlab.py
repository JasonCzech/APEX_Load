"""Shared helpers for the local certification-matrix tests (workstreams 1 and 2).

The tests run on the Docker HA lab (deployments/docker/ha-lab) with small compose
overlays, reuse its helpers (scripts/ha-lab/halab.py) and its counting target as
the ground truth, and leave evidence in the same layout as the HA audit:

  docs/qa/cert-local/evidence/<test>/<variant>/rep-<n>/meta.json      tracked
  docs/qa/cert-local/evidence/<test>/<variant>/rep-<n>/verdicts.json  tracked
  docs/qa/cert-local/evidence/<test>/<variant>/rep-<n>/raw/           git-ignored

Standard library only.
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "ha-lab"))

import halab  # noqa: E402
from halab import LabError  # noqa: E402

REPO = halab.REPO
EVIDENCE = REPO / "docs" / "qa" / "cert-local" / "evidence"
TERMINAL = {"COMPLETE", "COMPLETED", "FAILED", "ABORTED", "STOPPED", "CANCELLED"}


# --- compose with overlays ----------------------------------------------------------

def compose(overlays: list[Path], *args: str, env: dict | None = None, timeout: float = 600,
            check: bool = True) -> subprocess.CompletedProcess:
    base = ["docker", "compose", "-p", halab.PROJECT, "-f", str(halab.COMPOSE_FILE)]
    for overlay in overlays:
        base += ["-f", str(overlay)]
    if halab.ENV_FILE.exists():
        base += ["--env-file", str(halab.ENV_FILE)]
    full_env = dict(os.environ, HALAB_NET=str(halab.NET), HALAB_PORT_PREFIX=halab.PORT_PREFIX, **(env or {}))
    return halab.run(base + list(args), timeout=timeout, check=check, env=full_env)


def down(overlays: list[Path], env: dict | None = None) -> None:
    compose(overlays, "down", "-v", "--remove-orphans", "--timeout", "5", env=env, timeout=300, check=False)
    stray = halab.run(["docker", "ps", "-aq", "--filter", f"label=com.docker.compose.project={halab.PROJECT}"]).stdout.split()
    if stray:
        halab.run(["docker", "rm", "-f", *stray], check=False)


def leftovers() -> list[str]:
    found: list[str] = []
    for kind, args in (("container", ["ps", "-a"]), ("network", ["network", "ls"]), ("volume", ["volume", "ls"])):
        names = halab.run(["docker", *args, "--filter", f"label=com.docker.compose.project={halab.PROJECT}",
                           "--format", "{{.Names}}" if kind == "container" else "{{.Name}}"]).stdout.split()
        found += [f"{kind}:{name}" for name in names]
    return found


def image_digests(services: list[str]) -> dict:
    out = {}
    for service in services:
        info = halab.inspect(service)
        if info:
            out[service] = {"image": info.get("Config", {}).get("Image"), "id": info.get("Image")}
    return out


def git_commit() -> dict:
    sha = halab.run(["git", "-C", str(REPO), "rev-parse", "HEAD"]).stdout.strip()
    dirty = halab.run(["git", "-C", str(REPO), "status", "--porcelain", "--untracked-files=no"]).stdout.strip()
    return {"commit": sha, "tracked_changes": bool(dirty)}


# --- HTTP ----------------------------------------------------------------------------

def api(method: str, path: str, body: dict | None = None, *, controller: str = "controller-1",
        timeout: float = 10) -> tuple[int, object]:
    return halab.http_json(method, halab.controller_url(controller) + path, body, timeout=timeout)


def wait_http(url: str, ok=(200,), timeout: float = 180) -> float:
    started = time.time()
    while time.time() - started < timeout:
        status, _, _ = halab.http("GET", url, timeout=3)
        if status in ok:
            return time.time() - started
        time.sleep(1)
    raise LabError(f"{url} not ready within {timeout}s")


def wait_ready(controller: str = "controller-1", timeout: float = 180) -> float:
    return wait_http(halab.controller_url(controller) + "/api/v1/system/readiness", timeout=timeout)


def target_url() -> str:
    return f"http://127.0.0.1:{halab.port('target')}"


def target_stats(since: int = 0) -> dict[int, dict[str, int]]:
    status, body = halab.http_json("GET", f"{target_url()}/__stats?since={since}", timeout=10)
    if status != 200 or not isinstance(body, dict):
        raise LabError(f"target stats unavailable: HTTP {status}")
    return {int(k): v for k, v in body.get("seconds", {}).items()}


def seed_script(script: dict) -> str:
    status, body = api("POST", "/api/v1/scripts", script)
    if status not in (200, 201) or not isinstance(body, dict) or not body.get("id"):
        raise LabError(f"script create failed: HTTP {status} {str(body)[:400]}")
    return body["id"]


def http_script(name: str, path: str = "/", think_ms: int = 250, timeout_ms: int | None = None) -> dict:
    action: dict = {"name": "GET_Target", "type": "GET", "target": path,
                    "assertions": [{"type": "status_code", "expected": 200}], "think_time_after": True}
    if timeout_ms:
        action["timeout_ms"] = timeout_ms
    return {"script": {"name": name, "version": "1.0.0", "protocol": "http",
                       "config": {"base_url": "http://target:8090",
                                  "think_time": {"type": "fixed", "mean_ms": think_ms}},
                       "actions": [action]}}


def create_test(payload: dict) -> tuple[int, object]:
    return api("POST", "/api/v1/tests", payload)


def start_test(test_id: str) -> tuple[int, object]:
    return api("POST", f"/api/v1/tests/{test_id}/start", {}, timeout=60)


def get_test(test_id: str) -> dict:
    status, body = api("GET", f"/api/v1/tests/{test_id}", timeout=5)
    return body if status == 200 and isinstance(body, dict) else {"http": status}


def wait_status(test_id: str, wanted: set[str], timeout: float) -> str:
    deadline = time.time() + timeout
    status = ""
    while time.time() < deadline:
        status = str(get_test(test_id).get("status") or "")
        if status in wanted:
            return status
        time.sleep(1)
    return status


def active_tests() -> list[dict]:
    """Every test the controller lists as RUNNING or STOPPING (or any other non-terminal state)."""
    status, body = api("GET", "/api/v1/tests", timeout=10)
    items = body.get("tests") if isinstance(body, dict) else body
    if status != 200 or not isinstance(items, list):
        raise LabError(f"test list unavailable: HTTP {status}")
    return [t for t in items if isinstance(t, dict) and str(t.get("status", "")).upper() in
            {"RUNNING", "STOPPING", "PAUSED", "INITIALIZING", "STARTING"}]


# --- sampling ---------------------------------------------------------------------------

class Sampler(threading.Thread):
    """Calls fn() every `interval` seconds and keeps (time, value) pairs."""

    def __init__(self, fn, interval: float = 1.0) -> None:
        super().__init__(daemon=True)
        self.fn = fn
        self.interval = interval
        self.samples: list[tuple[float, object]] = []
        self.late: list[float] = []
        self._stop = threading.Event()

    def run(self) -> None:
        next_at = time.time()
        while not self._stop.is_set():
            now = time.time()
            if now - next_at > self.interval:
                self.late.append(round(now - next_at, 3))
            try:
                value = self.fn()
            except Exception as err:  # keep sampling through outages
                value = {"error": f"{type(err).__name__}: {err}"[:200]}
            self.samples.append((round(now, 3), value))
            next_at += self.interval
            self._stop.wait(max(0.0, next_at - time.time()))

    def stop(self) -> list[tuple[float, object]]:
        self._stop.set()
        self.join(timeout=10)
        return self.samples


def docker_stats(services: list[str]) -> dict:
    """CPU percent and memory bytes for each service, from one `docker stats` call."""
    names = [halab.container(s) for s in services]
    result = halab.run(["docker", "stats", "--no-stream", "--format", "{{json .}}", *names], check=False, timeout=30)
    out = {}
    for line in result.stdout.splitlines():
        try:
            row = json.loads(line)
        except ValueError:
            continue
        service = row.get("Name", "").replace(f"{halab.PROJECT}-", "").rsplit("-", 1)[0]
        out[service] = {"cpu_pct": _pct(row.get("CPUPerc")), "mem": row.get("MemUsage"), "mem_pct": _pct(row.get("MemPerc"))}
    return out


def _pct(value) -> float | None:
    try:
        return float(str(value).rstrip("%"))
    except ValueError:
        return None


def docker_api_probe() -> float:
    started = time.time()
    halab.run(["docker", "version", "--format", "{{.Server.Version}}"], check=False, timeout=20)
    return round(time.time() - started, 3)


# --- evidence ---------------------------------------------------------------------------

class Rep:
    """One repetition's evidence directory, verdicts and environment-health record."""

    def __init__(self, test: str, variant: str, rep: int) -> None:
        self.test = test
        self.variant = variant
        self.rep = rep
        self.dir = EVIDENCE / test / variant / f"rep-{rep}"
        self.raw = self.dir / "raw"
        self.raw.mkdir(parents=True, exist_ok=True)
        self.verdicts: list[dict] = []
        self.meta: dict = {"test": test, "variant": variant, "rep": rep, "started_utc": halab.utc_iso(),
                           "build": git_commit(), "host": host_facts()}
        self.started = time.time()
        os.environ["HALAB_EVENTS"] = str(self.raw / "events.jsonl")

    def verdict(self, name: str, passed: bool, detail: str, **data) -> bool:
        self.verdicts.append({"check": name, "verdict": "PASS" if passed else "FAIL", "detail": detail, **data})
        print(f"  [{'PASS' if passed else 'FAIL'}] {name}: {detail}", flush=True)
        return passed

    def note(self, name: str, detail: str, **data) -> None:
        self.verdicts.append({"check": name, "verdict": "INFO", "detail": detail, **data})
        print(f"  [INFO] {name}: {detail}", flush=True)

    def save_raw(self, name: str, data) -> None:
        path = self.raw / name
        if isinstance(data, (dict, list)):
            path.write_text(json.dumps(data, indent=1, default=str), encoding="utf-8")
        else:
            path.write_text(str(data), encoding="utf-8")

    def logs(self, services: list[str], overlays: list[Path]) -> None:
        for service in services:
            result = halab.run(["docker", "logs", "--timestamps", halab.container(service)], check=False, timeout=60)
            (self.raw / f"{service}.log").write_text(halab._redact(result.stdout + result.stderr), encoding="utf-8")

    def health(self, api_latencies: list[float], late_ticks: list[float]) -> dict:
        lat = sorted(api_latencies)
        p95 = lat[int(0.95 * (len(lat) - 1))] if lat else 0.0
        worst_late = max(late_ticks) if late_ticks else 0.0
        valid = p95 <= 1.0 and worst_late <= 1.0
        record = {"docker_api_p95_s": p95, "docker_api_max_s": lat[-1] if lat else 0.0,
                  "observer_worst_late_s": worst_late, "samples": len(lat), "valid": valid}
        self.meta["environment_health"] = record
        return record

    def finish(self) -> str:
        health = self.meta.get("environment_health", {"valid": True})
        failed = [v for v in self.verdicts if v["verdict"] == "FAIL"]
        result = "INVALID" if not health.get("valid", True) else ("FAIL" if failed else "PASS")
        self.meta.update({"finished_utc": halab.utc_iso(), "seconds": round(time.time() - self.started, 1), "result": result})
        (self.dir / "meta.json").write_text(json.dumps(self.meta, indent=2, default=str) + "\n", encoding="utf-8")
        (self.dir / "verdicts.json").write_text(json.dumps({"result": result, "verdicts": self.verdicts}, indent=2,
                                                           default=str) + "\n", encoding="utf-8")
        print(f"== {self.test}/{self.variant}/rep-{self.rep}: {result}", flush=True)
        return result


def host_facts() -> dict:
    info = halab.run(["docker", "info", "--format", "{{.NCPU}} {{.MemTotal}} {{.ServerVersion}} {{.Architecture}}"],
                     check=False).stdout.split()
    return {"docker_cpus": info[0] if info else None,
            "docker_mem_gib": round(int(info[1]) / 2**30, 1) if len(info) > 1 else None,
            "docker_version": info[2] if len(info) > 2 else None, "arch": info[3] if len(info) > 3 else None}
