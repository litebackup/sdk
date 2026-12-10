//! Failovers: one database on several identical machines, and the follower
//! that tracks this machine's role.

use std::path::Path;
use std::pin::Pin;
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::task::{Context, Poll};
use std::time::Duration;

use futures_core::Stream;
use tokio::sync::mpsc;
use tokio::time::Instant;
use tokio_util::sync::{CancellationToken, DropGuard};

use crate::client::Client;
use crate::error::{Error, ErrorCode, Result};
use crate::groups::EventPageOptions;
use crate::models::{DatabaseState, DatabaseStatus, Event, EventList, EventType, FailoverStatus, Role, Writer};
use crate::models::{ReadinessReason, StopBackupResult};
use crate::options::option_setters;
use crate::readiness::{WriterReadiness, WriterReadyOptions};
use crate::wire::{self, Body, Call, FIRST_RETRY_DELAY, MAXIMUM_RETRY_DELAY};

/// How many events one failover long-poll reads.
const EVENT_PAGE: u32 = 1000;
/// How long one failover long-poll waits; shorter than
/// [`ROLE_CONFIRMATION_LIMIT`], so a daemon that answers confirms the role
/// in time.
const FAILOVER_EVENT_WAIT: Duration = Duration::from_secs(10);
/// The longest a failover keeps reporting a role the daemon has not
/// confirmed: 15 s, the default lease renewal interval and a quarter of
/// the default 60 s lease duration another machine waits out before it takes
/// over.
const ROLE_CONFIRMATION_LIMIT: Duration = Duration::from_secs(15);
/// How many notices wait for [`Failover::notices`] before it is called; past
/// that, the oldest is dropped for each new one.
const UNREAD_NOTICE_LIMIT: usize = 1024;

/// Options of [`Failovers::start`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct FailoverOptions {
    /// The database name; the file name when unset.
    pub name: Option<String>,
    /// Bounds the first download of a replica.
    pub timeout: Option<Duration>,
    /// Replaces a file at the path that differs from the server head with the
    /// head, discarding its writes the head lacks. Without it such a file is
    /// refused with `conflict` and left untouched.
    pub discard_local: bool,
}

option_setters!(FailoverOptions {
    name: impl Into<String> => Some(name.into()),
    timeout: Duration => Some(timeout),
    discard_local: bool => discard_local,
});

/// What a failover's follower reports, in the order it happened.
#[derive(Debug)]
#[non_exhaustive]
pub enum FailoverNotice {
    /// This machine's role: first the role the start answered, then every
    /// change, [`Role::Unknown`] included when the daemon stops answering.
    Role(Role),
    /// The daemon refused this machine's file and the failover stays
    /// conflicted there, the file as it is: a file that differs from the
    /// server head when this machine starts as the origin, or one holding
    /// writes the new origin never saw when it lost the origin role. The
    /// message is the daemon's.
    Denied(String),
    /// Reading the daemon's events failed; the follower tries again. An
    /// expired cursor (`cursor_expired`) is reported too, and following
    /// resumes at the log's end after reading the role again.
    Error(Error),
}

/// A failover's notices, in order, as a stream that ends once following ends:
/// see [`Failover::notices`].
#[derive(Debug)]
pub struct FailoverNotices {
    receiver: mpsc::UnboundedReceiver<FailoverNotice>,
}

impl Stream for FailoverNotices {
    type Item = FailoverNotice;

    fn poll_next(mut self: Pin<&mut Self>, context: &mut Context<'_>) -> Poll<Option<FailoverNotice>> {
        self.receiver.poll_recv(context)
    }
}

/// Failovers; [`Client::failovers`].
#[derive(Debug, Clone, Copy)]
pub struct Failovers<'c> {
    client: &'c Client,
}

impl<'c> Failovers<'c> {
    pub(crate) fn new(client: &'c Client) -> Self {
        Self { client }
    }

    /// Starts a failover of the database at `path`, the same path on every
    /// machine, and returns once this machine is the origin or holds a
    /// replica. A follower task then tracks the role.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for an empty path, and `conflict` for a local file
    /// that differs from the server head without `discard_local`.
    #[cfg_attr(feature = "tracing", tracing::instrument(name = "litebackup.failover_start", skip_all))]
    pub async fn start(&self, path: impl AsRef<Path>, options: FailoverOptions) -> Result<Failover> {
        let path = path.as_ref();
        if path.as_os_str().is_empty() {
            return Err(Error::invalid_argument("failover needs a path"));
        }
        let absolute = wire::absolute_path(path)?;
        // Events after the log's end as of now are this failover's, including
        // those the start itself records.
        let end = self.client.events().list(EventPageOptions::default().after(-1)).await?;
        let body = Body::new()
            .text("path", &absolute)
            .optional_text("name", options.name.as_deref())
            .millis("timeout_millis", options.timeout)
            .flag("discard_local", options.discard_local);
        let started: FailoverStatus =
            self.client.call(Call::post("/v1/failovers/start", body).with_timeout(options.timeout)).await?;
        Failover::follow(self.client, started, end.next_event_id)
    }
}

/// A database run on several identical machines: one origin backs it up,
/// and the others keep live readonly replicas at the same path. Each replica
/// asks for the write lock about once a second, so one of them takes over
/// once the origin's lease runs out.
///
/// ```no_run
/// # async fn example(client: &litebackup::Client) -> litebackup::Result<()> {
/// use futures_util::StreamExt as _;
/// use litebackup::{FailoverNotice, FailoverOptions};
///
/// let failover = client.failovers().start("/var/lib/app/main.sqlite", FailoverOptions::default()).await?;
/// let mut notices = failover.notices().expect("the first call hands out the notices");
/// while let Some(notice) = notices.next().await {
///     if let FailoverNotice::Role(role) = notice {
///         println!("this machine is now {role}");
///     }
/// }
/// # Ok(())
/// # }
/// ```
#[derive(Debug, Clone)]
pub struct Failover {
    shared: Arc<FailoverShared>,
    /// Stops following once the last handle drops; the follower task holds
    /// only `shared`.
    _following: Arc<DropGuard>,
}

#[derive(Debug)]
struct FailoverShared {
    client: Client,
    name: String,
    path: String,
    state: Mutex<FailoverState>,
    notices: Mutex<NoticeQueue>,
    /// Cancelled by stop, by the client's close, and by dropping the last
    /// handle.
    stop: CancellationToken,
    follower: Mutex<Option<tokio::task::JoinHandle<()>>>,
}

/// Where the follower's notices go.
#[derive(Debug)]
struct NoticeQueue {
    /// The stream's end until [`Failover::notices`] hands it out.
    receiver: Option<mpsc::UnboundedReceiver<FailoverNotice>>,
    /// None once following ended, which ends the stream, or once the stream
    /// was dropped.
    sender: Option<mpsc::UnboundedSender<FailoverNotice>>,
}

#[derive(Debug)]
struct FailoverState {
    role: Role,
    /// When the daemon last confirmed the role.
    confirmed: Instant,
    stopped: bool,
}

fn lock<T>(mutex: &Mutex<T>) -> MutexGuard<'_, T> {
    mutex.lock().unwrap_or_else(PoisonError::into_inner)
}

impl Failover {
    fn follow(client: &Client, started: FailoverStatus, cursor: i64) -> Result<Self> {
        let runtime = tokio::runtime::Handle::try_current().map_err(|_| Error::no_runtime())?;
        let (sender, receiver) = mpsc::unbounded_channel();
        let role = start_role(&started);
        let stop = client.lifetime().child_token();
        let shared = Arc::new(FailoverShared {
            client: client.clone(),
            name: started.name,
            path: started.path,
            state: Mutex::new(FailoverState { role, confirmed: Instant::now(), stopped: false }),
            notices: Mutex::new(NoticeQueue { receiver: Some(receiver), sender: Some(sender) }),
            stop: stop.clone(),
            follower: Mutex::new(None),
        });
        let follower = runtime.spawn(Arc::clone(&shared).follow(cursor));
        *lock(&shared.follower) = Some(follower);
        Ok(Self { shared, _following: Arc::new(stop.drop_guard()) })
    }

    /// The database's name.
    #[must_use]
    pub fn name(&self) -> &str {
        &self.shared.name
    }

    /// The database's file on this machine.
    #[must_use]
    pub fn path(&self) -> &str {
        &self.shared.path
    }

    /// This machine's role now: [`Role::Origin`], [`Role::Replica`], or
    /// [`Role::Unknown`] while the daemon does not answer, once the role went
    /// 15 s without the daemon confirming it, and once the failover stopped or
    /// its client closed.
    #[must_use]
    pub fn role(&self) -> Role {
        let state = lock(&self.shared.state);
        if state.stopped || self.shared.client.is_closed() || state.confirmed.elapsed() >= ROLE_CONFIRMATION_LIMIT {
            return Role::Unknown;
        }
        state.role.clone()
    }

    /// Whether this machine writes the database now; false while the role
    /// is unknown.
    #[must_use]
    pub fn is_origin(&self) -> bool {
        self.role() == Role::Origin
    }

    /// The follower's notices, in order, from the role the start answered;
    /// `None` after the first call, which hands them out. Until then the
    /// latest 1024 wait for it. Handed out, notices wait in the stream until
    /// it is read. The stream ends once following ends: after
    /// [`stop`](Self::stop), the client's close, `sdk_unsupported`,
    /// `daemon_unsupported`, or dropping every handle. Dropping the stream
    /// does not stop following.
    #[must_use]
    pub fn notices(&self) -> Option<FailoverNotices> {
        lock(&self.shared.notices).receiver.take().map(|receiver| FailoverNotices { receiver })
    }

    /// Which machine writes the database and how long its lease runs.
    ///
    /// # Errors
    ///
    /// The daemon's error, or `closed` after the client closed.
    pub async fn writer(&self) -> Result<Writer> {
        self.shared.client.databases().writer(&self.shared.name).await
    }

    /// The database's role, state, and synced versions, read now.
    ///
    /// # Errors
    ///
    /// The daemon's error, or `closed` after the client closed.
    pub async fn database(&self) -> Result<DatabaseStatus> {
        self.shared.client.databases().get(&self.shared.name).await
    }

    /// Whether this machine may take a write to the database now: see
    /// [`Databases::writer_ready`](crate::Databases::writer_ready). A role
    /// this handle has not heard, or one this SDK does not recognize,
    /// answers [`ReadinessReason::UnknownRole`], and a replica
    /// [`ReadinessReason::NotOrigin`], without asking the daemon.
    ///
    /// ```no_run
    /// # async fn example(cluster: &litebackup::Failover) -> litebackup::Result<()> {
    /// let readiness = cluster.writer_ready(Default::default()).await?;
    /// let status = if readiness.ready { 200 } else { 503 };
    /// # let _ = status;
    /// # Ok(())
    /// # }
    /// ```
    ///
    /// # Errors
    ///
    /// `closed` once the client closed, before the role is checked, and the
    /// daemon's `invalid_argument` and `not_found`, as
    /// [`Databases::writer_ready`](crate::Databases::writer_ready) says.
    pub async fn writer_ready(&self, options: WriterReadyOptions) -> Result<WriterReadiness> {
        self.shared.client.check_open()?;
        match self.role() {
            Role::Origin => self.shared.client.databases().writer_ready(&self.shared.name, options).await,
            Role::Replica => Ok(WriterReadiness::not_ready(&self.shared.name, ReadinessReason::NotOrigin)),
            _ => Ok(WriterReadiness::not_ready(&self.shared.name, ReadinessReason::UnknownRole)),
        }
    }

    /// Stops following and stops the failover on the daemon, releasing its
    /// write lock. The file stays, and the role is [`Role::Unknown`] from then
    /// on; no notice follows once this returns, and the notices stream ends.
    /// Dropping every handle stops following too, but leaves the failover
    /// running on the daemon.
    ///
    /// # Errors
    ///
    /// The daemon's error stopping the failover.
    pub async fn stop(&self) -> Result<StopBackupResult> {
        self.shared.stop_following();
        let follower = lock(&self.shared.follower).take();
        if let Some(follower) = follower {
            let _ = follower.await;
        }
        self.shared.client.backups().stop(&self.shared.name).await
    }
}

/// What the follower carries from one read to the next.
struct FollowProgress {
    /// The newest event ID handed to the failover.
    cursor: i64,
    /// The backoff after the next failed read.
    delay: Duration,
    /// When the daemon last confirmed the role: the start, a long-poll, or a
    /// role read answered.
    confirmed: Instant,
    /// The role is read before the next long-poll: after an expired cursor,
    /// and after the role became unknown.
    role_read_pending: bool,
    /// The log's end is read before that role read.
    log_end_pending: bool,
    /// The log's end read before the last role read: role changes up to it
    /// are older than that read and are skipped.
    role_read_log_end: i64,
}

/// The role a status read reports: unknown while the daemon drains the
/// origin, as after a draining event, and while the failover's file is
/// refused (conflicted), as after a denied event.
fn status_role(status: &DatabaseStatus) -> Role {
    if status.draining || status.state == DatabaseState::Conflicted {
        return Role::Unknown;
    }
    status.role.clone()
}

/// The role a failover start reports: unknown when its database status would
/// make a status read report it, as while the daemon still has to confirm the
/// write lock, otherwise the role the start answered.
fn start_role(started: &FailoverStatus) -> Role {
    if status_role(&started.database) == Role::Unknown {
        return Role::Unknown;
    }
    started.role.clone()
}

/// Whether an event type sets a failover's role: `role_changed`, and
/// `draining` and `refused`, which make it unknown.
fn changes_role(event_type: &EventType) -> bool {
    *event_type == EventType::RoleChanged || *event_type == EventType::Draining || *event_type == EventType::Denied
}

/// Whether a read failed without an answer from the daemon: an error this
/// SDK raised itself, with status 0.
fn unanswered(error: &Error) -> bool {
    error.status() == 0
}

impl FailoverShared {
    /// The role as the follower last set it, without the confirmation limit.
    fn current_role(&self) -> Role {
        lock(&self.state).role.clone()
    }

    fn confirm(&self, progress: &mut FollowProgress) {
        progress.confirmed = Instant::now();
        lock(&self.state).confirmed = progress.confirmed;
    }

    /// Stops following: no notice after this, the notices stream ends, and
    /// the role is unknown.
    fn stop_following(&self) {
        let mut state = lock(&self.state);
        state.stopped = true;
        state.role = Role::Unknown;
        drop(state);
        self.stop.cancel();
        self.end_notices();
    }

    /// Ends the notices stream once the notices sent so far are read.
    fn end_notices(&self) {
        lock(&self.notices).sender = None;
    }

    /// Sends a notice unless following ended. A stream nobody took keeps
    /// only the latest [`UNREAD_NOTICE_LIMIT`], and a dropped one hears
    /// nothing more while following goes on.
    fn notify(&self, notice: FailoverNotice) {
        let state = lock(&self.state);
        if state.stopped || self.stop.is_cancelled() {
            return;
        }
        let mut queue = lock(&self.notices);
        if queue.sender.as_ref().is_some_and(mpsc::UnboundedSender::is_closed) {
            queue.sender = None;
        }
        let NoticeQueue { receiver, sender } = &mut *queue;
        let Some(sender) = sender else {
            return;
        };
        if let Some(receiver) = receiver
            && receiver.len() >= UNREAD_NOTICE_LIMIT
        {
            let _ = receiver.try_recv();
        }
        let _ = sender.send(notice);
    }

    /// Saves a role and reports it when it differs; whether it changed.
    fn change_role(&self, role: Role) -> bool {
        let mut state = lock(&self.state);
        let changed = state.role != role && !state.stopped;
        if changed {
            state.role = role.clone();
            drop(state);
            self.notify(FailoverNotice::Role(role));
        }
        changed
    }

    /// Makes the role unknown without a notice, as a closed client does.
    fn clear_role(&self) {
        lock(&self.state).role = Role::Unknown;
    }

    /// Makes the role unknown and, when that changed it, has the follower read
    /// the log's end and the role once the daemon answers again.
    fn lose_role(&self, progress: &mut FollowProgress) {
        if self.change_role(Role::Unknown) {
            progress.role_read_pending = true;
            progress.log_end_pending = true;
        }
    }

    /// Long-polls the daemon's events after the cursor until stopped, applying
    /// this failover's events. It first reports the role the start answered.
    ///
    /// An expired cursor does not end following: it moves to the log's end,
    /// and the role is read again before the next long-poll. A read the
    /// daemon did not answer (status 0) makes the role unknown at once, and
    /// so does no confirmation within 15 s, or failed reads the daemon
    /// answered for that long. Once the daemon answers again, the follower
    /// reads the log's end, then the role, then the log's end again and the
    /// events up to it: when one changed the role, the role read may predate
    /// it, so it reads the role again.
    async fn follow(self: Arc<Self>, cursor: i64) {
        self.follow_until_stopped(cursor).await;
        self.end_notices();
    }

    /// The follower's loop; [`follow`](Self::follow) ends the notices once
    /// it returns.
    async fn follow_until_stopped(&self, cursor: i64) {
        self.notify(FailoverNotice::Role(self.current_role()));
        let mut progress = FollowProgress {
            cursor,
            delay: FIRST_RETRY_DELAY,
            confirmed: lock(&self.state).confirmed,
            role_read_pending: false,
            log_end_pending: false,
            role_read_log_end: 0,
        };
        while !self.stop.is_cancelled() {
            match self.read_daemon(&mut progress).await {
                Ok(()) => progress.delay = FIRST_RETRY_DELAY,
                Err(error) => {
                    if !self.retry_after_error(error, &mut progress).await {
                        return;
                    }
                }
            }
        }
    }

    /// Runs one read with a deadline 15 s after the last confirmation, or
    /// after now once the role is unknown; one the deadline ends is `timeout`
    /// with status 0.
    async fn deadline_read<T>(&self, progress: &FollowProgress, read: impl Future<Output = Result<T>>) -> Result<T> {
        let start = if self.current_role() == Role::Unknown { Instant::now() } else { progress.confirmed };
        let deadline = start + ROLE_CONFIRMATION_LIMIT;
        tokio::select! {
            biased;
            () = self.stop.cancelled() => Err(Error::closed()),
            answer = tokio::time::timeout_at(deadline, read) => answer.unwrap_or_else(|_| {
                Err(Error::new(
                    ErrorCode::Timeout,
                    format!(
                        "the daemon did not answer within {} s, so the failover's role is unknown",
                        ROLE_CONFIRMATION_LIMIT.as_secs()
                    ),
                ))
            }),
        }
    }

    async fn log_end(&self, progress: &FollowProgress) -> Result<EventList> {
        self.deadline_read(progress, self.client.events().list(EventPageOptions::default().after(-1))).await
    }

    /// Makes the follower's next read: the log's end or the role when a role
    /// read is pending, otherwise one long-poll.
    async fn read_daemon(&self, progress: &mut FollowProgress) -> Result<()> {
        if self.current_role() != Role::Unknown && progress.confirmed.elapsed() >= ROLE_CONFIRMATION_LIMIT {
            self.lose_role(progress);
        }
        if progress.role_read_pending {
            if progress.log_end_pending {
                progress.role_read_log_end = self.log_end(progress).await?.next_event_id;
                progress.log_end_pending = false;
            }
            let status = self.deadline_read(progress, self.client.databases().get(&self.name)).await?;
            if self.role_superseded(progress).await? {
                // The role read may predate a role change the log now holds:
                // read the role again, then look past the new log end.
                return Ok(());
            }
            self.confirm(progress);
            progress.role_read_pending = false;
            if !self.stop.is_cancelled() {
                self.change_role(status_role(&status));
            }
            return Ok(());
        }
        let options = EventPageOptions::default().after(progress.cursor).wait(FAILOVER_EVENT_WAIT).limit(EVENT_PAGE);
        let page = match self.deadline_read(progress, self.client.events().list(options)).await {
            Err(error) if error.is_code(ErrorCode::CursorExpired) && !self.stop.is_cancelled() => {
                self.notify(FailoverNotice::Error(error));
                let end = self.log_end(progress).await?;
                progress.cursor = end.next_event_id;
                progress.role_read_log_end = end.next_event_id;
                progress.role_read_pending = true;
                progress.log_end_pending = false;
                return Ok(());
            }
            answer => answer?,
        };
        self.confirm(progress);
        let mut role_events = 0;
        for event in &page.events {
            progress.cursor = progress.cursor.max(event.id);
            let older_than_role_read = changes_role(&event.r#type) && event.id <= progress.role_read_log_end;
            if event.name.as_deref() == Some(self.name.as_str()) && !self.stop.is_cancelled() {
                self.apply_event(event, older_than_role_read);
                if changes_role(&event.r#type) && !older_than_role_read {
                    role_events += 1;
                }
            }
        }
        progress.cursor = progress.cursor.max(page.next_event_id);
        if role_events == 0 && self.current_role() == Role::Unknown {
            // A role unknown since a draining event is read again after every
            // long-poll that brought no role change: a drain that failed says
            // nothing more, and its status shows the role once it stopped.
            progress.role_read_pending = true;
            progress.log_end_pending = true;
        }
        Ok(())
    }

    /// Reads the log's end as of now, then the events from the last role
    /// read's log end through it, without waiting, and reports whether one
    /// changed this database's role, so a role read that raced it is not
    /// trusted. When pruning passed that log end, it reports true with the
    /// log end pending, so the follower starts again from a fresh one.
    async fn role_superseded(&self, progress: &mut FollowProgress) -> Result<bool> {
        let end = self.log_end(progress).await?;
        let mut superseded = false;
        while progress.role_read_log_end < end.next_event_id {
            let options = EventPageOptions::default().after(progress.role_read_log_end).limit(EVENT_PAGE);
            let page = match self.deadline_read(progress, self.client.events().list(options)).await {
                Err(error) if error.is_code(ErrorCode::CursorExpired) => {
                    progress.log_end_pending = true;
                    return Ok(true);
                }
                answer => answer?,
            };
            for event in page.events.iter().take_while(|event| event.id <= end.next_event_id) {
                if event.name.as_deref() == Some(self.name.as_str()) && changes_role(&event.r#type) {
                    superseded = true;
                }
            }
            let Some(last) = page.events.last() else {
                break;
            };
            // Never past the end: a role change after it came after the role
            // read, and the long-poll applies it.
            progress.role_read_log_end = progress.role_read_log_end.max(last.id.min(end.next_event_id));
        }
        progress.role_read_log_end = progress.role_read_log_end.max(end.next_event_id);
        Ok(superseded)
    }

    /// Applies one event about this failover's database. An event older than
    /// the last role read changes no role, because that read holds it; a
    /// refusal among them is still reported.
    fn apply_event(&self, event: &Event, older_than_role_read: bool) {
        if older_than_role_read && event.r#type != EventType::Denied {
            return;
        }
        if event.r#type == EventType::RoleChanged {
            // A role comes only from the event's role field; an event without
            // one changes nothing, whatever its message says.
            if let Some(role) = &event.role
                && !role.as_str().is_empty()
            {
                self.change_role(role.clone());
            }
        } else if event.r#type == EventType::Draining {
            // The daemon drains: it stops being the origin before it releases
            // the lock, so the app stops writing while no machine may take
            // over yet.
            self.change_role(Role::Unknown);
        } else if event.r#type == EventType::Denied {
            if !older_than_role_read {
                self.change_role(Role::Unknown);
            }
            self.notify(FailoverNotice::Denied(event.message.clone()));
        }
    }

    /// Makes the role unknown when the daemon did not answer or following
    /// ends, reports the failed read, and waits out the backoff, doubling it;
    /// while the role is known, the wait ends when the confirmation limit
    /// passes. Returns false when following ends: stopped, or `closed`,
    /// `sdk_unsupported`, or `daemon_unsupported`.
    async fn retry_after_error(&self, error: Error, progress: &mut FollowProgress) -> bool {
        if self.stop.is_cancelled() {
            // Stopped, or the client closed: no role notice.
            self.clear_role();
            return false;
        }
        let closed = error.is_code(ErrorCode::Closed);
        let ending = closed || error.is_code(ErrorCode::SdkUnsupported) || error.is_code(ErrorCode::DaemonUnsupported);
        if closed {
            self.clear_role();
        } else if ending || unanswered(&error) {
            self.lose_role(progress);
        }
        self.notify(FailoverNotice::Error(error));
        if ending {
            return false;
        }
        let mut delay = progress.delay;
        if self.current_role() != Role::Unknown {
            let confirmation_left =
                (progress.confirmed + ROLE_CONFIRMATION_LIMIT).saturating_duration_since(Instant::now());
            delay = delay.min(confirmation_left);
        }
        tokio::select! {
            () = self.stop.cancelled() => {
                self.clear_role();
                return false;
            }
            () = tokio::time::sleep(delay) => {}
        }
        progress.delay = (progress.delay * 2).min(MAXIMUM_RETRY_DELAY);
        true
    }
}
