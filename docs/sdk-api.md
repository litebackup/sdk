# SDK API, version 2

This page is the public surface the six SDKs share from 2.0.0: one set of
groups, operations, types, and behaviors, each spelled the way its language
spells it. [`sdk-contract.md`](sdk-contract.md) gives the behavior behind
each call, and `testdata/contract/` holds the fixtures every SDK runs. A
change here is a change to all six SDKs.

2.0.0 is a clean break. SDKs before 2.0.0 are legacy and unsupported, and
nothing below keeps an old name as an alias. A 2.0.0 SDK refuses a daemon
older than 2.0.0 with `daemon_unsupported`.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Principles](#principles)
- [Client and groups](#client-and-groups)
- [Operations](#operations)
- [Writer readiness](#writer-readiness)
- [Closed sets](#closed-sets)
- [Results](#results)
- [Errors](#errors)
- [Paging and watching](#paging-and-watching)
- [What is not public](#what-is-not-public)
- [Call sites](#call-sites)

<!-- mdformat-toc end -->

## Principles

- **One rule, one place.** A decision that needs several reads, such as
  whether this machine may take writes, is made by the daemon and tested
  once. An SDK does not rebuild it from status fields.
- **Results are values.** Results hold durations, times, booleans, and
  closed types. A caller never multiplies milliseconds, parses a
  timestamp, or tells `null` from `false`.
- **Closed sets are types.** Every field with a fixed set of values is a
  type the compiler or the editor knows, with a constant per value. Where
  the language does not check a string literal against the set (Go,
  Python, Ruby, PHP), comparing with one is never the documented way.
  TypeScript's literal union is checked by the compiler, so
  `readiness.reason === "lease_short"` is fine there.
- **Internals stay internal.** Generated protocol types, test timing
  knobs, release discovery, and transport plumbing are not exported.
- **Same contract, each language's idiom.** Operations, groups, wire
  values, error codes, and behavior are shared and checked by the contract
  fixtures. How a caller spells an option, a result, a closed value, an
  iteration, or an error check follows the language and its review skill,
  and where a shared name would break a language's conventions, the
  language wins and `testdata/contract/names/sdk-names.json` records the
  spelling. That file lists every operation, the types every SDK exports
  under one name, and each language's own spellings, and each SDK's tests
  check their names against it.

## Client and groups

Every SDK has one client with the same groups. Go names the groups as
fields of `*Client`; the other SDKs as properties or methods.

| Group       | Holds                                                   |
| ----------- | ------------------------------------------------------- |
| `backups`   | continuous backup rules and one-shot backup jobs        |
| `databases` | databases on this machine and on the server             |
| `failovers` | databases run on several machines, one writer at a time |
| `replicas`  | readonly copies kept on this machine                    |
| `events`    | the daemon's event log                                  |
| `session`   | the session and its daemon                              |

| Language   | Connect                                            | A call                                 |
| ---------- | -------------------------------------------------- | -------------------------------------- |
| Go         | `client, err := litebackup.Default(ctx)`           | `client.Databases.Get(ctx, name)`      |
| TypeScript | `const litebackup = new Litebackup()`              | `await litebackup.databases.get(name)` |
| Python     | `litebackup = Litebackup()` or `AsyncLitebackup()` | `litebackup.databases.get(name)`       |
| Ruby       | `litebackup = Litebackup::Client.new`              | `litebackup.databases.get(name)`       |
| PHP        | `$litebackup = new Litebackup\Client()`            | `$litebackup->databases->get($name)`   |
| Rust       | `let client = Client::builder().connect().await?`  | `client.databases().get(name).await?`  |

Go keeps `litebackup.Default(ctx)`, which returns the process's shared
client. The package-level operation functions (`litebackup.StartBackup`,
`litebackup.Restore`, and the rest) are gone: call the group on the client.
`litebackup.NewPool` and `litebackup.NewLifecycle` stay functions, because
a Go method cannot take a type parameter.

The client reports `daemonVersion` (`DaemonVersion()` in Go,
`daemon_version` in Python, Ruby, and Rust), the version of the daemon it
last heard from. `Status` reports the session's daemon the same way,
`DaemonVersion` in Go, `daemonVersion` in TypeScript and PHP, and
`daemon_version` in Python, Ruby, and Rust, read from the wire's
`client_version`. The 1.x name `clientVersion` is gone.

## Operations

Arguments after the first one or two positional values are an options
object: a pointer to an `*Args` struct in Go (nil for defaults), an options
object in TypeScript, named arguments in PHP, keyword arguments in Python
and Ruby, and an options struct with `Default` in Rust. A duration option
(`timeout`, `lock_timeout`, `minimum_lease`, `latency`, `wait`) has the
same unitless name in every SDK, and its type gives the unit:
`time.Duration` in Go, a `Duration` in TypeScript (milliseconds as a
number, or a string such as `"5s"`), a `timedelta` or a number of seconds
in Python, `Numeric` seconds in Ruby, `int|float` seconds in PHP, and
`std::time::Duration` in Rust. A positional argument the table marks
optional is an option in Rust: `replicas.start` takes its path as
`StartReplicaOptions::path`.

| Operation                 | Positional             | Options                                                                                                                                                     | Returns                                                      |
| ------------------------- | ---------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------ |
| `backups.start`           | path                   | `name`, `prefix`, `exclude`, `latency`, `offload_durability`, `maximum_local_databases`, `offload_rollback_journal`, `watch`                                | `BackupRule`                                                 |
| `backups.once`            | path                   | `name`, `prefix`, `durability`, `timeout`                                                                                                                   | nothing                                                      |
| `backups.stop`            | name                   |                                                                                                                                                             | `StopBackupResult`                                           |
| `backups.stop_rule`       | rule ID                |                                                                                                                                                             | `StopBackupResult`                                           |
| `backups.list`            |                        |                                                                                                                                                             | iterator of `BackupRule`                                     |
| `backups.page`            |                        | `cursor`, `limit`                                                                                                                                           | `Page` of `BackupRule`                                       |
| `databases.get`           | name                   |                                                                                                                                                             | `DatabaseStatus`                                             |
| `databases.list`          |                        |                                                                                                                                                             | iterator of `DatabaseStatus`                                 |
| `databases.page`          |                        | `cursor`, `limit`                                                                                                                                           | `Page` of `DatabaseStatus`                                   |
| `databases.sync`          | name                   | `durability`, `timeout`                                                                                                                                     | `DatabaseStatus`                                             |
| `databases.acquire`       | name                   | `path`, `require_existing`, `discard_local`, `offload_on_release`, `offload_durability`, `maintenance`, `machine_label`, `lock_timeout`, `timeout`, `umask` | `AcquireResult`                                              |
| `databases.try_acquire`   | name                   | as `acquire`                                                                                                                                                | `AcquireResult`, or none when another machine holds the lock |
| `databases.release`       | name                   | `durability`, `offload`, `timeout`                                                                                                                          | `ReleaseResult`                                              |
| `databases.offload`       | name                   | `durability`                                                                                                                                                | `DatabaseStatus`                                             |
| `databases.restore`       | name, destination path | `version`, `time`, `umask`                                                                                                                                  | `RestoreResult`                                              |
| `databases.revert`        | name                   | `version`, `time`                                                                                                                                           | `RevertResult`                                               |
| `databases.versions`      | name                   | `cursor`, `limit` (a total)                                                                                                                                 | iterator of `RestorableVersion`                              |
| `databases.versions_page` | name                   | `cursor`, `limit`                                                                                                                                           | `Page` of `RestorableVersion`                                |
| `databases.writer`        | name                   |                                                                                                                                                             | `Writer`                                                     |
| `databases.writer_ready`  | name                   | `minimum_lease`, `timeout`                                                                                                                                  | `WriterReadiness`                                            |
| `databases.pool`          | adapter                | `PoolOptions`                                                                                                                                               | `Pool` (Go: `litebackup.NewPool`)                            |
| `failovers.start`         | path                   | `name`, `discard_local`, `timeout`, callbacks                                                                                                               | `Failover`                                                   |
| `replicas.start`          | name, path (optional)  | `write_protection`, `timeout`                                                                                                                               | `DatabaseStatus`                                             |
| `replicas.start_prefix`   | prefix, directory      | `write_protection`                                                                                                                                          | `PrefixReplica`                                              |
| `replicas.list`           |                        |                                                                                                                                                             | `ReplicaList`                                                |
| `replicas.stop`           | name                   |                                                                                                                                                             | nothing                                                      |
| `replicas.stop_prefix`    | prefix, directory      |                                                                                                                                                             | nothing                                                      |
| `events.page`             |                        | `after`, `cursor`, `limit`, `wait`                                                                                                                          | `Page` of `Event`                                            |
| `events.watch`            |                        | `after`, `types`, `name`, `wait`                                                                                                                            | iterator of `Event`                                          |
| `session.status`          |                        | `cursor`, `limit`                                                                                                                                           | `Status`                                                     |
| `session.summary`         |                        |                                                                                                                                                             | `StatusSummary`                                              |
| `session.shutdown`        |                        | `durability`, `timeout`                                                                                                                                     | `ShutdownResult`                                             |

The `Page`, iterator, and `cursor` shapes are in
[Paging and watching](#paging-and-watching).

`databases.try_acquire` is the call for the common case of another machine
holding the lock: it returns none instead of raising `lock_unavailable`,
and every other error still raises. Go returns
`(*AcquireResult, bool, error)`, whose bool is false when another machine
holds the lock. TypeScript and PHP return the result or `null`, Python the
result or `None`, Ruby the result or `nil`, and Rust
`Result<Option<AcquireResult>>`.

`databases.pool` takes the adapter as its positional argument, except in
TypeScript, where `databases.pool(options)` takes it as `options.adapter`
beside the other pool options, the way TypeScript passes a configuration
object. Go's is the function `litebackup.NewPool`.

`events.page` returns a plain `Page` of `Event` in every SDK. To read on
from where a page ended, pass its next cursor as `cursor`. An event page
always has a next cursor, the position it read up to, even when it holds
no events: the page from `after: -1` is empty, and its next cursor reads on
from the end of the log as it was then. Passing both `after` and `cursor`,
an `after` of 0 included, is `invalid_argument` before anything is sent; an
empty cursor is no cursor. `events.watch` follows every type when `types`
is left out; an empty `types` is `invalid_argument` before anything is
sent. In Go, a nil `Types` is left out and an empty non-nil one is empty.
A cursor is sent exactly as given, `"0"` from an empty log included. In
TypeScript, event IDs and `after` are numbers, so they stop at
`Number.MAX_SAFE_INTEGER` (2^53−1): a larger `after` is `invalid_argument`,
and an event ID or position above it from the daemon is `invalid_response`
in pages, watches, and failovers, never a rounded ID; the other SDKs take
the daemon's whole signed 64-bit range. An event wait is sent in whole
milliseconds rounded half up, and one under half a millisecond is no wait.

Changes from 1.x, for the changelog:

- `rules.list` and `rules.stop` are `backups.list` and `backups.stop_rule`.
  Go's `Backup`, `StartBackup`, `BackupRules`, `Replicate`, `Databases`,
  `Status`, and `Events` methods are the group calls above.
- `databases.all` and `databases.all_versions` are gone: `list` and
  `versions` are the iterators, and `page` and `versions_page` read one
  page.
- `acquire`'s `existing` and the pool's `require_existing` are both
  `require_existing`. The pool's `acquire_timeout` is `timeout`.
- `databases.sync` takes `durability` again, as an SDK option the daemon
  never sees: with `bucket` it returns once the bucket holds the version
  the sync made (`synced_bucket.version` at least the sync's
  `synced_server.version`), reading status until then. `timeout` bounds
  the whole call: each status read gets only the time left, and the call
  fails with `timeout` when none is left. `server`, the default, returns
  when the server has it, as in 1.22.
- `databases.try_acquire` returns none instead of raising
  `lock_unavailable`. Every other error still raises.
- `events.page` takes `after` (an event ID) or `cursor`, a previous
  page's next cursor, and returns a plain `Page`. Pass `after` to start
  from an event ID you hold. TypeScript's `EventPage` and its `logEnd` are
  gone.
- `databases.versions` takes `cursor` instead of `after`: the wire pages
  versions by the server's cursor and has no version-number position.
- `events.watch` takes `types` and `name` and yields only matching events.
  The filter runs in the SDK; the cursor still moves past events it skips.
- `databases.restore` takes its destination path as its second positional
  argument, and `replicas.start` takes its path the same way, optional
  (in Rust, `StartReplicaOptions::path`), instead of a `path` option.
- Every SDK has one error type and a code check, listed in
  [Errors](#errors): Go's sentinels, TypeScript's `is` method, the
  per-code subclasses in Python, Ruby, and PHP, and Rust's per-code
  predicates are gone.
- PHP's error type is `LitebackupException`, which replaces
  `LitebackupError`.
- `LeaseCleanupError` is gone: a `lease_cleanup_failed` error gives its
  `LeaseCleanup` through the error's lease cleanup accessor.
- An error's raw attribute map is gone; the saved rule of a `rule_exists`
  error is its `rule` accessor.
- The client's and `Status`'s `clientVersion` is `daemonVersion`.
- Go, Python, and Rust return the lease remaining and a rule's latency as
  their duration types, `LeaseRemaining` and `Latency` in Go and
  `lease_remaining` and `latency` in Python and Rust, instead of integer
  milliseconds.
- Ruby returns them as float seconds, `lease_remaining_seconds` and
  `latency_seconds`, and PHP as `leaseRemainingSeconds` and
  `latencySeconds`; TypeScript keeps `leaseRemainingMillis` and
  `latencyMillis`.
- TypeScript's failover listeners (`failover.on("role")`, `"denied"`,
  `"error"`) are the `onRoleChange`, `onDenied`, and `onError` options of
  `failovers.start`.
- Rust's options are `StartBackupOptions`, `BackupOnceOptions`,
  `StartReplicaOptions`, and `StartPrefixReplicaOptions`, which replace
  `BackupOptions`, `OnceOptions`, `ReplicaOptions`, and
  `PrefixReplicaOptions`.
- Rust's `databases().versions()` returns a `Stream` of
  `RestorableVersion`, as `all_versions()` did, instead of a `Vec`.
- Rust's and PHP's closed-set constants are enum cases in upper camel
  case, such as `ErrorCode::LockUnavailable`, instead of
  `ErrorCode::LOCK_UNAVAILABLE`.
- Release lookup is gone: Rust's `release` feature, Python's
  `litebackup.release`, PHP's `Litebackup\Release` and its `ext-sodium`
  suggestion, Go's `FindRelease`, TypeScript's `findRelease`, and Ruby's
  `Litebackup::Release`.
- Rust re-exports no `tokio_util` `CancellationToken`; a lease takes a
  `litebackup::Cancellation`.
- The Go module is `github.com/litebackup/sdk/v2`, imported as
  `github.com/litebackup/sdk/v2/litebackup`.
- A PHP pool is typed by the handle its adapter opens, so `lease` and
  `use` work typed as `function (PDO $db)` passes PHPStan.

### Failover handle

`failovers.start` returns a handle for one database:

| Property                               | Returns                                              |
| -------------------------------------- | ---------------------------------------------------- |
| `name`, `path`                         | the database's name and local path                   |
| `role`                                 | the role this SDK last heard: `Role`                 |
| `is_origin`                            | whether `role` is `origin`                           |
| `writer()`                             | a fresh `Writer` read                                |
| `database()`                           | a fresh `DatabaseStatus` read                        |
| `writer_ready(minimum_lease, timeout)` | `WriterReadiness`, below                             |
| `writer_ready?` (Ruby)                 | whether `writer_ready` answers ready                 |
| `stop()`                               | stops following and stops failover for this database |

Role changes arrive the way each language receives events. Go keeps
`FailoverArgs.OnRoleChange`, `OnDenied`, and `OnError`; TypeScript,
Python, Ruby, and PHP take `on_role_change`, `on_denied`, and `on_error`
options (camelCase in TypeScript and in PHP's named arguments), and PHP
runs them from the handle's `follow()` loop; Rust keeps its `notices()`
stream. A role callback gets a `Role`, never a string.

A role comes only from a `role_changed` event's `role` field. An event
without one is ignored: the SDK never reads a role from the event's
message, and the handle's role stays as it was.

A callback that raises, throws, or panics does not stop the failover. The
SDK catches the failure and passes it to `on_error`; when `on_error` is the
callback that failed, the failure is dropped. Following continues, the
role stays as the event set it, and the failure never ends the process or
makes `stop()` or closing the client fail.

## Writer readiness

Writer readiness says whether this machine may take a write now. A health
check, a load balancer probe, and every background writer ask the same
question, so one daemon route answers it.

### The daemon route

`GET /v1/databases/check-writer-readiness?name=NAME&minimum_lease_millis=N` answers
`WriterReadiness`:

```json
{
  "name": "main.sqlite",
  "ready": false,
  "reason": "not_synced",
  "lease_remaining_millis": 9420
}
```

The daemon decides in this order, and the first failing check is the
`reason`:

| Order | Reason        | Means                                                                                       | Read from                 |
| ----- | ------------- | ------------------------------------------------------------------------------------------- | ------------------------- |
| 1     | `not_origin`  | the database is not a failover database, or its role is not `origin`                        | the local row             |
| 2     | `draining`    | this machine is draining, paused, or has not confirmed its lock after a pause               | the local row             |
| 3     | `lapsed`      | the lease ran out, so another machine may take over                                         | the server's writer lock  |
| 4     | `not_writer`  | no machine holds an active lock, or this machine does not                                   | the server's writer lock  |
| 5     | `draining`    | a drain or pause began while the server was asked                                           | the local row, read again |
| 6     | `not_synced`  | the database's state is not `synced`, as while it restores or catches up after a promotion  | the local row             |
| 7     | `lease_short` | the lease left, measured after the checks finished, is not more than `minimum_lease_millis` | the server's writer lock  |

The daemon answers `not_origin` and `draining` from its own row before it
asks the server, so a paused daemon, which cannot reach the server, still
answers them, with a null `lease_remaining_millis`. Only the later checks
read the writer lock from the server.

A promoted origin is `not_synced` until it has closed the connection it
replicated through, which holds the SQLite write lock. While an apply or the
promotion still runs on that connection, the daemon waits for it at most
100 ms, or until the request ends, and then answers `not_synced`, so the
answer arrives within the SDK's timeout.

`ready` is true only when every check passes, and then `reason` is null.
`lease_remaining_millis` is the lease left when the daemon answers, after
subtracting the time the checks took, or null when no lock is held.
`minimum_lease_millis` defaults to 5000; a negative value is
`invalid_argument`. An untracked name is `not_found`.

### The SDK call

`databases.writer_ready(name)` calls the route. `failover.writer_ready()`
checks its arguments first, raises `closed` when the caller closed the
client, and then reads the role the SDK heard: `replica` answers
`not_origin`, and `unknown`, or a role value this SDK does not recognize,
answers `unknown_role`, both without a request. Otherwise it calls the
route for the handle's database.

Both take `minimum_lease`, `timeout`, and a cancellation (a Go context, a
TypeScript `signal`):

- `timeout` bounds the whole call, connecting included. 0, or no value,
  means the default of 500 milliseconds.
- `minimum_lease` of 0, or no value, means the daemon's default of 5
  seconds, and the SDK then sends no `minimum_lease_millis`.
- A negative value of either is `invalid_argument`, raised before any
  request and, on a failover handle, before the role check, so a replica
  handle rejects it too.

Both subtract the call's own round trip from the daemon's
`lease_remaining_millis` and answer `lease_short` when what is left is not
more than `minimum_lease`. A ready answer whose `lease_remaining_millis` is
null is not ready either: its reason is `lease_short` and its lease none.

`writer_ready` raises for three codes only: `invalid_argument` (a bad
argument, or the daemon's 400), `not_found` (a name this machine does not
track), and `closed` (the caller closed the client). Every other failure
answers ready false, reason `unavailable`, lease none, and the error
attached as the result's error, so a health check never throws for an
answer it should report as 503. That covers a daemon that is not running
or cannot be reached (`connection_failed`, status 0), the client-side
deadline (`timeout`, status 0), the caller's cancellation (`cancelled`), a
failed launch, an answer the SDK cannot decode, and every other daemon
answer, such as `timeout` (504), `cancelled`, `unavailable` (a paused
daemon), `client_unsupported` (426), `rate_limited`, or another refusal
from the server that the daemon relays. In async Python, cancelling the
task still raises `asyncio.CancelledError`, as asyncio code expects.

`writer_ready` never starts the daemon. Where other calls launch one when
none is running, `writer_ready` answers `unavailable`, so a health probe
never starts a process.

`WriterReadiness` has the same five fields in every SDK: the name, whether
it is ready, the reason (a `ReadinessReason`, or none when ready), the
lease remaining (or none), and the error (or none).

| Language   | Fields                                                        |
| ---------- | ------------------------------------------------------------- |
| Go         | `Name`, `Ready`, `Reason`, `LeaseRemaining`, `Err`            |
| TypeScript | `name`, `ready`, `reason`, `leaseRemainingMillis`, `error`    |
| Python     | `name`, `ready`, `reason`, `lease_remaining`, `error`         |
| Ruby       | `name`, `ready`, `reason`, `lease_remaining_seconds`, `error` |
| PHP        | `name`, `ready`, `reason`, `leaseRemainingSeconds`, `error`   |
| Rust       | `name`, `ready`, `reason`, `lease_remaining`, `error`         |

| Language   | Check                                                                          | Health handler                                                                                                       |
| ---------- | ------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------- |
| Go         | `readiness, err := cluster.WriterReady(ctx, nil)`; `readiness.Ready`           | `cluster.HealthHandler(nil)` is an `http.Handler`: 200 when ready, 503 with the reason as text otherwise (500 below) |
| TypeScript | `const readiness = await cluster.writerReady({ signal })`; `readiness.ready`   |                                                                                                                      |
| Python     | `if cluster.writer_ready():` (a `WriterReadiness` is truthy when ready)        |                                                                                                                      |
| Ruby       | `cluster.writer_ready?` for the boolean, `cluster.writer_ready` for the result |                                                                                                                      |
| PHP        | `$litebackup->databases->writerReady($name)->ready`, stateless, for PHP-FPM    |                                                                                                                      |
| Rust       | `let readiness = cluster.writer_ready(Default::default()).await?;`             |                                                                                                                      |

Go's handler answers 500 with `invalid_argument` whenever the check fails
with that code: its own arguments are invalid, such as a negative minimum
lease, or the daemon refused the request as invalid. No retry fixes that,
so it reads as a broken health check rather than a lost origin.

Ruby has both spellings on the group too: `databases.writer_ready(name)`
returns the result and `databases.writer_ready?(name)` the boolean.

In Go, `WriterReady` returns an error only for the three codes above; an
unreachable daemon is `Ready: false, Reason: ReasonUnavailable` with `Err`
set. In Rust, `writer_ready` returns `Err` only for the same three codes.

## Closed sets

Each set is one type. A value the SDK does not know, from a newer daemon,
decodes without error.

| Type               | Values                                                                                                                                                                                                                        |
| ------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Role`             | `origin`, `replica`, `unknown`                                                                                                                                                                                                |
| `DatabaseState`    | `pending`, `syncing`, `retrying`, `synced`, `waiting`, `offloading`, `offloaded`, `stopped`, `conflicted`, `error`                                                                                                            |
| `Durability`       | `none`, `server`, `bucket`                                                                                                                                                                                                    |
| `WriteProtection`  | `lock`, `detect`, `none`                                                                                                                                                                                                      |
| `WatchMethod`      | `inotify`, `poll`                                                                                                                                                                                                             |
| `EventType`        | the values of `EventType` in `client-openapi.yaml`                                                                                                                                                                            |
| `ErrorCode`        | the values of `ErrorCode` in `client-openapi.yaml`, plus the SDK's own: `daemon_unsupported`, `launch_failed`, `binary_not_found`, `connection_failed`, `closed`, `invalid_response`, `lease_cleanup_failed`, `backup_failed` |
| `ReadinessReason`  | `not_origin`, `lapsed`, `not_writer`, `draining`, `not_synced`, `lease_short`, `unknown_role`, `unavailable`                                                                                                                  |
| `AcquireDecision`  | `created`, `matched`, `resumed`, `downloaded`, `fast_forwarded`, `replaced`                                                                                                                                                   |
| `LeaseCleanupStep` | `close`, `release`                                                                                                                                                                                                            |

`Durability` includes `none` and is one type everywhere. Where an
operation does not accept `none` (`backups.start`'s `offload_durability`,
`acquire`, `release`, `offload`), passing it is `invalid_argument` before
anything is sent.

| Language   | Spelling                                                                                                                                                                                                            | An unknown value                                      |
| ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------- |
| Go         | named string type and constants: `litebackup.RoleOrigin`, `StateSynced`, `DurabilityBucket`, `WriteProtectionLock`, `WatchMethodPoll`, `EventReleased`, `CodeLockUnavailable`, `ReasonLeaseShort`, `DecisionCreated` | kept as the string                                    |
| TypeScript | a string-literal union type and a const object of the same name: `Role.origin`, `DatabaseState.synced`, `ErrorCode.lockUnavailable`                                                                                 | kept as the string; the union ends in `(string & {})` |
| Python     | `enum.StrEnum`: `Role.ORIGIN`, `DatabaseState.SYNCED`, `LeaseCleanupStep.CLOSE`                                                                                                                                     | decodes to `UNKNOWN`                                  |
| Ruby       | a module of frozen strings, `Litebackup::Role::ORIGIN`, plus predicates on models (below)                                                                                                                           | kept as the string                                    |
| PHP        | a backed `enum`: `Role::Origin`, `DatabaseState::Synced`                                                                                                                                                            | decodes to the `Unknown` case                         |
| Rust       | `#[non_exhaustive] enum` with `Unrecognized(String)`: `Role::Origin`                                                                                                                                                | `Unrecognized(value)`                                 |

Python's and PHP's enums cannot carry an unlisted value, so each set there
has an `UNKNOWN` value (the `Unknown` case in PHP), `"unknown"` on the wire.
An error's code is the exception: every SDK keeps a code it does not know
as sent ([Errors](#errors)).

Ruby models answer predicates for the checks callers make:
`status.synced?`, `status.draining?`, `status.origin?`, `status.replica?`,
`writer.active?`, `writer.this_machine?`, `writer.lapsed?`,
`event.type?(Litebackup::EventType::RELEASED)`.

## Results

Results are hand-written types, not the generated wire types.

- **Durations.** Go, Python, and Rust return their duration types,
  `time.Duration`, `timedelta`, and `std::time::Duration`, and the name
  drops the unit, which the type carries. A remaining lease can be
  negative once it ran out, so Rust gives it as `jiff::SignedDuration`.
  TypeScript returns milliseconds as a number, and Ruby and PHP float
  seconds, so there the name gives the unit. The result durations are the
  lease remaining on `Writer` and `WriterReadiness` (wire
  `lease_remaining_millis`) and `BackupRule`'s latency (wire
  `latency_millis`):

  | Language     | Lease remaining           | Latency           |
  | ------------ | ------------------------- | ----------------- |
  | Go           | `LeaseRemaining`          | `Latency`         |
  | TypeScript   | `leaseRemainingMillis`    | `latencyMillis`   |
  | Python, Rust | `lease_remaining`         | `latency`         |
  | Ruby         | `lease_remaining_seconds` | `latency_seconds` |
  | PHP          | `leaseRemainingSeconds`   | `latencySeconds`  |

- **Times.** `time.Time`, `Date`, `datetime`, `Time`,
  `DateTimeImmutable`, and `jiff::Timestamp`. TypeScript no longer returns
  ISO strings.

- **Booleans.** A boolean the wire may leave out reads as `false`:
  `DatabaseStatus.draining`, `maintenance`, and `offload_on_release`.
  Go's `*bool` fields are `bool`.

- **One "none" per field.** A field that can be absent is the language's
  none (`nil` pointer or zero `time.Time` in Go, `null`, `None`, `nil`,
  `None` in Rust), never also an empty string. `Writer.writer_machine_label`
  is none when nobody holds the lock, as `DatabaseStatus`'s is.

- **Closed fields** are their closed types: `DatabaseStatus.role` is a
  `Role`, `state` a `DatabaseState`, `Event.type` an `EventType`,
  `Event.role` a `Role`, `PrefixReplica.write_protection` a
  `WriteProtection`, `AcquireResult.decision` an `AcquireDecision`.

- **Names that collide.** The failover rule's status object is
  `FailoverStatus` in every SDK, so `Failover` is only the handle.

## Errors

Every SDK has one error type. It carries the code, the message, the HTTP
status (0 when the SDK raised the error itself), the request ID, the
field, the cause, and typed accessors for what an error carries: `rule` on
`rule_exists` is a `BackupRule`, and the lease cleanup on
`lease_cleanup_failed` is below. Raw attribute maps are not public. There
are no subclasses, sentinels, or predicates per code. `ErrorCode` has a
constant for every code, and a caller checks a code with the language's
code check:

| Language   | Error type                       | Code                                              | Check a code                                             |
| ---------- | -------------------------------- | ------------------------------------------------- | -------------------------------------------------------- |
| Go         | `*litebackup.Error`              | `Code ErrorCode`                                  | `litebackup.IsCode(err, litebackup.CodeLockUnavailable)` |
| TypeScript | `LitebackupError`                | `code: ErrorCode`                                 | `isCode(error, ErrorCode.lockUnavailable)`               |
| Python     | `LitebackupError`                | `code: ErrorCode \| str`                          | `error.is_code(ErrorCode.LOCK_UNAVAILABLE)`              |
| Ruby       | `Litebackup::Error`              | `code`, a `String`                                | `error.code?(Litebackup::ErrorCode::LOCK_UNAVAILABLE)`   |
| PHP        | `Litebackup\LitebackupException` | `errorCode: ErrorCode` and `reportedCode: string` | `$error->isCode(ErrorCode::LockUnavailable)`             |
| Rust       | `litebackup::Error`              | `code() -> &ErrorCode`                            | `error.is_code(ErrorCode::LockUnavailable)`              |

- **Go.** `func IsCode(err error, code ErrorCode) bool` finds the first
  `*Error` in the chain, as `errors.As` does, and compares its code, so it
  works on an error the caller wrapped with `%w`. `errors.As(err, &e)`
  gives the whole error. `ErrLockUnavailable`, `ErrNotFound`,
  `ErrConflict`, `ErrTimeout`, `ErrBusy`, and `Error.Is` are gone.
- **TypeScript.** `isCode` is an exported type guard,
  `isCode(error: unknown, code: ErrorCode): error is LitebackupError`, so a
  `catch` block needs no cast. The `is` method is gone.
- **Python.** `error.code` is the `ErrorCode` value for a code this SDK
  knows, and the code as sent, a plain `str`, for one it does not. A
  `StrEnum` value equals its string, so both compare the same way.
  `error.is_code(code)` takes an `ErrorCode` or a `str`.
  `LockUnavailableError`, `NotFoundError`, `ConflictError`, and
  `TimeoutError` are gone, and no SDK error subclasses the built-in
  `TimeoutError`.
- **Ruby.** `error.code?(code)`. Constructors take keyword arguments only.
  The four subclasses are gone.
- **PHP.** The type is `LitebackupException`, which extends
  `RuntimeException`, as PHP names exception classes; the 1.x
  `LitebackupError` has no alias. `getCode()` is PHP's final integer, so
  the code is two properties: `errorCode`, an `ErrorCode` that is
  `Unknown` for a code this SDK does not know, and `reportedCode`, always
  the code as sent. `isCode(ErrorCode|string $code)` compares with
  `reportedCode`, so a string matches an unknown code and
  `ErrorCode::Unknown` matches none. The four subclasses are gone.
- **Rust.** `code()` returns `&ErrorCode`, a `#[non_exhaustive]` enum to
  `match`, with `Unrecognized(String)` for a code this SDK does not know.
  `is_code` compares the code as sent, so
  `ErrorCode::Unrecognized("future_code".into())` matches a `future_code`
  answer. `is_lock_unavailable()`, `is_not_found()`, `is_conflict()`,
  `is_timeout()`, and `attributes()` are gone; `rule()` returns
  `Option<&BackupRule>`.

A code the SDK does not know is kept as sent, and the code check matches it
by its string: `IsCode(err, "future_code")` in Go,
`isCode(error, "future_code")` in TypeScript, `is_code("future_code")` in
Python, `code?("future_code")` in Ruby, and `isCode('future_code')` in
PHP.

A failure the SDK raised itself has status 0, which tells it from an answer
the daemon gave. A daemon that cannot be reached is `connection_failed`,
and the client-side deadline is `timeout`.

### Lease cleanup

A pool that cannot close or release a leased database raises the one error
type with code `lease_cleanup_failed` and the failure as its cause. Its
lease cleanup accessor returns a `LeaseCleanup`, and none on every other
error. A `LeaseCleanup` holds the `step`, a `LeaseCleanupStep`: `close`
when closing the handle failed, so the database stays acquired, or
`release` when the release failed. It also holds the database's `name` and
`path`, whether it is still `acquired` (true for `close`), and for
`release` the release's `durability`.

| Language   | Accessor                                                       |
| ---------- | -------------------------------------------------------------- |
| Go         | the field `Error.LeaseCleanup`, a `*LeaseCleanup`              |
| TypeScript | `error.leaseCleanup`, `LeaseCleanup \| null`                   |
| Python     | `error.lease_cleanup`, `LeaseCleanup \| None`                  |
| Ruby       | `error.lease_cleanup`, a `LeaseCleanup` or `nil` (`acquired?`) |
| PHP        | `$error->leaseCleanup`, `?LeaseCleanup`                        |
| Rust       | `error.lease_cleanup()`, `Option<&LeaseCleanup>`               |

`LeaseCleanupError` is gone from every SDK. Rust's data type of that name
is `LeaseCleanup`.

### Several errors at once

When a pool lease or a pool close fails in more than one way, the SDK
raises the language's own aggregate, the first failure first: an
`errors.Join` in Go, an `AggregateError` in TypeScript, and an
`ExceptionGroup` in Python. Rust names each case, `LeaseError::Open` and
`PoolCloseError`. Ruby and PHP have no aggregate, so they keep
`Litebackup::ErrorGroup` and `Litebackup\ErrorGroup`, whose `errors` holds
the failures in order. Only a pool raises it, from a lease whose cleanup
also failed or from closing the pool. It holds API errors but is not one:
it has no code and does not extend the SDK's error type (it extends
`StandardError` in Ruby and `RuntimeException` in PHP), so a caller checks
the code of each error it holds.

## Paging and watching

Every list has two calls:

- `page(cursor, limit)` reads one page and returns a `Page`: `items` and
  `next_cursor` (`nextCursor` in TypeScript and PHP, `NextCursor` in Go),
  which is none on the last page. An event page always has one, as
  above, because the log has no last page. A cursor is an opaque string:
  pass back what a page returned and never build or parse one. That holds
  for events too, where `after` is the option that takes an event ID.
- `list()` iterates every item, reading pages as it goes: an
  `iter.Seq2[T, error]` in Go, an `AsyncIterable` in TypeScript, an
  iterator (async iterator on the async client) in Python, an `Enumerator`
  in Ruby, a `Generator` in PHP, and a `Stream` in Rust. It stops when the
  next cursor is none or empty, or the same as the cursor of the page it
  just read, so a daemon that repeats a cursor cannot make it loop.

`session.status` returns its first page of databases and `next_cursor`.
`events.watch` iterates until the caller stops: from `after` (an event ID,
or `-1` for new events only), with the type and name filters above. It
reconnects with backoff, as `sdk-contract.md` says, and gives up only on a
cursor that expired or on an error that a retry cannot fix.

## What is not public

None of these is part of any SDK's public API:

- **Generated protocol types.** Go generates into `internal/protocol`.
  TypeScript does not export `components` or `paths`. Python's
  `_generated` is private. Ruby, PHP, and Rust keep generated code
  under an internal namespace or module.
- **Test timing knobs.** TypeScript's `failoverTiming` and `poolTiming`,
  Ruby's `Failover.event_wait_seconds` and `Pool.check_seconds`, PHP's
  `Failover::$eventWaitSeconds` and `$confirmationLimitSeconds`.
- **Release and binary discovery.** `FindRelease`, `ReleaseKeys`,
  `Binary`, `InstallCommand`, `SessionSocket`, `SystemConfigurationPath`
  in Go, and the same in the other SDKs, except the one binary-path
  setting (`LITEBACKUP_PATH`) each SDK documents.
- **Client plumbing.** TypeScript's `call`, `watches`, `closed`, and
  mutable `role`; Ruby's `call`, `send_call`, and the failover and job
  bookkeeping (`private`, `private_constant`, and an RBS `sig/`); PHP's
  public methods marked `@internal`. PHP's public parameters have real
  types, never `mixed`.

## Call sites

The website's `/health/origin` check, before and after.

Go, 1.22:

```go
writer, err := client.Writer(ctx, cluster.Name())
if err != nil || !writer.Active || !writer.ThisMachine || writer.Lapsed {
	return false
}
database, err := client.Database(ctx, cluster.Name())
elapsed := time.Since(started)
return err == nil && cluster.IsOrigin() && database.Failover &&
	database.Role == "origin" && database.State == "synced" &&
	(database.Draining == nil || !*database.Draining) &&
	writer.LeaseRemainingMillis != nil &&
	*writer.LeaseRemainingMillis > (5*time.Second+elapsed).Milliseconds()
```

Go, 2.0:

```go
http.Handle("/health/origin", cluster.HealthHandler(nil)) // vocabulary:allow an HTTP handler
```

TypeScript, 2.0:

```ts
import type { IncomingMessage, ServerResponse } from "node:http";
import type { Failover } from "@litebackup/sdk";

export async function originHealth(cluster: Failover, _request: IncomingMessage, response: ServerResponse) {
  const readiness = await cluster.writerReady();
  response.writeHead(readiness.ready ? 200 : 503).end();
}
```

Python, 2.0:

```python
return 200 if cluster.writer_ready() else 503
```

Ruby, 2.0:

```ruby
cluster.writer_ready? ? 200 : 503
```

PHP, 2.0, in a stateless PHP-FPM request:

```php
$ready = $litebackup->databases->writerReady('main.sqlite')->ready;
http_response_code($ready ? 200 : 503);
```

Rust, 2.0:

```rust
let readiness = cluster.writer_ready(Default::default()).await?;
let status = if readiness.ready { 200 } else { 503 };
```

A release that reports a connection still open and raises every other
error, 2.0:

```go
_, err := client.Databases.Release(ctx, "main.sqlite", nil)
if litebackup.IsCode(err, litebackup.CodeStillOpen) {
	log.Print(err)
} else if err != nil {
	return err
}
```

```ts
import { ErrorCode, Litebackup, isCode } from "@litebackup/sdk";

const litebackup = new Litebackup();

try {
  await litebackup.databases.release("main.sqlite");
} catch (error) {
  if (!isCode(error, ErrorCode.stillOpen)) throw error;
  console.error(error.message);
}
```
