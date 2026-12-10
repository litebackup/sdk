"""The results the clients return: frozen dataclasses of values, not wire shapes.

Durations are ``timedelta``, times aware ``datetime``, closed fields their ``enums`` type, a
boolean the daemon may leave out reads as False, and a field that can be absent is None, never
also an empty string.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from datetime import datetime, timedelta
from typing import Generic, TypeVar

from . import errors
from .enums import AcquireDecision, DatabaseState, Durability, ErrorCode, EventType, ReadinessReason, Role, WatchMethod, WriteProtection

Item = TypeVar("Item")

_EMPTY_IS_NONE = {"empty_is_none": True}
"""Field metadata: the daemon's empty string reads as None."""


def _wire(name: str) -> dict[str, str]:
    """Field metadata: the field's wire name, where the result drops a unit suffix."""
    return {"wire": name}


@dataclass(frozen=True, kw_only=True, slots=True)
class Page(Generic[Item]):
    """One page of a list; pass ``next_cursor`` as ``cursor`` to read the next one."""

    items: list[Item]
    next_cursor: str | None
    """None on the last page. An event page always has one, because the log has no last page."""


@dataclass(frozen=True, kw_only=True, slots=True)
class SyncedState:
    """The newest version the server holds."""

    version: int
    state_digest: str
    """The state digest, an opaque string whose width varies: compare it, never parse it."""
    time: datetime | None


@dataclass(frozen=True, kw_only=True, slots=True)
class ArchivedVersion:
    """The newest version the bucket holds."""

    version: int
    archived: datetime | None
    """When the server recorded the version as archived."""


@dataclass(frozen=True, kw_only=True, slots=True)
class FullScanCount:
    """The syncs and checks that read every page of a database for one reason."""

    reason: str
    count: int
    bytes: int
    """The pages read times the page size, summed over the scans."""
    scanned: datetime | None
    """When the newest of these scans ended."""


@dataclass(frozen=True, kw_only=True, slots=True)
class DatabaseStatus:
    """A database on this machine and what the server holds of it."""

    name: str
    path: str
    role: Role
    state: DatabaseState
    acquired: bool
    """Acquired and released by a worker rather than backed up continuously."""
    failover: bool
    """Belongs to a failover and changes role when the origin does."""
    backup_rule_id: str | None
    local_changed: bool
    synced_server: SyncedState
    synced_bucket: ArchivedVersion
    journal_mode: str
    """wal, rollback, or unknown before the first scan."""
    page_count: int
    sync_count: int
    hint_misses: int
    full_scan_reason: str | None
    writer_machine_label: str | None
    """The machine label of the last writer this machine saw, or None when none is known."""
    error: str | None
    failed: datetime | None
    syncing: datetime | None
    retrying: datetime | None
    synced: datetime | None
    pending: datetime | None
    released: datetime | None
    offloaded: datetime | None
    next_retry: datetime | None
    draining: bool
    """Set on a failover origin while this machine drains, and on one a drain released."""
    machine_label: str | None
    maintenance: bool
    offload_on_release: bool
    offload_durability: Durability | None
    """What an offload of this acquired copy waits for; None when the database is not acquired."""
    full_scans: list[FullScanCount] | None
    """None unless asked for, and from a daemon that leaves the field out."""


@dataclass(frozen=True, kw_only=True, slots=True)
class Event:
    """One entry of the daemon's event log."""

    id: int
    time: datetime
    name: str | None
    type: EventType
    message: str
    role: Role | None
    """For role_changed, the new role."""
    path: str | None
    """For denied, the refused file; for path_unreadable, the path a rule could not read."""


@dataclass(frozen=True, kw_only=True, slots=True)
class Status:
    """The session, its daemon, and the first page of its databases."""

    next_cursor: str | None = field(metadata=_EMPTY_IS_NONE)
    """Pass as ``cursor`` to read the next page of databases; None on the last page."""
    session: str
    server: str
    daemon_version: str = field(metadata=_wire("client_version"))
    lease_id: str
    lease_expires: datetime | None
    watch: WatchMethod
    open_file_limit: int | None
    paused: str | None
    """Why the daemon does no work with the server, or None while it is not paused."""
    unreadable_paths: list[Event]
    databases: list[DatabaseStatus]


@dataclass(frozen=True, kw_only=True, slots=True)
class BackupRule:
    """A continuous backup or failover rule on this machine."""

    id: str
    path: str
    """The path or glob."""
    name: str
    """The resolved remote name for a single file, or empty for a directory or glob."""
    prefix: str = field(metadata=_wire("name_prefix"))
    watch: WatchMethod
    maximum_local_databases: int
    offload_durability: Durability
    offload_rollback_journal: bool
    failover: bool
    latency: timedelta | None = field(metadata=_wire("latency_millis"))
    """The rule's own backup latency, or None when it uses the server's."""
    exclude: list[str]


@dataclass(frozen=True, kw_only=True, slots=True)
class RestorableVersion:
    """A version the server can restore."""

    version: int
    state_digest: str
    time: datetime
    """When the version was synced."""
    archived: datetime | None
    """When the primary bucket's object of this version was recorded as archived; None when it holds none."""


@dataclass(frozen=True, kw_only=True, slots=True)
class RestoreResult:
    """A restored file."""

    name: str
    path: str
    version: int
    page_count: int
    page_size: int
    state_digest: str


@dataclass(frozen=True, kw_only=True, slots=True)
class RevertResult:
    """A revert: the new head holds the source version's content."""

    database: DatabaseStatus
    source_version: int
    version: int
    """The new head, one past the head before the revert."""
    state_digest: str


@dataclass(frozen=True, kw_only=True, slots=True)
class AcquireResult:
    """An acquired database and what the acquire did to its file."""

    database: DatabaseStatus
    decision: AcquireDecision


@dataclass(frozen=True, kw_only=True, slots=True)
class ReleaseResult:
    """A released database."""

    database: DatabaseStatus
    checkpointed: bool
    vacuumed: bool
    offloaded: datetime | None
    """When the release removed the local file; None when it kept it."""


@dataclass(frozen=True, kw_only=True, slots=True)
class Writer:
    """Which machine holds a database's write lock."""

    name: str
    active: bool
    """Some machine holds the write lock and its lease still runs."""
    this_machine: bool
    """This machine's session holds the write lock."""
    writer_machine_label: str | None = field(metadata=_EMPTY_IS_NONE)
    """The writer's machine label, or None when nobody holds the lock or the writer has none."""
    lock_acquired: datetime | None
    lease_expires: datetime | None
    """On the server's clock."""
    lease_remaining: timedelta | None = field(metadata=_wire("lease_remaining_millis"))
    """How long the lease still runs, negative once it ran out; None when no lock is held."""
    lapsed: bool
    """The lease ran out, so another machine may take over."""


@dataclass(frozen=True, kw_only=True, slots=True)
class WriterReadiness:
    """Whether this machine may take a write now; truthy when it may.

    ``reason`` is the first check that failed, or None when ready. ``lease_remaining`` is the
    lease left after the round trip, or None when no lock is held. ``error`` is the failure behind
    reason ``unavailable``, and None otherwise.
    """

    name: str
    ready: bool
    reason: ReadinessReason | None
    lease_remaining: timedelta | None = field(metadata=_wire("lease_remaining_millis"))
    error: errors.LitebackupError | None = None

    def __bool__(self) -> bool:
        return self.ready


@dataclass(frozen=True, kw_only=True, slots=True)
class StopBackupResult:
    """A stopped backup."""

    lease_pending: bool


@dataclass(frozen=True, kw_only=True, slots=True)
class FailoverStatus:
    """What the daemon answered when a failover started."""

    name: str
    path: str
    role: Role
    database: DatabaseStatus
    writer: Writer


@dataclass(frozen=True, kw_only=True, slots=True)
class PrefixReplica:
    """Replicas of every database under a prefix, kept in a directory."""

    id: str
    prefix: str = field(metadata=_wire("name_prefix"))
    directory: str
    write_protection: WriteProtection
    database_count: int


@dataclass(frozen=True, kw_only=True, slots=True)
class ReplicaList:
    """Every prefix replica and every replica on this machine."""

    prefixes: list[PrefixReplica]
    replicas: list[DatabaseStatus]


@dataclass(frozen=True, kw_only=True, slots=True)
class DrainFailure:
    """A database a drain could not sync, wait for, or release."""

    name: str
    code: ErrorCode | str
    """The ``ErrorCode``, or the code as sent for one this SDK does not know."""
    message: str


@dataclass(frozen=True, kw_only=True, slots=True)
class ShutdownResult:
    """A drain: empty failures is the only complete one, which stops the daemon."""

    released_count: int
    failures: list[DrainFailure]


@dataclass(frozen=True, kw_only=True, slots=True)
class StatusSummary:
    """Counts of the tracked databases by state; they sum to total."""

    total: int
    pending_count: int
    syncing_count: int
    retrying_count: int
    synced_count: int
    waiting_count: int
    offloading_count: int
    offloaded_count: int
    stopped_count: int
    conflicted_count: int
    error_count: int
