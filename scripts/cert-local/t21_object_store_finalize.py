#!/usr/bin/env python3
"""T21 - Object store unavailable at finalize (local certification matrix, workstream 3, kind E4).

A 2-minute run; the S3-compatible object store is scaled to zero 20 s before the run ends,
kept down for five minutes, then brought back. Pass when:
  - the run reaches a terminal state and is not left STOPPING;
  - finalization is retried and exactly one manifest and one catalog record are published;
  - the archive verifies (GET /api/v1/tests/{id}/archive/verify, the call `apexctl archive
    verify` makes) and no pending finalization intent remains.

  CERT_KIND_CONFIG=/private/config.json t21_object_store_finalize.py [--reps 3] [--first-rep 1] [--no-reset]
"""
from __future__ import annotations

import argparse
import sys
import time

import certlab
import kindlab
from kindlab import LabError

RUN_SECONDS = 120
DOWN_BEFORE_END = 20
DOWN_FOR = 300


def db_state(kind: kindlab.Kind, test_id: str) -> dict:
    safe = test_id.replace("'", "")
    try:
        pending = kind.psql(f"SELECT count(*), coalesce(max(attempts),0), coalesce(max(last_error),'') "
                            f"FROM archive_finalization_jobs WHERE test_id='{safe}'")
        catalog = kind.psql(f"SELECT count(*), count(*) FILTER (WHERE coalesce(manifest_uri,'')<>''), "
                            f"coalesce(max(archive_backend),'') FROM run_archives WHERE test_id='{safe}'")
        intents = kind.psql(f"SELECT count(*) FILTER (WHERE resolved = 0), count(*) "
                            f"FROM run_archive_collection_intents WHERE test_id='{safe}'")
    except LabError as err:
        return {"error": str(err)[:160]}
    p_count, p_attempts, p_error = (pending.split("\t") + ["", "", ""])[:3]
    c_count, c_manifest, c_backend = (catalog.split("\t") + ["", "", ""])[:3]
    i_open, i_all = (intents.split("\t") + ["", ""])[:2]
    return {"pending_jobs": int(p_count or 0), "job_attempts": int(p_attempts or 0), "job_error": p_error[:160],
            "catalog_rows": int(c_count or 0), "catalog_with_manifest": int(c_manifest or 0),
            "catalog_backend": c_backend, "open_collection_intents": int(i_open or 0),
            "collection_intents": int(i_all or 0)}


def run_rep(config: dict, rep_no: int, reset: bool) -> str:
    rep = certlab.Rep("T21", "kind-e4", rep_no)
    if reset:
        rep.meta["seed"] = kindlab.reset_stack(config, f"t21-rep{rep_no}")
    kind = kindlab.Kind(config)
    probe = certlab.Sampler(lambda: {"api": certlab.docker_api_probe()}, interval=1.0)
    timeline: list[dict] = []
    try:
        rep.meta.update({"namespace_uid": kind.namespace_uid(), "cluster": kind.cluster, "images": config["images"],
                         "leader": kind.leader()})
        probe.start()
        test_id = kind.create_run("t21-finalize", 40, f"{RUN_SECONDS}s", "fail")
        status, body = kind.start_run(test_id)
        if status not in (200, 202):
            raise LabError(f"start failed: HTTP {status} {str(body)[:200]}")
        started = time.time()
        rep.meta["test_id"] = test_id

        def sample(phase: str) -> dict:
            row = {"t": round(time.time() - started, 1), "phase": phase,
                   "status": kind.run(test_id).get("status"), **db_state(kind, test_id)}
            timeline.append(row)
            return row

        while time.time() - started < RUN_SECONDS - DOWN_BEFORE_END:
            sample("running")
            time.sleep(10)
        load = kind.target_snapshot(test_id).get("target_requests")
        kind.kubectl("scale", "deployment/apexload-s3", "--replicas=0")
        down_at = time.time()
        rep.meta["s3_down_at_s"] = round(down_at - started, 1)
        while time.time() - down_at < DOWN_FOR:
            sample("store_down")
            time.sleep(10)
        during = timeline[-1]
        rep.verdict("terminal_while_store_down", during.get("status") in kindlab.TERMINAL,
                    f"run status after {DOWN_FOR} s without the object store: {during.get('status')}; "
                    f"pending finalization jobs {during.get('pending_jobs')} (attempts {during.get('job_attempts')}), "
                    f"catalog rows {during.get('catalog_rows')}; {load} requests reached the target before the outage")
        retried = max((r.get("job_attempts", 0) for r in timeline), default=0)

        kind.kubectl("scale", "deployment/apexload-s3", "--replicas=1")
        kind.kubectl("rollout", "status", "deployment/apexload-s3", "--timeout=300s", timeout=330)
        back_at = time.time()
        final = {}
        verify: tuple[int, object] = (0, None)
        while time.time() - back_at < 600:
            final = sample("store_back")
            if final.get("pending_jobs") == 0 and final.get("catalog_rows", 0) >= 1:
                verify = kind.api("GET", f"tests/{test_id}/archive/verify", timeout=60)
                if verify[0] == 200:
                    break
            time.sleep(10)
        published_after = round(time.time() - back_at, 1)
        rep.save_raw("timeline.json", timeline)
        rep.save_raw("verify.json", verify[1])
        rep.save_raw("run.json", kind.run(test_id))
        status_final = kind.run(test_id).get("status")
        rep.verdict("not_left_stopping", status_final in kindlab.TERMINAL and status_final != "STOPPING",
                    f"final run status {status_final}")
        rep.verdict("finalization_retried_and_published_once",
                    retried >= 1 and final.get("catalog_rows") == 1 and final.get("catalog_with_manifest") == 1,
                    f"finalization attempts while the store was down: {retried}; after it returned: "
                    f"{final.get('catalog_rows')} catalog record(s), {final.get('catalog_with_manifest')} with a "
                    f"manifest, backend {final.get('catalog_backend')!r}, within {published_after} s")
        verified = verify[0] == 200 and isinstance(verify[1], dict) and verify[1].get("status") == "verified"
        rep.verdict("archive_verifies_no_pending_intent",
                    verified and final.get("pending_jobs") == 0 and final.get("open_collection_intents") == 0,
                    f"verify HTTP {verify[0]} status {verify[1].get('status') if isinstance(verify[1], dict) else verify[1]!r}; "
                    f"pending finalization jobs {final.get('pending_jobs')}; open collection intents "
                    f"{final.get('open_collection_intents')}")
    finally:
        try:
            if kind.get("deployment/apexload-s3").get("spec", {}).get("replicas") == 0:
                kind.kubectl("scale", "deployment/apexload-s3", "--replicas=1")
        except Exception:
            pass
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
    print("T21 results:", results)
    return 0 if all(r == "PASS" for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
