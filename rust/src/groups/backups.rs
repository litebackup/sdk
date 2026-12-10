//! `client.backups()`.

use std::path::Path;
use std::time::Duration;

use futures_core::Stream;
use serde_json::Value;

use crate::binary;
use crate::child::{ChildCommand, exit_description};
use crate::client::Client;
use crate::credential::API_KEY_ENVIRONMENT;
use crate::error::{Error, ErrorCode, Result};
use crate::foreground::{self, BackupJob, STOP_GRACE};
use crate::models::{BackupList, BackupRule, Durability, StopBackupResult, WatchMethod};
use crate::options::option_setters;
use crate::page::{self, Page, PageOptions};
use crate::wire::{self, Body, Call, DEADLINE_GRACE};

/// Options of [`Backups::start`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct StartBackupOptions {
    /// The remote name of a single file; its file name without it.
    pub name: Option<String>,
    /// A namespace for every database a directory or glob finds; choose a
    /// name or a prefix, not both.
    pub prefix: Option<String>,
    /// Skip files and directories matching any of these source-relative or absolute patterns.
    pub exclude: Vec<String>,
    /// Keep at most this many of the rule's databases on this machine,
    /// offloading the idle rest; 0 or none keeps them all.
    pub maximum_local_databases: Option<u32>,
    /// What an offload of the rule's databases waits for: the server (the
    /// default) or the bucket too ([`Durability::Bucket`]).
    pub offload_durability: Option<Durability>,
    /// Lets the rule offload a rollback-journal database too, on the word
    /// that nothing keeps it open while idle.
    pub offload_rollback_journal: bool,
    /// How long a change may wait before the daemon sends it to the server,
    /// up to [`MAXIMUM_LATENCY`]. The daemon sends at most one version per
    /// database per latency period. None or zero uses the server's backup
    /// latency.
    pub latency: Option<Duration>,
    /// How the daemon notices changes to the rule's files: inotify or polling
    /// once a second. Unset matches a saved rule of either mode, and a new rule
    /// takes the daemon's own.
    pub watch: Option<WatchMethod>,
}

/// The longest backup latency a rule may set: a day.
pub const MAXIMUM_LATENCY: Duration = Duration::from_hours(24);

option_setters!(StartBackupOptions {
    name: impl Into<String> => Some(name.into()),
    prefix: impl Into<String> => Some(prefix.into()),
    exclude: Vec<String> => exclude,
    maximum_local_databases: u32 => Some(maximum_local_databases),
    offload_durability: Durability => Some(offload_durability),
    offload_rollback_journal: bool => offload_rollback_journal,
    latency: Duration => Some(latency),
    watch: WatchMethod => Some(watch),
});

/// Options of [`Backups::once`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct BackupOnceOptions {
    /// The remote name of a single file; its file name without it.
    pub name: Option<String>,
    /// A namespace for every database a directory or glob finds.
    pub prefix: Option<String>,
    /// What the job waits for before it exits: the server (the default) or
    /// the bucket too.
    pub durability: Option<Durability>,
    /// How long the job may take; one still running 30 seconds after it ran
    /// out is stopped with SIGTERM, then SIGKILL 15 seconds later, and the call
    /// fails with `timeout`.
    pub timeout: Option<Duration>,
}

option_setters!(BackupOnceOptions {
    name: impl Into<String> => Some(name.into()),
    prefix: impl Into<String> => Some(prefix.into()),
    durability: Durability => Some(durability),
    timeout: Duration => Some(timeout),
});

/// Continuous backups and one-shot backup jobs; [`Client::backups`].
#[derive(Debug, Clone, Copy)]
pub struct Backups<'c> {
    client: &'c Client,
}

impl<'c> Backups<'c> {
    pub(crate) fn new(client: &'c Client) -> Self {
        Self { client }
    }

    /// Saves a continuous backup rule for a file, directory, or glob, and
    /// returns once the daemon saved it. Starting the same path again with the
    /// same settings returns the saved rule, so call it on every start.
    ///
    /// # Errors
    ///
    /// `rule_exists`, with the saved rule in [`Error::rule`], for a path
    /// saved with different settings, and `invalid_argument` for an empty
    /// source, a name and a prefix together, or a latency longer than a day.
    pub async fn start(&self, source: impl AsRef<Path>, options: StartBackupOptions) -> Result<BackupRule> {
        let source = source.as_ref();
        if source.as_os_str().is_empty() {
            return Err(Error::invalid_argument("backup needs a path"));
        }
        let name = options.name.as_deref().filter(|name| !name.is_empty());
        let name_prefix = options.prefix.as_deref().filter(|prefix| !prefix.is_empty());
        if name.is_some() && name_prefix.is_some() {
            return Err(Error::invalid_argument("choose a name or a prefix"));
        }
        if options.latency.is_some_and(|latency| latency > MAXIMUM_LATENCY) {
            return Err(Error::invalid_argument("a backup latency must be at most 24 hours"));
        }
        let offload_durability = foreground::checked_durability(options.offload_durability.as_ref())?
            .filter(|durability| *durability != Durability::Server);
        let mut body = Body::new()
            .text("path", &wire::absolute_path(source)?)
            .optional_text("name", name)
            .optional_text("name_prefix", name_prefix)
            .integer(
                "maximum_local_databases",
                options.maximum_local_databases.filter(|maximum| *maximum > 0).map(i64::from),
            )
            .optional_text("offload_durability", offload_durability.as_ref().map(Durability::as_str))
            .flag("offload_rollback_journal", options.offload_rollback_journal)
            .millis("latency_millis", options.latency)
            .optional_text("watch", options.watch.as_ref().map(WatchMethod::as_str));
        if !options.exclude.is_empty() {
            body = body.value("exclude", Value::from(options.exclude));
        }
        self.client.call(Call::post("/v1/backup-rules/start", body)).await
    }

    /// Runs one foreground backup job and returns once it exits, after the
    /// chosen destination acknowledged it. Dropping the returned future
    /// kills the job; closing the client stops it with SIGTERM, then
    /// SIGKILL 15 seconds later, and the call fails with `closed`.
    ///
    /// # Errors
    ///
    /// The job's own code, such as `busy`, with its file diagnostics;
    /// `timeout` past the timeout; `binary_not_found` or `launch_failed` when
    /// the binary cannot start; and `invalid_argument` for a client of an
    /// explicit socket path, which has no named session.
    pub async fn once(&self, source: impl AsRef<Path>, options: BackupOnceOptions) -> Result<()> {
        self.client.check_open()?;
        let settings = self.client.settings();
        if settings.explicit_socket {
            return Err(Error::invalid_argument(
                "a foreground backup needs a named session and cannot target a socket path",
            ));
        }
        let job = BackupJob {
            source: source.as_ref(),
            session: settings.session.as_deref(),
            name: options.name.as_deref(),
            name_prefix: options.prefix.as_deref(),
            durability: options.durability.as_ref(),
            timeout: options.timeout,
        };
        let binary = binary::litebackup_binary(&settings.environment, settings.binary_path.as_deref())?;
        let command = foreground::backup_command(&binary, &job)?;
        if binary::missing_path(&binary) {
            return Err(binary::start_failure(&binary, "no such file"));
        }
        let mut environment = settings.environment.clone();
        if let Some(api_key) = &settings.api_key_variable {
            environment.set_variable(API_KEY_ENVIRONMENT, api_key);
        }
        let mut backup = ChildCommand::start(&command, &environment, false)?;
        let deadline = options.timeout.filter(|timeout| !timeout.is_zero()).map(|timeout| timeout + DEADLINE_GRACE);
        let waited = async {
            match deadline {
                Some(deadline) => tokio::time::timeout(deadline, backup.child.wait()).await.ok(),
                None => Some(backup.child.wait().await),
            }
        };
        // None when the client closed first; then Some(None) past the deadline.
        let finished = tokio::select! {
            finished = waited => Some(finished),
            () = self.client.lifetime().cancelled() => None,
        };
        let Some(finished) = finished else {
            stop_gracefully(&mut backup).await;
            return Err(Error::closed());
        };
        let Some(status) = finished else {
            stop_gracefully(&mut backup).await;
            return Err(foreground::timed_out_backup());
        };
        let status = status.map_err(|error| {
            Error::new(ErrorCode::BackupFailed, format!("waiting for the foreground backup failed: {error}"))
        })?;
        backup.drain().await;
        if status.success() {
            return Ok(());
        }
        Err(foreground::backup_failure(&backup.error_output.text(), &exit_description(status)))
    }

    /// Stops the single-file backup with this exact remote name on this machine.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for an empty name.
    pub async fn stop(&self, name: &str) -> Result<StopBackupResult> {
        if name.is_empty() {
            return Err(Error::invalid_argument("stopping a backup needs a name"));
        }
        self.client.call(Call::post("/v1/backup-rules/stop", Body::new().text("name", name))).await
    }

    /// Stops a whole rule, and the backups of every database it found, by
    /// its saved ID.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for an empty ID.
    pub async fn stop_rule(&self, id: &str) -> Result<StopBackupResult> {
        if id.is_empty() {
            return Err(Error::invalid_argument("stopping a rule needs its ID"));
        }
        let body = Body::new().value("rule_id", Value::from(id));
        self.client.call(Call::post("/v1/backup-rules/stop", body)).await
    }

    /// One page of the backup and failover rules on this machine.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for a limit outside 1 to 1000.
    pub async fn page(&self, options: PageOptions) -> Result<Page<BackupRule>> {
        let query = wire::page_query(options.cursor.as_deref(), options.limit)?;
        let page: BackupList = self.client.call(Call::get("/v1/backup-rules/list", query)).await?;
        Ok(Page::new(page.rules, page.next_cursor))
    }

    /// Every backup and failover rule on this machine, reading pages of 1000
    /// as the stream is read. The stream ends with the first error.
    pub fn list(&self) -> impl Stream<Item = Result<BackupRule>> + Send + 'c {
        let client = self.client;
        page::every_item(move |cursor| {
            let options = PageOptions { cursor, limit: Some(wire::LIST_PAGE_LIMIT) };
            async move { Backups::new(client).page(options).await }
        })
    }
}

/// Stops a running job: SIGTERM, then SIGKILL when it has not exited within
/// [`STOP_GRACE`].
async fn stop_gracefully(backup: &mut ChildCommand) {
    backup.terminate();
    if tokio::time::timeout(STOP_GRACE, backup.child.wait()).await.is_err() {
        backup.kill().await;
    }
}
