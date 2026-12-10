# Litebackup SDK reference for TypeScript, Python, Ruby, PHP, Go, and Rust

The six SDKs use the local client's [socket API](../client-openapi.yaml) and
behave the same way; [the SDK contract](sdk-contract.md) is the shared
behavior, checked by the same fixtures in each SDK's tests, and
[the SDK API](sdk-api.md) is the public surface the six SDKs share from
2.0.0. Wire fields are snake_case: TypeScript results use camelCase, Python
keeps the wire names on frozen dataclasses, Ruby keeps them on `Data`
classes, PHP has readonly classes with camelCase properties, Go has structs
with Go names, and Rust has structs with the wire names as fields. A
duration is Go's, Python's, or Rust's duration type and drops its unit, so
the wire's `latency_millis` is `latency` (Go `Latency`); TypeScript, Ruby,
and PHP return a number whose name gives the unit: `latencyMillis`,
`latency_seconds`, and `latencySeconds`. Times
are `Date` in TypeScript, `datetime` in Python, `Time` in Ruby,
`DateTimeImmutable` in PHP, `time.Time` in Go, where an absent optional
time is the zero time, and `jiff::Timestamp` in Rust, where it is `None`.
A field with a fixed set of values, such as a role or a state, is a closed
type with a constant per value, as [the SDK API](sdk-api.md#closed-sets)
lists.

The Ruby gem is on RubyGems (`gem install litebackup`), the Composer
package on Packagist (`composer require litebackup/sdk`), and the Rust crate
on crates.io (`cargo add litebackup`); see the [Ruby](../ruby/README.md),
[PHP](../php/README.md), and [Rust](../rust/README.md) READMEs.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Connect](#connect)
- [Operations](#operations)
- [Confirming a sensitive write](#confirming-a-sensitive-write)
- [Options](#options)
- [Status and errors](#status-and-errors)
- [Writer readiness](#writer-readiness)
- [Failover refusals](#failover-refusals)
- [Release compatibility](#release-compatibility)

<!-- mdformat-toc end -->

## Connect

```ts
import { Litebackup } from "@litebackup/sdk";

const litebackup = new Litebackup({ session: "default" });
```

```python
from litebackup import AsyncLitebackup, Litebackup

with Litebackup(session="default") as litebackup:
    ...


async def main() -> None:
    async with AsyncLitebackup(session="default") as litebackup:
        ...
```

```ruby
require "litebackup"

Litebackup::Client.open(session: "default") do |litebackup|
  # ...
end
```

```php
<?php

use Litebackup\Client;

$litebackup = new Client(session: 'default');
try {
    // your code
} finally {
    $litebackup->close();
}
```

```go
client, err := litebackup.Connect(ctx, &litebackup.ConnectArgs{Session: "default"})
```

Go's `litebackup.Default(ctx)` returns one client the whole process shares,
with the settings from the environment.

```rust
let client = litebackup::Client::builder().session("default").connect().await?;
```

| Option      | TypeScript      | Python         | Ruby            | PHP             | Go                      | Rust            | Meaning                                                                                                                                                                                                            |
| ----------- | --------------- | -------------- | --------------- | --------------- | ----------------------- | --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| API key     | `apiKey`        | `api_key`      | `api_key:`      | `apiKey:`       | `APIKey`                | `api_key()`     | `JOIN_TOKEN@HOST` or `API_KEY@HOST`; the daemon keeps the key it saved unless this holds a different credential, refused with `drain_required` while the client holds write locks; `LITEBACKUP_API_KEY` by default |
| Session     | `session`       | `session`      | `session:`      | `session:`      | `Session`               | `session()`     | `LITEBACKUP_SESSION`, then `default`                                                                                                                                                                               |
| Socket      | `socketPath`    | `socket_path`  | `socket_path:`  | `socketPath:`   | `SocketPath`            | `socket_path()` | Connect to this socket and never start a daemon                                                                                                                                                                    |
| Binary      | `binaryPath`    | `binary_path`  | `binary_path:`  | `binaryPath:`   | `BinaryPath`            | `binary_path()` | The `litebackup` binary that starts the daemon                                                                                                                                                                     |
| Launch      | `launch: false` | `launch=False` | `launch: false` | `launch: false` | not applicable          | `launch(false)` | Never start the daemon                                                                                                                                                                                             |
| Environment | `environment`   | `environment`  | `environment:`  | `environment:`  | the process environment | `environment()` | Used to resolve sessions and start the daemon                                                                                                                                                                      |

TypeScript, Python, Ruby, PHP, and Go clients connect on first use; Rust's
`connect().await` checks at startup. Connecting starts the session's daemon
with `litebackup launch` when nothing listens on its socket. The binary is the explicit one,
then `LITEBACKUP_PATH`, then the one the npm package, wheel, or platform gem
bundles, then `litebackup` on `PATH`, then `~/.local/bin/litebackup`. Go,
PHP, and Rust bundle none.

Connecting fails with `daemon_unsupported` when the daemon is older than
2.0.0. Litebackup 2.0.0 does not work with 1.x daemons and does not upgrade
data written by 1.x, so a 1.x installation starts fresh. From 2.0.0 on,
upgrade the server first, then each machine's daemon, then the SDK;
existing installations upgrade in place and keep their state directories
and bucket prefixes.
`close()` closes connections and stops watches; it never stops the daemon,
its failovers, or its acquired databases.

Go callers pass a context and a pointer to the operation's `Args` struct, or
`nil` for defaults. Rust callers pass an options struct built from `Default`
with setters, such as `AcquireOptions::default().lock_timeout(..)`; the
structs are `#[non_exhaustive]`, so fields cannot be set in a struct literal.
TypeScript durations are milliseconds or strings such as `"5s"` and `"2m"`,
Python durations are seconds or a `timedelta`, Ruby durations are seconds as a
`Numeric` (an `ActiveSupport::Duration` such as `5.minutes` is one), PHP
durations are seconds as an `int` or a `float`, Go uses `time.Duration`, and
Rust `std::time::Duration`. Relative paths resolve against the working
directory; TypeScript also takes `file:` URLs, Python any `os.PathLike`, Ruby
a `Pathname` or anything with `to_path`, PHP an `SplFileInfo` or any
`Stringable`, and Rust anything that is `AsRef<Path>`. PHP takes options as
named arguments.

Every listing has two calls. `list()` (and `versions()`, `events.watch()`)
reads every page as it goes: an `iter.Seq2[T, error]` in Go, an
`AsyncIterable` in TypeScript, an iterator in Python (an async iterator on
the async client), an `Enumerator` in Ruby when no block is given, a
`Generator` in PHP, and a `Stream` in Rust. `page()` (and
`versionsPage()`, `events.page()`) reads one page: a `Page` with `items` and
`nextCursor` (`next_cursor` in Python, Ruby, and Rust, `NextCursor` in Go),
none on the last page, to pass back as `cursor`. An event page always has
one, because the log has no last page.

## Operations

| TypeScript `litebackup.`                                         | Python `litebackup.`                                              | Ruby `litebackup.`                                              | PHP `$litebackup->`                                               | Go `client.`                                         | Rust `client.`                                                               | Returns when / result                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| ---------------------------------------------------------------- | ----------------------------------------------------------------- | --------------------------------------------------------------- | ----------------------------------------------------------------- | ---------------------------------------------------- | ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `backups.start(path, options?)`                                  | `backups.start(path, ...)`                                        | `backups.start(path, ...)`                                      | `backups->start(path, ...)`                                       | `Backups.Start(ctx, path, args)`                     | `backups().start(path, options)`                                             | The rule is saved. Idempotent; other settings fail with `rule_exists`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `backups.stop(name)`                                             | `backups.stop(name)`                                              | `backups.stop(name)`                                            | `backups->stop(name)`                                             | `Backups.Stop(ctx, name)`                            | `backups().stop(name)`                                                       | A single-file backup stopped                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `backups.list()` / `page()` / `stopRule(id)`                     | `backups.list()` / `page()` / `stop_rule(id)`                     | `backups.list` / `page` / `stop_rule(id)`                       | `backups->list()` / `page()` / `stopRule(id)`                     | `Backups.List(ctx)` / `Page` / `StopRule(ctx, id)`   | `backups().list()` / `page(options)` / `stop_rule(id)`                       | Saved rules, one at a time or a page; a whole rule stopped                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `backups.once(path, options?)`                                   | `backups.once(path, ...)`                                         | `backups.once(path, ...)`                                       | `backups->once(path, ...)`                                        | `Backups.Once(ctx, path, args)`                      | `backups().once(path, options)`                                              | A foreground job is acknowledged at its `durability`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `replicas.start(name, path?, options?)`                          | `replicas.start(name, path, ...)`                                 | `replicas.start(name, path, ...)`                               | `replicas->start(name, path, ...)`                                | `Replicas.Start(ctx, name, path, args)`              | `replicas().start(name, options)`, the path in `StartReplicaOptions::path()` | The first local version is available                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `replicas.startPrefix(prefix, directory, options?)`              | `replicas.start_prefix(prefix, directory, ...)`                   | `replicas.start_prefix(prefix, directory, ...)`                 | `replicas->startPrefix(prefix, directory, ...)`                   | `Replicas.StartPrefix(ctx, prefix, directory, args)` | `replicas().start_prefix(prefix, directory, options)`                        | The namespace is registered; files download in the background                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `replicas.list()`, `stop(name)`, `stopPrefix(prefix, directory)` | `replicas.list()`, `stop(name)`, `stop_prefix(prefix, directory)` | `replicas.list`, `stop(name)`, `stop_prefix(prefix, directory)` | `replicas->list()`, `stop(name)`, `stopPrefix(prefix, directory)` | `Replicas.List`, `Stop`, `StopPrefix`                | `replicas().list()`, `stop(name)`, `stop_prefix(prefix, directory)`          | Prefix replicas and replicas, every page read; files stay when stopped                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `databases.restore(name, path, { version?, time?, umask? })`     | `databases.restore(name, path, version=, time=, umask=)`          | `databases.restore(name, path, version:, time:, umask:)`        | `databases->restore(name, path, version:, time:, umask:)`         | `Databases.Restore(ctx, name, path, args)`           | `databases().restore(name, path, options)`                                   | A new file is written and checked; an existing file is never replaced. It gets 0666 less `umask`, this process's umask when omitted                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `databases.revert(name, { version?, time? })`                    | `databases.revert(name, version=, time=)`                         | `databases.revert(name, version:, time:)`                       | `databases->revert(name, version:, time:)`                        | `Databases.Revert(ctx, name, args)`                  | `databases().revert(name, options)`                                          | To roll back: the content of `version`, or of the newest version at or before `time`, is a new head, one past the current head, and every later version stays restorable. Only on the machine that writes the database, with its file closed (`still_open` otherwise); a replica or a failover standby is `invalid_argument`, and a file holding writes the server lacks is `conflict`, left untouched. The daemon takes the write lock when it does not hold it and gives it back once the new head is synced; when that sync fails for any reason but a lost lock or a refused file, which are final, it keeps the lock and syncs again on its own, so release an acquired database afterwards; writes an app makes meanwhile sync before a lock it took goes back, and a file still open keeps it (`still_open`, or `changed` when it changes during every sync) |
| `databases.versions(name, options?)`                             | `databases.versions(name, ...)`                                   | `databases.versions(name, ...)`                                 | `databases->versions(name, ...)`                                  | `Databases.Versions(ctx, name, args)`                | `databases().versions(name, options)`                                        | Restorable versions, oldest first, from `cursor` and up to `limit` in total                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `databases.versionsPage(name, options?)`                         | `databases.versions_page(name, ...)`                              | `databases.versions_page(name, ...)`                            | `databases->versionsPage(name, ...)`                              | `Databases.VersionsPage(ctx, name, args)`            | `databases().versions_page(name, options)`                                   | One page of them; pass its next cursor as `cursor` to continue                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `databases.acquire(name, options?)`                              | `databases.acquire(name, ...)`                                    | `databases.acquire(name, ...)`                                  | `databases->acquire(name, ...)`                                   | `Databases.Acquire(ctx, name, args)`                 | `databases().acquire(name, options)`                                         | The write lock is held and the local file is the head                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `databases.tryAcquire(name, options?)`                           | `databases.try_acquire(name, ...)`                                | `databases.try_acquire(name, ...)`                              | `databases->tryAcquire(name, ...)`                                | `Databases.TryAcquire(ctx, name, args)`              | `databases().try_acquire(name, options)`                                     | As `acquire`, but none (`null`, `None`, `nil`; Go's bool is `false`) instead of `lock_unavailable` when another machine holds the lock                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `databases.release(name, options?)`                              | `databases.release(name, ...)`                                    | `databases.release(name, ...)`                                  | `databases->release(name, ...)`                                   | `Databases.Release(ctx, name, args)`                 | `databases().release(name, options)`                                         | The final sync reached `durability` and the lock is released; a write an app makes during the final upload syncs again before the lock goes back, and a file open again keeps it (`still_open`, or `changed` when it changes during every sync); a copy without its lock, as after a drain, whose file holds writes the server lacks is `changed`: acquire it again, then release it                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `databases.pool(options)`                                        | `databases.pool(adapter, ...)`                                    | `databases.pool(adapter, ...)`                                  | `databases->pool(adapter, ...)`                                   | `NewPool(client, args)`                              | `databases().pool(adapter, options)`                                         | A pool that keeps databases open: `use` for a backup rule's database, `lease` for one that moves between machines; see below                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `databases.offload(name, { durability? })`                       | `databases.offload(name, durability=)`                            | `databases.offload(name, durability:)`                          | `databases->offload(name, durability:)`                           | `Databases.Offload(ctx, name, args)`                 | `databases().offload(name, options)`                                         | A released file is removed once the server holds its last version, or once the bucket holds it with `bucket` durability                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `databases.writer(name)`                                         | `databases.writer(name)`                                          | `databases.writer(name)`                                        | `databases->writer(name)`                                         | `Databases.Writer(ctx, name)`                        | `databases().writer(name)`                                                   | The writer's machine and lease                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| `databases.writerReady(name, options?)`                          | `databases.writer_ready(name, ...)`                               | `databases.writer_ready(name, ...)`                             | `databases->writerReady(name, ...)`                               | `Databases.WriterReady(ctx, name, args)`             | `databases().writer_ready(name, options)`                                    | Whether this machine may take a write now; see [writer readiness](#writer-readiness)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `databases.get(name)`                                            | `databases.get(name)`                                             | `databases.get(name)`                                           | `databases->get(name)`                                            | `Databases.Get(ctx, name)`                           | `databases().get(name)`                                                      | One database's status                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| `databases.sync(name, options?)`                                 | `databases.sync(name, ...)`                                       | `databases.sync(name, ...)`                                     | `databases->sync(name, ...)`                                      | `Databases.Sync(ctx, name, args)`                    | `databases().sync(name, options)`                                            | The server acknowledged a capture of the file taken after the call, whatever the backup latency, and with `bucket` durability the bucket holds it too. The result includes its server version and state digest                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `databases.list()` / `page()`                                    | `databases.list()` / `page()`                                     | `databases.list` / `page`                                       | `databases->list()` / `page()`                                    | `Databases.List(ctx)` / `Page`                       | `databases().list()` / `page(options)`                                       | Every database on this machine, one at a time, or a page (pass its next cursor as `cursor` to continue)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `failovers.start(path, options?)`                                | `failovers.start(path, ...)`                                      | `failovers.start(path, ...)`                                    | `failovers->start(path, ...)`                                     | `Failovers.Start(ctx, path, args)`                   | `failovers().start(path, options)`                                           | This machine is the origin or holds a replica                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `events.watch(options?)`                                         | `events.watch(...)`                                               | `events.watch(...)`                                             | `events->watch(...)`                                              | `Events.Watch(ctx, args)`                            | `events().watch(options)`                                                    | Events as they happen, only the `types` and `name` asked for; failed long-polls are retried, and `cursor_expired` ends the watch                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `events.page(options?)`                                          | `events.page(...)`                                                | `events.page(...)`                                              | `events->page(...)`                                               | `Events.Page(ctx, args)`                             | `events().page(options)`                                                     | One page of events, after an event ID (`after`) or after a page (`cursor`, its next cursor)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `session.summary(options?)`                                      | `session.summary()`                                               | `session.summary`                                               | `session->summary()`                                              | `Session.Summary(ctx)`                               | `session().summary()`                                                        | Total databases and counts for every public state, including zeros                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `session.status(options?)`                                       | `session.status(...)`                                             | `session.status(...)`                                           | `session->status(...)`                                            | `Session.Status(ctx, args)`                          | `session().status(options)`                                                  | The session, its server, and a page of databases                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `session.shutdown(options?)`                                     | `session.shutdown(...)`                                           | `session.shutdown(...)`                                         | `session->shutdown(...)`                                          | `Session.Shutdown(ctx, args)`                        | `session().shutdown(options)`                                                | Every database final-synced and released, and the daemon stopped; each one that could not be is in `failures`, as is an acquired copy whose file holds writes the server lacks or is open again (`changed`, `still_open`) unless `durability` is `none`, and the daemon then runs on                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |

Every TypeScript operation takes `signal`, and Go takes `ctx`. Cancelling
stops the local wait only: the daemon may still finish the operation, and the
error is `cancelled`. In Rust, dropping a call's future stops its wait, and a
pool lease also takes a `litebackup::Cancellation` in
`LeaseOptions::cancellation`, which fails it with `cancelled` as a TypeScript
signal does; a dropped lease future counts as unfinished and never offloads.
In async Python, cancelling the task raises `asyncio.CancelledError` as usual.
Ruby has no async client and no cancellation; a pool lease block left with
`break` or `return`, like one that raises, counts as unfinished and never
offloads. PHP has no async client and no cancellation either; a lease call
that `exit` or a fatal error ends counts as unfinished, and a shutdown
function releases it without offload. Calls with a `timeout` wait that long
plus 30 seconds for the daemon's answer; others wait until it answers. A
foreground backup (`backups.once`, Go `Backups.Once`) with a `timeout` that
runs 30 seconds past it is stopped (SIGTERM, then SIGKILL 15 seconds later)
and fails with `timeout`.

## Confirming a sensitive write

Commit the SQLite transaction, await sync on the database's writer, then report
success. Sync ignores the backup latency: it backs the database up right away
and returns once the server has it. In this example, the SQLite connection uses autocommit and
`payments.operation_id` has a unique constraint. The insert commits when
`run` returns.

```ts
import type { DatabaseSync } from "node:sqlite";
import type { Litebackup } from "@litebackup/sdk";

export async function savePayment(db: DatabaseSync, litebackup: Litebackup, operationId: string) {
  db.prepare("INSERT INTO payments (operation_id) VALUES (?) ON CONFLICT(operation_id) DO NOTHING")
    .run(operationId);
  const { syncedServer } = await litebackup.databases.sync("payments.db");
  return { version: syncedServer.version, digest: syncedServer.stateDigest };
}
```

Once the wait succeeds, that version can be restored if the application host
fails and the Litebackup server and its storage survive. A timeout leaves
remote durability unknown. The app can repeat the wait. If the end user may
retry the write itself, record a stable operation ID under a unique constraint
in the same SQLite transaction and reuse it on retry.

## Options

| Backup TS                | Python                     | Ruby                        | PHP                       | Go                       | Rust                              | Meaning                                                                                                                                                                                                                                            |
| ------------------------ | -------------------------- | --------------------------- | ------------------------- | ------------------------ | --------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`                   | `name`                     | `name:`                     | `name:`                   | `Name`                   | `name()`                          | Exact remote name of a single file                                                                                                                                                                                                                 |
| `prefix`                 | `prefix`                   | `prefix:`                   | `prefix:`                 | `Prefix`                 | `prefix()`                        | Prefix before each relative path                                                                                                                                                                                                                   |
| `exclude`                | `exclude`                  | `exclude:`                  | `exclude:`                | `Exclude`                | `exclude()`                       | Continuous rules skip files and directory trees matching any listed pattern. Relative patterns start at the fixed directory of the source.                                                                                                         |
| `maximumLocalDatabases`  | `maximum_local_databases`  | `maximum_local_databases:`  | `maximumLocalDatabases:`  | `MaximumLocalDatabases`  | `maximum_local_databases()`       | Continuous rules: offload idle files past this count once `offloadDurability` holds them                                                                                                                                                           |
| `offloadDurability`      | `offload_durability`       | `offload_durability:`       | `offloadDurability:`      | `OffloadDurability`      | `offload_durability()`            | Continuous rules: what `maximumLocalDatabases` waits for, `server` (default: the server holds the last version) or `bucket` (the bucket holds it too)                                                                                               |
| `offloadRollbackJournal` | `offload_rollback_journal` | `offload_rollback_journal:` | `offloadRollbackJournal:` | `OffloadRollbackJournal` | `offload_rollback_journal(true)`  | Continuous rules: `maximumLocalDatabases` offloads rollback-journal databases too; set it only when nothing keeps them open while idle                                                                                                             |
| `latency`                | `latency`                  | `latency:`                  | `latency:`                | `Latency`                | `latency()`                       | Continuous rules: the rule's backup latency, from 1 ms up to a day; the server's when omitted or 0. The rule returns it as `latencyMillis` (`latency`, Ruby `latency_seconds`, PHP `latencySeconds`, Go `Latency`), none when it uses the server's |
| `durability`             | `durability`               | `durability:`               | `durability:`             | `Durability`             | `BackupOnceOptions::durability()` | `backups.once`: the `Durability` `server` (default) or `bucket`                                                                                                                                                                                     |
| `timeout`                | `timeout`                  | `timeout:`                  | `timeout:`                | `Timeout`                | `BackupOnceOptions::timeout()`    | `backups.once`: bounds the job                                                                                                                                                                                                                     |

| Acquire TS                            | Python                                | Ruby                                                | PHP                                    | Go                                   | Rust                                    | Meaning                                                                                                                                                                                 |
| ------------------------------------- | ------------------------------------- | --------------------------------------------------- | -------------------------------------- | ------------------------------------ | --------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `path`                                | `path`                                | `path:`                                             | `path:`                                | `Path`                               | `path()`                                | Local file; the known path when omitted                                                                                                                                                 |
| `maintenance`                         | `maintenance`                         | `maintenance:`                                      | `maintenance:`                         | `Maintenance`                        | `maintenance(true)`                     | Checkpoint and VACUUM past the freelist threshold on release                                                                                                                            |
| `offloadOnRelease: true`              | `offload_on_release=True`             | `offload_on_release: true`                          | `offloadOnRelease: true`               | `OffloadOnRelease: true`             | `offload_on_release(true)`              | Offload after release once `offloadDurability` holds it                                                                                                                                 |
| `offloadDurability: Durability.bucket` | `offload_durability=Durability.BUCKET` | `offload_durability: Litebackup::Durability::BUCKET` | `offloadDurability: Durability::Bucket` | `OffloadDurability: DurabilityBucket` | `offload_durability(Durability::Bucket)` | What that offload waits for: `server` (default) once the server holds the released version, `bucket` once the bucket holds it too                                                        |
| `machineLabel`                        | `machine_label`                       | `machine_label:`                                    | `machineLabel:`                        | `MachineLabel`                       | `machine_label()`                       | What other machines see as the writer                                                                                                                                                   |
| `timeout`                             | `timeout`                             | `timeout:`                                          | `timeout:`                             | `Timeout`                            | `timeout()`                             | Bounds downloading the head                                                                                                                                                             |
| `lockTimeout`                         | `lock_timeout`                        | `lock_timeout:`                                     | `lockTimeout:`                         | `LockTimeout`                        | `lock_timeout()`                        | How long to wait while another machine holds the write lock, trying again until it is released; 0 fails at once with `lock_unavailable`. The call may take `timeout` plus `lockTimeout` |
| `umask`                               | `umask`                               | `umask:`                                            | `umask:`                               | `Umask`                              | `umask()`                               | File mode creation mask: a file the acquire creates gets 0666 less it; this process's umask when omitted. A copy the head replaces keeps its bits                                       |
| `discardLocal`                        | `discard_local`                       | `discard_local:`                                    | `discardLocal:`                        | `DiscardLocal`                       | `discard_local(true)`                   | Replace a local file that diverged from the head with the head, discarding its writes the head lacks; without it such a file is refused with `conflict` and left untouched              |
| `requireExisting: true`               | `require_existing=True`               | `require_existing: true`                            | `requireExisting: true`                | `RequireExisting: true`              | `require_existing(true)`                | Refuse a database neither the server nor this machine has with `not_found`; without it the acquire creates it, an empty file at `path`                                                  |

Every backed-up database has a backup latency: how long a change may wait
before the daemon sends it to the server. The daemon sends at most one version
per database per latency period. At 10 s, a busy database makes about six
versions a minute, and a quiet one makes a version 10 s after its first write.
The server sets the default (10 s); a backup rule can set its own, from 1 ms up
to a day. `sync()` ignores latency: it backs the database up right away and
returns once the server has it. Durations are written as each SDK writes them
elsewhere: milliseconds or a string such as `"250ms"` in TypeScript, seconds or
a `timedelta` in Python, seconds in Ruby and PHP, and a `Duration` in Go and
Rust.

Release takes `durability` (`server` or `bucket`), `offload`, and `timeout`, which
bounds waiting for every connection to close and for `durability`. With `offload`
the file is removed once `durability` holds the released version: with `server`,
the default, right after the release; a later offload pass removes a copy
that is not durable as asked yet. Close all SQLite
connections first, or release fails with `still_open`.

A pool takes an `adapter`, which opens existing files only and never creates
one (TypeScript's `databases.pool(options)` takes it as `options.adapter` and
Go's `NewPool` as `PoolArgs.Adapter`; the other SDKs take it first),
`idleClose` (close a rule's database after this long unused; never by
default, 2 minutes under a rule with `maximumLocalDatabases` so it can be
offloaded), `idleRelease` (release a lease after this long unused; a minute by
default, 0 or a negative Go value to keep it, `Duration::MAX` in Rust),
`cleanupTimeout` / `cleanup_timeout` / `CleanupTimeout` (one bound on
closing and releasing a lease together, 10 minutes by default),
`machineLabel`, and `onReleaseError` for releases the pool runs on its own.
PHP has no threads, so its idle close and idle release run at the start of
each pool call and in `close()`; the [PHP guide](sqlite-php.md#leases-with-a-pool)
has the details. Rust's pool takes an `Adapter` and `PoolOptions`, and the
`rusqlite` and `sqlx` features add adapters; the
[Rust guide](sqlite-rust.md#leases-with-a-pool) has the details.

`use(name, work)` runs work with a backup rule's database: the pool opens it
once and keeps it open, brings an offloaded copy back first, and refuses a
name no rule on this machine covers. `lease(name, options, work)` runs work
with a database that moves between machines, one call at a time: the first
call acquires the write lock, later calls reuse it and the open handle, and
the pool releases it after `idleRelease` (a minute unused by default), on
`release(name)`, or on `close()`, never because another machine waits. PHP's
is `lease(name, work, path: ...)`, with the work second and the options as
named arguments. Rust's is `lease(name, LeaseOptions, async |connection| ..)`,
and its `use` is `use_database(name, work)`, because `use` is a Rust keyword. Lease
options are `path` (an empty file is created there when nothing is, unless
`requireExisting`, which passes `requireExisting` to the acquire too),
`durability` (the call returns once the server or the
bucket holds what the work committed; the release that ends the lease waits
for it too, the server by default), `offload` (remove the file when the lease
ends, unless the last call failed), `lockTimeout`, `timeout`, which bounds
downloading the head, and `maintenance`. A lost lock ends the running call with `lock_lost`. See
[integrations](sqlite-integrations.md) for adapters.

Options equal to the daemon's defaults are not sent, so the SDKs send identical
requests. Replica options are `writeProtection` (`lock`, `detect`, or
`none`) and `timeout` for the first download.

## Status and errors

`DatabaseStatus` has `role` (`origin` or `replica`), `state`, the versions the
server and bucket hold (`syncedServer`, with the `time` the server took it,
and `syncedBucket`, with the time it was `archived`), `localChanged`,
`acquired`, and diagnostics such as `error`. States are `pending`, `syncing`,
`retrying`, `synced`, `waiting`, `offloading`, `offloaded`, `stopped`,
`conflicted`, and `error`. A backup or failover origin is `pending` while its
changes await a worker or it holds no write lock, as after a start or a drain,
until a sync takes it. A `retrying` origin's `error` says why and `nextRetry`
when the next attempt runs. A backup or failover origin is `synced` while the
server holds every change seen, and `syncing` while a worker processes its
next change; an acquired database is `syncing` until it is released, then
`synced`. `offloading` means removal or its recovery is unfinished; the local
file is not claimed present. Status remains available for every database while
an offload runs or awaits recovery. `offloaded` means removal is complete. A
rule pool acquires either state before opening its file, finishing recovery
and bringing the copy back as needed. Five states have a timestamp of the same
name: `syncing`, when the first change the server lacks was seen; `retrying`,
when the current run of failed syncs began; `pending`, when the origin was
left without its write lock; `synced`, when the newest sync landed; and
`offloaded`, when the local file was removed. The `syncing` timestamp is not
when the `syncing` state began: an acquired database can be `syncing` without
it. It is absent when the server has every change seen, and may be earlier
than the real first change, never later. `released` is when this machine last
released the database.

Every failure is one error type with `code`, an `ErrorCode`; `message`;
`status`, the HTTP status, or 0 for errors the SDK raised; `requestId`, to
quote when reporting a problem; `field`, the request field at fault; the
cause; `rule`, the saved `BackupRule` a `rule_exists` answer carries; and
the lease cleanup of a `lease_cleanup_failed` error. It is
`LitebackupError` in TypeScript and Python, `Litebackup::Error` in Ruby,
whose `message` is the message alone, `Litebackup\LitebackupException` in
PHP, whose code is `$error->errorCode` and `$error->reportedCode` because
`getCode()` is PHP's integer, `*litebackup.Error` in Go, and
`litebackup::Error` in Rust, whose fields are the methods `code()`,
`message()`, `status()`, `request_id()`, `field()`, `rule()`, and
`lease_cleanup()`. A code this SDK does not know is kept as sent in Go,
TypeScript, Python, and Ruby, is `ErrorCode::Unrecognized` with the code
as sent in Rust, and is `ErrorCode::Unknown` in PHP, whose `reportedCode`
keeps the code as sent.

Check a code with the SDK's code check, which also matches a code it does
not know by its string:

| SDK        | Code check                                               |
| ---------- | -------------------------------------------------------- |
| TypeScript | `isCode(error, ErrorCode.lockUnavailable)`               |
| Python     | `error.is_code(ErrorCode.LOCK_UNAVAILABLE)`              |
| Ruby       | `error.code?(Litebackup::ErrorCode::LOCK_UNAVAILABLE)`   |
| PHP        | `$error->isCode(ErrorCode::LockUnavailable)`             |
| Go         | `litebackup.IsCode(err, litebackup.CodeLockUnavailable)` |
| Rust       | `error.is_code(ErrorCode::LockUnavailable)`              |

TypeScript's `isCode` is a type guard, so the `catch` block needs no cast.
Go's `IsCode` finds the first `*litebackup.Error` in a wrapped chain, and
`errors.As(err, &e)`, with `var e *litebackup.Error`, gives the whole
error.

```ts
import { ErrorCode, Litebackup, isCode } from "@litebackup/sdk";

const litebackup = new Litebackup();

try {
  await litebackup.databases.acquire("agents/42.sqlite", { path: "/var/lib/app/42.sqlite" });
} catch (error) {
  if (isCode(error, ErrorCode.lockUnavailable)) {
    console.error("Agent already running; retry later");
  } else {
    throw error;
  }
}
```

| Code                                                                                                       | Raised by     | Meaning                                                                                                                                                                                                                                                                                                                                               |
| ---------------------------------------------------------------------------------------------------------- | ------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `invalid_argument`                                                                                         | SDK or daemon | An argument failed validation; the SDK sends nothing                                                                                                                                                                                                                                                                                                  |
| `binary_not_found`                                                                                         | SDK           | No `litebackup` binary, or `LITEBACKUP_PATH` or the binary path option names no file; the message has the install command                                                                                                                                                                                                                             |
| `launch_failed`                                                                                            | SDK           | `litebackup launch` failed                                                                                                                                                                                                                                                                                                                            |
| `drain_required`                                                                                           | SDK           | `litebackup launch` refused another credential while the client holds write locks; shut down with the current one first                                                                                                                                                                                                                               |
| `connection_failed`                                                                                        | SDK           | The socket refused or dropped the connection                                                                                                                                                                                                                                                                                                          |
| `daemon_unsupported`                                                                                       | SDK           | The daemon is older than 2.0.0                                                                                                                                                                                                                                                                                                                        |
| `cancelled`                                                                                                | SDK           | The caller cancelled; the daemon may still finish                                                                                                                                                                                                                                                                                                     |
| `timeout`                                                                                                  | SDK or daemon | The operation's timeout ran out                                                                                                                                                                                                                                                                                                                       |
| `closed`                                                                                                   | SDK           | The client was closed                                                                                                                                                                                                                                                                                                                                 |
| `invalid_response`                                                                                         | SDK           | The daemon's answer could not be decoded                                                                                                                                                                                                                                                                                                              |
| `lease_cleanup_failed`                                                                                     | SDK           | A pool could not close or release a leased database; the error's lease cleanup (`leaseCleanup`, `lease_cleanup`, Go `LeaseCleanup`) gives the `step`, `close` (not released, still acquired) or `release`                                                                                                                                             |
| `sdk_unsupported`                                                                                          | daemon        | This SDK is older than the daemon accepts                                                                                                                                                                                                                                                                                                             |
| `cursor_expired`                                                                                           | daemon        | An events cursor is older than the oldest event kept (status 410); a watch ends with it, a failover resumes at the log's end                                                                                                                                                                                                                          |
| `changed`                                                                                                  | daemon        | The local file changed under an offload or an acquire (status 409): written after its last sync, never synced, or written again while an acquire put the head in its place; acquire it so the write syncs, or retry once the app stops writing                                                                                                        |
| `not_durable`                                                                                              | daemon        | A sync could not confirm a fresh writer capture (409). An offload refused because the chosen durability does not hold the synced version yet (status 409): the server does not, or with `bucket` durability the bucket does not; retry once it does, or release with `offload` and the same `durability`, which removes the file on a later pass       |
| `conflict`                                                                                                 | daemon        | The local file differs from the server head and continues no head this machine synced, and was left untouched (status 409): a sync, an acquire, a revert, or a failover refused it, and the message names the file; acquire with `discardLocal` to replace it with the head, restore the head to another path, or back the file up under another name |
| `lock_lost`                                                                                                | daemon        | This copy's write lock was lost, taken by another machine or broken by an admin, so it is kept as conflicted with its file as it was and never synced again on its own, even when nobody wrote (status 409); an acquire resumes it while the head is still the version it last synced                                                                 |
| `file_exists`, `rule_exists`, `rule_database`, `lock_unavailable`, `not_found`, `still_open`, `busy`       | daemon        | See [troubleshooting](sqlite-backup-errors.md)                                                                                                                                                                                                                                                                                                        |
| `client_unsupported`                                                                                       | daemon        | The server needs a newer litebackup client on this machine (status 426)                                                                                                                                                                                                                                                                               |
| `not_configured`, `wrong_server`, `unauthenticated`, `forbidden`, `plan_limit`, `integrity`, `unavailable` | daemon        | The server refused or could not be reached; the message says why (status 503); `unavailable` also answers a sync or an acquire while the daemon releases its locks before it stops                                                                                                                                                                    |

Only event watches and failovers retry, with backoff from 250 ms to 10 s.
Acquire, release, start, stop, restore, revert, shutdown, and launch are
never retried. A watch ends with `cursor_expired` when its cursor is older than the
oldest event the daemon keeps; start again from a new cursor, such as `-1` for
the log's end. A failover reports it, resumes at the log's end, and re-reads
its role, so a role change it missed is still reported.

A failover's role callback (Go `OnRoleChange`, `on_role_change`, or
`onRoleChange`) gets a `Role` and hears the role the start answered once, then
every change. TypeScript calls it on the next turn of the event loop; in Go,
sync Python, and Ruby it may run before the start returns, so use its role
argument. A callback that throws does not stop the failover: the error
callback (Go `OnError`, `on_error`, or `onError`) hears what it threw,
whatever its type (a PHP `Throwable`), as it hears a failed read. Rust has no
callbacks: `failover.notices()` hands out, once, an ordered stream whose
items are `FailoverNotice::Role`, `FailoverNotice::Denied`, and
`FailoverNotice::Error`, starting with the role the start answered; until it
is taken only the latest 1024 notices are kept, and it ends after `stop()`,
a client close, `sdk_unsupported`, `daemon_unsupported`, or the drop of the
last `Failover` handle, which stops following while the failover keeps
running on the daemon. `role()` reports `Role::Unknown` 15 s after the last
confirmation even if the follower stalls. PHP follows a failover only inside
`$failover->follow(seconds)`, which runs the callbacks in the calling process;
outside it nothing confirms the role, so `role()` turns `unknown` 15 s after
the last confirmation. While the daemon does not answer, the role is `unknown`
(Go `RoleUnknown`, TypeScript `Role.unknown`, Python `Role.UNKNOWN`, Ruby
`Litebackup::Role::UNKNOWN`, PHP `Role::Unknown`, Rust `Role::Unknown`), and
`IsOrigin()`, `isOrigin`, `is_origin`, Ruby's `origin?`, PHP's `isOrigin()`,
and Rust's `is_origin()` are false: at once when a call gets no answer
(`connection_failed`, `timeout`), and after 15 s of failed reads the daemon
answered. Once the daemon answers again, the failover reads its role and
reports it. A stopped failover is `unknown` too. The
[contract](sdk-contract.md#failover-roles) has the exact rules.

## Writer readiness

For write routing, ask whether this machine may take a write now:
`failover.writerReady()` (Go `WriterReady`, Python `writer_ready()`, Ruby
`writer_ready?` for the boolean and `writer_ready` for the result, PHP
`writerReady()`, Rust `writer_ready(WriterReadyOptions::default())`), or
`databases.writerReady(name)` where no failover handle lives, as in a
PHP-FPM request. The daemon checks the role, the lease, the writer lock,
draining, and the state in one place, and the result is ready only when this
machine holds an active lease with more than `minimumLease` left (5 seconds by
default) after the call's own round trip. Otherwise its `reason` says why:
`not_origin`, `lapsed`, `not_writer`, `draining`, `not_synced`,
`lease_short`, `unknown_role` (the handle has not heard its role), or
`unavailable` (the daemon did not answer within `timeout`, 500 ms by
default), with the error attached. The call raises only for
`invalid_argument`, `not_found` (a name this machine does not track), and
`closed`, and never starts the daemon. Go's `failover.HealthHandler(nil)` is an
`http.Handler` that answers 200 when ready and 503 with the reason
otherwise. During a partition the old origin can still commit local writes.
Background workers need the same check, and in-flight requests can still
finish. [The SDK API](sdk-api.md#writer-readiness) has the exact order of
the checks. The [routing example](https://litebackup.com/failover)
includes the probe and load balancer settings.

## Failover refusals

The refusal callback (Go `OnDenied`, `on_denied`, `onDenied`, or Rust's
`FailoverNotice::Denied`) hears the daemon's
message when it refused this machine's file and the failover stays conflicted
there: a file that differs from the server head when this machine starts as
the origin, or one holding writes the new origin never saw when this machine
lost the origin role. The file is left exactly as it is, the database is
`conflicted`, and the role is `unknown`, so `IsOrigin()`, `isOrigin`, and
`is_origin` are false. A refusal made before the last role read, which a
failover hears once its daemon answers again, is still reported and leaves the
role that read gave: the file may have been moved and the failover started
again meanwhile. Otherwise start it again with `discardLocal`
(`discard_local`, Go `DiscardLocal`, Rust `discard_local(true)`,
`litebackup failover --discard-local`), which replaces the file with the head
without a stop, or stop the failover, move the file aside, and start it again.

A machine that starts a failover as a replica keeps the file at the path
only when it is empty, already the head, or a clean copy of the version this
machine last synced there; it then follows the head. Any other file is
refused the same way at the start, which answers `conflict` naming the file,
unless `discardLocal` asked for the head in its place.

## Release compatibility

The SDKs and the litebackup client share one release version from 2.0.0. A
2.0 SDK refuses a client older than 2.0.0 with `daemon_unsupported`; SDKs
before 2.0.0 are legacy and unsupported. A server that needs a newer client
on the machine is refused with `client_unsupported`, and a client answers an
SDK older than it serves with 426 `sdk_unsupported`. From 2.0.0 on, a server
serves the clients, and a client the SDKs, of the previous minor release, so
upgrade the server first, then each machine's client, then the npm package,
wheel, gem, or Composer package, the Go module, or the Rust crate's tag.
