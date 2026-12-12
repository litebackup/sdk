# SQLite backups from Rust

The Rust SDK talks to the litebackup client on the same machine, as the other
SDKs do. It needs Rust 1.94 or later and a tokio runtime on Linux or macOS.
Add the crate `litebackup` from crates.io, with the features you need:

```toml
[dependencies]
litebackup = { version = "2.1.0-beta.1", features = ["rusqlite"] }
tokio = { version = "1", features = ["macros", "rt-multi-thread"] }
```

The crate bundles no `litebackup` binary, because the binary is over the
crates.io size limit. The SDK uses the builder's `binary_path`, then
`LITEBACKUP_PATH`, then `litebackup` on `PATH`, then
`~/.local/bin/litebackup`; install it with
`curl -fsSL https://litebackup.com/cli.sh | bash`.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Plain Rust](#plain-rust)
- [Register backups at startup](#register-backups-at-startup)
- [Acquire at startup, drain at shutdown](#acquire-at-startup-drain-at-shutdown)
- [Restore](#restore)
- [Leases with a pool](#leases-with-a-pool)
- [Cancellation](#cancellation)
- [Failovers](#failovers)
- [Tracing](#tracing)
- [Errors](#errors)

<!-- mdformat-toc end -->

## Plain Rust

```rust
use futures_util::TryStreamExt as _;
use litebackup::{Client, StartBackupOptions, VersionsOptions};

#[tokio::main]
async fn main() -> litebackup::Result<()> {
    let client = Client::builder().connect().await?;
    let rule = client.backups().start("/var/lib/app/main.sqlite", StartBackupOptions::default()).await?;
    println!("{} {}", rule.id, rule.name);
    let mut versions = std::pin::pin!(client.databases().versions("main.sqlite", VersionsOptions::default()));
    while let Some(version) = versions.try_next().await? {
        println!("{} {:?}", version.version, version.time);
    }
    client.close();
    Ok(())
}
```

`Client::builder()` takes `api_key`, `session`, `socket_path`,
`binary_path`, `launch`, and `environment`, which the
[SDK reference](sdk-reference.md) describes, and `connect().await` starts the
session's daemon when nothing listens on its socket. A client is cheap to
clone, and clones share its connections. `close()` ends the calls in flight
with `closed`, stops its watches and failover followers, and never stops the
daemon. A client belongs to the process that connected it: in a child made
with `fork`, its calls fail with `invalid_argument`, so connect one there.

`backups().start()` returns the saved rule when the same path was registered
with the same settings, so call it on every start. Different settings for a
saved path fail with `rule_exists`, with the saved rule in `error.rule()`.

Every call is async. Optional settings are options structs built from
`Default` with setters, such as
`AcquireOptions::default().path("data/agents/42.sqlite").lock_timeout(Duration::from_secs(30))`;
the structs are `#[non_exhaustive]`, so a new setting never breaks a caller.
Durations are `std::time::Duration`, times `jiff::Timestamp`, and paths
anything that is `AsRef<Path>`. Results are structs with the wire names as
fields, such as `status.synced_server.version`, except that a duration drops
its unit: `rule.latency` is the wire's `latency_millis`. A field with a fixed
set of values is an enum, such as `status.state == DatabaseState::Synced`;
the enums are `#[non_exhaustive]`, and a value from a newer daemon reads as
`Unrecognized` with the value as sent. Every list reads one page with
`page(PageOptions)`, a `Page` with `items` and `next_cursor`, and streams
every item with `list()`; `databases().versions()` and `events().watch()`
return a `Stream` too:

```rust
use futures_util::TryStreamExt as _;
use litebackup::{EventType, WatchOptions};

let options = WatchOptions::default().after(-1).types([EventType::Released]);
let mut events = std::pin::pin!(client.events().watch(options));
while let Some(event) = events.try_next().await? {
    println!("{} was released", event.name.unwrap_or_default());
}
```

## Register backups at startup

`litebackup::startup::register_backups` starts the backup of each database in
order and returns the saved rules. Call it at every deploy and in each
long-running worker:

```rust
use litebackup::startup::{DatabaseBackup, register_backups};
use litebackup::{Client, StartBackupOptions};

let client = Client::builder().connect().await?;
let backups = [
    DatabaseBackup::new("/var/lib/app/main.sqlite"),
    DatabaseBackup::new("/var/lib/app/queue.sqlite").options(StartBackupOptions::default().name("app/queue.sqlite")),
];
register_backups(&client, &backups).await?;
```

A database file that does not exist yet is created empty, the database
SQLite would create on first connect, when its directory exists. A memory
database or a missing directory is `invalid_argument`, and a path saved with
different settings is `rule_exists`; each error names the database. It never
shuts the daemon down.

## Acquire at startup, drain at shutdown

`startup::start` acquires each `acquire` pair in order, then registers
`StartupOptions::backups`, before the app opens a database. Each acquire
waits up to five minutes for the lock, so a new instance waits out a
predecessor that stopped without a drain. A database neither the server nor
this machine has is created, an empty file at its path. A refused acquire
fails the start with the daemon's error, naming the database, and so does a
database a backup rule on this machine keeps (`invalid_argument`).

`startup::shutdown` drains the session, `session().shutdown()` with its
defaults, when `drain_on_shutdown` is set, and otherwise sends nothing. It
is off by default because a drain stops the session's daemon, which other
processes may share. The crate installs no signal handler: await it after
the server stopped serving and the app closed its databases, and after a
failed `start` too, which keeps the locks it took before the failure.

```rust
use litebackup::startup::{self, StartupOptions};
use litebackup::Client;
use tokio::signal::unix::{SignalKind, signal}; // vocabulary:allow tokio's name

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    let client = Client::builder().connect().await?;
    let options = StartupOptions::default()
        .acquire([("app.sqlite", "/var/lib/app/main.sqlite"), ("jobs.sqlite", "/var/lib/app/jobs.sqlite")])
        .drain_on_shutdown(true);
    let served = serve(&client, &options).await;
    // Runs after a failed start too, so the locks it took are released.
    let drained = startup::shutdown(&client, &options).await;
    client.close();
    served?;
    Ok(drained?)
}

async fn serve(client: &Client, options: &StartupOptions) -> Result<(), Box<dyn std::error::Error>> {
    startup::start(client, options).await?;
    // Open the databases and build the router with them.
    let app = axum::Router::new();
    let listener = tokio::net::TcpListener::bind("0.0.0.0:8080").await?;
    let mut terminate = signal(SignalKind::terminate())?; // vocabulary:allow tokio's name
    axum::serve(listener, app)
        .with_graceful_shutdown(async move {
            tokio::select! {
                _ = tokio::signal::ctrl_c() => {}
                _ = terminate.recv() => {}
            }
        })
        .await?;
    // Close the databases.
    Ok(())
}
```

A drain that names failures is `unavailable`,
`drain incomplete: <name>: <code>: <message>; ...`, as `litebackup drain`
reports it; those databases keep their locks. Under `litebackup run`, which
sets `LITEBACKUP_SESSION` to its own session and drains after the app
exits, a drain here is harmless: run's finds no lock to release and succeeds.
Under `litebackup run --drain-durability bucket`, leave `drain_on_shutdown`
off, so run's drain, which waits for the bucket, is the one that releases.

`AcquireOptions::default().require_existing(true)` refuses a database neither the
server nor this machine has with `not_found` instead of creating it.

## Restore

```rust
use jiff::{SignedDuration, Timestamp};
use litebackup::RestoreOptions;

let hour_ago = Timestamp::now() - SignedDuration::from_hours(1);
let restored = client
    .databases()
    .restore("main.sqlite", "/var/lib/app/main-restored.sqlite", RestoreOptions::default().time(hour_ago))
    .await?;
println!("{}", restored.version);
```

A restore writes a new file and checks it; an existing file is never
replaced and fails with `file_exists`. Set `version` instead of `time` for
an exact version.

## Leases with a pool

A pool keeps databases open between calls. The `rusqlite` feature adds
`litebackup::integrations::rusqlite::RusqliteAdapter`, and the `sqlx` feature
`litebackup::integrations::sqlx::SqlxAdapter`. Both open an existing file
read-write and never create one, so a missing file fails the open.

```rust
use std::time::Duration;

use litebackup::integrations::rusqlite::RusqliteAdapter;
use litebackup::{Client, Durability, LeaseOptions, PoolOptions};

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    let client = Client::builder().connect().await?;
    let pool_options = PoolOptions::default().idle_release(Duration::from_secs(300));
    let pool = client.databases().pool(RusqliteAdapter::default(), pool_options)?;
    let lease_options = LeaseOptions::default()
        .path("data/agents/42.sqlite")
        .durability(Durability::Bucket)
        .offload(true);
    pool.lease("agents/42.sqlite", lease_options, async |db| {
        db.call(|db| {
            let transaction = db.transaction()?;
            transaction.execute_batch("CREATE TABLE IF NOT EXISTS steps (body TEXT)")?;
            transaction.execute("INSERT INTO steps (body) VALUES (?1)", ["tests passed"])?;
            transaction.commit()
        })
        .await
    })
    .await?;
    pool.close().await?;
    client.close();
    Ok(())
}
```

rusqlite blocks while SQLite works, so each `RusqliteConnection` lives on a
thread of its own: `call` sends the closure to that thread and awaits its
result, so the async runtime is never blocked. A closure keeps going to its
end even when the future that awaits it is dropped, and the pool's close
waits for it.
`RusqliteAdapter::default().setup(|db| db.pragma_update(None, "foreign_keys", true))`
runs on each connection after it opens. sqlx is async already, so its lease
work gets the `SqliteConnection` itself:

```rust
use litebackup::integrations::sqlx::SqlxAdapter;
use litebackup::{LeaseOptions, PoolOptions};

let pool = client.databases().pool(SqlxAdapter::default(), PoolOptions::default())?;
pool.lease("agents/42.sqlite", LeaseOptions::default().path("data/agents/42.sqlite"), async |db| {
    sqlx::query("INSERT INTO steps (body) VALUES (?)").bind("tests passed").execute(&mut *db).await
})
.await?;
```

The first lease of a name locks the database for this machine and opens it,
creating an empty file when none is there unless `require_existing(true)`,
so a database nowhere fails with `not_found`.
Later leases reuse the lock and the open connection, after a status read
that fails with `lock_lost` when another machine broke the lock; the call
after that acquires again. `lock_timeout` is how long the first lease waits
while another machine has the write lock; without it the lease fails at once
with `lock_unavailable`. With `durability`, work that returns comes back once
the server, or with `Durability::Bucket` the bucket, has what it committed.
Calls on one name run one at a time. `pool.use_database(name, work)` is for a
database a backup rule on this machine covers.

The pool releases a lease after `idle_release` unused (a minute by default,
`DEFAULT_IDLE_RELEASE`; `Duration::MAX` keeps it), on
`pool.release(name).await`, or on `pool.close().await`. Closing rolls back a
transaction the work left open, never commits it, and closes the database;
the release then syncs a final time, and with `offload` removes the file.
`cleanup_timeout` bounds the close and the release together, 10 minutes by
default (`DEFAULT_CLEANUP_TIMEOUT`), and `on_release_error` hears a close or
release the pool ran on its own that failed. Cleanup runs on the runtime of
the task that called the pool. Work that fails, panics, or is
cancelled counts as unfinished: the lease stays, and its release never
offloads the file. Never call `close()` from inside a lease's work, which it
waits for.

A lease fails with a `LeaseError`:

| Variant                                       | What failed                                                                                                                 | What the pool leaves                                                                                   |
| --------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `LeaseError::Work(error)`                     | The work returned this error                                                                                                | The lease and its local copy                                                                           |
| `LeaseError::Open { error, release_failure }` | The adapter could not open the database                                                                                     | Released without offload; `release_failure` is the release's `lease_cleanup_failed` when it failed too |
| `LeaseError::Litebackup(error)`               | The acquire, the status read (`lock_lost`), the sync or the durability wait, a cancellation (`cancelled`), or the arguments | The lease and its local copy                                                                           |

`LeaseError::code()` is the Litebackup code, or `None` for the work's or the
adapter's own error. A close that fails never releases, because a connection
may still be open. `pool.close()` fails with a `PoolCloseError` whose
`errors` hold one `lease_cleanup_failed` error per database left as it was;
`error.lease_cleanup()` names its `step` (`LeaseCleanupStep::Close` or
`LeaseCleanupStep::Release`), `name`, and `path`:

```rust
if let Err(failed) = pool.close().await {
    for error in &failed.errors {
        if let Some(cleanup) = error.lease_cleanup() {
            eprintln!("{} at {} stays acquired: {error}", cleanup.name, cleanup.path.display());
        }
    }
}
```

A pool is cheap to clone, and clones share it. Dropping the last handle
without `close()` makes a best-effort cleanup on the current tokio runtime:
each connection is closed, and a leased database is released without offload
only after its close succeeded. With no runtime, or when the runtime shuts
down first, the leases stay acquired; release them with
`litebackup release NAME` or `client.databases().release(name, ..)`.

## Cancellation

Dropping any call's future stops its wait; the daemon may still finish the
operation, as an acquire may still lock the database. A lease also takes a
`Cancellation`, as a TypeScript lease takes a signal:

```rust
use litebackup::{Cancellation, LeaseOptions};

let cancellation = Cancellation::new();
let options = LeaseOptions::default().path("data/agents/42.sqlite").cancellation(cancellation.clone());
// cancellation.cancel() from a shutdown signal ends the lease's waits.
```

A cancellation cancelled before the lease starts sends nothing, and the lease fails
with `cancelled`. One cancelled by the time the work returns fails the lease
with `cancelled` even when the work succeeded. Either way, and when the lease
future is dropped, the pool keeps the lease and its release never offloads
the file. A release or a close that started keeps going when its future is
dropped, so its cleanup finishes.

## Failovers

```rust
use std::time::Duration;

use futures_util::StreamExt as _;
use litebackup::{FailoverNotice, FailoverOptions};

let failover = client.failovers().start("/var/lib/app/main.sqlite", FailoverOptions::default()).await?;
if let Some(mut notices) = failover.notices() {
    tokio::spawn(async move {
        while let Some(notice) = notices.next().await {
            match notice {
                FailoverNotice::Role(role) => eprintln!("this machine is now {role}"),
                FailoverNotice::Denied(message) => eprintln!("the daemon denied this file: {message}"),
                FailoverNotice::Error(error) => eprintln!("reading the failover's events failed: {error}"),
                _ => {}
            }
        }
    });
}
loop {
    if failover.is_origin() {
        // your code: write one batch, well under 15 seconds
    }
    tokio::time::sleep(Duration::from_secs(1)).await;
}
```

A task follows the failover from the start. `notices()` hands out, once, an
ordered stream of what it reports: first the role the start answered, then
every role change (`Role::Unknown` included), each refusal of this machine's
file, and each failed read, which the follower tries again. Until
`notices()` is taken, only the latest 1024 notices are kept; after that they
wait in the stream until it is read, and dropping the stream does not stop
following. Dropping the last `Failover` handle stops following, though the
failover keeps running on the daemon. The stream ends after `stop()`, when
the client closes, on `sdk_unsupported` or `daemon_unsupported`, or when
the last handle is dropped.
`role()` is `Role::Origin`, `Role::Replica`, or `Role::Unknown`, and
`is_origin()` is false while it is unknown: while the daemon does not answer,
15 s after the last confirmation even if the follower stalls, and once the
failover stopped or its client closed. A program that writes only while
`is_origin()` holds never writes as a stale origin. `failover.stop().await`
stops the failover and releases its write lock.

A load balancer's health check asks the daemon whether this machine may
take a write now:

```rust
use litebackup::WriterReadyOptions;

let readiness = failover.writer_ready(WriterReadyOptions::default()).await?;
let status = if readiness.ready { 200 } else { 503 };
```

`readiness.reason` says why not, such as `ReadinessReason::NotSynced` or
`ReadinessReason::LeaseShort`. It answers within the timeout, 500 ms unless
set, and is ready only while the lease left after the round trip is more
than `minimum_lease`, 5 s unless set. A daemon that does not answer in time is
not ready with `ReadinessReason::Unavailable` and the error in
`readiness.error`. The call fails only with `invalid_argument`, `not_found`
for a name this machine does not track, or `closed` once the client is
closed.
`databases().writer_ready(name, options)` asks the same of any database.

## Tracing

The `tracing` feature adds spans for connecting (`litebackup.connect`),
leasing (`litebackup.lease`, `litebackup.use_database`), releasing
(`litebackup.release`, `litebackup.pool_close`), and starting a failover
(`litebackup.failover_start`), and events for what the SDK does on its own,
such as a watch's retried long-poll or a pool dropped without `close()`.

## Errors

Every call fails with a `litebackup::Error`, which has `code()`, `message()`,
`status()`, `request_id()`, `field()`, `rule()` for `rule_exists`, and
`lease_cleanup()` for `lease_cleanup_failed`; it displays as the code and
the message. `code()` is a `&litebackup::ErrorCode` to `match`, and a code
the daemon answers with that it does not list is
`ErrorCode::Unrecognized` with the code as sent. `is_code()` checks one
code, comparing the code as sent:

```rust
use litebackup::{AcquireOptions, ErrorCode};

let options = AcquireOptions::default().path("data/agents/42.sqlite");
match client.databases().acquire("agents/42.sqlite", options).await {
    Ok(acquired) => println!("acquired: {}", acquired.decision),
    Err(error) if error.is_code(ErrorCode::LockUnavailable) => {
        eprintln!("another machine writes agents/42.sqlite; try again later");
    }
    Err(error) => return Err(error),
}
```

`databases().try_acquire()` answers `None` instead of failing with
`lock_unavailable`.

[Troubleshooting](sqlite-backup-errors.md) lists what each code means and what
to do.
