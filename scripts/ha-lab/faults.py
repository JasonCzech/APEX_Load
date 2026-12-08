#!/usr/bin/env python3
"""Fault-injection primitives for the Docker HA lab.

Every primitive acts only on containers and networks of the lab compose
project, is safe to repeat, and appends a UTC-stamped record (including what it
observed afterwards) to the lab event journal ($HALAB_EVENTS).

Usage: faults.py <primitive> [args]     (faults.py --help lists them)

Links are named <controller>:<link>, for example `controller-1:pg`,
`controller-2:redis`, `controller-1:gen-3`, `controller-3:all-gen` or
`controller-1:all`. Each controller reaches PostgreSQL, Redis and every
generator only through its own toxiproxy instance, so a link fault affects that
one controller.

Packet-level loss uses `tc netem` on the controller's own interface (true
packet loss, both directions on that interface). Toxiproxy cannot drop
individual packets of a TCP stream, so `conn-loss` is the stream-level
alternative: that share of connections is black-holed.
"""
from __future__ import annotations

import argparse
import sys
import time

import halab
from halab import LabError


def _state(service: str) -> dict:
    state = halab.container_state(service)
    return {k: state.get(k) for k in ("status", "running", "paused", "restart_count", "exit_code")}


def _done(kind: str, verified: bool, **fields) -> dict:
    event = halab.record_event("fault", fault=kind, verified=verified, **fields)
    print(f"{event['utc']} {kind} verified={verified} " + " ".join(f"{k}={v}" for k, v in fields.items()))
    return event


def _service(name: str) -> str:
    known = halab.ALL_CONTROLLERS + halab.GENERATORS + ("postgres", "redis", "target", "sinks", "edge",
                                                        "toxiproxy-1", "toxiproxy-2", "toxiproxy-3", "toxiproxy-4")
    if name not in known:
        raise LabError(f"not a lab service: {name!r}")
    return name


# --- process faults -----------------------------------------------------------------

def kill(service: str) -> dict:
    """SIGKILL the container's processes. Compose restart policy does not apply to `docker kill`."""
    halab.run(["docker", "kill", "--signal", "KILL", halab.container(_service(service))], check=False)
    state = _state(service)
    return _done("kill", state["running"] is False, service=service, state=state)


def term(service: str, grace: int = 45) -> dict:
    """SIGTERM with a grace period, then SIGKILL (what a rolling update or drain does)."""
    started = time.time()
    halab.run(["docker", "stop", "--time", str(grace), halab.container(_service(service))], timeout=grace + 30, check=False)
    state = _state(service)
    return _done("term", state["running"] is False, service=service, grace=grace,
                 stop_seconds=round(time.time() - started, 2), state=state)


def pause(service: str) -> dict:
    """Freeze every process in the container (cgroup freezer; the container analogue of SIGSTOP)."""
    halab.run(["docker", "pause", halab.container(_service(service))], check=False)
    state = _state(service)
    return _done("pause", state["paused"] is True, service=service, state=state)


def unpause(service: str) -> dict:
    halab.run(["docker", "unpause", halab.container(_service(service))], check=False)
    state = _state(service)
    return _done("unpause", state["paused"] is False and state["running"] is True, service=service, state=state)


def start(service: str) -> dict:
    halab.run(["docker", "start", halab.container(_service(service))], check=False)
    state = _state(service)
    return _done("start", state["running"] is True, service=service, state=state)


def restart(service: str, grace: int = 10) -> dict:
    halab.run(["docker", "restart", "--time", str(grace), halab.container(_service(service))], timeout=grace + 60, check=False)
    state = _state(service)
    return _done("restart", state["running"] is True, service=service, state=state)


# --- link faults (toxiproxy) -----------------------------------------------------

def _split(link: str) -> tuple[str, list[str]]:
    controller, sep, name = link.partition(":")
    if not sep:
        raise LabError("links are written <controller>:<link>, for example controller-1:pg")
    halab.controller_index(controller)
    return controller, halab.expand_links(name)


def _add_toxic(controller: str, proxy: str, name: str, kind: str, attributes: dict, toxicity: float = 1.0) -> None:
    for stream in ("upstream", "downstream"):
        toxic = f"{name}_{stream}"
        halab.toxiproxy(controller, "DELETE", f"/proxies/{proxy}/toxics/{toxic}")
        status, body = halab.toxiproxy(controller, "POST", f"/proxies/{proxy}/toxics", {
            "name": toxic, "type": kind, "stream": stream, "toxicity": toxicity, "attributes": attributes,
        })
        if status != 200:
            raise LabError(f"toxiproxy refused {kind} on {controller}:{proxy} ({status}): {body}")


def _toxic_present(controller: str, proxies: list[str], name: str) -> bool:
    state = halab.proxy_state(controller)
    return all(any(t.startswith(name + "_") for t in state[p]["toxics"]) for p in proxies)


def partition(link: str, mode: str = "blackhole") -> dict:
    """Cut a controller's link. blackhole: bytes vanish and connections hang (a partition).
    refuse: the proxy stops listening, so connections reset and new ones are refused (a dead peer)."""
    controller, proxies = _split(link)
    for proxy in proxies:
        if mode == "refuse":
            halab.toxiproxy(controller, "POST", f"/proxies/{proxy}", {"enabled": False})
        else:
            _add_toxic(controller, proxy, "partition", "timeout", {"timeout": 0})
    state = halab.proxy_state(controller)
    if mode == "refuse":
        verified = all(state[p]["enabled"] is False for p in proxies)
    else:
        verified = _toxic_present(controller, proxies, "partition")
    return _done("partition", verified, link=link, mode=mode, proxies={p: state[p] for p in proxies})


def latency(link: str, ms: int, jitter: int = 0) -> dict:
    """Delay every chunk on the link, both directions, by ms (± jitter)."""
    controller, proxies = _split(link)
    for proxy in proxies:
        _add_toxic(controller, proxy, "latency", "latency", {"latency": ms, "jitter": jitter})
    return _done("latency", _toxic_present(controller, proxies, "latency"), link=link, ms=ms, jitter=jitter)


def conn_loss(link: str, pct: float) -> dict:
    """Black-hole pct% of connections on the link (stream-level stand-in for packet loss)."""
    controller, proxies = _split(link)
    for proxy in proxies:
        _add_toxic(controller, proxy, "connloss", "timeout", {"timeout": 0}, toxicity=pct / 100.0)
    return _done("conn-loss", _toxic_present(controller, proxies, "connloss"), link=link, pct=pct)


def bandwidth(link: str, kbps: int) -> dict:
    controller, proxies = _split(link)
    for proxy in proxies:
        _add_toxic(controller, proxy, "bandwidth", "bandwidth", {"rate": kbps})
    return _done("bandwidth", _toxic_present(controller, proxies, "bandwidth"), link=link, kbps=kbps)


def slow_close(link: str, ms: int) -> dict:
    controller, proxies = _split(link)
    for proxy in proxies:
        _add_toxic(controller, proxy, "slowclose", "slow_close", {"delay": ms})
    return _done("slow-close", _toxic_present(controller, proxies, "slowclose"), link=link, ms=ms)


def heal(controller: str = "all") -> dict:
    """Remove every link fault, packet-loss rule and network isolation for one controller or all."""
    targets = halab.active_controllers() if controller == "all" else (controller,)
    remaining: dict[str, dict] = {}
    for name in targets:
        halab.controller_index(name)
        try:
            for proxy, state in halab.proxy_state(name).items():
                for toxic in state["toxics"]:
                    halab.toxiproxy(name, "DELETE", f"/proxies/{proxy}/toxics/{toxic.split(':')[0]}")
                if state["enabled"] is False:
                    halab.toxiproxy(name, "POST", f"/proxies/{proxy}", {"enabled": True})
            remaining[name] = {p: s for p, s in halab.proxy_state(name).items() if s["toxics"] or s["enabled"] is False}
        except LabError as err:
            remaining[name] = {"error": str(err)}
        if not _netem_clear(name):
            remaining.setdefault(name, {})["netem"] = "loss rule could not be removed"
        addresses = _rejoin(name)
        if addresses and len(addresses) != 2:
            remaining.setdefault(name, {})["networks"] = sorted(addresses)
    return _done("heal", not any(remaining.values()), controller=controller, remaining=remaining)


# --- packet loss (tc netem in the controller's network namespace) --------------------

def _netem(controller: str, *tc_args: str) -> tuple[int, str]:
    if not halab.container_state(controller).get("running"):
        return 1, "container not running"
    result = halab.run(
        ["docker", "run", "--rm", "--network", f"container:{halab.container(controller)}", "--cap-add", "NET_ADMIN",
         "--label", f"com.docker.compose.project={halab.PROJECT}", halab.TOOLS_IMAGE, "sh", "-c", " ".join(tc_args)],
        check=False, timeout=30,
    )
    return result.returncode, (result.stdout + result.stderr).strip()


def _netem_marker(controller: str):
    return halab.STATE_DIR / f"netem-{halab.PROJECT}-{controller}"


def _netem_clear(controller: str) -> bool:
    """Remove a loss rule if one was installed; True when none remains."""
    # Only where a loss rule was installed: a throwaway container per controller on
    # every heal is needless load on the Docker API.
    marker = _netem_marker(controller)
    if not marker.exists():
        return True
    code, output = _netem(controller, "for dev in $(ls /sys/class/net | grep -v '^lo$'); do tc qdisc del dev $dev root 2>/dev/null; done; "
                                      "tc qdisc show | grep -c netem || true")
    if code == 0 and output.strip().splitlines()[-1:] == ["0"]:
        marker.unlink(missing_ok=True)
        return True
    return not halab.container_state(controller).get("running")  # a stopped container has no rules left to clear


def packet_loss(controller: str, pct: float, link_network: str = "ctl") -> dict:
    """Drop pct% of packets leaving the controller on its private (toxiproxy-facing) interface.
    That interface carries its PostgreSQL, Redis and generator traffic."""
    index = halab.controller_index(controller)
    address = halab.container_state(controller).get("addresses", {}).get(f"{link_network}-{index}")
    if not address:
        return _done("packet-loss", False, controller=controller, pct=pct, detail="controller has no address on its private network")
    script = (
        f"dev=$(ip -o -4 addr show | awk '$4 ~ /^{address}\\//' | awk '{{print $2}}'); "
        f"test -n \"$dev\" && tc qdisc replace dev $dev root netem loss {pct}% && tc qdisc show dev $dev"
    )
    _netem_marker(controller).write_text("1", encoding="utf-8")
    code, output = _netem(controller, script)
    return _done("packet-loss", code == 0 and "netem" in output and "loss" in output, controller=controller, pct=pct, detail=output[-200:])


# --- full isolation (docker network disconnect) ----------------------------------------

def _controller_networks(controller: str) -> list[str]:
    return [f"ctl-{halab.controller_index(controller)}", "front"]


def isolate(controller: str) -> dict:
    """Detach the controller from every lab network (a node that lost its NIC)."""
    for net in _controller_networks(controller):
        halab.run(["docker", "network", "disconnect", halab.network(net), halab.container(controller)], check=False)
    addresses = halab.container_state(controller).get("addresses", {})
    return _done("isolate", not addresses, controller=controller, addresses=addresses)


def _rejoin(controller: str) -> dict:
    index = halab.controller_index(controller)
    have = halab.container_state(controller).get("addresses")
    if have is None:
        return {}
    wanted = {f"ctl-{index}": f"10.{halab.NET}.{index}.10", "front": f"10.{halab.NET}.10.{10 + index}"}
    for net, address in wanted.items():
        if net not in have:
            halab.run(["docker", "network", "connect", "--ip", address, "--alias", controller,
                       halab.network(net), halab.container(controller)], check=False)
    return halab.container_state(controller).get("addresses", {})


def rejoin(controller: str) -> dict:
    addresses = _rejoin(controller)
    return _done("rejoin", len(addresses) == 2, controller=controller, addresses=addresses)


# --- PostgreSQL ---------------------------------------------------------------------

def pg_stop() -> dict:
    """Stop PostgreSQL immediately (SIGKILL), keeping its data volume."""
    return kill("postgres")


def pg_start() -> dict:
    return start("postgres")


def pg_lock_lease_row(seconds: int) -> dict:
    """Hold a row lock on the execution lease from an external session for N seconds (returns at once)."""
    sql = ("SET application_name='halab-lease-lock'; BEGIN; "
           "SELECT name FROM scheduler_leases WHERE name='controller-execution-leader' FOR UPDATE; "
           f"SELECT pg_sleep({int(seconds)}); COMMIT;")
    halab.run(["docker", "exec", "-d", halab.container("postgres"), "sh", "-c", halab.PSQL_IN_CONTAINER, "psql", sql])
    # wait_event is PgSleep only once the FOR UPDATE was granted and the session is sleeping on the row.
    held = "0"
    for _ in range(10):
        time.sleep(0.5)
        held = halab.psql("SELECT count(*) FROM pg_stat_activity WHERE application_name='halab-lease-lock' AND wait_event = 'PgSleep'")
        if held.isdigit() and int(held) > 0:
            break
    return _done("pg-lock-lease-row", held.isdigit() and int(held) > 0, seconds=seconds, sessions_holding_the_row=held)


def pg_exhaust_connections(seconds: int) -> dict:
    """Occupy every connection slot for N seconds, including the superuser-reserved ones
    (the lab role is a superuser, so controllers could otherwise use them). Returns at once."""
    free = int(halab.psql("SELECT current_setting('max_connections')::int - "
                          "(SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend') + 1"))
    script = (f"for i in $(seq 1 {max(free, 0)}); do "
              "PGPASSWORD=\"$POSTGRES_PASSWORD\" PGAPPNAME=halab-exhaust psql -h 127.0.0.1 -U apexload -d apexload "
              f"-c 'SELECT pg_sleep({int(seconds)})' >/dev/null 2>&1 & done; wait")
    halab.run(["docker", "exec", "-d", halab.container("postgres"), "sh", "-c", script])
    time.sleep(3.0)
    # Proof: one more connection is refused.
    try:
        probe = halab.run(["docker", "exec", halab.container("postgres"), "sh", "-c", halab.PSQL_IN_CONTAINER, "psql", "SELECT 1"],
                          check=False, timeout=15)
    except LabError as err:
        return _done("pg-exhaust-connections", False, seconds=seconds, sessions_started=free, new_connection=str(err)[:120])
    refused = probe.returncode != 0 and "too many clients" in (probe.stderr + probe.stdout)
    return _done("pg-exhaust-connections", refused, seconds=seconds, sessions_started=free,
                 new_connection=("refused: too many clients" if refused else (probe.stderr.strip() or probe.stdout.strip())[-120:]))


def pg_terminate_backends(controller: str) -> dict:
    """pg_terminate_backend() every session opened by one controller (seen as its toxiproxy's address)."""
    index = halab.controller_index(controller)
    address = halab.container_state(f"toxiproxy-{index}").get("addresses", {}).get("backend")
    count = halab.psql(f"SELECT count(*) FILTER (WHERE pg_terminate_backend(pid)) FROM pg_stat_activity WHERE client_addr = '{address}'::inet")
    return _done("pg-terminate-backends", count.isdigit() and int(count) > 0, controller=controller, client_addr=address, terminated=count)


# --- Redis ----------------------------------------------------------------------------

def redis_stop() -> dict:
    return kill("redis")


def redis_start() -> dict:
    return start("redis")


def redis_flushall() -> dict:
    result = halab.run(["docker", "exec", halab.container("redis"), "sh", "-c",
                        'redis-cli --no-auth-warning -a "$REDIS_PASSWORD" FLUSHALL'], check=False)
    return _done("redis-flushall", result.stdout.strip() == "OK", reply=result.stdout.strip()[:80])


def redis_latency(ms: int) -> dict:
    """Delay Redis traffic for every controller."""
    ok = True
    for controller in halab.CONTROLLERS:
        _add_toxic(controller, "redis", "latency", "latency", {"latency": ms, "jitter": 0})
        ok = ok and _toxic_present(controller, ["redis"], "latency")
    return _done("redis-latency", ok, ms=ms)


def clock_offset(controller: str, seconds: int) -> dict:
    """Not available: see the lab README (Go ignores libfaketime; containers share the VM clock)."""
    _done("clock-offset", False, controller=controller, seconds=seconds,
          detail="BLOCKED: controllers are static Go binaries that read the clock through the vDSO, "
                 "so LD_PRELOAD faketime has no effect, and CLOCK_REALTIME cannot differ between containers on one kernel")
    raise LabError("clock-offset is BLOCKED in the Docker lab")


# --- probes: prove a link fault is real ---------------------------------------------------

def probe(link: str, wait: float = 3.0) -> dict:
    """Send real traffic over a controller's link from a throwaway container on that controller's
    private network. Reports, per proxy, whether the far end answered within `wait` seconds."""
    controller, proxies = _split(link)
    index = halab.controller_index(controller)
    answers: dict[str, bool] = {}
    for proxy in proxies:
        if proxy == "pg":
            command = f"pg_isready -h pg -p 5432 -t {int(wait)} >/dev/null 2>&1"
        elif proxy == "redis":
            command = f"timeout {wait} redis-cli -h cache -p 6379 ping 2>&1 | grep -Eq 'PONG|NOAUTH'"
        elif proxy.startswith("peer-"):
            port = halab.PROXY_PORTS[proxy]
            command = f"curl -fsS --max-time {int(max(1, wait))} http://{proxy}:{port}/api/v1/system/health >/dev/null 2>&1"
        else:
            # A gRPC server sends its HTTP/2 SETTINGS frame as soon as a connection opens.
            port = halab.PROXY_PORTS.get(proxy) or (9090 + int(proxy.split("-")[1]))
            command = f"test \"$(timeout {wait} nc {proxy} {port} </dev/null 2>/dev/null | head -c 1 | wc -c)\" -ge 1"
        result = halab.tools(f"ctl-{index}", "sh", "-c", command, timeout=wait + 20)
        answers[proxy] = result.returncode == 0
    halab.record_event("probe", link=link, answers=answers)
    print(f"{halab.utc_iso()} probe {link} " + " ".join(f"{k}={'up' if v else 'DOWN'}" for k, v in answers.items()))
    return answers


PRIMITIVES = {
    "kill": (kill, [("service", str)]),
    "term": (term, [("service", str), ("grace", int, 45)]),
    "pause": (pause, [("service", str)]),
    "unpause": (unpause, [("service", str)]),
    "start": (start, [("service", str)]),
    "restart": (restart, [("service", str), ("grace", int, 10)]),
    "partition": (partition, [("link", str), ("mode", str, "blackhole")]),
    "latency": (latency, [("link", str), ("ms", int), ("jitter", int, 0)]),
    "conn-loss": (conn_loss, [("link", str), ("pct", float)]),
    "packet-loss": (packet_loss, [("controller", str), ("pct", float)]),
    "bandwidth": (bandwidth, [("link", str), ("kbps", int)]),
    "slow-close": (slow_close, [("link", str), ("ms", int)]),
    "heal": (heal, [("controller", str, "all")]),
    "isolate": (isolate, [("controller", str)]),
    "rejoin": (rejoin, [("controller", str)]),
    "pg-stop": (pg_stop, []),
    "pg-start": (pg_start, []),
    "pg-lock-lease-row": (pg_lock_lease_row, [("seconds", int)]),
    "pg-exhaust-connections": (pg_exhaust_connections, [("seconds", int)]),
    "pg-terminate-backends": (pg_terminate_backends, [("controller", str)]),
    "redis-stop": (redis_stop, []),
    "redis-start": (redis_start, []),
    "redis-flushall": (redis_flushall, []),
    "redis-latency": (redis_latency, [("ms", int)]),
    "clock-offset": (clock_offset, [("controller", str), ("seconds", int)]),
    "probe": (probe, [("link", str), ("wait", float, 3.0)]),
}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Fault-injection primitives for the Docker HA lab.")
    sub = parser.add_subparsers(dest="primitive", required=True)
    for name, (fn, params) in PRIMITIVES.items():
        command = sub.add_parser(name, help=(fn.__doc__ or name).strip().splitlines()[0])
        for param in params:
            if len(param) == 3:
                command.add_argument(param[0], type=param[1], nargs="?", default=param[2])
            else:
                command.add_argument(param[0], type=param[1])
    args = parser.parse_args(argv)
    fn, params = PRIMITIVES[args.primitive]
    try:
        result = fn(*[getattr(args, p[0]) for p in params])
    except LabError as err:
        print(f"faults: {err}", file=sys.stderr)
        return 2
    if isinstance(result, dict) and result.get("kind") == "fault" and not result.get("verified"):
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
