# SDK contract

The Go, TypeScript, Python, Ruby, PHP, and Rust SDKs are six spellings of one client.
This page is the behavior they share; `testdata/contract/` holds the fixtures
each SDK's test suite runs, so a change here is a change to every SDK at once.

[`sdk-api.md`](sdk-api.md) is the public surface: the groups, operations,
types, and names every 2.0 SDK exports. The wire protocol is
`client-openapi.yaml`. Wire names are snake_case and are
never renamed on the wire. TypeScript and PHP return camelCase keys and
properties, Go uses its own field names, and Python, Ruby, and Rust keep the
wire names (Rust writes `type` as `r#type`).

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Writer readiness](#writer-readiness)
- [Sync after a sensitive write](#sync-after-a-sensitive-write)
- [Fixtures](#fixtures)
- [Database states](#database-states)
- [Requests](#requests)
- [Nullable responses](#nullable-responses)
- [Errors](#errors)
- [Version negotiation](#version-negotiation)
- [Timeouts and cancellation](#timeouts-and-cancellation)
- [Retries](#retries)
- [Failover roles](#failover-roles)
- [Close](#close)
- [Binary resolution](#binary-resolution)
- [Credentials](#credentials)
- [Pagination and events](#pagination-and-events)
- [Pools and leases](#pools-and-leases)
- [Startup and shutdown in framework integrations](#startup-and-shutdown-in-framework-integrations)
- [Status summary](#status-summary)

<!-- mdformat-toc end -->

## Writer readiness

Whether this machine may take a write is the daemon's answer, from
`GET /v1/databases/check-writer-readiness`, never rebuilt from status fields in an
SDK. `sdk-api.md` gives the order of the checks, the reasons, and what an
SDK adds: the local role, the round trip subtracted from the lease, and
`unavailable` for every failure except `invalid_argument`, `not_found`, and
`closed`, which raise. `testdata/contract/readiness/` holds a case for
every reason and for the failures that raise or answer `unavailable`.

## Sync after a sensitive write

Commit the SQLite transaction, await database sync, then report success.
Sync ignores the database's backup latency: the single request waits for an
origin capture taken after the request. Its `synced_server.version` and `synced_server.state_digest`
identify the recoverable version on this server. The server and its storage
must survive. A replica or a copy that cannot capture its writes is refused.

A timeout or cancelled wait leaves remote durability unknown. Retry the wait
after a timeout. If an end user can retry the write itself, store a stable
operation ID under a unique constraint in the same transaction so the retry
can recognize the earlier commit.

## Fixtures

| Directory                 | Each file holds                                                                                                                                                                                                                                                            | Checked by                                                                    |
| ------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| `requests/`               | an operation, its arguments, and the one request it sends and, as `result`, an event page's `next_cursor`, or the SDK error it raises without sending                                                                                                                      | every SDK                                                                     |
| `responses/`              | nullable response values, including null versus zero and empty values, and in `typed-values.json` the 2.0 result values: durations, absent booleans, one none per field, and unknown enum values                                                                           | every SDK                                                                     |
| `errors/`                 | a daemon answer and the error the SDK raises from it                                                                                                                                                                                                                       | every SDK                                                                     |
| `version/`                | the daemon version a connect sees and whether the SDK accepts it                                                                                                                                                                                                           | every SDK                                                                     |
| `version-every-response/` | a daemon version on a later answer, after a connect that was accepted, and the error the call raises                                                                                                                                                                       | every SDK                                                                     |
| `pagination/`, `events/`  | request and answer exchanges, an answer's daemon version as `client_version` when it is not the SDK's own, and the items an iterator yields and the error it ends with                                                                                                     | every SDK                                                                     |
| `lifecycle/`              | a pool lease scenario: which steps fail, the daemon calls, and the errors the lease and closing the pool raise                                                                                                                                                             | every SDK; those with `cancel` only against async clients, Rust's included    |
| `binary/`                 | platforms and their npm package, release file, wheel platform, and gem platforms                                                                                                                                                                                           | TypeScript, Python, Ruby, wheel and gem builds; PHP and Rust bundle no binary |
| `credentials/`            | a `LITEBACKUP_API_KEY` value and whether it is an API key, a join token, none, or refused                                                                                                                                                                                  | every SDK                                                                     |
| `integrations/`           | a framework integration's `acquire` and `drain_on_shutdown`: the requests at startup and at shutdown, and the error either phase raises                                                                                                                                    | every SDK's integrations                                                      |
| `failover/`               | a failover start answer, the answer to later role reads, the role the start reports, and optionally the events the follower reads next, the roles they report, and the callbacks that raise                                                                                | every SDK; callback cases not in Rust, which has no callbacks                 |
| `readiness/`              | a readiness call (`databases.writer_ready`, or `failover.writer_ready` with the handle's `role`), the request it sends or `null`, the daemon's `response` (status, body, and an optional `delay` before it arrives), and the `expect`ed readiness or the error it `raises` | every SDK                                                                     |

Arguments in fixtures are snake_case and language-neutral:

- `{cwd}` in a string is the working directory the runner sets before the
  call. Relative paths resolve against it.
- `"{umask}"`, the whole string with its quotes, is the test process's file
  mode creation mask as a JSON number, such as `18` for 022.
- `{"$path": "data/main.sqlite"}` is the language's path type: a `pathlib.Path`
  in Python, a `Pathname` in Ruby, an `SplFileInfo` in PHP, a `file:` URL in
  TypeScript (made absolute against `{cwd}`), a plain string in Go, and a
  `PathBuf` in Rust, whose calls take `impl AsRef<Path>`.
- Durations are strings such as `"1500ms"`, `"90s"`, or `"2m"`. Times are RFC 3339
  strings. Each runner converts them to `time.Duration`/`time.Time`, a `Duration`
  string/`Date`, `timedelta`/`datetime`, `Numeric` seconds/`Time`,
  `int|float` seconds/`DateTimeImmutable`, or
  `std::time::Duration`/`jiff::Timestamp`.
- `offload_on_release` on acquire is `OffloadOnRelease` in Go, a bool.
  `offload_durability` on acquire and on a backup start is
  `OffloadDurability` in Go, a `Durability`, and `durability` on offload is
  `OffloadArgs.Durability`.
- `names/sdk-names.json` lists each operation's name in every SDK, Ruby
  spelling them as Python does and PHP as TypeScript does, the types every SDK exports under one
  name, under `spellings` each concept a language spells its own way (its
  error type and code check, result durations with their unit), and under
  `removed` the 1.x names each SDK must no longer have; each SDK's tests
  check their own names against it, and the Go tests check that every
  fixture's operation is listed.

In `readiness/`, `expect` names `ready`, `reason`, and `error` (whether an
error is attached, with `error_code` when one is given). The lease is
`lease_remaining` when it must be none, or a range,
`lease_remaining_maximum` and `lease_remaining_minimum`, because the SDK
subtracts a round trip it measures. `reason_unknown` means the reason is
one this SDK does not know: Python and PHP read `UNKNOWN`, the others keep
the string in `reason`. A runner holds the response back for `delay` before
sending it. A `failover.writer_ready` fixture's `role` is the role the
handle heard, which may be one the SDK does not recognize (`observer`).
A fixture's `client` is how the runner sets the client up before the
call: absent, it is connected to the runner's daemon; `closed`, the runner
closes it first; `no_daemon`, no daemon is running and the client could
launch one, and the runner checks that nothing was launched.

In `errors/`, `expect.code_known` says whether the code is one this SDK
lists: false means Python's `code` is a plain `str` and PHP's `errorCode`
is `Unknown`, while the code as sent (`code`, PHP's `reportedCode`) is still
`expect.code`. Each entry of `expect.code_checks` gives a `code` string and
whether the language's code check `matches` the error for it.

In `failover/`, `role` is the role the start reports and the first role
callback or notice hears. A fixture with `events` serves them, as wire
events, to the follower's first event read after the start, and no events
after that. `role_changes` lists the role callbacks or notices after the
first, in order (none when absent), and `final_role` is the handle's role
once they ran (`role` when absent). `callback_raises` names the callbacks
(`on_role_change`, `on_denied`, `on_error`) that raise or throw every time
they run, and `errors_reported` is how many times `on_error` is called. The
runner then stops the failover, which must succeed.

A request's `query` compares as a map of strings regardless of order. Its
`body` compares as JSON: a field absent from the fixture must be absent from
the request.

Each runner answers the connect probe itself, so fixtures list only the
operation's own requests.

## Database states

A database with an unfinished offload reports `offloading`, without claiming
that its local file is present. Status never waits on an offload or fails
because one database awaits recovery. The other rows and continuation cursor
remain available, including to connection probes. Once removal is saved as
complete it reports `offloaded`. Every status-returning operation uses this
same state derivation. A rule pool acquires an `offloading` or `offloaded`
copy before opening it; acquire finishes or undoes any interrupted removal first.
If recovery fails, status keeps the error and the daemon retries with bounded
delays. Correct the reported filesystem or state storage error, then retry
acquire; an explicit acquire retries immediately.

## Requests

- **Paths.** Every local path is sent absolute and cleaned: a relative path
  resolves against the working directory when the call is made, and `..`
  segments are removed. Python accepts `os.PathLike`, Ruby anything with
  `to_path`, PHP a string, an `SplFileInfo`, or any `Stringable`, Rust
  anything that is `AsRef<Path>`, and TypeScript accepts `file:` URLs.
- **Continuous backup exclusions.** Send each `exclude` pattern unchanged. The daemon
  resolves relative patterns from the fixed directory of the source and skips a file
  or directory matched by any pattern. Rule identity ignores their order and duplicates.
- **Defaults are omitted.** An option left out, or set to the daemon's
  default (`maintenance: false`, `offload_on_release: false`, `offload: false`,
  `offload_durability: "server"`, `existing: false`, a zero duration), is not
  sent; the `durability` of release and offload is sent as given. Only settings
  that differ from the default go on the wire, so the three SDKs send
  identical bodies.
- **The umask.** Acquire and restore send the caller's file mode creation mask
  as `umask`, so a file the daemon creates gets the bits a file the caller
  created would (0666 less it). Each SDK reads its process's umask when the
  call is made, unless the `umask` option gives one; `0` is sent like any
  other value. On Linux it reads the `Umask` line of `/proc/self/status`,
  which leaves the mask alone; elsewhere, as on macOS, it sets the mask and
  puts it back at once (Go, Python, and Rust under a lock, Node in
  `process.umask()`, PHP in a request without threads), so a file another
  thread creates in that moment could get the mask 0. A umask outside 0 to
  0777 is `invalid_argument`.
- **Durations.** A server-side `timeout` is sent as `timeout_millis`, in whole
  milliseconds. Event waits are sent as `wait_millis`, rounded half up to
  the nearest millisecond in every SDK (0.5 ms is 1, 2.5 ms is 3); a wait
  that is unset or zero, or rounds to 0 (one under half a millisecond),
  sends no `wait_millis`, so the page answers at once, never
  `wait_millis=0`. A backup start's
  `latency` is sent as `latency_millis`; a zero latency is not sent, so the
  rule uses the server's backup latency, and one longer than a day is
  `invalid_argument`. A negative duration is `invalid_argument`.
- **Times.** Restore and revert times are sent in UTC with a `Z` suffix and with
  fractional seconds only when they are not zero, trailing zeros removed:
  `2026-11-15T09:30:00Z`, `2026-11-15T09:30:00.25Z`.
- **Validation first.** Arguments the SDK can check locally fail with
  `invalid_argument` before anything is sent: a restore without a destination,
  a version and a time together, a revert with neither or with a version below
  1, a name and a prefix together, a prefix replica
  without a directory, an empty backup source.

## Nullable responses

Generated response models preserve null separately from zero, false, an empty
string, or a zero timestamp. Go represents their nullable fields as pointers (`nil` for null),
including `NextCursor`, which is nil on the last page. Optional request defaults
remain values so unset defaults are omitted. The internal server and socket Go
APIs use the same pointer representation. The `responses/nullable-values.json`
fixture checks null and zero through every SDK's response decoder for each
nullable socket response family, including page cursors, database state,
replication, release, and timestamps. Its server response cases cover settings,
invites, credentials, users, buckets, and the other nullable server families
through the internal Go API models; the public SDKs speak only to the socket.

## Errors

Every failure is one error type with six fields: `code`, an `ErrorCode`;
`message`; `status`; `request_id`; `field`; and `rule`, the saved
`BackupRule` of a `rule_exists` answer. It keeps the cause of a failure the
SDK raised itself (a connection error, a failed launch) in that language's
way of chaining errors. Go has `*litebackup.Error`, TypeScript has
`LitebackupError`, Python has `litebackup.LitebackupError`, Ruby has
`Litebackup::Error`, PHP has `Litebackup\LitebackupException`, whose code
is `$error->errorCode` and `$error->reportedCode` because PHP's
`Exception::getCode()` is final and an integer, and Rust has
`litebackup::Error`, whose fields are the methods `error.code()`,
`message()`, `status()`, `request_id()`, `field()`, and `rule()`. The
answer's other fields are not public. No code has a subclass, sentinel, or
predicate of its own: a caller checks any code with the language's code
check (`IsCode`, `isCode`, `is_code`, `code?`), as `sdk-api.md` lists.

Decoding a non-200 answer:

1. A JSON object with a string `code` keeps that code verbatim, including codes
   this SDK has never heard of, and the code check matches it by its string.
   Python's `code` is then a plain `str`; PHP's `errorCode`, an enum that
   cannot hold an unlisted value, is `Unknown`, and `reportedCode` keeps the
   code as sent. `message` is its `message`.
2. For any JSON object, with a `code` or without one, `request_id` is the
   object's `request_id`, or else the
   `Litebackup-Request-ID` response header, or else none: the ID to quote
   when reporting a problem, which is the server's when the server refused
   or failed the call. `field` is the object's `field`, the request field at
   fault, or none when it is absent or null.
3. `backup-rules/start` answers `rule_exists` with the saved rule in the
   object's `rule`, which the error decodes as its `rule`.
4. Anything else, such as a proxy's HTML or an empty body, becomes
   `http_<status>` with the trimmed body text as the message. A JSON object
   without `code` keeps its `message`, if any.

`status` is the HTTP status, or 0 for errors the SDK raised itself. These are
the codes the SDK raises:

| Code                   | When                                                                                                                                                   |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `invalid_argument`     | an argument failed local validation                                                                                                                    |
| `binary_not_found`     | no litebackup binary was found to start the daemon or a foreground backup, or the explicit override names no file                                      |
| `launch_failed`        | `litebackup launch` ran and failed                                                                                                                     |
| `drain_required`       | `litebackup launch` refused a credential other than the one the client took its write locks with; a shutdown with the current credential releases them |
| `connection_failed`    | the socket refused the connection or closed it mid-call                                                                                                |
| `daemon_unsupported`   | the daemon is older than this SDK's minimum daemon version                                                                                             |
| `cancelled`            | the caller cancelled the wait; the daemon may still finish the operation                                                                               |
| `closed`               | the client was closed                                                                                                                                  |
| `invalid_response`     | the daemon answered 200 with a body the SDK cannot decode                                                                                              |
| `lease_cleanup_failed` | a pool could not close a leased database or release it; the error's lease cleanup gives its `step`                                                     |

The daemon's own `sdk_unsupported` (426: this SDK is older than the daemon
accepts) and `client_unsupported` (426: the server needs a newer daemon) are
passed through unchanged. Each version code names the side that is too old:
the daemon (`daemon_unsupported`), the SDK (`sdk_unsupported`), or the
client as the server sees it (`client_unsupported`).

## Version negotiation

Every call sends `Litebackup-SDK-Version: <language>/<version>`, such as
`go/2.0.0`, `typescript/2.0.0`, `python/2.0.0`, `ruby/2.0.0`, `php/2.0.0`, or
`rust/2.0.0`. Every answer carries
`Litebackup-Client-Version`, the daemon's version, which the client records.

The first call that needs the daemon starts it when nothing listens on the
session's socket and then sends `GET /v1/status/get?limit=1`; creating a
client starts and asks no daemon (Go's `Connect` included), except Rust's
`connect().await`, which starts the daemon when it may launch one and then
probes the socket; with an explicit socket it only probes, and fails when
nothing listens there. When the answer's
`Litebackup-Client-Version` is missing or older than the SDK's minimum
daemon version (2.0.0), that call fails with `daemon_unsupported`. The
message names both versions and, in the same words in every SDK
(`version/older.json`), requires upgrading the server and all clients together.
For a reported version before 2.0.0, a 1.x daemon, it also says that
Litebackup 2.0.0 does not work with 1.x daemons and does not upgrade data
written by 1.x, so the installation starts fresh; a daemon that reports no
version, or a 2.x daemon below a later minimum, gets the message without that
sentence (`version/missing.json`).
Version comparison is numeric per dotted part and ignores any `-suffix`.

Every later answer is checked the same way, before its status is mapped to
an error and before its body is decoded, so a daemon replaced by an older one
behind the same socket is never misread. By then the request has been sent,
and the daemon may have acted on it: the call raises `daemon_unsupported`
with a message that says so after its first sentence, and the caller cannot
assume the operation did or did not happen
(`version-every-response/later-response.json`).

## Timeouts and cancellation

- A call with a server-side `timeout` gets a client-side deadline of that
  timeout plus 30 seconds, so the daemon's own `timeout` answer arrives first.
  An event long-poll's deadline is its wait plus 30 seconds.
- A call without a timeout has no client-side deadline. It ends when the
  daemon answers or the caller cancels.
- Cancellation (a Go context or a TypeScript `AbortSignal`) stops only the
  local wait. The error is `cancelled`, and its message says the daemon may
  still finish the operation: an acquire may still take the lock, and a
  release may still release it. In async Python, cancelling the task raises
  `asyncio.CancelledError` unchanged, as asyncio code expects; the sync Python
  client has no cancellation, so the lifecycle fixtures with `cancel` run
  only against async clients. Ruby and PHP have no async client, so their
  runners skip them, as the sync Python client does.
- Rust calls are async, and dropping any call's future stops its wait, with
  no error, as the daemon may still finish the operation. A pool lease also
  takes a `litebackup::Cancellation` in `LeaseOptions::cancellation`, which gives
  `cancelled` exactly as a TypeScript signal does, so the Rust runner runs
  the lifecycle fixtures with `cancel`. A dropped lease future counts as a
  cancelled call: the pool keeps its lease, and the release that ends it
  offloads nothing.
- When a client-side deadline passes before the daemon answers, the error is
  `timeout` with status 0, and its message says the daemon may still finish.

## Retries

Only readonly calls are retried, and only by watchers: `events.watch` and
failovers retry a failed event long-poll with backoff from 250 ms up to 10 s,
and stop on `sdk_unsupported` and `daemon_unsupported`, which no retry
fixes: a daemon replaced at the socket by an older one is reported, not
waited out. A watch also ends on `closed`, `cancelled`,
`invalid_argument`, and `cursor_expired` (410: the cursor is older than the
oldest event the daemon keeps), raising that error without retrying the
cursor. A failover never ends on `cursor_expired`: it reports the error, takes
a fresh cursor at the end of the log (`after_event_id: -1`), then reads its database's
role and reports a role change it missed, and follows from the fresh cursor.
The cursor is read before the role and kept while a failed role read is
retried with the same backoff, so no event after it is lost. Acquire, release,
start, stop, restore, revert, shutdown, sync, offload, and launch are never
retried. A GET whose reused pooled connection turns out to be closed before
any answer arrives is sent once more on a new connection, and only once, in
every SDK: the request never reached the daemon. Concurrent launches need no
retry: `litebackup launch` takes the session's launch lock, so one daemon
starts.

## Failover roles

A failover's role is `origin`, `replica`, or `unknown`. The daemon reports
only the first two; the SDKs set `unknown` themselves (Go `RoleUnknown`,
TypeScript `Role.unknown`, Python `Role.UNKNOWN`, Ruby
`Litebackup::Role::UNKNOWN`, PHP `Role::Unknown`, Rust `Role::Unknown`), and
`IsOrigin()`, `isOrigin`, `is_origin`, `origin?`, PHP's `isOrigin()`, and
Rust's `is_origin()` are false while it holds. A `denied` event newer than the
last role read, and a role read whose state is `conflicted`, make it
`unknown`: the daemon refused this machine's file, and the failover stays
conflicted there until it is started again with `discard_local` or stopped.
The role a start reports is the status role of the answer's `database`, as a
role read's is: `unknown` while it is draining or conflicted, as when the
failover started before the server answered, or before the daemon confirmed
its lock after a pause or a lapsed lease.

- The role callback (`OnRoleChange`, `on_role_change`, `onRoleChange`) gets
  a `Role` and first hears the role the
  start answered, once, on the follower: TypeScript on the next turn of the
  event loop, Go, sync Python, and Ruby possibly before the start returns, and
  PHP in its first `follow()`, which reports `unknown` instead when that role
  is past the 15 s confirmation limit. Then it hears every change.
- A role change comes only from a `role_changed` event's `role` field. An
  event without one is ignored: no role is read from its message, and no
  callback or notice runs (`failover/role-changed-without-role.json`).
- A callback that raises or throws is caught. Its error goes to
  `on_error`, and an error `on_error` itself raises is dropped. Following
  goes on, the role stays as the event set it, and the failure never ends
  the process or makes stopping the failover or closing the client fail
  (`failover/callback-raises.json`,
  `failover/callback-and-on-error-raise.json`).
- Rust has no callbacks: its follower reports to an ordered stream,
  `failover.notices()`, handed out once, whose items are
  `FailoverNotice::Role`, `FailoverNotice::Denied`, and
  `FailoverNotice::Error`, starting with the role the start answered. Notices
  are never merged, and dropping the stream does not stop following.
  `role()` reads the role with its confirmation time, so it reports
  `unknown` 15 s after the last confirmation even if the follower stalls.
- A failover long-poll waits 10 s. The role is confirmed whenever the daemon
  answers a long-poll or a role read. Every follower read has a client-side
  deadline 15 s after the last confirmation (after the read's start once the
  role is unknown); one it ends is `timeout` with status 0.
- A read the daemon did not answer, any error with status 0
  (`connection_failed`, `timeout`, `daemon_unsupported`), makes the role
  `unknown` at once. A failed read the daemon answered keeps the role until
  15 s have passed after the last confirmation, and the backoff wait never
  runs past that; then the role is `unknown`. 15 s is the default lease
  renewal interval, a quarter of the default 60 s lease duration another
  machine waits out before it takes over. `sdk_unsupported`,
  `daemon_unsupported`, and `closed` end following and make the role
  `unknown` too.
- PHP has no threads, so a PHP failover is followed only inside
  `follow(seconds)`, which reads in the calling process and runs the
  callbacks there. Outside it nothing confirms the role, so `role()` reports
  the last confirmed role only for 15 s after its confirmation and `unknown`
  after that: a process that does not follow never reports a stale origin. A
  `follow()` that starts more than 15 s after the last confirmation reads the
  log's end and the role, as after an unknown role, before it trusts origin.
- Once the role is `unknown`, the follower reads the log's end
  (`after_event_id: -1`), then the database's role, then the log's end again and,
  without waiting, the events up to that second end, however many pages,
  ignoring later ones. When one of them changed the database's role, the role
  read may predate it, so the follower reads the role again and looks again,
  until a look finds no role change; a look whose cursor expired starts over
  from a fresh log end. Then it reports the role. It keeps its cursor: the next long-poll hands
  over refusals made meanwhile, reported without changing the role, and
  skips `role_changed` events up to the end it looked at, because the role
  read holds them. A failover whose
  cursor expired reads its role the same way.
- Stopping a failover, or closing its client, makes its role `unknown`
  without a role callback, including when a closing client ends a read
  with `closed` before the follower stops.

## Close

Closing a client releases its connections and stops its event watches and
failover followers. It never shuts the daemon down, never stops a failover on
the daemon, and never releases an acquired database. Calls after close fail
with `closed`.

In Go, `Client.Close` waits for every failover follower to exit, including
callbacks in progress. From a failover callback it cancels all followers
without waiting for any of them, so callbacks can close their own client
without waiting on themselves or on another callback closing the client.
A later or concurrent close outside a callback still waits for the followers.

Go's `Pool.Close` refuses new calls, waits for active calls and idle cleanup,
then releases leased databases and closes open handles. Outside an
`OnReleaseError` callback it also waits for all release-error callbacks.
A callback may close its own pool; that close skips waiting for callbacks.
Never close a pool from inside a `Use` or `Lease` call, which it would wait for.
There is one shutdown attempt: whichever close reaches cleanup first supplies
its context, and every close returns the same joined shutdown error (or nil),
including concurrent and later callers. A `lease_cleanup_failed` error therefore
remains observable even when a callback performed shutdown. A later close
does not retry cleanup; use `Release` to retry a failed lease release.

The implementations currently differ in these lifecycle details:

| SDK          | Client close                                                      | Pool close                                                                                                                                          |
| ------------ | ----------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| Go           | Joins followers except from a follower callback                   | Joins release-error callbacks except from a callback; all closers share the shutdown result                                                         |
| TypeScript   | Signals followers to stop without joining their tasks             | A second close returns immediately; it does not share cleanup failures                                                                              |
| Python sync  | Joins captured followers, skipping the current follower thread    | A second close returns immediately; release-error callback threads are not joined                                                                   |
| Python async | Stops and awaits followers, skipping the current task             | Closes through one shielded task; concurrent callers and retries after failure observe its result; release-error callbacks are scheduled separately |
| Ruby         | Joins captured followers, skipping the current follower thread    | A second close returns immediately; release-error callback threads are not joined                                                                   |
| PHP          | Following is cooperative; there is no background follower to join | A second close returns immediately; an active use or lease prevents close                                                                           |
| Rust         | Cancels the shared client lifetime without joining follower tasks | A second close returns immediately; the first cleanup continues if its waiting future is dropped                                                    |

Python sync and Ruby remove stopped followers from their client registry
before the follower thread exits. A later or concurrent close therefore does
not have Go's guarantee of joining every still-exiting follower. Their
callback close skips only its own thread, whereas Go skips joining all
followers when called from any follower callback.

## Binary resolution

When nothing listens on the session socket, the SDK starts the daemon with
`litebackup launch --session <session>`, using the first of:

1. the explicit override: the client option (`BinaryPath`, `binaryPath`,
   `binary_path`), then `LITEBACKUP_PATH`;
2. the bundled binary: the npm platform package, the wheel's
   `litebackup/_bin/litebackup`, or the platform gem's
   `lib/litebackup/bin/litebackup`, which is no gem executable, so installing
   it puts no `litebackup` command on `PATH` (Go, PHP, and Rust bundle none:
   Composer has no platform packages, and the binary is over the crates.io
   size limit);
3. the installed command: `litebackup` on `PATH`, then `~/.local/bin/litebackup`.

When none exists, the error is `binary_not_found` with the install command.
An explicit override that names no file is `binary_not_found` too, naming the
path; it never falls back to a bundled or installed binary. One that exists
but cannot run, such as a script whose interpreter is missing, or one behind a
directory this user may not enter, fails as `launch_failed`; for a missing
interpreter the message names the script's first line, not a missing file.
An explicit socket path never launches anything. Nothing is downloaded at
runtime.

## Credentials

A machine has one credential: `LITEBACKUP_API_KEY`, or the client option
(`APIKey`, `apiKey`, `api_key`), which overrides it. An empty option is no
credential in TypeScript, Python, Ruby, PHP, and Rust, whatever the variable holds; Go reads the
variable when `APIKey` is empty. Its value is an API key
or a join token, then `@` and the server's address
(`litebackup_join_...@your-instance.litebackup.cloud`). Every credential is
`litebackup_<type>_<id>_<secret>`: exactly four parts separated by `_`, the
type a lowercase word, the ID a canonical lowercase UUIDv7, and the secret
64 lowercase hexadecimal digits. The SDK parses it strictly, as the daemon
does, and tells the two apart by type: `join` is a join token, `key` an API
key. An invite token (`invite`), any other type, a value that is not in that
form, or one without the address (a host, or an `http://` or `https://` URL
of one) is `invalid_argument` before anything runs, and the message never
repeats the value. The fixtures in `testdata/contract/credentials/` are the
cases every SDK runs, and each refused case gives the exact message, which
every SDK and the daemon say in the same words. White space around the
value, as Unicode defines white space, is ignored, and an empty value is
none.

All six SDKs use the daemon for network traffic to the backup server. The
daemon requires verified TLS 1.3 with hybrid key exchange. To use an explicit
`http://` address on an isolated development network, pass
`LITEBACKUP_DEVELOPMENT_HTTP=true` in the daemon environment. The credential
fixtures set `development_http` for these cases.

The SDK passes the credential to `litebackup launch` and to foreground
backups as `LITEBACKUP_API_KEY`. The daemon decides when it starts:

- with no credential, it uses the key it saved for the session;
- with the credential it saved (the same address, and the same API key or
  the join token its key came from), it uses the saved key and sends
  nothing;
- with any other credential, it exchanges a join token for a new key of the
  machine, or takes an API key as it is, and saves it in place of the old
  one, unless the client holds a write lock: then the launch refuses it with
  `drain_required` before it sends or saves anything, and the SDK raises
  that code (`CodeDrainRequired`, `ErrorCode.drainRequired`,
  `ErrorCode.DRAIN_REQUIRED`, `Litebackup::ErrorCode::DRAIN_REQUIRED`,
  `Litebackup\ErrorCode::DrainRequired`, `litebackup::ErrorCode::DrainRequired`)
  with the launch command's message. A shutdown
  with the current credential releases the locks first.

A daemon that is already running keeps its key until it restarts. A
foreground backup uses another credential for its job only and saves
nothing.

## Pagination and events

- Every socket list pages with an opaque cursor: a page takes `cursor` and
  `limit` and returns `next_cursor`, null on the last page. Database pages
  (`databases.page`) send `limit` (100 unless set) and `cursor` once one is
  given; `databases.list` passes each page's `next_cursor` as the next
  `cursor`, yields each item, and ends when it is null. `backups.list` reads
  every page the same way with `limit` 1000 and yields every rule, and
  `replicas.list` reads every page with `limit` 1000 and returns every prefix
  replica and every replica together, in the daemon's order. Status pages
  (`session.status`) take the same `cursor` and `limit`. `events.page`
  takes `cursor` as well as `after`, never both, an explicit `after` of 0
  included (`invalid_argument` before anything is sent); an empty cursor is
  no cursor. A cursor is a previous page's next cursor, opaque to the
  caller. An SDK encodes it today as the page's `next_event_id` in decimal
  and sends it as `after_event_id`, and may change that encoding; the
  watchers follow `after` as below. Every SDK accepts the same cursors:
  the decimal digits of an integer from 0 to 2^63−1, with no sign, space,
  or leading zero. Anything else is `invalid_argument` before anything is
  sent, and the cursor is sent exactly as given, with no rounding, a
  cursor of `0` included (`after_event_id=0`); an `after` of 0 is the
  daemon's default and is not sent.
  `events.page` always returns a next cursor, `next_event_id` in decimal,
  even for a page without events: the page from `after: -1` holds none,
  and its cursor reads on from the end of the log as it was then. The
  answer must carry `next_event_id` (the spec requires it): an answer
  without it is `invalid_response`, never a cursor of `0`, which would
  read the log again from its oldest event. A watch treats it as any
  other failed long-poll.
  TypeScript event IDs and positions are numbers, so they stop at
  `Number.MAX_SAFE_INTEGER` (2^53−1): an `after` above it is
  `invalid_argument` before anything is sent, and an event `id` or
  `next_event_id` above it in the daemon's answer is `invalid_response`, in
  pages, watches, and failovers, never a rounded ID. A cursor is text, so
  TypeScript sends any cursor up to 2^63−1 exactly; only the answer's
  position must fit.
- Version pages (`databases.versions_page`) take the same `cursor` and
  `limit`, and `databases.versions` takes `cursor` too, as the wire has no
  version-number position. `databases.versions` passes each page's
  `next_cursor` as the next `cursor` and ends when it is null or empty, when
  it equals the cursor just sent, when a page is empty, or when the
  requested limit is reached. Each page asks for what remains of the
  requested limit, at most 1000, the daemon's largest page, and without a
  limit for the daemon's default of 100. A limit of 0 yields nothing and
  sends nothing.
- A version the primary bucket holds carries `archived`, when the server
  recorded its object. A version synced between archive passes has no
  `archived`: it restores from the server's disk only until history pruning
  removes it.
- Events are the one list that does not page by cursor: an event's ID is
  its position. `events.page` takes `after_event_id`, `wait_millis`, and
  `limit`, and returns `next_event_id`, the newest ID the page reached.
- Event watches send `after_event_id` (omitted when 0) and `wait_millis`
  (30 s unless set). `types` left out (none, or nil in Go) follows every
  type; an empty `types` is `invalid_argument` before anything is sent. A
  watch from `after_event_id: -1` starts at the end of
  the log: the first answer has no events and its `next_event_id` is the
  newest ID. The watch moves to the largest of the event IDs seen and the
  page's `next_event_id`. A watch ends when the caller stops iterating or
  cancels.
- An `after_event_id` older than the oldest event the daemon keeps is
  answered with 410 `cursor_expired`. A watch ends with that error, without
  retrying, and the caller chooses where to start again: `after_event_id: -1`
  for the log's end. A failover resumes at the log's end and re-reads its
  role instead (see Retries).

## Pools and leases

A pool keeps databases open between calls. A lifecycle fixture creates a pool,
runs one lease, then closes the pool:
`acquire → open → work → sync (with durability) → close → release`.

```text
create(path)            when path is given and nothing is there: an empty file, and its directory
acquire(name, path, acquire options)    the first lease of the name only
open(path)              adapter: open the existing file, never create one
work(connection)        the caller's code
sync(name)              after successful work with durability; bucket then waits for this version in the bucket
close(connection)       adapter: roll back an unfinished transaction, then close
release(name, durability, offload, timeout_millis: what close left of the cleanup timeout)
```

`close` and `release` run when the lease ends: `idle_release` runs out (a
minute by default), `release(name)`, or closing the pool. A later call on a
lease first reads the database's status and fails with `lock_lost` when this
machine no longer holds it. A fixture's `expect.raised` are the lease call's errors and
`expect.close_raised` the pool close's.

- `require_existing` defaults to false: when `path` is given and no file is
  there, the first lease creates an empty file (and missing directories)
  before acquiring. The daemon treats an empty file as no copy: it becomes a
  new database when the server has none and is replaced by the server's head
  otherwise. With it, the acquire sends `require_existing` as the wire's
  `existing`, and a database neither
  the server nor this machine has fails with `not_found`.
- `durability` is `server` or `bucket`; any other value is `invalid_argument`
  before anything is created. With it, a call that succeeded syncs and
  returns once the server, or the bucket, holds the version. The release that
  ends the lease waits for it too, `server` when omitted.
- `offload` defaults to false, and the release requests it only when the last
  call succeeded: its work returned and, with `durability`, its sync and wait
  for that durability finished. A failed or cancelled call, a failed
  durability wait included, keeps the lease and its local copy. A call counts
  as cancelled when the caller's signal, context, task, or Rust token was
  cancelled by the time the work returns, even if the work returned normally;
  the lease then raises `cancelled` (in async Python, the `CancelledError`).
- `cleanup_timeout` is finite, 10 minutes by default, and set on the pool.
  Close and release share one deadline of that length, which starts when the
  release does and is unaffected by the caller's cancellation. The release's
  `timeout_millis` is what close left, rounded to milliseconds and at least 1.
- A lost lock is found by the next call's status read: that call raises
  `lock_lost` without running its work, and the call after it acquires again.
- Built-in adapters roll back unfinished transactions and never commit. Work
  that wants its changes kept commits them.
- PHP has no threads, so its idle close and idle release are cooperative:
  they run at the start of each pool call and in `close()`, and an idle
  worker that makes no call keeps its lease until it calls, closes, or exits.
  Under PHP-FPM a pool lasts its request. `exit` and an execution-time fatal
  error skip `finally`, so a PHP pool marks a lease call unfinished before
  its work runs and finished only after its work and durability wait, and a
  shutdown function releases a lease whose call never finished without
  offload. SIGTERM and SIGKILL run no shutdown function, and the daemon keeps
  renewing its session, so a lease such a process held stays acquired until
  `litebackup release NAME`, a release from another process, or a session
  shutdown ends it. PDO has no `close()`: the PDO adapter checks that
  nothing else holds the connection, and a statement or variable that does
  makes the close fail, so the lease is not released.
  After an execution-time fatal error the shutdown function runs with the
  work's frame still holding its PDO connection, so that close fails and the
  lease stays acquired too; the SQLite3 adapter closes its database itself
  and releases.

Failures:

| What fails | Calls made                                                | Raised by the lease                                                                         | Raised by closing the pool             |
| ---------- | --------------------------------------------------------- | ------------------------------------------------------------------------------------------- | -------------------------------------- |
| acquire    | acquire                                                   | the acquire error                                                                           | nothing                                |
| open       | acquire, open, release without offload                    | the open error, grouped with the release's `lease_cleanup_failed` if the release failed too | the release again, if it failed        |
| work       | acquire, open, work; close, release without offload       | the work error                                                                              | a cleanup failure, if there was one    |
| sync       | acquire, open, work, sync; close, release without offload | the sync error                                                                              | a cleanup failure, if there was one    |
| close      | acquire, open, work, close; **no release**                | nothing                                                                                     | `lease_cleanup_failed` for the close   |
| release    | acquire, open, work, close, release                       | nothing                                                                                     | `lease_cleanup_failed` for the release |

A close failure never releases or offloads: a connection may still be open, and
releasing would let another machine write while this one still can. The local
file is left as it is, still acquired. The error's code is
`lease_cleanup_failed`, and its lease cleanup (a `LeaseCleanup`) holds
`step: close`, `name`, `path`, and `acquired: true`; its message gives the
recovery: close every connection, then call `release`. A release failure's
lease cleanup holds `step: release`, `name`, `path`, and `durability`.
Each `lease_cleanup_failed` error carries the underlying error as its
cause.

When more than one error is raised, the first is the one that ended the work
(the open or work error) and the rest follow in step order: Go returns
`errors.Join(...)`, TypeScript throws an `AggregateError`, Python raises an
`ExceptionGroup`, and Ruby and PHP, which have none, raise a
`Litebackup::ErrorGroup` and a `Litebackup\ErrorGroup` whose `errors` hold
them; that `ErrorGroup` has no code and does not extend the SDK's error
type. Rust names each case: an open error grouped with its release is
`LeaseError::Open { error, release_failure }`, and closing the pool fails
with a `PoolCloseError { errors }`. A call with one error raises that error alone.

A fixture may carry `skip: {language: reason}` where a language's conventions
differ: Go's zero values mean defaults, so a Go `Limit` or `CleanupTimeout` of
0 cannot mean zero. Rust's `Duration` and `u32` umask cannot be negative, so
`requests/acquire-negative-timeout.json` and
`requests/restore-umask-negative.json` carry `skip.rust`.

## Startup and shutdown in framework integrations

Every framework integration (the Rails Railtie, Laravel and Symfony, the
Django app and FastAPI's `backup_lifespan`, the Node helpers, Go's, and
Rust's) takes two options, in the language's spelling, besides the paths it
registers with `backups.start`:

- `acquire`: databases to acquire at startup, in order, as name and path pairs.
  Each is acquired before the app opens a database, with a lock timeout of
  five minutes, so a new instance waits out the lease of a predecessor that
  stopped without a drain, and otherwise the acquire defaults: a database
  neither the server nor this machine has is created, an empty file at its
  path. A refused acquire fails the startup with the daemon's error, so the app
  never serves from a database it does not hold.
- `drain_on_shutdown` (default false): when the framework shuts down, or on
  SIGTERM where the language can run code then, the integration first lets the
  app stop serving and close its databases, then calls `session.shutdown()`
  with its defaults. The drain syncs every database the session holds,
  releases its lock, and stops the daemon. A drain that names failures is
  reported as an `unavailable` error,
  `drain incomplete: <name>: <code>: <message>; ...`, as `litebackup drain`
  reports it, and the process still exits. It is off by default because a
  drain stops the session's daemon, which other processes may share.

Under `litebackup run`, `LITEBACKUP_SESSION` names run's own session and
daemon, and run drains after the app exits. An integration's drain followed
by run's is harmless: the second finds no lock to release and succeeds.

PHP runs no shutdown function on SIGTERM (see Pools and leases), so the PHP
integrations drain only when the framework itself shuts down, as a queue
worker or a console command does; PHP-FPM and other servers stopped with a
signal use `litebackup run` instead. The `integrations/` fixtures give the
requests each phase sends and the error it raises.

## Status summary

`GET /v1/status/get-summary` returns `total` and one count for each public database
state: `pending_count`, `syncing_count`, `retrying_count`, `synced_count`,
`waiting_count`, `offloading_count`, `offloaded_count`, `stopped_count`,
`conflicted_count`, and `error_count`. Every count is present,
including zero, and their sum is `total`. It uses the same classification as
paged status, including local changes already observed by the daemon. It
does not scan database files or guarantee that an unobserved write is backed
up; use database sync for that guarantee. Counts describe one observation,
so separately requested pages can differ while databases change. The call
takes no paging arguments and makes one request without retries.
