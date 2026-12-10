//! The writer-readiness fixtures in `../testdata/contract/readiness`, which
//! every SDK runs: `databases.writer_ready` against the fake daemon, and
//! `failover.writer_ready` on a failover handle started with the fixture's
//! role.
#![allow(clippy::expect_used, clippy::unwrap_used, reason = "tests assert with expect")]

mod support;

use std::collections::BTreeMap;
use std::time::Duration;

use jiff::SignedDuration;
use litebackup::{Client, Failover, FailoverOptions, ReadinessReason, WriterReadiness, WriterReadyOptions};
use serde_json::{Map, Value, json};
use support::{Answer, FakeDaemon, client_to, fixture_names, read_fixture, skip_reason};

const WRITER_READY: &str = "/v1/databases/check-writer-readiness";
const EVENTS: &str = "/v1/events/list";

/// A fixture duration that may be negative, such as `-1000ms`.
fn signed_duration(text: &str) -> SignedDuration {
    let (negative, magnitude) = text.strip_prefix('-').map_or((false, text), |magnitude| (true, magnitude));
    let duration = SignedDuration::try_from(support::duration(magnitude)).expect("a duration in range");
    if negative { -duration } else { duration }
}

/// The answers that start a failover whose start reports `role`: the log's
/// end, the start, and long-polls that bring nothing.
fn failover_answers(role: &str) -> Vec<Answer> {
    let draining = role == "unknown";
    let started_role = if draining { "origin" } else { role };
    let database = json!({
        "name": "main.sqlite",
        "path": "/var/lib/app/main.sqlite",
        "role": started_role,
        "state": "synced",
        "failover": true,
        "draining": draining,
    });
    vec![
        Answer::json(EVENTS, &json!({"events": [], "next_event_id": 5}))
            .query(query(&[("after_event_id", "-1")]))
            .uses(1),
        Answer::json(
            "/v1/failovers/start",
            &json!({"name": "main.sqlite", "path": "/var/lib/app/main.sqlite", "role": started_role, "database": database}),
        ),
        Answer::json("/v1/databases/get", &database),
        Answer::json(EVENTS, &json!({"events": [], "next_event_id": 5})).delay(Duration::from_secs(10)),
    ]
}

fn query(pairs: &[(&str, &str)]) -> BTreeMap<String, String> {
    pairs.iter().map(|(key, value)| ((*key).to_owned(), (*value).to_owned())).collect()
}

/// A fixture's query as a map of strings.
fn query_map(query: Option<&Value>) -> BTreeMap<String, String> {
    query
        .and_then(Value::as_object)
        .map(|query| query.iter().map(|(key, value)| (key.clone(), value.as_str().unwrap().to_owned())).collect())
        .unwrap_or_default()
}

/// The fixture's options. `None` when a value is one a Rust
/// `std::time::Duration` cannot hold, which the type rules out.
fn options(args: &Map<String, Value>) -> Option<WriterReadyOptions> {
    let mut options = WriterReadyOptions::default();
    for (key, field) in [("minimum_lease", &mut options.minimum_lease), ("timeout", &mut options.timeout)] {
        if let Some(text) = args.get(key).and_then(Value::as_str) {
            if text.starts_with('-') {
                return None;
            }
            *field = Some(support::duration(text));
        }
    }
    Some(options)
}

async fn started_failover(client: &Client) -> Failover {
    client.failovers().start("/var/lib/app/main.sqlite", FailoverOptions::default()).await.expect("a failover")
}

fn check_readiness(name: &str, readiness: &WriterReadiness, expected: &Map<String, Value>) {
    if let Some(ready) = expected.get("ready") {
        assert_eq!(Some(readiness.ready), ready.as_bool(), "readiness/{name}");
    }
    if let Some(reason) = expected.get("reason") {
        let reported = readiness.reason.as_ref().map(ReadinessReason::as_str);
        assert_eq!(reported, reason.as_str(), "readiness/{name}: {readiness:?}");
    }
    if expected.get("reason_unknown").and_then(Value::as_bool) == Some(true) {
        assert!(matches!(readiness.reason, Some(ReadinessReason::Unrecognized(_))), "readiness/{name}");
    }
    if expected.get("lease_remaining") == Some(&Value::Null) {
        assert_eq!(readiness.lease_remaining, None, "readiness/{name}");
    }
    if let Some(most) = expected.get("lease_remaining_maximum").and_then(Value::as_str) {
        let lease = readiness.lease_remaining.expect("a lease");
        assert!(lease <= signed_duration(most), "readiness/{name}: {lease:?} is more than {most}");
    }
    if let Some(least) = expected.get("lease_remaining_minimum").and_then(Value::as_str) {
        let lease = readiness.lease_remaining.expect("a lease");
        assert!(lease >= signed_duration(least), "readiness/{name}: {lease:?} is less than {least}");
    }
    if let Some(error) = expected.get("error").and_then(Value::as_bool) {
        assert_eq!(readiness.error.is_some(), error, "readiness/{name}: {:?}", readiness.error);
    }
    if let Some(code) = expected.get("error_code").and_then(Value::as_str) {
        let attached = readiness.error.as_ref().expect("an attached error");
        assert_eq!(attached.code().as_str(), code, "readiness/{name}");
    }
}

#[tokio::test]
async fn readiness_fixtures_answer_as_the_contract_says() {
    let names = fixture_names("readiness");
    assert!(!names.is_empty(), "no readiness fixtures");
    for name in names {
        let fixture = read_fixture("readiness", &name);
        if let Some(reason) = skip_reason(&fixture) {
            eprintln!("skipping readiness/{name}: {reason}");
            continue;
        }
        let args = fixture.get("args").and_then(Value::as_object).cloned().unwrap_or_default();
        let Some(options) = options(&args) else {
            // A negative minimum_lease is invalid_argument in the SDKs whose
            // durations can be negative; a std::time::Duration cannot be.
            assert_eq!(fixture["expect"]["raises"]["code"], "invalid_argument", "readiness/{name}");
            eprintln!("skipping readiness/{name}: a std::time::Duration cannot be negative");
            continue;
        };
        let operation = fixture["operation"].as_str().expect("an operation");
        let mut answers = Vec::new();
        if operation == "failover.writer_ready" {
            answers.extend(failover_answers(fixture["role"].as_str().expect("a role")));
        }
        if let Some(response) = fixture.get("response").and_then(Value::as_object) {
            let status = u16::try_from(response["status"].as_u64().expect("a status")).expect("an HTTP status");
            let mut scripted = Answer::status(WRITER_READY, status, &response["body"]).uses(1);
            if let Some(delay) = response.get("delay").and_then(Value::as_str) {
                scripted = scripted.delay(support::duration(delay));
            }
            answers.push(scripted);
        }
        let daemon = FakeDaemon::start(answers);
        let client = client_to(&daemon).await;
        let closed = fixture.get("client").and_then(Value::as_str) == Some("closed");
        // A closed client sends nothing at all, not just no readiness request.
        let mut sent_before_close = None;
        let answered = match operation {
            "databases.writer_ready" => {
                let database = args.get("name").and_then(Value::as_str).expect("a name");
                if closed {
                    sent_before_close = Some(daemon.all_requests().len());
                    client.close();
                }
                client.databases().writer_ready(database, options).await
            }
            "failover.writer_ready" => {
                let failover = started_failover(&client).await;
                if closed {
                    sent_before_close = Some(daemon.all_requests().len());
                    client.close();
                }
                failover.writer_ready(options).await
            }
            unknown => panic!("no Rust call for the readiness operation {unknown}"),
        };
        let expected = fixture["expect"].as_object().expect("expect");
        if let Some(raised) = expected.get("raises") {
            let error = answered.expect_err(&format!("readiness/{name} should fail"));
            assert_eq!(error.code().as_str(), raised["code"].as_str().expect("a code"), "readiness/{name}");
        } else {
            let readiness = answered.unwrap_or_else(|error| panic!("readiness/{name} failed: {error}"));
            check_readiness(&name, &readiness, expected);
        }
        if let Some(before) = sent_before_close {
            assert_eq!(daemon.all_requests().len(), before, "readiness/{name}: a closed client sent a request");
        }
        let sent: Vec<_> = daemon.requests().into_iter().filter(|request| request.path == WRITER_READY).collect();
        match fixture.get("request") {
            Some(Value::Object(request)) => {
                assert_eq!(sent.len(), 1, "readiness/{name} sent {sent:?}");
                assert_eq!(sent[0].method, request["method"].as_str().expect("a method"), "readiness/{name}");
                assert_eq!(sent[0].query, query_map(request.get("query")), "readiness/{name}");
            }
            _ => assert!(sent.is_empty(), "readiness/{name} sent {sent:?}"),
        }
        client.close();
    }
}
