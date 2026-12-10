//! Request building and answer decoding, apart from the transport: every
//! operation builds a [`Call`], the request to send and how long the daemon
//! may take, and its answer decodes into a generated model.

use std::fmt::Write as _;
use std::path::{Component, Path};
use std::time::Duration;

use serde::de::DeserializeOwned;
use serde_json::{Map, Value};

use crate::error::{Error, ErrorCode, Result};
use crate::{MINIMUM_DAEMON_VERSION, VERSION};

/// Sent with every call: `rust/<version>`.
pub(crate) const SDK_VERSION_HEADER: &str = "litebackup-sdk-version";
/// The daemon's version, on every answer.
pub(crate) const CLIENT_VERSION_HEADER: &str = "litebackup-client-version";
/// The response header with the ID of the request, to quote in a report.
pub(crate) const REQUEST_ID_HEADER: &str = "litebackup-request-id";
/// Added to a call's server-side timeout for its client-side deadline, so the
/// daemon's own `timeout` answer arrives first.
pub(crate) const DEADLINE_GRACE: Duration = Duration::from_secs(30);
/// How long an event long-poll waits unless the caller sets its wait.
pub(crate) const EVENT_WAIT: Duration = Duration::from_secs(30);
/// The first backoff of a watcher's failed long-poll, doubling up to
/// [`MAXIMUM_RETRY_DELAY`].
pub(crate) const FIRST_RETRY_DELAY: Duration = Duration::from_millis(250);
/// The longest backoff of a watcher's failed long-poll.
pub(crate) const MAXIMUM_RETRY_DELAY: Duration = Duration::from_secs(10);
/// Limits one answer's body.
pub(crate) const RESPONSE_LIMIT: usize = 64 << 20;
/// The page size listings read when the caller sets none, and the largest.
pub(crate) const DEFAULT_PAGE_LIMIT: u32 = 100;
pub(crate) const MAXIMUM_PAGE_LIMIT: u32 = 1000;

/// The value of [`SDK_VERSION_HEADER`].
pub(crate) fn sdk_version_value() -> String {
    format!("rust/{VERSION}")
}

/// How a call is sent.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Method {
    Get,
    Post,
}

impl Method {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Get => "GET",
            Self::Post => "POST",
        }
    }
}

/// One request: its method, path, query, JSON body, and the server-side
/// timeout that gives it a client-side deadline.
#[derive(Debug, Clone)]
pub(crate) struct Call {
    pub(crate) method: Method,
    pub(crate) path: &'static str,
    pub(crate) query: Vec<(&'static str, String)>,
    pub(crate) body: Option<Map<String, Value>>,
    pub(crate) server_timeout: Option<Duration>,
}

impl Call {
    pub(crate) fn get(path: &'static str, query: Vec<(&'static str, String)>) -> Self {
        Self { method: Method::Get, path, query, body: None, server_timeout: None }
    }

    pub(crate) fn post(path: &'static str, body: Body) -> Self {
        Self { method: Method::Post, path, query: Vec::new(), body: Some(body.0), server_timeout: None }
    }

    /// Gives the call a client-side deadline of the server-side timeout plus
    /// [`DEADLINE_GRACE`]; none leaves it without a deadline.
    pub(crate) fn with_timeout(mut self, server_timeout: Option<Duration>) -> Self {
        self.server_timeout = server_timeout.filter(|timeout| !timeout.is_zero());
        self
    }

    /// The client-side deadline, measured from when the call is made.
    pub(crate) fn deadline(&self) -> Option<Duration> {
        self.server_timeout.map(|timeout| timeout.saturating_add(DEADLINE_GRACE))
    }

    /// The path and its query, percent-encoded.
    pub(crate) fn target(&self) -> String {
        let mut target = self.path.to_owned();
        for (index, (key, value)) in self.query.iter().enumerate() {
            target.push(if index == 0 { '?' } else { '&' });
            target.push_str(&percent_encode(key));
            target.push('=');
            target.push_str(&percent_encode(value));
        }
        target
    }
}

/// Percent-encodes a query key or value, keeping only unreserved characters.
fn percent_encode(text: &str) -> String {
    let mut encoded = String::with_capacity(text.len());
    for byte in text.bytes() {
        if byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'.' | b'_' | b'~') {
            encoded.push(char::from(byte));
        } else {
            let _ = write!(encoded, "%{byte:02X}");
        }
    }
    encoded
}

/// A request body that leaves the daemon's defaults off the wire: only
/// settings that differ from the default are sent.
#[derive(Debug, Default)]
pub(crate) struct Body(Map<String, Value>);

impl Body {
    pub(crate) fn new() -> Self {
        Self::default()
    }

    /// A text field sent as it is, even empty, as a required name is.
    pub(crate) fn text(mut self, key: &str, value: &str) -> Self {
        self.0.insert(key.to_owned(), Value::from(value));
        self
    }

    /// A text field sent unless it is unset or empty.
    pub(crate) fn optional_text(mut self, key: &str, value: Option<&str>) -> Self {
        if let Some(value) = value.filter(|value| !value.is_empty()) {
            self.0.insert(key.to_owned(), Value::from(value));
        }
        self
    }

    /// A flag sent only when it is true.
    pub(crate) fn flag(mut self, key: &str, value: bool) -> Self {
        if value {
            self.0.insert(key.to_owned(), Value::Bool(true));
        }
        self
    }

    /// A duration sent in whole milliseconds unless it is unset or zero.
    pub(crate) fn millis(mut self, key: &str, value: Option<Duration>) -> Self {
        if let Some(duration) = value.filter(|duration| !duration.is_zero()) {
            self.0.insert(key.to_owned(), Value::from(millis(duration)));
        }
        self
    }

    /// A number sent unless it is unset.
    pub(crate) fn integer(mut self, key: &str, value: Option<i64>) -> Self {
        if let Some(value) = value {
            self.0.insert(key.to_owned(), Value::from(value));
        }
        self
    }

    /// Any value, sent as it is.
    pub(crate) fn value(mut self, key: &str, value: Value) -> Self {
        self.0.insert(key.to_owned(), value);
        self
    }
}

/// A duration in whole milliseconds, as the API takes it.
pub(crate) fn millis(duration: Duration) -> u64 {
    u64::try_from(duration.as_millis()).unwrap_or(u64::MAX)
}

/// A duration in whole milliseconds rounded half up, so half a millisecond
/// is 1: an event wait's `wait_millis`, which is 0, and not sent, only for a
/// wait under half a millisecond.
pub(crate) fn rounded_millis(duration: Duration) -> u64 {
    millis(duration.saturating_add(Duration::from_micros(500)))
}

/// Resolves a path against the working directory and cleans it lexically,
/// removing `.` and `..` segments; the daemon needs absolute paths. A path
/// that is not UTF-8 cannot go into a request and is `invalid_argument`.
pub(crate) fn absolute_path(path: &Path) -> Result<String> {
    let joined = if path.is_absolute() {
        path.to_path_buf()
    } else {
        let directory = std::env::current_dir().map_err(|error| {
            Error::invalid_argument(format!(
                "the working directory cannot be read, so {} cannot be resolved: {error}",
                path.display()
            ))
        })?;
        directory.join(path)
    };
    let mut segments: Vec<&str> = Vec::new();
    for component in joined.components() {
        match component {
            Component::Normal(segment) => segments.push(
                segment
                    .to_str()
                    .ok_or_else(|| Error::invalid_argument(format!("{} is not a UTF-8 path", path.display())))?,
            ),
            Component::ParentDir => {
                segments.pop();
            }
            Component::RootDir | Component::CurDir | Component::Prefix(_) => {}
        }
    }
    Ok(format!("/{}", segments.join("/")))
}

/// Whether a path argument holds something.
pub(crate) fn supplied(path: Option<&Path>) -> Option<&Path> {
    path.filter(|path| !path.as_os_str().is_empty())
}

/// A time as the API takes it: UTC with `Z`, and fractional seconds only
/// when they are not zero, trailing zeros removed.
pub(crate) fn wire_time(time: jiff::Timestamp) -> String {
    time.to_string()
}

/// Orders dotted numeric versions, ignoring any `-suffix`; parts that are
/// not numbers count as zero.
pub(crate) fn compare_versions(left: &str, right: &str) -> std::cmp::Ordering {
    fn parts(version: &str) -> Vec<u64> {
        let release = version.split('-').next().unwrap_or_default();
        release.split('.').map(|part| part.parse().unwrap_or(0)).collect()
    }
    let (left_parts, right_parts) = (parts(left), parts(right));
    for index in 0..left_parts.len().max(right_parts.len()) {
        let left_part = left_parts.get(index).copied().unwrap_or(0);
        let right_part = right_parts.get(index).copied().unwrap_or(0);
        if left_part != right_part {
            return left_part.cmp(&right_part);
        }
    }
    std::cmp::Ordering::Equal
}

/// Litebackup 2.0.0, which works with no 1.x peer; a daemon older than it is
/// a 1.x daemon.
const FIRST_VERSION: &str = "2.0.0";

/// Refuses a daemon older than [`MINIMUM_DAEMON_VERSION`], or one that does
/// not report its version, saying how to replace it. `sent` says the refused
/// answer was to a call the daemon received, which it may have carried out.
pub(crate) fn check_daemon_version(daemon_version: &str, session: Option<&str>, sent: bool) -> Result<()> {
    if !daemon_version.is_empty()
        && compare_versions(daemon_version, MINIMUM_DAEMON_VERSION) != std::cmp::Ordering::Less
    {
        return Ok(());
    }
    let reported = if daemon_version.is_empty() {
        "does not report its version".to_owned()
    } else {
        format!("is version {daemon_version}")
    };
    let acted = if sent { "The request was sent, and the daemon may have acted on it. " } else { "" };
    // A 1.x daemon cannot be upgraded in place: 2.0.0 reads nothing 1.x wrote.
    let fresh_install =
        if !daemon_version.is_empty() && compare_versions(daemon_version, FIRST_VERSION) == std::cmp::Ordering::Less {
            "Litebackup 2.0.0 does not work with 1.x daemons and does not upgrade data written by 1.x, \
             so start a fresh installation. "
        } else {
            ""
        };
    let drain = session
        .map_or_else(|| "litebackup drain".to_owned(), |session| format!("litebackup drain --session {session}"));
    Err(Error::new(
        ErrorCode::DaemonUnsupported,
        format!(
            "the litebackup daemon {reported}, and this SDK needs {MINIMUM_DAEMON_VERSION} or later. \
             {acted}{fresh_install}Upgrade the server and all clients together. \
             First stop the daemon with `{drain}`, \
             or stop the service if `litebackup install service` runs it; \
             then install litebackup {MINIMUM_DAEMON_VERSION} on the server and all clients \
             and restart them"
        ),
    ))
}

/// The error of a non-200 answer. A JSON object gives its `request_id` (else
/// the response header's) and its `field`, with or without a code; with a
/// string code it gives that code verbatim, its message, and the saved rule
/// of `rule_exists` when it is not null. Anything else is `http_<status>`
/// with the trimmed text, or a code-less object's message.
pub(crate) fn response_error(status: u16, header_request_id: Option<&str>, body: &[u8]) -> Error {
    let text = String::from_utf8_lossy(body);
    let header_request_id = header_request_id.filter(|id| !id.is_empty()).map(str::to_owned);
    let fallback = Error::new(format!("http_{status}"), text.trim().to_owned()).with_status(status);
    let Ok(Value::Object(mut fields)) = serde_json::from_str::<Value>(&text) else {
        return fallback.with_request_id(header_request_id);
    };
    let code = fields.remove("code");
    let message = match fields.remove("message") {
        Some(Value::String(message)) => Some(message),
        _ => None,
    };
    let request_id = match fields.remove("request_id") {
        Some(Value::String(id)) if !id.is_empty() => Some(id),
        _ => header_request_id,
    };
    let field = match fields.remove("field") {
        Some(Value::String(field)) => Some(field),
        _ => None,
    };
    let error = match code {
        Some(Value::String(code)) if !code.is_empty() => {
            Error::new(code, message.unwrap_or_default()).with_status(status).with_answer_fields(&fields)
        }
        _ => match message {
            Some(message) => Error::new(format!("http_{status}"), message).with_status(status),
            None => fallback,
        },
    };
    error.with_request_id(request_id).with_field(field)
}

/// Decodes a 200 answer, or fails with `invalid_response`.
pub(crate) fn decode_answer<T: DeserializeOwned>(path: &str, body: &[u8]) -> Result<T> {
    serde_json::from_slice(body).map_err(|error| {
        Error::new(ErrorCode::InvalidResponse, format!("decoding {path}: {error}")).with_status(200).with_source(error)
    })
}

/// A page limit the daemon accepts: from 1 to 1000, or 100 when unset.
pub(crate) fn page_limit(limit: Option<u32>) -> Result<String> {
    match limit {
        None => Ok(DEFAULT_PAGE_LIMIT.to_string()),
        Some(limit) if (1..=MAXIMUM_PAGE_LIMIT).contains(&limit) => Ok(limit.to_string()),
        Some(_) => Err(Error::invalid_argument("the limit must be from 1 to 1000")),
    }
}

/// The query of a list page: its cursor, when there is one, and its limit.
pub(crate) fn page_query(cursor: Option<&str>, limit: Option<u32>) -> Result<Vec<(&'static str, String)>> {
    let mut query = vec![("limit", page_limit(limit)?)];
    if let Some(cursor) = cursor.filter(|cursor| !cursor.is_empty()) {
        query.push(("cursor", cursor.to_owned()));
    }
    Ok(query)
}

/// The page size of the list calls that read every page: the most a page
/// holds.
pub(crate) const LIST_PAGE_LIMIT: u32 = 1000;

/// Errors that end an event watch instead of being retried.
pub(crate) fn ends_watch(error: &Error) -> bool {
    [
        ErrorCode::SdkUnsupported,
        ErrorCode::DaemonUnsupported,
        ErrorCode::Closed,
        ErrorCode::Cancelled,
        ErrorCode::InvalidArgument,
        ErrorCode::CursorExpired,
    ]
    .contains(error.code())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::cmp::Ordering;

    #[test]
    fn versions_compare_numbers_and_ignore_suffixes() {
        assert_eq!(compare_versions("1.12.0", "1.9.9"), Ordering::Greater);
        assert_eq!(compare_versions("1.1.0-rc.1", "1.1.0"), Ordering::Equal);
        assert_eq!(compare_versions("1.1", "1.1.0"), Ordering::Equal);
        assert_eq!(compare_versions("1.x.0", "1.0.0"), Ordering::Equal);
    }

    #[test]
    fn paths_are_absolute_and_cleaned() {
        assert_eq!(absolute_path(Path::new("/a/./b/../c//d")).ok().as_deref(), Some("/a/c/d"));
        assert_eq!(absolute_path(Path::new("/../..")).ok().as_deref(), Some("/"));
    }

    #[test]
    fn queries_are_percent_encoded() {
        let call = Call::get("/v1/databases/get", vec![("name", "agents/42 a.sqlite".to_owned())]);
        assert_eq!(call.target(), "/v1/databases/get?name=agents%2F42%20a.sqlite");
    }

    #[test]
    fn errors_preserve_unknown_codes_and_fall_back_to_the_status() {
        let error = response_error(
            503,
            None,
            br#"{"code":"bucket_unreachable","message":"m","request_id":"r1","field":"x","extra":1}"#,
        );
        assert_eq!((error.code().as_str(), error.message(), error.status()), ("bucket_unreachable", "m", 503));
        assert_eq!((error.request_id(), error.field()), (Some("r1"), Some("x")));
        let error = response_error(502, Some("req-1"), b"  <html>bad gateway</html>\n");
        assert_eq!((error.code().as_str(), error.message()), ("http_502", "<html>bad gateway</html>"));
        assert_eq!((error.request_id(), error.field()), (Some("req-1"), None));
        let error = response_error(500, None, br#"{"message":"no code"}"#);
        assert_eq!((error.code().as_str(), error.message()), ("http_500", "no code"));
    }

    #[test]
    fn an_object_without_a_code_has_its_request_id_and_field() {
        let error = response_error(500, Some("header-id"), br#"{"code":7,"request_id":"r1","field":"path"}"#);
        assert_eq!(error.code().as_str(), "http_500");
        assert_eq!((error.request_id(), error.field()), (Some("r1"), Some("path")));
        let error = response_error(500, Some("header-id"), br#"{"message":"m","request_id":""}"#);
        assert_eq!(error.request_id(), Some("header-id"));
        let error = response_error(500, None, br#"{"message":"m","request_id":""}"#);
        assert_eq!(error.request_id(), None);
    }

    #[test]
    fn a_rule_comes_only_from_rule_exists() {
        let rule = r#"{"id":"r1","path":"/a.db","name":"a.db","name_prefix":"","watch":"poll","maximum_local_databases":0,"offload_durability":"server","offload_rollback_journal":false,"failover":false}"#;
        let exists = format!(r#"{{"code":"rule_exists","message":"m","rule":{rule}}}"#);
        let error = response_error(409, None, exists.as_bytes());
        assert_eq!(error.rule().map(|rule| rule.id.as_str()), Some("r1"));
        let conflict = format!(r#"{{"code":"conflict","message":"m","rule":{rule}}}"#);
        assert!(response_error(409, None, conflict.as_bytes()).rule().is_none());
        let null = response_error(409, None, br#"{"code":"rule_exists","message":"m","rule":null}"#);
        assert!(null.rule().is_none());
    }
}
