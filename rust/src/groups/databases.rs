//! `client.databases()`.

use std::collections::VecDeque;
use std::path::{Path, PathBuf};
use std::time::Duration;

use futures_core::Stream;

use crate::adapter::Adapter;
use crate::client::Client;
use crate::error::{Error, Result};
use crate::foreground::checked_durability;
use crate::models::{
    AcquireResult, DatabaseStatus, DatabaseStatusList, Durability, ErrorCode, ReleaseResult, RestorableVersion,
    RestoreResult, RevertResult, VersionList, Writer,
};
use crate::options::option_setters;
use crate::page::{self, Page, PageOptions};
use crate::pool::{Pool, PoolOptions};
use crate::readiness::{self, WriterReadiness, WriterReadyOptions};
use crate::umask::request_umask;
use crate::wire::{self, Body, Call};

/// How often a sync with bucket durability asks whether the bucket holds its
/// version yet.
pub(crate) const BUCKET_DURABILITY_POLL: Duration = Duration::from_secs(1);

/// Selects versions: [`Databases::versions`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct VersionsOptions {
    /// Reads on from a page's `next_cursor`, from
    /// [`versions_page`](Databases::versions_page); the oldest version when
    /// unset.
    pub cursor: Option<String>,
    /// Yields at most this many versions in all; every version when unset,
    /// and none for 0.
    pub limit: Option<u32>,
}

option_setters!(VersionsOptions {
    cursor: impl Into<String> => Some(cursor.into()),
    limit: u32 => Some(limit),
});

/// Picks the version [`Databases::restore`] writes: the head when neither
/// `version` nor `time` is set.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct RestoreOptions {
    /// Restores this version.
    pub version: Option<i64>,
    /// Restores the newest version at or before this time.
    pub time: Option<jiff::Timestamp>,
    /// The file mode creation mask the new file is created under: it gets
    /// 0666 less it, as a file the caller created would. This process's
    /// umask when unset; up to 0o777.
    pub umask: Option<u32>,
}

option_setters!(RestoreOptions {
    version: i64 => Some(version),
    time: jiff::Timestamp => Some(time),
    umask: u32 => Some(umask),
});

/// Picks the version [`Databases::revert`] publishes again: a version or a
/// time, one of them.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct RevertOptions {
    /// The version whose content becomes the new head; 1 or more.
    pub version: Option<i64>,
    /// Picks the newest version at or before this time.
    pub time: Option<jiff::Timestamp>,
}

option_setters!(RevertOptions {
    version: i64 => Some(version),
    time: jiff::Timestamp => Some(time),
});

/// Options of [`Databases::sync`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct SyncOptions {
    /// How far the version the sync made must reach before the call
    /// returns: the server (the default), or the bucket too
    /// ([`Durability::Bucket`]). The SDK waits for the bucket itself; the
    /// daemon never sees this.
    pub durability: Option<Durability>,
    /// Bounds the whole call, the bucket wait included; past it the call
    /// fails with `timeout`, and the daemon may still finish the sync.
    pub timeout: Option<Duration>,
}

option_setters!(SyncOptions {
    durability: Durability => Some(durability),
    timeout: Duration => Some(timeout),
});

/// Options of [`Databases::offload`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct OffloadOptions {
    /// What the offload waits for before it removes the file: the server
    /// (the daemon's default) or the bucket too ([`Durability::Bucket`]).
    pub durability: Option<Durability>,
}

option_setters!(OffloadOptions {
    durability: Durability => Some(durability),
});

/// Options of [`Databases::acquire`] and [`Databases::try_acquire`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
#[allow(clippy::struct_excessive_bools, reason = "each flag is a request field of its own, as every SDK spells it")]
pub struct AcquireOptions {
    /// The local file; the path this machine already uses when unset, which
    /// brings an offloaded database back.
    pub path: Option<PathBuf>,
    /// Refuses a database neither the server nor this machine has with
    /// `not_found`; without it the acquire creates the database, an empty
    /// file at its path.
    pub require_existing: bool,
    /// Replaces a local file that diverged from the server head with the
    /// head, discarding its writes the head lacks. Without it such a file is
    /// refused with `conflict` and left untouched.
    pub discard_local: bool,
    /// Lets Litebackup remove the local copy once `offload_durability` holds
    /// the released version.
    pub offload_on_release: bool,
    /// What an offload of the released copy waits for: the server (the
    /// default) or the bucket too.
    pub offload_durability: Option<Durability>,
    /// Checkpoints on release and VACUUMs past the freelist threshold.
    pub maintenance: bool,
    /// Bounds downloading the head.
    pub timeout: Option<Duration>,
    /// The file mode creation mask a file the acquire creates gets; this
    /// process's umask when unset.
    pub umask: Option<u32>,
    /// What other machines see as the writer.
    pub machine_label: Option<String>,
    /// How long to wait while another machine holds the write lock, trying
    /// again until it is released; unset fails at once with
    /// `lock_unavailable`. The call may take `timeout` plus this.
    pub lock_timeout: Option<Duration>,
}

option_setters!(AcquireOptions {
    path: impl AsRef<Path> => Some(path.as_ref().to_path_buf()),
    require_existing: bool => require_existing,
    discard_local: bool => discard_local,
    offload_on_release: bool => offload_on_release,
    offload_durability: Durability => Some(offload_durability),
    maintenance: bool => maintenance,
    timeout: Duration => Some(timeout),
    umask: u32 => Some(umask),
    machine_label: impl Into<String> => Some(machine_label.into()),
    lock_timeout: Duration => Some(lock_timeout),
});

/// Options of [`Databases::release`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct ReleaseOptions {
    /// How far the final sync must reach: server or bucket; the daemon's
    /// default when unset.
    pub durability: Option<Durability>,
    /// Removes the local file once `durability` holds the released version.
    pub offload: bool,
    /// Bounds waiting for the database to close and for `durability`.
    pub timeout: Option<Duration>,
}

option_setters!(ReleaseOptions {
    durability: Durability => Some(durability),
    offload: bool => offload,
    timeout: Duration => Some(timeout),
});

/// Databases on this machine and the server; [`Client::databases`].
#[derive(Debug, Clone, Copy)]
pub struct Databases<'c> {
    client: &'c Client,
}

impl<'c> Databases<'c> {
    pub(crate) fn new(client: &'c Client) -> Self {
        Self { client }
    }

    /// A pool that keeps databases open with `adapter`: see [`Pool`].
    ///
    /// # Errors
    ///
    /// `invalid_argument` for a zero cleanup timeout, or outside a tokio runtime.
    pub fn pool<A: Adapter>(&self, adapter: A, options: PoolOptions) -> Result<Pool<A>> {
        Pool::new(self.client, adapter, options)
    }

    /// One database's role, state, and synced versions.
    ///
    /// # Errors
    ///
    /// `not_found` for a database neither the server nor this machine has.
    pub async fn get(&self, name: &str) -> Result<DatabaseStatus> {
        self.client.call(Call::get("/v1/databases/get", vec![("name", name.to_owned())])).await
    }

    /// One page of databases in name order.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for a limit outside 1 to 1000.
    pub async fn page(&self, options: PageOptions) -> Result<Page<DatabaseStatus>> {
        let query = wire::page_query(options.cursor.as_deref(), options.limit)?;
        let page: DatabaseStatusList = self.client.call(Call::get("/v1/databases/list", query)).await?;
        Ok(Page::new(page.databases, page.next_cursor))
    }

    /// Every database in name order, reading pages as the stream is read.
    /// The stream ends with the first error.
    pub fn list(&self) -> impl Stream<Item = Result<DatabaseStatus>> + Send + 'c {
        let client = self.client;
        page::every_item(move |cursor| {
            let options = PageOptions { cursor, limit: None };
            async move { Databases::new(client).page(options).await }
        })
    }

    /// One page of the versions the server restores, oldest first. The
    /// cursor is the server's and opaque.
    ///
    /// # Errors
    ///
    /// `not_found` for a database the server does not have, and
    /// `invalid_argument` for a cursor no page returned.
    pub async fn versions_page(&self, name: &str, options: PageOptions) -> Result<Page<RestorableVersion>> {
        let page = self.version_list(name, options.cursor.as_deref(), options.limit).await?;
        let next_cursor = page.next_cursor.filter(|next| !next.is_empty());
        Ok(Page::new(page.versions, next_cursor))
    }

    async fn version_list(&self, name: &str, cursor: Option<&str>, limit: Option<u32>) -> Result<VersionList> {
        let mut query = vec![("name", name.to_owned())];
        if let Some(cursor) = cursor.filter(|cursor| !cursor.is_empty()) {
            query.push(("cursor", cursor.to_owned()));
        }
        if let Some(limit) = limit {
            query.push(("limit", limit.to_string()));
        }
        self.client.call(Call::get("/v1/databases/list-versions", query)).await
    }

    /// The versions the server restores, oldest first, reading pages as the
    /// stream is read; at most `limit` in all when set. The stream ends with
    /// the first error.
    #[allow(clippy::needless_pass_by_value, reason = "every call takes its options by value")]
    pub fn versions(
        &self,
        name: &str,
        options: VersionsOptions,
    ) -> impl Stream<Item = Result<RestorableVersion>> + Send + 'c {
        let client = self.client;
        let walk = VersionsState {
            name: name.to_owned(),
            cursor: options.cursor,
            remaining: options.limit,
            buffered: VecDeque::new(),
            done: options.limit == Some(0),
        };
        futures_util::stream::unfold(walk, move |mut walk| async move {
            loop {
                if walk.remaining == Some(0) {
                    return None;
                }
                if let Some(version) = walk.buffered.pop_front() {
                    walk.remaining = walk.remaining.map(|remaining| remaining - 1);
                    return Some((Ok(version), walk));
                }
                if walk.done {
                    return None;
                }
                // A page holds at most the daemon's page limit, however many
                // versions are left to yield.
                let limit = walk.remaining.map(|remaining| remaining.min(wire::MAXIMUM_PAGE_LIMIT));
                match Databases::new(client).version_list(&walk.name, walk.cursor.as_deref(), limit).await {
                    Ok(page) => {
                        let next = page.next_cursor.filter(|next| !next.is_empty());
                        walk.done = next.is_none() || next == walk.cursor || page.versions.is_empty();
                        walk.cursor = next;
                        walk.buffered.extend(page.versions);
                    }
                    Err(error) => {
                        walk.done = true;
                        return Some((Err(error), walk));
                    }
                }
            }
        })
    }

    /// Writes a version to a new file and checks it. An existing file is
    /// never overwritten (`file_exists`). The file gets 0666 less the umask,
    /// this process's when unset.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for an empty path or a version and a time together.
    pub async fn restore(&self, name: &str, path: impl AsRef<Path>, options: RestoreOptions) -> Result<RestoreResult> {
        let path = path.as_ref();
        if path.as_os_str().is_empty() {
            return Err(Error::invalid_argument("restore needs a path to write to"));
        }
        if options.version.is_some() && options.time.is_some() {
            return Err(Error::invalid_argument("restore takes a version or a time, not both"));
        }
        let body = Body::new()
            .text("name", name)
            .text("path", &wire::absolute_path(path)?)
            .integer("version", options.version)
            .optional_text("time", options.time.map(wire::wire_time).as_deref())
            .integer("umask", Some(i64::from(request_umask(options.umask)?)));
        self.client.call(Call::post("/v1/databases/restore", body)).await
    }

    /// Rolls a database back under its own name: a past version's content
    /// becomes a new head, one past the current head, and every later version
    /// stays restorable. The database must be one this machine acquired or
    /// backs up, and its file closed (`still_open` otherwise); a replica or a
    /// failover standby is refused, and a file holding writes the server
    /// lacks is refused with `conflict` and left untouched.
    ///
    /// # Errors
    ///
    /// `invalid_argument` without exactly one of a version and a time, or for
    /// a version below 1.
    pub async fn revert(&self, name: &str, options: RevertOptions) -> Result<RevertResult> {
        if options.version.is_some() == options.time.is_some() {
            return Err(Error::invalid_argument("revert takes a version or a time, one of them"));
        }
        if options.version.is_some_and(|version| version < 1) {
            return Err(Error::invalid_argument("revert needs a positive version"));
        }
        let body = Body::new()
            .text("name", name)
            .integer("version", options.version)
            .optional_text("time", options.time.map(wire::wire_time).as_deref());
        self.client.call(Call::post("/v1/databases/revert", body)).await
    }

    /// Backs a database up now, whatever its backup latency, and returns once
    /// the server acknowledged a capture taken after the call; with
    /// [`Durability::Bucket`], once the bucket holds that version too
    /// (`synced_bucket.version` at least the sync's `synced_server.version`),
    /// reading the status once a second until then.
    ///
    /// # Errors
    ///
    /// The daemon's error, such as `not_found`; `timeout` past the timeout;
    /// and `invalid_argument` for [`Durability::None`].
    pub async fn sync(&self, name: &str, options: SyncOptions) -> Result<DatabaseStatus> {
        let durability = checked_durability(options.durability.as_ref())?.unwrap_or(Durability::Server);
        let synced = async {
            let body = Body::new().text("name", name);
            let mut status: DatabaseStatus = self.client.call(Call::post("/v1/databases/sync", body)).await?;
            if durability != Durability::Bucket {
                return Ok(status);
            }
            let target = status.synced_server.version;
            while status.synced_bucket.version < target {
                self.client.sleep(BUCKET_DURABILITY_POLL).await?;
                status = self.get(name).await?;
            }
            Ok(status)
        };
        match options.timeout.filter(|timeout| !timeout.is_zero()) {
            None => synced.await,
            Some(timeout) => tokio::time::timeout(timeout, synced).await.unwrap_or_else(|_| {
                Err(Error::new(
                    ErrorCode::Timeout,
                    format!(
                        "{name} did not reach {durability} durability within the timeout; the daemon may still \
                         finish the sync"
                    ),
                ))
            }),
        }
    }

    /// Removes the local file of a released database once the server holds
    /// its last version, or the bucket with [`Durability::Bucket`]; until then
    /// it fails with `not_durable`. Acquiring brings it back.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for a durability other than server or bucket.
    pub async fn offload(&self, name: &str, options: OffloadOptions) -> Result<DatabaseStatus> {
        let durability = checked_durability(options.durability.as_ref())?;
        let body =
            Body::new().text("name", name).optional_text("durability", durability.as_ref().map(Durability::as_str));
        self.client.call(Call::post("/v1/databases/offload", body)).await
    }

    /// Which machine writes a database and how long its lease runs.
    ///
    /// # Errors
    ///
    /// The daemon's error, such as `not_found`.
    pub async fn writer(&self, name: &str) -> Result<Writer> {
        self.client.call(Call::get("/v1/databases/get-writer", vec![("name", name.to_owned())])).await
    }

    /// Whether this machine may take a write to the database now, as the
    /// daemon decides from its writer lock and status, with the call's own
    /// round trip taken from the lease: the answer a health check, a load
    /// balancer probe, and a background writer all need.
    ///
    /// ```no_run
    /// # async fn example(client: &litebackup::Client) -> litebackup::Result<()> {
    /// let readiness = client.databases().writer_ready("main.sqlite", Default::default()).await?;
    /// let status = if readiness.ready { 200 } else { 503 };
    /// # let _ = status;
    /// # Ok(())
    /// # }
    /// ```
    ///
    /// Every failure but the three below is not ready with
    /// [`ReadinessReason::Unavailable`](crate::ReadinessReason::Unavailable)
    /// and the error in [`WriterReadiness::error`]: a daemon that does not
    /// answer within the timeout (500 ms unless set) or cannot be reached,
    /// and every other daemon error, such as `unavailable` from a paused
    /// daemon, `timeout`, `cancelled`, `rate_limited`, or
    /// `client_unsupported`. So a health check never fails for what it should
    /// report as 503. The call never starts the daemon.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for a bad argument, `not_found` for a database
    /// this machine does not track, and `closed` once the client closed.
    pub async fn writer_ready(&self, name: &str, options: WriterReadyOptions) -> Result<WriterReadiness> {
        readiness::writer_ready(self.client, name, &options).await
    }

    /// Takes the write lock on a database and makes the local file the
    /// server's head, for worker pools that move databases between machines.
    /// A database neither the server nor this machine has is created, an
    /// empty file at its path, unless `require_existing` is set. A pool
    /// acquires, opens, closes, and releases around a closure.
    ///
    /// # Errors
    ///
    /// `lock_unavailable` while another machine writes it, `conflict` for a
    /// local file that diverged, `not_found` with `require_existing` for a
    /// database nowhere, and `invalid_argument` for a bad umask or offload
    /// durability.
    pub async fn acquire(&self, name: &str, options: AcquireOptions) -> Result<AcquireResult> {
        let offload_durability = checked_durability(options.offload_durability.as_ref())?
            .filter(|durability| *durability != Durability::Server);
        let path = match wire::supplied(options.path.as_deref()) {
            Some(path) => Some(wire::absolute_path(path)?),
            None => None,
        };
        // name is required, so it is sent even when empty and the daemon answers for it.
        let body = Body::new()
            .text("name", name)
            .optional_text("path", path.as_deref())
            .flag("maintenance", options.maintenance)
            .flag("discard_local", options.discard_local)
            .flag("existing", options.require_existing)
            .flag("offload_on_release", options.offload_on_release)
            .optional_text("offload_durability", offload_durability.as_ref().map(Durability::as_str))
            .optional_text("machine_label", options.machine_label.as_deref())
            .millis("timeout_millis", options.timeout)
            .millis("lock_timeout_millis", options.lock_timeout)
            .integer("umask", Some(i64::from(request_umask(options.umask)?)));
        // No timeout leaves the call without a deadline, as the daemon applies its own.
        let call_timeout = options
            .timeout
            .filter(|timeout| !timeout.is_zero())
            .map(|timeout| timeout.saturating_add(options.lock_timeout.unwrap_or_default()));
        self.client.call(Call::post("/v1/databases/acquire", body).with_timeout(call_timeout)).await
    }

    /// Acquires as [`acquire`](Self::acquire) does, but answers `None`
    /// instead of failing when another machine holds the write lock.
    ///
    /// # Errors
    ///
    /// Every error of [`acquire`](Self::acquire) but `lock_unavailable`.
    pub async fn try_acquire(&self, name: &str, options: AcquireOptions) -> Result<Option<AcquireResult>> {
        match self.acquire(name, options).await {
            Ok(acquired) => Ok(Some(acquired)),
            Err(error) if error.is_code(ErrorCode::LockUnavailable) => Ok(None),
            Err(error) => Err(error),
        }
    }

    /// Syncs an acquired database a final time, runs its maintenance, and
    /// releases its write lock. Every connection to it must be closed first,
    /// or it fails with `still_open` once the timeout runs out.
    ///
    /// # Errors
    ///
    /// `still_open`, `rule_database` for a backup rule's database, the
    /// daemon's other errors, and `invalid_argument` for
    /// [`Durability::None`].
    pub async fn release(&self, name: &str, options: ReleaseOptions) -> Result<ReleaseResult> {
        let durability = checked_durability(options.durability.as_ref())?;
        let body = Body::new()
            .text("name", name)
            .optional_text("durability", durability.as_ref().map(Durability::as_str))
            .flag("offload", options.offload)
            .millis("timeout_millis", options.timeout);
        self.client.call(Call::post("/v1/databases/release", body).with_timeout(options.timeout)).await
    }
}

/// Where [`Databases::versions`] is: the cursor of the next page, `None`
/// for the first.
struct VersionsState {
    name: String,
    cursor: Option<String>,
    remaining: Option<u32>,
    buffered: VecDeque<RestorableVersion>,
    done: bool,
}
