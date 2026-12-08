"""Shared helpers for the Docker HA lab (deployments/docker/ha-lab).

Everything here targets one compose project (default `apexload-halab`) and
nothing else: container and network names are always derived from the project
name, and no helper accepts a bare container name from outside the lab.

Standard library only.
"""
from __future__ import annotations

import datetime as _dt
import json
import os
import subprocess
import time
import urllib.error
import urllib.request
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
LAB_DIR = REPO / "deployments" / "docker" / "ha-lab"
COMPOSE_FILE = LAB_DIR / "compose.ha-lab.yaml"
# Up to ten independent copies of the lab can run side by side so scenario
# repetitions finish sooner. Each has its own compose project, subnets and
# host ports; instance 1 is the default `apexload-halab`.
INSTANCE = int(os.environ.get("HALAB_INSTANCE", "1"))
if not 1 <= INSTANCE <= 10:
    raise SystemExit("HALAB_INSTANCE must be 1 to 10")
PROJECT = "apexload-halab" if INSTANCE == 1 else f"apexload-halab-{INSTANCE}"
NET = 230 + INSTANCE                                                      # second octet of every lab subnet (10.<NET>.x.0/24)
PORT_PREFIX = {1: "28", 2: "29", 3: "27", 4: "26", 5: "25", 6: "24", 7: "23", 8: "22", 9: "21", 10: "20"}[INSTANCE]  # host ports: 127.0.0.1:<prefix><3 digits>
STATE_DIR = Path(os.environ.get("HALAB_STATE_DIR", LAB_DIR / ".state"))
ENV_FILE = STATE_DIR / "lab.env"

CONTROLLERS = ("controller-1", "controller-2", "controller-3")
ALL_CONTROLLERS = ("controller-1", "controller-2", "controller-3", "controller-4")
GENERATORS = ("generator-1", "generator-2", "generator-3", "generator-4")
LINKS = ("pg", "redis", "gen-1", "gen-2", "gen-3", "gen-4")
PEER_LINKS = ("peer-1", "peer-2", "peer-3", "peer-4")
SLOT_LINKS = ("slot-0-a", "slot-0-b", "slot-1-a", "slot-1-b", "slot-0-only", "slot-1-only", "slot-2-only", "slot-3-only")
PROXY_PORTS = {
    "pg": 5432, "redis": 6379,
    "gen-1": 9091, "gen-2": 9092, "gen-3": 9093, "gen-4": 9094,
    "peer-1": 18081, "peer-2": 18082, "peer-3": 18083, "peer-4": 18084,
    "slot-0-a": 19001, "slot-0-b": 19002, "slot-1-a": 19011, "slot-1-b": 19012,
    "slot-0-only": 19100, "slot-1-only": 19101, "slot-2-only": 19102, "slot-3-only": 19103,
}
TOOLS_IMAGE = "apexload-halab-tools:local"


def active_controllers() -> tuple[str, ...]:
    if os.environ.get("HALAB_CONTROLLERS", "") == "4":
        return ALL_CONTROLLERS
    return CONTROLLERS


class LabError(RuntimeError):
    pass


# --- ports published on 127.0.0.1 -------------------------------------------

def port(name: str) -> int:
    """Host port for a lab endpoint: a configurable two-digit prefix plus a fixed three-digit suffix."""
    offsets = {
        "edge": 80, "edge-stats": 84,
        "controller-1": 81, "controller-2": 82, "controller-3": 83, "controller-4": 85,
        "metrics-1": 91, "metrics-2": 92, "metrics-3": 93, "metrics-4": 94,
        "target": 190, "sinks": 191,
        "generator-health-1": 291, "generator-health-2": 292, "generator-health-3": 293, "generator-health-4": 294,
        "toxiproxy-1": 471, "toxiproxy-2": 472, "toxiproxy-3": 473, "toxiproxy-4": 474,
    }
    return int(f"{PORT_PREFIX}{offsets[name]:03d}")


def controller_url(service: str) -> str:
    return f"http://127.0.0.1:{port(service)}"


def controller_index(service: str) -> int:
    if service not in ALL_CONTROLLERS:
        raise LabError(f"not a lab controller: {service!r} (expected one of {', '.join(ALL_CONTROLLERS)})")
    return ALL_CONTROLLERS.index(service) + 1


# --- time and the event journal ------------------------------------------------

def utc_iso(ts: float | None = None) -> str:
    return _dt.datetime.fromtimestamp(ts if ts is not None else time.time(), _dt.timezone.utc).isoformat(timespec="milliseconds")


def events_path() -> Path:
    return Path(os.environ.get("HALAB_EVENTS", STATE_DIR / "events.jsonl"))


def record_event(kind: str, **fields) -> dict:
    """Append one timestamped record to the lab event journal and return it."""
    now = time.time()
    event = {"t": round(now, 3), "utc": utc_iso(now), "kind": kind, **fields}
    path = events_path()
    path.parent.mkdir(parents=True, exist_ok=True)
    with open(path, "a", encoding="utf-8") as handle:
        handle.write(json.dumps(event, sort_keys=True) + "\n")
    return event


# --- docker ----------------------------------------------------------------------

def _redact(text: str) -> str:
    """Remove lab secrets from text that may end up in tracked evidence."""
    if ENV_FILE.exists():
        for line in ENV_FILE.read_text(encoding="utf-8").splitlines():
            key, sep, value = line.partition("=")
            if sep and len(value) >= 8 and ("PASSWORD" in key or "KEY" in key):
                text = text.replace(value, "<redacted>")
    peer_key = STATE_DIR / "peer.key"
    if peer_key.exists():
        token = peer_key.read_text(encoding="utf-8").strip()
        if len(token) >= 8:
            text = text.replace(token, "<redacted>")
    return text


def run(args: list[str], *, timeout: float = 60, check: bool = True, input_text: str | None = None,
        env: dict | None = None) -> subprocess.CompletedProcess:
    try:
        result = subprocess.run(args, capture_output=True, text=True, timeout=timeout, input=input_text, env=env)
    except subprocess.TimeoutExpired as exc:
        raise LabError(_redact(f"timed out after {timeout}s: {' '.join(args[:6])}")) from exc
    if check and result.returncode != 0:
        raise LabError(_redact(f"command failed ({result.returncode}): {' '.join(args[:8])}\n{result.stderr.strip()[-800:]}"))
    return result


def container(service: str) -> str:
    return f"{PROJECT}-{service}-1"


def network(name: str) -> str:
    return f"{PROJECT}_{name}"


def compose(*args: str, timeout: float = 600, check: bool = True) -> subprocess.CompletedProcess:
    base = ["docker", "compose", "-p", PROJECT, "-f", str(COMPOSE_FILE)]
    if os.environ.get("HALAB_CONTROLLERS", "") == "4" and "--profile" not in args:
        base += ["--profile", "scaleout-4"]
    if ENV_FILE.exists():
        base += ["--env-file", str(ENV_FILE)]
    env = dict(os.environ, HALAB_NET=str(NET), HALAB_PORT_PREFIX=PORT_PREFIX)
    return run(base + list(args), timeout=timeout, check=check, env=env)


def inspect(service: str) -> dict | None:
    result = run(["docker", "inspect", container(service)], check=False, timeout=20)
    if result.returncode != 0:
        return None
    data = json.loads(result.stdout)
    return data[0] if data else None


def container_state(service: str) -> dict:
    """Small, stable view of a container: status, restart count, pid, addresses."""
    info = inspect(service)
    if info is None:
        return {"exists": False}
    state = info.get("State", {})
    networks = info.get("NetworkSettings", {}).get("Networks", {})
    return {
        "exists": True,
        "status": state.get("Status"),
        "running": bool(state.get("Running")),
        "paused": bool(state.get("Paused")),
        "restart_count": info.get("RestartCount", 0),
        "started_at": state.get("StartedAt"),
        "exit_code": state.get("ExitCode"),
        "oom_killed": bool(state.get("OOMKilled")),
        "health": (state.get("Health") or {}).get("Status"),
        "addresses": {name.replace(PROJECT + "_", ""): net.get("IPAddress") for name, net in networks.items()},
    }


PSQL_IN_CONTAINER = ('PGPASSWORD="$POSTGRES_PASSWORD" PGCONNECT_TIMEOUT=3 psql -h 127.0.0.1 -U apexload -d apexload '
                     '-qAt -F "	" -v ON_ERROR_STOP=1 -c "$1"')


def psql(sql: str, *, timeout: float = 10) -> str:
    """Run SQL directly against the lab PostgreSQL (not through any proxy).

    The password is read inside the container from its own environment, so it
    never appears in a host argument list or in an error message.
    """
    result = run(["docker", "exec", container("postgres"), "sh", "-c", PSQL_IN_CONTAINER, "psql", sql], timeout=timeout)
    return result.stdout.strip()


def tools(network_name: str, *command: str, timeout: float = 30, extra: list[str] | None = None) -> subprocess.CompletedProcess:
    """Run a one-shot tools container attached to a lab network."""
    args = ["docker", "run", "--rm", "--network", network(network_name), "--label", f"com.docker.compose.project={PROJECT}"]
    return run(args + (extra or []) + [TOOLS_IMAGE, *command], timeout=timeout, check=False)


def load_env() -> dict[str, str]:
    if not ENV_FILE.exists():
        raise LabError(f"lab secrets are missing: run `scripts/ha-lab/lab.py init` first ({ENV_FILE})")
    values: dict[str, str] = {}
    for line in ENV_FILE.read_text(encoding="utf-8").splitlines():
        if line and not line.startswith("#") and "=" in line:
            key, _, value = line.partition("=")
            values[key] = value
    return values


# --- HTTP ------------------------------------------------------------------------

def http(method: str, url: str, body: dict | None = None, *, timeout: float = 5, headers: dict | None = None) -> tuple[int, dict[str, str], bytes]:
    """One HTTP call. Returns (status, headers, body); status 0 means no response."""
    data = json.dumps(body).encode() if body is not None else None
    request = urllib.request.Request(url, data=data, method=method)
    if data is not None:
        request.add_header("Content-Type", "application/json")
    for key, value in (headers or {}).items():
        request.add_header(key, value)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            return response.status, dict(response.headers.items()), response.read()
    except urllib.error.HTTPError as err:
        return err.code, dict(err.headers.items()), err.read()
    except Exception as err:  # connection refused, reset, timeout
        return 0, {"x-halab-error": type(err).__name__}, str(err).encode()


def http_json(method: str, url: str, body: dict | None = None, **kwargs) -> tuple[int, object]:
    status, _, payload = http(method, url, body, **kwargs)
    try:
        return status, json.loads(payload) if payload else None
    except ValueError:
        return status, payload.decode("utf-8", "replace")


# --- toxiproxy ---------------------------------------------------------------------

def toxiproxy_url(controller: str) -> str:
    return f"http://127.0.0.1:{port('toxiproxy-%d' % controller_index(controller))}"


def toxiproxy(controller: str, method: str, path: str, body: dict | None = None) -> tuple[int, object]:
    # toxiproxy rejects requests that look like they come from a browser.
    return http_json(method, toxiproxy_url(controller) + path, body, headers={"User-Agent": "apexload-halab"})


def expand_links(link: str) -> list[str]:
    if link == "all":
        if os.environ.get("HALAB_SCALE_OUT", "").lower() == "true":
            return list(PROXY_PORTS)
        return list(LINKS)
    if link == "all-gen":
        return [name for name in LINKS if name.startswith("gen-")]
    if link == "all-slot-gen":
        return list(SLOT_LINKS)
    if link == "all-peer":
        return list(PEER_LINKS)
    if link not in PROXY_PORTS:
        raise LabError(f"unknown link {link!r}; expected one of {', '.join(PROXY_PORTS)}, all-gen, all-slot-gen, all-peer, all")
    return [link]


def proxy_state(controller: str) -> dict[str, dict]:
    status, proxies = toxiproxy(controller, "GET", "/proxies")
    if status != 200 or not isinstance(proxies, dict):
        raise LabError(f"toxiproxy for {controller} is not answering (HTTP {status})")
    return {
        name: {"enabled": proxy.get("enabled"), "toxics": [f"{t['name']}:{t['type']}" for t in proxy.get("toxics", [])]}
        for name, proxy in proxies.items()
    }
