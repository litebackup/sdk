# Litebackup for Rust

Use SQLite in production with Rust. Litebackup adds continuous backups,
live read replicas, and automatic failover while your app keeps its SQLite driver.

Rust 1.94 or later and a tokio runtime, on Linux or
macOS.

Add the crate `litebackup` from crates.io, at the version of the
`litebackup` binary:

```toml
[dependencies]
litebackup = "2.1.0-beta.1"
tokio = { version = "1", features = ["macros", "rt-multi-thread"] }
```

```sh
export LITEBACKUP_API_KEY='litebackup_join_...@your-instance.litebackup.cloud'
```

`LITEBACKUP_API_KEY` is the value from **Machines → Add machine**, or an API
key followed by @ and your server address. The crate carries no
`litebackup` command, because the binary is over the crates.io size limit:
install it with `curl -fsSL https://litebackup.com/cli.sh | bash`, or set
`LITEBACKUP_PATH`. The SDK uses the builder's `binary_path`, then
`LITEBACKUP_PATH`, then `litebackup` on `PATH`, then
`~/.local/bin/litebackup`, and nothing is downloaded at runtime.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Back up an app's database](#back-up-an-apps-database)
- [Move a database between machines](#move-a-database-between-machines)
- [Failovers](#failovers)
- [Watch events](#watch-events)
- [Features](#features)
- [Errors](#errors)
- [Minimum Rust version](#minimum-rust-version)
- [Development](#development)

<!-- mdformat-toc end -->

## Back up an app's database

```rust
use litebackup::{Client, StartBackupOptions};

#[tokio::main]
async fn main() -> litebackup::Result<()> {
    let client = Client::builder().connect().await?;
    let rule = client.backups().start("data/app.sqlite", StartBackupOptions::default()).await?;
    println!("{} {}", rule.id, rule.name);
    client.close();
    Ok(())
}
```

`backups().start()` returns the saved rule when the same path was registered
with the same settings, so call it on every start. Different settings for a
saved path fail with `rule_exists`, with the saved rule in `error.rule()`.
`litebackup::startup::register_backups` registers a list of databases at
once, creating a missing file empty.

A change waits at most the rule's backup latency before the daemon sends it
to your server. `StartBackupOptions::default().latency(Duration::from_secs(2))`
sets it for the rule, from 1 ms up to a day; the server's, 10 s unless it sets
another, applies otherwise. `databases().sync(name, SyncOptions::default())`
skips that wait: it backs the database up right away and returns once your
server has it; `SyncOptions::default().durability(Durability::Bucket)` waits
until the bucket has it too.

`litebackup::startup::start` also acquires the databases the app writes, in
order, before it opens them, each waiting up to five minutes for a lock a
stopped predecessor holds; `startup::shutdown`, awaited after the server
stopped and the databases closed, drains the session when
`drain_on_shutdown` is set. The crate installs no signal handler:

```rust
use litebackup::startup::{self, StartupOptions};
use litebackup::Client;
use tokio::signal::unix::{SignalKind, signal}; // vocabulary:allow tokio's name

let options = StartupOptions::default().acquire([("app.sqlite", "data/app.sqlite")]).drain_on_shutdown(true);
let served = serve(&client, &options).await;
// Runs after a failed start too, so the locks it took are released.
let drained = startup::shutdown(&client, &options).await;
served?;
drained?;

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

A drain that leaves databases fails with `unavailable`,
`drain incomplete: <name>: <code>: <message>; ...`. Under `litebackup run`,
which drains after the app exits, the second drain is harmless; under
`litebackup run --drain-durability bucket`, leave `drain_on_shutdown` off, so
run's drain waits for the bucket.

Every call is async on tokio, and dropping a call's future stops waiting for
the daemon, which may still finish the operation. Options are structs built
from `Default` with setters, such as
`AcquireOptions::default().path("data/agents/42.sqlite").lock_timeout(Duration::from_secs(30))`,
so a new setting never breaks a caller. Durations are `std::time::Duration`,
and times `jiff::Timestamp`.

An acquire creates a database neither the server nor this machine has, an
empty file at its path; `AcquireOptions::require_existing(true)`, and a lease's
`require_existing(true)`, refuse it with `not_found` instead.

## Move a database between machines

A pool keeps a database open between calls. A lease locks the database for
this machine, so no other machine writes it, and keeps the lock until the
pool releases it. With the `rusqlite` feature:

```toml
litebackup = { version = "2.1.0-beta.1", features = ["rusqlite"] }
```

```rust
use litebackup::integrations::rusqlite::RusqliteAdapter;
use litebackup::{Client, Durability, LeaseOptions, PoolOptions};

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    let client = Client::builder().connect().await?;
    let pool = client.databases().pool(RusqliteAdapter::default(), PoolOptions::default())?;
    let options = LeaseOptions::default().path("data/agents/42.sqlite").durability(Durability::Server);
    pool.lease("agents/42.sqlite", options, async |db| {
        db.call(|db| {
            db.execute_batch("CREATE TABLE IF NOT EXISTS steps (body TEXT)")?;
            db.execute("INSERT INTO steps (body) VALUES (?1)", ["tests passed"])
        })
        .await
    })
    .await?;
    pool.close().await?;
    client.close();
    Ok(())
}
```

`RusqliteConnection::call` runs the closure on the connection's own thread,
so the async runtime is never blocked. The adapters never commit: SQLite
commits each statement outside a transaction, and a transaction the work
leaves open is rolled back when the pool closes the database. Work that
fails, panics, or is cancelled keeps the lease and never offloads. The pool
releases a lease after a minute unused, on `pool.release(name)`, or on
`pool.close()`; call `close()` before the program exits.
[`examples/axum_tenants.rs`](examples/axum_tenants.rs) serves each tenant's
database from a pool in an axum service.

## Failovers

```rust
use futures_util::StreamExt as _;
use litebackup::{FailoverNotice, FailoverOptions};

let failover = client.failovers().start("/var/lib/app/main.sqlite", FailoverOptions::default()).await?;
if let Some(mut notices) = failover.notices() {
    tokio::spawn(async move {
        while let Some(notice) = notices.next().await {
            if let FailoverNotice::Role(role) = notice {
                eprintln!("this machine is now {role}");
            }
        }
    });
}
if failover.is_origin() {
    // your code: write one batch, well under 15 seconds
}
```

`notices()` is an ordered stream of the follower's notices:
`FailoverNotice::Role`, `FailoverNotice::Denied`, and `FailoverNotice::Error`.
A role comes only from a `role_changed` event's role. The stream ends once
following ends: after `stop()`, the client's close, `sdk_unsupported` or
`daemon_unsupported` from the daemon, or dropping every handle of the
failover, which stops following but leaves the failover running on the
daemon.
`role()` reports `Role::Unknown` 15 s after the daemon last confirmed it,
even if the follower stalls, so `is_origin()` never holds for a stale origin.

A load balancer's health check asks whether this machine may take a write:

```rust
use litebackup::WriterReadyOptions;

let readiness = failover.writer_ready(WriterReadyOptions::default()).await?;
let status = if readiness.ready { 200 } else { 503 };
```

`writer_ready` answers within the timeout, 500 ms unless set, and is ready only
while the lease left after the round trip is more than `minimum_lease`, 5 s unless
set. It fails only with `invalid_argument`, `not_found` for a name this
machine does not track, and `closed` for a closed client. Every other failure,
an unreachable daemon, the timeout, or a daemon error such as `unavailable` or
`client_unsupported`, answers not ready with reason `unavailable` and the error
in `readiness.error`. It never starts the daemon.
`databases().writer_ready(name, options)` asks the same of any database.

## Watch events

```rust
use futures_util::TryStreamExt as _;
use litebackup::{EventType, WatchOptions};

let options = WatchOptions::default().after(-1).types([EventType::RoleChanged]);
let mut events = std::pin::pin!(client.events().watch(options));
while let Some(event) = events.try_next().await? {
    println!("{} {:?}", event.r#type, event.name);
}
```

A list is one style everywhere: `page(PageOptions)` returns a `Page` with
`items` and `next_cursor`, and `list()` streams every item, reading pages as it
goes. An event page always has a `next_cursor`, because the log has no last page:
an empty page means no newer events yet.

## Features

| Feature    | Adds                                                                                                                    |
| ---------- | ----------------------------------------------------------------------------------------------------------------------- |
| `rusqlite` | `integrations::rusqlite::RusqliteAdapter`, a pool adapter whose connections each run on a thread of their own           |
| `sqlx`     | `integrations::sqlx::SqlxAdapter`, a pool adapter whose lease work gets sqlx's `SqliteConnection`                       |
| `tracing`  | Spans for connecting, leasing, releasing, and failovers, and events for what the SDK does on its own, through `tracing` |

No feature is on by default. rusqlite and sqlx share `libsqlite3-sys`, which
links one bundled SQLite.

## Errors

Every failure is a `litebackup::Error` with `code()`, `message()`,
`status()`, `request_id()`, `field()`, and, for `rule_exists`, `rule()`; quote
`request_id()` when reporting a problem. `code()` is a `&litebackup::ErrorCode`
to `match`, and `is_code(ErrorCode::LockUnavailable)` checks one code as the
daemon sent it, so `is_code(ErrorCode::from("future_code"))` matches a code this
SDK does not know yet. A pool's `lease_cleanup_failed` carries a
`LeaseCleanup` from `lease_cleanup()`. `try_acquire` answers `None` instead of
`lock_unavailable`:

```rust
use litebackup::AcquireOptions;

let options = AcquireOptions::default().path("data/agents/42.sqlite");
if client.databases().try_acquire("agents/42.sqlite", options).await?.is_none() {
    eprintln!("another machine writes agents/42.sqlite; try again later");
}
```

## Minimum Rust version

The crate builds with Rust 1.94 and later, edition 2024
(`rust-version = "1.94"`). CI checks 1.94.1 and the current stable release.

## Development

`scripts/test` runs rustfmt, Clippy with each feature alone, with none, and
with all, the tests, and rustdoc in `rust:1.94.1-bookworm` and the current
stable image as the calling user, and, on stable, cargo-deny and a check that
`src/generated/models.rs` is what the generator writes.
`scripts/test --rust 1.94.1` runs one version,
`scripts/test -- cargo test --all-features --test pool` runs a command in the
crate's directory, and
`scripts/test generate` regenerates `src/generated/models.rs` from
`../client-openapi.yaml`. `scripts/check-package` packages the crate and
builds a clean consumer project against it in the 1.94.1 image without
publishing anything. The [Rust guide](../docs/sqlite-rust.md) has the
details, the [SDK reference](../docs/sdk-reference.md) lists every method,
and [the contract](../docs/sdk-contract.md) the behavior the Go, TypeScript,
Python, Ruby, PHP, and Rust SDKs share.
