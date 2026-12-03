//! Registering an app's SQLite databases as continuous backups when it
//! starts, at deploy and in each long-running worker, acquiring the
//! databases it writes before it opens them, and draining the session after
//! it stops serving.
//!
//! ```no_run
//! # async fn example() -> litebackup::Result<()> {
//! use litebackup::startup::{DatabaseBackup, register_backups};
//!
//! let client = litebackup::Client::builder().connect().await?;
//! register_backups(&client, &[DatabaseBackup::new("/var/lib/app/main.sqlite")]).await?;
//! client.close();
//! # Ok(())
//! # }
//! ```
//!
//! [`start`] acquires each database of [`StartupOptions::acquire`] in order,
//! before the app opens one, and [`shutdown`] drains the session once the
//! app stopped serving and closed its databases, when
//! [`StartupOptions::drain_on_shutdown`] is set. The library installs no
//! signal handler; the app awaits its own, as with axum's graceful shutdown:
//!
//! ```no_run
//! use litebackup::Client;
//! use litebackup::startup::{self, StartupOptions};
//! use tokio::signal::unix::{SignalKind, signal}; // vocabulary:allow tokio's name
//!
//! async fn serve(client: &Client, options: &StartupOptions, app: axum::Router) -> Result<(), Box<dyn std::error::Error>> {
//!     startup::start(client, options).await?;
//!     // Open data/app.sqlite here, and close it after the server stops.
//!     let mut terminate = signal(SignalKind::terminate())?; // vocabulary:allow tokio's name
//!     let listener = tokio::net::TcpListener::bind("0.0.0.0:8080").await?;
//!     axum::serve(listener, app)
//!         .with_graceful_shutdown(async move {
//!             tokio::select! {
//!                 _ = tokio::signal::ctrl_c() => {}
//!                 _ = terminate.recv() => {}
//!             }
//!         })
//!         .await?;
//!     Ok(())
//! }
//!
//! # async fn example(app: axum::Router) -> Result<(), Box<dyn std::error::Error>> {
//! let client = Client::builder().connect().await?;
//! let options = StartupOptions::default().acquire([("app.sqlite", "data/app.sqlite")]).drain_on_shutdown(true);
//! let served = serve(&client, &options, app).await;
//! // Runs after a failed start too, so the locks it took are released.
//! let drained = startup::shutdown(&client, &options).await;
//! client.close();
//! served?;
//! Ok(drained?)
//! # }
//! ```
//!
//! Under `litebackup run --drain-durability cloud`, leave
//! [`StartupOptions::drain_on_shutdown`] off, so run's drain, which waits
//! for the bucket, is the one that releases.

use std::fmt::Write as _;
use std::path::{Path, PathBuf};
use std::time::Duration;

use crate::client::Client;
use crate::error::{Error, ErrorCode, Result};
use crate::groups::{AcquireOptions, BackupOptions, ShutdownOptions};
use crate::models::BackupRule;
use crate::options::option_setters;

/// How long [`start`] waits for each database's write lock, so a new instance
/// outlasts the lease of a predecessor that stopped without a drain.
const START_LOCK_TIMEOUT: Duration = Duration::from_secs(300);

/// One database to back up, and its backup's options.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct DatabaseBackup {
    /// The database file.
    pub path: PathBuf,
    /// The options [`Backups::start`](crate::Backups::start) gets.
    pub options: BackupOptions,
}

impl DatabaseBackup {
    /// The backup of the file at `path`, with the default options.
    pub fn new(path: impl AsRef<Path>) -> Self {
        Self { path: path.as_ref().to_path_buf(), options: BackupOptions::default() }
    }

    /// The backup with these options.
    #[must_use]
    pub fn options(mut self, options: BackupOptions) -> Self {
        self.options = options;
        self
    }
}

/// What [`start`] and [`shutdown`] do.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct StartupOptions {
    /// The backups [`start`] registers after it acquired, as
    /// [`register_backups`] does; none of them in `acquire`.
    pub backups: Vec<DatabaseBackup>,
    /// The databases [`start`] acquires, in order, as name and path pairs,
    /// each waiting up to five minutes for its write lock. A database neither
    /// the server nor this machine has is created, an empty file at its path.
    pub acquire: Vec<(String, PathBuf)>,
    /// Makes [`shutdown`] drain the session: sync every database it holds,
    /// release its locks, and stop its daemon, which other processes may
    /// share. Off by default.
    pub drain_on_shutdown: bool,
}

option_setters!(StartupOptions {
    backups: impl IntoIterator<Item = DatabaseBackup> => backups.into_iter().collect(),
    acquire: impl IntoIterator<Item = (impl Into<String>, impl AsRef<Path>)> =>
        acquire.into_iter().map(|(name, path)| (name.into(), path.as_ref().to_path_buf())).collect(),
    drain_on_shutdown: bool => drain_on_shutdown,
});

/// Acquires each database of `options` in order, then registers its
/// backups, before the app opens any database. Acquiring first makes a
/// database the server has its head here before a backup rule could track
/// an empty file in its place. Call it on every start; a database this
/// session already holds is acquired again at once.
///
/// # Errors
///
/// `invalid_argument`, before anything is sent, for a path in both
/// `backups` and `acquire`, as the daemon backs up no database it acquired;
/// the daemon's error for a refused acquire, such as `lock_unavailable` once
/// five minutes passed, naming the database; `invalid_argument` for a
/// database a backup rule on this machine already keeps, which no acquire
/// takes; and [`register_backups`]' errors. The databases acquired before
/// the error stay acquired for [`shutdown`].
pub async fn start(client: &Client, options: &StartupOptions) -> Result<Vec<BackupRule>> {
    let acquired_paths =
        options.acquire.iter().map(|(_, path)| crate::wire::absolute_path(path)).collect::<Result<Vec<_>>>()?;
    for backup in &options.backups {
        if acquired_paths.contains(&crate::wire::absolute_path(&backup.path)?) {
            return Err(Error::invalid_argument(format!(
                "{} is both acquired and backed up; a database is one or the other",
                backup.path.display()
            )));
        }
    }
    for (name, path) in &options.acquire {
        let acquire_options = AcquireOptions::default().path(path).lock_timeout(START_LOCK_TIMEOUT);
        let acquired = client.databases().acquire(name, acquire_options).await.map_err(|error| {
            let message = format!("acquiring {name} at {} failed: {}", path.display(), error.message());
            naming(error, message)
        })?;
        if !acquired.database.acquired {
            return Err(Error::invalid_argument(format!(
                "{name} is a backup rule's database on this machine, which start cannot acquire"
            )));
        }
    }
    register_backups(client, &options.backups).await
}

/// Drains the session when `options` sets
/// [`drain_on_shutdown`](StartupOptions::drain_on_shutdown), with the
/// shutdown's defaults; otherwise it sends nothing. Await it after the app
/// stopped serving and closed its databases. Under `litebackup run`, which
/// drains its own session after the app exits, the second drain finds no
/// lock to release and succeeds.
///
/// # Errors
///
/// `unavailable` for a drain that left databases, `drain incomplete:
/// <name>: <code>: <message>; ...`, as `litebackup drain` reports it, or
/// the daemon's error.
pub async fn shutdown(client: &Client, options: &StartupOptions) -> Result<()> {
    if !options.drain_on_shutdown {
        return Ok(());
    }
    let drained = client.session().shutdown(ShutdownOptions::default()).await?;
    if drained.failures.is_empty() {
        return Ok(());
    }
    let mut message = "drain incomplete: ".to_owned();
    for (index, failure) in drained.failures.iter().enumerate() {
        let separator = if index == 0 { "" } else { "; " };
        let _ = write!(message, "{separator}{}: {}: {}", failure.name, failure.code, failure.message);
    }
    Err(Error::new(ErrorCode::UNAVAILABLE, message))
}

/// The daemon's error under a message that names the database.
fn naming(error: Error, message: String) -> Error {
    Error::new(error.code().to_owned(), message)
        .with_status(error.status())
        .with_request_id(error.request_id().map(str::to_owned))
        .with_field(error.field().map(str::to_owned))
        .with_attributes(error.attributes().clone())
        .with_source(error)
}

/// Whether a path names an SQLite memory database, which has no file to back up.
fn memory_database(path: &Path) -> bool {
    let text = path.to_string_lossy();
    text == ":memory:" || text.starts_with("file::memory:") || text.contains("mode=memory")
}

/// Starts the backup of each database, in order, and returns the saved
/// rules. Starting a path again with the same settings returns its saved
/// rule, so call this on every start, at deploy and in each worker. A
/// database file that does not exist yet is created empty, the empty
/// database SQLite would create on first connect, when its directory
/// exists, and never over a file another process created first. It never
/// shuts the daemon down.
///
/// # Errors
///
/// `rule_exists` for a path saved with other settings, with the saved rule in
/// `attributes()["rule"]`, and `invalid_argument` for a memory database or a
/// missing directory; each names the database.
pub async fn register_backups(client: &Client, backups: &[DatabaseBackup]) -> Result<Vec<BackupRule>> {
    let mut rules = Vec::with_capacity(backups.len());
    for backup in backups {
        if memory_database(&backup.path) {
            return Err(Error::invalid_argument(format!(
                "{} is a memory database, which has no file to back up",
                backup.path.display()
            )));
        }
        create_empty_database(&backup.path)?;
        let rule = client.backups().start(&backup.path, backup.options.clone()).await.map_err(|error| {
            let message = format!("registering the backup of {} failed: {}", backup.path.display(), error.message());
            naming(error, message)
        })?;
        rules.push(rule);
    }
    Ok(rules)
}

/// Creates an empty database file when there is none, only in a directory
/// that exists, and never over a file another process created first.
fn create_empty_database(path: &Path) -> Result<()> {
    let absolute = PathBuf::from(crate::wire::absolute_path(path)?);
    if let Some(directory) = absolute.parent()
        && !directory.is_dir()
    {
        return Err(Error::new(
            ErrorCode::INVALID_ARGUMENT,
            format!("the directory of {} does not exist", absolute.display()),
        ));
    }
    match std::fs::OpenOptions::new().write(true).create_new(true).open(&absolute) {
        Ok(_) => Ok(()),
        Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => Ok(()),
        Err(error) => Err(Error::invalid_argument(format!("creating {} failed: {error}", absolute.display()))),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn memory_databases_have_no_file() {
        assert!(memory_database(Path::new(":memory:")));
        assert!(memory_database(Path::new("file::memory:?cache=shared")));
        assert!(memory_database(Path::new("file:app?mode=memory")));
        assert!(!memory_database(Path::new("/var/lib/app/main.sqlite")));
    }
}
