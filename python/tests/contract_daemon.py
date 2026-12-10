"""A fake litebackup daemon on a unix socket, for the contract fixtures and unit tests."""

from __future__ import annotations

import contextlib
import json
import os
import socket
import socketserver
import tempfile
import threading
from collections.abc import Callable
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler  # vocabulary:allow the standard library's HTTP request handler
from urllib.parse import parse_qsl, urlsplit

from litebackup import SDK_VERSION


@dataclass
class Received:
    method: str
    path: str
    query: dict[str, str]
    body: bytes
    headers: dict[str, str] = field(default_factory=dict)

    def json(self) -> object:
        return json.loads(self.body) if self.body else None


Reply = tuple[int, str, bytes] | tuple[int, str, bytes, dict[str, str]]
STATUS_BODY = b'{"session":"contract","server":"http://example","client_version":"2.0.0","lease_id":"s","watch":"inotify","databases":[]}'


class _Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True
    allow_reuse_address = True


class ContractDaemon:
    """Answers the connect probe itself and hands every other request to reply."""

    def __init__(self, reply: Callable[[Received], Reply], client_version: str | None = "2.0.0") -> None:
        self.directory = tempfile.mkdtemp(prefix="lbp-")
        self.socket_path = os.path.join(self.directory, "client.sock")
        self.received: list[Received] = []
        # The connect probes, which received leaves out.
        self.probes = 0
        self.sdk_versions: set[str] = set()
        # Set by stop: connections still open close without an answer, as a daemon that exits leaves them.
        self.stopped = False
        # Accepted connections, which stop shuts down.
        self._connections: set[socket.socket] = set()
        # When later_version_set, every answer but the connect probe's carries later_version, or no version for None.
        self.later_version: str | None = None
        self.later_version_set = False
        daemon = self

        class Handler(BaseHTTPRequestHandler):  # vocabulary:allow an HTTP request handler
            protocol_version = "HTTP/1.1"

            def log_message(self, format: str, *args: object) -> None:
                return

            def setup(self) -> None:
                super().setup()
                daemon._connections.add(self.connection)

            def finish(self) -> None:
                daemon._connections.discard(self.connection)
                super().finish()

            def _answer(self) -> None:
                if daemon.stopped:
                    self.close_connection = True
                    return
                url = urlsplit(self.path)
                length = int(self.headers.get("Content-Length") or 0)
                query = dict(parse_qsl(url.query, keep_blank_values=True))  # vocabulary:allow parse_qsl owns keep_blank_values
                received = Received(self.command, url.path, query, self.rfile.read(length), dict(self.headers))
                daemon.sdk_versions.add(self.headers.get("Litebackup-SDK-Version", ""))
                version = client_version
                if received.method == "GET" and received.path == "/v1/status/get" and received.query == {"limit": "1"}:
                    status, content_type, body, extra_headers = 200, "application/json", STATUS_BODY, {}
                    daemon.probes += 1
                else:
                    daemon.received.append(received)
                    answer = reply(received)
                    # Read after the reply, which may set the version of its own answer.
                    if daemon.later_version_set:
                        version = daemon.later_version
                    status, content_type, body = answer[:3]
                    extra_headers = answer[3] if len(answer) == 4 else {}
                if daemon.stopped:
                    # The daemon stopped while this request waited: it gets no answer.
                    self.close_connection = True
                    return
                self.send_response(status)
                if version is not None:
                    self.send_header("Litebackup-Client-Version", version)
                for name, value in extra_headers.items():
                    self.send_header(name, value)
                self.send_header("Content-Type", content_type)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            do_GET = _answer
            do_POST = _answer

        self._handler = Handler  # vocabulary:allow an HTTP request handler
        self.serve()

    def serve(self) -> None:
        """Listens on the socket and answers there until stop."""
        self.stopped = False
        self._server = _Server(self.socket_path, self._handler)  # vocabulary:allow an HTTP request handler
        self._thread = threading.Thread(target=self._server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
        self._thread.start()

    def stop(self) -> None:
        """Closes the socket and every connection, as a daemon that exits does; calls then fail with connection_failed until serve."""
        if self.stopped:
            return
        self.stopped = True
        self._server.shutdown()
        self._server.server_close()
        for connection in list(self._connections):
            with contextlib.suppress(OSError):
                connection.shutdown(socket.SHUT_RDWR)
        with contextlib.suppress(OSError):
            os.unlink(self.socket_path)

    def close(self) -> None:
        self.stop()
        with contextlib.suppress(OSError):
            os.rmdir(self.directory)

    def check_sdk_version(self) -> None:
        assert self.sdk_versions <= {f"python/{SDK_VERSION}"}, self.sdk_versions
