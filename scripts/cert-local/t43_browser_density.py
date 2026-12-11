#!/usr/bin/env python3
"""T43 - Four browser VUsers per generator (local certification matrix, workstream 2).

One controller (HA off, PostgreSQL) and one browser generator
(Dockerfile.browser-generator) limited to 4 CPUs and T43_GENERATOR_MEM_LIMIT
(8g on the card; set lower when Docker Desktop has less memory). The page is
the lab target, on the lab network.

Pass when:
  - 4 browser VUsers run for the soak duration (30 min on the card) with no
    admission refusal and no generator restart;
  - memory stays under the generator's browser memory limit (90 % of the
    container limit) with room to spare; the peak is recorded;
  - 5 VUsers are accepted and run; 6 are blocked by the density gate with a clear reason.

  t43_browser_density.py --image apexload-browser-generator:<sha> [--reps 3] [--soak-min 30] [--mem-limit 8g]
"""
from __future__ import annotations

import argparse
import os
import re
import sys
import time

import certlab
from certlab import LabError, halab

OVERLAYS = [halab.LAB_DIR / "compose.single-controller.yaml", halab.LAB_DIR / "compose.browser-density.yaml"]
SERVICES = ["postgres", "redis", "toxiproxy-1", "target", "generator-1", "controller-1"]
GEN_ADDR = f"10.{halab.NET}.0.21"
UNITS = {"B": 1, "KiB": 2**10, "MiB": 2**20, "GiB": 2**30, "kB": 1e3, "MB": 1e6, "GB": 1e9}


def browser_script(new_user_per_iteration: bool | None = None) -> dict:
    """Two page views per iteration with a 1 s think time after each, the pacing of a real user."""
    browser: dict = {"headless": True, "capture_screenshots": "on_failure", "viewport": {"width": 1280, "height": 800}}
    if new_user_per_iteration is not None:
        browser["new_user_per_iteration"] = new_user_per_iteration
    return {"script": {"name": "T43_Local_Page", "version": "1.0.0", "protocol": "browser",
                       "config": {"base_url": "http://target:8090",
                                  "think_time": {"type": "fixed", "mean_ms": 1000}, "browser": browser},
                       "actions": [
                           {"name": "Open_Page", "type": "browser_navigate", "target": "/t43/page",
                            "wait_for": {"type": "selector", "value": "body", "timeout_ms": 10000},
                            "think_time_after": True},
                           {"name": "Open_Second_Page", "type": "browser_navigate", "target": "/t43/second",
                            "wait_for": {"type": "selector", "value": "body", "timeout_ms": 10000},
                            "think_time_after": True}]}}


def mem_bytes(text: str) -> float | None:
    match = re.match(r"\s*([\d.]+)\s*([A-Za-z]+)", text or "")
    if not match or match.group(2) not in UNITS:
        return None
    return float(match.group(1)) * UNITS[match.group(2)]


def cgroup_value(name: str) -> int | None:
    result = halab.run(["docker", "exec", halab.container("generator-1"), "cat", f"/sys/fs/cgroup/{name}"], check=False)
    try:
        return int(result.stdout.strip())
    except ValueError:
        return None


def sample() -> dict:
    stats = certlab.docker_stats(["generator-1"]).get("generator-1", {})
    used = mem_bytes(str(stats.get("mem", "")).split("/")[0])
    return {"cpu_pct": stats.get("cpu_pct"), "mem_bytes": used, "api": certlab.docker_api_probe()}


def run_browser(rep: certlab.Rep, script_id: str, vusers: int, seconds: int, label: str) -> tuple[int, dict, str]:
    status, body = certlab.create_test({"name": f"t43-{label}", "duration": f"{seconds}s",
                                        "groups": [{"name": "browser", "script_id": script_id, "vusers": vusers,
                                                    "ramp_up": "10s"}]})
    if status not in (200, 201):
        raise LabError(f"create failed: {status} {body}")
    test_id = body["id"]
    status, start_body = certlab.start_test(test_id)
    rep.save_raw(f"{label}_start.json", start_body)
    if status not in (200, 202):
        return status, start_body if isinstance(start_body, dict) else {"body": start_body}, ""
    final = certlab.wait_status(test_id, certlab.TERMINAL, seconds + 240)
    record = certlab.get_test(test_id)
    rep.save_raw(f"{label}_run.json", record)
    return status, record, final


def admission_refusals(since_len: int) -> int:
    out = halab.run(["docker", "logs", halab.container("generator-1")], check=False, timeout=60)
    text = (out.stdout + out.stderr)[since_len:]
    return text.count("browser_memory_admission")


def log_len() -> int:
    out = halab.run(["docker", "logs", halab.container("generator-1")], check=False, timeout=60)
    return len(out.stdout + out.stderr)


def error_summary(record: dict) -> str:
    metrics = record.get("metrics") or record.get("summary") or {}
    keys = ("total_requests", "total_errors", "error_rate", "errors")
    return ", ".join(f"{k}={metrics.get(k)}" for k in keys if k in metrics) or "no summary metrics in run record"


def run_rep(rep_no: int, image: str, soak_s: int, mem_limit: str) -> str:
    variant = f"soak-{soak_s // 60}min-mem-{mem_limit}"
    rep = certlab.Rep("T43", variant, rep_no)
    env = {"HALAB_GENERATORS": "gen-1:9091", "T43_BROWSER_GENERATOR_IMAGE": image, "T43_GENERATOR_MEM_LIMIT": mem_limit}
    certlab.down(OVERLAYS, env)
    if certlab.leftovers():
        raise LabError(f"lab not clean: {certlab.leftovers()[:3]}")
    sampler = certlab.Sampler(sample, interval=10.0)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    try:
        certlab.compose(OVERLAYS, "up", "-d", "--no-build", "--quiet-pull", *SERVICES, env=env)
        rep.meta["ready_s"] = round(certlab.wait_ready(), 1)
        rep.meta["images"] = certlab.image_digests(["controller-1", "generator-1"])
        limit = cgroup_value("memory.max")
        browser_limit = int(0.9 * limit) if limit else None
        rep.meta.update({"cpu_limit": 4, "mem_limit": mem_limit, "cgroup_memory_max": limit,
                         "browser_memory_limit_bytes": browser_limit, "soak_seconds": soak_s})
        gen_before = halab.container_state("generator-1")
        script_id = certlab.seed_script(browser_script())
        probe.start()

        # 4 VUsers for the soak duration.
        mark = log_len()
        sampler.start()
        began = int(time.time())
        status, record, final = run_browser(rep, script_id, 4, soak_s, "four")
        samples = sampler.stop()
        rep.save_raw("four_resource_samples.json", samples)
        refusals = admission_refusals(mark)
        load = sum(c.get(GEN_ADDR, 0) for c in certlab.target_stats(began).values())
        rep.verdict("four_vusers_full_duration", final in {"COMPLETE", "COMPLETED"} and refusals == 0 and load > 0,
                    f"run {final or f'start HTTP {status}'}; {refusals} browser admission refusals; "
                    f"{load} page requests at the target; {error_summary(record)}")
        gen_after = halab.container_state("generator-1")
        rep.verdict("generator_not_restarted", gen_after.get("started_at") == gen_before.get("started_at")
                    and gen_after.get("restart_count") == gen_before.get("restart_count") and not gen_after.get("oom_killed"),
                    f"restarts {gen_before.get('restart_count')} -> {gen_after.get('restart_count')}, "
                    f"oom_killed={gen_after.get('oom_killed')}")
        mem = [v["mem_bytes"] for _, v in samples if isinstance(v, dict) and v.get("mem_bytes")]
        cpu = [v["cpu_pct"] for _, v in samples if isinstance(v, dict) and v.get("cpu_pct") is not None]
        peak_cgroup = cgroup_value("memory.peak")
        peak = max([*mem, peak_cgroup or 0]) if mem or peak_cgroup else None
        rep.meta.update({"four_peak_mem_bytes_sampled": max(mem) if mem else None, "four_cgroup_memory_peak": peak_cgroup,
                         "four_cpu_pct_max": max(cpu) if cpu else None,
                         "four_cpu_pct_mean": round(sum(cpu) / len(cpu), 1) if cpu else None})
        share = round(100 * peak / browser_limit, 1) if peak and browser_limit else None
        rep.verdict("memory_under_browser_limit", share is not None and share < 50,
                    f"peak {peak / 2**20:.0f} MiB = {share}% of the browser memory limit "
                    f"({browser_limit / 2**20:.0f} MiB); 'room to spare' taken as under 50%" if share else "no memory samples",
                    peak_share_pct=share)

        # 5 VUsers: accepted and run (5 minutes).
        status, record, final = run_browser(rep, script_id, 5, min(300, soak_s), "five")
        rep.verdict("five_vusers_accepted", status in (200, 202) and final in {"COMPLETE", "COMPLETED"},
                    f"start HTTP {status}; run {final}")

        # 6 VUsers: blocked by the density gate.
        status, body, final = run_browser(rep, script_id, 6, 60, "six")
        code = body.get("code") if isinstance(body, dict) else None
        message = str(body.get("error") or body.get("message") or "") if isinstance(body, dict) else str(body)
        rep.verdict("six_vusers_blocked", status == 409 and code == "browser_density_release_gate" and not final,
                    f"start HTTP {status}, code {code}: {message[:240]}")
    finally:
        if sampler.is_alive():
            sampler.stop()
        samples = probe.stop() if probe.is_alive() else probe.samples
        rep.health([v["api"] for _, v in samples if isinstance(v, dict) and "api" in v], probe.late)
        rep.logs(["controller-1", "generator-1"], OVERLAYS)
        certlab.down(OVERLAYS, env)
    return rep.finish()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--image", required=True)
    parser.add_argument("--reps", type=int, default=3)
    parser.add_argument("--first-rep", type=int, default=1)
    parser.add_argument("--soak-min", type=int, default=30)
    parser.add_argument("--mem-limit", default=os.environ.get("T43_GENERATOR_MEM_LIMIT", "8g"))
    args = parser.parse_args()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(n, args.image, args.soak_min * 60, args.mem_limit))
        except LabError as err:
            print(f"rep {n}: lab error: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T43 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
