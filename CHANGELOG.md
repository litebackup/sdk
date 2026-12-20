# Changelog

## 2.1.3

- **Compatibility.** The 2.1.3 SDKs work with Litebackup clients from 2.0.0 onward.

## 2.1.2

- **Compatibility.** The 2.1.2 SDKs work with Litebackup clients from 2.0.0 onward.

## 2.1.1

- **Compatibility.** The 2.1.1 SDKs work with Litebackup clients from 2.0.0 onward.

## 2.1.0

- **Compatibility.** The 2.1.0 SDKs work with Litebackup clients from 2.0.0 onward.

## 2.1.0-beta.1

- **Compatibility.** The 2.1.0 beta SDKs work with Litebackup clients from 2.0.0 onward.

## 2.0.0

- **Requires litebackup client 2.0.0, installed fresh.** Install the server first, then the client,
  then the SDKs, because the 2.0.0 SDKs answer a client older than 2.0.0 with `daemon_unsupported`
  and the 2.0.0 client refuses earlier SDKs.
- **Changed.** Every SDK has a new 2.0 surface with the same groups and operations in each language
  and no alias for an old name, and
  [the SDK API](https://github.com/litebackup/sdk/blob/v2.0.0/docs/sdk-api.md) lists every change.
- **Changed.** The Go module is `github.com/litebackup/sdk/v2`.
- **Changed.** Every SDK has one error type with a code check, such as
  `litebackup.IsCode(err, litebackup.CodeLockUnavailable)` in Go, and results hold typed durations
  and times and constants for roles, states, event types, and error codes.
- **Writer readiness.** `writerReady` (`WriterReady` in Go, `writer_ready` in Python, Ruby, and
  Rust) answers whether this machine may take a write now, with the reason when it may not, and
  Go's `HealthHandler` serves the same answer as an `http.Handler`.
- **New.** `databases.tryAcquire` returns nothing while another machine holds the lock, and
  `databases.sync` with `durability: bucket` returns once your bucket holds the version it synced.
- **Events.** `events.page` returns a next cursor on every page, also at the end of the log, and
  `after` together with `cursor`, or an empty list of event types, is `invalid_argument`.
- **Changed.** Watches and failovers end with `daemon_unsupported` when the client is older than
  the SDK requires.
- **Go.** `EventPageArgs.After` is an `*int64` and `VersionsArgs.Limit` an `*int`, where `nil`
  leaves the option out.
- **Removed.** Release lookup and generated protocol types are no longer part of any SDK.
- **Requirements.** Rust needs `serde_json` 1.0.157 or later, PHP needs a 64-bit PHP, and in
  TypeScript an event ID above `Number.MAX_SAFE_INTEGER` is `invalid_response`.

## 1.22.0

- **Requirements.** Works with client 1.22.0 or later.
- **Changed.** `sync(name)` always backs the database up now and returns once the server has it; it
  no longer takes a durability option, so remove `durability` from your sync calls. Leases,
  releases, offloads, and drains keep theirs.
- **Backup latency.** `backups.start` takes a `latency` option, from 1 millisecond to a day, for how
  long a change may wait before it is backed up; without it the server's backup latency applies.
- **Fixed.** A failover start reports the role `unknown`, not `origin`, while the daemon has not yet
  confirmed this machine's write lock, as after a pause, until a role change or role read says
  otherwise.
- **Changed.** A database status's full-scan counts (`fullScans`, `full_scans`, `FullScans`) are
  null unless the status read asked for them.

## 1.21.3

- **No changes.** Published with litebackup client 1.21.3; works with client 1.19.0 or later.

## 1.21.2

- **No changes.** Published with litebackup client 1.21.2; works with client 1.19.0 or later.

## 1.21.1

- **No changes.** Published with litebackup client 1.21.1; works with client 1.19.0 or later.

## 1.21.0

- **No changes.** Published with litebackup client 1.21.0; works with client 1.19.0 or later.

## 1.20.0

- **No changes.** Published with litebackup client 1.20.0; works with client 1.19.0 or later.

## 1.19.0

- **Startup and shutdown.** Framework integrations take `acquire` to acquire databases before the
  app opens them and `drain_on_shutdown` to drain when the app stops; Go and TypeScript have
  `Lifecycle` with `Start` and `Shutdown`, and Rust has `startup::start` and `startup::shutdown`.
- **Changed.** Acquire creates a database that neither the server nor the machine has; pass
  `existing` to refuse it instead, as pools with `require_existing` now do.

## 1.18.0

- **Changed.** Run the 1.18.0 daemon with any SDK to require TLS 1.3 with hybrid key exchange. Set
  `LITEBACKUP_DEVELOPMENT_HTTP=true` to connect to a plaintext development server.

## 1.17.0

- **Server durability.** After committing a write, use sync with server durability to wait for a
  recoverable copy on the server. A timeout leaves durability unknown, and you can retry the wait.

## 1.16.0

- **Continuous backups.** Pass a list of exclusion patterns when starting a rule to skip matching
  files and directories.

## 1.15.0

- Bundles Litebackup 1.15.0.

## 1.14.0

- **Bundled CLI.** Includes Litebackup 1.14.0 with the optional machine-wide Live SQL setting.

## 1.13.0

- **Bundled CLI.** The SDK packages include Litebackup 1.13.0 on supported platforms.

## 1.12.0

- **Fresh installs only.** Use the SDK with a Litebackup 1.12.0 client and server.

## 1.11.1

- **SQL workbench.** The bundled Litebackup CLI includes column search and cell copying in the
  terminal.

## 1.11.0

- **Fresh installs only.** Use the 1.11.0 SDK with a fresh Litebackup 1.11.0 server and client.
- **Changed.** SDK errors expose additional server response fields as `attributes` (`Attributes` in
  Go).

## 1.10.2

- **No changes.** Published with litebackup client 1.10.2; works with client 1.10.0 or later.

## 1.10.1

- **No changes.** Published with litebackup client 1.10.1; works with client 1.10.0 or later.

## 1.10.0

- **Requires litebackup client 1.10.0.** Upgrade the SDKs with the server and clients.
- **Status summary.** `session.summary()` (`StatusSummary` in Go) counts your databases by state.

## 1.9.0

- **Requires litebackup client 1.9.0, installed fresh.**
- **Changed.** Credentials, errors, nullable fields, and list paging have a new form.
- **Database status** reports `offloading` while a local copy is being removed.
- **Go** requires Go 1.27.

## 1.8.0

- **Requires litebackup client 1.8.0.** The APIs are unchanged.

## 1.6.0

- **Requires litebackup client 1.6.0.**
- **Changed.** The failover event `refused` is now `denied`.

## 1.5.0

- **Requires litebackup client 1.5.0.**
- **Changed.** Status fields are named for their events, and `rate_limited` is a new error code.

## 1.4.0

- **No changes.** Published with litebackup client 1.4.0.

## 1.3.0

- **Ruby, PHP, and Rust SDKs.** On RubyGems, Packagist, and crates.io.

## 1.2.0

- **No changes.** Published with litebackup client 1.2.0.

## 1.1.0

- **First release.** SDKs for TypeScript, Python, and Go.
