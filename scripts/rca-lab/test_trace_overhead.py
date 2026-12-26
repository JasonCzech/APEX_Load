"""Unit tests of the tracing-overhead measurement, on a controller that is not there."""
import contextlib
import io
import json
import tempfile
import unittest
import urllib.parse
from pathlib import Path
from unittest import mock

import trace_overhead
from rcalab import LabError
from trace_overhead import Measurement, when

ORIGIN = "https://shop.example.test"


class FakeController:
    """Runs of 300 seconds. With trace context the generator needs 5% more CPU, give or take."""

    def __init__(self):
        self.requests, self.aborted, self.others = {}, [], []
        self.leaks, self.sent, self.end, self.finalizing, self.crash_at = False, True, "COMPLETE", 1, None
        self.started, self.ended, self.latency = "2026-01-02T03:00:00.123456789Z", "2026-01-02T03:05:00Z", {}
        self.reported, self.stored = 30000, 30000

    def create(self, request):
        run_id = f"run-{len(self.requests) + 1}"
        self.requests[run_id] = request
        return run_id

    def start(self, run_id):
        if len(self.requests) == self.crash_at:
            self.crash_at = None
            raise KeyboardInterrupt

    def status(self, _run_id):
        return self.end

    def abort(self, run_id):
        self.aborted.append(run_id)

    def under_way(self):
        return self.others

    def call(self, _method, path, _body=None):
        url = urllib.parse.urlsplit(path)
        _, _, run_id, *rest = url.path.split("/")
        query = dict(urllib.parse.parse_qsl(url.query))
        traced, number = "trace_context" in self.requests[run_id], int(run_id.split("-")[1])
        match "/".join(rest):
            case "":
                return {"status": "COMPLETE", "started_at": self.started, "ended_at": self.ended}
            case "archive/verify":
                self.finalizing -= 1
                if self.finalizing >= 0:
                    raise LabError("still being finalized")
                return {"verified": True}
            case "archive/report":
                return {"metric_populations": {"action": {"transactions": self.reported}} if self.reported else {}}
            case "archive/transactions":
                sent = self.sent if traced else self.leaks
                return {"transactions": [{"trace_sent": sent}] * 20 + [{}]}
            case "archive/latency-distribution" if "from" not in query and "to" not in query:
                assert query == {"population": "action"}, query
                return {"count": self.stored, "quality": "sketch"}
            case "archive/latency-distribution":
                assert query["population"] == "action" and when(query["from"]).strftime("%H:%M") == "03:01" and when(query["to"]).strftime("%H:%M") == "03:04", query
                return {"count": 22900, "errors": 3, "percentile_curve": [{"p": 50, "ms": 10}, {"p": 95, "ms": 40 + (number % 3) / 10}], "quality": "sketch", **self.latency}
            case "archive/resources":
                offset = int(query["offset"])
                rows = [{"timestamp": f"2026-01-02T03:0{i // 60}:{i % 60:02}Z", "cpu_process_pct": 99 if i < 60 or i > 290 else 20 * (1.05 if traced else 1) + number % 2 / 10} for i in range(300)]
                return {"resources": rows[offset:offset + 200], "total": len(rows)}
        raise AssertionError(path)


class MeasurementTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.out, self.controller = Path(directory.name) / "overhead.json", FakeController()
        clock = iter(range(10 ** 9))
        for patch in (mock.patch("trace_overhead.time.sleep"), mock.patch("trace_overhead.time.monotonic", lambda: next(clock))):
            patch.start()
            self.addCleanup(patch.stop)

    def measurement(self, **request):
        return Measurement(self.controller, {"vusers": 20, **request}, [ORIGIN], self.out, 10, 60, 10, say=lambda _: None)

    def test_ten_pairs_that_alternate(self):
        state = self.measurement(trace_context={"enabled": True}).measure({})
        runs = list(self.controller.requests.values())
        self.assertEqual(len(runs), 20)
        self.assertEqual(["trace_context" in r for r in runs], [True, False, False, True] * 5)
        self.assertEqual(runs[0]["trace_context"], {"enabled": True, "origins": [ORIGIN]})
        self.assertEqual({**runs[0], "name": 0, "trace_context": 0}, {**runs[1], "name": 0, "trace_context": 0})
        cpu, rate, p95 = (state["result"][m] for m in trace_overhead.MEASURES)
        # The warm-up and the end, at 99%, are left out.
        self.assertTrue(20 < cpu["without"] < 20.2 and 4 < cpu["low_pct"] < 5 < cpu["high_pct"] < 6, cpu)
        self.assertEqual((rate["change_pct"], rate["low_pct"], rate["high_pct"]), (0, 0, 0))
        self.assertTrue(p95["low_pct"] < 0 < p95["high_pct"], p95)
        self.assertEqual(json.loads(self.out.read_text()), state)

    def test_a_controller_in_another_zone(self):
        # As it writes them: its own offset, and no trailing zeros.
        self.controller.started, self.controller.ended = "2026-01-01T22:00:00.12-05:00", "2026-01-02T08:35:00+05:30"
        state = self.measurement().measure({})
        self.assertEqual({p[side]["seconds"] for p in state["pairs"] for side in ("on", "off")}, {229.9})
        for text, want in (("2026-01-02T03:00:00.123456-05:00", "2026-01-02T08:00:00.123456+00:00"), ("2026-01-02T03:00:00.12-05:00", "2026-01-02T08:00:00.120000+00:00"),
                           ("2026-01-02T03:00:00.123456789Z", "2026-01-02T03:00:00.123456+00:00"), ("2026-01-02T03:00:00Z", "2026-01-02T03:00:00+00:00")):
            with self.subTest(text=text):
                self.assertEqual(when(text).isoformat(), want)
        for text in ("2026-01-02T03:00:00", ""):
            with self.subTest(text=text), self.assertRaisesRegex(LabError, "as a time"):
                when(text)

    def test_without_a_limit_there_is_no_verdict(self):
        state = self.measurement().measure({})
        self.assertEqual({(r["limit_pct"], r["verdict"]) for r in state["result"].values()}, {(None, None)})
        text = "\n".join(trace_overhead.report(state)).lower()
        self.assertEqual(text.count("neither a pass nor a fail"), 3)
        self.assertNotRegex(text.replace("neither a pass nor a fail", ""), "pass|fail")
        # The pairs are not measured again to judge them.
        again = self.measurement().measure({"generator_cpu_pct": 10})
        self.assertEqual((len(self.controller.requests), again["result"]["generator_cpu_pct"]["verdict"], again["result"]["p95_ms"]["verdict"]), (20, "pass", None))

    def test_a_limit_needs_the_whole_interval(self):
        for measure, low, high, limit, want in (("generator_cpu_pct", 1, 3, 3, "pass"), ("generator_cpu_pct", 1, 3, 2, "inconclusive"), ("generator_cpu_pct", 2.5, 3, 2, "fail"),
                                                ("throughput_rps", -3, -1, 3, "pass"), ("throughput_rps", -3, -1, 2, "inconclusive"), ("throughput_rps", -3, -2.5, 2, "fail"), ("throughput_rps", 5, 9, 0, "pass")):
            with self.subTest(measure=measure, low=low, limit=limit):
                self.assertEqual(trace_overhead.verdict(measure, {"low_pct": low, "high_pct": high}, limit), want)
        self.assertEqual(trace_overhead.limits_of(["p95_ms=2.5"]), {"p95_ms": 2.5})
        for bad in (["p95_ms"], ["cpu=1"], ["p95_ms=-1"], ["p95_ms=nan"], ["p95_ms=1", "p95_ms=2"]):
            with self.subTest(bad=bad), self.assertRaisesRegex(LabError, "--limit"):
                trace_overhead.limits_of(bad)

    def test_the_interval(self):
        # Changes of 1 to 10%: mean 5.5, standard deviation 3.0277, t(9) 2.2622.
        pairs = [{"off": {"p95_ms": 100}, "on": {"p95_ms": 100 + i}} for i in range(1, 11)]
        changed = trace_overhead.change(pairs, "p95_ms")
        self.assertEqual((changed["change_pct"], changed["low_pct"], changed["high_pct"]), (5.5, 3.334, 7.666))
        for freedom, want in ((9, 2.2622), (19, 2.0930), (99, 1.9842)):
            self.assertAlmostEqual(trace_overhead.t_quantile(freedom), want, 3)

    def test_runs_that_do_not_differ_as_they_should(self):
        for state, message in (({"leaks": True}, "traceparent"), ({"sent": False}, "--origin"), ({"end": "FAILED"}, "ended as FAILED"),
                               ({"others": [{"id": "x", "name": "mine"}]}, "share the generator"),
                               ({"stored": 29000}, "29000 of 30000 requests"), ({"reported": 0}, "counts no requests"),
                               ({"latency": {"incomplete": True}}, "lost some"), ({"latency": {"quality": "scalar"}}, "no distribution"), ({"finalizing": 10 ** 6}, "not ready")):
            with self.subTest(message=message), self.assertRaisesRegex(LabError, message):
                self.controller = FakeController()
                vars(self.controller).update(state)
                self.measurement().measure({})
        self.assertFalse(self.out.exists())

    def test_an_interrupted_measurement_goes_on(self):
        self.controller.crash_at = 6
        with self.assertRaises(KeyboardInterrupt):
            self.measurement().measure({})
        self.assertEqual(self.controller.aborted, ["run-6"])
        half = json.loads(self.out.read_text())
        self.assertEqual((len(half["pairs"]), half["result"]), (2, None))
        state = self.measurement().measure({})
        self.assertEqual((len(state["pairs"]), len(self.controller.requests)), (10, 22))
        with self.assertRaisesRegex(LabError, "not of this load"):
            self.measurement(vusers=21).measure({})

    def test_fewer_than_ten_pairs_are_refused(self):
        argv = ["trace_overhead", "--run-request", "x", "--origin", ORIGIN, "--out", "y", "--pairs", "9"]
        with mock.patch("sys.argv", argv), contextlib.redirect_stderr(io.StringIO()) as said, self.assertRaises(SystemExit):
            trace_overhead.main()
        self.assertIn("10 or more", said.getvalue())


if __name__ == "__main__":
    unittest.main()
