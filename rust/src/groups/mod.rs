//! The client's groups of calls: `client.backups()`, `client.databases()`,
//! and the others.

mod backups;
pub(crate) mod databases;
mod events;
mod replicas;

pub use backups::{BackupOnceOptions, Backups, MAXIMUM_LATENCY, StartBackupOptions};
pub use databases::{
    AcquireOptions, Databases, OffloadOptions, ReleaseOptions, RestoreOptions, RevertOptions, SyncOptions,
    VersionsOptions,
};
pub use events::{EventPageOptions, Events, Session, ShutdownOptions, WatchOptions};
pub use replicas::{Replicas, StartPrefixReplicaOptions, StartReplicaOptions};
