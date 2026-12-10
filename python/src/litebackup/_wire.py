"""Sans-IO request building and answer decoding, shared by the sync and async clients.

Every operation is a function returning a Call: the request to send and how to
decode its answer. The transports only move bytes, so the two clients cannot
drift apart.
"""

from __future__ import annotations

import dataclasses
import json
import math
import os
import re
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta
from typing import Any, Final, Generic, Literal, TypeVar
from urllib.parse import urlencode

from . import _decode, models
from ._umask import request_umask
from ._version import MINIMUM_DAEMON_VERSION, SDK_VERSION
from .enums import Durability, ErrorCode, EventType, ReadinessReason, WatchMethod, WriteProtection
from .errors import LitebackupError, invalid_argument, new_error

Result = TypeVar("Result")

SDK_VERSION_HEADER = "Litebackup-SDK-Version"
CLIENT_VERSION_HEADER = "litebackup-client-version"
REQUEST_ID_HEADER = "litebackup-request-id"
SDK_VERSION_VALUE = f"python/{SDK_VERSION}"
DEADLINE_GRACE_SECONDS = 30.0
"""Added to a call's server-side timeout for its client-side deadline, so the daemon's own timeout answer arrives first."""
EVENT_WAIT_SECONDS = 30.0
BUCKET_DURABILITY_POLL_SECONDS = 1.0
"""How often a sync with bucket durability asks whether the bucket holds its version yet."""
DEFAULT_READINESS_TIMEOUT_SECONDS = 0.5
"""Seconds a writer readiness check waits for the daemon by default, connecting included."""
CONNECT_PROBE_SECONDS = 30.0
"""Seconds the connect probe waits for the daemon's answer, as in the TypeScript SDK."""
FIRST_RETRY_SECONDS = 0.25
MAXIMUM_RETRY_SECONDS = 10.0
RESPONSE_LIMIT = 64 << 20
"""Bounds one answer."""

Duration = float | int | timedelta
"""Seconds, or a timedelta."""
PathSource = str | os.PathLike[str]
"""A local path, relative or absolute."""
MAXIMUM_LATENCY_SECONDS: Final = 86_400
"""The longest backup latency a rule may set: a day."""
JOURNAL_MODE_ROLLBACK: Final = "rollback"
"""The journal mode the pool compares."""


@dataclass(frozen=True, slots=True)
class Call(Generic[Result]):
    """One request and how to decode its answer."""

    method: Literal["GET", "POST"]
    path: str
    query: dict[str, str] = field(default_factory=dict)
    body: dict[str, Any] | None = None
    timeout_seconds: float | None = None
    """The server-side timeout; the client waits this plus DEADLINE_GRACE_SECONDS."""
    decode: Callable[[Any], Result] = field(default=lambda value: value)
    answer_deadline_seconds: float | None = None
    """A client-side deadline that replaces the one timeout_seconds gives, as a failover's role confirmation limit."""

    @property
    def target(self) -> str:
        return f"{self.path}?{urlencode(self.query)}" if self.query else self.path

    @property
    def deadline_seconds(self) -> float | None:
        if self.answer_deadline_seconds is not None:
            return self.answer_deadline_seconds
        return None if self.timeout_seconds is None else self.timeout_seconds + DEADLINE_GRACE_SECONDS

    def encoded_body(self) -> bytes | None:
        return None if self.body is None else json.dumps(self.body).encode()


def model(cls: type[Result]) -> Callable[[Any], Result]:
    """A decoder into a result dataclass."""
    return lambda value: _decode.decode(cls, value)


def nothing(_value: Any) -> None:
    return None


def decode_answer(call: Call[Result], status: int, body: bytes, request_id: str = "") -> Result:
    """Decodes an answer, raising LitebackupError for anything but 200."""
    if status != 200:
        raise response_error(status, body, request_id)
    try:
        return call.decode(json.loads(body))
    except (ValueError, TypeError, KeyError) as error:
        raise LitebackupError(ErrorCode.INVALID_RESPONSE, f"decoding {call.path}: {error}", status=status) from error


def response_error(status: int, body: bytes, header_request_id: str = "") -> LitebackupError:
    """A non-200 answer: a JSON object's code, message, request_id, field, and other fields, or http_<status> with the text.

    For any JSON object, the request ID is the object's, or else the Litebackup-Request-ID header's, and the
    field is the object's; an empty one is none. Fields whose value is null stay out of attributes.
    """
    text = body.decode("utf-8", "replace")
    try:
        decoded = json.loads(text)
    except ValueError:
        decoded = None
    if not isinstance(decoded, dict):
        return new_error(f"http_{status}", text.strip(), status=status, request_id=header_request_id or None)
    code = decoded.pop("code", None)
    message = decoded.pop("message", None)
    body_request_id = decoded.pop("request_id", None)
    request_id = (body_request_id if isinstance(body_request_id, str) and body_request_id else header_request_id) or None
    field = decoded.pop("field", None)
    field = field if isinstance(field, str) and field else None
    if not isinstance(code, str) or not code:
        return new_error(
            f"http_{status}", message if isinstance(message, str) else text.strip(), status=status, request_id=request_id, field=field
        )
    attributes = {name: value for name, value in decoded.items() if value is not None}
    return new_error(
        code, message if isinstance(message, str) else "", status=status, request_id=request_id, field=field, attributes=attributes
    )


def compare_versions(left: str, right: str) -> int:
    """Orders dotted numeric versions, ignoring any -suffix; unparsable parts count as zero."""

    def parts(version: str) -> list[int]:
        numbers = []
        for part in version.split("-", 1)[0].split("."):
            try:
                numbers.append(int(part))
            except ValueError:
                numbers.append(0)
        return numbers

    left_parts, right_parts = parts(left), parts(right)
    length = max(len(left_parts), len(right_parts))
    left_parts += [0] * (length - len(left_parts))
    right_parts += [0] * (length - len(right_parts))
    return (left_parts > right_parts) - (left_parts < right_parts)


_FIRST_VERSION = "2.0.0"
"""Litebackup 2.0.0, which works with no 1.x peer; a daemon older than it is a 1.x daemon."""


def check_daemon_version(daemon_version: str, session: str | None, *, sent: bool = False) -> None:
    """Refuses a daemon older than MINIMUM_DAEMON_VERSION, saying how to replace it.

    ``sent`` says the refused answer was to a call the daemon received, which it may have carried out.
    """
    if daemon_version and compare_versions(daemon_version, MINIMUM_DAEMON_VERSION) >= 0:
        return
    reported = f"is version {daemon_version}" if daemon_version else "does not report its version"
    acted = "The request was sent, and the daemon may have acted on it. " if sent else ""
    # A 1.x daemon cannot be upgraded in place: 2.0.0 reads nothing 1.x wrote.
    fresh_install = (
        "Litebackup 2.0.0 does not work with 1.x daemons and does not upgrade data written by 1.x, so start a fresh installation. "
        if daemon_version and compare_versions(daemon_version, _FIRST_VERSION) < 0
        else ""
    )
    drain = f"litebackup drain --session {session}" if session else "litebackup drain"
    raise LitebackupError(
        ErrorCode.DAEMON_UNSUPPORTED,
        f"the litebackup daemon {reported}, and this SDK needs {MINIMUM_DAEMON_VERSION} or later. "
        f"{acted}{fresh_install}"
        f"Upgrade the server and all clients together. First stop the daemon with `{drain}`, "
        "or stop the service if `litebackup install service` runs it; "
        f"then install litebackup {MINIMUM_DAEMON_VERSION} on the server and all clients "
        "and restart them",
    )


def connect_probe(deadline_seconds: float | None = None) -> Call[None]:
    """The connect probe every SDK sends, answered within deadline_seconds, or CONNECT_PROBE_SECONDS by default."""
    deadline = CONNECT_PROBE_SECONDS if deadline_seconds is None else deadline_seconds
    return Call("GET", "/v1/status/get", {"limit": "1"}, answer_deadline_seconds=deadline, decode=nothing)


def absolute_path(source: PathSource) -> str:
    """Resolves a path against the working directory and cleans it; the daemon needs absolute paths."""
    try:
        path = os.fspath(source)
    except TypeError:
        raise invalid_argument(f"expected a path, got {type(source).__name__}") from None
    if not isinstance(path, str):
        raise invalid_argument("expected a text path, not bytes")
    return os.path.abspath(path)


def seconds(duration: Duration | None, name: str) -> float | None:
    """A duration in seconds, or None when unset or zero, so the daemon's default applies."""
    if duration is None:
        return None
    value = duration.total_seconds() if isinstance(duration, timedelta) else float(duration)
    if value < 0 or value != value:
        raise invalid_argument(f"{name} must not be negative")
    return value or None


def millis(duration_seconds: float | None) -> int | None:
    return None if duration_seconds is None else round(duration_seconds * 1000)


def rounded_millis(duration_seconds: float | None) -> int | None:
    """A duration that is not negative in whole milliseconds rounded half up, so half a millisecond is 1, or None when unset.

    round() would round half to even, sending 2 for 2.5 ms where every other SDK sends 3.
    """
    return None if duration_seconds is None else math.floor(duration_seconds * 1000 + 0.5)


def wire_time(time: datetime | str) -> str:
    """UTC with Z, fractional seconds only when they are not zero."""
    if isinstance(time, str):
        try:
            time = datetime.fromisoformat(time)
        except ValueError:
            raise invalid_argument(f"expected an ISO 8601 time, got {time!r}") from None
    if time.tzinfo is None:
        raise invalid_argument("a version time needs an aware datetime, such as datetime.now(UTC)")
    time = time.astimezone(UTC)
    text = time.strftime("%Y-%m-%dT%H:%M:%S")
    if time.microsecond:
        text += f".{time.microsecond:06d}".rstrip("0")
    return text + "Z"


def _body(**fields: Any) -> dict[str, Any]:
    """A request body without its unset fields."""
    return {key: value for key, value in fields.items() if value is not None and value is not False and value != ""}


# Operations.


def _page_limit(limit: int) -> str:
    """A page limit the daemon takes: a whole number from 1 to 1000."""
    if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= 1000:
        raise invalid_argument("the limit must be a whole number from 1 to 1000")
    return str(limit)


def durability_choice(durability: Durability | str | None, operation: str, *, none_allowed: bool = False) -> Durability | None:
    """Checks a durability option: server or bucket, or none where none_allowed; None when unset."""
    if durability is None:
        return None
    choice = Durability(durability) if isinstance(durability, str) else Durability.UNKNOWN
    if choice is Durability.UNKNOWN or (choice is Durability.NONE and not none_allowed):
        allowed = "none, server, or bucket" if none_allowed else "server or bucket"
        raise invalid_argument(f"{operation} must be {allowed}")
    return choice


def _offload_durability(durability: Durability | str | None) -> Durability | None:
    """Checks an offload durability and returns it, or None for the daemon's default, server."""
    choice = durability_choice(durability, "offload durability")
    return None if choice is Durability.SERVER else choice


def _closed_choice(choice: Any, closed_set: type[WatchMethod] | type[WriteProtection], operation: str) -> str | None:
    """Checks an option from a closed set; None when unset."""
    if choice is None:
        return None
    checked = closed_set(choice) if isinstance(choice, str) else closed_set("unknown")
    if checked == "unknown":
        allowed = ", ".join(option.value for option in closed_set if option != "unknown")
        raise invalid_argument(f"{operation} must be one of {allowed}")
    return str(checked)


def list_page(items_key: str, item: type[Result]) -> Callable[[Any], models.Page[Result]]:
    """A decoder of a list page whose items are under items_key and whose cursor is next_cursor."""

    def page(value: Any) -> models.Page[Result]:
        if not isinstance(value, dict):
            raise TypeError(f"expected an object, got {type(value).__name__}")
        cursor = value.get("next_cursor")
        return models.Page(
            items=[_decode.decode(item, element) for element in value.get(items_key) or []],
            next_cursor=cursor if isinstance(cursor, str) and cursor else None,
        )

    return page


def summary() -> Call[models.StatusSummary]:
    return Call("GET", "/v1/status/get-summary", {}, decode=model(models.StatusSummary))


def status(*, cursor: str | None = None, limit: int = 100) -> Call[models.Status]:
    return Call("GET", "/v1/status/get", _page_query(cursor, limit), decode=model(models.Status))


def _page_query(cursor: str | None, limit: int) -> dict[str, str]:
    """A list page's query: its cursor, when there is one, and its limit."""
    query = {"limit": _page_limit(limit)}
    if cursor:
        query["cursor"] = cursor
    return query


def databases_page(*, cursor: str | None = None, limit: int = 100) -> Call[models.Page[models.DatabaseStatus]]:
    return Call("GET", "/v1/databases/list", _page_query(cursor, limit), decode=list_page("databases", models.DatabaseStatus))


def database(name: str, *, deadline_seconds: float | None = None) -> Call[models.DatabaseStatus]:
    """A database's status; a deadline bounds the call on this side."""
    return Call("GET", "/v1/databases/get", {"name": name}, answer_deadline_seconds=deadline_seconds, decode=model(models.DatabaseStatus))


def sync(name: str, *, deadline_seconds: float | None = None) -> Call[models.DatabaseStatus]:
    """A sync; a deadline bounds the call on this side, as the daemon takes no timeout."""
    return Call(
        "POST", "/v1/databases/sync", body={"name": name}, answer_deadline_seconds=deadline_seconds, decode=model(models.DatabaseStatus)
    )


def sync_durability(durability: Durability | str | None) -> Durability:
    """A sync's durability: server unless bucket is asked for."""
    return durability_choice(durability, "a sync's durability") or Durability.SERVER


def sync_timed_out() -> LitebackupError:
    return new_error(
        ErrorCode.TIMEOUT,
        "the bucket did not hold the synced version within the sync's timeout; the server holds it, and the daemon still archives it",
    )


def time_left(deadline: float | None, now: float) -> float | None:
    """What is left of a sync's timeout for its next status read: None without one, sync_timed_out once none is left."""
    if deadline is None:
        return None
    remaining = deadline - now
    if remaining <= 0:
        raise sync_timed_out()
    return remaining


def offload(name: str, *, durability: Durability | str | None = None) -> Call[models.DatabaseStatus]:
    choice = durability_choice(durability, "offload durability")
    body = {"name": name} | _body(durability=choice)
    return Call("POST", "/v1/databases/offload", body=body, decode=model(models.DatabaseStatus))


def writer(name: str) -> Call[models.Writer]:
    return Call("GET", "/v1/databases/get-writer", {"name": name}, decode=model(models.Writer))


def writer_ready_settings(minimum_lease: Duration | None, timeout: Duration | None) -> tuple[timedelta | None, float]:
    """Checks a writer readiness call's minimum lease and timeout before anything is sent.

    Returns the minimum lease, None for the daemon's default (unset, 0, or 5 seconds), and the timeout in
    seconds, DEFAULT_READINESS_TIMEOUT_SECONDS when unset or 0.
    """
    lease_seconds = seconds(minimum_lease, "minimum_lease")
    timeout_seconds = seconds(timeout, "a writer readiness timeout")
    lease = None if lease_seconds is None else timedelta(seconds=lease_seconds)
    if lease == DEFAULT_MINIMUM_LEASE:
        lease = None
    return lease, timeout_seconds or DEFAULT_READINESS_TIMEOUT_SECONDS


def writer_ready(name: str, minimum_lease: timedelta | None, deadline_seconds: float) -> Call[models.WriterReadiness]:
    """The daemon's readiness of this machine to write a database, waited for at most deadline_seconds.

    No minimum lease leaves minimum_lease_millis out, so the daemon's default of 5 seconds applies.
    """
    query = {"name": name}
    if minimum_lease is not None:
        query["minimum_lease_millis"] = str(round(minimum_lease.total_seconds() * 1000))
    return Call(
        "GET", "/v1/databases/check-writer-readiness", query, answer_deadline_seconds=deadline_seconds, decode=model(models.WriterReadiness)
    )


DEFAULT_MINIMUM_LEASE = timedelta(seconds=5)
"""The daemon's default minimum lease, which the SDK compares the lease left after the round trip with."""
RAISED_READINESS_CODES = (ErrorCode.INVALID_ARGUMENT, ErrorCode.NOT_FOUND, ErrorCode.CLOSED)
"""The only errors a writer readiness check raises; every other failure answers unavailable."""


def readiness_timed_out() -> LitebackupError:
    return new_error(ErrorCode.TIMEOUT, "the daemon did not answer within the writer readiness timeout")


def unavailable_readiness(name: str, error: LitebackupError) -> models.WriterReadiness:
    """Not ready, reason unavailable, with the error attached; invalid_argument, not_found, and closed raise instead."""
    if error.code in RAISED_READINESS_CODES:
        raise error
    return models.WriterReadiness(name=name, ready=False, reason=ReadinessReason.UNAVAILABLE, lease_remaining=None, error=error)


def readiness_after_round_trip(
    readiness: models.WriterReadiness, minimum_lease: timedelta | None, round_trip: float
) -> models.WriterReadiness:
    """The daemon's answer with the call's own round trip taken from the lease.

    A ready answer is lease_short when no more than minimum_lease (the daemon's default when None)
    is left, or when the daemon gave no lease at all.
    """
    if readiness.lease_remaining is None:
        if readiness.ready:
            return dataclasses.replace(readiness, ready=False, reason=ReadinessReason.LEASE_SHORT)
        return readiness
    remaining = readiness.lease_remaining - timedelta(seconds=round_trip)
    if readiness.ready and remaining <= (minimum_lease or DEFAULT_MINIMUM_LEASE):
        return dataclasses.replace(readiness, ready=False, reason=ReadinessReason.LEASE_SHORT, lease_remaining=remaining)
    return dataclasses.replace(readiness, lease_remaining=remaining)


def versions_page(name: str, *, cursor: str | None = None, limit: int | None = None) -> Call[models.Page[models.RestorableVersion]]:
    query = {"name": name}
    if cursor:
        query["cursor"] = cursor
    if limit is not None:
        query["limit"] = str(limit)
    return Call("GET", "/v1/databases/list-versions", query, decode=list_page("versions", models.RestorableVersion))


def check_versions_limit(limit: int | None) -> None:
    """Checks a versions iteration's total limit: None, or a whole number not below zero."""
    if limit is not None and (isinstance(limit, bool) or not isinstance(limit, int) or limit < 0):
        raise invalid_argument("a versions limit must be a whole number, at least 0")


def versions_page_limit(limit: int | None, yielded: int) -> int | None:
    """The limit of the next page of a versions iteration: what remains of ``limit``, at most a page of 1000."""
    return None if limit is None else min(limit - yielded, LIST_PAGE_LIMIT)


def restore(
    name: str,
    *,
    path: PathSource | None,
    version: int | None = None,
    time: datetime | str | None = None,
    umask: int | None = None,
) -> Call[models.RestoreResult]:
    if not path:
        raise invalid_argument("restore needs a path to write to")
    if version is not None and time is not None:
        raise invalid_argument("restore takes a version or a time, not both")
    body: dict[str, Any] = {"name": name, "path": absolute_path(path)}
    if version is not None:
        body["version"] = version
    if time is not None:
        body["time"] = wire_time(time)
    body["umask"] = request_umask(umask)
    return Call("POST", "/v1/databases/restore", body=body, decode=model(models.RestoreResult))


def revert(name: str, *, version: int | None = None, time: datetime | str | None = None) -> Call[models.RevertResult]:
    if (version is None) == (time is None):
        raise invalid_argument("revert takes a version or a time, one of them")
    body: dict[str, Any] = {"name": name}
    if version is not None:
        if isinstance(version, bool) or not isinstance(version, int) or version < 1:
            raise invalid_argument("revert needs a positive whole version")
        body["version"] = version
    if time is not None:
        body["time"] = wire_time(time)
    return Call("POST", "/v1/databases/revert", body=body, decode=model(models.RevertResult))


def acquire(
    name: str,
    *,
    path: PathSource | None = None,
    require_existing: bool = False,
    discard_local: bool = False,
    offload_on_release: bool = False,
    offload_durability: Durability | str = Durability.SERVER,
    maintenance: bool = False,
    machine_label: str | None = None,
    timeout: Duration | None = None,
    lock_timeout: Duration | None = None,
    umask: int | None = None,
) -> Call[models.AcquireResult]:
    timeout_seconds = seconds(timeout, "the acquire timeout")
    lock_timeout_seconds = seconds(lock_timeout, "the lock timeout")
    # name is required, so it is sent even when empty and the daemon answers for it.
    body = {"name": name} | _body(
        path=absolute_path(path) if path else None,
        maintenance=maintenance,
        existing=require_existing,
        discard_local=discard_local,
        offload_on_release=offload_on_release,
        offload_durability=_offload_durability(offload_durability),
        machine_label=machine_label,
        timeout_millis=millis(timeout_seconds),
        lock_timeout_millis=millis(lock_timeout_seconds),
    )
    body["umask"] = request_umask(umask)
    # No timeout leaves the call unbounded, as the daemon applies its own.
    call_seconds = timeout_seconds + (lock_timeout_seconds or 0) if timeout_seconds else None
    return Call("POST", "/v1/databases/acquire", body=body, timeout_seconds=call_seconds, decode=model(models.AcquireResult))


def release(
    name: str, *, durability: Durability | str | None = None, offload: bool = False, timeout: Duration | None = None
) -> Call[models.ReleaseResult]:
    choice = durability_choice(durability, "a release's durability")
    timeout_seconds = seconds(timeout, "the release timeout")
    body = {"name": name} | _body(durability=choice, offload=offload, timeout_millis=millis(timeout_seconds))
    return Call("POST", "/v1/databases/release", body=body, timeout_seconds=timeout_seconds, decode=model(models.ReleaseResult))


def start_backup(
    source: PathSource,
    *,
    name: str | None = None,
    prefix: str | None = None,
    exclude: list[str] | None = None,
    latency: Duration | None = None,
    offload_durability: Durability | str = Durability.SERVER,
    watch: WatchMethod | str | None = None,
    maximum_local_databases: int | None = None,
    offload_rollback_journal: bool = False,
) -> Call[models.BackupRule]:
    if source == "" or source is None:
        raise invalid_argument("backup needs a path")
    if name and prefix:
        raise invalid_argument("choose a name or a prefix")
    latency_seconds = seconds(latency, "the backup latency")
    if latency_seconds is not None and latency_seconds > MAXIMUM_LATENCY_SECONDS:
        raise invalid_argument("a backup latency must be at most 24 hours")
    body = _body(
        path=absolute_path(source),
        name=name,
        name_prefix=prefix,
        exclude=exclude or None,
        watch=_closed_choice(watch, WatchMethod, "watch"),
        maximum_local_databases=maximum_local_databases or None,
        offload_durability=_offload_durability(offload_durability),
        offload_rollback_journal=offload_rollback_journal,
        latency_millis=millis(latency_seconds),
    )
    return Call("POST", "/v1/backup-rules/start", body=body, decode=model(models.BackupRule))


def stop_backup(name: str) -> Call[models.StopBackupResult]:
    if not name:
        raise invalid_argument("stopping a backup needs a name")
    return Call("POST", "/v1/backup-rules/stop", body={"name": name}, decode=model(models.StopBackupResult))


def stop_rule(rule_id: str) -> Call[models.StopBackupResult]:
    if not rule_id:
        raise invalid_argument("stopping a rule needs its ID")
    return Call("POST", "/v1/backup-rules/stop", body={"rule_id": rule_id}, decode=model(models.StopBackupResult))


LIST_PAGE_LIMIT = 1000
"""The page size of the list calls that read every page: the most a page holds."""


def rules_page(*, cursor: str | None = None, limit: int = LIST_PAGE_LIMIT) -> Call[models.Page[models.BackupRule]]:
    return Call("GET", "/v1/backup-rules/list", _page_query(cursor, limit), decode=list_page("rules", models.BackupRule))


@dataclass(frozen=True, kw_only=True, slots=True)
class ReplicaResult:
    """A replica start's answer: a replica or a prefix replica."""

    database: models.DatabaseStatus | None
    prefix_replica: models.PrefixReplica | None


@dataclass(frozen=True, kw_only=True, slots=True)
class ReplicaPage:
    """A page of the replica list."""

    prefixes: list[models.PrefixReplica]
    replicas: list[models.DatabaseStatus]
    next_cursor: str | None


def start_replica(
    name: str, *, path: PathSource | None = None, write_protection: WriteProtection | str | None = None, timeout: Duration | None = None
) -> Call[models.DatabaseStatus]:
    timeout_seconds = seconds(timeout, "the replica timeout")
    body = _body(
        name=name,
        path=absolute_path(path) if path else None,
        write_protection=_closed_choice(write_protection, WriteProtection, "write protection"),
        timeout_millis=millis(timeout_seconds),
    )

    def replica(value: Any) -> models.DatabaseStatus:
        started = _decode.decode(ReplicaResult, value)
        if started.database is None:
            raise LitebackupError(ErrorCode.INVALID_RESPONSE, "the daemon did not return the replica", status=200)
        return started.database

    return Call("POST", "/v1/replicas/start", body=body, timeout_seconds=timeout_seconds, decode=replica)


def start_prefix_replica(
    prefix: str, *, directory: PathSource | None, write_protection: WriteProtection | str | None = None
) -> Call[models.PrefixReplica]:
    if not directory:
        raise invalid_argument("replicating a prefix needs a directory")
    body = _body(
        name_prefix=prefix,
        directory=absolute_path(directory),
        write_protection=_closed_choice(write_protection, WriteProtection, "write protection"),
    )
    body["name_prefix"] = prefix

    def prefix_replica(value: Any) -> models.PrefixReplica:
        started = _decode.decode(ReplicaResult, value)
        if started.prefix_replica is None:
            raise LitebackupError(ErrorCode.INVALID_RESPONSE, "the daemon did not return the prefix replica", status=200)
        return started.prefix_replica

    return Call("POST", "/v1/replicas/start", body=body, decode=prefix_replica)


def replicas_page(*, cursor: str | None = None) -> Call[ReplicaPage]:
    return Call("GET", "/v1/replicas/list", _page_query(cursor, LIST_PAGE_LIMIT), decode=model(ReplicaPage))


def joined_replicas(pages: list[ReplicaPage]) -> models.ReplicaList:
    """Every page of a replica list as one list."""
    return models.ReplicaList(
        prefixes=[prefix for page in pages for prefix in page.prefixes],
        replicas=[replica for page in pages for replica in page.replicas],
    )


def stop_replica(name: str) -> Call[None]:
    return Call("POST", "/v1/replicas/stop", body={"name": name}, decode=nothing)


def stop_prefix_replica(prefix: str, *, directory: PathSource | None) -> Call[None]:
    if not directory:
        raise invalid_argument("stopping a prefix replica needs a directory")
    body = {"name_prefix": prefix, "directory": absolute_path(directory)}
    return Call("POST", "/v1/replicas/stop", body=body, decode=nothing)


@dataclass(frozen=True, kw_only=True, slots=True)
class EventList:
    """A page of events as the daemon answers it: next_event_id is the after_event_id a watch continues from."""

    events: list[models.Event]
    next_event_id: int


# The largest event position the daemon keeps: its event IDs are signed 64-bit.
MAXIMUM_EVENT_ID = 2**63 - 1
MAXIMUM_EVENT_ID_DIGITS = len(str(MAXIMUM_EVENT_ID))


def event_cursor(cursor: str) -> int:
    """An events page cursor as the event ID to read after: the decimal digits of 0 to 2**63 - 1, with no sign or leading zero.

    It is opaque to callers; anything else is invalid_argument. Its length is checked before
    int(), which refuses text past Python's integer conversion limit with a bare ValueError.
    """
    decimal = len(cursor) <= MAXIMUM_EVENT_ID_DIGITS and re.fullmatch(r"0|[1-9][0-9]*", cursor)
    if not decimal or int(cursor) > MAXIMUM_EVENT_ID:
        raise invalid_argument("an events cursor is the next_cursor of an earlier page")
    return int(cursor)


def events_page(
    *, after: int | None = None, cursor: str | None = None, wait: Duration | None = None, limit: int | None = None
) -> Call[EventList]:
    """A page of events after an event ID or a cursor, not both."""
    if after is not None and cursor:
        raise invalid_argument("events.page takes after or cursor, not both")
    after_event_id = event_cursor(cursor) if cursor else after
    wait_seconds = seconds(wait, "the event wait")
    query: dict[str, str] = {}
    # A cursor is sent exactly as given, "0" included; an after of 0 is the daemon's default and is left out.
    if cursor or after_event_id:
        query["after_event_id"] = str(after_event_id)
    # A wait that comes to 0 ms, rounded half up, is no wait: wait_millis=0 is never sent.
    wait_millis = rounded_millis(wait_seconds)
    if wait_millis:
        query["wait_millis"] = str(wait_millis)
    if limit:
        query["limit"] = str(limit)
    return Call("GET", "/v1/events/list", query, timeout_seconds=wait_seconds, decode=event_list)


def event_list(value: Any) -> EventList:
    """An event page answer, which must have next_event_id: read as 0, a missing one would follow the log again from its start."""
    if isinstance(value, dict) and value.get("next_event_id") is None:
        raise ValueError("the daemon answered an event page without next_event_id")
    return _decode.decode(EventList, value)


def event_page(page: EventList) -> models.Page[models.Event]:
    """A page of events whose next cursor reads on from the position it read up to, even when it holds no events."""
    return models.Page(items=page.events, next_cursor=str(page.next_event_id))


def event_filter(types: Iterable[EventType | str] | None, name: str | None) -> Callable[[models.Event], bool]:
    """Whether a watched event is one the caller asked for: of one of types, when given, and of the database name, when given."""
    wanted = None if types is None else {str(event_type) for event_type in types}
    if wanted is not None and not wanted:
        raise invalid_argument("types needs at least one event type, or None for every type")

    def matches(event: models.Event) -> bool:
        return (wanted is None or event.type in wanted) and (name is None or event.name == name)

    return matches


def shutdown(*, durability: Durability | str | None = None, timeout: Duration | None = None) -> Call[models.ShutdownResult]:
    choice = durability_choice(durability, "a shutdown's durability", none_allowed=True)
    timeout_seconds = seconds(timeout, "the shutdown timeout")
    body = _body(durability=choice, timeout_millis=millis(timeout_seconds))
    return Call("POST", "/v1/sessions/shutdown", body=body, timeout_seconds=timeout_seconds, decode=model(models.ShutdownResult))


def start_failover(
    path: PathSource, *, name: str | None = None, timeout: Duration | None = None, discard_local: bool = False
) -> Call[models.FailoverStatus]:
    if not path:
        raise invalid_argument("failover needs a path")
    timeout_seconds = seconds(timeout, "the failover timeout")
    body = _body(path=absolute_path(path), name=name, timeout_millis=millis(timeout_seconds), discard_local=discard_local)
    return Call("POST", "/v1/failovers/start", body=body, timeout_seconds=timeout_seconds, decode=model(models.FailoverStatus))


def is_terminal_watch_error(error: LitebackupError) -> bool:
    """Errors that end an event watch instead of being retried."""
    return error.code in (
        ErrorCode.SDK_UNSUPPORTED,
        ErrorCode.DAEMON_UNSUPPORTED,
        ErrorCode.CLOSED,
        ErrorCode.CANCELLED,
        ErrorCode.INVALID_ARGUMENT,
        ErrorCode.CURSOR_EXPIRED,
    )
