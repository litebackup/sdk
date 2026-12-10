//! The one error type every call returns.

use std::fmt;

use serde_json::{Map, Value};

pub(crate) use crate::models::ErrorCode;
use crate::models::{BackupRule, Durability};

/// A boxed error from outside this crate, such as an adapter's or an I/O
/// error, kept as an [`Error`]'s source.
pub type BoxError = Box<dyn std::error::Error + Send + Sync + 'static>;

/// What every call of this crate returns.
pub type Result<T, E = Error> = std::result::Result<T, E>;

/// Every failure of this crate: an [`ErrorCode`], a message, the HTTP status
/// the daemon answered with (0 for errors this SDK raised itself), and the
/// request ID and the request field at fault when there are any.
///
/// A code the daemon sends is kept as sent, including codes this SDK has
/// never heard of ([`ErrorCode::Unrecognized`]). Check one code with
/// [`is_code`](Self::is_code), or match on [`code`](Self::code):
///
/// ```
/// # fn check(error: &litebackup::Error) {
/// use litebackup::ErrorCode;
///
/// if error.is_code(ErrorCode::LockUnavailable) {
///     // Another machine writes the database; try again later.
/// }
/// match error.code() {
///     ErrorCode::StillOpen => { /* close every connection, then release again */ }
///     _ => {}
/// }
/// # }
/// ```
///
/// Build a code to compare with from its constant, or from its wire text
/// with `ErrorCode::from("future_code")`, which gives the constant for a code
/// this SDK knows. Never build [`ErrorCode::Unrecognized`] directly: a listed
/// code wrapped in it is not equal to its constant under `==`, though
/// [`is_code`](Self::is_code) still matches it by its text.
pub struct Error {
    inner: Box<ErrorFields>,
}

struct ErrorFields {
    code: ErrorCode,
    message: String,
    status: u16,
    request_id: Option<String>,
    field: Option<String>,
    rule: Option<BackupRule>,
    source: Option<BoxError>,
    lease_cleanup: Option<LeaseCleanup>,
}

impl Error {
    /// An error with a code and a message, and status 0.
    pub(crate) fn new(code: impl Into<ErrorCode>, message: impl Into<String>) -> Self {
        Self {
            inner: Box::new(ErrorFields {
                code: code.into(),
                message: message.into(),
                status: 0,
                request_id: None,
                field: None,
                rule: None,
                source: None,
                lease_cleanup: None,
            }),
        }
    }

    /// `invalid_argument`: an argument failed local validation.
    pub(crate) fn invalid_argument(message: impl Into<String>) -> Self {
        Self::new(ErrorCode::InvalidArgument, message)
    }

    /// `closed`: the client was closed.
    pub(crate) fn closed() -> Self {
        Self::new(ErrorCode::Closed, "the client is closed")
    }

    /// `invalid_argument` for a call made outside a tokio runtime, which
    /// every call needs.
    pub(crate) fn no_runtime() -> Self {
        Self::invalid_argument("litebackup calls run on a tokio runtime; make the call inside one")
    }

    pub(crate) fn with_status(mut self, status: u16) -> Self {
        self.inner.status = status;
        self
    }

    pub(crate) fn with_request_id(mut self, request_id: Option<String>) -> Self {
        self.inner.request_id = request_id;
        self
    }

    pub(crate) fn with_field(mut self, field: Option<String>) -> Self {
        self.inner.field = field;
        self
    }

    /// Reads the saved rule of `rule_exists` from the daemon answer's other
    /// fields, which are otherwise not public.
    pub(crate) fn with_answer_fields(mut self, fields: &Map<String, Value>) -> Self {
        self.inner.rule = match fields.get("rule") {
            Some(rule) if self.inner.code == ErrorCode::RuleExists => serde_json::from_value(rule.clone()).ok(),
            _ => None,
        };
        self
    }

    pub(crate) fn with_source(mut self, source: impl Into<BoxError>) -> Self {
        self.inner.source = Some(source.into());
        self
    }

    pub(crate) fn with_lease_cleanup(mut self, cleanup: LeaseCleanup) -> Self {
        self.inner.lease_cleanup = Some(cleanup);
        self
    }

    /// The same error under another message, with this one as its source.
    pub(crate) fn with_new_message(self, message: String) -> Self {
        let mut error = Self::new(self.code().clone(), message)
            .with_status(self.status())
            .with_request_id(self.request_id().map(str::to_owned))
            .with_field(self.field().map(str::to_owned));
        error.inner.rule.clone_from(&self.inner.rule);
        error.inner.lease_cleanup.clone_from(&self.inner.lease_cleanup);
        error.with_source(self)
    }

    /// The error's code as sent: a code this SDK does not know is
    /// [`ErrorCode::Unrecognized`] with its text.
    #[must_use]
    pub fn code(&self) -> &ErrorCode {
        &self.inner.code
    }

    /// Whether the error's code is `code`, compared as sent, by its wire
    /// text: `ErrorCode::from("future_code")` matches a `future_code` answer
    /// this SDK does not know.
    ///
    /// ```
    /// # fn check(error: &litebackup::Error) -> bool {
    /// use litebackup::ErrorCode;
    ///
    /// error.is_code(ErrorCode::LockUnavailable) || error.is_code(ErrorCode::from("future_code"))
    /// # }
    /// ```
    #[must_use]
    #[expect(clippy::needless_pass_by_value, reason = "callers pass a constant, as every SDK's code check takes one")]
    pub fn is_code(&self, code: ErrorCode) -> bool {
        self.inner.code.as_str() == code.as_str()
    }

    /// What went wrong, in words meant for people.
    #[must_use]
    pub fn message(&self) -> &str {
        &self.inner.message
    }

    /// The HTTP status the daemon answered with, or 0 for an error this SDK
    /// raised itself, as when the daemon did not answer.
    #[must_use]
    pub fn status(&self) -> u16 {
        self.inner.status
    }

    /// The ID to quote when reporting a problem: the error answer's
    /// `request_id`, else its `Litebackup-Request-ID` header, else none, as
    /// for an error this SDK raised itself.
    #[must_use]
    pub fn request_id(&self) -> Option<&str> {
        self.inner.request_id.as_deref()
    }

    /// The request field at fault, when the daemon names one.
    #[must_use]
    pub fn field(&self) -> Option<&str> {
        self.inner.field.as_deref()
    }

    /// With `rule_exists`, the rule saved for the path with other settings.
    #[must_use]
    pub fn rule(&self) -> Option<&BackupRule> {
        self.inner.rule.as_ref()
    }

    /// For `lease_cleanup_failed`, which step of a pool's cleanup failed and
    /// what it left as it was; none for every other error.
    #[must_use]
    pub fn lease_cleanup(&self) -> Option<&LeaseCleanup> {
        self.inner.lease_cleanup.as_ref()
    }
}

impl fmt::Debug for Error {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        let mut debug = formatter.debug_struct("Error");
        debug.field("code", &self.inner.code).field("message", &self.message()).field("status", &self.status());
        if let Some(request_id) = self.request_id() {
            debug.field("request_id", &request_id);
        }
        if let Some(field) = self.field() {
            debug.field("field", &field);
        }
        if let Some(rule) = self.rule() {
            debug.field("rule", rule);
        }
        if let Some(cleanup) = self.lease_cleanup() {
            debug.field("lease_cleanup", cleanup);
        }
        if let Some(source) = &self.inner.source {
            debug.field("source", source);
        }
        debug.finish()
    }
}

impl fmt::Display for Error {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(formatter, "{}: {}", self.inner.code, self.message())
    }
}

impl std::error::Error for Error {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        self.inner.source.as_ref().map(|source| &**source as &(dyn std::error::Error + 'static))
    }
}

/// The step of a pool's cleanup that failed.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum LeaseCleanupStep {
    /// Closing the database's connection failed, so it was not released: it
    /// stays acquired by this machine with its file as it is. Close every
    /// connection, then call the pool's `release` again.
    Close,
    /// The release itself failed, as with `still_open` or an unreachable
    /// server. The file is intact; call the pool's `release` again before
    /// another machine needs the database.
    Release,
}

impl LeaseCleanupStep {
    /// The step's name: `close` or `release`.
    #[must_use]
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Close => "close",
            Self::Release => "release",
        }
    }
}

impl fmt::Display for LeaseCleanupStep {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

/// What a `lease_cleanup_failed` [`Error`] left as it was, from
/// [`Error::lease_cleanup`]: the step that failed, and the database and file
/// it was for. The [`Error`]'s source is the failure itself.
#[derive(Debug, Clone, PartialEq, Eq)]
#[non_exhaustive]
pub struct LeaseCleanup {
    /// The step that failed.
    pub step: LeaseCleanupStep,
    /// The database's name.
    pub name: String,
    /// The database's local file.
    pub path: std::path::PathBuf,
    /// For a failed close, whether the database stays acquired by this
    /// machine; none for a failed release.
    pub acquired: Option<bool>,
    /// For a failed release, the durability it waited for; none for a
    /// failed close.
    pub durability: Option<Durability>,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_error_stays_one_pointer_wide() {
        assert_eq!(size_of::<Error>(), size_of::<usize>());
    }

    #[test]
    fn display_shows_the_code_and_the_message() {
        let error = Error::new(ErrorCode::LockLost, "this machine lost the write lock");
        assert_eq!(error.to_string(), "lock_lost: this machine lost the write lock");
        assert_eq!(error.status(), 0);
        assert_eq!(*error.code(), ErrorCode::LockLost);
    }

    #[test]
    fn is_code_compares_the_code_as_sent() {
        let error = Error::new(ErrorCode::NotFound, "");
        assert!(error.is_code(ErrorCode::NotFound));
        assert!(error.is_code(ErrorCode::from("not_found")));
        assert!(error.is_code(ErrorCode::Unrecognized("not_found".to_owned())));
        assert!(!error.is_code(ErrorCode::LockUnavailable));
        let future = Error::new("future_code", "");
        assert!(future.is_code(ErrorCode::from("future_code")));
        assert!(!future.is_code(ErrorCode::from("unknown")));
    }

    #[test]
    fn a_code_this_sdk_does_not_know_reads_as_its_wire_text() {
        let error = Error::new("quota_low", "m");
        assert_eq!(*error.code(), ErrorCode::Unrecognized("quota_low".to_owned()));
        assert_eq!(error.code().as_str(), "quota_low");
    }

    #[test]
    fn a_new_message_retains_the_rule_and_the_lease_cleanup() {
        let cleanup = LeaseCleanup {
            step: LeaseCleanupStep::Close,
            name: "main.sqlite".to_owned(),
            path: "/var/lib/app/main.sqlite".into(),
            acquired: Some(true),
            durability: None,
        };
        let error = Error::new(ErrorCode::LeaseCleanupFailed, "m").with_lease_cleanup(cleanup.clone());
        let renamed = error.with_new_message("n".to_owned());
        assert_eq!(renamed.lease_cleanup(), Some(&cleanup));
        assert!(renamed.is_code(ErrorCode::LeaseCleanupFailed));
    }
}
