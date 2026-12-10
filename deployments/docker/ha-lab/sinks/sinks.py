#!/usr/bin/env python3
"""Mock outbound receivers for the Docker HA lab.

One process stands in for every external system a controller may call when a
run changes state: Teams/Slack webhooks, Confluence, Power BI and Dynatrace
events. It accepts any method on any path, answers with a small success body,
and appends one JSON line per call to --journal. The invariant checker counts
those lines to detect duplicated or lost side effects across a failover.

The first path segment names the sink (`/teams/...`, `/confluence/...`,
`/powerbi/...`); everything else is logged as `other`.

Endpoints reserved for the lab:
  GET /__healthz            -> 204
  GET /__calls[?sink=name]  -> {"calls": [...]} (same records as the journal)

Request bodies are stored truncated and Authorization-style headers are
replaced by a marker. Paths and query strings are stored as received, so do
not point a real integration with a token in its URL at this sink.

Standard library only.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit

MAX_BODY_BYTES = 1 << 20
MAX_STORED_BODY = 4096
SECRET_HEADERS = {"authorization", "proxy-authorization", "cookie", "x-api-key", "api-token"}
KNOWN_SINKS = {"teams", "slack", "confluence", "powerbi", "dynatrace", "webhook"}


def sink_name(path: str) -> str:
    first = urlsplit(path).path.strip("/").split("/", 1)[0].lower()
    return first if first in KNOWN_SINKS else "other"


def redact_headers(headers: dict[str, str]) -> dict[str, str]:
    return {k: ("<redacted>" if k.lower() in SECRET_HEADERS else v) for k, v in headers.items()}


class CallLog:
    def __init__(self, journal: str) -> None:
        self.lock = threading.Lock()
        self.calls: list[dict] = []
        self.handle = open(journal, "a", encoding="utf-8") if journal else None

    def add(self, record: dict) -> None:
        with self.lock:
            record["seq"] = len(self.calls) + 1
            self.calls.append(record)
            if self.handle is not None:
                self.handle.write(json.dumps(record, sort_keys=True) + "\n")
                self.handle.flush()

    def list(self, sink: str = "") -> list[dict]:
        with self.lock:
            return [c for c in self.calls if not sink or c["sink"] == sink]


def make_handler(log: CallLog) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        server_version = "apexload-halab-sinks"

        def log_message(self, *_args) -> None:  # journal is the log
            return

        def _send(self, status: int, body: bytes = b"", content_type: str = "application/json") -> None:
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            if body:
                self.wfile.write(body)

        def _handle(self) -> None:
            parts = urlsplit(self.path)
            if parts.path == "/__healthz":
                self._send(204)
                return
            if parts.path == "/__calls":
                sink = (parse_qs(parts.query).get("sink") or [""])[0]
                self._send(200, json.dumps({"calls": log.list(sink)}).encode())
                return
            try:
                length = int(self.headers.get("Content-Length") or 0)
            except ValueError:
                length = 0
            if length < 0 or length > MAX_BODY_BYTES:
                self._send(413)
                return
            body = self.rfile.read(length) if length else b""
            log.add(
                {
                    "t": time.time(),
                    "sink": sink_name(self.path),
                    "method": self.command,
                    "path": parts.path,
                    "query": parts.query,
                    "source": self.client_address[0],
                    "headers": redact_headers({k: v for k, v in self.headers.items()}),
                    "body_sha256": hashlib.sha256(body).hexdigest(),
                    "body_bytes": len(body),
                    "body": body[:MAX_STORED_BODY].decode("utf-8", "replace"),
                }
            )
            # A generic success shape that satisfies webhook clients (any 2xx)
            # and REST clients that read an id from the created resource.
            self._send(200, json.dumps({"id": "halab-1", "ok": True, "results": [], "value": []}).encode())

        do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = _handle

    return Handler


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--host", default="0.0.0.0")
    parser.add_argument("--port", type=int, default=8091)
    parser.add_argument("--journal", default="", help="append one JSON line per received call to this file")
    args = parser.parse_args()
    server = ThreadingHTTPServer((args.host, args.port), make_handler(CallLog(args.journal)))
    server.daemon_threads = True
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
