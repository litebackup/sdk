"""The startup and shutdown steps of the Django app and the FastAPI lifespan: ``acquire`` and ``drain_on_shutdown``.

Startup acquires each database in order, waiting up to five minutes for a lock a
stopped predecessor still holds; a refused acquire raises the daemon's error.
The drain is ``session.shutdown()`` with its defaults; one that names failures
raises ``unavailable``, ``drain incomplete: <name>: <code>: <message>; ...``.
"""

from __future__ import annotations

import os
from collections.abc import Iterable, Mapping
from datetime import timedelta

from .. import models
from .._wire import PathSource
from ..client import AsyncLitebackup, Litebackup
from ..enums import ErrorCode
from ..errors import LitebackupError, invalid_argument

Acquire = Mapping[str, PathSource] | Iterable[tuple[str, PathSource]]
"""Databases to acquire at startup, in order: a dict of name to path, or ``(name, path)`` pairs."""

STARTUP_LOCK_TIMEOUT = timedelta(minutes=5)


def acquire_pairs(acquire: Acquire | None) -> list[tuple[str, PathSource]]:
    """The ``acquire`` option as ordered ``(name, path)`` pairs, checked before anything is sent."""
    if acquire is None:
        return []
    if isinstance(acquire, str | bytes | os.PathLike):
        raise invalid_argument("acquire takes a dict of name to path or (name, path) pairs")
    items = acquire.items() if isinstance(acquire, Mapping) else acquire
    pairs: list[tuple[str, PathSource]] = []
    for item in items:
        if not isinstance(item, tuple | list) or len(item) != 2:
            raise invalid_argument(f"acquire takes (name, path) pairs, not {item!r}")
        name, path = item
        if not isinstance(name, str) or not name:
            raise invalid_argument(f"acquire: the name {name!r} is not a database name")
        if not isinstance(path, str | os.PathLike) or not os.fspath(path):
            raise invalid_argument(f"acquire: {name} needs a path")
        pairs.append((name, path))
    return pairs


def acquire_databases(client: Litebackup, pairs: list[tuple[str, PathSource]]) -> None:
    """Acquires each database in order; the first refusal raises and acquires nothing after it.

    An answer without the write lock, as for a file a backup rule tracks, is a refusal too.
    """
    for name, path in pairs:
        _check_acquired(name, client.databases.acquire(name, path=path, lock_timeout=STARTUP_LOCK_TIMEOUT))


async def acquire_databases_async(client: AsyncLitebackup, pairs: list[tuple[str, PathSource]]) -> None:
    """See acquire_databases."""
    for name, path in pairs:
        _check_acquired(name, await client.databases.acquire(name, path=path, lock_timeout=STARTUP_LOCK_TIMEOUT))


def _check_acquired(name: str, result: models.AcquireResult) -> None:
    if not result.database.acquired:
        raise invalid_argument(
            f"acquire: {name} was not acquired ({result.decision}); a backup source's database cannot also be in acquire"
        )


def drain(client: Litebackup) -> None:
    """Drains the session: syncs and releases every database it holds and stops its daemon."""
    _check_drained(client.session.shutdown())


async def drain_async(client: AsyncLitebackup) -> None:
    """See drain."""
    _check_drained(await client.session.shutdown())


def _check_drained(result: models.ShutdownResult) -> None:
    if result.failures:
        failures = "; ".join(f"{failure.name}: {failure.code}: {failure.message}" for failure in result.failures)
        raise LitebackupError(ErrorCode.UNAVAILABLE, f"drain incomplete: {failures}")
