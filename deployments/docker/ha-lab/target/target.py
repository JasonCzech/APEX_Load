#!/usr/bin/env python3
"""Ground-truth HTTP target for the Docker HA lab.

The target is the independent oracle for "did load continue?". It answers every
request with a tiny 200 response and counts what it received, per wall-clock
second and per source address (each generator has a fixed address on the lab
network). It knows nothing about controllers, leases or runs.

Endpoints:
  GET /__healthz            -> 204
  GET /__stats[?since=N]    -> {"now": <unix>, "seconds": {"<unix second>": {"<source>": count}}}
  GET /__hold?ms=N          -> counted like any request, but answered only after N ms
                               (at most 10 minutes); later requests on the same
                               connection wait behind it, as HTTP/1.1 requires
  anything else             -> 200 {"ok":true}, counted

Counts are also appended to --journal once per second as a plain record of
what was received. The journal is write-only: after a restart the target
starts counting from nothing and `/__stats` serves only the new process's data.

Standard library only. One asyncio event loop handles keep-alive and pipelined
HTTP/1.1 requests; a request body is skipped using Content-Length.
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import signal
import time
from collections import defaultdict

RESPONSE_BODY = b'{"ok":true}'
RESPONSE = (
    b"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
    + str(len(RESPONSE_BODY)).encode()
    + b"\r\nCache-Control: no-store\r\n\r\n"
    + RESPONSE_BODY
)
NO_CONTENT = b"HTTP/1.1 204 No Content\r\nContent-Length: 0\r\n\r\n"
BAD_REQUEST = b"HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
MAX_HEADER_BYTES = 16384
MAX_RETAINED_SECONDS = 6 * 3600
MAX_HOLD_MS = 600_000


class Counters:
    """Per-second, per-source request counts."""

    def __init__(self) -> None:
        self.seconds: dict[int, dict[str, int]] = defaultdict(lambda: defaultdict(int))
        self.flushed_through = 0

    def record(self, source: str, now: float | None = None) -> None:
        second = int(now if now is not None else time.time())
        self.seconds[second][source] += 1

    def snapshot(self, since: int = 0) -> dict[str, dict[str, int]]:
        return {str(s): dict(c) for s, c in sorted(self.seconds.items()) if s >= since}

    def drain_closed(self, now: float | None = None) -> list[tuple[int, dict[str, int]]]:
        """Return seconds that can no longer change and have not been journaled."""
        current = int(now if now is not None else time.time())
        closed = [(s, dict(c)) for s, c in sorted(self.seconds.items()) if self.flushed_through < s < current]
        if closed:
            self.flushed_through = closed[-1][0]
        for stale in [s for s in self.seconds if s < current - MAX_RETAINED_SECONDS]:
            del self.seconds[stale]
        return closed


def parse_request_head(head: bytes) -> tuple[str, str, int] | None:
    """Return (method, path, content_length) for one request head, or None."""
    lines = head.split(b"\r\n")
    parts = lines[0].split(b" ")
    if len(parts) != 3 or not parts[2].startswith(b"HTTP/1."):
        return None
    length = 0
    for line in lines[1:]:
        name, sep, value = line.partition(b":")
        if sep and name.strip().lower() == b"content-length":
            try:
                length = int(value.strip())
            except ValueError:
                return None
            if length < 0:
                return None
    try:
        return parts[0].decode("ascii"), parts[1].decode("ascii"), length
    except UnicodeDecodeError:
        return None


class TargetProtocol(asyncio.Protocol):
    def __init__(self, counters: Counters) -> None:
        self.counters = counters
        self.buffer = b""
        self.skip = 0
        self.source = "unknown"
        self.transport: asyncio.Transport | None = None
        self.holding = False

    def connection_made(self, transport: asyncio.BaseTransport) -> None:
        self.transport = transport  # type: ignore[assignment]
        peer = transport.get_extra_info("peername")
        if peer:
            self.source = str(peer[0])

    def data_received(self, data: bytes) -> None:
        if self.skip:
            dropped = min(self.skip, len(data))
            self.skip -= dropped
            data = data[dropped:]
            if not data:
                return
        self.buffer += data
        self._process()

    def _process(self) -> None:
        while not self.holding:
            end = self.buffer.find(b"\r\n\r\n")
            if end < 0:
                if len(self.buffer) > MAX_HEADER_BYTES:
                    self._close(BAD_REQUEST)
                return
            parsed = parse_request_head(self.buffer[:end])
            rest = self.buffer[end + 4 :]
            if parsed is None:
                self._close(BAD_REQUEST)
                return
            method, path, length = parsed
            if length > len(rest):
                self.skip = length - len(rest)
                rest = b""
            else:
                rest = rest[length:]
            self.buffer = rest
            self._respond(method, path)
            if self.transport is None or not self.buffer:
                return

    def connection_lost(self, exc: Exception | None) -> None:
        self.transport = None

    def _respond(self, method: str, path: str) -> None:
        assert self.transport is not None
        route, _, query = path.partition("?")
        if route == "/__healthz":
            self.transport.write(NO_CONTENT)
            return
        if route == "/__stats":
            since = 0
            for pair in query.split("&"):
                key, _, value = pair.partition("=")
                if key == "since" and value.isdigit():
                    since = int(value)
            body = json.dumps({"now": time.time(), "seconds": self.counters.snapshot(since)}).encode()
            self.transport.write(
                b"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: "
                + str(len(body)).encode()
                + b"\r\n\r\n"
                + body
            )
            return
        self.counters.record(self.source)
        if route == "/__hold":
            hold_ms = 0
            for pair in query.split("&"):
                key, _, value = pair.partition("=")
                if key == "ms" and value.isdigit():
                    hold_ms = min(int(value), MAX_HOLD_MS)
            if hold_ms:
                self.holding = True
                asyncio.get_running_loop().call_later(hold_ms / 1000, self._release)
                return
        self.transport.write(RESPONSE)

    def _release(self) -> None:
        self.holding = False
        if self.transport is None:
            return
        self.transport.write(RESPONSE)
        self._process()

    def _close(self, payload: bytes) -> None:
        if self.transport is not None:
            self.transport.write(payload)
            self.transport.close()
            self.transport = None


async def journal_loop(counters: Counters, path: str, stop: asyncio.Event) -> None:
    os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
    with open(path, "a", encoding="utf-8") as handle:
        while not stop.is_set():
            try:
                await asyncio.wait_for(stop.wait(), timeout=1.0)
            except asyncio.TimeoutError:
                pass
            for second, counts in counters.drain_closed():
                handle.write(json.dumps({"t": second, "total": sum(counts.values()), "by_source": counts}) + "\n")
            handle.flush()


async def serve(host: str, port: int, journal: str) -> None:
    counters = Counters()
    loop = asyncio.get_running_loop()
    stop = asyncio.Event()
    for sig in (signal.SIGTERM, signal.SIGINT):
        loop.add_signal_handler(sig, stop.set)
    server = await loop.create_server(lambda: TargetProtocol(counters), host, port, backlog=1024, reuse_address=True)
    writer = asyncio.create_task(journal_loop(counters, journal, stop)) if journal else None
    async with server:
        await stop.wait()
    if writer is not None:
        await writer


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--host", default="0.0.0.0")
    parser.add_argument("--port", type=int, default=8090)
    parser.add_argument("--journal", default="", help="append one JSON line per closed second to this file")
    args = parser.parse_args()
    asyncio.run(serve(args.host, args.port, args.journal))


if __name__ == "__main__":
    main()
