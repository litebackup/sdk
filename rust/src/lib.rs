//! Back up, replicate, and restore SQLite databases with Litebackup from a
//! Rust program. The client talks to the litebackup daemon of a session over
//! its unix socket, as the `litebackup` command does, and starts the daemon
//! when it is not running, with the credential in `LITEBACKUP_API_KEY`.
//!
//! ```no_run
//! # async fn example() -> litebackup::Result<()> {
//! let client = litebackup::Client::builder().connect().await?;
//! client
//!     .backups()
//!     .start("/var/lib/app/main.sqlite", litebackup::StartBackupOptions::default())
//!     .await?;
//! # Ok(())
//! # }
//! ```
//!
//! The client groups its calls: [`backups`](Client::backups),
//! [`databases`](Client::databases), [`failovers`](Client::failovers),
//! [`replicas`](Client::replicas), [`events`](Client::events), and
//! [`session`](Client::session). Every call is async on tokio, and a call
//! made outside a tokio runtime fails with `invalid_argument` instead of
//! panicking. Dropping a call's future stops waiting for the daemon, which
//! may still finish the operation. Optional settings are options structs
//! built from `Default` with setters, so new settings never break a caller:
//!
//! ```no_run
//! # async fn example(client: &litebackup::Client) -> litebackup::Result<()> {
//! use std::time::Duration;
//!
//! let options = litebackup::AcquireOptions::default()
//!     .path("data/agents/42.sqlite")
//!     .lock_timeout(Duration::from_secs(30));
//! client.databases().acquire("agents/42.sqlite", options).await?;
//! # Ok(())
//! # }
//! ```
//!
//! Results are values: durations are [`std::time::Duration`] (a lease that
//! may run out, [`jiff::SignedDuration`]), times [`jiff::Timestamp`], and
//! every field with a fixed set of values an enum to `match`, such as
//! [`Role`] and [`DatabaseState`], whose `Unrecognized` variant holds a value a
//! newer daemon sends.
//!
//! The crate bundles no litebackup binary. It finds one through
//! `LITEBACKUP_PATH`, then `litebackup` on `PATH`, then
//! `~/.local/bin/litebackup`; install it with
//! `curl -fsSL https://litebackup.com/cli.sh | bash`.
#![deny(missing_docs, unsafe_code)]

mod adapter;
mod binary;
mod cancellation;
mod child;
mod client;
#[cfg(test)]
mod contract_tests;
mod credential;
mod environment;
mod error;
mod failover;
mod foreground;
mod generated;
mod groups;
pub mod integrations;
mod launch;
mod model_fields;
mod options;
mod page;
mod paths;
mod pool;
mod readiness;
pub mod startup;
mod transport;
mod umask;
mod wire;

pub(crate) use generated::models;

pub use adapter::{Adapter, CloseError};
pub use cancellation::Cancellation;
pub use client::{Client, ClientBuilder};
pub use error::{BoxError, Error, LeaseCleanup, LeaseCleanupStep, Result};
pub use failover::{Failover, FailoverNotice, FailoverNotices, FailoverOptions, Failovers};
pub use generated::models::{
    AcquireDecision, AcquireResult, ArchivedVersion, BackupRule, DatabaseState, DatabaseStatus, DrainFailure,
    Durability, ErrorCode, Event, EventType, FailoverStatus, FullScanCount, PrefixReplica, ReadinessReason,
    ReleaseResult, ReplicaList, RestorableVersion, RestoreResult, RevertResult, Role, ShutdownResult, Status,
    StatusSummary, StopBackupResult, SyncedState, WatchMethod, WriteProtection, Writer,
};
pub use groups::{
    AcquireOptions, BackupOnceOptions, Backups, Databases, EventPageOptions, Events, MAXIMUM_LATENCY, OffloadOptions,
    ReleaseOptions, Replicas, RestoreOptions, RevertOptions, Session, ShutdownOptions, StartBackupOptions,
    StartPrefixReplicaOptions, StartReplicaOptions, SyncOptions, VersionsOptions, WatchOptions,
};
pub use page::{Page, PageOptions};
pub use pool::{
    DEFAULT_CLEANUP_TIMEOUT, DEFAULT_IDLE_RELEASE, DEFAULT_OFFLOAD_IDLE_CLOSE, LeaseError, LeaseOptions, Pool,
    PoolCloseError, PoolOptions, ReleaseErrorCallback,
};
pub use readiness::{WriterReadiness, WriterReadyOptions};

/// The version sent with every call, the package's own. Daemons refuse SDKs
/// older than their minimum with `sdk_unsupported`.
pub const VERSION: &str = env!("CARGO_PKG_VERSION");

/// The oldest daemon this SDK talks to. Connecting to an older one fails with
/// `daemon_unsupported`.
pub const MINIMUM_DAEMON_VERSION: &str = "2.0.0";

#[cfg(test)]
mod nullable_test;
