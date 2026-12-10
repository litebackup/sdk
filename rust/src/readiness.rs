//! Whether this machine may take a write now: [`WriterReadiness`].

use std::time::Duration;

use jiff::SignedDuration;
use tokio::time::Instant;

use crate::client::Client;
use crate::error::{Error, ErrorCode, Result};
use crate::models::{ReadinessAnswer, ReadinessReason};
use crate::options::option_setters;
use crate::wire::{self, Call};

/// The lease a writer must have left unless
/// [`WriterReadyOptions::minimum_lease`] sets it; the daemon's own default, so it
/// is not sent.
const DEFAULT_MINIMUM_LEASE: Duration = Duration::from_secs(5);
/// How long a readiness check waits for the daemon unless
/// [`WriterReadyOptions::timeout`] sets it.
const DEFAULT_TIMEOUT: Duration = Duration::from_millis(500);

/// Options of [`Databases::writer_ready`](crate::Databases::writer_ready) and
/// [`Failover::writer_ready`](crate::Failover::writer_ready).
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct WriterReadyOptions {
    /// The lease that must be left, after the call's round trip, for this
    /// machine to be ready: a write started now finishes before another
    /// machine may take over. 5 seconds, the daemon's default, when unset or
    /// zero.
    pub minimum_lease: Option<Duration>,
    /// How long to wait for the daemon's answer, connecting included, before
    /// answering [`ReadinessReason::Unavailable`]; 500 milliseconds when
    /// unset or zero.
    pub timeout: Option<Duration>,
}

option_setters!(WriterReadyOptions {
    minimum_lease: Duration => Some(minimum_lease),
    timeout: Duration => Some(timeout),
});

/// Whether this machine may take a write to a database now, and why not.
///
/// The daemon decides from the writer lock and the database's status, and
/// the SDK takes the call's round trip from the lease it reports.
#[derive(Debug)]
#[non_exhaustive]
pub struct WriterReadiness {
    /// The database's name.
    pub name: String,
    /// Whether this machine may take a write now.
    pub ready: bool,
    /// The first check that failed, or none when ready.
    pub reason: Option<ReadinessReason>,
    /// The writer's lease left after the call's round trip, negative once it
    /// ran out, or none when no machine holds the lock or the daemon did not
    /// answer.
    pub lease_remaining: Option<SignedDuration>,
    /// With [`ReadinessReason::Unavailable`], the failure that left the
    /// answer unknown: a timeout, a connection that failed, or a daemon
    /// error such as `unavailable`, `timeout`, `cancelled`, or
    /// `client_unsupported`.
    pub error: Option<Error>,
}

impl WriterReadiness {
    /// Not ready for a reason the SDK knows without asking the daemon.
    pub(crate) fn not_ready(name: &str, reason: ReadinessReason) -> Self {
        Self { name: name.to_owned(), ready: false, reason: Some(reason), lease_remaining: None, error: None }
    }

    /// Not ready because the answer is unknown, with the failure.
    fn unavailable(name: &str, error: Error) -> Self {
        Self { error: Some(error), ..Self::not_ready(name, ReadinessReason::Unavailable) }
    }
}

impl From<ReadinessAnswer> for WriterReadiness {
    fn from(answer: ReadinessAnswer) -> Self {
        Self {
            name: answer.name,
            ready: answer.ready,
            reason: answer.reason,
            lease_remaining: answer.lease_remaining,
            error: None,
        }
    }
}

/// Whether a failed readiness call returns its error instead of answering
/// [`ReadinessReason::Unavailable`]: a bad argument, a name this machine does
/// not track, and a closed client. Every other failure answers unavailable.
fn returns_error(error: &Error) -> bool {
    error.is_code(ErrorCode::InvalidArgument) || error.is_code(ErrorCode::NotFound) || error.is_code(ErrorCode::Closed)
}

/// Asks the daemon whether this machine may write `name` now.
pub(crate) async fn writer_ready(client: &Client, name: &str, options: &WriterReadyOptions) -> Result<WriterReadiness> {
    client.check_open()?;
    let minimum_lease =
        options.minimum_lease.filter(|minimum_lease| !minimum_lease.is_zero()).unwrap_or(DEFAULT_MINIMUM_LEASE);
    let timeout = options.timeout.filter(|timeout| !timeout.is_zero()).unwrap_or(DEFAULT_TIMEOUT);
    let mut query = vec![("name", name.to_owned())];
    if minimum_lease != DEFAULT_MINIMUM_LEASE {
        query.push(("minimum_lease_millis", wire::millis(minimum_lease).to_string()));
    }
    let started = Instant::now();
    let call = Call::get("/v1/databases/check-writer-readiness", query);
    let answered = tokio::time::timeout(timeout, client.call::<ReadinessAnswer>(call)).await;
    let answer = match answered {
        Err(_) => {
            let error = Error::new(
                ErrorCode::Timeout,
                format!("the daemon did not answer within {} ms", wire::millis(timeout)),
            );
            return Ok(WriterReadiness::unavailable(name, error));
        }
        Ok(Err(error)) if returns_error(&error) => return Err(error),
        Ok(Err(error)) => return Ok(WriterReadiness::unavailable(name, error)),
        Ok(Ok(answer)) => answer,
    };
    let round_trip = SignedDuration::try_from(started.elapsed()).unwrap_or(SignedDuration::MAX);
    let mut readiness = WriterReadiness::from(answer);
    if readiness.name.is_empty() {
        name.clone_into(&mut readiness.name);
    }
    readiness.lease_remaining = readiness.lease_remaining.map(|lease| lease.saturating_sub(round_trip));
    let minimum_lease = SignedDuration::try_from(minimum_lease).unwrap_or(SignedDuration::MAX);
    // A ready answer without a lease is not ready either.
    if readiness.ready && readiness.lease_remaining.is_none_or(|lease| lease <= minimum_lease) {
        readiness.ready = false;
        readiness.reason = Some(ReadinessReason::LeaseShort);
    }
    Ok(readiness)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// `responses/typed-values.json`'s `WriterReadiness` cases decode here,
    /// from the daemon's answer, whose type is not public.
    #[test]
    fn the_typed_values_fixture_decodes_writer_readiness() {
        let path =
            std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../testdata/contract/responses/typed-values.json");
        let fixture: serde_json::Value =
            serde_json::from_str(&std::fs::read_to_string(path).expect("the fixture")).expect("its JSON");
        let cases: Vec<&serde_json::Value> = fixture["cases"]
            .as_array()
            .expect("cases")
            .iter()
            .filter(|case| case["model"] == "WriterReadiness")
            .collect();
        assert!(!cases.is_empty(), "no WriterReadiness case");
        for case in cases {
            let answer: ReadinessAnswer = serde_json::from_value(case["body"].clone()).expect("an answer");
            let readiness = WriterReadiness::from(answer);
            let expected = &case["expect"];
            assert_eq!(Some(readiness.ready), expected["ready"].as_bool());
            assert_eq!(readiness.reason.as_ref().map(ReadinessReason::as_str), expected["reason"].as_str());
            let lease = expected["lease_remaining"].as_str().map(|text| {
                let millis: i64 = text.strip_suffix("ms").expect("milliseconds").parse().expect("a number");
                SignedDuration::from_millis(millis)
            });
            assert_eq!(readiness.lease_remaining, lease);
        }
    }
}
