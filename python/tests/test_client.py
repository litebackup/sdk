"""Client behavior the contract fixtures do not cover: connections, close, binaries, sessions, and releases."""

from __future__ import annotations

import asyncio
import builtins
import contextlib
import json
import os
import shutil
import socket
import stat
import threading
import time
from datetime import timedelta
from pathlib import Path
from typing import Any, cast

import pytest

from litebackup import (
    API_KEY_ENVIRONMENT,
    AsyncLitebackup,
    Durability,
    ErrorCode,
    EventType,
    Litebackup,
    LitebackupError,
    ReadinessReason,
    Role,
    WatchMethod,
    _decode,
    _failover,
    _foreground,
    _launch,
    _wire,
    models,
)
from litebackup import client as client_module
from litebackup._async_transport import AsyncTransport
from litebackup._binary import litebackup_binary, start_failure_message
from litebackup._generated import error_codes as spec_codes
from litebackup._paths import session_socket
from litebackup._release import SignatureError, find_release
from litebackup._transport import SyncTransport
from litebackup.errors import new_error

from .contract_daemon import ContractDaemon, Received, Reply

METADATA = Path(__file__).resolve().parents[2] / "testdata" / "contract" / "binary"
# The refusal a test daemon reports for a failover's file.
DENIED_MESSAGE = "/data/app.sqlite differs from the server head; it was left as it is"


def empty_rules(_received: Received) -> Reply:
    return 200, "application/json", b'{"rules":[]}'


def test_requests_reuse_one_connection() -> None:
    daemon = ContractDaemon(empty_rules)
    connections: set[int] = set()
    original = daemon._server.RequestHandlerClass.handle  # type: ignore[attr-defined]

    def counting_handle(handler: object) -> None:  # vocabulary:allow an HTTP request handler
        connections.add(id(handler))  # vocabulary:allow an HTTP request handler
        original(handler)  # vocabulary:allow an HTTP request handler

    daemon._server.RequestHandlerClass.handle = counting_handle  # type: ignore[attr-defined]
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            for _ in range(5):
                assert list(client.backups.list()) == []
            assert client.daemon_version == "2.0.0"
        assert len(connections) == 1
    finally:
        daemon.close()


def test_close_fails_later_calls_and_never_shuts_down() -> None:
    daemon = ContractDaemon(empty_rules)
    try:
        client = Litebackup(socket_path=daemon.socket_path)
        list(client.backups.list())
        client.close()
        with pytest.raises(LitebackupError) as raised:
            list(client.backups.list())
        assert raised.value.code == "closed"
        assert all(received.path != "/v1/sessions/shutdown" for received in daemon.received)
    finally:
        daemon.close()


def test_close_ends_a_pending_call() -> None:
    release = threading.Event()

    def slow(_received: Received) -> Reply:
        release.wait(10)
        return 200, "application/json", b'{"events":[],"next_event_id":0}'

    daemon = ContractDaemon(slow)
    try:
        client = Litebackup(socket_path=daemon.socket_path)
        client.connect()
        raised: list[BaseException] = []

        def watch() -> None:
            try:
                client.events.page(wait=30)
            except LitebackupError as error:
                raised.append(error)

        thread = threading.Thread(target=watch)
        thread.start()
        while not daemon.received:
            threading.Event().wait(0.01)
        client.close()
        thread.join(5)
        assert not thread.is_alive()
        assert isinstance(raised[0], LitebackupError) and raised[0].code == "closed"
    finally:
        release.set()
        daemon.close()


async def test_events_page_reads_after_an_event_id() -> None:
    """events.page(after=...) sends the event ID, in the sync and the async client alike."""
    daemon = ContractDaemon(lambda _received: (200, "application/json", b'{"events":[],"next_event_id":41}'))
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            assert client.events.page(after=-1).items == []
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            assert (await async_client.events.page(after=7, limit=10)).items == []
        pages = [received.query for received in daemon.received if received.path == "/v1/events/list"]
        assert pages == [{"after_event_id": "-1"}, {"after_event_id": "7", "limit": "10"}]
    finally:
        daemon.close()


async def test_async_cancellation_propagates_and_the_client_still_works() -> None:
    gate = threading.Event()

    def slow_then_fast(received: Received) -> Reply:
        if received.query.get("wait_millis"):
            gate.wait(10)
        return 200, "application/json", b'{"events":[],"next_event_id":0}'

    daemon = ContractDaemon(slow_then_fast)
    try:
        async with AsyncLitebackup(socket_path=daemon.socket_path) as client:
            task = asyncio.create_task(client.events.page(wait=30))
            while not daemon.received:  # noqa: ASYNC110 - the daemon thread fills the list
                await asyncio.sleep(0.01)
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await task
            gate.set()
            assert (await client.events.page()).next_cursor == "0"
    finally:
        gate.set()
        daemon.close()


def test_explicit_socket_never_launches(tmp_path: Path) -> None:
    with (
        pytest.raises(LitebackupError) as raised,
        Litebackup(socket_path=str(tmp_path / "missing.sock"), binary_path="/bin/false") as client,
    ):
        list(client.backups.list())
    assert raised.value.code == "connection_failed"


def executable(path: Path, script: str = "exit 0") -> str:
    path.write_text(f"#!/bin/sh\n{script}\n")
    path.chmod(path.stat().st_mode | stat.S_IXUSR)
    return str(path)


def test_binary_resolution_order(tmp_path: Path) -> None:
    on_path = tmp_path / "path"
    on_path.mkdir()
    home = tmp_path / "home"
    (home / ".local" / "bin").mkdir(parents=True)
    local = executable(home / ".local" / "bin" / "litebackup")
    environment = {"PATH": str(on_path), "HOME": str(home)}
    assert litebackup_binary(environment) == local
    found = executable(on_path / "litebackup")
    assert litebackup_binary(environment) == found
    (tmp_path / "opt").mkdir()
    (tmp_path / "explicit").mkdir()
    override = executable(tmp_path / "opt" / "litebackup")
    explicit = executable(tmp_path / "explicit" / "litebackup")
    assert litebackup_binary({**environment, "LITEBACKUP_PATH": override}) == override
    assert litebackup_binary({**environment, "LITEBACKUP_PATH": override}, explicit) == explicit
    with pytest.raises(LitebackupError) as raised:
        litebackup_binary({"PATH": str(tmp_path / "none"), "HOME": str(tmp_path / "nohome")})
    assert raised.value.code == "binary_not_found" and "cli.sh" in raised.value.message


def test_missing_binary_is_reported_on_connect(tmp_path: Path) -> None:
    environment = {"PATH": str(tmp_path), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    with pytest.raises(LitebackupError) as raised, Litebackup(session="nobinary", environment=environment) as client:
        client.connect()
    assert raised.value.code == "binary_not_found"


def test_session_sockets(tmp_path: Path) -> None:
    missing = str(tmp_path / "client.json")
    assert session_socket(None, {"XDG_RUNTIME_DIR": "/run/user/7", "HOME": str(tmp_path)}, missing) == (
        "default",
        "/run/user/7/litebackup/default/client.sock",
    )
    assert session_socket(None, {"LITEBACKUP_SESSION": "jobs", "XDG_RUNTIME_DIR": "/r", "HOME": str(tmp_path)}, missing)[0] == "jobs"
    service = tmp_path / ".config" / "litebackup"
    service.mkdir(parents=True)
    (service / "service.json").write_text(json.dumps({"format": 1, "runtime_directory": "/var/run/litebackup-user"}))
    assert session_socket("web", {"HOME": str(tmp_path)}, missing)[1] == "/var/run/litebackup-user/web/client.sock"
    system = tmp_path / "client.json"
    system.write_text(json.dumps({"format": 1, "uid": os.getuid(), "runtime_directory": "/run/litebackup"}))
    assert session_socket("web", {"HOME": str(tmp_path)}, str(system))[1] == "/run/litebackup/web/client.sock"
    with pytest.raises(LitebackupError):
        session_socket("Bad Name", {}, missing)


def test_session_socket_denies_a_relative_home_or_temporary_directory(tmp_path: Path) -> None:
    missing = str(tmp_path / "client.json")
    with pytest.raises(LitebackupError) as raised:
        session_socket(None, {"HOME": "user", "XDG_RUNTIME_DIR": str(tmp_path)}, missing)
    assert raised.value.code == "invalid_argument" and "set HOME to an absolute directory" in raised.value.message
    with pytest.raises(LitebackupError) as raised:
        session_socket(None, {"HOME": str(tmp_path), "TMPDIR": "tmp"}, missing)
    assert raised.value.code == "invalid_argument" and "set XDG_RUNTIME_DIR or TMPDIR" in raised.value.message


@pytest.mark.parametrize(
    "content",
    [
        '{"runtime_directory": "/run/litebackup"}',
        '{"format": "1.10.0", "uid": 0, "runtime_directory": "/run/litebackup"}',
        '{"format": "1.12.0", "runtime_directory": "/run/litebackup"}',
        '{"format": true, "runtime_directory": "/run/litebackup"}',
        '{"format": 1}',
        "not JSON",
    ],
)
@pytest.mark.parametrize("system", [True, False])
def test_unsupported_service_format(tmp_path: Path, content: str, system: bool) -> None:
    service = tmp_path / ".config" / "litebackup" / "service.json"
    service.parent.mkdir(parents=True)
    path = tmp_path / "client.json" if system else service
    path.write_text(content)
    environment = {"HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path)}
    with pytest.raises(LitebackupError, match=r"start a fresh installation of Litebackup 2\.0\.0") as raised:
        session_socket(None, environment, str(tmp_path / "client.json"))
    assert raised.value.code == "invalid_argument"


@pytest.mark.parametrize(
    "content",
    [
        '{"format": 2, "uid": 0, "runtime_directory": "/run/litebackup"}',
        '{"format": 2, "runtime_directory": {"default": "/run/litebackup"}}',
        '{"format": 2, "runtime_directories": ["/run/litebackup"]}',
    ],
)
@pytest.mark.parametrize("system", [True, False])
def test_newer_service_format(tmp_path: Path, content: str, system: bool) -> None:
    service = tmp_path / ".config" / "litebackup" / "service.json"
    service.parent.mkdir(parents=True)
    path = tmp_path / "client.json" if system else service
    path.write_text(content)
    environment = {"HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path)}
    with pytest.raises(LitebackupError, match=r"upgrade the SDK") as raised:
        session_socket(None, environment, str(tmp_path / "client.json"))
    assert raised.value.code == "invalid_argument"


@pytest.mark.parametrize("system", [True, False])
def test_service_format_tolerates_an_optional_field(tmp_path: Path, system: bool) -> None:
    service = tmp_path / ".config" / "litebackup" / "service.json"
    service.parent.mkdir(parents=True)
    path = tmp_path / "client.json" if system else service
    path.write_text('{"format": 1, "uid": 0, "runtime_directory": "/run/litebackup", "future": true}')
    environment = {"HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path)}
    session_socket("web", environment, str(tmp_path / "client.json"))


CREDENTIAL_ID = "019f6391-ab47-7a60-980f-7027b891bdc7"
CREDENTIAL_SECRET = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
INVITE = f"litebackup_invite_{CREDENTIAL_ID}_{CREDENTIAL_SECRET}@backups.example.com"
JOIN_TOKEN = f"litebackup_join_{CREDENTIAL_ID}_{CREDENTIAL_SECRET}@backups.example.com"
API_KEY = f"litebackup_key_{CREDENTIAL_ID}_{CREDENTIAL_SECRET}@backups.example.com"


def test_invite_credentials_are_denied_without_echoing_them() -> None:
    for arguments in ({"api_key": INVITE}, {"environment": {API_KEY_ENVIRONMENT: INVITE}}):
        with pytest.raises(LitebackupError) as raised:
            Litebackup(socket_path="/tmp/x.sock", **arguments)
        assert raised.value.code == "invalid_argument"
        assert "invite token" in raised.value.message and CREDENTIAL_SECRET not in raised.value.message


def credential_stand_in(tmp_path: Path) -> tuple[str, Path, dict[str, str]]:
    """A litebackup stand-in that appends its command and the LITEBACKUP_API_KEY it got ("unset" without one) to a file."""
    binary = tmp_path / "litebackup"
    calls = tmp_path / "calls"
    binary.write_text(f"#!/bin/sh\nprintf '%s %s\\n' \"$1\" \"${{LITEBACKUP_API_KEY-unset}}\" >> '{calls}'\n")
    binary.chmod(0o755)
    environment = {"PATH": os.environ.get("PATH", ""), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    return str(binary), calls, environment


# Each connect: LITEBACKUP_API_KEY, the api_key argument, and what launch got. Without
# either the daemon uses the key it saved.
CONNECTS = [
    (None, JOIN_TOKEN, f"launch {JOIN_TOKEN}"),
    (JOIN_TOKEN, API_KEY, f"launch {API_KEY}"),
    (API_KEY, None, f"launch {API_KEY}"),
    (JOIN_TOKEN, None, f"launch {JOIN_TOKEN}"),
    (None, None, "launch unset"),
    # An empty api_key is no credential, whatever the variable holds.
    (JOIN_TOKEN, "", "launch "),
]


@pytest.mark.parametrize(("variable", "api_key", "launched"), CONNECTS)
async def test_launch_gets_the_credential(tmp_path: Path, variable: str | None, api_key: str | None, launched: str) -> None:
    client_types: list[type[Litebackup] | type[AsyncLitebackup]] = [Litebackup, AsyncLitebackup]
    for index, client_type in enumerate(client_types):
        directory = tmp_path / str(index)
        directory.mkdir()
        binary, calls, environment = credential_stand_in(directory)
        if variable is not None:
            environment[API_KEY_ENVIRONMENT] = variable
        client = client_type(session="unit", binary_path=binary, environment=environment, api_key=api_key)
        with pytest.raises(LitebackupError):
            if isinstance(client, AsyncLitebackup):
                await client.connect()
            else:
                client.connect()
        if isinstance(client, AsyncLitebackup):
            await client.close()
        else:
            client.close()
        assert calls.read_text().splitlines() == [launched]


def test_foreground_backup_gets_the_api_key(tmp_path: Path) -> None:
    binary, calls, environment = credential_stand_in(tmp_path)
    environment[API_KEY_ENVIRONMENT] = JOIN_TOKEN
    with (
        Litebackup(session="unit", binary_path=binary, environment=environment, api_key=API_KEY) as client,
        contextlib.suppress(LitebackupError),
    ):
        client.backups.once(tmp_path / "app.sqlite")
    assert calls.read_text().splitlines() == [f"backup {API_KEY}"]


def test_release_with_default_keys() -> None:
    assert find_release((METADATA / "package-metadata-2.1.2.json").read_text()).version == "2.1.2"
    with pytest.raises(SignatureError):
        find_release((METADATA / "package-metadata-2.1.2-tampered.json").read_text())


def test_release_metadata() -> None:
    fixture_key_id = "01a21b80-c106-7d2a-ab03-c305fbb7d46f"
    fixture_keys = {fixture_key_id: "iUAcapVFbnp7ojjxLMff2rnx4XZR5wLfLhnjoJY1hhI"}
    metadata = (METADATA / "package-metadata.json").read_text()
    release = find_release(metadata, keys=fixture_keys)
    assert release.version == "1.8.0" and release.channels == ["stable"]
    assert release.file("litebackup-linux-amd64").sha256 == "67191ad43a02b3bc4637506825f6c76d749abdc05a65d201a63fd09cbbbcbe60"
    with pytest.raises(LookupError):
        find_release(metadata, version="0.3.1", keys=fixture_keys)
    with pytest.raises(SignatureError):
        find_release((METADATA / "package-metadata-tampered.json").read_text(), keys=fixture_keys)
    with pytest.raises(SignatureError):
        find_release(metadata, keys={fixture_key_id: "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"})
    with pytest.raises(SignatureError):
        find_release(metadata)


async def test_stopping_with_an_empty_name_or_id_sends_nothing() -> None:
    daemon = ContractDaemon(empty_rules)
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            with pytest.raises(LitebackupError) as raised:
                client.backups.stop("")
            assert raised.value.code == "invalid_argument"
            with pytest.raises(LitebackupError) as raised:
                client.backups.stop_rule("")
            assert raised.value.code == "invalid_argument"
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            with pytest.raises(LitebackupError) as raised:
                await async_client.backups.stop("")
            assert raised.value.code == "invalid_argument"
            with pytest.raises(LitebackupError) as raised:
                await async_client.backups.stop_rule("")
            assert raised.value.code == "invalid_argument"
        assert daemon.received == []
    finally:
        daemon.close()


def echo_rule_latency(received: Received) -> Reply:
    body = cast(dict[str, Any], received.json())
    rule = {"id": "rule", "path": body["path"], "latency_millis": body.get("latency_millis")}
    return 200, "application/json", json.dumps(rule).encode()


async def test_backup_start_sends_a_latency_in_milliseconds_and_reads_it_back() -> None:
    daemon = ContractDaemon(echo_rule_latency)
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            assert client.backups.start("/var/lib/app/a.db", latency=timedelta(minutes=2)).latency == timedelta(minutes=2)
            assert client.backups.start("/var/lib/app/a.db").latency is None
            for too_long in (timedelta(hours=25), -1):
                with pytest.raises(LitebackupError) as raised:
                    client.backups.start("/var/lib/app/a.db", latency=too_long)
                assert raised.value.code == "invalid_argument"
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            assert (await async_client.backups.start("/var/lib/app/a.db", latency=0.25)).latency == timedelta(milliseconds=250)
        bodies = [received.json() for received in daemon.received if received.path == "/v1/backup-rules/start"]
        assert bodies == [
            {"path": "/var/lib/app/a.db", "latency_millis": 120_000},
            {"path": "/var/lib/app/a.db"},
            {"path": "/var/lib/app/a.db", "latency_millis": 250},
        ]
    finally:
        daemon.close()


def process_exists(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


async def test_launch_failed_carries_the_command_message(tmp_path: Path) -> None:
    """launch_failed carries the launch command's own message, which it asks for as JSON."""
    client_types: tuple[type[Litebackup] | type[AsyncLitebackup], ...] = (Litebackup, AsyncLitebackup)
    for index, client_type in enumerate(client_types):
        directory = tmp_path / str(index)
        directory.mkdir()
        binary = directory / "litebackup"
        arguments = directory / "arguments"
        binary.write_text(
            "#!/bin/sh\n"
            f"echo \"$@\" > '{arguments}'\n"
            f'echo \'{{"event":"warning","code":"{spec_codes.NOT_CONFIGURED}","message":"the server waits for setup"}}\' >&2\n'
            f'echo \'{{"code":"{spec_codes.UNAUTHENTICATED}","message":"this machine has not joined a server"}}\' >&2\n'
            "exit 1\n"
        )
        binary.chmod(0o755)
        environment = {"PATH": os.environ.get("PATH", ""), "HOME": str(directory), "XDG_RUNTIME_DIR": str(directory / "run")}
        client = client_type(session="unit", binary_path=str(binary), environment=environment)
        with pytest.raises(LitebackupError) as raised:
            if isinstance(client, AsyncLitebackup):
                await client.connect()
            else:
                client.connect()
        if isinstance(client, AsyncLitebackup):
            await client.close()
        else:
            client.close()
        assert raised.value.code == ErrorCode.LAUNCH_FAILED
        assert raised.value.message == "starting Litebackup failed: this machine has not joined a server"
        assert arguments.read_text() == "launch --session unit --stdout-format json\n"
    assert _launch.launch_denial("plain text\n") == (ErrorCode.LAUNCH_FAILED, "plain text")


def test_a_launch_that_denies_another_credential_reports_drain_required(tmp_path: Path) -> None:
    message = "drain it first with litebackup drain, then change the key"
    binary = executable(tmp_path / "litebackup", f'echo \'{{"code":"{spec_codes.DRAIN_REQUIRED}","message":"{message}"}}\' >&2\nexit 1')
    environment = {"PATH": os.environ.get("PATH", ""), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    client = Litebackup(session="unit", binary_path=binary, environment=environment)
    with pytest.raises(LitebackupError) as raised:
        client.connect()
    client.close()
    assert raised.value.code == ErrorCode.DRAIN_REQUIRED
    assert raised.value.message == f"starting Litebackup failed: {message}"


async def test_cancelling_an_async_launch_reaps_the_daemon(tmp_path: Path) -> None:
    pid_file = tmp_path / "launch.pid"
    binary = executable(tmp_path / "litebackup", f'echo $$ > "{pid_file}"\nexec {shutil.which("sleep")} 30')
    environment = {"PATH": str(tmp_path), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    client = AsyncLitebackup(session="slowlaunch", binary_path=binary, environment=environment)
    task = asyncio.create_task(client.connect())
    while not pid_file.exists() or not pid_file.read_text().strip():  # noqa: ASYNC110 - the launch process writes the file
        await asyncio.sleep(0.01)
    pid = int(pid_file.read_text())
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert not process_exists(pid)
    await client.close()


def sleeping_binary(tmp_path: Path) -> tuple[str, Path, dict[str, str]]:
    """A litebackup stub that records its PID and sleeps, with an environment that finds nothing else."""
    pid_file = tmp_path / "job.pid"
    binary = executable(tmp_path / "litebackup", f'echo $$ > "{pid_file}"\nexec {shutil.which("sleep")} 30')
    return binary, pid_file, {"PATH": str(tmp_path), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}


def started_pid(pid_file: Path) -> int:
    for _ in range(500):
        if pid_file.exists() and pid_file.read_text().strip():
            return int(pid_file.read_text())
        threading.Event().wait(0.01)
    raise AssertionError("the job did not start")


async def test_once_on_a_closed_client_runs_nothing(tmp_path: Path) -> None:
    binary, pid_file, environment = sleeping_binary(tmp_path)
    client = Litebackup(session="jobs", binary_path=binary, environment=environment)
    client.close()
    with pytest.raises(LitebackupError) as raised:
        client.backups.once(tmp_path / "app.sqlite")
    assert raised.value.code == "closed"
    async_client = AsyncLitebackup(session="jobs", binary_path=binary, environment=environment)
    await async_client.close()
    with pytest.raises(LitebackupError) as raised:
        await async_client.backups.once(tmp_path / "app.sqlite")
    assert raised.value.code == "closed"
    assert not pid_file.exists()


def test_close_ends_a_running_foreground_backup(tmp_path: Path) -> None:
    binary, pid_file, environment = sleeping_binary(tmp_path)
    client = Litebackup(session="jobs", binary_path=binary, environment=environment)
    raised: list[BaseException] = []

    def back_up() -> None:
        try:
            client.backups.once(tmp_path / "app.sqlite")
        except LitebackupError as error:
            raised.append(error)

    thread = threading.Thread(target=back_up)
    thread.start()
    pid = started_pid(pid_file)
    client.close()
    thread.join(5)
    assert not thread.is_alive()
    assert isinstance(raised[0], LitebackupError) and raised[0].code == "closed"
    assert not process_exists(pid)


async def test_async_close_ends_a_running_foreground_backup(tmp_path: Path) -> None:
    binary, pid_file, environment = sleeping_binary(tmp_path)
    client = AsyncLitebackup(session="jobs", binary_path=binary, environment=environment)
    task = asyncio.create_task(client.backups.once(tmp_path / "app.sqlite"))
    pid = await asyncio.to_thread(started_pid, pid_file)
    await client.close()
    assert not process_exists(pid)
    with pytest.raises(LitebackupError) as raised:
        await asyncio.wait_for(task, 5)
    assert raised.value.code == "closed"


def stubborn_binary(tmp_path: Path) -> tuple[str, Path, dict[str, str]]:
    """A litebackup stub that ignores SIGTERM."""
    pid_file = tmp_path / "job.pid"
    script = f'trap "" TERM\necho $$ > "{pid_file}"\nwhile :; do {shutil.which("sleep")} 0.05; done'
    binary = executable(tmp_path / "litebackup", script)
    return binary, pid_file, {"PATH": str(tmp_path), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}


async def test_cancelling_once_kills_a_job_that_ignores_sigterm(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_foreground, "STOP_GRACE_SECONDS", 0.2)
    binary, pid_file, environment = stubborn_binary(tmp_path)
    client = AsyncLitebackup(session="jobs", binary_path=binary, environment=environment)
    task = asyncio.create_task(client.backups.once(tmp_path / "app.sqlite"))
    pid = await asyncio.to_thread(started_pid, pid_file)
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await asyncio.wait_for(task, 5)
    assert not process_exists(pid)
    await client.close()


def test_sync_once_stops_after_its_timeout_and_grace(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_wire, "DEADLINE_GRACE_SECONDS", 0.2)
    binary, pid_file, environment = stubborn_binary(tmp_path)
    with Litebackup(session="jobs", binary_path=binary, environment=environment) as client:
        with pytest.raises(LitebackupError) as raised:
            client.backups.once(tmp_path / "app.sqlite", timeout=0.1)
        assert raised.value.code == "timeout"
        assert not process_exists(int(pid_file.read_text()))


def test_close_during_connect_leaves_no_connection(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    listener.bind(str(tmp_path / "client.sock"))
    listener.listen()
    transport = SyncTransport(str(tmp_path / "client.sock"))
    opened: list[socket.socket] = []

    closer: list[threading.Thread] = []

    class ClosingSocket(socket.socket):
        def __init__(self, *args: Any, **kwargs: Any) -> None:
            super().__init__(*args, **kwargs)
            opened.append(self)
            # close() from another thread while the connection is being set up; give it a moment to finish.
            closed = threading.Event()

            def close() -> None:
                transport.close()
                closed.set()

            closer.append(threading.Thread(target=close))
            closer[0].start()
            closed.wait(0.2)

    monkeypatch.setattr(socket, "socket", ClosingSocket)
    try:
        started = time.monotonic()
        with pytest.raises(LitebackupError) as raised:
            transport.request("GET", "/v1/backup-rules/list", None, 10)
        assert raised.value.code == "closed"
        assert time.monotonic() - started < 5, "the call waited for its deadline instead of seeing close()"
        closer[0].join(5)
        assert len(opened) == 1 and opened[0].fileno() == -1
    finally:
        listener.close()


async def test_async_close_during_connect_leaves_no_connection(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    accepted: list[asyncio.StreamWriter] = []
    server = await asyncio.start_unix_server(lambda _reader, writer: accepted.append(writer), str(tmp_path / "client.sock"))
    transport = AsyncTransport(str(tmp_path / "client.sock"))
    opened: list[asyncio.StreamWriter] = []
    original = asyncio.open_unix_connection

    async def closing_open(path: str) -> tuple[asyncio.StreamReader, asyncio.StreamWriter]:
        reader, writer = await original(path)
        opened.append(writer)
        await transport.close()
        return reader, writer

    monkeypatch.setattr(asyncio, "open_unix_connection", closing_open)
    try:
        with pytest.raises(LitebackupError) as raised:
            await transport.request("GET", "/v1/backup-rules/list", None, 5)
        assert raised.value.code == "closed"
        assert len(opened) == 1 and opened[0].is_closing()
    finally:
        # The server may accept the connection only after the client side closed it.
        for _ in range(100):
            if accepted:
                break
            await asyncio.sleep(0.01)
        server.close()
        for writer in accepted:
            writer.close()
        await server.wait_closed()


class ClosingDaemon:
    """Answers or closes each request in turn, as plan says, holding the first two answers until both arrive.

    Holding them makes the first two calls use two connections, which the pool then keeps idle.
    """

    def __init__(self, socket_path: str, plan: list[str]) -> None:
        self.plan = plan
        self.requests = 0
        # The method and path of each request, in the order they arrived.
        self.routes: list[str] = []
        self.connections = 0
        self._lock = threading.Lock()
        self._both_arrived = threading.Barrier(2)
        self._listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self._listener.bind(socket_path)
        self._listener.listen()
        threading.Thread(target=self._accept, daemon=True).start()

    def _accept(self) -> None:
        while True:
            try:
                connection, _ = self._listener.accept()
            except OSError:
                return
            with self._lock:
                self.connections += 1
            threading.Thread(target=self._serve, args=(connection,), daemon=True).start()

    def _serve(self, connection: socket.socket) -> None:
        with connection:
            received = b""
            while True:
                while b"\r\n\r\n" not in received:
                    data = connection.recv(65536)
                    if not data:
                        return
                    received += data
                head, _, received = received.partition(b"\r\n\r\n")
                method, path, _ = head.split(b"\r\n", 1)[0].decode().split(" ", 2)
                with self._lock:
                    index = self.requests
                    self.requests += 1
                    self.routes.append(f"{method} {path}")
                if self.plan[index] == "close":
                    return
                if index < 2:
                    self._both_arrived.wait(5)
                body = b'{"rules":[]}'
                connection.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s" % (len(body), body))

    def close(self) -> None:
        self._listener.close()


# The daemon's plan for a GET after two calls left two idle connections, the calls the GET makes, and the code it fails with.
# Its reused connection closes without an answer, so it is sent once more on a new connection, and only once: a
# second idle connection is never tried, and a second closed connection fails the call.
RESENDS = [
    (["answer", "answer", "close", "answer"], 2, None),
    (["answer", "answer", "close", "close", "answer"], 2, "connection_failed"),
]


@pytest.mark.parametrize(("plan", "sent", "code"), RESENDS)
def test_a_get_on_a_closed_reused_connection_is_sent_once_more(tmp_path: Path, plan: list[str], sent: int, code: str | None) -> None:
    daemon = ClosingDaemon(str(tmp_path / "client.sock"), plan)
    transport = SyncTransport(str(tmp_path / "client.sock"))
    try:
        filling = [threading.Thread(target=transport.request, args=("GET", "/v1/backup-rules/list", None, 10)) for _ in range(2)]
        for thread in filling:
            thread.start()
        for thread in filling:
            thread.join(10)
        assert (daemon.requests, len(transport._idle)) == (2, 2)
        if code is None:
            assert transport.request("GET", "/v1/backup-rules/list", None, 10).status == 200
        else:
            with pytest.raises(LitebackupError) as raised:
                transport.request("GET", "/v1/backup-rules/list", None, 10)
            assert raised.value.code == code
        assert (daemon.requests - 2, daemon.connections) == (sent, 3)
    finally:
        transport.close()
        daemon.close()


@pytest.mark.parametrize(("plan", "sent", "code"), RESENDS)
async def test_async_a_get_on_a_closed_reused_connection_is_sent_once_more(
    tmp_path: Path, plan: list[str], sent: int, code: str | None
) -> None:
    daemon = ClosingDaemon(str(tmp_path / "client.sock"), plan)
    transport = AsyncTransport(str(tmp_path / "client.sock"))
    try:
        await asyncio.gather(*(transport.request("GET", "/v1/backup-rules/list", None, 10) for _ in range(2)))
        assert (daemon.requests, len(transport._idle)) == (2, 2)
        if code is None:
            assert (await transport.request("GET", "/v1/backup-rules/list", None, 10)).status == 200
        else:
            with pytest.raises(LitebackupError) as raised:
                await transport.request("GET", "/v1/backup-rules/list", None, 10)
            assert raised.value.code == code
        assert (daemon.requests - 2, daemon.connections) == (sent, 3)
    finally:
        await transport.close()
        daemon.close()


def test_a_post_on_a_closed_reused_connection_is_never_sent_again(tmp_path: Path) -> None:
    daemon = ClosingDaemon(str(tmp_path / "client.sock"), ["answer", "answer", "close", "answer"])
    transport = SyncTransport(str(tmp_path / "client.sock"))
    try:
        filling = [threading.Thread(target=transport.request, args=("GET", "/v1/backup-rules/list", None, 10)) for _ in range(2)]
        for thread in filling:
            thread.start()
        for thread in filling:
            thread.join(10)
        with pytest.raises(LitebackupError) as raised:
            transport.request("POST", "/v1/databases/sync", b'{"name":"app.sqlite"}', 10)
        assert raised.value.code == "connection_failed"
        assert daemon.requests == 3
        assert daemon.routes[2] == "POST /v1/databases/sync"
    finally:
        transport.close()
        daemon.close()


class FailoverDaemon:
    """Answers a failover start, then every long-poll with a role change, so role callbacks keep coming."""

    def __init__(self) -> None:
        self.page = 0
        self.stopped_before_stop_request: list[bool] = []
        self.failover: Any = None
        self.daemon = ContractDaemon(self.reply)

    def reply(self, received: Received) -> Reply:
        database = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "state": "syncing"}
        if received.path == "/v1/failovers/start":
            writer = {"name": "app.sqlite", "active": True, "this_machine": True, "writer_machine_label": "a"}
            body: object = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "database": database, "writer": writer}
        elif received.path == "/v1/backup-rules/stop":
            self.stopped_before_stop_request.append(bool(self.failover and self.failover.stopped))
            body = {"lease_pending": False}
        elif received.query.get("after_event_id") == "-1":
            body = {"events": [], "next_event_id": 0}
        else:
            threading.Event().wait(0.01)
            self.page += 1
            role = "replica" if self.page % 2 else "origin"
            event = {"id": self.page, "time": "2026-01-01T00:00:00Z", "type": "role_changed", "message": role, "name": "app.sqlite"}
            body = {"events": [{**event, "role": role}], "next_event_id": self.page}
        return 200, "application/json", json.dumps(body).encode()


def test_stopping_following_awaits_a_running_callback_and_stops_callbacks() -> None:
    fake = FailoverDaemon()
    entered = threading.Event()
    gate = threading.Event()
    calls: list[str] = []

    def on_role_change(role: str) -> None:
        calls.append(role)
        entered.set()
        gate.wait(5)

    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start("/data/app.sqlite", on_role_change=on_role_change)
            assert entered.wait(5)
            ending = threading.Thread(target=failover._stop_following)
            ending.start()
            ending.join(0.2)
            assert ending.is_alive(), "_stop_following() returned while a callback was running"
            gate.set()
            ending.join(5)
            assert not ending.is_alive()
            count = len(calls)
            threading.Event().wait(0.1)
            assert len(calls) == count
            thread = failover._thread
        assert not thread.is_alive()
    finally:
        gate.set()
        fake.daemon.close()


async def test_failover_stop_turns_off_callbacks_before_the_stop_request() -> None:
    fake = FailoverDaemon()
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            fake.failover = client.failovers.start("/data/app.sqlite")
            fake.failover.stop()
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as async_client:
            fake.failover = await async_client.failovers.start("/data/app.sqlite")
            await fake.failover.stop()
        assert fake.stopped_before_stop_request == [True, True]
    finally:
        fake.daemon.close()


async def test_failover_requires_explicit_discard_local() -> None:
    starts: list[object] = []

    class FailoverStartDaemon(FailoverDaemon):
        def reply(self, received: Received) -> Reply:
            if received.path == "/v1/failovers/start":
                starts.append(received.json())
            return super().reply(received)

    fake = FailoverStartDaemon()
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            fake.failover = client.failovers.start("/data/app.sqlite")
            fake.failover.stop()
            fake.failover = client.failovers.start("/data/app.sqlite", discard_local=True)
            fake.failover.stop()
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as async_client:
            fake.failover = await async_client.failovers.start("/data/app.sqlite", discard_local=True)
            await fake.failover.stop()
        assert starts == [
            {"path": "/data/app.sqlite"},
            {"path": "/data/app.sqlite", "discard_local": True},
            {"path": "/data/app.sqlite", "discard_local": True},
        ]
    finally:
        fake.daemon.close()


def test_close_ends_a_failover_callback_waiting_on_the_client() -> None:
    hang = threading.Event()

    class HangingWriter(FailoverDaemon):
        def reply(self, received: Received) -> Reply:
            if received.path == "/v1/databases/get-writer":
                hang.wait(10)
            return super().reply(received)

    fake = HangingWriter()
    entered = threading.Event()
    raised: list[BaseException | None] = []

    started = threading.Event()

    def on_role_change(role: str) -> None:
        # The start role's call may come before start() returns and binds failover.
        assert started.wait(5)
        if entered.is_set():
            return
        entered.set()
        try:
            failover.writer()
            raised.append(None)
        except LitebackupError as error:
            raised.append(error)

    try:
        client = Litebackup(socket_path=fake.daemon.socket_path)
        failover = client.failovers.start("/data/app.sqlite", on_role_change=on_role_change)
        started.set()
        assert entered.wait(5)
        threading.Event().wait(0.1)
        closing = threading.Thread(target=client.close)
        closing.start()
        closing.join(5)
        assert not closing.is_alive(), "close() waited on a callback that waits on the client"
        assert len(raised) == 1 and isinstance(raised[0], LitebackupError) and raised[0].code == "closed"
    finally:
        hang.set()
        fake.daemon.close()


class ExpiredCursorDaemon:
    """Answers a failover's first long-poll with cursor_expired, then a fresh cursor, a role of origin, and one role change."""

    def __init__(self, failed_role_reads: int = 0) -> None:
        self.failed_role_reads = failed_role_reads
        self.reads: list[str] = []
        self.log_end_reads = 0
        self.role_reads = 0
        self.fresh_pages = 0
        self.daemon = ContractDaemon(self.reply)

    def reply(self, received: Received) -> Reply:
        database = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "state": "syncing"}
        after = received.query.get("after_event_id", "0")
        status = 200
        if received.path == "/v1/failovers/start":
            writer = {"name": "app.sqlite", "active": True, "this_machine": False, "writer_machine_label": "a"}
            body: object = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "replica", "database": database, "writer": writer}
        elif received.path == "/v1/backup-rules/stop":
            self.reads.append("stop")
            body = {"lease_pending": False}
        elif received.path == "/v1/databases/get":
            assert received.query.get("name") == "app.sqlite"
            self.role_reads += 1
            if self.role_reads <= self.failed_role_reads:
                self.reads.append("role failed")
                status, body = 503, {"code": spec_codes.UNAVAILABLE, "message": "the daemon is busy"}
            else:
                self.reads.append("role")
                body = database
        elif after == "-1":
            self.log_end_reads += 1
            if self.log_end_reads > 1:
                self.reads.append("log end")
            body = {"events": [], "next_event_id": 7 if self.log_end_reads == 1 else 20}
        elif after == "7":
            status = 410
            body = {"code": ErrorCode.CURSOR_EXPIRED, "message": "events after 7 are no longer kept"}
        elif after == "20" and self.fresh_pages == 0:
            self.fresh_pages += 1
            self.reads.append("after 20")
            event = {"id": 21, "time": "2026-01-01T00:00:00Z", "type": "role_changed", "message": "replica", "name": "app.sqlite"}
            body = {"events": [{**event, "role": "replica"}], "next_event_id": 21}
        else:
            threading.Event().wait(0.05)
            body = {"events": [], "next_event_id": int(after)}
        return status, "application/json", json.dumps(body).encode()

    def resume_expectations(self) -> tuple[list[str], list[str]]:
        """The errors and roles the failover reports, then the reads the daemon sees, once it follows from the fresh cursor."""
        role_read_failed = self.failed_role_reads > 0
        # The role the start answered comes first.
        reported = ["replica", ErrorCode.CURSOR_EXPIRED, *([spec_codes.UNAVAILABLE] if role_read_failed else []), "origin", "replica"]
        # The log's end is read once: a failed role read keeps the cursor it took.
        return reported, ["log end", *(["role failed"] if role_read_failed else []), "role", "log end", "after 20"]


@pytest.mark.parametrize("failed_role_reads", [0, 1])
def test_failover_resumes_from_the_log_end_on_an_expired_cursor(failed_role_reads: int) -> None:
    fake = ExpiredCursorDaemon(failed_role_reads)
    heard: list[str] = []
    followed = threading.Event()

    def on_role_change(role: str) -> None:
        heard.append(role)
        # The first replica is the start's; the second comes from the fresh cursor.
        if heard.count("replica") == 2:
            followed.set()

    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start(
                "/data/app.sqlite", on_role_change=on_role_change, on_error=lambda error: heard.append(error_code(error))
            )
            assert followed.wait(5)
            threading.Event().wait(0.2)
            assert (heard, fake.reads) == fake.resume_expectations()
            failover.stop()
    finally:
        fake.daemon.close()


@pytest.mark.parametrize("failed_role_reads", [0, 1])
async def test_async_failover_resumes_from_the_log_end_on_an_expired_cursor(failed_role_reads: int) -> None:
    fake = ExpiredCursorDaemon(failed_role_reads)
    heard: list[str] = []
    followed = asyncio.Event()

    def on_role_change(role: str) -> None:
        heard.append(role)
        # The first replica is the start's; the second comes from the fresh cursor.
        if heard.count("replica") == 2:
            followed.set()

    try:
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as client:
            failover = await client.failovers.start(
                "/data/app.sqlite", on_role_change=on_role_change, on_error=lambda error: heard.append(error_code(error))
            )
            await asyncio.wait_for(followed.wait(), 5)
            await asyncio.sleep(0.2)
            assert (heard, fake.reads) == fake.resume_expectations()
            await failover.stop()
    finally:
        fake.daemon.close()


def test_failover_stopped_on_an_expired_cursor_reads_nothing_more() -> None:
    fake = ExpiredCursorDaemon()
    started = threading.Event()
    stopped = threading.Event()
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:

            def stop_on_error(error: Exception) -> None:
                assert started.wait(5)
                failover.stop()
                stopped.set()

            failover = client.failovers.start("/data/app.sqlite", on_error=stop_on_error)
            started.set()
            assert stopped.wait(5)
            failover._join()
            assert fake.reads == ["stop"]
    finally:
        fake.daemon.close()


class OlderDaemon:
    """Starts an origin failover, then answers its first long-poll as a 1.x daemon put at the socket after the client connected."""

    def __init__(self) -> None:
        self.long_polls = 0
        self.daemon = ContractDaemon(self.reply)

    def reply(self, received: Received) -> Reply:
        if received.path == "/v1/failovers/start":
            database = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "state": "syncing"}
            writer = {"name": "app.sqlite", "active": True, "this_machine": True, "writer_machine_label": "a"}
            body: object = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "database": database, "writer": writer}
        elif received.query.get("after_event_id") == "-1":
            body = {"events": [], "next_event_id": 7}
        else:
            self.long_polls += 1
            self.daemon.later_version, self.daemon.later_version_set = "1.22.0", True
            body = {"events": [], "next_event_id": 7}
        return 200, "application/json", json.dumps(body).encode()


def test_failover_ends_on_an_older_daemon() -> None:
    fake = OlderDaemon()
    roles: list[str] = []
    errors: list[str] = []
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start(
                "/data/app.sqlite", on_role_change=roles.append, on_error=lambda error: errors.append(error_code(error))
            )
            await_reported(lambda: len(errors) == 1)
            failover._join()
            # Following ended: the role is unknown and nothing is read again.
            assert (roles, errors, fake.long_polls) == (["origin", "unknown"], [ErrorCode.DAEMON_UNSUPPORTED], 1)
            assert failover.role == "unknown"
            # The older daemon refuses the rule stop too.
            with pytest.raises(LitebackupError) as stopped:
                failover.stop()
            assert stopped.value.code == ErrorCode.DAEMON_UNSUPPORTED
    finally:
        fake.daemon.close()


async def test_async_failover_ends_on_an_older_daemon() -> None:
    fake = OlderDaemon()
    roles: list[str] = []
    errors: list[str] = []
    try:
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as client:
            failover = await client.failovers.start(
                "/data/app.sqlite", on_role_change=roles.append, on_error=lambda error: errors.append(error_code(error))
            )
            await await_reported_async(lambda: len(errors) == 1)
            await asyncio.wait_for(failover._task, 5)
            # Following ended: the role is unknown and nothing is read again.
            assert (roles, errors, fake.long_polls) == (["origin", "unknown"], [ErrorCode.DAEMON_UNSUPPORTED], 1)
            assert failover.role == "unknown"
            # The older daemon refuses the rule stop too.
            with pytest.raises(LitebackupError) as stopped:
                await failover.stop()
            assert stopped.value.code == ErrorCode.DAEMON_UNSUPPORTED
    finally:
        fake.daemon.close()


class RoleDaemon:
    """Starts an origin failover, then answers long-polls and role reads normally, every one with an error, or none.

    Once returned is set, the log's end is 9 and the long-poll from the start's cursor 7 holds a role change
    older than the role read and a refusal made while the daemon was stopped.
    """

    def __init__(self, long_polls: str = "empty pages") -> None:
        self.long_polls = long_polls
        self.returned = False
        # What role reads answer, how many there were, and the events the look past the log end 9 finds.
        self.role_read = "origin"
        self.role_reads = 0
        self.raced_changes: dict[str, Any] = {"events": [], "next_event_id": 9}
        # From which role read on the database reads as conflicted, as a refused file does; 0 never.
        self.conflicted_from_read = 0
        self.log_end_cursors: list[str] = []
        self.hang = threading.Event()
        self.daemon = ContractDaemon(self.reply)

    def reply(self, received: Received) -> Reply:
        database = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "state": "syncing"}
        after = received.query.get("after_event_id", "0")
        status = 200
        if received.path == "/v1/failovers/start":
            writer = {"name": "app.sqlite", "active": True, "this_machine": True, "writer_machine_label": "a"}
            body: object = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "database": database, "writer": writer}
        elif received.path == "/v1/backup-rules/stop":
            body = {"lease_pending": False}
        elif "wait_millis" not in received.query and received.path == "/v1/events/list":
            if self.returned and after != "-1":
                # The look past the log end after the role read.
                body = self.raced_changes if after == "9" else {"events": [], "next_event_id": int(after)}
            else:
                if self.returned:
                    self.log_end_cursors.append(after)
                # Once returned, the first log end read is 9 and later ones find the raced changes' end.
                body = {
                    "events": [],
                    "next_event_id": (
                        7 if not self.returned else 9 if len(self.log_end_cursors) == 1 else self.raced_changes["next_event_id"]
                    ),
                }
        elif self.long_polls != "empty pages":
            # Long-polls and role reads fail alike, so the role stays unknown.
            if self.long_polls == "no answer":
                self.hang.wait(10)
            status, body = 503, {"code": spec_codes.UNAVAILABLE, "message": "the daemon is busy"}
        elif received.path == "/v1/databases/get":
            self.role_reads += 1
            body = {**database, "role": self.role_read}
            if 0 < self.conflicted_from_read <= self.role_reads:
                body["state"] = "conflicted"
        elif self.returned and after == "7":
            older = {"id": 8, "time": "2026-01-01T00:00:00Z", "type": "role_changed", "message": "replica", "name": "app.sqlite"}
            older["role"] = "replica"
            denial = {"id": 9, "time": "2026-01-01T00:01:00Z", "type": "denied", "message": DENIED_MESSAGE, "name": "app.sqlite"}
            denial["path"] = "/data/app.sqlite"
            raced = self.raced_changes["events"] if isinstance(self.raced_changes["events"], list) else []
            body = {"events": [older, denial, *raced], "next_event_id": max([9, *(event["id"] for event in raced)])}
        else:
            threading.Event().wait(0.05)
            body = {"events": [], "next_event_id": int(after)}
        return status, "application/json", json.dumps(body).encode()

    def close(self) -> None:
        self.hang.set()
        self.daemon.close()


def error_code(error: Exception) -> ErrorCode | str:
    """The code of an error a failover reported: a failed read, never a callback's own failure here."""
    assert isinstance(error, LitebackupError), error
    return error.code


def await_reported(condition: Any, seconds: float = 5) -> None:
    """Polls every 10 ms until the callbacks reported what condition checks, failing after seconds."""
    deadline = time.monotonic() + seconds
    while not condition():
        assert time.monotonic() < deadline, "timed out"
        time.sleep(0.01)


async def await_reported_async(condition: Any, seconds: float = 5) -> None:
    """See await_reported."""
    deadline = time.monotonic() + seconds
    while not condition():
        assert time.monotonic() < deadline, "timed out"
        await asyncio.sleep(0.01)


def test_failover_reports_the_start_role_once_and_is_unknown_once_stopped() -> None:
    fake = RoleDaemon()
    roles: list[str] = []
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start("/data/app.sqlite", on_role_change=roles.append)
            await_reported(lambda: roles == ["origin"])
            time.sleep(0.2)
            assert roles == ["origin"]
            failover.stop()
            assert failover.role == "unknown" and not failover.is_origin
    finally:
        fake.close()


def test_failover_role_is_unknown_while_the_daemon_is_stopped() -> None:
    fake = RoleDaemon()
    roles: list[str] = []
    errors: list[str] = []
    denials: list[str] = []
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start(
                "/data/app.sqlite",
                on_role_change=roles.append,
                on_denied=denials.append,
                on_error=lambda error: errors.append(error_code(error)),
            )
            await_reported(lambda: roles == ["origin"])
            assert failover.is_origin
            fake.daemon.stop()
            stopped = time.monotonic()
            await_reported(lambda: len(roles) == 2)
            assert time.monotonic() - stopped < 1, "the role becomes unknown at once"
            assert roles == ["origin", "unknown"] and not failover.is_origin
            assert errors[0] == ErrorCode.CONNECTION_FAILED
            fake.returned = True
            fake.daemon.serve()
            await_reported(lambda: denials == [DENIED_MESSAGE])
            time.sleep(0.2)
            # The role read reports origin; the older role change in the kept cursor's page is skipped,
            # and the older refusal is reported without changing the role the read gave.
            assert roles == ["origin", "unknown", "origin"] and failover.is_origin
            # The log's end is read before the role read and again after it.
            assert fake.log_end_cursors == ["-1", "-1"]
            failover.stop()
    finally:
        fake.close()


async def test_async_failover_role_is_unknown_while_the_daemon_is_stopped() -> None:
    fake = RoleDaemon()
    roles: list[str] = []
    denials: list[str] = []
    try:
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as client:
            failover = await client.failovers.start("/data/app.sqlite", on_role_change=roles.append, on_denied=denials.append)
            await await_reported_async(lambda: roles == ["origin"])
            fake.daemon.stop()
            stopped = time.monotonic()
            await await_reported_async(lambda: len(roles) == 2)
            assert time.monotonic() - stopped < 1, "the role becomes unknown at once"
            assert roles == ["origin", "unknown"] and not failover.is_origin
            fake.returned = True
            fake.daemon.serve()
            await await_reported_async(lambda: denials == [DENIED_MESSAGE])
            await asyncio.sleep(0.2)
            assert roles == ["origin", "unknown", "origin"] and failover.is_origin
            # The log's end is read before the role read and again after it.
            assert fake.log_end_cursors == ["-1", "-1"]
            await failover.stop()
            assert failover.role == "unknown"
    finally:
        fake.close()


@pytest.mark.parametrize("long_polls", ["answered errors", "no answer"])
def test_failover_role_the_daemon_does_not_confirm_is_unknown_after_the_limit(long_polls: str, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_failover, "FAILOVER_EVENT_WAIT_SECONDS", 0.1)
    monkeypatch.setattr(_failover, "ROLE_CONFIRMATION_LIMIT_SECONDS", 0.4)
    fake = RoleDaemon(long_polls)
    roles: list[str] = []
    errors: list[str] = []
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            started = time.monotonic()
            failover = client.failovers.start(
                "/data/app.sqlite", on_role_change=roles.append, on_error=lambda error: errors.append(error_code(error))
            )
            await_reported(lambda: len(roles) == 2)
            elapsed = time.monotonic() - started
            assert roles == ["origin", "unknown"] and not failover.is_origin
            assert 0.4 <= elapsed < 0.9, f"the role became unknown after {elapsed:.2f} s, want about 0.4"
            assert errors[0] == (ErrorCode.TIMEOUT if long_polls == "no answer" else spec_codes.UNAVAILABLE)
            fake.hang.set()
            failover.stop()
    finally:
        fake.close()


async def test_async_failover_role_the_daemon_does_not_answer_is_unknown_after_the_limit(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_failover, "FAILOVER_EVENT_WAIT_SECONDS", 0.1)
    monkeypatch.setattr(_failover, "ROLE_CONFIRMATION_LIMIT_SECONDS", 0.4)
    fake = RoleDaemon("no answer")
    roles: list[str] = []
    try:
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as client:
            started = time.monotonic()
            failover = await client.failovers.start("/data/app.sqlite", on_role_change=roles.append)
            await await_reported_async(lambda: len(roles) == 2)
            elapsed = time.monotonic() - started
            assert roles == ["origin", "unknown"] and not failover.is_origin
            assert 0.4 <= elapsed < 0.9, f"the role became unknown after {elapsed:.2f} s, want about 0.4"
            fake.hang.set()
            await failover.stop()
    finally:
        fake.close()


def test_failover_refreshes_role_after_logged_change() -> None:
    fake = RoleDaemon()
    fake.role_read = "replica"
    raced = [
        {"id": 10, "time": "2026-01-01T00:02:00Z", "type": "role_changed", "message": "origin", "name": "app.sqlite", "role": "origin"},
        {"id": 11, "time": "2026-01-01T00:03:00Z", "type": "role_changed", "message": "replica", "name": "app.sqlite", "role": "replica"},
    ]
    fake.raced_changes = {"events": raced, "next_event_id": 11}
    roles: list[str] = []
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start("/data/app.sqlite", on_role_change=roles.append)
            await_reported(lambda: roles == ["origin"])
            fake.daemon.stop()
            await_reported(lambda: len(roles) == 2)
            fake.returned = True
            fake.daemon.serve()
            await_reported(lambda: len(roles) == 3)
            time.sleep(0.3)
            # The first role read raced the role changes, so it is read again; the long-poll from the kept cursor reports neither.
            assert roles == ["origin", "unknown", "replica"]
            assert fake.role_reads == 2
            failover.stop()
    finally:
        fake.close()


def test_failover_refreshes_role_after_logged_denial() -> None:
    fake = RoleDaemon()
    fake.conflicted_from_read = 2
    denial = {"id": 10, "time": "2026-01-01T00:02:00Z", "type": "denied", "message": DENIED_MESSAGE, "name": "app.sqlite"}
    fake.raced_changes = {"events": [denial], "next_event_id": 10}
    roles: list[str] = []
    denials: list[str] = []
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start("/data/app.sqlite", on_role_change=roles.append, on_denied=denials.append)
            await_reported(lambda: roles == ["origin"])
            fake.daemon.stop()
            await_reported(lambda: len(roles) == 2)
            fake.returned = True
            fake.daemon.serve()
            await_reported(lambda: fake.role_reads >= 2)
            time.sleep(0.3)
            # The first role read raced the refusal, so it is read again: no stale origin, and each refusal once.
            assert roles == ["origin", "unknown"] and not failover.is_origin
            assert denials == [DENIED_MESSAGE, DENIED_MESSAGE]
            failover.stop()
    finally:
        fake.close()


def test_a_read_a_closing_client_ended_clears_the_role_without_a_callback() -> None:
    roles: list[str] = []
    status = _decode.decode(models.FailoverStatus, {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin"})
    failover = _failover._FailoverState(status, roles.append, None, None)
    progress = _failover._FollowProgress(7)
    # The client's close ends calls in flight with closed before it stops following.
    assert failover._retry_delay(LitebackupError(ErrorCode.CLOSED, "the client is closed"), progress) is None
    assert failover.role == "unknown" and roles == []


def fixed_log_end_events(after: int, own_change_in_scan: bool, newest: int) -> dict[str, Any]:
    """A page of events after after, as the daemon pages them: up to 1000, through newest, with next the last ID delivered.

    All are another database's, except this database's change to origin at 2500 when own_change_in_scan is set,
    and its change to replica at 2601, which exists only after the last look past the role read stopped at 2600.
    """
    events = []
    for event_id in range(after + 1, min(after + 1000, newest) + 1):
        event = {"id": event_id, "time": "2026-01-01T00:00:00Z", "type": "role_changed", "message": "origin", "name": "other.db"}
        event["role"] = "origin"
        if event_id == 2500 and own_change_in_scan:
            event["name"] = "app.sqlite"
        if event_id == 2601:
            event.update(name="app.sqlite", role="replica", message="replica")
        events.append(event)
    return {"events": events, "next_event_id": events[-1]["id"] if events else after}


class FixedLogEndDaemon:
    """Expires a failover's first cursor, then pages events through a log end of 2600 and one change after it.

    scan_condition is "unrelated events", "role change on a later page", or "expired cursor" for the look
    past the log end after the role read.
    """

    def __init__(self, scan_condition: str) -> None:
        self.scan_condition = scan_condition
        # The start's log end, the one after the expired cursor, then the end the look past the role read stops at.
        self.log_ends = [7, 100]
        self.scans = 0
        self.role_reads = 0
        self.want_role_reads = 1 if scan_condition == "unrelated events" else 2
        # The newest event: 2601 once the follower read its last role and the log end after it.
        self.newest = 2600
        self.daemon = ContractDaemon(self.reply)

    def reply(self, received: Received) -> Reply:
        database = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "state": "syncing"}
        after = int(received.query.get("after_event_id", "0"))
        own_change_in_scan = self.scan_condition == "role change on a later page"
        status = 200
        if received.path == "/v1/failovers/start":
            writer = {"name": "app.sqlite", "active": True, "this_machine": False, "writer_machine_label": "a"}
            body: object = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "replica", "database": database, "writer": writer}
        elif received.path == "/v1/backup-rules/stop":
            body = {"lease_pending": False}
        elif received.path == "/v1/databases/get":
            self.role_reads += 1
            body = database
        elif "wait_millis" in received.query:
            if after == 7:
                status, body = 410, {"code": ErrorCode.CURSOR_EXPIRED, "message": "events after 7 are no longer kept"}
            else:
                body = fixed_log_end_events(after, own_change_in_scan, self.newest)
                if not body["events"]:
                    threading.Event().wait(0.05)
        elif after == -1:
            end = self.log_ends.pop(0) if self.log_ends else self.newest
            if end == self.newest and self.role_reads == self.want_role_reads:
                # This database becomes a replica after the look stopped.
                self.newest = 2601
            body = {"events": [], "next_event_id": end}
        elif self.scan_condition == "expired cursor" and self.scans == 0:
            self.scans += 1
            status, body = 410, {"code": ErrorCode.CURSOR_EXPIRED, "message": "pruned"}
        else:
            body = fixed_log_end_events(after, own_change_in_scan, self.newest)
        return status, "application/json", json.dumps(body).encode()


SCAN_CONDITIONS = ["unrelated events", "role change on a later page", "expired cursor"]


@pytest.mark.parametrize("scan_condition", SCAN_CONDITIONS)
def test_failover_look_past_the_log_end_pages_through_a_fixed_log_end(scan_condition: str) -> None:
    fake = FixedLogEndDaemon(scan_condition)
    roles: list[str] = []
    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start("/data/app.sqlite", on_role_change=roles.append)
            await_reported(lambda: len(roles) == 3)
            time.sleep(0.2)
            # The change to replica after the fixed log end reaches the callback through the long-poll.
            assert roles == ["replica", "origin", "replica"]
            assert fake.role_reads == fake.want_role_reads
            failover.stop()
    finally:
        fake.daemon.close()


@pytest.mark.parametrize("scan_condition", SCAN_CONDITIONS)
async def test_async_failover_look_past_the_log_end_pages_through_a_fixed_log_end(scan_condition: str) -> None:
    fake = FixedLogEndDaemon(scan_condition)
    roles: list[str] = []
    try:
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as client:
            failover = await client.failovers.start("/data/app.sqlite", on_role_change=roles.append)
            await await_reported_async(lambda: len(roles) == 3)
            await asyncio.sleep(0.2)
            assert roles == ["replica", "origin", "replica"]
            assert fake.role_reads == fake.want_role_reads
            await failover.stop()
    finally:
        fake.daemon.close()


async def test_close_while_once_starts_drains_a_job_that_fills_its_output(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_foreground, "STOP_GRACE_SECONDS", 0.2)
    script = f'trap "" TERM\nwhile :; do {shutil.which("head")} -c 65536 /dev/zero >&2; done'
    binary = executable(tmp_path / "litebackup", script)
    environment = {"PATH": str(tmp_path), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    client = AsyncLitebackup(session="jobs", binary_path=binary, environment=environment)
    start = asyncio.create_subprocess_exec

    async def start_then_close(*args: Any, **kwargs: Any) -> asyncio.subprocess.Process:
        process = await start(*args, **kwargs)
        await asyncio.sleep(0.2)  # let the job fill its stderr pipe
        client._closed = True
        return process

    monkeypatch.setattr(asyncio, "create_subprocess_exec", start_then_close)
    with pytest.raises(LitebackupError) as raised:
        await asyncio.wait_for(client.backups.once(tmp_path / "app.sqlite"), 10)
    assert raised.value.code == "closed"


def test_page_limits_outside_1_to_1000_are_denied_before_sending() -> None:
    daemon = ContractDaemon(lambda received: (200, "application/json", b'{"databases": []}'))
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            for limit in (0, -1, 1001):
                for call in (client.session.status, client.databases.page):
                    with pytest.raises(LitebackupError) as raised:
                        call(limit=limit)
                    assert raised.value.code == "invalid_argument", (call, limit)
        assert not [received for received in daemon.received if received.path == "/v1/databases/list"]
    finally:
        daemon.close()


async def test_foreground_backup_with_a_missing_binary_is_binary_not_found(tmp_path: Path) -> None:
    environment = {"PATH": str(tmp_path), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    missing = str(tmp_path / "absent")
    with Litebackup(session="jobs", binary_path=missing, environment=environment) as client, pytest.raises(LitebackupError) as raised:
        client.backups.once(tmp_path / "a.db")
    assert raised.value.code == "binary_not_found"
    async with AsyncLitebackup(session="jobs", binary_path=missing, environment=environment) as async_client:
        with pytest.raises(LitebackupError) as raised:
            await async_client.backups.once(tmp_path / "a.db")
    assert raised.value.code == "binary_not_found"


def _kill_saved_pid(pid_file: Path) -> None:
    """Kills the process whose PID a stub saved, if it still runs."""
    with contextlib.suppress(FileNotFoundError, ValueError, ProcessLookupError):
        os.kill(int(pid_file.read_text()), 9)


def _job_environment(tmp_path: Path) -> dict[str, str]:
    return {"PATH": os.environ.get("PATH", ""), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}


async def test_async_once_stops_a_job_past_its_deadline(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_wire, "DEADLINE_GRACE_SECONDS", 0.1)
    monkeypatch.setattr(_foreground, "STOP_GRACE_SECONDS", 0.2)
    binary = executable(tmp_path / "litebackup", 'trap "" TERM\nwhile :; do sleep 0.05; done')
    started = time.monotonic()
    async with AsyncLitebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client:
        with pytest.raises(LitebackupError) as raised:
            await asyncio.wait_for(client.backups.once(tmp_path / "a.db", timeout=0.05), 10)
    assert raised.value.code == "timeout"
    assert time.monotonic() - started < 5


async def test_once_returns_with_open_child_output(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_foreground, "DRAIN_SECONDS", 0.2)
    child_file = tmp_path / "child.pid"
    binary = executable(tmp_path / "litebackup", f'sleep 30 >&2 &\necho $! > "{child_file}"\nexit 0')
    environment = _job_environment(tmp_path)
    try:
        started = time.monotonic()
        with Litebackup(session="jobs", binary_path=binary, environment=environment) as client:
            await asyncio.to_thread(client.backups.once, tmp_path / "a.db")
        async with AsyncLitebackup(session="jobs", binary_path=binary, environment=environment) as async_client:
            await asyncio.wait_for(async_client.backups.once(tmp_path / "a.db"), 10)
        assert time.monotonic() - started < 5
    finally:
        _kill_saved_pid(child_file)


async def test_once_cancellation_with_open_child_output(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_foreground, "STOP_GRACE_SECONDS", 0.2)
    monkeypatch.setattr(_foreground, "DRAIN_SECONDS", 0.2)
    pid_file = tmp_path / "job.pid"
    child_file = tmp_path / "child.pid"
    binary = executable(
        tmp_path / "litebackup",
        f'sleep 30 >&2 &\necho $! > "{child_file}"\ntrap "" TERM\necho $$ > "{pid_file}"\nwhile :; do sleep 0.05; done',
    )
    try:
        async with AsyncLitebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client:
            task = asyncio.create_task(client.backups.once(tmp_path / "a.db"))
            await asyncio.to_thread(started_pid, pid_file)
            task.cancel()
            with pytest.raises(asyncio.CancelledError):
                await asyncio.wait_for(task, 10)
    finally:
        _kill_saved_pid(child_file)


async def test_async_job_exit_before_deadline(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    # The exit check polls; a job that exits between two checks finished before the deadline.
    monkeypatch.setattr(_foreground, "_POLL_SECONDS", 1.0)
    monkeypatch.setattr(_foreground, "DRAIN_SECONDS", 0.1)
    process = await asyncio.create_subprocess_exec("sh", "-c", "sleep 0.05; exit 0", stderr=asyncio.subprocess.PIPE)
    _, timed_out = await _foreground.await_job_async(process, 0.3)
    assert not timed_out and process.returncode == 0


async def test_cancelling_once_while_its_deadline_stops_the_job_still_ends_the_job(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_wire, "DEADLINE_GRACE_SECONDS", 0.05)
    monkeypatch.setattr(_foreground, "STOP_GRACE_SECONDS", 0.5)
    pid_file = tmp_path / "job.pid"
    # Closes its error output and ignores SIGTERM, so only SIGKILL after the grace ends it.
    binary = executable(tmp_path / "litebackup", f'exec 2>&-\ntrap "" TERM\necho $$ > "{pid_file}"\nwhile :; do sleep 0.05; done')
    async with AsyncLitebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client:
        task = asyncio.create_task(client.backups.once(tmp_path / "a.db", timeout=0.05))
        pid = await asyncio.to_thread(started_pid, pid_file)
        await asyncio.sleep(0.3)  # the deadline passed; the job is being stopped
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
    for _ in range(40):
        if not process_exists(pid):
            break
        await asyncio.sleep(0.05)
    assert not process_exists(pid)


async def test_a_failed_job_reports_its_first_diagnostic_after_long_output(tmp_path: Path) -> None:
    script = (
        """echo '{"code":"invalid_database","message":"broken.db: not a database"}' >&2\n"""
        + f"{shutil.which('head')} -c 70000 /dev/zero | tr '\\\\0' 'x' >&2\necho >&2\n"
        + """echo '{"code":"backup_failed","message":"one file failed"}' >&2\nexit 1"""
    )
    binary = executable(tmp_path / "litebackup", script)
    async with AsyncLitebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client:
        with pytest.raises(LitebackupError) as raised:
            await client.backups.once(tmp_path / "a.db")
    assert raised.value.code == ErrorCode.BACKUP_FAILED and str(raised.value).startswith("backup_failed: ")
    assert "broken.db: not a database" in raised.value.message


_DIAGNOSED_FAILURE = (
    "2 files could not be backed up\n"
    "/var/lib/app/a.sqlite: another session writes this database (host-b)\n"
    "/var/lib/app/b.sqlite: not a database"
)


def _diagnosed_job_script() -> str:
    """A failing job whose two file diagnostics sit between long stretches of log output."""
    logs = f"{shutil.which('head')} -c 70000 /dev/zero | tr '\\\\0' 'x' >&2\necho >&2\n"
    return (
        logs
        + """echo '{"code":"busy","message":"/var/lib/app/a.sqlite: another session writes this database (host-b)"}' >&2\n"""
        + logs
        + logs
        + """echo '{"code":"invalid_database","message":"/var/lib/app/b.sqlite: not a database"}' >&2\n"""
        + logs
        + """echo '{"code":"busy","message":"2 files could not be backed up"}' >&2\nexit 1"""
    )


def test_a_failed_job_lists_every_file_diagnostic(tmp_path: Path) -> None:
    binary = executable(tmp_path / "litebackup", _diagnosed_job_script())
    with (
        Litebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client,
        pytest.raises(LitebackupError) as raised,
    ):
        client.backups.once(tmp_path / "a.db")
    assert raised.value.code == ErrorCode.BUSY
    assert raised.value.message == _DIAGNOSED_FAILURE


async def test_a_failed_async_job_lists_every_file_diagnostic(tmp_path: Path) -> None:
    binary = executable(tmp_path / "litebackup", _diagnosed_job_script())
    async with AsyncLitebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client:
        with pytest.raises(LitebackupError) as raised:
            await client.backups.once(tmp_path / "a.db")
    assert raised.value.code == ErrorCode.BUSY
    assert raised.value.message == _DIAGNOSED_FAILURE


def _many_files_job_script() -> str:
    """A failing job with 25 file diagnostics, some between long log output, whose
    final report ends without a line break while a process it started holds the output open."""
    logs = f"{shutil.which('head')} -c 40000 /dev/zero | tr '\\\\0' 'x' >&2\necho >&2\n"
    script = ""
    for number in range(1, 26):
        script += f"""echo '{{"code":"invalid_database","message":"/var/lib/app/{number}.sqlite: not a database"}}' >&2\n"""
        if number % 5 == 0:
            script += logs
    return (
        script
        + "sleep 5 >/dev/null &\n"
        + """printf '%s' '{"code":"invalid_database","message":"25 files could not be backed up"}' >&2\nexit 1"""
    )


async def test_a_failed_async_job_lists_its_first_file_diagnostics_in_order(tmp_path: Path) -> None:
    binary = executable(tmp_path / "litebackup", _many_files_job_script())
    async with AsyncLitebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client:
        with pytest.raises(LitebackupError) as raised:
            await client.backups.once(tmp_path / "a.db")
    lines = raised.value.message.split("\n")
    assert lines[0] == "25 files could not be backed up"
    assert lines[1:] == [f"/var/lib/app/{number}.sqlite: not a database" for number in range(1, 21)]


def _repeating_job_script() -> str:
    """A failing job that reports one file 25 times before a second file."""
    return (
        "for n in $(seq 25); do\n"
        + """  echo '{"code":"busy","message":"/var/lib/app/a.sqlite: another session writes this database (host-b)"}' >&2\n"""
        + "done\n"
        + """echo '{"code":"invalid_database","message":"/var/lib/app/b.sqlite: not a database"}' >&2\n"""
        + """echo '{"code":"busy","message":"2 files could not be backed up"}' >&2\nexit 1"""
    )


def test_a_failed_job_counts_each_file_once(tmp_path: Path) -> None:
    binary = executable(tmp_path / "litebackup", _repeating_job_script())
    with (
        Litebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client,
        pytest.raises(LitebackupError) as raised,
    ):
        client.backups.once(tmp_path / "a.db")
    assert raised.value.message == _DIAGNOSED_FAILURE


async def test_a_failed_async_job_counts_each_file_once(tmp_path: Path) -> None:
    binary = executable(tmp_path / "litebackup", _repeating_job_script())
    async with AsyncLitebackup(session="jobs", binary_path=binary, environment=_job_environment(tmp_path)) as client:
        with pytest.raises(LitebackupError) as raised:
            await client.backups.once(tmp_path / "a.db")
    assert raised.value.message == _DIAGNOSED_FAILURE


async def test_cancelling_an_async_close_still_ends_every_failover() -> None:
    fake = FailoverDaemon()
    try:
        client = AsyncLitebackup(socket_path=fake.daemon.socket_path)
        first = await client.failovers.start("/data/app.sqlite")
        second = await client.failovers.start("/data/app.sqlite")
        closing = asyncio.create_task(client.close())
        await asyncio.sleep(0)
        closing.cancel()
        with pytest.raises(asyncio.CancelledError):
            await closing
        assert first.stopped and second.stopped
    finally:
        fake.daemon.close()


def test_session_socket_denies_a_shared_runtime_directory(tmp_path: Path) -> None:
    missing = str(tmp_path / "client.json")
    environment = {"TMPDIR": str(tmp_path), "HOME": str(tmp_path / "user")}
    runtime_root = tmp_path / f"litebackup-{os.getuid()}"
    assert session_socket(None, environment, missing)[1] == str(runtime_root / "litebackup" / "default" / "client.sock")
    assert runtime_root.stat().st_mode & 0o777 == 0o700
    runtime_root.chmod(0o777)
    with pytest.raises(LitebackupError) as raised:
        session_socket(None, environment, missing)
    assert raised.value.code == "invalid_argument"


def test_foreground_backup_reads_an_empty_api_key_as_none(tmp_path: Path) -> None:
    binary, calls, environment = credential_stand_in(tmp_path)
    environment[API_KEY_ENVIRONMENT] = JOIN_TOKEN
    with (
        Litebackup(session="unit", binary_path=binary, environment=environment, api_key="") as client,
        contextlib.suppress(LitebackupError),
    ):
        client.backups.once(tmp_path / "app.sqlite")
    assert calls.read_text().splitlines() == ["backup "]


def test_a_draining_event_makes_the_role_unknown_until_the_next_role_change() -> None:
    roles: list[str] = []
    status = _decode.decode(models.FailoverStatus, {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin"})
    failover = _failover._FailoverState(status, roles.append, None, None)
    progress = _failover._FollowProgress(7)
    draining = {"id": 8, "time": "2026-01-01T00:00:00Z", "type": "draining", "message": "this machine is draining", "name": "app.sqlite"}
    failover._apply_event(_decode.decode(models.Event, draining), progress)
    assert roles == ["unknown"] and not failover.is_origin
    origin = {"id": 9, "time": "2026-01-01T00:01:00Z", "type": "role_changed", "message": "origin", "name": "app.sqlite", "role": "origin"}
    failover._apply_event(_decode.decode(models.Event, origin), progress)
    assert roles == ["unknown", "origin"] and failover.is_origin


def test_a_role_unknown_after_draining_is_read_again_after_a_quiet_long_poll() -> None:
    status = _decode.decode(models.FailoverStatus, {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin"})
    failover = _failover._FailoverState(status, None, None, None)
    progress = _failover._FollowProgress(7)
    quiet = _decode.decode(_wire.EventList, {"events": [], "next_event_id": 8})
    failover._read_unknown_role_again(quiet, progress)
    assert not progress.role_read_pending
    draining = {"id": 8, "time": "2026-01-01T00:00:00Z", "type": "draining", "message": "this machine is draining", "name": "app.sqlite"}
    failover._apply_event(_decode.decode(models.Event, draining), progress)
    failover._read_unknown_role_again(_decode.decode(_wire.EventList, {"events": [draining], "next_event_id": 8}), progress)
    assert not progress.role_read_pending
    failover._read_unknown_role_again(quiet, progress)
    assert progress.role_read_pending and progress.log_end_pending


def test_a_role_read_while_the_daemon_drains_reports_unknown() -> None:
    draining = {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin", "state": "syncing", "draining": True}
    assert _failover._status_role(_decode.decode(models.DatabaseStatus, draining)) == "unknown"
    del draining["draining"]
    assert _failover._status_role(_decode.decode(models.DatabaseStatus, draining)) == "origin"
    # A refused file reads as conflicted, which makes the role unknown too.
    denied = {**draining, "role": "replica", "state": "conflicted"}
    assert _failover._status_role(_decode.decode(models.DatabaseStatus, denied)) == "unknown"


def test_a_role_callback_that_stops_the_failover_hears_no_denial() -> None:
    status = _decode.decode(models.FailoverStatus, {"name": "app.sqlite", "path": "/data/app.sqlite", "role": "origin"})
    denials: list[str] = []
    failover: _failover._FailoverState

    def stop_on_unknown(role: str) -> None:
        if role == "unknown":
            failover._mark_stopped()

    failover = _failover._FailoverState(status, stop_on_unknown, denials.append, None)
    denial = {"id": 9, "time": "2026-01-01T00:01:00Z", "type": "denied", "message": DENIED_MESSAGE, "name": "app.sqlite"}
    failover._apply_event(_decode.decode(models.Event, denial), _failover._FollowProgress(7))
    assert denials == [] and failover.role == "unknown"


async def test_unusable_binary_names_its_interpreter(tmp_path: Path) -> None:
    """A binary that is there but cannot run names its interpreter line, at launch and in its message."""
    binary = tmp_path / "litebackup"
    binary.write_text("#!/nonexistent/litebackup-interpreter\n")
    binary.chmod(0o755)
    unusable_binary = (
        f"starting {binary} failed: it cannot run because the interpreter its first line names "
        "is not on this machine: #!/nonexistent/litebackup-interpreter"
    )
    environment = {"PATH": os.environ.get("PATH", ""), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    client_types: tuple[type[Litebackup] | type[AsyncLitebackup], ...] = (Litebackup, AsyncLitebackup)
    for client_type in client_types:
        client = client_type(session="unit", binary_path=str(binary), environment=environment)
        with pytest.raises(LitebackupError) as raised:
            if isinstance(client, AsyncLitebackup):
                await client.connect()
            else:
                client.connect()
        if isinstance(client, AsyncLitebackup):
            await client.close()
        else:
            client.close()
        assert raised.value.code == ErrorCode.LAUNCH_FAILED
        assert raised.value.message == unusable_binary
    assert start_failure_message(str(binary), NotADirectoryError()) == unusable_binary
    native = tmp_path / "native"
    native.write_bytes(b"\x7fELF")
    assert start_failure_message(str(native), FileNotFoundError()) == (
        f"starting {native} failed: it cannot run because its interpreter or dynamic loader is not on this machine"
    )
    absent = tmp_path / "absent"
    assert start_failure_message(str(absent), FileNotFoundError("no such file")) == f"starting {absent} failed: no such file"


def bucket_sync_daemon(bucket_versions: list[int]) -> ContractDaemon:
    """A daemon whose sync answers server version 3 and whose status reads answer the given bucket versions in turn."""
    readings = iter(bucket_versions)

    def reply(received: Received) -> Reply:
        bucket = 1 if received.path == "/v1/databases/sync" else next(readings, bucket_versions[-1])
        status: dict[str, Any] = {"name": "app.sqlite", "path": "/x", "role": "origin", "state": "synced"}
        status |= {"synced_server": {"version": 3}, "synced_bucket": {"version": bucket}}
        return 200, "application/json", json.dumps(status).encode()

    return ContractDaemon(reply)


async def test_a_bucket_sync_reads_status_until_the_bucket_holds_the_synced_version(monkeypatch: pytest.MonkeyPatch) -> None:
    """Durability is never sent: the sync is a server sync, then status reads until synced_bucket reaches synced_server."""
    monkeypatch.setattr(_wire, "BUCKET_DURABILITY_POLL_SECONDS", 0.01)
    daemon = bucket_sync_daemon([2, 3])
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            assert client.databases.sync("app.sqlite", durability=Durability.BUCKET).synced_bucket.version == 3
            assert client.databases.sync("app.sqlite").synced_bucket.version == 1
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            assert (await async_client.databases.sync("app.sqlite", durability=Durability.BUCKET)).synced_bucket.version == 3
        assert [received.path for received in daemon.received] == [
            "/v1/databases/sync",
            "/v1/databases/get",
            "/v1/databases/get",
            "/v1/databases/sync",
            "/v1/databases/sync",
            "/v1/databases/get",
        ]
        syncs = [cast(dict[str, Any], received.json()) for received in daemon.received if received.path == "/v1/databases/sync"]
        assert all("durability" not in body for body in syncs)
    finally:
        daemon.close()


async def test_a_bucket_sync_times_out(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(_wire, "BUCKET_DURABILITY_POLL_SECONDS", 0.01)
    daemon = bucket_sync_daemon([1])
    try:
        with Litebackup(socket_path=daemon.socket_path) as client, pytest.raises(LitebackupError) as raised:
            client.databases.sync("app.sqlite", durability=Durability.BUCKET, timeout=0.05)
        assert raised.value.is_code(ErrorCode.TIMEOUT) and not isinstance(raised.value, builtins.TimeoutError)
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            with pytest.raises(LitebackupError) as async_raised:
                await async_client.databases.sync("app.sqlite", durability=Durability.BUCKET, timeout=0.05)
            assert async_raised.value.is_code(ErrorCode.TIMEOUT)
    finally:
        daemon.close()


async def test_a_bucket_sync_status_read_gets_only_the_time_left(monkeypatch: pytest.MonkeyPatch) -> None:
    """A status read that hangs is cut off when the sync's timeout runs out, not after the read's own wait."""
    monkeypatch.setattr(_wire, "BUCKET_DURABILITY_POLL_SECONDS", 0.01)

    def reply(received: Received) -> Reply:
        if received.path == "/v1/databases/get":
            time.sleep(2)
        status: dict[str, Any] = {"name": "app.sqlite", "path": "/x", "role": "origin", "state": "synced"}
        status |= {"synced_server": {"version": 3}, "synced_bucket": {"version": 1}}
        return 200, "application/json", json.dumps(status).encode()

    daemon = ContractDaemon(reply)
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            started = time.monotonic()
            with pytest.raises(LitebackupError) as raised:
                client.databases.sync("app.sqlite", durability=Durability.BUCKET, timeout=0.3)
            assert raised.value.is_code(ErrorCode.TIMEOUT) and time.monotonic() - started < 1.5
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            started = time.monotonic()
            with pytest.raises(LitebackupError) as async_raised:
                await async_client.databases.sync("app.sqlite", durability=Durability.BUCKET, timeout=0.3)
            assert async_raised.value.is_code(ErrorCode.TIMEOUT) and time.monotonic() - started < 1.5
    finally:
        daemon.close()


def lock_unavailable(_received: Received) -> Reply:
    return 409, "application/json", b'{"code":"lock_unavailable","message":"another machine holds the write lock"}'


async def test_try_acquire_answers_none_while_another_machine_holds_the_lock() -> None:
    daemon = ContractDaemon(lock_unavailable)
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            assert client.databases.try_acquire("app.sqlite", path="/data/app.sqlite") is None
            with pytest.raises(LitebackupError) as raised:
                client.databases.acquire("app.sqlite", path="/data/app.sqlite", require_existing=True)
            assert raised.value.is_code(ErrorCode.LOCK_UNAVAILABLE)
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            assert await async_client.databases.try_acquire("app.sqlite", path="/data/app.sqlite") is None
        bodies = [cast(dict[str, Any], received.json()) for received in daemon.received]
        assert [body.get("existing") for body in bodies] == [None, True, None]
    finally:
        daemon.close()


def event(event_id: int, event_type: str, name: str) -> dict[str, Any]:
    return {"id": event_id, "time": "2026-12-07T10:00:00Z", "type": event_type, "name": name, "message": ""}


def event_pages(received: Received) -> Reply:
    after = int(received.query.get("after_event_id", "0"))
    if after < 2:
        page = {"events": [event(1, "acquired", "main.sqlite"), event(2, "released", "other.sqlite")], "next_event_id": 2}
    else:
        page = {"events": [event(3, "released", "main.sqlite"), event(4, "acquired", "main.sqlite")], "next_event_id": 4}
    return 200, "application/json", json.dumps(page).encode()


async def test_watch_yields_the_asked_types_and_name_and_moves_past_the_rest() -> None:
    daemon = ContractDaemon(event_pages)
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            watched = client.events.watch(types=[EventType.RELEASED], name="main.sqlite")
            released = next(watched)
            watched.close()
            assert (released.id, released.type, released.name) == (3, EventType.RELEASED, "main.sqlite")
            with pytest.raises(LitebackupError) as raised:
                next(client.events.watch(types=[]))
            assert raised.value.code == ErrorCode.INVALID_ARGUMENT
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            async_watched = async_client.events.watch(after=-1, types=[EventType.ACQUIRED])
            assert (await anext(async_watched)).id == 1
            await async_watched.aclose()
        assert [received.query.get("after_event_id") for received in daemon.received] == [None, "2", "-1"]
    finally:
        daemon.close()


def version_pages(received: Received) -> Reply:
    """Pages of two versions; the cursor is the server's, opaque to the SDK, and a malformed one is invalid_argument."""
    cursor = received.query.get("cursor", "0")
    if not cursor.isdigit():
        return 400, "application/json", b'{"code":"invalid_argument","message":"cursor is not a cursor of this list","field":"cursor"}'
    after = int(cursor)
    versions = [{"version": version, "state_digest": "00", "time": "2026-12-07T10:00:00Z"} for version in (after + 1, after + 2)]
    page: dict[str, Any] = {"versions": versions, "next_cursor": str(after + 2)} if after < 4 else {"versions": [], "next_cursor": None}
    return 200, "application/json", json.dumps(page).encode()


def test_versions_pages_follow_next_cursor_to_the_end() -> None:
    daemon = ContractDaemon(version_pages)
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            first = client.databases.versions_page("app.sqlite", limit=2)
            assert [version.version for version in first.items] == [1, 2] and first.next_cursor == "2"
            second = client.databases.versions_page("app.sqlite", cursor=first.next_cursor, limit=2)
            assert [version.version for version in second.items] == [3, 4] and second.next_cursor == "4"
            last = client.databases.versions_page("app.sqlite", cursor=second.next_cursor)
            assert last.items == [] and last.next_cursor is None
            with pytest.raises(LitebackupError) as raised:
                client.databases.versions_page("app.sqlite", cursor="not a cursor")
            assert raised.value.code == ErrorCode.INVALID_ARGUMENT
    finally:
        daemon.close()


@pytest.mark.parametrize("code", ["lock_unavailable", "not_found", "conflict", "rule_exists", "timeout", "unavailable"])
def test_every_code_is_one_error_type(code: str) -> None:
    """No code has a class of its own, and none is the built-in TimeoutError; is_code checks the code."""
    error = new_error(code, "message", status=409, request_id="r", field=None, attributes={})
    assert type(error) is LitebackupError and error.code is ErrorCode(code) and str(error) == f"{code}: message"
    assert error.is_code(ErrorCode(code)) and error.is_code(code) and not error.is_code("other")
    assert not isinstance(error, builtins.TimeoutError)
    assert error.lease_cleanup is None


def test_an_unknown_code_is_stored_as_sent() -> None:
    error = new_error("future_code", "message", status=503)
    assert type(error.code) is str and error.code == "future_code"
    assert error.is_code("future_code") and not error.is_code("unknown")
    assert str(error) == "future_code: message" and "future_code" in repr(error)


def test_a_rule_exists_error_carries_the_saved_rule() -> None:
    rule = {"id": "rule", "path": "/x", "name": "x", "name_prefix": "", "watch": "poll", "latency_millis": 1500, "failover": False}
    error = new_error("rule_exists", "a rule already exists", status=409, request_id=None, field=None, attributes={"rule": rule})
    assert error.is_code(ErrorCode.RULE_EXISTS) and error.rule is not None
    assert (error.rule.id, error.rule.watch, error.rule.latency) == ("rule", WatchMethod.POLL, timedelta(milliseconds=1500))
    assert new_error("conflict", "busy", status=409, request_id=None, field=None, attributes={}).rule is None


def deny_launch(*_arguments: object) -> None:
    raise AssertionError("writer_ready started the daemon")


async def deny_launch_async(*_arguments: object) -> None:
    raise AssertionError("writer_ready started the daemon")


async def test_writer_ready_never_starts_the_daemon(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """A session whose daemon is not running is unavailable, connection_failed, and no daemon starts."""
    monkeypatch.setattr(client_module, "launch_daemon", deny_launch)
    monkeypatch.setattr(client_module, "launch_daemon_async", deny_launch_async)
    environment = {"XDG_RUNTIME_DIR": str(tmp_path), "HOME": str(tmp_path)}
    with Litebackup(session="readiness", environment=environment) as client:
        readiness = client.databases.writer_ready("main.sqlite")
    assert not readiness and readiness.reason == ReadinessReason.UNAVAILABLE
    assert readiness.error is not None and readiness.error.is_code(ErrorCode.CONNECTION_FAILED)
    async with AsyncLitebackup(session="readiness", environment=environment) as async_client:
        async_readiness = await async_client.databases.writer_ready("main.sqlite")
    assert async_readiness.reason == ReadinessReason.UNAVAILABLE
    assert async_readiness.error is not None and async_readiness.error.is_code(ErrorCode.CONNECTION_FAILED)


async def test_writer_ready_timeout_bounds_waiting_on_another_connect() -> None:
    """A connect in progress elsewhere holds the connect lock; writer_ready answers unavailable within its timeout."""
    daemon = ContractDaemon(lambda _received: (500, "text/plain", b""))
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            with client._connect_lock:
                started = time.monotonic()
                readiness = client.databases.writer_ready("main.sqlite", timeout=0.1)
            assert time.monotonic() - started < 0.5
            assert readiness.reason == ReadinessReason.UNAVAILABLE
            assert readiness.error is not None and readiness.error.is_code(ErrorCode.TIMEOUT) and readiness.error.status == 0
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            async_client._connect_lock = asyncio.Lock()
            async with async_client._connect_lock:
                started = time.monotonic()
                async_readiness = await async_client.databases.writer_ready("main.sqlite", timeout=0.1)
            assert time.monotonic() - started < 0.5
            assert async_readiness.reason == ReadinessReason.UNAVAILABLE
            assert async_readiness.error is not None and async_readiness.error.is_code(ErrorCode.TIMEOUT)
        assert daemon.received == []
    finally:
        daemon.close()


async def test_writer_ready_raises_closed() -> None:
    client = Litebackup(socket_path="/nonexistent/client.sock")
    client.close()
    with pytest.raises(LitebackupError) as raised:
        client.databases.writer_ready("main.sqlite")
    assert raised.value.is_code(ErrorCode.CLOSED)
    async_client = AsyncLitebackup(socket_path="/nonexistent/client.sock")
    await async_client.close()
    with pytest.raises(LitebackupError) as async_raised:
        await async_client.databases.writer_ready("main.sqlite")
    assert async_raised.value.is_code(ErrorCode.CLOSED)


def test_the_connect_probe_has_a_deadline() -> None:
    assert _wire.connect_probe().deadline_seconds == _wire.CONNECT_PROBE_SECONDS == 30
    assert _wire.connect_probe(0.25).deadline_seconds == 0.25


async def test_events_page_rejects_after_and_cursor_together_as_invalid() -> None:
    daemon = ContractDaemon(lambda _received: (200, "application/json", b'{"events":[],"next_event_id":0}'))
    try:
        with Litebackup(socket_path=daemon.socket_path) as client, pytest.raises(LitebackupError) as raised:
            client.events.page(after=5, cursor="WzVd")
        assert raised.value.is_code(ErrorCode.INVALID_ARGUMENT)
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            with pytest.raises(LitebackupError) as async_raised:
                await async_client.events.page(after=0, cursor="WzVd")
            assert async_raised.value.is_code(ErrorCode.INVALID_ARGUMENT)
        assert daemon.received == []
    finally:
        daemon.close()


async def test_versions_rejects_a_negative_limit_as_invalid() -> None:
    with Litebackup(socket_path="/nonexistent/client.sock") as client, pytest.raises(LitebackupError) as raised:
        list(client.databases.versions("main.sqlite", limit=-1))
    assert raised.value.is_code(ErrorCode.INVALID_ARGUMENT)


async def test_lists_stop_on_a_repeated_or_empty_cursor() -> None:
    """A daemon that answers the cursor it was given, or an empty one, cannot make a list loop."""

    def reply(received: Received) -> Reply:
        cursor = received.query.get("cursor", "")
        database = {"name": f"page-{cursor or 'first'}", "path": "/x", "role": "origin", "state": "synced"}
        if received.path == "/v1/databases/list":
            return 200, "application/json", json.dumps({"databases": [database], "next_cursor": cursor or "same"}).encode()
        if received.path == "/v1/backup-rules/list":
            return 200, "application/json", json.dumps({"rules": [], "next_cursor": ""}).encode()
        return 200, "application/json", json.dumps({"prefixes": [], "replicas": [database], "next_cursor": "same"}).encode()

    daemon = ContractDaemon(reply)
    try:
        with Litebackup(socket_path=daemon.socket_path) as client:
            assert [database.name for database in client.databases.list()] == ["page-first", "page-same"]
            assert list(client.backups.list()) == []
            assert len(client.replicas.list().replicas) == 2
        async with AsyncLitebackup(socket_path=daemon.socket_path) as async_client:
            assert [database.name async for database in async_client.databases.list()] == ["page-first", "page-same"]
            assert len((await async_client.replicas.list()).replicas) == 2
        assert len(daemon.received) == 2 + 1 + 2 + 2 + 2
    finally:
        daemon.close()


async def test_a_callback_that_raises_never_fails_close() -> None:
    """Without on_error a callback's failure is dropped; following goes on and closing the client succeeds."""
    fake = RoleDaemon()
    calls: list[Role] = []

    def on_role_change(role: Role) -> None:
        calls.append(role)
        raise RuntimeError("the app's callback failed")

    try:
        with Litebackup(socket_path=fake.daemon.socket_path) as client:
            failover = client.failovers.start("/data/app.sqlite", on_role_change=on_role_change)
            await_reported(lambda: calls == [Role.ORIGIN])
            assert failover.is_origin
        async with AsyncLitebackup(socket_path=fake.daemon.socket_path) as async_client:
            async_failover = await async_client.failovers.start("/data/app.sqlite", on_role_change=on_role_change)
            await await_reported_async(lambda: len(calls) == 2)
            assert async_failover.is_origin
    finally:
        fake.close()
