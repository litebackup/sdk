"""Back up, replicate, and restore SQLite databases with Litebackup.

The client talks to the litebackup daemon of a session over its unix socket and
starts it when it is not running, with the credential in LITEBACKUP_API_KEY::

    from litebackup import Litebackup

    with Litebackup() as litebackup:
        litebackup.backups.start("/var/lib/app/main.sqlite")

AsyncLitebackup has the same groups for asyncio. Results are the dataclasses in
litebackup.models and closed sets the enums in litebackup.enums, all exported here.
Driver and framework support is in litebackup.integrations: sqlite3, aiosqlite,
sqlalchemy, django, and fastapi.
"""

from ._binary import BINARY_PATH_ENVIRONMENT
from ._credential import API_KEY_ENVIRONMENT
from ._failover import AsyncFailover, Failover
from ._pool import DEFAULT_CLEANUP_TIMEOUT, Adapter, AsyncAdapter, AsyncPool, Pool
from ._version import MINIMUM_DAEMON_VERSION, SDK_VERSION
from ._wire import Duration, PathSource
from .client import (
    AsyncBackups,
    AsyncDatabases,
    AsyncEvents,
    AsyncFailovers,
    AsyncLitebackup,
    AsyncReplicas,
    AsyncSession,
    Backups,
    Databases,
    Events,
    Failovers,
    Litebackup,
    Replicas,
    Session,
)
from .enums import (
    AcquireDecision,
    DatabaseState,
    Durability,
    ErrorCode,
    EventType,
    LeaseCleanupStep,
    ReadinessReason,
    Role,
    WatchMethod,
    WriteProtection,
)
from .errors import LeaseCleanup, LitebackupError
from .models import (
    AcquireResult,
    ArchivedVersion,
    BackupRule,
    DatabaseStatus,
    DrainFailure,
    Event,
    FailoverStatus,
    FullScanCount,
    Page,
    PrefixReplica,
    ReleaseResult,
    ReplicaList,
    RestorableVersion,
    RestoreResult,
    RevertResult,
    ShutdownResult,
    Status,
    StatusSummary,
    StopBackupResult,
    SyncedState,
    Writer,
    WriterReadiness,
)

__version__ = SDK_VERSION

__all__ = [
    "API_KEY_ENVIRONMENT",
    "BINARY_PATH_ENVIRONMENT",
    "DEFAULT_CLEANUP_TIMEOUT",
    "MINIMUM_DAEMON_VERSION",
    "SDK_VERSION",
    "AcquireDecision",
    "AcquireResult",
    "Adapter",
    "ArchivedVersion",
    "AsyncAdapter",
    "AsyncBackups",
    "AsyncDatabases",
    "AsyncEvents",
    "AsyncFailover",
    "AsyncFailovers",
    "AsyncLitebackup",
    "AsyncPool",
    "AsyncReplicas",
    "AsyncSession",
    "BackupRule",
    "Backups",
    "DatabaseState",
    "DatabaseStatus",
    "Databases",
    "DrainFailure",
    "Durability",
    "Duration",
    "ErrorCode",
    "Event",
    "EventType",
    "Events",
    "Failover",
    "FailoverStatus",
    "Failovers",
    "FullScanCount",
    "LeaseCleanup",
    "LeaseCleanupStep",
    "Litebackup",
    "LitebackupError",
    "Page",
    "PathSource",
    "Pool",
    "PrefixReplica",
    "ReadinessReason",
    "ReleaseResult",
    "ReplicaList",
    "Replicas",
    "RestorableVersion",
    "RestoreResult",
    "RevertResult",
    "Role",
    "Session",
    "ShutdownResult",
    "Status",
    "StatusSummary",
    "StopBackupResult",
    "SyncedState",
    "WatchMethod",
    "WriteProtection",
    "Writer",
    "WriterReadiness",
]
