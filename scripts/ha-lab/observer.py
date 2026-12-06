#!/usr/bin/env python3
"""Once-a-second observer for the Docker HA lab.

It writes one JSON line per second to a timeline file. Wherever possible a
field is measured from outside the controllers, so the timeline can serve as an
independent oracle:

  lease        the execution lease row, read straight from PostgreSQL once a
               second over one long-lived psql session (owner, generation,
               seconds to expiry by the database clock)
  controllers  per controller: liveness, readiness, execution-readiness
               (leader / recovering), and the status of a harmless
               execution-write probe (503 expected from every non-leader)
  containers   Docker's view: running, paused, restart count, exit code
  generators   the durable epoch file each generator keeps (generation, owner,
               fence flag), streamed from its state volume
  edge         which controller the leader-only route reaches right now
  target       requests received in each closed second, per generator address
  tests        the watched run as each controller reports it
  metrics      selected Prometheus series from every controller (every 5 s)

Every source is polled by its own thread and the writer copies the latest
value of each into the record on a fixed one-second beat, so a paused or
partitioned controller slows only its own polls, never the timeline. Each value
carries the time its poll started (`*_at`, or `at`), because values in one
record are not simultaneous. A poll that got no answer is recorded as status 0.

Usage: observer.py --out timeline.jsonl [--test-id ID | --test-id-file PATH] [--duration S]
"""
from __future__ import annotations

import argparse
import json
import os
import re
import signal
import subprocess
import threading
import time
from pathlib import Path

import halab

# A start request for a run that does not exist: the admitted leader answers
# 400 (it looks the run up and fails), every other replica must refuse with 503
# before looking anything up.
WRITE_PROBE_ID = "00000000-0000-4000-8000-0000000a1ab0"
METRIC_PATTERN = re.compile(r"^(apexload_[a-z0-9_]*(demand|leader|lease|fleet|keda|autoscaling)[a-z0-9_]*)(\{[^}]*\})? (\S+)$")
LAB_SERVICES = (
    list(halab.active_controllers()) + list(halab.GENERATORS)
    + ["postgres", "redis", "edge", "target", "sinks", "toxiproxy-1", "toxiproxy-2", "toxiproxy-3"]
    + (["toxiproxy-4"] if "controller-4" in halab.active_controllers() else [])
)
LEASE_SQL = (
    "SELECT 'L', owner_id, generation, extract(epoch from expires_at), extract(epoch from updated_at), "
    "extract(epoch from acquired_at), extract(epoch from clock_timestamp()) "
    "FROM scheduler_leases WHERE name='controller-execution-leader' "
    "UNION ALL SELECT 'N', '', 0, 0, 0, 0, extract(epoch from clock_timestamp()) "
    "WHERE NOT EXISTS (SELECT 1 FROM scheduler_leases WHERE name='controller-execution-leader')"
)
SCALEOUT_SQL = (
    "SELECT 'S', json_build_object("
    "'slot_leases', COALESCE((SELECT json_agg(json_build_object("
    "'name', name, "
    "'slot', CASE WHEN name = 'controller-execution-leader' THEN 0 ELSE split_part(name, '-', 4)::int END, "
    "'owner', owner_id, "
    "'owner_id', owner_id, "
    "'holder', split_part(owner_id, '/', 1), "
    "'generation', generation, "
    "'expires_in', round((extract(epoch from expires_at - clock_timestamp()))::numeric, 3), "
    "'renewed_ago', round((extract(epoch from clock_timestamp() - updated_at))::numeric, 3)"
    ") ORDER BY name) FROM scheduler_leases WHERE name = 'controller-execution-leader' OR name LIKE 'controller-execution-slot-%'), '[]'::json), "
    "'instances', COALESCE((SELECT json_agg(json_build_object("
    "'id', id, 'slot', execution_slot, 'state', state, 'load_score_milli', load_score_milli, "
    "'wrapping_key_status', wrapping_key_status"
    ") ORDER BY id) FROM controller_instances WHERE expires_at > clock_timestamp()), '[]'::json), "
    "'scale_state', (SELECT json_build_object("
    "'desired_slots', desired_slots, 'draining_slots', draining_slots_json, "
    "'manual_drain_slots', manual_drain_slots_json, 'retired_slots', retired_slots_json, "
    "'retiring_instance_id', retiring_instance_id, 'held_desired_replicas', held_desired_replicas"
    ") FROM controller_scale_state WHERE id = 1), "
    "'quota_reservations', (SELECT count(*) FROM test_quota_reservations), "
    "'tests', COALESCE((SELECT json_agg(json_build_object("
    "'id', id, 'status', status, 'slot', execution_slot, 'placement_state', placement_state, "
    "'grant_slot', grant_slot, 'execution_generation', execution_generation"
    ") ORDER BY id) FROM tests WHERE status NOT IN ('COMPLETE','COMPLETED','FAILED','ABORTED','STOPPED','CANCELLED')), '[]'::json), "
    "'db_now', extract(epoch from clock_timestamp())"
    ")::text"
)


class Stream:
    """Latest line of a long-lived command's output.

    Starting one `docker exec` per sample overloads the Docker API once several
    lab instances run side by side. A stream keeps a single exec open instead
    and restarts it when the far side goes away; while it is away the latest
    line goes stale, which is itself the signal that the container is down or
    frozen.
    """

    def __init__(self, args: list[str], stdin_text: str = "", accept=lambda line: bool(line.strip())) -> None:
        self.args = args
        self.stdin_text = stdin_text
        self.accept = accept
        self.latest = ""
        self.received = 0.0
        self.stopped = threading.Event()
        self.process: subprocess.Popen | None = None
        threading.Thread(target=self._loop, daemon=True).start()

    def _loop(self) -> None:
        while not self.stopped.is_set():
            try:
                self.process = subprocess.Popen(self.args, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                                stderr=subprocess.DEVNULL, text=True)
                if self.stdin_text:
                    self.process.stdin.write(self.stdin_text)
                    self.process.stdin.flush()
                # End of input: when the command inside stops (a query error ends \watch),
                # the process exits and the stream restarts instead of waiting for ever.
                self.process.stdin.close()
                for line in self.process.stdout:
                    if self.accept(line):
                        self.latest, self.received = line.rstrip("\n"), time.time()
                self.process.wait()
            except OSError:
                pass
            self.stopped.wait(1.0)

    def read(self, max_age: float) -> tuple[str, float] | None:
        """(latest line, when it arrived), or None when nothing arrived within max_age seconds."""
        if self.latest and time.time() - self.received <= max_age:
            return self.latest, self.received
        return None

    def stop(self) -> None:
        self.stopped.set()
        if self.process is not None and self.process.poll() is None:
            self.process.kill()


class Poller:
    """Calls fn on its own thread every `interval` seconds and keeps the latest result."""

    def __init__(self, fn, interval: float = 1.0) -> None:
        self.fn = fn
        self.interval = interval
        self.latest: dict | None = None
        self.stopped = threading.Event()
        threading.Thread(target=self._loop, daemon=True).start()

    def _loop(self) -> None:
        while not self.stopped.is_set():
            started = time.time()
            try:
                value = self.fn()
            except Exception as err:  # a failed poll is data, not a crash
                value = {"error": f"{type(err).__name__}: {str(err)[:160]}"}
            value["at"] = round(started, 3)
            self.latest = value
            self.stopped.wait(max(0.0, self.interval - (time.time() - started)))

    def read(self) -> dict:
        return dict(self.latest) if self.latest is not None else {"error": "no poll has finished yet"}

    def stop(self) -> None:
        self.stopped.set()


def lease_stream() -> Stream:
    # The password stays inside the container: the shell there reads it from the
    # container's own environment, so it never appears in a host argument list.
    return Stream(
        ["docker", "exec", "-i", halab.container("postgres"), "sh", "-c",
         'PGPASSWORD="$POSTGRES_PASSWORD" PGCONNECT_TIMEOUT=3 psql -h 127.0.0.1 -U apexload -d apexload -qAt -F "\t"'],
        stdin_text=LEASE_SQL + " \\watch 1\n",
        accept=lambda line: line.startswith(("L\t", "N\t")),
    )


def generator_stream(service: str) -> Stream:
    return Stream(["docker", "exec", halab.container(service), "sh", "-c",
                   "while :; do cat /data/state/*.execution-epoch.json 2>/dev/null; echo; sleep 1; done"],
                  accept=lambda line: line.lstrip().startswith("{"))


def scaleout_stream() -> Stream:
    return Stream(
        ["docker", "exec", "-i", halab.container("postgres"), "sh", "-c",
         'PGPASSWORD="$POSTGRES_PASSWORD" PGCONNECT_TIMEOUT=3 psql -h 127.0.0.1 -U apexload -d apexload -qAt -F "\t"'],
        stdin_text=SCALEOUT_SQL + " \\watch 1\n",
        accept=lambda line: line.startswith("S\t"),
    )


def read_scaleout(stream: Stream | None) -> dict | None:
    if stream is None:
        return None
    got = stream.read(max_age=3.5)
    if got is None:
        return {"error": "no scaleout snapshot read from PostgreSQL in the last 3.5 s"}
    line, received = got
    try:
        _, raw_json = line.split("\t", 1)
        data = json.loads(raw_json)
    except ValueError:
        return {"error": "unparseable scaleout snapshot"}
    data["at"] = round(received, 3)
    return data


def read_lease(stream: Stream) -> dict:
    """The execution lease row as PostgreSQL has it (read directly, not through a proxy)."""
    got = stream.read(max_age=3.0)
    if got is None:
        return {"error": "no lease row read from PostgreSQL in the last 3 s"}
    line, received = got
    try:
        kind, owner, generation, expires, updated, acquired, now = line.split("\t")
        float(now), int(generation), float(expires), float(updated), float(acquired)
    except ValueError:
        return {"error": "unparseable lease row"}
    base = {"at": round(received, 3), "db_now": float(now), "clock_offset": round(float(now) - received, 3)}
    if kind == "N":
        return {"present": False, **base}
    return {
        "present": True, "owner": owner, "holder": owner.split("/", 1)[0], "generation": int(generation),
        "expires_in": round(float(expires) - float(now), 3), "renewed_ago": round(float(now) - float(updated), 3),
        "acquired_at": float(acquired), "updated_at": float(updated), **base,
    }


def read_generator(stream: Stream) -> dict:
    """The generator's durable epoch file (generation, lease owner, fence flag)."""
    got = stream.read(max_age=3.5)
    if got is None:
        return {"error": "epoch file not read in the last 3.5 s (generator down, frozen or not started)"}
    line, received = got
    try:
        state = json.loads(line)
    except ValueError:
        return {"error": "unparseable epoch file"}
    owner = state.get("lease_owner_id", "")
    return {"generation": state.get("generation"), "owner": owner, "holder": owner.split("/", 1)[0],
            "fence_armed": state.get("run_supervision_fence_armed"), "at": round(received, 3)}


def poll_status(url: str, timeout: float, method: str = "GET", body: dict | None = None):
    def poll() -> dict:
        status, _, _ = halab.http(method, url, body, timeout=timeout)
        return {"status": status}
    return poll


def poll_readiness(base: str):
    def poll() -> dict:
        status, body = halab.http_json("GET", base + "/api/v1/system/readiness", timeout=3.2)
        out: dict = {"status": status}
        if isinstance(body, dict):
            out["not_ready_checks"] = [c.get("name") for c in body.get("checks", []) if c.get("status") == "not_ready"]
        return out
    return poll


def poll_execution(base: str):
    def poll() -> dict:
        status, body = halab.http_json("GET", base + "/api/v1/system/execution-readiness", timeout=1.5)
        out: dict = {"status": status}
        if isinstance(body, dict):
            out.update(leader=bool(body.get("execution_leader")), recovering=bool(body.get("recovering")),
                       recovery_failed_attempts=body.get("recovery_failed_attempts", 0))
        return out
    return poll


def poll_containers() -> dict:
    names = [halab.container(s) for s in LAB_SERVICES]
    started = time.time()
    result = halab.run(["docker", "inspect", "--format",
                        "{{.Name}}\t{{.State.Status}}\t{{.State.Paused}}\t{{.RestartCount}}\t{{.State.ExitCode}}\t{{.State.StartedAt}}",
                        *names], check=False, timeout=5)
    out: dict = {}
    for line in result.stdout.splitlines():
        name, status, paused, restarts, exit_code, started_at = line.split("\t")
        service = name.strip("/")[len(halab.PROJECT) + 1:-2]
        out[service] = {"status": status, "paused": paused == "true", "restarts": int(restarts),
                        "exit_code": int(exit_code), "started_at": started_at}
    # How long one plain Docker API call took: the observer's own health signal.
    out["_docker_seconds"] = round(time.time() - started, 3)
    return out


def poll_edge() -> dict:
    status, headers, _ = halab.http("GET", f"http://127.0.0.1:{halab.port('edge')}/api/v1/system/execution-readiness", timeout=1.5)
    lowered = {k.lower(): v for k, v in headers.items()}
    return {"status": status, "served_by": lowered.get("x-halab-served-by")}


def poll_test(service: str, test_id_source):
    def poll() -> dict:
        test_id = test_id_source()
        if not test_id:
            return {"http": None}
        status, body = halab.http_json("GET", f"{halab.controller_url(service)}/api/v1/tests/{test_id}", timeout=1.5)
        if status != 200 or not isinstance(body, dict):
            return {"http": status}
        live = body.get("live_metrics") or {}
        return {
            "http": status, "status": body.get("status"), "error": body.get("error") or "",
            "continuity": body.get("continuity"), "active_vusers": live.get("active_vusers"),
            "run_total_requests": live.get("run_total_requests"),
            "live_timestamp": live.get("timestamp"), "observation_state": live.get("observation_state"),
        }
    return poll


def poll_metrics(service: str):
    index = halab.controller_index(service)

    def poll() -> dict:
        status, _, body = halab.http("GET", f"http://127.0.0.1:{halab.port('metrics-%d' % index)}/metrics", timeout=2)
        if status != 200:
            return {"http": status}
        series = {}
        for line in body.decode("utf-8", "replace").splitlines():
            match = METRIC_PATTERN.match(line)
            if match:
                series[match.group(1) + (match.group(3) or "")] = match.group(4)
        return {"http": 200, "series": series}
    return poll


class TargetReader:
    """Reads closed seconds from the target; each second is handed to the timeline exactly once."""

    def __init__(self) -> None:
        self.next_second = int(time.time())
        self.pending: dict[str, dict] = {}
        self.clock_offset: float | None = None
        self.lock = threading.Lock()

    def poll(self) -> dict:
        asked = time.time()
        status, body = halab.http_json("GET", f"http://127.0.0.1:{halab.port('target')}/__stats?since={self.next_second}", timeout=1.5)
        if status != 200 or not isinstance(body, dict):
            return {"http": status}
        with self.lock:
            self.clock_offset = round(float(body["now"]) - (asked + time.time()) / 2, 3)
            current = int(body["now"])
            for second in range(self.next_second, current):
                self.pending[str(second)] = body["seconds"].get(str(second), {})
            self.next_second = max(self.next_second, current)
        return {"http": 200}

    def drain(self, latest: dict) -> dict:
        with self.lock:
            closed, self.pending = self.pending, {}
            return {"http": latest.get("http"), "closed": closed, "clock_offset": self.clock_offset}


def observe(out: Path, test_id_source, duration: float, stop: threading.Event) -> None:
    out.parent.mkdir(parents=True, exist_ok=True)
    lease = lease_stream()
    scaleout_enabled = os.environ.get("HALAB_SCALE_OUT", "").lower() == "true"
    so_stream = scaleout_stream() if scaleout_enabled else None
    generators = {name: generator_stream(name) for name in halab.GENERATORS}
    target = TargetReader()
    pollers: dict[str, Poller] = {"containers": Poller(poll_containers), "edge": Poller(poll_edge), "target": Poller(target.poll)}
    for name in halab.active_controllers():
        base = halab.controller_url(name)
        # Same timeout as the Kubernetes livenessProbe (timeoutSeconds: 3).
        pollers[f"{name}.health"] = Poller(poll_status(base + "/api/v1/system/health", 3.0))
        pollers[f"{name}.readiness"] = Poller(poll_readiness(base))
        pollers[f"{name}.execution"] = Poller(poll_execution(base))
        pollers[f"{name}.write_probe"] = Poller(poll_status(f"{base}/api/v1/tests/{WRITE_PROBE_ID}/start", 1.5, "POST", {}))
        if scaleout_enabled:
            pollers[f"{name}.internal_probe"] = Poller(poll_status(f"{base}/internal/v1/commands/ping", 1.5, "POST", {}))
        pollers[f"{name}.test"] = Poller(poll_test(name, test_id_source))
        pollers[f"{name}.metrics"] = Poller(poll_metrics(name), interval=5.0)
    started = time.time()
    tick = 0
    with open(out, "a", encoding="utf-8") as handle:
        while not stop.is_set() and (duration <= 0 or time.time() - started < duration):
            now = time.time()
            record: dict = {"t": round(now, 3), "utc": halab.utc_iso(now), "test_id": test_id_source() or None,
                            "lease": read_lease(lease),
                            "generators": {name: read_generator(stream) for name, stream in generators.items()},
                            "containers": pollers["containers"].read(), "edge": pollers["edge"].read(),
                            "target": target.drain(pollers["target"].read()), "controllers": {}, "tests": {}}
            if so_stream is not None:
                record["scaleout"] = read_scaleout(so_stream)
            for name in halab.active_controllers():
                health, ready = pollers[f"{name}.health"].read(), pollers[f"{name}.readiness"].read()
                execution, probe = pollers[f"{name}.execution"].read(), pollers[f"{name}.write_probe"].read()
                ctrl_rec = {
                    "health": health.get("status"), "health_at": health.get("at"),
                    "readiness": ready.get("status"), "readiness_at": ready.get("at"),
                    "not_ready_checks": ready.get("not_ready_checks", []),
                    "execution": execution.get("status"), "execution_at": execution.get("at"),
                    "leader": execution.get("leader"), "recovering": execution.get("recovering"),
                    "recovery_failed_attempts": execution.get("recovery_failed_attempts"),
                    "write_probe": probe.get("status"), "write_probe_at": probe.get("at"),
                }
                if scaleout_enabled:
                    int_probe = pollers[f"{name}.internal_probe"].read()
                    ctrl_rec["internal_probe"] = int_probe.get("status")
                    ctrl_rec["internal_probe_at"] = int_probe.get("at")
                record["controllers"][name] = ctrl_rec
                view = pollers[f"{name}.test"].read()
                if view.get("http") is not None:
                    record["tests"][name] = view
                if tick % 5 == 0:
                    record.setdefault("metrics", {})[name] = pollers[f"{name}.metrics"].read()
            handle.write(json.dumps(record, sort_keys=True) + "\n")
            handle.flush()
            tick += 1
            stop.wait(max(0.0, started + tick - time.time()))
    for poller in pollers.values():
        poller.stop()
    for stream in (lease, *generators.values()):
        stream.stop()
    if so_stream is not None:
        so_stream.stop()


def main() -> None:
    parser = argparse.ArgumentParser(description="Once-a-second observer for the Docker HA lab.")
    parser.add_argument("--out", required=True)
    parser.add_argument("--test-id", default="")
    parser.add_argument("--test-id-file", default="", help="file whose content names the run to watch (may appear later)")
    parser.add_argument("--duration", type=float, default=0, help="stop after this many seconds (0 = until SIGTERM)")
    args = parser.parse_args()

    def test_id() -> str:
        if args.test_id:
            return args.test_id
        if args.test_id_file:
            try:
                return Path(args.test_id_file).read_text(encoding="utf-8").strip()
            except OSError:
                return ""
        return ""

    stop = threading.Event()
    for sig in (signal.SIGTERM, signal.SIGINT):
        signal.signal(sig, lambda *_: stop.set())
    observe(Path(args.out), test_id, args.duration, stop)


if __name__ == "__main__":
    main()
