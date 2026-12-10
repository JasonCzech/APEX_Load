#!/usr/bin/env python3
"""Once-a-second non-blocking telemetry & health sampler for the multi-run audit.

Captures Docker stats, timed Docker API latency, PostgreSQL lease & lock-wait
activity (via one persistent psql stream), Redis INFO (via one persistent stream),
controller Prometheus metrics, both HA replicas' run views, and apexfault-target
snapshots, writing 1 Hz JSON lines to `--out` and an ENV PASS/INVALID verdict
summary to `--verdict-out`.

Standard library only; no per-second `docker exec` spawns.
"""
from __future__ import annotations

import argparse
import json
import os
import re
import signal
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

DIRECT = urllib.request.build_opener(urllib.request.ProxyHandler({}))

LEASE_AND_PG_SQL = (
    "SELECT json_build_object("
    "'ts', extract(epoch from clock_timestamp()),"
    "'lease', COALESCE((SELECT json_build_object('owner', owner_id, 'gen', generation, "
    "'expires_in', round((extract(epoch from expires_at) - extract(epoch from clock_timestamp()))::numeric, 3), "
    "'renewed_ago', round((extract(epoch from clock_timestamp()) - extract(epoch from updated_at))::numeric, 3)) "
    "FROM scheduler_leases WHERE name='controller-execution-leader' LIMIT 1), '{}'::json),"
    "'activity', (SELECT json_build_object("
    "'total', count(*),"
    "'active', count(*) FILTER (WHERE state = 'active'),"
    "'idle_in_tx', count(*) FILTER (WHERE state LIKE 'idle in transaction%'),"
    "'lock_waits', count(*) FILTER (WHERE wait_event_type = 'Lock'),"
    "'lwlock_waits', count(*) FILTER (WHERE wait_event_type = 'LWLock'),"
    "'io_waits', count(*) FILTER (WHERE wait_event_type = 'IO')"
    ") FROM pg_stat_activity WHERE datname = 'apexload'),"
    "'db', (SELECT json_build_object("
    "'xact_commit', xact_commit, 'xact_rollback', xact_rollback, "
    "'tup_inserted', tup_inserted, 'tup_updated', tup_updated, "
    "'blks_read', blks_read, 'blks_hit', blks_hit"
    ") FROM pg_stat_database WHERE datname = 'apexload')"
    ")::text;\n\\watch 1\n"
)

PROM_WANTED_PREFIXES = (
    "apexload_",
    "go_goroutines",
    "go_memstats_alloc_bytes",
    "go_memstats_heap_inuse_bytes",
    "process_cpu_seconds_total",
    "process_resident_memory_bytes",
)


def parse_size_bytes(raw: str) -> float | None:
    m = re.match(r"^\s*([0-9]+(?:\.[0-9]+)?)\s*([KMGTP]?i?B)\s*$", raw.strip(), re.I)
    if not m:
        return None
    val = float(m.group(1))
    unit = m.group(2).upper()
    mult = {
        "B": 1, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12,
        "KIB": 1024, "MIB": 1024**2, "GIB": 1024**3, "TIB": 1024**4,
    }.get(unit)
    return val * mult if mult else None


def parse_kv_arg(raw: str) -> dict[str, str]:
    out: dict[str, str] = {}
    for item in (raw or "").split(","):
        item = item.strip()
        if not item or "=" not in item:
            continue
        k, v = item.split("=", 1)
        out[k.strip()] = v.strip()
    return out


class Stream:
    """Keeps one long-lived subprocess running and retains its latest output line."""

    def __init__(self, args: list[str], stdin_text: str = "", env: dict[str, str] | None = None,
                 on_line=None) -> None:
        self.args = args
        self.stdin_text = stdin_text
        self.env = env
        self.on_line = on_line
        self.latest = ""
        self.received = 0.0
        self.lock = threading.Lock()
        self.stopped = threading.Event()
        self.process: subprocess.Popen | None = None
        threading.Thread(target=self._loop, daemon=True).start()

    def _loop(self) -> None:
        while not self.stopped.is_set():
            try:
                proc_env = None
                if self.env:
                    proc_env = dict(os.environ)
                    proc_env.update(self.env)
                self.process = subprocess.Popen(
                    self.args,
                    stdin=subprocess.PIPE,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.DEVNULL,
                    text=True,
                    env=proc_env,
                )
                if self.stdin_text and self.process.stdin:
                    self.process.stdin.write(self.stdin_text)
                    self.process.stdin.flush()
                if self.process.stdin:
                    self.process.stdin.close()
                if self.process.stdout:
                    for line in self.process.stdout:
                        s = line.strip()
                        if not s:
                            continue
                        now = time.time()
                        with self.lock:
                            self.latest = s
                            self.received = now
                        if self.on_line is not None:
                            self.on_line(s, now)
                self.process.wait()
            except OSError:
                pass
            self.stopped.wait(1.0)

    def read(self, max_age: float = 5.0) -> tuple[str, float] | None:
        with self.lock:
            if not self.latest or (time.time() - self.received) > max_age:
                return None
            return self.latest, self.received

    def close(self) -> None:
        self.stopped.set()
        if self.process is not None and self.process.poll() is None:
            try:
                self.process.terminate()
            except OSError:
                pass


def parse_prometheus_text(text: str) -> dict[str, float]:
    metrics: dict[str, float] = {}
    for line in text.splitlines():
        if not line or line.startswith("#"):
            continue
        if not line.startswith(PROM_WANTED_PREFIXES):
            continue
        parts = line.rsplit(" ", 1)
        if len(parts) != 2:
            continue
        name_labels, val_str = parts
        try:
            val = float(val_str)
        except ValueError:
            continue
        metrics[name_labels] = val
    return metrics


def http_get_json(url: str, headers: dict[str, str] | None = None, timeout: float = 2.0) -> tuple[int, dict | None]:
    req = urllib.request.Request(url, headers=headers or {})
    try:
        with DIRECT.open(req, timeout=timeout) as resp:
            raw = resp.read(2 << 20)
            return resp.status, json.loads(raw)
    except urllib.error.HTTPError as err:
        try:
            body = json.loads(err.read(65536))
        except Exception:
            body = None
        return err.code, body
    except Exception:
        return 0, None


def http_get_text(url: str, timeout: float = 2.0) -> tuple[int, str]:
    req = urllib.request.Request(url)
    try:
        with DIRECT.open(req, timeout=timeout) as resp:
            return resp.status, resp.read(4 << 20).decode("utf-8", errors="replace")
    except urllib.error.HTTPError as err:
        return err.code, ""
    except Exception:
        return 0, ""


class AuditSampler:
    def __init__(self, args: argparse.Namespace) -> None:
        self.args = args
        self.project = args.project
        self.controllers = parse_kv_arg(args.controllers)
        self.metrics_urls = parse_kv_arg(args.metrics)
        self.stopped = threading.Event()
        self.lock = threading.Lock()

        self.docker_containers: dict[str, dict] = {}
        self.docker_at = 0.0
        self.docker_seconds = 0.0
        self.docker_stats: dict[str, dict] = {}
        self.docker_stats_at = 0.0
        self.controller_state: dict[str, dict] = {}
        self.metrics_state: dict[str, dict] = {}
        self.replica_runs: dict[str, dict] = {}
        self.target_snapshots: dict[str, dict] = {}

        self.pg_stream: Stream | None = None
        self.redis_stream: Stream | None = None
        self.stats_stream: Stream | None = None
        self._start_streams()

    def _service_from_cname(self, cname: str) -> str:
        prefix = self.project + "-"
        if cname.startswith(prefix):
            rest = cname[len(prefix):]
            if "-" in rest:
                return rest.rsplit("-", 1)[0]
            return rest
        return cname

    def _container_name(self, service: str) -> str:
        res = subprocess.run(
            ["docker", "ps", "-q",
             "--filter", f"label=com.docker.compose.project={self.project}",
             "--filter", f"label=com.docker.compose.service={service}"],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, timeout=10,
        )
        lines = [line.strip() for line in (res.stdout or "").splitlines() if line.strip()]
        return lines[0] if lines else ""

    def _start_streams(self) -> None:
        ansi_re = re.compile(r"\x1b\[[0-9;?]*[A-Za-z]")
        decoder = json.JSONDecoder()

        def on_stat(line: str, now: float) -> None:
            clean = ansi_re.sub("", line).strip()
            if "{" not in clean:
                return
            rows: list[dict] = []
            idx = clean.find("{")
            while idx != -1 and idx < len(clean):
                try:
                    obj, end = decoder.raw_decode(clean, idx)
                    if isinstance(obj, dict):
                        rows.append(obj)
                    idx = clean.find("{", end)
                except ValueError:
                    idx = clean.find("{", idx + 1)
            for row in rows:
                cname = str(row.get("Name") or "")
                if not cname.startswith(self.project + "-"):
                    continue
                svc = self._service_from_cname(cname)
                cpu_str = str(row.get("CPUPerc") or "0%").rstrip("%")
                mem_pct_str = str(row.get("MemPerc") or "0%").rstrip("%")
                mem_used_str = str(row.get("MemUsage") or "").split("/", 1)[0].strip()
                try:
                    cpu_pct = float(cpu_str)
                except ValueError:
                    cpu_pct = 0.0
                try:
                    mem_pct = float(mem_pct_str)
                except ValueError:
                    mem_pct = 0.0
                with self.lock:
                    self.docker_stats[svc] = {
                        "cpu_pct": cpu_pct,
                        "mem_pct": mem_pct,
                        "mem_bytes": parse_size_bytes(mem_used_str),
                        "pids": row.get("PIDs"),
                        "net_io": row.get("NetIO"),
                        "block_io": row.get("BlockIO"),
                    }
                    self.docker_stats_at = now

        self.stats_stream = Stream(
            ["docker", "stats", "--no-trunc", "--format", "{{json .}}"],
            on_line=on_stat,
        )

        tools_cid = self._container_name("audit-tools") or self._container_name("postgres")
        if tools_cid and self.args.pg_password:
            self.pg_stream = Stream(
                ["docker", "exec", "-i", "-e", f"PGPASSWORD={self.args.pg_password}",
                 tools_cid, "psql", "--no-psqlrc", "-h", "postgres", "-U", "apexload",
                 "-d", "apexload", "-At"],
                stdin_text=LEASE_AND_PG_SQL,
            )

        redis_cid = self._container_name("redis")
        if redis_cid and self.args.redis_password:
            cmd = (
                'while true; do '
                'redis-cli -h 127.0.0.1 --no-auth-warning -a "$REDIS_PASSWORD" INFO stats clients memory '
                '| tr -d "\\r" | awk -F: \'/^(instantaneous_ops_per_sec|connected_clients|used_memory|pubsub_channels|rejected_connections|total_commands_processed):/{printf "%s=%s;",$1,$2} END{print ""}\'; '
                'sleep 1; done'
            )
            self.redis_stream = Stream(
                ["docker", "exec", "-i", "-e", f"REDIS_PASSWORD={self.args.redis_password}",
                 redis_cid, "sh", "-ec", cmd],
            )

    def _watched_test_ids(self) -> list[str]:
        if not self.args.test_ids_file:
            return []
        path = Path(self.args.test_ids_file)
        if not path.exists():
            return []
        try:
            raw = path.read_text(encoding="utf-8").strip()
            if not raw:
                return []
            if raw.startswith("["):
                items = json.loads(raw)
                return [str(x).strip() for x in items if str(x).strip()]
            return [line.strip() for line in raw.splitlines() if line.strip()]
        except Exception:
            return []

    def _poll_docker(self) -> None:
        while not self.stopped.is_set():
            t0 = time.time()
            try:
                res = subprocess.run(
                    ["docker", "ps", "-a",
                     "--filter", f"label=com.docker.compose.project={self.project}",
                     "--format", "{{json .}}"],
                    stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, timeout=15,
                )
                elapsed = round(time.time() - t0, 4)
                parsed: dict[str, dict] = {}
                for line in (res.stdout or "").splitlines():
                    if not line.strip():
                        continue
                    try:
                        obj = json.loads(line)
                    except ValueError:
                        continue
                    svc = self._service_from_cname(str(obj.get("Names") or ""))
                    parsed[svc] = {
                        "state": obj.get("State"),
                        "status": obj.get("Status"),
                    }
                with self.lock:
                    self.docker_containers = parsed
                    self.docker_at = t0
                    self.docker_seconds = elapsed
            except Exception:
                pass
            self.stopped.wait(1.0)

    def _refresh_controller_port(self, name: str, container_port: int) -> str | None:
        cid = self._container_name(name)
        if not cid:
            return None
        try:
            res = subprocess.run(
                ["docker", "port", cid, f"{container_port}/tcp"],
                stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, timeout=5,
            )
            m = re.search(r":(\d+)\s*$", (res.stdout or "").strip())
            if m:
                return m.group(1)
        except Exception:
            pass
        return None

    def _poll_controllers(self) -> None:
        headers = {}
        if self.args.proxy_secret and self.args.admin_subject:
            headers = {
                "X-Auth-Request-User": self.args.admin_subject,
                "X-APEXLoad-Proxy-Secret": self.args.proxy_secret,
            }
        while not self.stopped.is_set():
            cstate: dict[str, dict] = {}
            mstate: dict[str, dict] = {}
            for name, base in list(self.controllers.items()):
                at = time.time()
                ex_status, ex_body = http_get_json(f"{base}/api/v1/system/execution-readiness", timeout=2.0)
                if ex_status == 0:
                    new_port = self._refresh_controller_port(name, 8080)
                    if new_port:
                        base = f"http://127.0.0.1:{new_port}"
                        self.controllers[name] = base
                        ex_status, ex_body = http_get_json(f"{base}/api/v1/system/execution-readiness", timeout=2.0)
                h_status, _ = http_get_json(f"{base}/api/v1/system/health", timeout=2.0)
                entry = {
                    "at": round(at, 3),
                    "health": h_status,
                    "execution": ex_status,
                }
                if isinstance(ex_body, dict):
                    entry["leader"] = ex_body.get("execution_leader")
                    entry["generation"] = ex_body.get("lease_generation")
                    entry["recovering"] = ex_body.get("recovering")
                cstate[name] = entry

            for name, murl in list(self.metrics_urls.items()):
                st, text = http_get_text(murl, timeout=2.0)
                if st == 0:
                    new_port = self._refresh_controller_port(name, 9091)
                    if new_port:
                        murl = f"http://127.0.0.1:{new_port}/metrics"
                        self.metrics_urls[name] = murl
                        st, text = http_get_text(murl, timeout=2.0)
                if st == 200:
                    mstate[name] = parse_prometheus_text(text)

            test_ids = self._watched_test_ids()
            rviews: dict[str, dict] = {}
            tsnaps: dict[str, dict] = {}
            for tid in test_ids[:32]:
                per_ctrl: dict[str, dict] = {}
                for name, base in self.controllers.items():
                    st, body = http_get_json(f"{base}/api/v1/tests/{tid}", headers=headers, timeout=2.0)
                    if isinstance(body, dict):
                        live = body.get("live_metrics") if isinstance(body.get("live_metrics"), dict) else {}
                        per_ctrl[name] = {
                            "http": st,
                            "status": body.get("status"),
                            "total_requests": live.get("total_requests"),
                            "active_vusers": live.get("active_vusers"),
                            "ts": live.get("timestamp"),
                        }
                    else:
                        per_ctrl[name] = {"http": st}
                rviews[tid] = per_ctrl
                if self.args.target_url and self.args.target_observer_token:
                    th = {
                        "Authorization": f"Bearer {self.args.target_observer_token}",
                        "X-Apexload-Fault-Test": tid,
                    }
                    st, snap = http_get_json(f"{self.args.target_url.rstrip('/')}/snapshot", headers=th, timeout=2.0)
                    if st == 200 and isinstance(snap, dict):
                        tsnaps[tid] = {
                            "target_requests": snap.get("target_requests"),
                            "aborted_requests": snap.get("aborted_requests", 0),
                            "service_time": snap.get("service_time"),
                        }

            with self.lock:
                self.controller_state = cstate
                self.metrics_state = mstate
                self.replica_runs = rviews
                self.target_snapshots = tsnaps
            self.stopped.wait(1.0)

    def _parse_redis(self, line: str) -> dict:
        out: dict[str, float | int] = {}
        for part in line.split(";"):
            if "=" not in part:
                continue
            k, v = part.split("=", 1)
            try:
                out[k] = float(v) if "." in v else int(v)
            except ValueError:
                pass
        return out

    def sample(self) -> dict:
        now = time.time()
        with self.lock:
            containers = dict(self.docker_containers)
            docker_at = self.docker_at
            docker_seconds = self.docker_seconds
            stats = dict(self.docker_stats)
            stats_at = self.docker_stats_at
            controllers = dict(self.controller_state)
            metrics = dict(self.metrics_state)
            runs = dict(self.replica_runs)
            targets = dict(self.target_snapshots)

        pg_data: dict = {}
        if self.pg_stream is not None:
            pg_raw = self.pg_stream.read(max_age=5.0)
            if pg_raw:
                try:
                    pg_data = json.loads(pg_raw[0])
                    pg_data["at"] = round(pg_raw[1], 3)
                except ValueError:
                    pg_data = {"parse_error": True}

        redis_data: dict = {}
        if self.redis_stream is not None:
            r_raw = self.redis_stream.read(max_age=5.0)
            if r_raw:
                redis_data = self._parse_redis(r_raw[0])
                redis_data["at"] = round(r_raw[1], 3)

        total_cpu_pct = round(sum(float(v.get("cpu_pct") or 0.0) for v in stats.values()), 2)
        return {
            "t": round(now, 3),
            "utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(now)),
            "containers": {
                "at": round(docker_at, 3) if docker_at else None,
                "_docker_seconds": docker_seconds,
                "services": containers,
            },
            "stats": {
                "at": round(stats_at, 3) if stats_at else None,
                "total_cpu_pct": total_cpu_pct,
                "services": stats,
            },
            "postgres": pg_data,
            "redis": redis_data,
            "controllers": controllers,
            "metrics": metrics,
            "runs": runs,
            "target": targets,
        }

    def run(self) -> list[dict]:
        threading.Thread(target=self._poll_docker, daemon=True).start()
        threading.Thread(target=self._poll_controllers, daemon=True).start()

        out_path = Path(self.args.out)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        deadline = time.time() + self.args.duration if self.args.duration > 0 else None
        records: list[dict] = []
        next_tick = time.time() + 1.0
        try:
            with out_path.open("w", encoding="utf-8") as fh:
                while not self.stopped.is_set():
                    wait = next_tick - time.time()
                    if wait > 0:
                        self.stopped.wait(wait)
                    if self.stopped.is_set():
                        break
                    next_tick += 1.0
                    if next_tick < time.time():
                        next_tick = time.time() + 1.0
                    rec = self.sample()
                    records.append(rec)
                    fh.write(json.dumps(rec, separators=(",", ":")) + "\n")
                    fh.flush()
                    if deadline is not None and time.time() >= deadline:
                        break
        finally:
            self.close()
        return records

    def close(self) -> None:
        self.stopped.set()
        for stream in (self.pg_stream, self.redis_stream, self.stats_stream):
            if stream is not None:
                stream.close()


def evaluate_env_health(records: list[dict], *, vm_cpu_ceiling_pct: float = 760.0) -> dict:
    """Assess whether the Docker Desktop VM stayed healthy enough for the run to count."""
    if not records:
        return {"status": "INVALID", "reason": "no timeline was recorded", "ticks": 0}

    docker_times = []
    missing_docker = 0
    stalls: list[dict] = []
    cpu_sat_streak = 0
    max_cpu_sat_streak = 0
    max_total_cpu = 0.0
    prev_t: float | None = None

    for idx, rec in enumerate(records):
        c = rec.get("containers") or {}
        dsec = c.get("_docker_seconds")
        at = c.get("at")
        if isinstance(dsec, (int, float)) and at:
            docker_times.append(float(dsec))
        else:
            missing_docker += 1

        if idx >= 5:
            late = max(0.0, rec["t"] - at - 1.0) if isinstance(at, (int, float)) else 0.0
            skipped = (rec["t"] - prev_t) if prev_t is not None else 0.0
            if late > 1.0 or skipped > 2.5:
                stalls.append({"t": rec["t"], "late": round(late, 2), "skipped": round(skipped, 2)})
        prev_t = rec["t"]

        total_cpu = float((rec.get("stats") or {}).get("total_cpu_pct") or 0.0)
        if total_cpu > max_total_cpu:
            max_total_cpu = total_cpu
        if total_cpu >= vm_cpu_ceiling_pct:
            cpu_sat_streak += 1
            if cpu_sat_streak > max_cpu_sat_streak:
                max_cpu_sat_streak = cpu_sat_streak
        else:
            cpu_sat_streak = 0

    problems: list[str] = []
    if not docker_times:
        problems.append("no Docker API readings succeeded")
        p50 = p95 = dmax = 0.0
    else:
        sd = sorted(docker_times)
        p50 = round(sd[len(sd) // 2], 4)
        p95 = round(sd[max(0, int(len(sd) * 0.95) - 1)], 4)
        dmax = round(sd[-1], 4)
        if p95 > 1.0:
            problems.append(f"Docker API p95 latency {p95}s > 1.0s")
    if len(records) >= 10 and missing_docker > 0.2 * len(records):
        problems.append(f"{missing_docker}/{len(records)} ticks lacked Docker readings")
    if any(max(s["late"] + 1.0, s["skipped"]) > 8.0 for s in stalls):
        problems.append(f"observer/Docker stall > 8.0s ({stalls[:3]})")
    elif len(stalls) >= 3:
        problems.append(f"{len(stalls)} observer/Docker stalls detected")
    if max_cpu_sat_streak >= 5:
        problems.append(f"Docker VM aggregate CPU >= {vm_cpu_ceiling_pct}% for {max_cpu_sat_streak}s")

    return {
        "status": "INVALID" if problems else "PASS",
        "reason": "; ".join(problems),
        "ticks": len(records),
        "docker_api_p50": p50,
        "docker_api_p95": p95,
        "docker_api_max": dmax,
        "stalls": len(stalls),
        "max_total_cpu_pct": round(max_total_cpu, 2),
        "vm_cpu_saturated_streak_s": max_cpu_sat_streak,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--project", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--verdict-out")
    parser.add_argument("--controllers", default="")
    parser.add_argument("--metrics", default="")
    parser.add_argument("--target-url", default="")
    parser.add_argument("--target-observer-token", default="")
    parser.add_argument("--proxy-secret", default="")
    parser.add_argument("--admin-subject", default="")
    parser.add_argument("--pg-password", default="")
    parser.add_argument("--redis-password", default="")
    parser.add_argument("--test-ids-file", default="")
    parser.add_argument("--duration", type=int, default=0)
    parser.add_argument("--vm-cpu-ceiling-pct", type=float, default=760.0)
    args = parser.parse_args(argv)

    sampler = AuditSampler(args)

    def handle_sig(_signum, _frame):
        sampler.stopped.set()

    signal.signal(signal.SIGTERM, handle_sig)
    signal.signal(signal.SIGINT, handle_sig)

    records = sampler.run()
    verdict = evaluate_env_health(records, vm_cpu_ceiling_pct=args.vm_cpu_ceiling_pct)
    if args.verdict_out:
        vpath = Path(args.verdict_out)
        vpath.parent.mkdir(parents=True, exist_ok=True)
        vpath.write_text(json.dumps(verdict, indent=2) + "\n", encoding="utf-8")
    return 0 if verdict["status"] == "PASS" else 2


if __name__ == "__main__":
    sys.exit(main())
