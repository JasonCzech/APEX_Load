#!/usr/bin/env python3
"""R01 - A run starts while KEDA is paused (regression check, local certification workstream 3, kind E4).

Workstream 3 found that any KEDA pause annotation made the controller unable to identify the
autoscaling workload, so every distributed run start answered HTTP 500 ("KEDA archive source hold
requires identified autoscaling workload"). The ScaledObject is paused (`autoscaling.keda.sh/paused`
and, in a second pass, `autoscaling.keda.sh/paused-replicas`) and a short run is started. Pass when:
  - the start is accepted and the run reaches RUNNING, then COMPLETE;
  - the run's archive replica hold is recorded, so the floor applies once KEDA resumes;
  - the fleet size does not change while paused.

  CERT_KIND_CONFIG=/private/config.json r01_keda_pause_start.py [--reps 3] [--first-rep 1] [--no-reset]
"""
from __future__ import annotations

import argparse
import json
import sys
import time

import certlab
import kindlab
from kindlab import LabError

PAUSES = (("paused", {"autoscaling.keda.sh/paused": "true"}),
          ("paused_replicas", {"autoscaling.keda.sh/paused-replicas": "4"}))


def set_pause(kind: kindlab.Kind, annotations: dict | None) -> None:
    keys = ("autoscaling.keda.sh/paused", "autoscaling.keda.sh/paused-replicas")
    patch = {k: (annotations or {}).get(k) for k in keys}  # None removes the annotation
    kind.kubectl("patch", "scaledobject", "apexload-generator", "--type=merge",
                 "-p", json.dumps({"metadata": {"annotations": patch}}))


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("R01", "kind-e4", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"r01-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    try:
        probe.start()
        kindlab.hold_fleet_at(kind, 4)
        for label, annotations in PAUSES:
            set_pause(kind, annotations)
            time.sleep(15)  # past the controller's scale-limit cache
            replicas_before = kind.get("statefulset/apexload-generator")["spec"].get("replicas")
            test_id = kind.create_run(f"r01-{label}", 20, "60s", "fail")
            status, body = kind.start_run(test_id)
            reached = kind.wait_status(test_id, {"RUNNING"} | kindlab.TERMINAL, 120) if status in (200, 202) else ""
            final = kind.wait_status(test_id, kindlab.TERMINAL, 240)
            record = kind.run(test_id)
            holds = kind.psql(f"SELECT count(*) FROM run_archive_replica_holds WHERE test_id = '{test_id}'").strip()
            replicas_after = kind.get("statefulset/apexload-generator")["spec"].get("replicas")
            rep.save_raw(f"run_{label}.json", record)
            rep.verdict(f"{label}_start_accepted", status in (200, 202) and reached in ("RUNNING", "COMPLETE", "COMPLETED"),
                        f"start HTTP {status} {'' if status in (200, 202) else str(body)[:200]}; reached {reached}")
            rep.verdict(f"{label}_run_completed", final in ("COMPLETE", "COMPLETED"),
                        f"final {final}; error {str(record.get('error'))[:200]}")
            rep.verdict(f"{label}_archive_hold_recorded", holds not in ("", "0"), f"replica hold rows for the run: {holds}")
            rep.verdict(f"{label}_fleet_unchanged", replicas_before == replicas_after,
                        f"StatefulSet replicas {replicas_before} -> {replicas_after} while paused")
            set_pause(kind, None)
            time.sleep(15)
    finally:
        try:
            set_pause(kind, None)
        except Exception as err:
            print(f"unpause failed: {err}", file=sys.stderr)
        try:
            kind.save_logs(rep)
        except Exception as err:
            print(f"log capture failed: {err}", file=sys.stderr)
        samples = probe.stop() if probe.is_alive() else probe.samples
        rep.health([v["api"] for _, v in samples if isinstance(v, dict) and "api" in v], probe.late)
        kind.close()
    return rep.finish()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--reps", type=int, default=3)
    parser.add_argument("--first-rep", type=int, default=1)
    parser.add_argument("--no-reset", action="store_true")
    args = parser.parse_args()
    config = kindlab.load_config()
    results = []
    for n in range(args.first_rep, args.first_rep + args.reps):
        try:
            results.append(run_rep(config, n, reset=not (args.no_reset and n == args.first_rep)))
        except Exception as err:
            print(f"rep {n}: error: {type(err).__name__}: {err}", file=sys.stderr)
            results.append("ERROR")
    print("R01 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
