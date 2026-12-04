# Changelog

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

- **Startup and shutdown.** Framework integrations take `acquire` to acquire databases before the app opens them and `drain_on_shutdown` to drain when the app stops; Go and TypeScript have `Lifecycle` with `Start` and `Shutdown`, and Rust has `startup::start` and `startup::shutdown`.
- **Changed.** Acquire creates a database that neither the server nor the machine has; pass `existing` to refuse it instead, as pools with `require_existing` now do.

## 1.18.0

- **Changed.** Run the 1.18.0 daemon with any SDK to require TLS 1.3 with hybrid key exchange. Set `LITEBACKUP_DEVELOPMENT_HTTP=true` to connect to a plaintext development server.

## 1.17.0

- **Server durability.** After committing a write, use sync with server durability to wait for a recoverable copy on the server. A timeout leaves durability unknown, and you can retry the wait.

## 1.16.0

- **Continuous backups.** Pass a list of exclusion patterns when starting a rule to skip matching files and directories.

## 1.15.0

- Bundles Litebackup 1.15.0.

## 1.14.0

- **Bundled CLI.** Includes Litebackup 1.14.0 with the optional machine-wide Live SQL setting.

## 1.13.0

- **Bundled CLI.** The SDK packages include Litebackup 1.13.0 on supported platforms.

## 1.12.0

- **Fresh installs only.** Use the SDK with a Litebackup 1.12.0 client and server.

## 1.11.1

- **SQL workbench.** The bundled Litebackup CLI includes column search and cell copying in the terminal.

## 1.11.0

- **Fresh installs only.** Use the 1.11.0 SDK with a fresh Litebackup 1.11.0 server and client.
- **Changed.** SDK errors expose additional server response fields as `attributes` (`Attributes` in Go).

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
