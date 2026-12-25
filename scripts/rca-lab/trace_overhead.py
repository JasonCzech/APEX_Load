#!/usr/bin/env python3
"""Measure what sending trace context costs the load generator.

    trace_overhead.py --run-request FILE --origin ORIGIN --out FILE [--pairs 10] [--api URL]

Runs the same load again and again, in pairs: once with the run setting `trace_context`
and once without. Which of the two comes first changes from pair to pair, so that a slow
drift of the host counts for neither. It reports how much the generator's CPU, the
throughput and the p95 response time change, each with its 95% interval over the pairs.

There is no agreed limit for the overhead. Without --limit the result is a measurement
and says neither pass nor fail.

An interrupted measurement goes on where it was: run the same command again.

Standard library only. See docs/PERFORMANCE_BENCHMARKS.md, "Tracing overhead".
"""
from __future__ import annotations

import argparse
import datetime
import hashlib
import json
import math
import re
import statistics
import time
import urllib.parse
from pathlib import Path

from collect import ENDED, POLL, Controller
from rcalab import LabError, utc, write_json

SCHEMA = "apexload.trace_overhead.v1"
MIN_PAIRS = 10
PAGE = 1000          # the most the controller returns at once
ARCHIVE_WAIT = 900   # seconds a run's archive may take
MIN_WINDOW = 60      # seconds of steady load worth comparing
MIN_CPU_SAMPLES = 10
SENT_SHARE = 0.9     # of the requests looked at, that must have carried a context
# What is compared, and whether more of it is worse.
MEASURES = {"generator_cpu_pct": True, "throughput_rps": False, "p95_ms": True}


def when(text: str) -> datetime.datetime:
    """A time of the controller's, which is in the controller's own zone."""
    # Python 3.10 reads neither a Z nor a fraction of other than 3 or 6 digits.
    parts = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)", text)
    if not parts:
        raise LabError(f"the controller gave {text!r} as a time")
    at, fraction, zone = parts.groups()
    moment = datetime.datetime.fromisoformat(at + ("+00:00" if zone == "Z" else zone))
    return moment.replace(microsecond=int((fraction or "0")[:6].ljust(6, "0"))).astimezone(datetime.timezone.utc)


def t_quantile(freedom: int) -> float:
    """The 97.5% point of Student's t, by its expansion about the normal one's; it is
    within 0.001 from 9 degrees of freedom on."""
    z, n = statistics.NormalDist().inv_cdf(0.975), freedom
    return (z + (z ** 3 + z) / (4 * n) + (5 * z ** 5 + 16 * z ** 3 + 3 * z) / (96 * n ** 2)
            + (3 * z ** 7 + 19 * z ** 5 + 17 * z ** 3 - 15 * z) / (384 * n ** 3))


def change(pairs: list[dict], measure: str) -> dict:
    """The mean change from without to with, in percent of without, over the pairs."""
    changes = [100 * (p["on"][measure] - p["off"][measure]) / p["off"][measure] for p in pairs]
    mean, half = statistics.fmean(changes), t_quantile(len(changes) - 1) * statistics.stdev(changes) / math.sqrt(len(changes))
    return {"without": round(statistics.fmean(p["off"][measure] for p in pairs), 4), "with": round(statistics.fmean(p["on"][measure] for p in pairs), 4),
            "change_pct": round(mean, 3), "low_pct": round(mean - half, 3), "high_pct": round(mean + half, 3), "pairs": len(pairs)}


def verdict(measure: str, changed: dict, limit: float) -> str:
    """Whether the whole interval is within a limit, beyond it, or neither."""
    low, high = (changed["low_pct"], changed["high_pct"]) if MEASURES[measure] else (-changed["high_pct"], -changed["low_pct"])
    return "pass" if high <= limit else "fail" if low > limit else "inconclusive"


def summarize(pairs: list[dict], limits: dict[str, float]) -> dict:
    out = {}
    for measure in MEASURES:
        changed = change(pairs, measure)
        limit = limits.get(measure)
        out[measure] = {**changed, "limit_pct": limit, "verdict": None if limit is None else verdict(measure, changed, limit)}
    return out


class Measurement:
    def __init__(self, controller: Controller, request: dict, origins: list[str], out: Path, pairs: int, warm_up: float, cool_down: float, say=print) -> None:
        self.controller, self.request, self.origins, self.out, self.pairs = controller, request, origins, out, pairs
        self.warm_up, self.cool_down, self.say = warm_up, cool_down, say
        setup = {"run_request": request, "origins": origins, "warm_up_seconds": warm_up, "cool_down_seconds": cool_down}
        self.setup = hashlib.sha256(json.dumps(setup, sort_keys=True).encode()).hexdigest()

    def state(self) -> dict:
        try:
            state = json.loads(self.out.read_text())
        except FileNotFoundError:
            return {"schema": SCHEMA, "setup_sha256": self.setup, "origins": self.origins, "warm_up_seconds": self.warm_up,
                    "cool_down_seconds": self.cool_down, "started_at": utc(), "pairs": []}
        except ValueError:
            raise LabError(f"{self.out} cannot be read as a measurement") from None
        if not isinstance(state, dict) or state.get("schema") != SCHEMA or state.get("setup_sha256") != self.setup:
            raise LabError(f"{self.out} is not of this load and these settings: name another file")
        return state

    def measure(self, limits: dict[str, float]) -> dict:
        state = self.state()
        while (number := len(state["pairs"]) + 1) <= self.pairs:
            first, second = ("on", "off") if number % 2 else ("off", "on")
            pair = {"order": f"{first},{second}"}
            for side in (first, second):
                pair[side] = self.run(number, side)
            state["pairs"].append(pair)
            # What there is of the result is of no use before all pairs are in.
            write_json(self.out, {**state, "result": None})
        state["result"] = summarize(state["pairs"], limits)
        write_json(self.out, state)
        return state

    def run(self, number: int, side: str) -> dict:
        """One run of the load, and what was measured of it while it was steady."""
        others = self.controller.under_way()
        if others:
            raise LabError("another run would share the generator: " + ", ".join(str(t.get("name") or t["id"]) for t in others))
        request = {**self.request, "name": f"trace-overhead pair {number} {side}"}
        request.pop("trace_context", None)
        if side == "on":
            request["trace_context"] = {"enabled": True, "origins": self.origins}
        run_id = self.controller.create(request)
        try:
            self.controller.start(run_id)
            while (status := self.controller.status(run_id)) not in ENDED:
                time.sleep(POLL)
        except BaseException:
            self.controller.abort(run_id)
            raise
        if status != "COMPLETE":
            raise LabError(f"run {run_id} ended as {status}: its pair was not counted")
        path = f"/tests/{urllib.parse.quote(run_id, safe='')}"
        requests = self.settle(path)
        run = self.controller.call("GET", path)
        began = when(run["started_at"]) + datetime.timedelta(seconds=self.warm_up)
        ended = when(run["ended_at"]) - datetime.timedelta(seconds=self.cool_down)
        seconds = (ended - began).total_seconds()
        if seconds < MIN_WINDOW:
            raise LabError(f"run {run_id} had {seconds:.0f} s of steady load, fewer than {MIN_WINDOW}: make it longer")
        self.check_context(path, run_id, side)
        # An interval that was never stored is missing from the archive's distributions
        # without a word, so they are held to the count of the archived rows.
        stored = self.controller.call("GET", f"{path}/archive/latency-distribution?population=action")["count"]
        if stored < requests:
            raise LabError(f"run {run_id} lost some of its results: its archive's intervals hold {stored} of {requests} requests: its pair was not counted")
        window = urllib.parse.urlencode({"population": "action", "from": began.isoformat(), "to": ended.isoformat()})
        latency = self.controller.call("GET", f"{path}/archive/latency-distribution?{window}")
        # A count that lacks results would read as less throughput.
        if latency.get("incomplete") or latency.get("quality") == "scalar":
            raise LabError(f"run {run_id} lost some of the results of its steady load, or has no distribution of them: its pair was not counted")
        p95 = next((point["ms"] for point in latency["percentile_curve"] or [] if point["p"] == 95), None)
        cpu = self.cpu(path, began, ended)
        if latency["count"] < 1 or not p95 or len(cpu) < MIN_CPU_SAMPLES or not any(cpu):
            raise LabError(f"run {run_id} has {latency['count']} requests and {len(cpu)} CPU samples of its steady load: too few to compare")
        measured = {"run_id": run_id, "generator_cpu_pct": round(statistics.fmean(cpu), 4), "throughput_rps": round(latency["count"] / seconds, 4),
                    "p95_ms": p95, "requests": latency["count"], "errors": latency["errors"], "cpu_samples": len(cpu), "seconds": round(seconds, 1)}
        self.say(f"pair {number}, {side}: {measured['generator_cpu_pct']:.1f}% CPU, {measured['throughput_rps']:.1f} requests/s, p95 {p95:.1f} ms")
        return measured

    def settle(self, path: str) -> int:
        """Waits for the run's archive, and says how many requests its report counts."""
        deadline = time.monotonic() + ARCHIVE_WAIT
        while True:
            why = "it does not match its own hashes"
            try:
                if self.controller.call("GET", path + "/archive/verify").get("verified"):
                    populations = self.controller.call("GET", path + "/archive/report").get("metric_populations") or {}
                    if requests := (populations.get("action") or {}).get("transactions"):
                        return requests
                    why = "its report counts no requests"
            except LabError as err:
                why = str(err)
            if time.monotonic() > deadline:
                raise LabError(f"the archive was not ready in {ARCHIVE_WAIT} s: {why}")
            time.sleep(POLL)

    def cpu(self, path: str, began: datetime.datetime, ended: datetime.datetime) -> list[float]:
        """The generator processes' own CPU, in percent of what they may use."""
        found, offset = [], 0
        while True:
            page = self.controller.call("GET", f"{path}/archive/resources?limit={PAGE}&offset={offset}")
            rows = page["resources"] or []
            found += [row["cpu_process_pct"] for row in rows if began <= when(row["timestamp"]) <= ended]
            offset += len(rows)
            if not rows or offset >= page["total"]:
                return found

    def check_context(self, path: str, run_id: str, side: str) -> None:
        """A script sends a context of its own accord unless it says `traceparent: false`,
        and then the two runs would not differ."""
        rows = self.controller.call("GET", f"{path}/archive/transactions?limit={PAGE}")["transactions"] or []
        said = [row["trace_sent"] for row in rows if row.get("trace_sent") is not None]
        if side == "off" and any(said):
            raise LabError(f"run {run_id} sent trace context without the setting: set `traceparent` to false in the script")
        if side == "on" and (not said or sum(said) < SENT_SHARE * len(said)):
            raise LabError(f"run {run_id} sent trace context with {sum(said)} of {len(said)} requests: --origin must name every origin the load calls")


def limits_of(texts: list[str]) -> dict[str, float]:
    limits = {}
    for text in texts:
        name, _, value = text.partition("=")
        try:
            limit = float(value)
        except ValueError:
            limit = math.nan
        if name not in MEASURES or name in limits or not (math.isfinite(limit) and limit >= 0):
            raise LabError(f"--limit {text}: want one of {', '.join(MEASURES)}, once, and the percent it may get worse by")
        limits[name] = limit
    return limits


def report(state: dict) -> list[str]:
    lines = [f"{len(state['pairs'])} pairs; change with trace context, and its 95% interval over the pairs"]
    for measure, r in state["result"].items():
        judged = f"limit {r['limit_pct']:g}%: {r['verdict']}" if r["verdict"] else "no limit is set, so this is neither a pass nor a fail"
        lines.append(f"{measure:18} {r['without']:10.2f} -> {r['with']:10.2f}  {r['change_pct']:+.2f}% ({r['low_pct']:+.2f}% to {r['high_pct']:+.2f}%)  {judged}")
    return lines


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--run-request", type=Path, required=True, help="the JSON body of POST /api/v1/tests: fixed load, for as long as one run is to last")
    parser.add_argument("--origin", action="append", required=True, help="an origin the load calls, scheme://host[:port]; repeat it for each")
    parser.add_argument("--out", type=Path, required=True, help="where the measurement is kept")
    parser.add_argument("--pairs", type=int, default=MIN_PAIRS)
    parser.add_argument("--warm-up", type=float, default=60, help="seconds at the start of each run to leave out (%(default)s)")
    parser.add_argument("--cool-down", type=float, default=10, help="seconds at its end to leave out (%(default)s)")
    parser.add_argument("--limit", action="append", default=[], metavar="MEASURE=PERCENT", help="judge a measure by how much worse it may get; none is agreed on, and none is the default")
    parser.add_argument("--api", default="http://127.0.0.1:8080")
    args = parser.parse_args()
    if args.pairs < MIN_PAIRS:
        parser.error(f"--pairs must be {MIN_PAIRS} or more")
    if args.warm_up < 0 or args.cool_down < 0:
        parser.error("--warm-up and --cool-down cannot be negative")
    try:
        limits = limits_of(args.limit)
        try:
            request = json.loads(args.run_request.read_text())
        except (OSError, ValueError) as err:
            raise LabError(f"cannot read the run request: {err}") from None
        if not isinstance(request, dict):
            raise LabError(f"{args.run_request} is not a run request")
        state = Measurement(Controller(args.api), request, args.origin, args.out.absolute(), args.pairs, args.warm_up, args.cool_down).measure(limits)
    except LabError as err:
        raise SystemExit(f"trace_overhead: {err}") from None
    except KeyboardInterrupt:
        raise SystemExit("trace_overhead: stopped; the same command goes on with the pair that was running") from None
    print("\n".join(report(state)))
    if any(r["verdict"] == "fail" for r in state["result"].values()):
        raise SystemExit(1)


if __name__ == "__main__":
    main()
