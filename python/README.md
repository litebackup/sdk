# Litebackup for Python

Use SQLite in production with Python. Litebackup adds continuous backups,
live read replicas, and automatic failover while your app keeps its SQLite driver.

Python 3.11 or later on Linux or macOS.

```sh
pip install litebackup
export LITEBACKUP_API_KEY='litebackup_join_<id>_<secret>@your-instance.litebackup.cloud'
```

`LITEBACKUP_API_KEY` is the value from **Machines → Add machine**, or an API
key (`litebackup_key_<id>_<secret>`), followed by @ and your server address. Wheels for
Linux (glibc and musl) and macOS, on x64 and arm64, include the `litebackup`
client, which the SDK starts on first use. On other platforms pip installs
the source package, which uses an installed `litebackup` command: install it
with `curl -fsSL https://litebackup.com/cli.sh | bash`, or set `LITEBACKUP_PATH`.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Back up an app's database](#back-up-an-apps-database)
- [Lease a database that moves between machines](#lease-a-database-that-moves-between-machines)
- [asyncio](#asyncio)
- [Everything else](#everything-else)

<!-- mdformat-toc end -->

## Back up an app's database

```python
import os
import sqlite3

from litebackup import Litebackup

os.makedirs("data", exist_ok=True)
path = "data/app.sqlite"
connection = sqlite3.connect(path)
with Litebackup() as litebackup:
    rule = litebackup.backups.start(path)
    print(rule.id, rule.name)
```

Code that has the connection but not its path can ask SQLite which file it
opened. `database_path(connection)` from `litebackup.integrations.sqlite3` does
this and raises `invalid_argument` for an in-memory database:

```python
import os
import sqlite3

from litebackup import Litebackup

os.makedirs("data", exist_ok=True)
connection = sqlite3.connect("data/app.sqlite")
with Litebackup() as litebackup:
    (file,) = connection.execute("SELECT file FROM pragma_database_list WHERE name = 'main'").fetchone()
    if file:  # an empty file means in-memory: nothing to back up
        litebackup.backups.start(file)
```

`backups.start` returns once the daemon saved the rule; uploads run in the
background. Call it on every start: the same path and settings return the
saved rule, and other settings raise a `LitebackupError` with code
`ErrorCode.RULE_EXISTS` and the saved rule in `error.rule`.

A change waits at most the rule's backup latency before the daemon sends it
to your server. Pass `latency` (seconds or a `timedelta`), from 1 ms up to a
day, to set it for the rule; the server's, 10 s unless it sets another,
applies otherwise. `databases.sync(name)` skips that wait: it backs the
database up right away and returns once your server has it.

Every failure is a `LitebackupError` with `code` (an `ErrorCode`, or the code
as sent, a plain `str`, for one this release does not know), `message`,
`status`, `request_id` (to quote when reporting a problem, or `None`), and
`field` (the request field at fault, or `None`). Check a code with
`error.is_code`:

```python
from litebackup import ErrorCode, Litebackup, LitebackupError

with Litebackup() as litebackup:
    try:
        litebackup.databases.get("missing")
    except LitebackupError as error:
        if not error.is_code(ErrorCode.NOT_FOUND):
            raise
        print(error.code, error.request_id, error.field)
```

| Integration                          | Extra        | Use                                                                                                                                                                   |
| ------------------------------------ | ------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `litebackup.integrations.sqlite3`    |              | `database_path(connection, schema="main")`, `adapter()`                                                                                                               |
| `litebackup.integrations.aiosqlite`  | `aiosqlite`  | `await database_path(connection)`, `adapter()`                                                                                                                        |
| `litebackup.integrations.sqlalchemy` | `sqlalchemy` | `database_path(connection \| engine \| url)`, `await async_database_path(async_connection \| async_engine)`; for an engine with a custom `creator`, pass a connection |
| `litebackup.integrations.django`     | `django`     | Add to `INSTALLED_APPS` and set `LITEBACKUP = {"databases": {"default": {}}}`                                                                                         |
| `litebackup.integrations.fastapi`    |              | `FastAPI(lifespan=backup_lifespan("/var/lib/app/main.sqlite"))`                                                                                                       |

The Django app and `backup_lifespan` also take `acquire`, databases to acquire
at startup in order (a dict of name to path, or `(name, path)` pairs), and
`drain_on_shutdown` (default false), which calls `session.shutdown()` once the
app stopped serving and closed its databases. Each acquire waits up to five
minutes for the lock of a predecessor that stopped without a drain; a refused
one fails startup with the daemon's error. A drain with failures raises
`unavailable`, `drain incomplete: <name>: <code>: <message>; ...`. A database
in `acquire` must not also be a backup source: an acquire answered without the
write lock fails startup with `invalid_argument`. The drain stops the session's
daemon, which other processes may share. Django sets them
as `LITEBACKUP` keys and drains from `atexit`, turning SIGTERM under the
default disposition into an exit; `backup_lifespan` acquires before the
wrapped `lifespan` starts and drains after it stops. Under `litebackup run`,
which drains after the app exits, the second drain is harmless; with
`--drain-durability bucket`, leave `drain_on_shutdown` off, because the SDK's
drain waits only for the server.

## Lease a database that moves between machines

```python
from litebackup import Durability, Litebackup
from litebackup.integrations.sqlite3 import adapter

with Litebackup() as litebackup, litebackup.databases.pool(adapter=adapter()) as pool:
    with pool.lease("agents/42.sqlite", path="data/agents/42.sqlite", durability=Durability.SERVER) as db:
        db.execute("CREATE TABLE IF NOT EXISTS steps (body TEXT)")
        db.execute("INSERT INTO steps (body) VALUES (?)", ("tests passed",))
        db.commit()
```

The first lease acquires the database's write lock, creating an empty file at
`path` when nothing is there, and opens it. With `require_existing=True` it
creates nothing, so a database neither the
server nor this machine has fails with `not_found`. The pool keeps the lock and the
open connection for later leases of the same name, which run one at a time,
until no lease used it for `idle_release` (a minute by default; 0 keeps it), or
you call `pool.release(name)` or `pool.close()`. Each release closes the
connection and returns once your server has the final version.

Your app coordinates handovers between machines: while one machine keeps the
lease, another machine's lease fails with `lock_unavailable`, or with
`lock_timeout=30` waits up to 30 seconds and succeeds once the first releases
it. A lease on a database whose lock this machine lost meanwhile raises
`lock_lost` before its block runs; the next lease acquires it again.

With `Durability.SERVER` a lease returns once your server has what the block
committed; `Durability.BUCKET` waits for the bucket too. The adapter opens existing files
only and rolls back what the block did not commit; it never commits for you. A
block that raises keeps the lease, and the release that ends it does not
offload. A failed close does not release: the database stays acquired, and
the error's code is `lease_cleanup_failed`, with `error.lease_cleanup` naming
the step that failed. Several failures raise an `ExceptionGroup`.

For a database a backup rule on this machine covers, `pool.use(name)` yields
its connection, bringing back an offloaded copy first and keeping it open
between calls. A rollback-journal database under a rule saved with
`offload_rollback_journal` is closed as soon as its last `use` block exits
instead, so the rule never offloads it under an open connection.

## asyncio

`AsyncLitebackup` has the same groups, awaited, and async iterators. The
aiosqlite adapter below needs its extra: `pip install 'litebackup[aiosqlite]'`.

```python
import asyncio

from litebackup import AsyncLitebackup
from litebackup.integrations.aiosqlite import adapter


async def main() -> None:
    async with AsyncLitebackup() as litebackup:
        async for database in litebackup.databases.list():
            print(database.name, database.state)
        async with (
            litebackup.databases.pool(adapter=adapter()) as pool,
            pool.lease("agents/42.sqlite", path="data/agents/42.sqlite") as db,
        ):
            await db.execute("CREATE TABLE IF NOT EXISTS steps (body TEXT)")
            await db.execute("INSERT INTO steps (body) VALUES (?)", ("tests passed",))
            await db.commit()


asyncio.run(main())
```

Cancelling a task stops its local wait; the daemon may still finish the
operation, and `asyncio.CancelledError` propagates. A cancelled lease keeps
the lock, and the release that ends it does not offload; a block that catches
the cancellation and returns still counts as cancelled. `close()` waits for
active blocks, and a cancelled `close()` keeps releasing; await it again to
see its result.

## Take writes only while this machine holds the lock

`failovers.start` returns a handle whose `writer_ready()` answers whether this
machine may take a write now. It is truthy when ready; otherwise `reason` says
why. It never starts the daemon and raises only for a bad argument, an
untracked name, or a closed client: any other failure, such as a daemon that
does not answer within the half-second timeout, is reason `unavailable` with
the failure in `error`:

```python
from litebackup import Litebackup

with Litebackup() as litebackup:
    cluster = litebackup.failovers.start("data/app.sqlite", name="app.sqlite")
    readiness = cluster.writer_ready()
    print(200 if readiness else 503, readiness.reason)
```

## Everything else

The groups are `backups`, `databases`, `failovers`, `replicas`, `events`, and
`session`, exported as classes for annotations, with keyword-only options.
Lists page one way: `page(cursor=None, limit=...)` returns a `Page` with
`items` and `next_cursor`, and `list()` iterates every item. `events.watch`
follows the event log, optionally only some `types` or one `name`. Durations
are seconds or `timedelta`. Results are frozen dataclasses with `timedelta`
durations, aware `datetime` times, and enums such as `Role` and
`DatabaseState`, each with `UNKNOWN` for a value this release does
not know. `close()` never stops the daemon. See the
[SDK reference](https://github.com/litebackup/sdk/blob/main/docs/sdk-reference.md)
and [integrations](https://github.com/litebackup/sdk/blob/main/docs/sqlite-integrations.md).
