#!/usr/bin/env python3
"""T35 - Placement by region and zone (local certification matrix, workstream 2).

The Docker HA lab with its four generators labelled into two load zones:
generator-1 and -2 are `region=east` (label zone:east), generator-3 and -4 are
`region=west` (label zone:west). A load zone is the generator's region; a group
is pinned to a zone with `required_labels` (group assignment cannot take zone
weights), and a test-level `load_zone_weighted` assignment splits VUsers.

Pass when:
  - /api/v1/fleet/load-zones lists both zones with the right generators;
  - a pinned group sends traffic only from its zone's generators (target counts by address);
  - a 70/30 weighted split lands within 5 percentage points by VUsers (across ten groups:
    zone weights place whole groups; a single group is recorded but not judged);
  - a zone with no generators is refused before start, with a reason that names it;
  - per-region metrics are present in the results.

  t35_placement_zones.py [--reps 3] [--first-rep 1]
"""
from __future__ import annotations

import argparse
import os
import sys
import time

import certlab
import lab
from certlab import LabError, halab

ZONE_OF = {"gen-1": "east", "gen-2": "east", "gen-3": "west", "gen-4": "west"}
ADDR_OF = {f"gen-{i}": f"10.{halab.NET}.0.2{i}" for i in range(1, 5)}
GENERATORS = ",".join(f"{g}:909{g[-1]}|region={z}|labels=zone:{z}" for g, z in ZONE_OF.items())


def edge(method: str, path: str, body: dict | None = None, timeout: float = 15):
    return halab.http_json(method, f"http://127.0.0.1:{halab.port('edge')}{path}", body, timeout=timeout)


def create_and_start(payload: dict) -> tuple[str | None, int, object]:
    status, body = edge("POST", "/api/v1/tests", payload)
    if status not in (200, 201) or not isinstance(body, dict):
        raise LabError(f"create failed: {status} {str(body)[:300]}")
    test_id = body["id"]
    status, body = edge("POST", f"/api/v1/tests/{test_id}/start", {}, timeout=60)
    return test_id, status, body


def get_test(test_id: str) -> dict:
    status, body = edge("GET", f"/api/v1/tests/{test_id}")
    return body if status == 200 and isinstance(body, dict) else {"http": status}


def wait_terminal(test_id: str, timeout: float) -> str:
    deadline = time.time() + timeout
    status = ""
    while time.time() < deadline:
        status = str(get_test(test_id).get("status") or "")
        if status in certlab.TERMINAL:
            return status
        time.sleep(2)
    return status


def shard_zones(record: dict) -> dict[str, dict[str, int]]:
    """{group: {zone: vusers}} from the run's reported placement."""
    out: dict[str, dict[str, int]] = {}
    for shard in record.get("generator_shards") or []:
        host = str(shard.get("target", "")).split(":")[0]
        zone = ZONE_OF.get(host, f"unknown:{host}")
        out.setdefault(str(shard.get("group")), {}).setdefault(zone, 0)
        out[str(shard.get("group"))][zone] += int(shard.get("vusers") or 0)
    return out


def target_by_zone(since: int, until: int) -> dict[str, int]:
    totals = {"east": 0, "west": 0, "other": 0}
    by_addr = {addr: ZONE_OF[g] for g, addr in ADDR_OF.items()}
    for second, counts in certlab.target_stats(since).items():
        if second > until:
            continue
        for addr, n in counts.items():
            totals[by_addr.get(addr, "other")] += n
    return totals


def run_rep(rep_no: int) -> str:
    rep = certlab.Rep("T35", "two-zones", rep_no)
    os.environ["HALAB_GENERATORS"] = GENERATORS
    lab.down()
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    try:
        rep.meta["leader_at_start"] = lab.up()
        rep.meta["images"] = certlab.image_digests(["controller-1", "generator-1"])
        rep.meta["generators_env"] = GENERATORS
        probe.start()
        certlab.wait_http(f"http://127.0.0.1:{halab.port('edge')}/api/v1/system/execution-readiness", timeout=60)
        status, script = edge("POST", "/api/v1/scripts", certlab.http_script("T35_Target", "/t35", think_ms=250))
        if status not in (200, 201):
            raise LabError(f"script create failed: {status} {script}")
        script_id = script["id"]

        # 1. Zones listed.
        deadline = time.time() + 60
        zones: dict = {}
        while time.time() < deadline:
            status, body = edge("GET", "/api/v1/fleet/load-zones")
            zones = {z.get("id"): z for z in (body or {}).get("load_zones", [])} if isinstance(body, dict) else {}
            if all(zones.get(z, {}).get("total_generators") == 2 for z in ("east", "west")):
                break
            time.sleep(2)
        rep.save_raw("load_zones.json", body)
        summary = {k: {"total": v.get("total_generators"), "eligible": v.get("eligible_generators")} for k, v in zones.items()}
        rep.verdict("zones_listed", set(zones) == {"east", "west"} and all(
            zones[z].get("total_generators") == 2 and zones[z].get("eligible_generators") == 2 for z in ("east", "west")),
            f"load zones: {summary}")

        # 2. Pinned groups: shard placement, then ground truth with an east-only run.
        def pinned(name: str, zone: str) -> dict:
            return {"name": name, "script_id": script_id, "vusers": 8, "ramp_up": "2s",
                    "assignment": {"mode": "auto", "required_labels": {"zone": zone}}}
        test_id, status, body = create_and_start({"name": "t35-pinned", "duration": "45s",
                                                  "groups": [pinned("g-east", "east"), pinned("g-west", "west")]})
        rep.save_raw("pinned_start.json", body)
        final = wait_terminal(test_id, 150) if status in (200, 202) else f"start HTTP {status}: {str(body)[:200]}"
        record = get_test(test_id)
        rep.save_raw("pinned_run.json", record)
        pinned_ended = record.get("ended_at") or record.get("completed_at")
        placed = shard_zones(record)
        rep.verdict("pinned_placement", final in {"COMPLETE", "COMPLETED"} and placed.get("g-east", {}).keys() == {"east"}
                    and placed.get("g-west", {}).keys() == {"west"},
                    f"run {final}; VUsers by group and zone: {placed}")

        # Let the previous run's last requests drain before the ground-truth window opens, and
        # record whether any arrived after that run reported its terminal state.
        previous_done = time.time()
        time.sleep(10)
        tail = target_by_zone(int(previous_done) + 1, int(time.time()))
        rep.note("pinned_run_tail", f"target requests 1-10 s after the pinned run reported {final}: {tail}",
                 pinned_run_ended_at=pinned_ended)
        quiet_from = int(time.time())
        test_id, status, body = create_and_start({"name": "t35-east-only", "duration": "30s",
                                                  "groups": [pinned("g-east", "east")]})
        final = wait_terminal(test_id, 120) if status in (200, 202) else f"start HTTP {status}"
        traffic = target_by_zone(quiet_from, int(time.time()))
        rep.save_raw("east_only_target_series.json", certlab.target_stats(quiet_from - 30))
        rep.save_raw("east_only_target.json", traffic)
        rep.verdict("pinned_traffic_ground_truth", final in {"COMPLETE", "COMPLETED"} and traffic["east"] > 0
                    and traffic["west"] == 0 and traffic["other"] == 0,
                    f"east-pinned run {final}; target requests by zone: {traffic}")

        # 3. Weighted split 70/30 by VUsers. Zone weights steer whole groups (one group is placed on one
        # generator unless it names specific hosts), so the split is measured across ten groups of ten.
        weights = {"mode": "load_zone_weighted", "load_zone_weights": {"east": 70, "west": 30}}
        test_id, status, body = create_and_start({
            "name": "t35-weighted", "duration": "45s", "assignment": weights,
            "groups": [{"name": f"g{i:02d}", "script_id": script_id, "vusers": 10, "ramp_up": "2s"} for i in range(10)]})
        began = int(time.time())
        final = wait_terminal(test_id, 150) if status in (200, 202) else f"start HTTP {status}: {str(body)[:200]}"
        record = get_test(test_id)
        rep.save_raw("weighted_run.json", record)
        placed: dict[str, int] = {}
        for zones_of_group in shard_zones(record).values():
            for zone, vusers in zones_of_group.items():
                placed[zone] = placed.get(zone, 0) + vusers
        total = sum(placed.values()) or 1
        east_pct = round(100 * placed.get("east", 0) / total, 1)
        traffic = target_by_zone(began - 1, int(time.time()))
        traffic_east_pct = round(100 * traffic["east"] / max(1, traffic["east"] + traffic["west"]), 1)
        rep.verdict("weighted_split", final in {"COMPLETE", "COMPLETED"} and abs(east_pct - 70) <= 5 and total == 100,
                    f"run {final}; VUsers east/west {placed.get('east', 0)}/{placed.get('west', 0)} "
                    f"({east_pct}% east); target requests {traffic} ({traffic_east_pct}% east)",
                    east_pct=east_pct, traffic_east_pct=traffic_east_pct)
        weighted_id = test_id

        # The card's single-group form, recorded for the ledger: one group of 100 with the same weights.
        test_id, status, body = create_and_start({
            "name": "t35-weighted-one-group", "duration": "20s", "assignment": weights,
            "groups": [{"name": "g-mixed", "script_id": script_id, "vusers": 100, "ramp_up": "2s"}]})
        final = wait_terminal(test_id, 120) if status in (200, 202) else f"start HTTP {status}"
        one = shard_zones(get_test(test_id)).get("g-mixed", {})
        rep.note("weighted_single_group", f"one group of 100 VUsers with 70/30 weights: run {final}; VUsers by zone {one}")

        # 4. Zone with no generators: refused before start, naming the zone.
        test_id, status, body = create_and_start({
            "name": "t35-empty-zone", "duration": "30s",
            "assignment": {"mode": "load_zone_weighted", "load_zone_weights": {"north": 100}},
            "groups": [{"name": "g-north", "script_id": script_id, "vusers": 4, "ramp_up": "0s"}]})
        rep.save_raw("empty_zone_start.json", body)
        text = str(body)
        after = get_test(test_id).get("status")
        rep.verdict("empty_zone_refused", status == 409 and "north" in text and after not in {"RUNNING", "COMPLETE", "COMPLETED"},
                    f"start HTTP {status}, code {body.get('code') if isinstance(body, dict) else '?'}, names zone: "
                    f"{'north' in text}; run status afterwards {after}; message: {(body or {}).get('error', '')[:200] if isinstance(body, dict) else text[:200]}")
        test_id, status, body = create_and_start({
            "name": "t35-empty-label", "duration": "30s",
            "groups": [{"name": "g-north", "script_id": script_id, "vusers": 4, "ramp_up": "0s",
                        "assignment": {"mode": "auto", "required_labels": {"zone": "north"}}}]})
        rep.save_raw("empty_label_start.json", body)
        rep.note("empty_zone_pinned_group", f"group pinned to zone:north -> start HTTP {status}, code "
                 f"{body.get('code') if isinstance(body, dict) else '?'}; names zone: {'north' in str(body)}")

        # 5. Per-region metrics in the results.
        report = {}
        deadline = time.time() + 120
        while time.time() < deadline:
            status, report = edge("GET", f"/api/v1/tests/{weighted_id}/archive/report", timeout=30)
            if status == 200 and isinstance(report, dict) and report.get("by_region"):
                break
            time.sleep(5)
        regions = sorted((report or {}).get("by_region", {}).keys()) if isinstance(report, dict) else []
        rep.save_raw("weighted_report_by_region.json", (report or {}).get("by_region") if isinstance(report, dict) else report)
        rep.verdict("per_region_metrics", {"east", "west"} <= set(regions),
                    f"archive report by_region keys: {regions}")
    finally:
        samples = probe.stop() if probe.is_alive() else probe.samples
        rep.health([v["api"] for _, v in samples if isinstance(v, dict) and "api" in v], probe.late)
        rep.logs(["controller-1", "controller-2", "controller-3"], [])
        lab.down()
    return rep.finish()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--reps", type=int, default=3)
    parser.add_argument("--first-rep", type=int, default=1)
    args = parser.parse_args()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(n))
        except LabError as err:
            print(f"rep {n}: lab error: {err}", file=sys.stderr)
            results.append("ERROR")
    print("T35 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
