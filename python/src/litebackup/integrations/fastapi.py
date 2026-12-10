"""An ASGI lifespan that registers continuous backups on startup, and can acquire and drain, for FastAPI, Starlette, or any ASGI app.

::

    from fastapi import FastAPI
    from litebackup.integrations.fastapi import backup_lifespan

    app = FastAPI(lifespan=backup_lifespan("/var/lib/app/main.sqlite"))

Startup runs in this order: ``acquire``, each database in order with a five-minute
lock timeout; then the startup of ``lifespan=``, an existing lifespan this one wraps,
which may open or create its databases; then registration; then the app serves.
At shutdown, after the server stopped serving, the wrapped lifespan's shutdown runs,
then, with ``drain_on_shutdown``, ``session.shutdown()``; a drain that names failures
raises ``unavailable`` (``drain incomplete: ...``). A failed startup drains too. The
client is in the lifespan state as ``litebackup`` and is closed on exit; without
``drain_on_shutdown`` the daemon keeps running. Nothing here imports FastAPI.
"""

from __future__ import annotations

from collections.abc import AsyncIterator, Callable, Mapping
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from typing import Any, TypeVar

from .._wire import PathSource
from ..client import AsyncLitebackup
from ..enums import Durability
from ..errors import LitebackupError, invalid_argument
from ._startup import Acquire, acquire_databases_async, acquire_pairs, drain_async

App = TypeVar("App")
Lifespan = Callable[[App], AbstractAsyncContextManager[Mapping[str, Any] | None]]


def backup_lifespan(
    *sources: PathSource,
    name: str | None = None,
    prefix: str | None = None,
    exclude: list[str] | None = None,
    maximum_local_databases: int | None = None,
    offload_durability: Durability = Durability.SERVER,
    offload_rollback_journal: bool = False,
    lifespan: Lifespan[App] | None = None,
    acquire: Acquire | None = None,
    drain_on_shutdown: bool = False,
    api_key: str | None = None,
    session: str | None = None,
    socket_path: str | None = None,
    binary_path: str | None = None,
) -> Callable[[App], AbstractAsyncContextManager[dict[str, Any]]]:
    """A lifespan that registers each source with ``backups.start()`` before the app serves, after ``lifespan``'s startup.

    Registration is idempotent, so every start of every worker may run it. ``name``
    applies to a single source; ``prefix``, ``exclude``, ``maximum_local_databases``,
    ``offload_durability``, and ``offload_rollback_journal`` apply to each.

    ``acquire`` names databases to acquire before ``lifespan``'s startup, in order: a dict
    of name to path, or ``(name, path)`` pairs. ``drain_on_shutdown`` drains the session
    after ``lifespan``'s shutdown; it stops the session's daemon, which other processes
    may share. A database in ``acquire`` must not also be a source; an acquire answered
    without the write lock raises ``invalid_argument``. Under ``litebackup run``, run's own
    drain after it is harmless; with ``--drain-durability bucket`` leave it off.
    """
    pairs = acquire_pairs(acquire)
    if not sources and not pairs and not drain_on_shutdown:
        raise invalid_argument("backup_lifespan needs a database path, acquire, or drain_on_shutdown")
    if name is not None and len(sources) != 1:
        raise invalid_argument("a name applies to one source; use a prefix for several")

    @asynccontextmanager
    async def registering_lifespan(app: App) -> AsyncIterator[dict[str, Any]]:
        async with AsyncLitebackup(api_key=api_key, session=session, socket_path=socket_path, binary_path=binary_path) as litebackup:

            async def register() -> None:
                for source in sources:
                    await litebackup.backups.start(
                        source,
                        name=name,
                        prefix=prefix,
                        exclude=exclude,
                        maximum_local_databases=maximum_local_databases,
                        offload_durability=offload_durability,
                        offload_rollback_journal=offload_rollback_journal,
                    )

            async with _draining(litebackup, drain_on_shutdown):
                await acquire_databases_async(litebackup, pairs)
                state: dict[str, Any] = {"litebackup": litebackup}
                if lifespan is None:
                    await register()
                    yield state
                    return
                async with lifespan(app) as inner_state:
                    # After the app's own startup, which may create the database file.
                    await register()
                    yield {**state, **(inner_state or {})}

    return registering_lifespan


@asynccontextmanager
async def _draining(litebackup: AsyncLitebackup, enabled: bool) -> AsyncIterator[None]:
    """Drains the session when the block ends, normally or not, when enabled; a block's error stays the one raised."""
    if not enabled:
        yield
        return
    try:
        yield
    except BaseException as error:
        try:
            await drain_async(litebackup)
        except LitebackupError as drain_error:
            error.add_note(f"the drain after it failed too: {drain_error}")
        raise
    await drain_async(litebackup)
