"""The closed sets of values results and options use, one ``enum.StrEnum`` each.

Every value is its wire string and compares equal to it. A value this SDK does not
know, as from a newer daemon, decodes to the set's ``UNKNOWN`` (``"unknown"``)
instead of failing.
"""

from __future__ import annotations

import enum
from typing import Any


class _ClosedSet(enum.StrEnum):
    """A closed set whose unknown values read as its UNKNOWN."""

    @classmethod
    def _missing_(cls, value: object) -> Any:
        return next((choice for choice in cls if choice.value == "unknown"), None)


class Role(_ClosedSet):
    """A database's role on this machine.

    ``UNKNOWN`` is set by the SDK for a failover it cannot confirm: while the daemon does not
    answer, while it drains or refused this machine's file, and once the failover stopped.
    """

    ORIGIN = "origin"
    """This machine writes the database and backs it up."""
    REPLICA = "replica"
    """This machine keeps a live readonly copy."""
    UNKNOWN = "unknown"


class DatabaseState(_ClosedSet):
    """Where a database's copy on this machine stands; see ``DatabaseStatus.state``."""

    PENDING = "pending"
    SYNCING = "syncing"
    RETRYING = "retrying"
    SYNCED = "synced"
    WAITING = "waiting"
    OFFLOADING = "offloading"
    OFFLOADED = "offloaded"
    STOPPED = "stopped"
    CONFLICTED = "conflicted"
    ERROR = "error"
    UNKNOWN = "unknown"


class Durability(_ClosedSet):
    """How far a version must reach: the server, or the bucket too.

    ``NONE`` is for ``session.shutdown()`` alone; an operation that does not accept it raises
    ``invalid_argument`` before sending anything.
    """

    NONE = "none"
    SERVER = "server"
    BUCKET = "bucket"
    UNKNOWN = "unknown"


class WriteProtection(_ClosedSet):
    """How a replica keeps apps from writing its file."""

    LOCK = "lock"
    """Holds SQLite's write lock, so app writes get SQLITE_BUSY while readers carry on."""
    DETECT = "detect"
    """Rebases after a local write."""
    NONE = "none"
    """Trusts apps to open the file readonly."""
    UNKNOWN = "unknown"


class WatchMethod(_ClosedSet):
    """How the daemon notices changes to a backup rule's files."""

    INOTIFY = "inotify"
    POLL = "poll"
    UNKNOWN = "unknown"


class EventType(_ClosedSet):
    """What happened to a database, in the daemon's event log."""

    ACQUIRED = "acquired"
    DENIED = "denied"
    """The daemon refused this machine's file; ``Event.path`` names it."""
    DOWNLOAD_FINISHED = "download_finished"
    DOWNLOAD_STARTED = "download_started"
    DRAINING = "draining"
    """A failover origin stops being the origin before a drain releases its lock."""
    IMAGE_WRITTEN = "image_written"
    LOCAL_WRITE = "local_write"
    LOCK_LOST = "lock_lost"
    OFFLOADED = "offloaded"
    OFFLOADING = "offloading"
    OFFLOAD_UNDONE = "offload_undone"
    OFFLOAD_FAILED = "offload_failed"
    PATH_UNREADABLE = "path_unreadable"
    """A backup rule could not read ``Event.path``."""
    REBASED = "rebased"
    RELEASED = "released"
    REPLICATING = "replicating"
    RESTORED = "restored"
    REVERTED = "reverted"
    ROLE_CHANGED = "role_changed"
    """``Event.role`` is the new role."""
    ROLLBACK_SCAN = "rollback_scan"
    SERVER_GENERATION = "server_generation"
    STOPPED = "stopped"
    TRACKED = "tracked"
    UNKNOWN = "unknown"


class ReadinessReason(_ClosedSet):
    """Why this machine may not take a write now: the first check that failed."""

    NOT_ORIGIN = "not_origin"
    """The database is not a failover database, or its role is not origin."""
    LAPSED = "lapsed"
    """The lease ran out, so another machine may take over."""
    NOT_WRITER = "not_writer"
    """No machine holds an active lock, or this machine does not."""
    DRAINING = "draining"
    """This machine is draining, paused, or has not confirmed its lock after a pause."""
    NOT_SYNCED = "not_synced"
    """The database is not synced, as while it restores or catches up after a promotion."""
    LEASE_SHORT = "lease_short"
    """No more than the minimum lease is left once the round trip is subtracted."""
    UNKNOWN_ROLE = "unknown_role"
    """A failover handle has not heard its role; no request was made."""
    UNAVAILABLE = "unavailable"
    """The daemon did not answer in time, could not be reached, or answered unavailable; the error is attached."""
    UNKNOWN = "unknown"


class AcquireDecision(_ClosedSet):
    """What an acquire did to the local file."""

    CREATED = "created"
    MATCHED = "matched"
    RESUMED = "resumed"
    DOWNLOADED = "downloaded"
    FAST_FORWARDED = "fast_forwarded"
    REPLACED = "replaced"
    UNKNOWN = "unknown"


class ErrorCode(enum.StrEnum):
    """Every code an error carries: the daemon's, and those the SDK raises itself with status 0.

    Unlike the other sets it has no ``UNKNOWN``: an error keeps a code this SDK does not know as
    the plain ``str`` it was sent as, which ``LitebackupError.is_code`` matches by its string.
    """

    BUSY = "busy"
    """Another job or a continuous backup holds a foreground backup's writer lock."""
    CANCELLED = "cancelled"
    """The wait was cancelled; the daemon may still finish the operation.

    Async calls let asyncio.CancelledError propagate unchanged instead.
    """
    CHANGED = "changed"
    """An offload or acquire was refused because the local file changed under it."""
    CLIENT_UNSUPPORTED = "client_unsupported"
    """The server needs a newer litebackup on this machine."""
    CONFLICT = "conflict"
    """The local file differs from the server head and was left untouched."""
    CURSOR_EXPIRED = "cursor_expired"
    """An events cursor is older than the oldest event the daemon keeps; a watch ends with it."""
    DRAIN_REQUIRED = "drain_required"
    """``litebackup launch`` refused a credential other than the one the session's client took its write locks with.

    ``session.shutdown()`` with the current credential releases them first.
    """
    FILE_EXISTS = "file_exists"
    """The file a restore or an acquire would write, or a journal file beside it, already exists."""
    FORBIDDEN = "forbidden"
    INTEGRITY = "integrity"
    INTERNAL = "internal"
    INVALID_ARGUMENT = "invalid_argument"
    """An argument failed local validation; nothing was sent."""
    LAUNCH_FAILED = "launch_failed"
    """``litebackup launch`` ran and failed."""
    LIMIT_EXCEEDED = "limit_exceeded"
    LOCK_LOST = "lock_lost"
    """This machine lost the database's write lock, as a pool's lease does when another machine broke it."""
    LOCK_UNAVAILABLE = "lock_unavailable"
    """Another machine writes the database."""
    METHOD_NOT_ALLOWED = "method_not_allowed"
    NOT_CONFIGURED = "not_configured"
    NOT_DURABLE = "not_durable"
    NOT_FOUND = "not_found"
    PLAN_LIMIT = "plan_limit"
    RATE_LIMITED = "rate_limited"
    RULE_DATABASE = "rule_database"
    """A backup rule on this machine keeps the database and its write lock; stop its backup instead."""
    RULE_EXISTS = "rule_exists"
    """The path already has a backup rule with other settings; ``error.rule`` is the saved rule."""
    SDK_UNSUPPORTED = "sdk_unsupported"
    """This SDK is older than the daemon accepts."""
    STILL_OPEN = "still_open"
    """A process still has the database open, so it cannot be released."""
    TIMEOUT = "timeout"
    """The operation's timeout ran out."""
    UNAUTHENTICATED = "unauthenticated"
    UNAVAILABLE = "unavailable"
    WRONG_SERVER = "wrong_server"
    BINARY_NOT_FOUND = "binary_not_found"
    """No litebackup binary was found to start the daemon or a foreground backup."""
    CONNECTION_FAILED = "connection_failed"
    """The socket refused the connection or closed it mid-call."""
    DAEMON_UNSUPPORTED = "daemon_unsupported"
    """The daemon is older than MINIMUM_DAEMON_VERSION."""
    CLOSED = "closed"
    """The client was closed."""
    INVALID_RESPONSE = "invalid_response"
    """The daemon answered 200 with a body the SDK cannot decode."""
    LEASE_CLEANUP_FAILED = "lease_cleanup_failed"
    """A pool could not close or release a leased database; ``error.lease_cleanup`` says which step failed."""
    BACKUP_FAILED = "backup_failed"
    """A foreground backup failed without a code of its own; the message is the end of its error output."""


def known_code(code: str) -> ErrorCode | str:
    """The ``ErrorCode`` for a code this SDK knows, or the code as sent for one it does not."""
    try:
        return ErrorCode(code)
    except ValueError:
        return str(code)


class LeaseCleanupStep(enum.StrEnum):
    """Which step of a pool's lease cleanup failed.

    The SDK sets it itself, so it has no ``UNKNOWN``.
    """

    CLOSE = "close"
    """Closing the handle failed: the database stays acquired by this machine."""
    RELEASE = "release"
    """The release failed: the file is intact; release it again before another machine needs it."""
