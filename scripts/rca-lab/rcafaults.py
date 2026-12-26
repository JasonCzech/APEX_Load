#!/usr/bin/env python3
"""Put faults into the root-cause lab, prove they took hold, and take them out.

    rcafaults.py list
    rcafaults.py apply KIND [--set name=value ...] [--with-others]
    rcafaults.py clear [KIND]
    rcafaults.py cycle [KIND ...] [--times 3]

Whether a fault holds is read from outside the product: the kernel's counters in the
lab's node, PostgreSQL's and Kafka's own tools, the processes' own counters, and what a
client of the gateway sees. The probe measures before the fault, after it was put in and
after it was cleared, and the journal keeps all three. The analysis engine, its evidence
and Prometheus have no part in it.

One fault is not the system's: `generator` limits the CPU of the load generator's
container, which RCALAB_GENERATOR names.

A fault shows by its effect, and lasts by its cause: once it was seen to work, it is there
for as long as what was put in is still in. How slow clients are by then says nothing
about that, since queues fill and cold services get warm.
"""
from __future__ import annotations

import argparse
import concurrent.futures
import dataclasses
import os
import re
import time
from typing import Callable

from rcamanifests import NAMESPACE
from rcalab import CPU_PERIOD_US, LEAST_QUOTA_US, WARM_MS, Lab, LabError, utc

SETTLE = 3        # seconds between two looks
HOLD_WAIT = 60    # seconds a fault may take to show
CLEAR_WAIT = 150  # seconds its effect may take to go, a cold service's warm-up included
CPU_WINDOW = 5
WARM_SLACK_MS = 20  # how much slower than before it a restarted service may be, and be warm
CONTROL_SLACK_MS = 100  # how much slower than before it a control may get
FELT_MS = 20      # how much slower a client is served at least, for there to be a symptom: about what the engine takes for one
MAX_SKEW_MS = 1000  # between this host's clock, which times the faults, and the node's, which times the metrics
RUN_WINDOW = 20   # seconds in which a run's own requests have to show a fault that load decides
RUN_LIMITED_SHARE = 0.1  # of all requests, which the quota refuses
RUN_WAITED_SHARE = 0.1   # seconds each second that requests wait for a database connection
LEAST_BEHIND = 3  # messages
THROTTLED_SHARE = 0.3   # of the generator's periods; the engine calls a run suspect from 0.1
NETEM = ("tc", "qdisc", "show", "dev", "eth0")


# --- what the probes read ---------------------------------------------------------------

def _during(lab: Lab, load: tuple, look: Callable[[], object]) -> tuple[dict, list]:
    """Look, again and again, for as long as a burst of requests lasts, and once at least."""
    with concurrent.futures.ThreadPoolExecutor(1) as pool:
        burst = pool.submit(lab.burst, *load)
        seen = [look()]
        while not burst.done():
            seen.append(look())
        return burst.result(), seen


def _samples(text: str, name: str) -> float:
    """The sum of a metric's series in a process's own exposition."""
    values = re.findall(rf"^{name}(?:{{[^\n]*}})? ([^ \n]+)", text, re.MULTILINE)
    if not values:
        raise LabError(f"{name} was not exposed")
    return sum(map(float, values))


def cpu(lab: Lab, _params: dict) -> dict:
    root = f"/proc/{lab.pid('service')}/root/sys/fs/cgroup/"

    def read() -> tuple[float, dict]:
        lines = lab.node("cat", root + "cpu.stat").split("\n")
        return time.monotonic(), {key: int(value) for key, value in (line.split() for line in lines if line)}
    quota, period = lab.node("cat", root + "cpu.max").split()
    if quota == "max":
        raise LabError("the service has no CPU limit")
    began, first = read()
    time.sleep(CPU_WINDOW)
    ended, last = read()
    limit = int(quota) / int(period)
    return {**client(lab, _params), "cpu_of_limit": round((last["usage_usec"] - first["usage_usec"]) / 1e6 / (ended - began) / limit, 3),
            "throttled_periods": last["nr_throttled"] - first["nr_throttled"]}


def collector(lab: Lab, _params: dict) -> dict:
    name = "go_cpu_classes_gc_total_cpu_seconds_total"
    began, first = time.monotonic(), _samples(lab.scrape("service"), name)
    # The collector's work may take the service to its CPU limit, which is then no error.
    seen = cpu(lab, _params)
    last, ended = _samples(lab.scrape("service"), name), time.monotonic()
    return {**seen, "gc_cpu_cores": round((last - first) / (ended - began), 4)}


def pool(lab: Lab, _params: dict) -> dict:
    burst = lab.burst("GET", "/catalog", 40, 20)
    sessions = lab.psql("SELECT count(*) FROM pg_stat_activity WHERE application_name = 'apexrca-service'")
    return {**burst, "database_sessions": int(sessions)}


def lock(lab: Lab, _params: dict) -> dict:
    waiting = ("SELECT count(*) FROM pg_stat_activity w WHERE w.application_name = 'apexrca-service' AND EXISTS "
               "(SELECT 1 FROM pg_stat_activity h WHERE h.pid = ANY(pg_blocking_pids(w.pid)) AND h.application_name = 'apexrca-lock')")
    burst, seen = _during(lab, ("POST", "/orders", 20, 10), lambda: int(lab.psql(waiting)))
    return {**burst, "blocked_sessions": max(seen)}


def pod_and_client(lab: Lab, _params: dict) -> dict:
    return {**lab.burst("GET", "/catalog", 10, 2), "pod_uid": lab.pod("service")["metadata"]["uid"]}


def behind(lab: Lab) -> int:
    """How many messages the consumer has yet to deal with, as Kafka says."""
    text = lab.kubectl("exec", "kafka-0", "--", "/opt/kafka/bin/kafka-consumer-groups.sh", "--bootstrap-server", "localhost:9092",
                       "--describe", "--group", "fulfilment", timeout=30)
    rows = [line.split() for line in text.splitlines() if line.strip()]
    header = next((row for row in rows if "LAG" in row), None)
    lags = [row[header.index("LAG")] for row in rows if header and row is not header and "fulfilments" in row]
    if not lags:
        raise LabError("Kafka does not describe the consumer's group")
    return sum(int(value) for value in lags if value.isdigit())


def lag(lab: Lab, _params: dict) -> dict:
    burst, seen = _during(lab, ("POST", "/fulfil", 20, 10), lambda: behind(lab))
    return {**burst, "messages_behind": max(seen)}


def client(lab: Lab, _params: dict) -> dict:
    return lab.burst("GET", "/catalog", 20, 2)


def refused(lab: Lab, _params: dict) -> dict:
    burst = lab.burst("GET", "/catalog", 100, 20)
    return {**burst, "refused_share": round(burst["statuses"].get("429", 0) / 100, 3)}


def amplification(lab: Lab, _params: dict) -> dict:
    def answered() -> list[float]:
        return [_samples(lab.scrape(app), "http_requests_total") for app in ("gateway", "service")]
    lab.burst("GET", "/catalog", 5, 5)  # so that both have a count to read
    first = answered()
    burst = lab.burst("GET", "/catalog", 100, 10)
    gateway, service = (after - before for before, after in zip(first, answered()))
    return {**burst, "calls_per_request": round(service / gateway, 2)}


def network(lab: Lab, _params: dict) -> dict:
    burst = client(lab, _params)
    text = lab.node("nsenter", "-t", str(lab.pid("service")), "-n", "tc", "-s", *NETEM[1:])
    # Each discipline's lines run up to the next one's.
    delayed = next((part for part in text.split("qdisc ") if part.startswith("netem ")), "")
    counted = re.search(r"Sent \d+ bytes (\d+) pkt \(dropped (\d+)", delayed)
    return {**burst, "delayed_packets": int(counted[1]) if counted else 0, "dropped_packets": int(counted[2]) if counted else 0}


def quiet(lab: Lab, _params: dict) -> dict:
    settings = {f"{app}.{name}": value for app in ("gateway", "service", "consumer", "exporter")
                for name, value in lab.admin(app, "get").items() if value}
    return {**network(lab, _params), "settings": settings}


def generator(lab: Lab, _params: dict) -> dict:
    """What the kernel gave the load generator, and how the system answers somebody else."""
    burst, container = client(lab, _params), lab.generator()
    began, first = time.monotonic(), lab.generator_cpu(container["id"])
    time.sleep(CPU_WINDOW)
    last, ended = lab.generator_cpu(container["id"]), time.monotonic()
    grown = {name: last.get(name, 0) - first.get(name, 0) for name in ("usage_usec", "nr_periods", "nr_throttled")}
    return {**burst, "container": container["id"], "container_started_at": container["started_at"], "quota_us": container["quota_us"],
            "cpu_cores": round(grown["usage_usec"] / 1e6 / (ended - began), 4),
            "throttled_share": round(grown["nr_throttled"] / grown["nr_periods"], 3) if grown["nr_periods"] else 0.0}


def generator_quota(before: dict, params: dict) -> int:
    """The limit, in microseconds of each period: a share of what the generator used."""
    quota = int(before["cpu_cores"] * CPU_PERIOD_US * params["cpu_percent_of_used"] / 100)
    if before["quota_us"]:
        raise LabError("the load generator has a CPU limit already")
    if quota < LEAST_QUOTA_US:
        raise LabError(f"the load generator uses {before['cpu_cores']} of a CPU, too little to limit: have it run steady load first, or more of it")
    return quota


def slower(before: dict, now: dict, ms: float) -> bool:
    """Whether a client waits that much longer, by the median of what succeeded."""
    return before["median_ms"] is not None and now["median_ms"] is not None and now["median_ms"] >= before["median_ms"] + ms


def felt(before: dict, now: dict) -> bool:
    """Whether a client is served slower, or fails where it did not: without that there is
    no symptom, and an analysis that names no cause is right."""
    def failing(seen: dict) -> int:
        return sum(n for status, n in seen["statuses"].items() if status == "0" or status >= "400")
    return slower(before, now, FELT_MS) or failing(now) > failing(before)


# --- what a run's own requests meet --------------------------------------------------------
# A probe's burst is more than most runs send, so it can fill a queue or go over a quota
# that the run never does. These look on while only the run sends anything.

def _grown(lab: Lab, app: str, *names: str) -> tuple[float, ...]:
    first, began = lab.scrape(app), time.monotonic()
    time.sleep(RUN_WINDOW)
    last, spent = lab.scrape(app), time.monotonic() - began
    return (*(_samples(last, name) - _samples(first, name) for name in names), spent)


def run_limited(lab: Lab) -> tuple[bool, dict]:
    refused_, requests, spent = _grown(lab, "gateway", "gateway_rate_limit_rejections_total", "http_requests_total")
    share = refused_ / requests if requests > 0 else 0.0
    return share >= RUN_LIMITED_SHARE, {"requests_per_second": round(requests / spent, 2), "refused_share": round(share, 3)}


def run_waited(lab: Lab) -> tuple[bool, dict]:
    waited, spent = _grown(lab, "service", "db_pool_wait_seconds_total")
    return waited / spent >= RUN_WAITED_SHARE, {"pool_wait_seconds_per_second": round(waited / spent, 3)}


def run_behind(lab: Lab) -> tuple[bool, dict]:
    seen, ends = [behind(lab)], time.monotonic() + RUN_WINDOW
    while time.monotonic() < ends:
        time.sleep(SETTLE)
        seen.append(behind(lab))
    return max(seen) >= LEAST_BEHIND, {"messages_behind": max(seen)}


# --- the faults ---------------------------------------------------------------------------

@dataclasses.dataclass(frozen=True)
class Fault:
    about: str
    target: str
    params: dict
    # What a sound analysis may name: any of them is right.
    expected: tuple
    measure: Callable[[Lab, dict], dict]
    # Whether a measurement shows the fault, given the one from before it.
    holds: Callable[[dict, dict, dict], bool]
    # The apps whose settings the parameters are; none for a fault put in another way.
    settings: dict = dataclasses.field(default_factory=dict)
    # What a client is answered because of it, besides 200.
    answers: tuple = ()
    # What it is known to bring about besides, each a signature and the app it is about:
    # naming that there too is not wrong.
    consequences: tuple = ()
    # Whether the run's own requests meet it, for one that depends on how many there are.
    in_run: Callable[[Lab], tuple[bool, dict]] | None = None
    # Whether what holds checks says nothing of clients, so that felt has to as well.
    unseen: bool = False


FAULTS = {
    "cpu": Fault("busy loops in the service, up to its CPU limit", "service", {"cpu_workers": 4},
                 ("resource_pressure", "cpu_throttling"), cpu,
                 lambda _b, n, _p: n["cpu_of_limit"] >= 0.9 and n["throttled_periods"] > 0, {"service": ("cpu_workers",)}, unseen=True),
    "gc": Fault("allocation churn under a low heap limit", "service", {"gc_live_mib": 64, "gc_churn_mib": 100},
                ("garbage_collection",), collector,
                lambda _b, n, _p: n["gc_cpu_cores"] >= 0.1, {"service": ("gc_live_mib", "gc_churn_mib")},
                # It retains memory, and marks it many times a second under a limit of half a CPU.
                consequences=(("resource_pressure", "service"), ("cpu_throttling", "service")), unseen=True),
    "pool": Fault("a small database pool whose connections are held", "service", {"pool_max": 2, "pool_hold_ms": 200},
                  ("pool_exhaustion",), pool,
                  lambda b, n, p: n["database_sessions"] <= p["pool_max"] and slower(b, n, p["pool_hold_ms"]), {"service": ("pool_max", "pool_hold_ms")},
                  # Over what the connections serve, requests queue until the gateway gives up on them and asks again.
                  consequences=(("retries", "gateway"),), in_run=run_waited),
    "lock": Fault("transactions that hold every stock row", "postgres", {"lock_hold_ms": 2000},
                  ("database_wait",), lock,
                  lambda b, n, p: n["blocked_sessions"] > 0 and slower(b, n, p["lock_hold_ms"] / 10), {"exporter": ("lock_hold_ms",)},
                  # Orders that wait hold the service's connections.
                  consequences=(("pool_exhaustion", "service"),)),
    "restart": Fault("the service's pod is deleted, and the new one warms up slowly", "service", {},
                     ("cold_start",), pod_and_client,
                     lambda b, n, _p: n["pod_uid"] != b["pod_uid"] and slower(b, n, 100),
                     # While there is no pod the gateway's calls fail, and it makes them again.
                     consequences=(("retries", "gateway"),)),
    "consumer_lag": Fault("the consumer takes longer over each message", "consumer", {"consumer_delay_ms": 500},
                          ("consumer_lag",), lag,
                          lambda b, n, p: n["messages_behind"] >= LEAST_BEHIND and slower(b, n, p["consumer_delay_ms"]), {"consumer": ("consumer_delay_ms",)},
                          # A request that waited 10 s gets a 504, and the gateway makes it again.
                          consequences=(("retries", "gateway"),), in_run=run_behind),
    "rate_limit": Fault("the gateway refuses what is over a quota", "gateway", {"quota_rps": 20},
                        ("rate_limited",), refused,
                        lambda _b, n, _p: n["refused_share"] >= 0.3, {"gateway": ("quota_rps",)}, ("429",), in_run=run_limited),
    "retry_storm": Fault("the service fails a share of calls and the gateway keeps trying", "service", {"fail_percent": 60, "retry_attempts": 5},
                         ("retries",), amplification,
                         lambda _b, n, _p: n["calls_per_request"] >= 1.5, {"service": ("fail_percent",), "gateway": ("retry_attempts",)}, ("503",), unseen=True),
    "network_db": Fault("delay and loss from the service to the database", "service", {"netem_delay_ms": 50, "netem_loss_percent": 5},
                        ("network_loss",), network,
                        lambda b, n, p: n["delayed_packets"] > 0 and n["dropped_packets"] > 0 and slower(b, n, 0.8 * p["netem_delay_ms"])),
    "downstream": Fault("the service takes longer over each answer", "service", {"delay_ms": 300},
                        ("downstream_slowdown",), client,
                        lambda b, n, p: slower(b, n, 0.8 * p["delay_ms"]), {"service": ("delay_ms",)}),
    "payload": Fault("larger catalog answers", "service", {"payload_kib": 512},
                     ("payload_growth",), client,
                     lambda _b, n, p: (n["mean_bytes"] or 0) >= 0.9 * 1024 * p["payload_kib"], {"service": ("payload_kib",)}, unseen=True),
    # A control too: the system is well, and what it is measured with is not.
    "generator": Fault("the load generator gets half of the CPU it needs, and the system is left alone", "generator", {"cpu_percent_of_used": 50},
                       ("load_generator",), generator,
                       lambda b, n, _p: n["throttled_share"] >= THROTTLED_SHARE and n["statuses"] == {"200": 20} and not slower(b, n, CONTROL_SLACK_MS)),
    # A control is a stretch of time in which nothing was wrong.
    "healthy": Fault("nothing: a control", "none", {}, (), quiet,
                     lambda b, n, _p: not n["settings"] and not n["delayed_packets"] and n["statuses"] == {"200": 20}
                     and n["median_ms"] < WARM_MS and not slower(b, n, CONTROL_SLACK_MS)),
}


# Those that say the system itself is well, so that no other fault may be in force.
ALONE = ("healthy", "generator")


def netem(lab: Lab, delay_ms: int, loss_percent: int) -> None:
    """Delay and drop what the service sends to PostgreSQL's port, and nothing else it sends."""
    tc = ["nsenter", "-t", str(lab.pid("service")), "-n", "tc"]
    lab.node(*tc, "qdisc", "add", "dev", "eth0", "root", "handle", "1:", "prio", "bands", "4")
    lab.node(*tc, "qdisc", "add", "dev", "eth0", "parent", "1:4", "handle", "40:", "netem", "delay", f"{delay_ms}ms", "loss", f"{loss_percent}%")
    lab.node(*tc, "filter", "add", "dev", "eth0", "parent", "1:0", "protocol", "ip", "prio", "1", "u32",
             "match", "ip", "protocol", "6", "0xff", "match", "ip", "dport", "5432", "0xffff", "flowid", "1:4")


def put_in(lab: Lab, kind: str, params: dict, before: dict) -> None:
    fault = FAULTS[kind]
    for app, names in fault.settings.items():
        lab.admin(app, "set", *(f"{name}={params[name]}" for name in names))
    if kind == "restart":
        lab.kubectl("delete", "pod", lab.pod("service")["metadata"]["name"], "--wait=false")
    elif kind == "network_db":
        netem(lab, params["netem_delay_ms"], params["netem_loss_percent"])
    elif kind == "generator":
        lab.limit_generator(before["container"], generator_quota(before, params))


def take_out(lab: Lab, entry: dict) -> None:
    kind = entry["kind"]
    fault = FAULTS[kind]
    for app, names in fault.settings.items():
        lab.admin(app, "set", *(name + "=0" for name in names))
    if kind == "network_db":
        tc = ["nsenter", "-t", str(lab.pid("service")), "-n"]
        # A pod that was replaced has a network of its own, with nothing to remove.
        if "qdisc prio 1:" in lab.node(*tc, *NETEM):
            lab.node(*tc, "tc", "qdisc", "del", "dev", "eth0", "root")
    elif kind == "generator":
        lab.limit_generator(entry["evidence"]["before"]["container"], 0)


def look_until(look: Callable[[], dict], good: Callable[[dict], bool], wait: float, once: bool = False) -> tuple[bool, dict]:
    """Look until what is seen is good, or once: then the first look that sees anything
    decides, whatever would come after. A look that fails says neither."""
    deadline = time.monotonic() + wait
    while True:
        try:
            seen = look()
            if good(seen):
                return True, seen
            if once:
                return False, seen
        except LabError as err:
            seen = {"error": str(err)}
        if time.monotonic() > deadline:
            return False, seen
        time.sleep(SETTLE)


def answering(seen: dict, before: dict, others: list[dict]) -> bool:
    """Whether clients are answered as well as they can be: with 200, and otherwise only
    as the other faults in force have it, or as they were with those before this one.
    A system that answers nothing does not show a fault, and is not well either."""
    expected = {"200"}
    if others:
        expected |= before.get("statuses", {}).keys() | {status for o in others for status in FAULTS[o["kind"]].answers}
    return "200" in seen["statuses"] and seen["statuses"].keys() <= expected


def undisturbed(lab: Lab, entry: dict) -> bool:
    """Whether every container is the one that ran when the fault was verified, but for
    those a planned restart replaced since. A setting does not survive its process."""
    replaced = {f["target"] for f in lab.journal() if f["kind"] == "restart" and f["id"] != entry["id"] and f["applied_at"] >= entry["applied_at"]}
    then, now = entry["evidence"].get("containers", {}), lab.containers()
    return all(now.get(app) == ids for app, ids in then.items() if app not in replaced)


def cause(lab: Lab, entry: dict) -> dict:
    """What there is now of what was put in, read where it was put."""
    kind, seen = entry["kind"], {}
    for app, names in FAULTS[kind].settings.items():
        now = lab.admin(app, "get")
        seen |= {name: now.get(name) for name in names}
    if kind == "network_db":
        shown = lab.node("nsenter", "-t", str(lab.pid("service")), "-n", *NETEM)
        seen = {name: value for name, value in entry["parameters"].items() if "qdisc netem 40:" in shown}
    elif kind == "generator":
        before, now = entry["evidence"]["before"], lab.generator()
        same = now["started_at"] == before["container_started_at"] and now["quota_us"] == generator_quota(before, entry["parameters"])
        seen = entry["parameters"] if same else {}
    return {"in_force": seen, "undisturbed": undisturbed(lab, entry)}


def lasted(entry: dict, seen: dict) -> bool:
    """Whether a fault that was verified is still there, by its cause alone. Of a restart,
    whose effect fades by itself, there is only that nothing else restarted."""
    return seen["undisturbed"] and seen["in_force"] == entry["parameters"]


def parameters(kind: str, changes: list[str]) -> dict:
    params = dict(FAULTS[kind].params)
    for change in changes:
        name, _, value = change.partition("=")
        if name not in params or not re.fullmatch(r"[1-9][0-9]{0,5}", value):
            raise LabError(f"{change!r}: {kind} takes {', '.join(params) or 'no parameters'}, each a whole number over 0")
        params[name] = int(value)
    if params.get("cpu_percent_of_used", 0) >= 100:
        raise LabError("cpu_percent_of_used must be under 100, or it limits nothing")
    return params


def open_faults(lab: Lab) -> list[dict]:
    return [f for f in lab.journal() if f["cleared_at"] is None]


def in_step(lab: Lab) -> float:
    """By how many milliseconds the node's clock is ahead of this host's; more than a little
    and a fault's times say nothing of when the metrics changed."""
    skew = round(lab.clock_skew_ms())
    if abs(skew) > MAX_SKEW_MS:
        raise LabError(f"the node's clock is {skew} ms ahead of this host's, and at most {MAX_SKEW_MS} ms either way will do: restart Docker, or wait until it is set")
    return skew


def apply(lab: Lab, kind: str, changes: list[str], with_others: bool = False, before_it: Callable[[], None] = lambda: None, unfelt: bool = False) -> dict:
    """Put a fault in and verify it. before_it is called when all is ready for it. One that
    is to be unfelt is verified only while no client notices it."""
    fault, params, others = FAULTS[kind], parameters(kind, changes), open_faults(lab)
    if others and (not with_others or kind in ALONE or any(o["kind"] in (kind, *ALONE) for o in others)):
        raise LabError("already in force: " + ", ".join(o["kind"] for o in others))
    if kind == "restart" and any(o["target"] == "service" for o in others):
        raise LabError("a restart would undo the faults the service already has")
    skew = in_step(lab)
    before = fault.measure(lab, params)
    if fault.holds(before, before, params) != (kind == "healthy") or not others and not answering(before, before, []):
        raise LabError(f"the system is not well before the fault: {before}")
    if kind == "generator":
        generator_quota(before, params)  # Whether there is one, before anything is recorded.
    before_it()
    number = len(lab.journal()) + 1
    entry = {"id": f"{lab.owned['run_id']}-{number:04d}", "kind": kind, "target": fault.target, "parameters": params,
             "expected_signatures": list(fault.expected),
             "expected_consequences": [{"signature": signature, "target_entity": f"workload:{NAMESPACE}/{app}"} for signature, app in fault.consequences],
             "unfelt": unfelt, "applied_at": utc(), "cleared_at": None,
             "verified": False, "clear_verified": False, "clock_skew_ms": [skew], "evidence": {"before": before}}

    def shows(seen: dict) -> bool:
        if not fault.holds(before, seen, params):
            return False
        return not felt(before, seen) if unfelt else not fault.unseen or felt(before, seen)
    # Recorded first: a fault that is in force is always in the journal.
    lab.save_fault(entry)
    try:
        put_in(lab, kind, params, before)
        entry["verified"], entry["evidence"]["during"] = look_until(
            lambda: fault.measure(lab, params), shows, HOLD_WAIT, once=kind == "healthy")
        if entry["verified"]:
            entry["evidence"]["containers"] = lab.containers()
        lab.save_fault(entry)
    except BaseException as err:
        entry["verified"], entry["error"] = False, str(err) or type(err).__name__
        lab.save_fault(entry)
        clear(lab, entry)
        raise
    if not entry["verified"]:
        during = entry["evidence"]["during"]
        noticed = unfelt and "error" not in during and fault.holds(before, during, params)
        entry["error"] = "a client noticed the fault, which was to be unfelt" if noticed else "the fault did not show"
        clear(lab, entry)
        raise LabError(f"{kind} {'was noticed by a client' if noticed else 'did not show'} and was cleared: {during}")
    return entry


def meets_run(lab: Lab, entry: dict) -> bool:
    """Whether a run's own requests meet a fault that load decides. Any other they meet by
    being made. Called while nothing but the run sends anything."""
    look = FAULTS[entry["kind"]].in_run
    if look is None:
        return True
    met, entry["evidence"]["in_run"] = look(lab)
    if not met:
        entry["verified"], entry["error"] = False, f"the run's own load did not meet the fault: {entry['evidence']['in_run']}"
    lab.save_fault(entry)
    return met


def clear(lab: Lab, entry: dict, check: bool = True) -> dict:
    """Take a fault out. One that cannot be taken out stays open in the journal. One that
    was gone already, or whose system restarted meanwhile, is no longer verified."""
    kind, params, before = entry["kind"], entry["parameters"], entry["evidence"]["before"]
    holds = FAULTS[kind].holds
    if check and entry["verified"] and kind != "healthy":
        entry["verified"], entry["evidence"]["until"] = look_until(
            lambda: cause(lab, entry), lambda seen: lasted(entry, seen), HOLD_WAIT, once=True)
        if not entry["verified"]:
            entry["error"] = "the fault was gone, or a container had restarted, before it was taken out"
            lab.save_fault(entry)
    take_out(lab, entry)
    # Nothing ends a restart but the warm-up, so it is over once that is seen to be.
    if kind != "restart":
        entry["cleared_at"] = utc()
        lab.save_fault(entry)
    others = [f for f in open_faults(lab) if f["id"] != entry["id"]]

    def gone(seen: dict) -> bool:
        if kind == "healthy":
            return holds(before, seen, params) and undisturbed(lab, entry)
        # A warm-up fades: under what shows a restart, much of it can still be to come.
        warm = kind != "restart" or not slower(before, seen, WARM_SLACK_MS)
        return warm and not holds(before, seen, params) and answering(seen, before, others)
    entry["clear_verified"], entry["evidence"]["after"] = look_until(
        lambda: FAULTS[kind].measure(lab, params), gone, CLEAR_WAIT, once=kind == "healthy")
    entry["clear_verified_at"] = utc()
    if check and entry["verified"]:
        try:
            entry.setdefault("clock_skew_ms", []).append(in_step(lab))
        except LabError as err:
            entry["verified"], entry["error"] = False, str(err)
    entry["cleared_at"] = entry["cleared_at"] or entry["clear_verified_at"]
    lab.save_fault(entry)
    return entry


def cycle(lab: Lab, kinds: list[str], times: int, say=print) -> list[str]:
    """Put every fault in and take it out, so many times; the kinds that failed once."""
    failed = []
    for turn in range(1, times + 1):
        for kind in kinds:
            try:
                entry = clear(lab, apply(lab, kind, []))
                ok = entry["verified"] and entry["clear_verified"]
                say(f"{turn}/{times} {kind}: " + ("showed and cleared" if ok else "showed, and did NOT stay or clear"))
            except LabError as err:
                ok = False
                say(f"{turn}/{times} {kind}: FAILED: {err}")
            if not ok and kind not in failed:
                failed.append(kind)
    return failed


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("list", help="the faults, their parameters and the signatures expected of them")
    one = commands.add_parser("apply", help="put a fault in and verify it")
    one.add_argument("kind", choices=FAULTS)
    one.add_argument("--set", action="append", default=[], metavar="NAME=VALUE")
    one.add_argument("--with-others", action="store_true", help="while another fault is in force")
    out = commands.add_parser("clear", help="take out a fault, or all of them, and verify that it is gone")
    out.add_argument("kind", nargs="?", choices=FAULTS)
    each = commands.add_parser("cycle", help="put in and take out every fault, several times")
    each.add_argument("kinds", nargs="*", metavar="KIND")
    each.add_argument("--times", type=int, default=3)
    args = parser.parse_args()
    if args.command == "list":
        for kind, fault in FAULTS.items():
            settings = " ".join(f"{name}={value}" for name, value in fault.params.items())
            print(f"{kind:13} {fault.target:9} {fault.about} [{settings}] -> {' or '.join(fault.expected) or 'no signature'}")
        return
    lab = Lab()
    try:
        with lab.lock():
            if not lab.nodes() or not lab.owned["ready"]:
                raise LabError("the lab is not running: rcalab.py up")
            if args.command == "apply":
                entry = apply(lab, args.kind, args.set, args.with_others)
                print(f"{entry['applied_at']} {entry['kind']} verified: {entry['evidence']['during']}")
            elif args.command == "clear":
                chosen = [f for f in open_faults(lab) if args.kind in (None, f["kind"])]
                if not chosen:
                    raise LabError("nothing to clear")
                # The last one in first: each was measured with those before it in force.
                chosen = [clear(lab, f) for f in reversed(chosen)]
                late, lost = [f["kind"] for f in chosen if not f["clear_verified"]], [f["kind"] for f in chosen if not f["verified"]]
                if late:
                    raise LabError("taken out, but the effect had not gone: " + ", ".join(late))
                if lost:
                    raise LabError("cleared, but it had not lasted until then, so it is no label: " + ", ".join(lost))
                print("cleared " + ", ".join(f["kind"] for f in chosen))
            else:
                unknown = [kind for kind in args.kinds if kind not in FAULTS]
                if unknown or args.times < 1:
                    raise LabError("unknown kind: " + ", ".join(unknown) if unknown else "--times must be 1 or more")
                kinds = args.kinds or list(FAULTS)
                if not args.kinds and not os.environ.get("RCALAB_GENERATOR"):
                    kinds.remove("generator")
                    print("generator: left out, as RCALAB_GENERATOR names no container")
                failed = cycle(lab, kinds, args.times)
                if failed:
                    raise LabError("not every time: " + ", ".join(failed))
    except LabError as err:
        raise SystemExit(f"rcafaults: {err}") from None


if __name__ == "__main__":
    main()
