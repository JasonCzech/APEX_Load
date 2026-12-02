#!/usr/bin/env python3
"""Simulated dashboard viewer load generator for the multi-run audit.

For each configured viewer session, opens one RFC 6455 WebSocket connection per
watched run and polls REST endpoints at the React dashboard's real cadence:
  - 2 s GET /api/v1/tests/{id}
  - 5 s GET /api/v1/tests?project_id={pid}&limit=50
  - 5 s GET /api/v1/tests/{id}/metrics
Spread round-robin across both HA controller replicas to measure follower lag,
Redis/Hub drops, and cross-project payload leakage. Standard library only.
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
import signal
import socket
import struct
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

DIRECT = urllib.request.build_opener(urllib.request.ProxyHandler({}))
WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"


def percentile(sorted_vals: list[float], q: float) -> float:
    if not sorted_vals:
        return 0.0
    idx = min(len(sorted_vals) - 1, max(0, int(round(q * (len(sorted_vals) - 1)))))
    return round(sorted_vals[idx], 4)


class SimpleWSClient:
    """Minimal RFC 6455 client over stdlib socket for audit telemetry."""

    def __init__(self, url: str, headers: dict[str, str], timeout: float = 5.0) -> None:
        parsed = urllib.parse.urlparse(url)
        host = parsed.hostname or "127.0.0.1"
        port = parsed.port or (443 if parsed.scheme == "wss" else 80)
        path = parsed.path or "/"
        if parsed.query:
            path += "?" + parsed.query
        self.sock = socket.create_connection((host, port), timeout=timeout)
        self.sock.settimeout(timeout)
        key = base64.b64encode(os.urandom(16)).decode("ascii")
        lines = [
            f"GET {path} HTTP/1.1",
            f"Host: {host}:{port}",
            "Upgrade: websocket",
            "Connection: Upgrade",
            f"Sec-WebSocket-Key: {key}",
            "Sec-WebSocket-Version: 13",
            f"Origin: http://{host}:{port}",
        ]
        for k, v in headers.items():
            lines.append(f"{k}: {v}")
        lines.extend(["", ""])
        self.sock.sendall("\r\n".join(lines).encode("utf-8"))

        buf = b""
        while b"\r\n\r\n" not in buf:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise ConnectionError("EOF during websocket handshake")
            buf += chunk
        head, rest = buf.split(b"\r\n\r\n", 1)
        status_line = head.split(b"\r\n", 1)[0].decode("latin1")
        if " 101 " not in status_line:
            raise ConnectionError(f"websocket handshake failed: {status_line}")
        expected_accept = base64.b64encode(
            hashlib.sha1((key + WS_GUID).encode("ascii")).digest()
        ).decode("ascii")
        if expected_accept.encode("ascii") not in head:
            raise ConnectionError("invalid Sec-WebSocket-Accept")
        self._buf = bytearray(rest)

    def _read_exact(self, n: int) -> bytes:
        while len(self._buf) < n:
            chunk = self.sock.recv(max(4096, n - len(self._buf)))
            if not chunk:
                raise EOFError("websocket closed")
            self._buf.extend(chunk)
        out = bytes(self._buf[:n])
        del self._buf[:n]
        return out

    def _send_frame(self, opcode: int, payload: bytes = b"") -> None:
        mask = os.urandom(4)
        header = bytearray([0x80 | (opcode & 0x0F)])
        length = len(payload)
        if length < 126:
            header.append(0x80 | length)
        elif length < 65536:
            header.append(0x80 | 126)
            header.extend(struct.pack("!H", length))
        else:
            header.append(0x80 | 127)
            header.extend(struct.pack("!Q", length))
        header.extend(mask)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        self.sock.sendall(bytes(header) + masked)

    def recv_text(self) -> str | None:
        fragments: list[bytes] = []
        while True:
            b1, b2 = self._read_exact(2)
            fin = (b1 & 0x80) != 0
            opcode = b1 & 0x0F
            masked = (b2 & 0x80) != 0
            length = b2 & 0x7F
            if length == 126:
                length = struct.unpack("!H", self._read_exact(2))[0]
            elif length == 127:
                length = struct.unpack("!Q", self._read_exact(8))[0]
            mask_key = self._read_exact(4) if masked else b""
            payload = self._read_exact(length) if length else b""
            if masked:
                payload = bytes(b ^ mask_key[i % 4] for i, b in enumerate(payload))
            if opcode == 0x8:
                try:
                    self._send_frame(0x8)
                except OSError:
                    pass
                return None
            if opcode == 0x9:
                self._send_frame(0xA, payload)
                continue
            if opcode == 0xA:
                continue
            fragments.append(payload)
            if fin:
                return b"".join(fragments).decode("utf-8", errors="replace")

    def close(self) -> None:
        try:
            self._send_frame(0x8)
        except OSError:
            pass
        try:
            self.sock.close()
        except OSError:
            pass


def http_poll(url: str, headers: dict[str, str], timeout: float = 3.0) -> tuple[int, float, dict | None]:
    t0 = time.monotonic()
    req = urllib.request.Request(url, headers=headers)
    try:
        with DIRECT.open(req, timeout=timeout) as resp:
            raw = resp.read(4 << 20)
            elapsed = time.monotonic() - t0
            return resp.status, elapsed, json.loads(raw)
    except urllib.error.HTTPError as err:
        return err.code, time.monotonic() - t0, None
    except Exception:
        return 0, time.monotonic() - t0, None


class ViewerSession:
    def __init__(self, idx: int, spec: dict, stopped: threading.Event, record_frames: bool = False) -> None:
        self.idx = idx
        self.spec = spec
        self.stopped = stopped
        self.record_frames = record_frames
        self.replica_name = spec["replica_name"]
        self.base_url = spec["base_url"].rstrip("/")
        self.test_id = spec["test_id"]
        self.project_id = spec["project_id"]
        self.headers = dict(spec.get("headers") or {})

        self.lock = threading.Lock()
        self.ws_connected = False
        self.ws_errors = 0
        self.ws_frames = 0
        self.ws_metrics_frames = 0
        self.ws_gaps: list[float] = []
        self.ws_last_metrics_at: float | None = None
        self.ws_cross_project_leaks: list[str] = []
        self.ws_capacity_leaks: list[dict] = []
        self.sampled_frames: list[dict] = []

        self.poll_counts = {"detail": 0, "list": 0, "metrics": 0}
        self.poll_errors = {"detail": 0, "list": 0, "metrics": 0}
        self.poll_latencies: list[float] = []
        self.latest_detail: dict | None = None
        self.latest_metrics_len: int | None = None

    def _ws_loop(self) -> None:
        ws_base = self.base_url.replace("http://", "ws://", 1).replace("https://", "wss://", 1)
        if self.test_id:
            ws_url = f"{ws_base}/api/v1/tests/{urllib.parse.quote(self.test_id)}/stream"
        else:
            ws_url = f"{ws_base}/api/v1/ws?project_id={urllib.parse.quote(self.project_id)}"
        while not self.stopped.is_set():
            client: SimpleWSClient | None = None
            try:
                client = SimpleWSClient(ws_url, self.headers, timeout=5.0)
                with self.lock:
                    self.ws_connected = True
                while not self.stopped.is_set():
                    try:
                        text = client.recv_text()
                    except socket.timeout:
                        continue
                    if text is None:
                        break
                    now = time.time()
                    try:
                        msg = json.loads(text)
                    except ValueError:
                        continue
                    msg_type = str(msg.get("type") or "")
                    payload = msg.get("payload") if isinstance(msg.get("payload"), dict) else {}
                    with self.lock:
                        self.ws_frames += 1
                        if msg_type in ("metrics", "test_metrics", "live_metrics") or "metrics" in payload:
                            self.ws_metrics_frames += 1
                            if self.ws_last_metrics_at is not None:
                                self.ws_gaps.append(now - self.ws_last_metrics_at)
                            self.ws_last_metrics_at = now
                        ev_pid = str(msg.get("project_id") or payload.get("project_id") or "")
                        if ev_pid and ev_pid != self.project_id:
                            self.ws_cross_project_leaks.append(f"type={msg_type} project_id={ev_pid}")
                        cap = payload.get("capacity_status") or msg.get("capacity_status")
                        if isinstance(cap, dict):
                            self.ws_capacity_leaks.append(cap)
                        if self.record_frames and len(self.sampled_frames) < 20:
                            self.sampled_frames.append({"t": round(now, 3), "type": msg_type, "keys": sorted(msg.keys())})
            except Exception:
                with self.lock:
                    self.ws_errors += 1
            finally:
                with self.lock:
                    self.ws_connected = False
                if client is not None:
                    client.close()
            if not self.stopped.is_set():
                self.stopped.wait(0.5)

    def _poll_loop(self) -> None:
        tick = 0
        while not self.stopped.is_set():
            st, lat, body = http_poll(f"{self.base_url}/api/v1/tests/{self.test_id}", self.headers)
            with self.lock:
                self.poll_counts["detail"] += 1
                self.poll_latencies.append(lat)
                if st != 200 or not isinstance(body, dict):
                    self.poll_errors["detail"] += 1
                else:
                    live = body.get("live_metrics") if isinstance(body.get("live_metrics"), dict) else {}
                    self.latest_detail = {
                        "t": round(time.time(), 3),
                        "status": body.get("status"),
                        "total_requests": live.get("total_requests"),
                        "active_vusers": live.get("active_vusers"),
                    }
            if tick % 2 == 0:
                st_l, lat_l, _ = http_poll(
                    f"{self.base_url}/api/v1/tests?project_id={urllib.parse.quote(self.project_id)}&limit=50",
                    self.headers,
                )
                st_m, lat_m, body_m = http_poll(
                    f"{self.base_url}/api/v1/tests/{self.test_id}/metrics",
                    self.headers,
                )
                with self.lock:
                    self.poll_counts["list"] += 1
                    self.poll_counts["metrics"] += 1
                    self.poll_latencies.extend([lat_l, lat_m])
                    if st_l != 200:
                        self.poll_errors["list"] += 1
                    if st_m != 200:
                        self.poll_errors["metrics"] += 1
                    elif isinstance(body_m, dict):
                        hist = body_m.get("history")
                        self.latest_metrics_len = len(hist) if isinstance(hist, list) else 0
            tick += 1
            self.stopped.wait(2.0)

    def start(self) -> None:
        threading.Thread(target=self._ws_loop, daemon=True).start()
        threading.Thread(target=self._poll_loop, daemon=True).start()

    def summary(self) -> dict:
        with self.lock:
            gaps = sorted(self.ws_gaps)
            lats = sorted(self.poll_latencies)
            return {
                "viewer": self.idx,
                "replica": self.replica_name,
                "test_id": self.test_id,
                "project_id": self.project_id,
                "ws_frames": self.ws_frames,
                "ws_metrics_frames": self.ws_metrics_frames,
                "ws_errors": self.ws_errors,
                "ws_gap_p50_s": percentile(gaps, 0.50),
                "ws_gap_p95_s": percentile(gaps, 0.95),
                "ws_gap_p99_s": percentile(gaps, 0.99),
                "ws_gap_max_s": round(gaps[-1], 4) if gaps else 0.0,
                "ws_cross_project_leaks": self.ws_cross_project_leaks[:10],
                "ws_capacity_summaries_seen": len(self.ws_capacity_leaks),
                "ws_last_capacity_summary": self.ws_capacity_leaks[-1] if self.ws_capacity_leaks else None,
                "poll_counts": dict(self.poll_counts),
                "poll_errors": dict(self.poll_errors),
                "poll_p95_s": percentile(lats, 0.95),
                "latest_detail": self.latest_detail,
                "latest_metrics_history_len": self.latest_metrics_len,
            }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", required=True, help="JSON list of viewer specs")
    parser.add_argument("--out", required=True, help="Output summary JSON path")
    parser.add_argument("--duration", type=int, default=0, help="Run duration seconds (0 = until SIGTERM)")
    parser.add_argument("--record-frames", action="store_true")
    args = parser.parse_args(argv)

    specs = json.loads(Path(args.config).read_text(encoding="utf-8"))
    stopped = threading.Event()
    sessions = [ViewerSession(i, spec, stopped, record_frames=args.record_frames) for i, spec in enumerate(specs)]

    def handle_sig(_signum, _frame):
        stopped.set()

    signal.signal(signal.SIGTERM, handle_sig)
    signal.signal(signal.SIGINT, handle_sig)

    for s in sessions:
        s.start()

    if args.duration > 0:
        stopped.wait(args.duration)
        stopped.set()
    else:
        while not stopped.is_set():
            stopped.wait(0.5)

    summaries = [s.summary() for s in sessions]
    out_path = Path(args.out)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps({"viewers": summaries, "count": len(summaries)}, indent=2) + "\n", encoding="utf-8")
    return 0


if __name__ == "__main__":
    sys.exit(main())
