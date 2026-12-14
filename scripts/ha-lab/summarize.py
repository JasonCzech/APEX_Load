#!/usr/bin/env python3
"""Aggregate HA lab verdicts into the scenario results matrix.

  summarize.py [--evidence DIR] [--format md|json] [--failures]

Reads every `<scenario>/<policy>/rep-*/verdicts.json` under the evidence
directory and reports, per scenario and policy: repetitions, how many passed,
which invariants failed and how often, and the distribution (min / p50 / p95 /
max) of takeover time, unobserved window, lowest load ratio and load-stop delay.
A scenario whose repetitions disagree is reported as FLAKY, never as its best
repetition. A scenario the lab does not run (`<scenario>/skipped.json`, written by
run_scenario.py) gets one SKIPPED row with its reason. Repetitions recorded
before it was skipped are superseded: counted in that row, never as results.

--failures lists each failing invariant once per scenario with one example.
"""
from __future__ import annotations

import argparse
import json
import math
import sys
from collections import Counter, defaultdict
from pathlib import Path

DEFAULT = Path(__file__).resolve().parents[2] / "docs" / "qa" / "ha-audit" / "evidence"
MEASURES = ("takeover_seconds", "unobserved_seconds", "min_ratio", "stop_delay")


def percentile(values: list[float], fraction: float) -> float:
    ordered = sorted(values)
    if len(ordered) == 1:
        return ordered[0]
    position = fraction * (len(ordered) - 1)
    low = math.floor(position)
    high = math.ceil(position)
    return ordered[low] + (ordered[high] - ordered[low]) * (position - low)


def distribution(values: list[float]) -> dict | None:
    values = [v for v in values if isinstance(v, (int, float))]
    if not values:
        return None
    return {"n": len(values), "min": round(min(values), 2), "p50": round(percentile(values, 0.5), 2),
            "p95": round(percentile(values, 0.95), 2), "max": round(max(values), 2)}


def scenario_key(name: str) -> tuple:
    letters = "".join(c for c in name if c.isalpha())
    digits = "".join(c for c in name.split("-")[0] if c.isdigit())
    return (name[0], int(digits or 0), letters, name)


def load(evidence: Path) -> dict:
    groups: dict[tuple[str, str], list[dict]] = defaultdict(list)
    for path in sorted(evidence.glob("*/*/rep-*/verdicts.json")):
        try:
            verdict = json.loads(path.read_text(encoding="utf-8"))
        except ValueError:
            continue
        verdict["_path"] = str(path.parent.relative_to(evidence))
        groups[(path.parts[-4], path.parts[-3])].append(verdict)
    return groups


def load_skipped(evidence: Path) -> dict[str, str]:
    skipped = {}
    for path in sorted(evidence.glob("*/skipped.json")):
        try:
            skipped[path.parent.name] = str(json.loads(path.read_text(encoding="utf-8")).get("reason") or "skipped")
        except ValueError:
            continue
    return skipped


def summarize(groups: dict, skipped: dict[str, str] | None = None) -> list[dict]:
    rows = []
    skipped = skipped or {}
    superseded: dict[str, list[str]] = defaultdict(list)
    for (scenario, _policy), reps in groups.items():
        if scenario in skipped:
            superseded[scenario] += sorted(rep["_path"] for rep in reps)
    for scenario, reason in skipped.items():
        rows.append({"scenario": scenario, "policy": "-", "reps": 0, "passed": 0, "result": "SKIPPED", "skip_reason": reason,
                     "superseded_reps": len(superseded[scenario]), "superseded": superseded[scenario],
                     "invalid": 0, "inconclusive_reps": 0, "final_statuses": {}, "failed_invariants": {}, "inconclusive": {},
                     "examples": {}, "archive_delta_pct": None, "reported_gap_error_seconds": None, **{m: None for m in MEASURES}})
    for (scenario, policy), reps in sorted(groups.items(), key=lambda item: (scenario_key(item[0][0]), item[0][1])):
        if scenario in skipped:
            continue  # recorded before the scenario was skipped: superseded, not a result
        failed: Counter = Counter()
        inconclusive: Counter = Counter()
        examples: dict[str, str] = {}
        statuses: Counter = Counter()
        passed = 0
        archive_delta = []
        gap_error = []
        checkpoints = 0
        invalid = sum(1 for rep in reps if rep.get("result") == "INVALID")
        reps = [rep for rep in reps if rep.get("result") != "INVALID"]
        if not reps:
            rows.append({"scenario": scenario, "policy": policy, "reps": 0, "passed": 0, "result": "INVALID", "invalid": invalid, "inconclusive_reps": 0,
                         "final_statuses": {}, "failed_invariants": {}, "inconclusive": {}, "examples": {}, "archive_delta_pct": None,
                         "reported_gap_error_seconds": None, **{m: None for m in MEASURES}})
            continue
        for rep in reps:
            passed += 1 if rep.get("result") == "PASS" else 0
            statuses[rep.get("measurements", {}).get("final_status") or "-"] += 1
            for item in rep.get("invariants", []):
                if item["status"] == "FAIL":
                    failed[item["id"]] += 1
                    examples.setdefault(item["id"], f"{rep['_path']}: {item['detail'][:240]}")
                elif item["status"] == "INCONCLUSIVE":
                    inconclusive[item["id"]] += 1
                    if rep.get("result") == "INCONCLUSIVE":
                        examples.setdefault(item["id"] + "?", f"{rep['_path']}: {item['detail'][:240]}")
                        failed[item["id"] + "?"] += 1
                if item["id"] == "I6" and isinstance(item["metrics"].get("delta_pct"), (int, float)):
                    archive_delta.append(abs(item["metrics"]["delta_pct"]))
                if item["id"] == "I9" and item["metrics"].get("terminal_runs_holding_a_checkpoint"):
                    checkpoints += 1
                if item["id"] == "I7" and item["metrics"].get("failovers"):
                    seen = item["metrics"].get("observed_unobserved_seconds")
                    said = item["metrics"]["failovers"][-1].get("gap_seconds")
                    if len(item["metrics"]["failovers"]) == 1 and isinstance(seen, (int, float)) and isinstance(said, (int, float)):
                        gap_error.append(said - seen)
        unproven = sum(1 for rep in reps if rep.get("result") == "INCONCLUSIVE")
        failed_reps = sum(1 for rep in reps if rep.get("result") == "FAIL")
        if passed == len(reps):
            result = "PASS"
        elif failed_reps == 0:
            result = "INCONCLUSIVE"
        else:
            result = "FAIL" if passed == 0 else "FLAKY"
        row = {"scenario": scenario, "policy": policy, "reps": len(reps), "passed": passed, "result": result, "invalid": invalid, "inconclusive_reps": unproven, "reps_leaving_a_checkpoint": checkpoints,
               "final_statuses": dict(statuses), "failed_invariants": dict(failed), "inconclusive": dict(inconclusive),
               "examples": examples, "archive_delta_pct": distribution(archive_delta), "reported_gap_error_seconds": distribution(gap_error)}
        for measure in MEASURES:
            row[measure] = distribution([rep.get("measurements", {}).get(measure) for rep in reps])
        rows.append(row)
    rows.sort(key=lambda row: (scenario_key(row["scenario"]), row["policy"] != "-", row["policy"]))
    return rows


def cell(dist: dict | None, unit: str = "") -> str:
    if not dist:
        return "-"
    if dist["n"] == 1 or dist["min"] == dist["max"]:
        return f"{dist['p50']}{unit}"
    return f"{dist['p50']}{unit} ({dist['min']}–{dist['max']}, p95 {dist['p95']})"


def markdown(rows: list[dict]) -> str:
    lines = ["| ID | Policy | Reps | Result | Final status | Takeover s | Unobserved s | Lowest load | Stop delay s | Archive vs target | Failed invariants | Not counted |",
             "|---|---|---|---|---|---|---|---|---|---|---|---|"]
    for row in rows:
        statuses = ", ".join(f"{k}×{v}" for k, v in sorted(row["final_statuses"].items()))
        failed = ", ".join(f"{k}×{v}" for k, v in sorted(row["failed_invariants"].items())) or "-"
        lowest = cell(row["min_ratio"])
        parts = [f"{row['invalid']} invalid (lab overloaded)"] if row.get("invalid") else []
        parts += [f"{row['inconclusive_reps']} inconclusive"] if row.get("inconclusive_reps") else []
        not_counted = ", ".join(parts) or "-"
        if row["result"] == "SKIPPED":
            note = row["skip_reason"]
            if row.get("superseded_reps"):
                note += f"; {row['superseded_reps']} earlier repetition(s) superseded, not counted"
            lines.append(f"| {row['scenario']} | - | 0 | SKIPPED | - | - | - | - | - | - | - | {note} |")
            continue
        delta = cell(row["archive_delta_pct"], "%")
        lines.append(f"| {row['scenario']} | {row['policy']} | {row['reps']} | {row['result']} ({row['passed']}/{row['reps']}) | {statuses} | "
                     f"{cell(row['takeover_seconds'])} | {cell(row['unobserved_seconds'])} | {lowest} | {cell(row['stop_delay'])} | {delta} | {failed} | {not_counted} |")
    return "\n".join(lines)


def failures(rows: list[dict]) -> str:
    lines = []
    for row in rows:
        for invariant, example in sorted(row["examples"].items()):
            lines.append(f"{row['scenario']}/{row['policy']} {invariant} ×{row['failed_invariants'][invariant]}/{row['reps']}: {example}")
    return "\n".join(lines)


def recheck(evidence: Path) -> int:
    """Re-evaluate every repetition that still has its raw evidence with the current checker."""
    import check_invariants
    count = 0
    hashes: Counter = Counter()
    for meta in sorted(evidence.glob("*/*/rep-*/meta.json")):
        rep = meta.parent
        if not (rep / "raw" / "timeline.jsonl").exists() or ".invalid-" in rep.name:
            continue  # an attempt set aside as invalid keeps the verdict that set it aside
        (rep / "verdicts.json").write_text(json.dumps(check_invariants.check_rep(rep), indent=1, sort_keys=True), encoding="utf-8")
        count += 1
        try:
            hashes[json.loads(meta.read_text(encoding="utf-8")).get("tooling_sha256") or "unrecorded"] += 1
        except ValueError:
            hashes["unreadable"] += 1
    if len(hashes) > 1:
        print("repetitions were recorded by more than one tooling version: "
              + ", ".join(f"{name}×{n}" for name, n in hashes.most_common()), file=sys.stderr)
    return count


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--evidence", default=str(DEFAULT))
    parser.add_argument("--recheck", action="store_true", help="recompute verdicts.json from raw evidence first")
    parser.add_argument("--format", default="md", choices=("md", "json"))
    parser.add_argument("--failures", action="store_true")
    args = parser.parse_args(argv)
    if args.recheck:
        print(f"rechecked {recheck(Path(args.evidence))} repetitions", file=sys.stderr)
    rows = summarize(load(Path(args.evidence)), load_skipped(Path(args.evidence)))
    if args.failures:
        print(failures(rows))
    elif args.format == "json":
        print(json.dumps(rows, indent=1))
    else:
        print(markdown(rows))
    return 0


if __name__ == "__main__":
    sys.exit(main())
