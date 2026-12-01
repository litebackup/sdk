"""An ASGI lifespan that registers continuous backups on startup, for FastAPI, Starlette, or any ASGI app.

::

    from fastapi import FastAPI
    from litebackup.integrations.fastapi import backup_lifespan

    app = FastAPI(lifespan=backup_lifespan("/var/lib/app/main.sqlite"))

Pass ``lifespan=`` to wrap an existing lifespan: its startup runs first, so a
database file it creates exists, then registration, then the app serves. The client is in the lifespan state as ``litebackup`` and is
closed on exit, which never shuts down the daemon. Nothing here imports FastAPI.
"""

from __future__ import annotations

from collections.abc import AsyncIterator, Callable, Mapping
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from typing import Any, TypeVar

from .._wire import Durability, PathSource
from ..client import AsyncLitebackup
from ..errors import invalid_argument

App = TypeVar("App")
Lifespan = Callable[[App], AbstractAsyncContextManager[Mapping[str, Any] | None]]


def backup_lifespan(
    *sources: PathSource,
    name: str | None = None,
    prefix: str | None = None,
    exclude: list[str] | None = None,
    maximum_local_databases: int | None = None,
    offload_durability: Durability = "server",
    offload_rollback_journal: bool = False,
    lifespan: Lifespan[App] | None = None,
    api_key: str | None = None,
    session: str | None = None,
    socket_path: str | None = None,
    binary_path: str | None = None,
) -> Callable[[App], AbstractAsyncContextManager[dict[str, Any]]]:
    """A lifespan that registers each source with ``backups.start()`` before the app serves, after ``lifespan``'s startup.

    Registration is idempotent, so every start of every worker may run it. ``name``
    applies to a single source; ``prefix``, ``exclude``, ``maximum_local_databases``,
    ``offload_durability``, and ``offload_rollback_journal`` apply to each.
    """
    if not sources:
        raise invalid_argument("backup_lifespan needs at least one database path")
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
