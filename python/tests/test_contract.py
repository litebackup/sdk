"""Runs the language-neutral fixtures in testdata/contract, which the Go and TypeScript SDKs run too.

Every fixture runs against both Litebackup and AsyncLitebackup.
"""

from __future__ import annotations

import asyncio
import enum
import inspect
import json
import os
import re
import threading
import time
from collections.abc import AsyncIterator, Callable, Iterator
from contextlib import AbstractAsyncContextManager
from datetime import datetime, timedelta
from pathlib import Path
from types import SimpleNamespace
from typing import Any, cast

import pytest

from litebackup import (
    MINIMUM_DAEMON_VERSION,
    AcquireResult,
    AsyncFailover,
    AsyncLitebackup,
    BackupRule,
    DatabaseStatus,
    Durability,
    ErrorCode,
    Event,
    Failover,
    Litebackup,
    LitebackupError,
    ReadinessReason,
    ReleaseResult,
    Role,
    ShutdownResult,
    Writer,
    WriterReadiness,
    _wire,
    models,
)
from litebackup._binary import litebackup_binary
from litebackup._credential import credential_type
from litebackup._decode import decode
from litebackup._foreground import start_failure
from litebackup._generated import models as wire_models
from litebackup.integrations import _startup
from litebackup.integrations.fastapi import backup_lifespan

from .contract_daemon import ContractDaemon, Received, Reply

CONTRACT_ROOT = Path(__file__).resolve().parents[2] / "testdata" / "contract"
Client = Litebackup | AsyncLitebackup


def fixture_names(fixture_directory: str) -> list[str]:
    return sorted(path.stem for path in (CONTRACT_ROOT / fixture_directory).glob("*.json"))


def fixture_umask() -> int:
    """This process's umask, read by setting it and putting it back, apart from how the SDK reads it."""
    previous = os.umask(0)
    os.umask(previous)
    return previous


def read_fixture(fixture_directory: str, name: str, cwd: str = "/") -> dict[str, Any]:
    text = (CONTRACT_ROOT / fixture_directory / f"{name}.json").read_text()
    substituted = text.replace("{cwd}", json.dumps(cwd)[1:-1]).replace('"{umask}"', str(fixture_umask()))
    loaded: dict[str, Any] = json.loads(substituted)
    return loaded


def duration(text: str | None) -> float | None:
    """A fixture duration such as 1500ms or -1s, in seconds."""
    if text is None:
        return None
    match = re.fullmatch(r"(-?\d+(?:\.\d+)?)(ms|s|m|h)", text)
    assert match, text
    return float(match[1]) * {"ms": 0.001, "s": 1, "m": 60, "h": 3600}[match[2]]


def path_argument(value: Any) -> Any:
    """{"$path": ...} becomes a relative pathlib.Path, which resolves against the working directory."""
    if isinstance(value, dict) and "$path" in value:
        return Path(value["$path"])
    return value


def operation_call(operation: str, args: dict[str, Any]) -> tuple[str, str, list[Any], dict[str, Any]]:
    """The group, method, and arguments of a fixture operation in the Python API."""
    keyword: dict[str, Any] = {}

    def pass_keywords(*names: str, convert: Callable[[Any], Any] = lambda value: value) -> None:
        for name in names:
            if name in args:
                keyword[name] = convert(args[name])

    group, _, method = operation.partition(".")
    positional: list[Any] = []
    if operation == "session.summary":
        pass
    elif operation in ("session.status", "databases.page"):
        pass_keywords("cursor", "limit")
    elif operation == "session.shutdown":
        pass_keywords("durability")
        pass_keywords("timeout", convert=duration)
    elif operation in ("databases.get", "databases.sync", "databases.writer", "backups.stop", "replicas.stop"):
        positional = [args["name"]]
    elif operation == "databases.offload":
        positional = [args["name"]]
        pass_keywords("durability")
    elif operation == "databases.restore":
        positional = [args["name"], path_argument(args.get("path"))]
        pass_keywords("version")
        pass_keywords("time", convert=datetime.fromisoformat)
        pass_keywords("umask")
    elif operation == "databases.revert":
        positional = [args["name"]]
        pass_keywords("version")
        pass_keywords("time", convert=datetime.fromisoformat)
    elif operation == "databases.acquire":
        positional = [args["name"]]
        pass_keywords("path", convert=path_argument)
        pass_keywords("maintenance", "offload_on_release", "offload_durability", "machine_label", "discard_local", "require_existing")
        pass_keywords("timeout", convert=duration)
        pass_keywords("lock_timeout", convert=duration)
        pass_keywords("umask")
    elif operation == "databases.release":
        positional = [args["name"]]
        pass_keywords("durability", "offload")
        pass_keywords("timeout", convert=duration)
    elif operation == "backups.start":
        positional = [path_argument(args["source"])]
        pass_keywords("name", "prefix", "exclude", "maximum_local_databases", "offload_durability", "offload_rollback_journal")
        pass_keywords("latency", convert=duration)
    elif operation == "backups.stop_rule":
        positional = [args["id"]]
    elif operation == "replicas.start":
        positional = [args["name"], path_argument(args.get("path"))]
        pass_keywords("write_protection")
        pass_keywords("timeout", convert=duration)
    elif operation == "replicas.start_prefix":
        positional = [args["prefix"], args.get("directory")]
        pass_keywords("write_protection")
    elif operation == "replicas.stop_prefix":
        positional = [args["prefix"], args.get("directory")]
    elif operation == "events.page":
        pass_keywords("after", "cursor", "limit")
        pass_keywords("wait", convert=duration)
    elif operation not in ("backups.list", "replicas.list"):
        raise AssertionError(f"no Python mapping for {operation}")
    return group, method, positional, keyword


async def invoke(client: Client, operation: str, args: dict[str, Any]) -> Any:
    group, method, positional, keyword = operation_call(operation, args)
    answer = getattr(getattr(client, group), method)(*positional, **keyword)
    if inspect.isasyncgen(answer):
        return [item async for item in answer]
    if inspect.isgenerator(answer):
        return list(answer)
    return await answer if inspect.isawaitable(answer) else answer


async def connect(client: Client) -> None:
    answer = client.connect()
    if inspect.isawaitable(answer):
        await answer


async def close(client: Client) -> None:
    answer = client.close()
    if inspect.isawaitable(answer):
        await answer


@pytest.fixture(params=["sync", "async"])
def client_mode(request: pytest.FixtureRequest) -> str:
    client_mode: str = request.param
    return client_mode


def make_client(client_mode: str, daemon: ContractDaemon) -> Client:
    return Litebackup(socket_path=daemon.socket_path) if client_mode == "sync" else AsyncLitebackup(socket_path=daemon.socket_path)


async def call_client(client_mode: str, client: Client, function: Callable[[Client], Any]) -> Any:
    """Runs a call; the sync client runs in a thread so the event loop stays free."""
    if client_mode == "sync":
        return await asyncio.to_thread(function, client)
    return await function(client)


@pytest.fixture
def daemons() -> Iterator[list[ContractDaemon]]:
    started: list[ContractDaemon] = []
    yield started
    for daemon in started:
        daemon.check_sdk_version()
        daemon.close()


def start_daemon(daemons: list[ContractDaemon], reply: Callable[[Received], Reply], client_version: str | None = "2.0.0") -> ContractDaemon:
    daemon = ContractDaemon(reply, client_version)
    daemons.append(daemon)
    return daemon


@pytest.mark.parametrize("name", fixture_names("requests"))
async def test_requests(name: str, client_mode: str, cwd: str, daemons: list[ContractDaemon]) -> None:
    fixture = read_fixture("requests", name, cwd)
    daemon = start_daemon(daemons, lambda _received: (200, "application/json", json.dumps(fixture.get("response", {})).encode()))
    client = make_client(client_mode, daemon)
    try:
        # A fixture refused before anything is sent runs on a client that has not
        # connected, so a connect probe sent first would be counted too.
        if "request" in fixture:
            await connect(client)
        if "error" in fixture:
            with pytest.raises(LitebackupError) as raised:
                await invoke(client, fixture["operation"], fixture["args"])
            assert raised.value.code == fixture["error"]["code"]
            # An error with a request is the answer's: the request went out as given.
            if "request" not in fixture:
                assert (daemon.received, daemon.probes) == ([], 0)
                return
        else:
            answer = await invoke(client, fixture["operation"], fixture["args"])
            if "result" in fixture:
                assert answer.next_cursor == fixture["result"]["next_cursor"]
        assert len(daemon.received) == 1
        sent = daemon.received[0]
        expected = fixture["request"]
        assert (sent.method, sent.path, sent.query) == (expected["method"], expected["path"], expected["query"])
        assert sent.json() == expected.get("body")
    finally:
        await close(client)


@pytest.mark.parametrize("name", fixture_names("errors"))
async def test_errors(name: str, client_mode: str, daemons: list[ContractDaemon]) -> None:
    fixture = read_fixture("errors", name)
    response = fixture["response"]
    daemon = start_daemon(
        daemons, lambda _received: (response["status"], response["content_type"], response["body"].encode(), response.get("headers", {}))
    )
    client = make_client(client_mode, daemon)
    try:
        with pytest.raises(LitebackupError) as raised:
            await invoke(client, fixture["operation"], {})
        expected = fixture["expect"]
        error = raised.value
        assert (error.message, error.status, error.request_id, error.field) == (
            expected["message"],
            expected["status"],
            expected["request_id"],
            expected["field"],
        )
        # A code this SDK knows is its ErrorCode; one it does not, such as http_502, is the plain str as sent.
        assert error.code == expected["code"]
        known = expected.get("code_known", expected["code"] in set(ErrorCode))
        assert type(error.code) is (ErrorCode if known else str)
        for check in expected.get("code_checks", [{"code": expected["code"], "matches": True}]):
            assert error.is_code(check["code"]) is check["matches"], check
            if check["code"] in set(ErrorCode):
                assert error.is_code(ErrorCode(check["code"])) is check["matches"], check
        assert str(error) == f"{expected['code']}: {expected['message']}"
        # The only attribute a fixture carries is rule_exists's rule, which error.rule decodes.
        assert set(expected["attributes"]) <= {"rule"}
        if "rule" in expected["attributes"]:
            assert error.rule == decode(BackupRule, expected["attributes"]["rule"])
        else:
            assert error.rule is None
    finally:
        await close(client)


@pytest.mark.parametrize("name", fixture_names("version"))
async def test_version(name: str, client_mode: str, daemons: list[ContractDaemon]) -> None:
    fixture = read_fixture("version", name)
    daemon = start_daemon(daemons, lambda _received: (500, "text/plain", b""), fixture["client_version"])
    client = make_client(client_mode, daemon)
    try:
        if fixture["accepted"]:
            await connect(client)
            return
        with pytest.raises(LitebackupError) as raised:
            await connect(client)
        assert raised.value.code == fixture["expect"]["code"]
        assert MINIMUM_DAEMON_VERSION in raised.value.message and "litebackup drain" in raised.value.message
        for phrase in fixture["expect"].get("message_contains", []):
            assert phrase in raised.value.message
        for phrase in fixture["expect"].get("message_excludes", []):
            assert phrase not in raised.value.message
    finally:
        await close(client)


@pytest.mark.parametrize("name", fixture_names("version-every-response"))
async def test_version_every_response(name: str, client_mode: str, daemons: list[ContractDaemon]) -> None:
    fixture = read_fixture("version-every-response", name)
    for case in fixture["cases"]:
        answer: Reply = (case["response"]["status"], "application/json", json.dumps(case["response"]["body"]).encode())

        def reply(_received: Received, answer: Reply = answer) -> Reply:
            return answer

        daemon = start_daemon(daemons, reply, fixture["connect_version"])
        daemon.later_version, daemon.later_version_set = case["client_version"], True
        client = make_client(client_mode, daemon)
        try:
            await connect(client)
            with pytest.raises(LitebackupError) as raised:
                await invoke(client, fixture["operation"], fixture["args"])
            expected = fixture["request"]
            assert [(sent.method, sent.path, sent.query) for sent in daemon.received] == [
                (expected["method"], expected["path"], expected["query"])
            ]
            assert (raised.value.code, raised.value.status) == (case["expect"]["code"], case["expect"]["status"])
            for phrase in case["expect"].get("message_contains", []):
                assert phrase in raised.value.message
            for phrase in case["expect"].get("message_excludes", []):
                assert phrase not in raised.value.message
        finally:
            await close(client)


def exchange_daemon(daemons: list[ContractDaemon], exchanges: list[dict[str, Any]]) -> ContractDaemon:
    position = iter(exchanges)
    started: list[ContractDaemon] = []

    def reply(received: Received) -> Reply:
        exchange = next(position, None)
        if exchange is None:
            return 500, "application/json", b'{"code":"unexpected","message":"no more exchanges"}'
        assert {"method": received.method, "path": received.path, "query": received.query} == exchange["request"]
        response = exchange["response"]
        # An answer's own daemon version: a string, or None for no version; the current one when absent.
        started[0].later_version_set = "client_version" in response
        started[0].later_version = response.get("client_version")
        return response["status"], "application/json", json.dumps(response["body"]).encode()

    started.append(start_daemon(daemons, reply))
    return started[0]


def iteration(client: Client, fixture: dict[str, Any]) -> Any:
    args = fixture["args"]
    operation = fixture["operation"]
    if operation == "databases.list":
        return client.databases.list()
    if operation == "backups.list":
        return client.backups.list()
    if operation == "databases.versions":
        return client.databases.versions(args["name"], cursor=args.get("cursor"), limit=args.get("limit"))
    if operation == "events.watch":
        return client.events.watch(
            after=args.get("after", 0), types=args.get("types"), name=args.get("name"), wait=duration(args.get("wait"))
        )
    if operation == "replicas.list":
        return listed(client, operation, fixture["item_key"])
    raise AssertionError(f"no Python mapping for {operation}")


def listed_items(listing: Any, key: str) -> list[Any]:
    """What replicas.list returned, as a pagination fixture's items."""
    values = [prefix.prefix for prefix in listing.prefixes] + [replica.name for replica in listing.replicas]
    return [SimpleNamespace(**{key: value}) for value in values]


def listed(client: Any, operation: str, key: str) -> Any:
    """Iterates what a list call returned, synchronously or not as the client is."""
    group, _, method = operation.partition(".")
    call = getattr(getattr(client, group), method)
    if inspect.iscoroutinefunction(call):

        async def async_items() -> AsyncIterator[Any]:
            for item in listed_items(await call(), key):
                yield item

        return async_items()
    return iter(listed_items(call(), key))


def with_spent_cleanup(body: Any, expected: Any) -> Any:
    """The release gets what closing left of the cleanup timeout, so a timeout_millis up to a
    second short of the fixture's full timeout reads as the fixture's value."""
    if not (isinstance(body, dict) and isinstance(expected, dict)):
        return body
    sent, want = body.get("timeout_millis"), expected.get("timeout_millis")
    if isinstance(sent, int) and isinstance(want, int) and 0 <= want - sent <= 1000:
        return {**body, "timeout_millis": want}
    return body


def fixture_value(value: Any) -> Any:
    """An iterated field as a fixture writes it: times as RFC 3339 in UTC."""
    if isinstance(value, datetime):
        return value.isoformat().replace("+00:00", "Z")
    return value


PAGE_FIXTURES = [(directory, name) for directory in ("pagination", "events") for name in fixture_names(directory)]


@pytest.mark.parametrize("directory_and_name", PAGE_FIXTURES)
async def test_pagination_and_events(directory_and_name: tuple[str, str], client_mode: str, daemons: list[ContractDaemon]) -> None:
    fixture_directory, name = directory_and_name
    fixture = read_fixture(fixture_directory, name)
    if "python" in fixture.get("skip", {}):
        pytest.skip(fixture["skip"]["python"])
    daemon = exchange_daemon(daemons, fixture["exchanges"])
    client = make_client(client_mode, daemon)
    item_limit = fixture.get("item_limit")
    key = fixture["item_key"]
    items: list[Any] = []
    ended: BaseException | None = None

    def list_items_sync(sync_client: Client) -> None:
        nonlocal ended
        try:
            for item in iteration(sync_client, fixture):
                items.append(fixture_value(getattr(item, key)))
                if item_limit is not None and len(items) >= item_limit:
                    break
        except LitebackupError as error:
            ended = error

    async def list_items_async(async_client: Client) -> None:
        nonlocal ended
        try:
            async for item in iteration(async_client, fixture):
                items.append(fixture_value(getattr(item, key)))
                if item_limit is not None and len(items) >= item_limit:
                    break
        except LitebackupError as error:
            ended = error

    try:
        await call_client(client_mode, client, list_items_sync if client_mode == "sync" else list_items_async)
        assert items == fixture["expect"]["items"]
        if "error" in fixture["expect"]:
            assert isinstance(ended, LitebackupError) and ended.code == fixture["expect"]["error"]["code"]
        elif ended is not None:
            raise ended
        assert len(daemon.received) == len(fixture["exchanges"])
    finally:
        await close(client)


class StepAdapter:
    """Saves its steps and fails open or close on demand."""

    def __init__(self, steps: list[str], failing: set[str]) -> None:
        self.steps = steps
        self.failing = failing
        self.open_path: str | None = None
        self.open_error = RuntimeError("open failed")
        self.close_error = RuntimeError("close failed")

    def open(self, path: str) -> str:
        self.steps.append("open")
        self.open_path = path
        if "open" in self.failing:
            raise self.open_error
        return "connection"

    def close(self, db: str) -> None:
        self.steps.append("close")
        if "close" in self.failing:
            raise self.close_error


class AsyncStepAdapter(StepAdapter):
    async def open(self, path: str) -> str:  # type: ignore[override]
        return StepAdapter.open(self, path)

    async def close(self, db: str) -> None:  # type: ignore[override]
        StepAdapter.close(self, db)


def cleanup_attributes(error: LitebackupError) -> dict[str, Any]:
    """An error's lease cleanup as a fixture writes its attributes."""
    cleanup = error.lease_cleanup
    assert cleanup is not None, error
    attributes: dict[str, Any] = {"step": str(cleanup.step), "name": cleanup.name, "path": cleanup.path}
    if cleanup.acquired is not None:
        attributes["acquired"] = cleanup.acquired
    if cleanup.durability is not None:
        attributes["durability"] = str(cleanup.durability)
    return attributes


def flatten(error: BaseException | None) -> list[BaseException]:
    if error is None:
        return []
    if isinstance(error, BaseExceptionGroup):
        return list(error.exceptions)
    return [error]


def lifecycle_daemon(daemons: list[ContractDaemon], fixture: dict[str, Any], steps: list[str], failing: set[str]) -> ContractDaemon:
    """Saves each database request as a step."""
    name = fixture["lease"]["name"]

    def reply(received: Received) -> Reply:
        step = received.path.removeprefix("/v1/databases/")
        steps.append(step)
        if step in failing:
            return 503, "application/json", json.dumps({"code": "unavailable", "message": f"{step} failed"}).encode()
        if step == "acquire":
            return 200, "application/json", json.dumps(fixture["acquire_response"]).encode()
        if step == "sync":
            synced = {
                "name": name,
                "path": "/x",
                "role": "origin",
                "state": "synced",
                "acquired": True,
                "synced_server": {"version": 3},
                "synced_bucket": {"version": 3},
            }
            return 200, "application/json", json.dumps(synced).encode()
        released = {
            "database": {"name": name, "path": "/x", "role": "origin", "state": "synced"},
            "checkpointed": False,
            "vacuumed": False,
        }
        return 200, "application/json", json.dumps(released).encode()

    return start_daemon(daemons, reply)


def check_raised(call: str, raised: BaseException | None, expected_errors: list[dict[str, Any]], raised_sources: dict[str, Any]) -> None:
    """Compares what a call raised with a fixture's list, as the Go and TypeScript runners do."""
    errors = flatten(raised)
    assert len(errors) == len(expected_errors), f"{call} raised {errors!r}"
    for actual, expected in zip(errors, expected_errors, strict=True):
        if expected.get("source") == "work":
            assert actual is raised_sources["work_error"], call
        elif expected.get("source") == "open":
            assert actual is raised_sources["adapter"].open_error, call
        elif expected.get("code") == "cancelled" and raised_sources["client_mode"] == "async":
            assert isinstance(actual, asyncio.CancelledError), call
        else:
            assert isinstance(actual, LitebackupError) and actual.code == expected["code"], actual
            if "attributes" in expected:
                assert cleanup_attributes(actual) == expected["attributes"]
            if "step" in expected:
                assert actual.lease_cleanup is not None and actual.lease_cleanup.step == expected["step"], actual
            else:
                assert actual.lease_cleanup is None, actual
            if expected.get("cause") == "close":
                assert actual.__cause__ is raised_sources["adapter"].close_error
            if expected.get("cause") == "release":
                assert isinstance(actual.__cause__, LitebackupError) and actual.__cause__.code == "unavailable"


@pytest.mark.parametrize("name", fixture_names("lifecycle"))
async def test_lifecycle(name: str, client_mode: str, cwd: str, daemons: list[ContractDaemon]) -> None:
    """Creates a pool, runs one lease with the fixture's settings, then closes the pool."""
    fixture = read_fixture("lifecycle", name, cwd)
    if "python" in fixture.get("skip", {}):
        pytest.skip(fixture["skip"]["python"])
    if client_mode == "sync" and "cancel" in fixture:
        pytest.skip("the sync client has no cancellation; async tasks cover it")
    failing = set(fixture["fail"])
    steps: list[str] = []
    lease = fixture["lease"]
    daemon = lifecycle_daemon(daemons, fixture, steps, failing)
    client = make_client(client_mode, daemon)
    adapter = StepAdapter(steps, failing) if client_mode == "sync" else AsyncStepAdapter(steps, failing)
    pool_options: dict[str, Any] = {"cleanup_timeout": duration(lease.get("cleanup_timeout"))}
    lease_options = {
        "durability": lease.get("durability"),
        "path": lease.get("path"),
        "offload": lease.get("offload", False),
        "require_existing": lease.get("require_existing", False),
    }
    raised_sources: dict[str, Any] = {"work_error": None, "adapter": adapter, "client_mode": client_mode}
    raised: BaseException | None = None
    close_raised: BaseException | None = None

    def work() -> None:
        steps.append("work")
        if "work" in failing:
            raised_sources["work_error"] = RuntimeError("work failed")
            raise raised_sources["work_error"]

    def lease_sync(sync_client: Client) -> None:
        nonlocal raised, close_raised
        assert isinstance(sync_client, Litebackup)
        try:
            pool = sync_client.databases.pool(adapter, **pool_options)
        except BaseException as error:
            raised = error
            return
        try:
            with pool.lease(lease["name"], **lease_options):
                work()
        except BaseException as error:
            raised = error
        try:
            pool.close()
        except BaseException as error:
            close_raised = error

    async def lease_async(async_client: Client) -> None:
        nonlocal raised, close_raised
        assert isinstance(async_client, AsyncLitebackup)
        try:
            pool = async_client.databases.pool(cast(AsyncStepAdapter, adapter), **pool_options)
        except BaseException as error:
            raised = error
            return

        async def lease_task() -> None:
            async with pool.lease(lease["name"], **lease_options):
                steps.append("work")
                if fixture.get("cancel") in ("work", "work-returns"):
                    task = asyncio.current_task()
                    assert task is not None
                    task.cancel()
                    try:
                        await asyncio.sleep(1)
                    except asyncio.CancelledError as error:
                        if fixture["cancel"] == "work":
                            raised_sources["work_error"] = error
                            raise
                if "work" in failing:
                    raised_sources["work_error"] = RuntimeError("work failed")
                    raise raised_sources["work_error"]

        await async_client.connect()
        task = asyncio.create_task(lease_task())
        if fixture.get("cancel") == "before":
            task.cancel()
        try:
            await task
        except BaseException as error:
            raised = error
        try:
            await pool.close()
        except BaseException as error:
            close_raised = error

    try:
        if client_mode == "sync":
            await asyncio.to_thread(lease_sync, client)
        else:
            await lease_async(client)
    finally:
        await close(client)
    expect = fixture["expect"]
    assert steps == expect["steps"]
    if expect.get("open_path"):
        assert adapter.open_path == expect["open_path"]
    if expect.get("created_file"):
        assert os.path.exists(expect["created_file"])
    if expect.get("missing_file"):
        assert not os.path.exists(expect["missing_file"])
    for received in daemon.received:
        if received.path == "/v1/databases/acquire":
            expected_body = expect["acquire_body"]
        elif received.path == "/v1/databases/release":
            expected_body = expect["release_body"]
        else:
            continue
        assert with_spent_cleanup(received.json(), expected_body) == expected_body, received.path
    check_raised("the lease", raised, expect["raised"], raised_sources)
    check_raised("closing the pool", close_raised, expect["close_raised"], raised_sources)


def test_fixture_directories_exist() -> None:
    assert os.path.isdir(CONTRACT_ROOT / "requests")


@pytest.mark.parametrize("name", fixture_names("credentials"))
def test_contract_credentials(name: str) -> None:
    fixture = read_fixture("credentials", name)
    expect = fixture.get("expect")
    if expect:
        with pytest.raises(LitebackupError) as raised:
            credential_type(fixture["api_key"])
        assert (raised.value.code, raised.value.message) == (expect["code"], expect["message"])
        credential = fixture["api_key"].strip().rpartition("@")[0]
        # The ID and the secret, litebackup_<type>_<id>_<secret>, are never repeated, whole or apart.
        repeatable = [credential, *credential.split("_")[2:4]]
        assert not [part for part in repeatable if part and part in raised.value.message]
        return
    assert credential_type(fixture["api_key"]) == fixture.get("type")


def test_status_times() -> None:
    """The databases-get answer carries the server time as synced_server.time and the archive time as synced_bucket.archived."""
    status = decode(DatabaseStatus, read_fixture("requests", "databases-get")["response"])
    assert status.synced_server.time == datetime.fromisoformat("2026-11-15T09:31:00Z")
    assert status.synced_bucket.archived == datetime.fromisoformat("2026-11-15T09:30:00Z")


def test_rule_latency() -> None:
    """A rule's latency_millis decodes as a timedelta, and null as None when the rule uses the server's."""
    assert decode(BackupRule, read_fixture("requests", "backup-start-latency")["response"]).latency == timedelta(milliseconds=250)
    assert decode(BackupRule, read_fixture("requests", "backup-start-name")["response"]).latency is None


def test_state_times() -> None:
    """Each state's timestamp decodes: an offloaded database's, a retrying origin's, and a pending origin's."""
    offloaded = decode(DatabaseStatus, read_fixture("requests", "databases-offload")["response"])
    assert offloaded.offloaded == datetime.fromisoformat("2026-11-15T09:32:00Z")
    assert offloaded.synced == datetime.fromisoformat("2026-11-15T09:31:00Z")
    assert offloaded.released == datetime.fromisoformat("2026-11-15T09:31:30Z")
    retrying = decode(DatabaseStatus, read_fixture("requests", "databases-sync")["response"])
    assert retrying.state == "retrying"
    assert retrying.retrying == datetime.fromisoformat("2026-11-15T09:25:00Z")
    assert retrying.failed == datetime.fromisoformat("2026-11-15T09:29:00Z")
    assert retrying.error == "unavailable: the server did not answer"
    assert retrying.syncing == datetime.fromisoformat("2026-11-15T09:20:00Z")
    assert retrying.synced_server.state_digest == "0123456789abcdeffedcba9876543210"
    pending = decode(DatabaseStatus, read_fixture("requests", "databases-get-pending")["response"])
    assert pending.state == "pending"
    assert pending.pending == datetime.fromisoformat("2026-11-15T09:33:00Z")
    assert pending.syncing is None


def test_release_offloaded() -> None:
    """A release that offloaded says when it removed the file, and one that kept it has no offloaded."""
    offloaded = decode(ReleaseResult, read_fixture("requests", "release-all")["response"])
    assert offloaded.offloaded == datetime.fromisoformat("2026-11-15T09:32:00Z")
    assert decode(ReleaseResult, read_fixture("requests", "release-no-offload")["response"]).offloaded is None


def test_status_offload_durability() -> None:
    """An acquired database's answer carries offload_durability, and one not acquired has none."""
    acquired = decode(AcquireResult, read_fixture("requests", "acquire-all")["response"])
    assert acquired.database.offload_durability is Durability.BUCKET
    assert decode(DatabaseStatus, read_fixture("requests", "databases-get")["response"]).offload_durability is None


def test_shutdown_failed() -> None:
    """The shutdown-all answer carries a database the drain could not drain, with its code and message."""
    shutdown = decode(ShutdownResult, read_fixture("requests", "shutdown-all")["response"])
    assert shutdown.released_count == 2
    assert [(failure.name, failure.code, failure.message) for failure in shutdown.failures] == [
        ("orders.sqlite", ErrorCode.LOCK_UNAVAILABLE, "another machine writes the database (worker-3)")
    ]
    assert decode(ShutdownResult, read_fixture("requests", "shutdown-default")["response"]).failures == []


@pytest.mark.parametrize("override", json.loads((CONTRACT_ROOT / "binary" / "override-missing.json").read_text())["overrides"])
def test_missing_override(override: str, tmp_path: Path) -> None:
    """An override, the option or LITEBACKUP_PATH, that names no file is binary_not_found and names the path."""
    fixture = json.loads((CONTRACT_ROOT / "binary" / "override-missing.json").read_text())
    missing = str(tmp_path / fixture["missing_file"])
    environment = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(tmp_path)}
    option: str | None = None
    if override == "option":
        option = missing
    elif override == "environment":
        environment["LITEBACKUP_PATH"] = missing
    else:
        pytest.fail(f"unknown override {override}")
    with pytest.raises(LitebackupError) as raised:
        litebackup_binary(environment, option)
    assert raised.value.code == fixture["code"]
    assert fixture["message_contains"] in raised.value.message and missing in raised.value.message


def test_override_that_exists(tmp_path: Path) -> None:
    """A file behind a directory this user may not enter resolves; a script whose interpreter is missing is launch_failed."""
    fixture = json.loads((CONTRACT_ROOT / "binary" / "override-missing.json").read_text())
    environment = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    if os.geteuid() != 0:
        denied = tmp_path / fixture["denied_file"]
        denied.parent.mkdir(parents=True)
        denied.write_text("#!/bin/sh\n")
        denied.chmod(0o755)
        denied.parent.chmod(0)
        try:
            assert litebackup_binary(environment, str(denied)) == str(denied)
        finally:
            denied.parent.chmod(0o755)
    script = tmp_path / "litebackup"
    script.write_text(fixture["interpreter_script"])
    script.chmod(0o755)
    with Litebackup(session="jobs", binary_path=str(script), environment=environment) as client, pytest.raises(LitebackupError) as raised:
        client.backups.once(tmp_path / "a.db")
    assert raised.value.code == fixture["interpreter_code"]
    assert fixture["interpreter_message_contains"] in raised.value.message


def test_override_under_a_file(tmp_path: Path) -> None:
    """An override under a regular file is binary_not_found; a start error is binary_not_found only when the file is gone."""
    fixture = json.loads((CONTRACT_ROOT / "binary" / "override-missing.json").read_text())
    under_file = tmp_path / fixture["not_directory_file"]
    under_file.parent.write_text("a file, not a directory")
    environment = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(tmp_path), "XDG_RUNTIME_DIR": str(tmp_path / "run")}
    client = Litebackup(session="jobs", binary_path=str(under_file), environment=environment)
    with client, pytest.raises(LitebackupError) as raised:
        client.backups.once(tmp_path / "a.db")
    assert raised.value.code == fixture["code"]
    assert start_failure(str(under_file), NotADirectoryError()).code == fixture["code"]
    existing = tmp_path / "litebackup"
    existing.write_text("#!/bin/sh\n")
    assert start_failure(str(existing), NotADirectoryError()).code == fixture["interpreter_code"]


def test_nullable_values() -> None:
    """Null remains distinct from zero and empty values in shared responses."""
    fixture = read_fixture("responses", "nullable-values")
    absent = decode(Writer, fixture["null"]["writer"])
    zero = decode(Writer, fixture["zero"]["writer"])
    assert absent.lease_remaining is None
    assert absent.lock_acquired is None
    assert absent.writer_machine_label is None
    assert zero.lease_remaining == timedelta(0)
    assert zero.lock_acquired == datetime.fromisoformat("0001-01-01T00:00:00Z")
    absent_event = decode(Event, fixture["null"]["event"])
    zero_event = decode(Event, fixture["zero"]["event"])
    assert (absent_event.name, absent_event.role, absent_event.path) == (None, None, None)
    # An empty role is not a role this SDK knows.
    assert (zero_event.name, zero_event.role, zero_event.path) == ("", Role.UNKNOWN, "")


PUBLIC_DECODERS: dict[str, Any] = {
    "Event": models.Event,
    "SyncedState": models.SyncedState,
    "ArchivedVersion": models.ArchivedVersion,
    "DatabaseStatus": models.DatabaseStatus,
    "Status": models.Status,
    "RestorableVersion": models.RestorableVersion,
    "ReleaseResult": models.ReleaseResult,
    "Writer": models.Writer,
    "ReplicaResult": _wire.ReplicaResult,
    "ReplicaList": _wire.ReplicaPage,
    "EventList": _wire.EventList,
}
"""The dataclass each nullable socket family decodes into; the database, rule, and version lists decode as Pages."""
PUBLIC_NAMES = {"client_version": "daemon_version", "lease_remaining_millis": "lease_remaining", "name_prefix": "prefix"}
"""Wire fields a result names without the wire's spelling or unit."""


def test_nullable_results() -> None:
    """The results the SDK returns read null as None (False for a boolean) and keep present values.

    A cursor the daemon answers as empty reads as None too: a field has one none.
    """
    fixture = read_fixture("responses", "nullable-values")
    for name, model_name in fixture["models"].items():
        if model_name in ("DatabaseStatusList", "BackupList", "VersionList"):
            key, item = {
                "DatabaseStatusList": ("databases", models.DatabaseStatus),
                "BackupList": ("rules", BackupRule),
                "VersionList": ("versions", models.RestorableVersion),
            }[model_name]
            assert _wire.list_page(key, item)(fixture["null"][name]).next_cursor is None
            assert _wire.list_page(key, item)(fixture["zero"][name]).next_cursor is None
            continue
        model = PUBLIC_DECODERS[model_name]
        absent = decode(model, fixture["null"][name])
        zero = decode(model, fixture["zero"][name])
        for field, absent_value in fixture["null"][name].items():
            if absent_value is not None:
                continue
            if model is models.Status and field == "next_cursor":
                assert absent.next_cursor is None and zero.next_cursor is None
                continue
            public = PUBLIC_NAMES.get(field, field)
            assert getattr(absent, public) in (None, False), (name, field)
            actual = getattr(zero, public)
            expected = fixture["zero"][name][field]
            assert actual is not None, (name, field)
            if isinstance(actual, datetime):
                assert actual == datetime.fromisoformat(expected), (name, field)
            elif isinstance(actual, timedelta):
                assert actual == timedelta(milliseconds=expected), (name, field)
            elif isinstance(actual, enum.StrEnum):
                # An empty closed value is not one this SDK knows.
                assert actual is type(actual)(expected), (name, field)
            elif not isinstance(expected, dict):
                assert actual == expected, (name, field)


TYPED_VALUE_CASES = read_fixture("responses", "typed-values")["cases"]


@pytest.mark.parametrize("case", TYPED_VALUE_CASES, ids=[f"{case['model']}-{index}" for index, case in enumerate(TYPED_VALUE_CASES)])
def test_typed_values(case: dict[str, Any]) -> None:
    """2.0 results hold durations, times, booleans, one none per field, and closed types, which read unknown values as UNKNOWN."""
    result = decode(getattr(models, case["model"]), case["body"])
    for field, expected in case["expect"].items():
        actual = getattr(result, field)
        if field in CLOSED_FIELDS:
            assert isinstance(actual, enum.StrEnum), (field, actual)
        if isinstance(expected, dict) and expected.get("unknown"):
            assert actual == "unknown", (field, actual)
        elif expected is None:
            assert actual is None, field
        elif isinstance(actual, timedelta):
            assert actual == timedelta(seconds=cast(float, duration(expected))), field
        elif isinstance(actual, datetime):
            assert actual == datetime.fromisoformat(expected), field
        else:
            assert actual == expected, (field, actual)


CLOSED_FIELDS = ("role", "state", "type", "reason")
"""The typed-values fields whose values are closed sets."""


def test_nullable_response_families() -> None:
    """Every generated nullable response family preserves null and present values."""
    fixture = read_fixture("responses", "nullable-values")
    for name, model_name in fixture["models"].items():
        model = getattr(wire_models, model_name)
        absent = decode(model, fixture["null"][name])
        zero = decode(model, fixture["zero"][name])
        for field, absent_value in fixture["null"][name].items():
            if absent_value is not None:
                continue
            assert getattr(absent, field) is None, (name, field)
            actual = getattr(zero, field)
            expected = fixture["zero"][name][field]
            assert actual is not None, (name, field)
            if isinstance(actual, datetime):
                assert actual == datetime.fromisoformat(expected), (name, field)
            elif not isinstance(expected, dict):
                assert actual == expected, (name, field)


async def test_older_daemon(client_mode: str, daemons: list[ContractDaemon]) -> None:
    """Answers without the nullable fields paused and full_scans read both as None."""
    fixture = read_fixture("responses", "older-daemon")
    expected = fixture["expected"]

    def reply(received: Received) -> Reply:
        answer = fixture["status"] if received.path == "/v1/status/get" else fixture["database_status"]
        return 200, "application/json", json.dumps(answer).encode()

    daemon = start_daemon(daemons, reply, "2.0.0")
    client = make_client(client_mode, daemon)
    try:
        status = await call_client(client_mode, client, lambda client: client.session.status())
        assert status.paused is expected["paused"]
        assert status.databases[0].full_scans is expected["full_scans"]
        database = await call_client(client_mode, client, lambda client: client.databases.get("app.sqlite"))
        assert database.full_scans is expected["full_scans"]
    finally:
        await close(client)


def integration_daemon(daemons: list[ContractDaemon], exchanges: list[dict[str, Any]]) -> ContractDaemon:
    """Answers each request with the next exchange's response; the test compares the requests afterwards."""
    responses = iter(exchange["response"] for exchange in exchanges)

    def reply(_received: Received) -> Reply:
        response = next(responses, None)
        if response is None:
            return 500, "application/json", b'{"code":"unexpected","message":"no more exchanges"}'
        return response["status"], "application/json", json.dumps(response["body"]).encode()

    return start_daemon(daemons, reply)


def integration_raised(phase: str, error: LitebackupError) -> dict[str, str]:
    if phase == "shutdown":
        assert error.message.startswith("drain incomplete: "), error.message
    return {"phase": phase, "code": error.code}


@pytest.mark.parametrize("name", fixture_names("integrations"))
async def test_integrations(name: str, client_mode: str, cwd: str, daemons: list[ContractDaemon]) -> None:
    """The sync mode runs the startup and shutdown steps the Django app runs, with acquire as pairs;
    the async mode runs the FastAPI lifespan itself, with acquire as a dict."""
    fixture = read_fixture("integrations", name, cwd)
    options = fixture["options"]
    pairs = [(entry["name"], path_argument(entry["path"])) for entry in options.get("acquire", [])]
    drain_on_shutdown = options.get("drain_on_shutdown", False)
    exchanges = fixture["start"] + fixture["shutdown"]
    daemon = integration_daemon(daemons, exchanges)
    raised: dict[str, str] | None = None
    if client_mode == "sync":

        def start_and_drain() -> dict[str, str] | None:
            with Litebackup(socket_path=daemon.socket_path) as client:
                try:
                    _startup.acquire_databases(client, _startup.acquire_pairs(pairs))
                except LitebackupError as error:
                    start_raised: dict[str, str] | None = integration_raised("start", error)
                else:
                    start_raised = None
                if drain_on_shutdown:
                    try:
                        _startup.drain(client)
                    except LitebackupError as error:
                        return start_raised or integration_raised("shutdown", error)
                return start_raised

        raised = await asyncio.to_thread(start_and_drain)
    else:
        lifespan: Callable[[object], AbstractAsyncContextManager[dict[str, Any]]] = backup_lifespan(
            acquire=dict(pairs) if pairs else None, drain_on_shutdown=drain_on_shutdown, socket_path=daemon.socket_path
        )
        started = lifespan(object())
        try:
            state = await started.__aenter__()
        except LitebackupError as error:
            raised = integration_raised("start", error)
        else:
            assert isinstance(state["litebackup"], AsyncLitebackup)
            try:
                await started.__aexit__(None, None, None)
            except LitebackupError as error:
                raised = integration_raised("shutdown", error)
    assert raised == fixture["raised"]
    sent = [{"method": r.method, "path": r.path, "query": r.query, "body": r.json()} for r in daemon.received]
    assert sent == [exchange["request"] for exchange in exchanges]


def failover_reply(received: Received, role: str, name: str) -> Reply:
    """A daemon running one failover whose role reads as role: unknown is an origin still draining."""
    draining = role == "unknown"
    wire_role = "origin" if draining else role
    path = f"/var/lib/app/{name}"
    database = {"name": name, "path": path, "role": wire_role, "state": "synced", "failover": True, "draining": draining}
    body: object
    if received.path == "/v1/failovers/start":
        writer = {"name": name, "active": True, "this_machine": wire_role == "origin", "writer_machine_label": "web-1"}
        body = {"name": name, "path": path, "role": wire_role, "database": database, "writer": writer}
    elif received.path == "/v1/databases/get":
        body = database
    elif received.path == "/v1/backup-rules/stop":
        body = {"lease_pending": False}
    elif received.path == "/v1/events/list":
        after = int(received.query.get("after_event_id", "0"))
        if "wait_millis" in received.query:
            time.sleep(0.05)
        body = {"events": [], "next_event_id": max(after, 0)}
    else:
        return 404, "application/json", json.dumps({"code": "not_found", "message": received.path}).encode()
    return 200, "application/json", json.dumps(body).encode()


async def readiness_call(client_mode: str, client: Client, fixture: dict[str, Any], after_close: Callable[[], None] = lambda: None) -> Any:
    """Runs a readiness fixture's call: databases.writer_ready, or writer_ready on a started failover once it heard its role."""
    args = fixture["args"]
    keyword: dict[str, Any] = {}
    if "minimum_lease" in args:
        keyword["minimum_lease"] = timedelta(seconds=cast(float, duration(args["minimum_lease"])))
    if "timeout" in args:
        keyword["timeout"] = duration(args["timeout"])
    # A role this SDK does not recognize, such as observer, reads as Role.UNKNOWN.
    heard = Role(fixture.get("role", "origin"))
    closed = fixture.get("client") == "closed"
    if fixture["operation"] == "databases.writer_ready":
        if closed:
            await close(client)
            after_close()
        return await call_client(client_mode, client, lambda client: client.databases.writer_ready(args["name"], **keyword))
    assert fixture["operation"] == "failover.writer_ready"
    if isinstance(client, Litebackup):

        def check_failover(sync_client: Litebackup) -> Any:
            failover = sync_client.failovers.start("/var/lib/app/main.sqlite", name="main.sqlite")
            assert failover.role == heard
            if closed:
                sync_client.close()
                after_close()
            return failover.writer_ready(**keyword)

        return await asyncio.to_thread(check_failover, client)
    failover = await client.failovers.start("/var/lib/app/main.sqlite", name="main.sqlite")
    assert failover.role == heard
    if closed:
        await client.close()
        after_close()
    return await failover.writer_ready(**keyword)


@pytest.mark.parametrize("name", fixture_names("readiness"))
async def test_readiness(name: str, client_mode: str, daemons: list[ContractDaemon], tmp_path: Path) -> None:
    """Writer readiness: the daemon's answer less the round trip, unavailable for no answer, and the failover's own role."""
    fixture = read_fixture("readiness", name)
    if fixture.get("client") == "no_daemon":
        await check_readiness_without_daemon(client_mode, fixture, tmp_path)
        return
    response = fixture["response"]

    def reply(received: Received) -> Reply:
        if received.path != "/v1/databases/check-writer-readiness":
            return failover_reply(received, fixture.get("role", "origin"), "main.sqlite")
        assert response is not None, "the fixture expects no writer readiness request"
        if "delay" in response:
            time.sleep(cast(float, duration(response["delay"])))
        return response["status"], "application/json", json.dumps(response["body"]).encode()

    daemon = start_daemon(daemons, reply)
    client = make_client(client_mode, daemon)
    expect = fixture["expect"]
    try:
        # A closed client sends nothing at all, connect probes included. A
        # failover's event follower's long polls are left out: one it sent
        # before the close may arrive after the count.
        following = fixture["operation"] == "failover.writer_ready"

        def sent_count() -> int:
            received = list(daemon.received)
            long_polls = [r for r in received if following and r.path == "/v1/events/list" and "wait_millis" in r.query]
            return len(received) - len(long_polls) + daemon.probes

        sent_after_close: list[int] = []

        def count_sent() -> None:
            sent_after_close.append(sent_count())

        if "raises" in expect:
            with pytest.raises(LitebackupError) as raised:
                await readiness_call(client_mode, client, fixture, count_sent)
            assert raised.value.code == expect["raises"]["code"]
        else:
            readiness = await readiness_call(client_mode, client, fixture, count_sent)
            check_readiness(readiness, expect)
        if fixture.get("client") == "closed":
            await asyncio.sleep(0.1)  # lets a request the socket took reach the count
            assert sent_after_close == [sent_count()], "the call failed before it closed the client, or sent a request after"
        sent = [received for received in daemon.received if received.path == "/v1/databases/check-writer-readiness"]
        if fixture["request"] is None:
            assert sent == []
        else:
            assert [(received.method, received.path, received.query) for received in sent] == [
                (fixture["request"]["method"], fixture["request"]["path"], fixture["request"]["query"])
            ]
    finally:
        await close(client)


async def check_readiness_without_daemon(client_mode: str, fixture: dict[str, Any], tmp_path: Path) -> None:
    """Runs a no_daemon fixture: a client that could launch litebackup asks with no daemon running, and launches nothing."""
    launched = tmp_path / "launched"
    binary = tmp_path / "litebackup"
    binary.write_text(f"#!/bin/sh\ntouch '{launched}'\nexit 1\n")
    binary.chmod(0o755)
    environment = {"XDG_RUNTIME_DIR": str(tmp_path), "HOME": str(tmp_path)}
    client: Client
    # A session of its own keeps a daemon installed on this machine out of reach.
    session = f"readiness-{os.getpid()}-{time.monotonic_ns()}"
    if client_mode == "sync":
        client = Litebackup(session=session, binary_path=str(binary), environment=environment)
    else:
        client = AsyncLitebackup(session=session, binary_path=str(binary), environment=environment)
    try:
        readiness = await readiness_call(client_mode, client, fixture)
        check_readiness(readiness, fixture["expect"])
        assert not launched.exists(), "writer_ready started the daemon"
    finally:
        await close(client)


def check_readiness(readiness: WriterReadiness, expect: dict[str, Any]) -> None:
    assert readiness.ready is expect["ready"]
    assert bool(readiness) is expect["ready"]
    if expect.get("reason_unknown"):
        assert readiness.reason is ReadinessReason.UNKNOWN
    else:
        assert readiness.reason == expect["reason"]
        assert readiness.reason is None or isinstance(readiness.reason, ReadinessReason)
    assert (readiness.error is not None) is expect["error"]
    if "error_code" in expect:
        assert isinstance(readiness.error, LitebackupError) and readiness.error.code == expect["error_code"]
    if "lease_remaining" in expect:
        assert expect["lease_remaining"] is None and readiness.lease_remaining is None
    for bound, within in (("lease_remaining_maximum", float.__le__), ("lease_remaining_minimum", float.__ge__)):
        if bound in expect:
            assert readiness.lease_remaining is not None
            assert within(readiness.lease_remaining.total_seconds(), cast(float, duration(expect[bound]))), (bound, readiness)


class FailoverFixtureDaemon:
    """Answers a failover fixture: its start and role reads, its events on the follower's first long-poll, then nothing.

    The first long-poll holds its events until the test has read the start role,
    so the follower cannot change the role before the test sees it.
    """

    def __init__(self, fixture: dict[str, Any]) -> None:
        self.fixture = fixture
        self.long_polls = 0
        self.start_role_read = threading.Event()
        self.start_role_read_late = False

    def reply(self, received: Received) -> Reply:
        body: object
        if received.path == "/v1/failovers/start":
            body = self.fixture["start"]
        elif received.path == "/v1/databases/get":
            body = self.fixture["role_read"]
        elif received.path == "/v1/backup-rules/stop":
            body = {"lease_pending": False}
        elif "wait_millis" in received.query:
            self.long_polls += 1
            after = int(received.query.get("after_event_id", "0"))
            events = self.fixture.get("events", []) if self.long_polls == 1 else []
            if events and not self.start_role_read.wait(5):
                self.start_role_read_late = True
                events = []
            if not events:
                time.sleep(0.05)
            body = {"events": events, "next_event_id": max([after, *(event["id"] for event in events)])}
        else:
            body = {"events": [], "next_event_id": 7}
        return 200, "application/json", json.dumps(body).encode()


class FailoverCallbacks:
    """A failover fixture's callbacks: they record what they hear, and those in callback_raises then raise."""

    def __init__(self, raising: list[str]) -> None:
        self.raising = set(raising)
        self.roles: list[Role] = []
        self.denials: list[str] = []
        self.errors: list[Exception] = []

    def _fail(self, callback: str) -> None:
        if callback in self.raising:
            raise RuntimeError(f"{callback} failed")

    def on_role_change(self, role: Role) -> None:
        self.roles.append(role)
        self._fail("on_role_change")

    def on_denied(self, message: str) -> None:
        self.denials.append(message)
        self._fail("on_denied")

    def on_error(self, error: Exception) -> None:
        self.errors.append(error)
        self._fail("on_error")


@pytest.mark.parametrize("name", fixture_names("failover"))
async def test_failover(name: str, client_mode: str, daemons: list[ContractDaemon]) -> None:
    """A failover's start role, the role changes its events bring, and callbacks that raise without stopping it."""
    fixture = read_fixture("failover", name)
    if "python" in fixture.get("skip", {}):
        pytest.skip(fixture["skip"]["python"])
    fake = FailoverFixtureDaemon(fixture)
    daemon = start_daemon(daemons, fake.reply)
    client = make_client(client_mode, daemon)
    callbacks = FailoverCallbacks(fixture.get("callback_raises", []))
    expected_roles = [fixture["role"], *fixture.get("role_changes", [])]
    final_role = fixture.get("final_role", fixture["role"])
    path = fixture["start"]["path"]

    def heard_everything() -> bool:
        assert not fake.start_role_read_late, "the fake held its events back: the test read the start role too late"
        # The second long-poll starts once the follower handled the first one's events.
        return fake.long_polls >= 2 and len(callbacks.roles) >= len(expected_roles)

    def check(failover: Failover | AsyncFailover) -> None:
        assert callbacks.roles == expected_roles
        assert all(isinstance(role, Role) for role in callbacks.roles)
        assert len(callbacks.errors) == fixture.get("errors_reported", 0)
        assert failover.role == final_role

    try:
        if isinstance(client, Litebackup):

            def follow(sync_client: Litebackup) -> None:
                failover = sync_client.failovers.start(
                    path, on_role_change=callbacks.on_role_change, on_denied=callbacks.on_denied, on_error=callbacks.on_error
                )
                assert failover.role == fixture["role"]
                fake.start_role_read.set()
                deadline = time.monotonic() + 5
                while not heard_everything():
                    assert time.monotonic() < deadline, "timed out"
                    time.sleep(0.01)
                time.sleep(0.2)
                check(failover)
                failover.stop()

            await asyncio.to_thread(follow, client)
        else:
            failover = await client.failovers.start(
                path, on_role_change=callbacks.on_role_change, on_denied=callbacks.on_denied, on_error=callbacks.on_error
            )
            assert failover.role == fixture["role"]
            fake.start_role_read.set()
            deadline = time.monotonic() + 5
            while not heard_everything():
                assert time.monotonic() < deadline, "timed out"
                await asyncio.sleep(0.01)
            await asyncio.sleep(0.2)
            check(failover)
            await failover.stop()
    finally:
        await close(client)
