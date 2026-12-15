# Add Litebackup to a SQLite app or worker

There are two ways to use Litebackup from code. Pick by who owns the database.
Either way every database stays on local disk and your SQLite code runs
unchanged; offloading local files is an option you turn on.

| Your code                                                | Use                                                              | What it does                                                                                                                                                        |
| -------------------------------------------------------- | ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| An app that keeps one database open on one machine       | **Backup registration**: `backups.start(path)` at startup        | Saves a continuous backup rule. The daemon backs up every change in the background.                                                                                 |
| A worker or agent that moves a database between machines | **A lease from a pool**: `pool.lease(name, ...)` around the work | Acquires the database on its first call, keeps it open for later calls, and releases it to the server after a minute unused, on `release`, or when the pool closes. |

Never both for one database: an acquired database already syncs while you write.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Register a backup at startup](#register-a-backup-at-startup)
- [Keep databases open in a pool](#keep-databases-open-in-a-pool)
- [Supported drivers and frameworks](#supported-drivers-and-frameworks)
- [Write an adapter](#write-an-adapter)

<!-- mdformat-toc end -->

## Register a backup at startup

Get the file path from the handle or configuration the app already has, and
register it on every start. Registration is idempotent: the same path and
settings return the saved rule, so every process, worker, and restart may call
it. Other settings for a saved path fail with `rule_exists`, and the error's
`rule` is the saved rule. Stop it with `backups.stop_rule(rule.id)` to change it.

Pass the file your app opens:

```ts
import Database from "better-sqlite3";
import { Litebackup } from "@litebackup/sdk";

const path = "data/app.sqlite";
const db = new Database(path);
await new Litebackup().backups.start(path); // relative paths resolve against the working directory
```

```python
import sqlite3

from litebackup import Litebackup

path = "data/app.sqlite"
connection = sqlite3.connect(path)
with Litebackup() as litebackup:
    litebackup.backups.start(path)
```

```go
path := "data/app.sqlite"
db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
if err != nil {
    return err
}
client, err := litebackup.Default(ctx)
if err != nil {
    return err
}
_, err = client.Backups.Start(ctx, path, nil)
```

### What the path helpers do

When code gets a connection but not the path it was opened with, ask SQLite
which file the connection opened. `PRAGMA database_list` names every attached
database and its file; an empty file means an in-memory or temporary database,
which has nothing to back up:

```ts
import Database from "better-sqlite3";
import { Litebackup } from "@litebackup/sdk";

const db = new Database("data/app.sqlite");
const litebackup = new Litebackup();
const file = db.prepare("SELECT file FROM pragma_database_list WHERE name = 'main'").pluck().get() as string;
if (!file) throw new Error("an in-memory database has no file to back up");
await litebackup.backups.start(file);
```

```python
(file,) = connection.execute("SELECT file FROM pragma_database_list WHERE name = 'main'").fetchone()
if not file:
    raise ValueError("an in-memory database has no file to back up")
litebackup.backups.start(file)
```

```go
var file string
if err := db.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&file); err != nil {
    return err
}
if file == "" {
    return errors.New("an in-memory database has no file to back up")
}
_, err = client.Backups.Start(ctx, file, nil)
```

The helpers run this query (`node:sqlite`'s uses `DatabaseSync.location()`, its
equivalent), raise `invalid_argument` for in-memory and temporary databases,
and take a `schema` for an attached database:

```ts
import Database from "better-sqlite3";
import { Litebackup } from "@litebackup/sdk";
import { databasePath } from "@litebackup/sdk/better-sqlite3";

const db = new Database("data/app.sqlite");
const litebackup = new Litebackup();
await litebackup.backups.start(databasePath(db));
```

```python
from litebackup.integrations.sqlite3 import database_path

litebackup.backups.start(database_path(connection))
```

In Go, `sqlitedsn` reads the file out of a DSN before anything is opened, the
way the driver parses it, including `file:` URIs and their parameters:

```go
dsn := "file:data/app.sqlite?_pragma=journal_mode(WAL)"
path, err := sqlitedsn.Modernc(dsn) // sqlitedsn.Mattn for github.com/mattn/go-sqlite3
if err != nil {
    return err
}
_, err = client.Backups.Start(ctx, path, nil)
```

### Django

```python
INSTALLED_APPS = [..., "litebackup.integrations.django"]
LITEBACKUP = {"databases": {"default": {}}}
```

The app registers each listed database in `AppConfig.ready()`, from its
`NAME`. Entry keys are `backups.start` options (`name`, `prefix`,
`maximum_local_databases`, `offload_durability`). Set `"enabled": False` for tests and image builds
that run without the daemon. A non-SQLite, in-memory, or test database is an
`ImproperlyConfigured` error. Before the first `migrate`, when the file does
not exist yet, the app creates the empty file SQLite would create on first
connect. See [examples/django](../examples/django).

To acquire the database instead of backing it up continuously, list it in
`acquire` and not in `databases`:

```python
LITEBACKUP = {
    "acquire": {"app.sqlite": BASE_DIR / "data" / "app.sqlite"},  # or [(name, path), ...]
    "drain_on_shutdown": True,
}
```

`acquire` acquires each database in order in `ready()`, before Django opens a
connection, waiting up to five minutes for the lock of a predecessor that
stopped without a drain. A database neither the server nor this machine has
is created, an empty file at its path; a refused acquire raises the daemon's
`LitebackupError` and startup fails. A database in `acquire` must not also be
a backup source: the daemon refuses to back up an acquired file, and an acquire
that answers without the write lock, as for a file a backup rule tracks, fails
startup with `invalid_argument`. `drain_on_shutdown` (default false) closes
Django's connections and calls `session.shutdown()` from `atexit`, once the
server returned. Under SIGTERM's default disposition the app raises
`SystemExit(143)` so `atexit` runs; a server's own SIGTERM handler, such as
gunicorn's, stays in place and the drain runs when that server exits. A drain
with failures raises `unavailable`,
`drain incomplete: <name>: <code>: <message>; ...`, and the process still
exits. Every process that runs
`django.setup()` drains at exit, management commands included, and a drain
stops the session's daemon, which other processes may share: set it only for
the serving process. Under `litebackup run`, which drains after the app exits,
the second drain is harmless; with `--drain-durability bucket`, leave
`drain_on_shutdown` off, because the SDK's drain waits only for the server.

### FastAPI and other ASGI apps

```python
from fastapi import FastAPI
from litebackup.integrations.fastapi import backup_lifespan

app = FastAPI(lifespan=backup_lifespan("/var/lib/app/main.sqlite", lifespan=existing_lifespan))
```

`backup_lifespan` runs an existing lifespan's startup first, so a database it
creates exists, then registers before the app serves, puts the client in the
lifespan state as `litebackup`, and closes it on exit. See [examples/fastapi](../examples/fastapi).

```python
app = FastAPI(
    lifespan=backup_lifespan(  # no backup source: an acquired database is not also backed up
        lifespan=existing_lifespan,
        acquire={"app.sqlite": "data/app.sqlite"},  # or [(name, path), ...]
        drain_on_shutdown=True,
    )
)
```

`acquire` runs first: each database in order, before the wrapped lifespan's
startup opens it, with the same five-minute lock timeout and errors as
Django's; a database in `acquire` must not also be one of its sources.
`drain_on_shutdown` (default false) calls `session.shutdown()` after
the server stopped serving and the wrapped lifespan's shutdown ran; a failed
startup drains too. A drain with failures raises `unavailable` from the
lifespan, which the server logs as a failed shutdown. Under `litebackup run`
the second drain is harmless; with `--drain-durability bucket`, leave
`drain_on_shutdown` off.

### Go

Go has no framework hook, so `main` calls `Lifecycle` itself: `Start` acquires
before the databases open, and `Shutdown`, deferred, drains after they closed.

```go
lifecycle, err := litebackup.NewLifecycle(client, &litebackup.LifecycleArgs{
    Acquire:         []litebackup.LifecycleDatabase{{Name: "app.sqlite", Path: "data/app.sqlite"}},
    DrainOnShutdown: true,
})
if err != nil {
    return err
}
defer func() {
    if err := lifecycle.Shutdown(context.WithoutCancel(ctx)); err != nil {
        log.Print(err)
    }
}()
if err := lifecycle.Start(ctx); err != nil {
    return err
}
```

`ctx` comes from `signal.NotifyContext`; the library installs no signal
handler. See [Go](sqlite-go.md#acquire-at-startup-drain-at-shutdown) for a
complete `main`.

### Node

```ts
import { createServer, type Server } from "node:http";
import { DatabaseSync } from "node:sqlite";
import { Lifecycle, Litebackup } from "@litebackup/sdk";

let db: DatabaseSync | undefined;
let server: Server | undefined;
const lifecycle = new Lifecycle(new Litebackup(), {
  acquire: [{ name: "app.sqlite", path: "data/app.sqlite" }],
  drainOnShutdown: true,
  close: async () => {
    await new Promise((done) => (server ? server.close(done) : done(undefined))); // stop serving
    db?.close();
  },
});
await lifecycle.start(); // before the app opens data/app.sqlite
db = new DatabaseSync("data/app.sqlite");
server = createServer((_request, response) => response.end("ok")).listen(8080);
```

`start()` acquires each `{ name, path }` (a string or a `file:` URL) in order,
waiting up to five minutes for the lock of a predecessor that stopped without
a drain. A database neither the server nor this machine has is created, an
empty file at its path; a refused acquire rejects with the daemon's error.
A database in `acquire` must not also be a `backups.start` source: the rule
keeps its lock, so `start()` refuses it with `invalid_argument`.
`shutdown()` runs `close`, then, with `drainOnShutdown` (default false),
`session.shutdown()`. A drain with failures rejects with `unavailable`,
`drain incomplete: <name>: <code>: <message>; ...`. It is off by default
because the drain stops the session's daemon, which other processes may share.

With `drainOnShutdown`, `start()` listens for SIGTERM and SIGINT once every
database is acquired; a signal before then ends the process as Node does by
default. If the app has no listener of its own (another `Lifecycle`'s does not
count), the signal runs `shutdown()`, logs a failure to stderr, and ends the
process with the signal; a second signal ends it at once. If the app listens
itself, `Lifecycle` does nothing on the signal: the app's listener calls
`await lifecycle.shutdown()` and exits. Under `litebackup run`, which drains
after the app exits, the second drain is harmless. Under
`litebackup run --drain-durability bucket`, leave `drainOnShutdown` off: the
SDK's drain waits only for the server.

## Keep databases open in a pool

A pool keeps each database open between calls, so every call after the first
runs at local SQLite speed. `use` is for databases a backup rule on this
machine covers; `lease` is for a database that moves between machines.

```ts
import { Litebackup } from "@litebackup/sdk";
import { adapter } from "@litebackup/sdk/node-sqlite";

const litebackup = new Litebackup();
const pool = litebackup.databases.pool({ adapter: adapter() });
await pool.lease("agents/42.sqlite", { path: "/var/lib/app/agents/42.sqlite" }, (db) => {
  db.exec("CREATE TABLE IF NOT EXISTS steps (body TEXT)");
  db.prepare("INSERT INTO steps (body) VALUES (?)").run("tests passed");
});
await pool.close();
```

```python
from litebackup import Litebackup
from litebackup.integrations.sqlite3 import adapter

with Litebackup() as litebackup, litebackup.databases.pool(adapter=adapter()) as pool:
    with pool.lease("agents/42.sqlite", path="/var/lib/app/agents/42.sqlite") as db:
        db.execute("CREATE TABLE IF NOT EXISTS steps (body TEXT)")
        db.execute("INSERT INTO steps (body) VALUES (?)", ("tests passed",))
        db.commit()
```

```go
pool, err := litebackup.NewPool(client, &litebackup.PoolArgs[*sql.DB]{
    Adapter: litebackup.SQLAdapter("sqlite", nil),
})
if err != nil {
    return err
}
err = pool.Lease(ctx, "agents/42.sqlite", &litebackup.LeaseArgs{
    Path: "/var/lib/app/agents/42.sqlite",
}, func(ctx context.Context, db *sql.DB) error {
    _, err := db.ExecContext(ctx, "INSERT INTO steps (body) VALUES (?)", "tests passed")
    return err
})
err = errors.Join(err, pool.Close(ctx))
```

**The built-in adapters roll back what the work did not commit, and never commit
for you.** Commit the changes the next machine should see. Python's `sqlite3`
opens a transaction on the first write, so call `commit()`.

A lease keeps its lock until the pool releases it:

- When `path` is given and nothing is there yet, the first lease creates an
  empty file first, so the first run creates the database. Pass
  `requireExisting: true` (`require_existing=True`, Go `RequireExisting: true`)
  to require a database the server or this machine already has.
- With `durability`, a call returns once your server, or the bucket with
  `bucket`, holds what it committed, without releasing. The release that ends
  the lease waits for the server by default.
- The pool releases the lease after `idleRelease` (a minute unused by
  default), on `release(name)`, or on `close()`; it never gives it up because
  another machine waits. Another machine's lease with `lockTimeout` tries
  again until then.
- `offload` removes the local file when the lease ends, unless the last call
  failed; a failed call keeps its copy for the retry.
- Closing and releasing share one `cleanupTimeout`, 10 minutes by default,
  and run even after the caller cancels. The release gets what closing left.
- If closing fails, the pool **does not release**: a connection may still be
  open, so the database stays acquired by this machine and its file is left as
  it is. The error's code is `lease_cleanup_failed`, and its lease cleanup's
  `step` is `close`. Close every connection, then call `pool.release(name)`.
- If releasing fails, the error's code is `lease_cleanup_failed`, and its
  lease cleanup's `step` is `release`, with the durability that was asked
  for.
- Several failures at once are raised together: an `AggregateError` in
  TypeScript, an `ExceptionGroup` in Python, and `errors.Join` in Go.

### What a lease does

The same run without a pool: create an empty file for a new database,
acquire it, open it with your driver, do the work, close it, and release it.
Release only after the close succeeded, so no other machine writes while a
connection may still be open.

```ts
import { mkdir, writeFile } from "node:fs/promises";
import { DatabaseSync } from "node:sqlite";
import { Litebackup } from "@litebackup/sdk";

const litebackup = new Litebackup();
const name = "agents/42.sqlite";
const path = "/var/lib/app/agents/42.sqlite";
await mkdir("/var/lib/app/agents", { recursive: true });
await writeFile(path, "", { flag: "a" }); // an empty file becomes a new database, or the server's head replaces it

const { database } = await litebackup.databases.acquire(name, { path });
const db = new DatabaseSync(database.path);
try {
  db.exec("CREATE TABLE IF NOT EXISTS steps (body TEXT)");
  db.prepare("INSERT INTO steps (body) VALUES (?)").run("tests passed");
} finally {
  db.close(); // if closing throws, the database stays acquired
  await litebackup.databases.release(name); // returns once your server has the final version
}
```

```python
import os
import sqlite3

from litebackup import Litebackup

name, path = "agents/42.sqlite", "/var/lib/app/agents/42.sqlite"
os.makedirs(os.path.dirname(path), exist_ok=True)
open(path, "a").close()  # an empty file becomes a new database, or the server's head replaces it

with Litebackup() as litebackup:
    acquired = litebackup.databases.acquire(name, path=path)
    db = sqlite3.connect(acquired.database.path)
    try:
        db.execute("CREATE TABLE IF NOT EXISTS steps (body TEXT)")
        db.execute("INSERT INTO steps (body) VALUES (?)", ("tests passed",))
        db.commit()
    finally:
        db.close()  # if closing raises, the database stays acquired
        litebackup.databases.release(name)  # returns once your server has the final version
```

```go
name, path := "agents/42.sqlite", "/var/lib/app/agents/42.sqlite"
if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
    return err
}
// An empty file becomes a new database, or the server's head replaces it.
file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
if err != nil {
    return err
}
file.Close()

acquired, err := client.Databases.Acquire(ctx, name, &litebackup.AcquireArgs{Path: path})
if err != nil {
    return err
}
db, err := sql.Open("sqlite", acquired.Database.Path)
if err != nil {
    return err
}
_, workErr := db.ExecContext(ctx, "INSERT INTO steps (body) VALUES (?)", "tests passed")
if err := db.Close(); err != nil {
    return errors.Join(workErr, err) // the database stays acquired
}
// Release even when ctx was cancelled; it returns once your server has the final version.
_, err = client.Databases.Release(context.WithoutCancel(ctx), name, nil)
return errors.Join(workErr, err)
```

A pool adds what this leaves out: the lock and the open connection kept for
later calls, a release after it is idle, offload only after a call
that succeeded, a cleanup timeout that holds after cancellation, rollback of
what the work did not commit, and `lease_cleanup_failed` errors whose lease
cleanup says how to recover.

See [pools and leases](sdk-contract.md#pools-and-leases) for concurrency and cleanup rules.

## Supported drivers and frameworks

| Language   | Driver or framework                            | Register a path                                                                                                                                                    | Pool adapter                                                                                             |
| ---------- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------- |
| TypeScript | better-sqlite3                                 | `databasePath(db, { schema? })` from `@litebackup/sdk/better-sqlite3`                                                                                              | `adapter(Database, options?)`                                                                            |
| TypeScript | node:sqlite                                    | `databasePath(db, { schema? })` from `@litebackup/sdk/node-sqlite` (Node 24+, `DatabaseSync.location()`)                                                           | `adapter(options?)`                                                                                      |
| TypeScript | Drizzle (better-sqlite3 or node:sqlite client) | `databasePath(db)` from `@litebackup/sdk/drizzle`                                                                                                                  | the client's adapter                                                                                     |
| Python     | sqlite3                                        | `database_path(connection, schema="main")`                                                                                                                         | `adapter(**connect_options)`                                                                             |
| Python     | aiosqlite (`litebackup[aiosqlite]`)            | `await database_path(connection)`                                                                                                                                  | `adapter(**connect_options)`                                                                             |
| Python     | SQLAlchemy (`litebackup[sqlalchemy]`)          | `database_path(connection \| engine \| url)`, `await async_database_path(async_connection \| async_engine)`; pass a connection for an engine with a custom creator | open your own connections; pass a custom adapter                                                         |
| Python     | Django (`litebackup[django]`)                  | the `litebackup.integrations.django` app                                                                                                                           | not applicable                                                                                           |
| Python     | FastAPI, Starlette, any ASGI                   | `backup_lifespan(*paths)`                                                                                                                                          | not applicable                                                                                           |
| Go         | modernc.org/sqlite, mattn/go-sqlite3           | `DatabasePath(ctx, db)`, or `sqlitedsn.Modernc(dsn)`, `sqlitedsn.Mattn(dsn)` for a DSN                                                                             | `SQLAdapter("sqlite", nil)`, `SQLAdapter("sqlite3", nil)`, with `SQLAdapterArgs{DSN}` for driver options |
| Any        | any other driver                               | the file path you open                                                                                                                                             | write an adapter                                                                                         |

`schema` names an attached database. Every other driver works with the path
it opens: `backups.start("/var/lib/app/main.sqlite")`.

## Write an adapter

For registration, return the absolute path of the file the connection opens,
and refuse in-memory and temporary databases. Prefer the driver's documented
way to ask, such as `PRAGMA database_list`, over parsing its configuration.

For a pool, an adapter has two methods:

- `open(path)` returns a connection to the existing file at `path` and **never
  creates one**: a missing file is an offloaded copy the pool brings back, so
  fail with `not_found` instead, as a `file:` URI with `mode=rw` does.
- `close(connection)` rolls back an unfinished transaction, never commits,
  closes every connection it opened, and **fails when one may still be open**,
  such as a pooled connection still in use. The pool releases a lease only
  after `close` succeeds.

```ts
import type { Adapter } from "@litebackup/sdk";

interface MyConnection {
  inTransaction: boolean;
  rollback(): Promise<void>;
  close(): Promise<void>;
}
declare function openMyDriver(path: string): Promise<MyConnection>;

export const myAdapter: Adapter<MyConnection> = {
  open: (path) => openMyDriver(path),
  close: async (connection) => {
    if (connection.inTransaction) await connection.rollback();
    await connection.close();
  },
};
```

Python adapters implement `litebackup.Adapter` (or `AsyncAdapter` with async
methods), and Go adapters implement `litebackup.Adapter[DB]`.
