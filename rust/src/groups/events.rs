//! `client.events()` and `client.session()`.

use std::collections::VecDeque;
use std::time::Duration;

use futures_core::Stream;
use serde_json::Value;

use crate::client::Client;
use crate::error::{Error, ErrorCode, Result};
use crate::models::{Durability, Event, EventList, EventType, ShutdownResult, Status, StatusSummary};
use crate::options::option_setters;
use crate::page::{Page, PageOptions};
use crate::wire::{self, Body, Call, EVENT_WAIT, FIRST_RETRY_DELAY, MAXIMUM_RETRY_DELAY};

/// Selects a page of events: [`Events::page`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct EventPageOptions {
    /// Returns events with IDs greater than this one; -1 returns none, to
    /// follow events from now on. The oldest events when unset. Not with a
    /// cursor, even 0.
    pub after: Option<i64>,
    /// The previous page's `next_cursor`, instead of `after`; an empty one
    /// is none. It is opaque, though it holds an event ID.
    pub cursor: Option<String>,
    /// Waits up to this long for the first new event.
    pub wait: Option<Duration>,
    /// Returns at most this many events.
    pub limit: Option<u32>,
}

option_setters!(EventPageOptions {
    after: i64 => Some(after),
    cursor: impl Into<String> => Some(cursor.into()),
    wait: Duration => Some(wait),
    limit: u32 => Some(limit),
});

/// Where [`Events::watch`] starts and how long each long-poll waits.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct WatchOptions {
    /// Follows events after this ID; -1 starts at the end of the log.
    pub after: i64,
    /// Yields only events of these types; every type when unset. An empty
    /// list is `invalid_argument`.
    pub types: Option<Vec<EventType>>,
    /// Yields only events about the database with this name.
    pub name: Option<String>,
    /// How long each long-poll waits; 30 seconds when unset.
    pub wait: Option<Duration>,
}

option_setters!(WatchOptions {
    after: i64 => after,
    types: impl IntoIterator<Item = EventType> => Some(types.into_iter().collect()),
    name: impl Into<String> => Some(name.into()),
    wait: Duration => Some(wait),
});

/// Options of [`Session::shutdown`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct ShutdownOptions {
    /// How far every final sync must reach: server, bucket, or
    /// [`Durability::None`] to return without waiting.
    pub durability: Option<Durability>,
    /// Bounds the shutdown.
    pub timeout: Option<Duration>,
}

option_setters!(ShutdownOptions {
    durability: Durability => Some(durability),
    timeout: Duration => Some(timeout),
});

/// The daemon's event log; [`Client::events`].
#[derive(Debug, Clone, Copy)]
pub struct Events<'c> {
    client: &'c Client,
}

impl<'c> Events<'c> {
    pub(crate) fn new(client: &'c Client) -> Self {
        Self { client }
    }

    /// One page of events, oldest first, after an event ID (`after`) or after
    /// a page (`cursor`, its `next_cursor`), waiting up to `wait` for the
    /// first new one. The page always has a next cursor, the position it
    /// read up to, even when it holds no events: the page from `after(-1)`
    /// holds none, and its cursor reads on from the end of the log as it
    /// was then.
    ///
    /// # Errors
    ///
    /// `invalid_argument`, before anything is sent, for `after` and `cursor`
    /// together, `after(0)` included, or a cursor no page returned, and
    /// `cursor_expired` for a position older than the oldest event the
    /// daemon keeps.
    pub async fn page(&self, options: EventPageOptions) -> Result<Page<Event>> {
        let page = self.list(options).await?;
        // The daemon follows events by ID: the cursor is the position the
        // page read up to, with or without events.
        Ok(Page::new(page.events, Some(page.next_event_id.to_string())))
    }

    /// One page of events as the daemon answers it, with `next_event_id`,
    /// the ID a watch follows from.
    pub(crate) async fn list(&self, options: EventPageOptions) -> Result<EventList> {
        let cursor = options.cursor.filter(|cursor| !cursor.is_empty());
        if options.after.is_some() && cursor.is_some() {
            return Err(Error::invalid_argument("an event page takes after or cursor, not both"));
        }
        // A cursor is sent exactly as given, "0" included; an after of 0 is
        // the daemon's default and is left out.
        let after = match cursor {
            None => options.after.filter(|after| *after != 0),
            Some(cursor) => Some(event_cursor(&cursor)?),
        };
        let mut query = Vec::new();
        if let Some(after) = after {
            query.push(("after_event_id", after.to_string()));
        }
        let wait = options.wait.filter(|wait| !wait.is_zero());
        // A wait that comes to 0 ms, rounded half up, is no wait:
        // wait_millis=0 is never sent.
        if let Some(wait_millis) = wait.map(wire::rounded_millis).filter(|millis| *millis > 0) {
            query.push(("wait_millis", wait_millis.to_string()));
        }
        if let Some(limit) = options.limit.filter(|limit| *limit > 0) {
            query.push(("limit", limit.to_string()));
        }
        let answer: Value = self.client.call(Call::get("/v1/events/list", query).with_timeout(wait)).await?;
        // The spec requires next_event_id: read as 0, a missing one would
        // follow the log again from its oldest event.
        if answer.get("next_event_id").is_none_or(Value::is_null) {
            return Err(Error::new(
                ErrorCode::InvalidResponse,
                "the daemon answered an event page without next_event_id",
            )
            .with_status(200));
        }
        serde_json::from_value(answer).map_err(|error| {
            Error::new(ErrorCode::InvalidResponse, format!("decoding /v1/events/list: {error}"))
                .with_status(200)
                .with_source(error)
        })
    }

    /// Events, oldest first, by long-polling as the stream is read, until
    /// the caller drops it, only those of `types` and about `name` when set;
    /// the cursor moves past the events it skips. A failed long-poll is tried again from the same
    /// cursor, with backoff from 250 ms up to 10 s; `sdk_unsupported`,
    /// `daemon_unsupported`, `closed`, `invalid_argument`, and
    /// `cursor_expired` (the cursor is older than the oldest event the daemon
    /// keeps; choose a new one, -1 for the log's end) end the stream with
    /// that error. An empty `types` ends it with `invalid_argument` before
    /// anything is sent.
    #[allow(clippy::needless_pass_by_value, reason = "every call takes its options by value")]
    pub fn watch(&self, options: WatchOptions) -> impl Stream<Item = Result<Event>> + Send + 'c {
        let client = self.client;
        let wait = options.wait.filter(|wait| !wait.is_zero()).unwrap_or(EVENT_WAIT);
        let watch = WatchState {
            cursor: options.after,
            types: options.types,
            name: options.name,
            buffered: VecDeque::new(),
            delay: FIRST_RETRY_DELAY,
            ended: false,
        };
        let empty_types = watch.types.as_ref().is_some_and(Vec::is_empty);
        futures_util::stream::unfold(watch, move |mut watch| async move {
            if empty_types && !watch.ended {
                watch.ended = true;
                let error = Error::invalid_argument("types needs at least one event type, or none for every type");
                return Some((Err(error), watch));
            }
            loop {
                if let Some(event) = watch.buffered.pop_front() {
                    return Some((Ok(event), watch));
                }
                if watch.ended {
                    return None;
                }
                let page = Events::new(client).list(EventPageOptions::default().after(watch.cursor).wait(wait)).await;
                match page {
                    Ok(page) => {
                        watch.delay = FIRST_RETRY_DELAY;
                        for event in &page.events {
                            watch.cursor = watch.cursor.max(event.id);
                        }
                        watch.cursor = watch.cursor.max(page.next_event_id);
                        for event in page.events {
                            if watch.wanted(&event) {
                                watch.buffered.push_back(event);
                            }
                        }
                    }
                    Err(error) if wire::ends_watch(&error) => {
                        watch.ended = true;
                        return Some((Err(error), watch));
                    }
                    Err(error) => {
                        report_retry(&error);
                        if let Err(error) = client.sleep(watch.delay).await {
                            watch.ended = true;
                            return Some((Err(error), watch));
                        }
                        watch.delay = (watch.delay * 2).min(MAXIMUM_RETRY_DELAY);
                    }
                }
            }
        })
    }
}

/// Where [`Events::watch`] is.
struct WatchState {
    cursor: i64,
    types: Option<Vec<EventType>>,
    name: Option<String>,
    buffered: VecDeque<Event>,
    delay: Duration,
    ended: bool,
}

impl WatchState {
    /// Whether the watch yields an event: one of its types, about its
    /// database, when it names them.
    fn wanted(&self, event: &Event) -> bool {
        self.types.as_ref().is_none_or(|types| types.contains(&event.r#type))
            && self.name.as_deref().is_none_or(|name| event.name.as_deref() == Some(name))
    }
}

/// The event ID a page's cursor names: the decimal digits of an integer
/// from 0 to 2^63-1, with no sign, space, or leading zero.
fn event_cursor(cursor: &str) -> Result<i64> {
    let digits = !cursor.is_empty() && cursor.bytes().all(|byte| byte.is_ascii_digit());
    let canonical = digits && (cursor == "0" || !cursor.starts_with('0'));
    canonical
        .then(|| cursor.parse::<i64>().ok())
        .flatten()
        .ok_or_else(|| Error::invalid_argument(format!("{cursor:?} is not an events cursor")))
}

/// Reports a long-poll a watch tries again, through `tracing` when enabled.
fn report_retry(error: &Error) {
    #[cfg(feature = "tracing")]
    tracing::warn!(code = error.code().as_str(), message = error.message(), "an event long-poll failed; trying again");
    #[cfg(not(feature = "tracing"))]
    let _ = error;
}

/// The session; [`Client::session`].
#[derive(Debug, Clone, Copy)]
pub struct Session<'c> {
    client: &'c Client,
}

impl<'c> Session<'c> {
    pub(crate) fn new(client: &'c Client) -> Self {
        Self { client }
    }

    /// Counts of all tracked databases by public state.
    ///
    /// # Errors
    ///
    /// The daemon's error, or a transport or decoding error.
    pub async fn summary(&self) -> Result<StatusSummary> {
        self.client.call(Call::get("/v1/status/get-summary", vec![])).await
    }

    /// The session, its server, and one page of the databases on this
    /// machine; pass its `next_cursor` as `cursor` to continue.
    ///
    /// # Errors
    ///
    /// `invalid_argument` for a limit outside 1 to 1000.
    pub async fn status(&self, options: PageOptions) -> Result<Status> {
        let query = wire::page_query(options.cursor.as_deref(), options.limit)?;
        self.client.call(Call::get("/v1/status/get", query)).await
    }

    /// Syncs every database a final time, releases every write lock, ends the
    /// session, and stops the daemon. Each database it could not sync or
    /// release is in `failures`, with its code, and keeps any write lock it
    /// holds; the session and the daemon then stay. An empty `failures` is the
    /// only complete shutdown. [`Client::close`] never does this.
    ///
    /// # Errors
    ///
    /// The daemon's error, or `timeout` past the timeout.
    pub async fn shutdown(&self, options: ShutdownOptions) -> Result<ShutdownResult> {
        let body = Body::new()
            .optional_text("durability", options.durability.as_ref().map(Durability::as_str))
            .millis("timeout_millis", options.timeout);
        self.client.call(Call::post("/v1/sessions/shutdown", body).with_timeout(options.timeout)).await
    }
}
