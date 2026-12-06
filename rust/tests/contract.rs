//! The language-neutral contract fixtures in `../testdata/contract`, which
//! the Go, TypeScript, Python, Ruby, and PHP SDKs run too, against the fake
//! daemon: requests, errors, version negotiation, pagination, events, and
//! the start and shutdown of the startup integration.
//! Operations map to the Rust API by hand: `group.method` is
//! `client.group().method(..)`, the first argument positional, the rest an
//! options struct, durations as `Duration`, times as `jiff::Timestamp`, and
//! `{"$path": ...}` as a `PathBuf`.
#![allow(clippy::expect_used, clippy::unwrap_used, reason = "tests assert with expect")]

mod support;

use std::collections::BTreeMap;
use std::path::PathBuf;

use futures_util::StreamExt as _;
use litebackup::startup::{self, StartupOptions};
use litebackup::{
    AcquireOptions, BackupOptions, BackupRule, Client, DatabasePageOptions, DatabaseStatus, Durability, Error,
    EventsOptions, OffloadOptions, PageOptions, PrefixReplicaOptions, ReleaseOptions, ReleaseResult, ReplicaOptions,
    RestoreOptions, RevertOptions, ShutdownOptions, VersionsOptions, WatchOptions, WriteProtection,
};
use serde_json::{Map, Value, json};
use support::{Answer, FakeDaemon, client_to, duration, fixture_names, read_fixture, skip_reason};

/// A fixture's arguments, read by the type each one has.
struct Arguments<'a>(&'a Map<String, Value>);

impl Arguments<'_> {
    fn text(&self, key: &str) -> Option<String> {
        self.0.get(key).and_then(Value::as_str).map(str::to_owned)
    }

    /// A required text argument; empty when the fixture leaves it out, as a
    /// caller passing nothing would.
    fn required_text(&self, key: &str) -> String {
        self.text(key).unwrap_or_default()
    }

    /// A path: a string, or `{"$path": ...}` as a `PathBuf`.
    fn path(&self, key: &str) -> Option<PathBuf> {
        match self.0.get(key)? {
            Value::String(path) => Some(PathBuf::from(path)),
            Value::Object(path) => path.get("$path").and_then(Value::as_str).map(PathBuf::from),
            _ => None,
        }
    }

    fn flag(&self, key: &str) -> bool {
        self.0.get(key).and_then(Value::as_bool).unwrap_or(false)
    }

    fn integer(&self, key: &str) -> Option<i64> {
        self.0.get(key).and_then(Value::as_i64)
    }

    fn count(&self, key: &str) -> Option<u32> {
        self.integer(key).map(|value| u32::try_from(value).expect("a count"))
    }

    fn duration(&self, key: &str) -> Option<std::time::Duration> {
        self.text(key).map(|text| duration(&text))
    }

    fn time(&self, key: &str) -> Option<jiff::Timestamp> {
        self.text(key).map(|text| text.parse().expect("an RFC 3339 time"))
    }

    fn durability(&self, key: &str) -> Option<Durability> {
        self.text(key).map(Durability::new)
    }
}

/// Runs a fixture's operation and returns its answer as JSON.
async fn invoke(client: &Client, operation: &str, args: &Map<String, Value>) -> Result<Value, Error> {
    let args = Arguments(args);
    let name = args.required_text("name");
    let answer = match operation {
        "backups.start" => {
            to_json(client.backups().start(args.path("source").unwrap_or_default(), backup_options(&args)).await?)
        }
        "backups.stop" => to_json(client.backups().stop(&name).await?),
        "rules.list" => to_json(client.rules().list().await?),
        "rules.stop" => to_json(client.rules().stop(&args.required_text("id")).await?),
        "databases.get" => to_json(client.databases().get(&name).await?),
        "databases.page" => to_json(client.databases().page(database_page_options(&args)).await?),
        "databases.sync" => to_json(client.databases().sync(&name).await?),
        "databases.writer" => to_json(client.databases().writer(&name).await?),
        "databases.offload" => {
            let mut options = OffloadOptions::default();
            options.durability = args.durability("durability");
            to_json(client.databases().offload(&name, options).await?)
        }
        "databases.restore" => {
            let mut options = RestoreOptions::default();
            options.version = args.integer("version");
            options.time = args.time("time");
            options.umask = args.count("umask");
            to_json(client.databases().restore(&name, args.path("path").unwrap_or_default(), options).await?)
        }
        "databases.revert" => {
            let mut options = RevertOptions::default();
            options.version = args.integer("version");
            options.time = args.time("time");
            to_json(client.databases().revert(&name, options).await?)
        }
        "databases.acquire" => {
            let mut options = AcquireOptions::default();
            options.path = args.path("path");
            options.maintenance = args.flag("maintenance");
            options.offload_on_release = args.flag("offload_on_release");
            options.offload_durability = args.durability("offload_durability");
            options.machine_label = args.text("machine_label");
            options.timeout = args.duration("timeout");
            options.lock_timeout = args.duration("lock_timeout");
            options.umask = args.count("umask");
            options.discard_local = args.flag("discard_local");
            options.existing = args.flag("existing");
            to_json(client.databases().acquire(&name, options).await?)
        }
        "databases.release" => {
            let mut options = ReleaseOptions::default();
            options.durability = args.durability("durability");
            options.offload = args.flag("offload");
            options.timeout = args.duration("timeout");
            to_json(client.databases().release(&name, options).await?)
        }
        "databases.versions" => to_json(client.databases().versions(&name, versions_options(&args)).await?),
        "replicas.start" => {
            let mut options = ReplicaOptions::default();
            options.path = args.path("path");
            options.write_protection = args.text("write_protection").map(WriteProtection::new);
            options.timeout = args.duration("timeout");
            to_json(client.replicas().start(&name, options).await?)
        }
        "replicas.start_prefix" => {
            let mut options = PrefixReplicaOptions::default();
            options.write_protection = args.text("write_protection").map(WriteProtection::new);
            let directory = args.path("directory").unwrap_or_default();
            to_json(client.replicas().start_prefix(&args.required_text("prefix"), directory, options).await?)
        }
        "replicas.list" => to_json(client.replicas().list().await?),
        "replicas.stop" => to_json(client.replicas().stop(&name).await?),
        "replicas.stop_prefix" => {
            let directory = args.path("directory").unwrap_or_default();
            to_json(client.replicas().stop_prefix(&args.required_text("prefix"), directory).await?)
        }
        "events.page" => {
            let mut options = EventsOptions::default();
            options.after = args.integer("after").unwrap_or(0);
            options.cursor = args.text("cursor");
            options.wait = args.duration("wait");
            options.limit = args.count("limit");
            to_json(client.events().page(options).await?)
        }
        "session.summary" => to_json(client.session().summary().await?),
        "session.status" => to_json(client.session().status(page_options(&args)).await?),
        "session.shutdown" => {
            let mut options = ShutdownOptions::default();
            options.durability = args.durability("durability");
            options.timeout = args.duration("timeout");
            to_json(client.session().shutdown(options).await?)
        }
        unknown => panic!("no Rust call for the fixture operation {unknown}"),
    };
    Ok(answer)
}

fn backup_options(args: &Arguments<'_>) -> BackupOptions {
    let mut options = BackupOptions::default();
    options.name = args.text("name");
    options.prefix = args.text("prefix");
    if let Some(patterns) = args.0.get("exclude") {
        options.exclude = serde_json::from_value(patterns.clone()).expect("a list of exclusion patterns");
    }
    options.maximum_local_databases = args.count("maximum_local_databases");
    options.offload_durability = args.durability("offload_durability");
    options.offload_rollback_journal = args.flag("offload_rollback_journal");
    options.latency = args.duration("latency");
    options
}

fn page_options(args: &Arguments<'_>) -> PageOptions {
    let mut options = PageOptions::default();
    options.after = args.text("after");
    options.limit = args.count("limit");
    options
}

fn database_page_options(args: &Arguments<'_>) -> DatabasePageOptions {
    let mut options = DatabasePageOptions::default();
    options.cursor = args.text("cursor");
    options.limit = args.count("limit");
    options
}

fn versions_options(args: &Arguments<'_>) -> VersionsOptions {
    let mut options = VersionsOptions::default();
    options.after = args.integer("after");
    options.limit = args.count("limit");
    options
}

fn to_json(answer: impl serde::Serialize) -> Value {
    serde_json::to_value(answer).expect("the answer as JSON")
}

/// The items a listing or a watch yields, up to `limit`, and the error that
/// ended it.
async fn listed_items(
    client: &Client,
    operation: &str,
    args: &Map<String, Value>,
    limit: Option<usize>,
) -> (Vec<Value>, Option<Error>) {
    let arguments = Arguments(args);
    // A list call that reads every page answers once, with every entry.
    let listed = match operation {
        "rules.list" => Some(client.rules().list().await.map(|rules| rules.into_iter().map(to_json).collect())),
        "replicas.list" => Some(client.replicas().list().await.map(|list| {
            let prefixes = list.prefixes.into_iter().map(|prefix| prefix.prefix);
            prefixes
                .chain(list.replicas.into_iter().map(|replica| replica.name))
                .map(|name| json!({ "name": name }))
                .collect()
        })),
        _ => None,
    };
    if let Some(listed) = listed {
        return match listed {
            Ok(items) => (items, None),
            Err(error) => (Vec::new(), Some(error)),
        };
    }
    let stream = match operation {
        "databases.all" => client.databases().all().map(|item| item.map(to_json)).boxed(),
        "databases.versions" => client
            .databases()
            .all_versions(&arguments.required_text("name"), versions_options(&arguments))
            .map(|item| item.map(to_json))
            .boxed(),
        "events.watch" => {
            let mut options = WatchOptions::default();
            options.after = arguments.integer("after").unwrap_or(0);
            options.wait = arguments.duration("wait");
            client.events().watch(options).map(|item| item.map(to_json)).boxed()
        }
        unknown => panic!("no Rust listing for the fixture operation {unknown}"),
    };
    let mut stream = stream.take(limit.unwrap_or(usize::MAX));
    let mut items = Vec::new();
    while let Some(item) = stream.next().await {
        match item {
            Ok(item) => items.push(item),
            Err(error) => return (items, Some(error)),
        }
    }
    (items, None)
}

/// A fixture's query as a map of strings.
fn query_map(query: Option<&Value>) -> BTreeMap<String, String> {
    query
        .and_then(Value::as_object)
        .map(|query| {
            query
                .iter()
                .map(|(key, value)| (key.clone(), value.as_str().expect("query values are text").to_owned()))
                .collect()
        })
        .unwrap_or_default()
}

/// The path an operation's answer is for, from the fixture's request.
fn request_path(fixture: &Map<String, Value>) -> Option<String> {
    fixture.get("request")?.get("path")?.as_str().map(str::to_owned)
}

#[tokio::test]
async fn request_fixtures_send_the_expected_request() {
    for name in fixture_names("requests") {
        let fixture = read_fixture("requests", &name);
        if let Some(reason) = skip_reason(&fixture) {
            eprintln!("skipping requests/{name}: {reason}");
            continue;
        }
        let mut answers = Vec::new();
        if let Some(path) = request_path(&fixture) {
            answers.push(Answer::json(&path, &fixture.get("response").cloned().unwrap_or_else(|| json!({}))));
        }
        let daemon = FakeDaemon::start(answers);
        let client = client_to(&daemon).await;
        let operation = fixture["operation"].as_str().expect("an operation");
        let args = fixture.get("args").and_then(Value::as_object).cloned().unwrap_or_default();
        let called = invoke(&client, operation, &args).await;
        let requests = daemon.requests();
        if let Some(expected) = fixture.get("error") {
            let error = called.expect_err(&format!("requests/{name} should fail"));
            assert_eq!(error.code(), expected["code"].as_str().expect("a code"), "requests/{name}: {error}");
            assert!(requests.is_empty(), "requests/{name} sent {requests:?}");
            continue;
        }
        called.unwrap_or_else(|error| panic!("requests/{name} failed: {error}"));
        assert_eq!(requests.len(), 1, "requests/{name} sent {requests:?}");
        let expected = &fixture["request"];
        let sent = &requests[0];
        assert_eq!(sent.method, expected["method"].as_str().expect("a method"), "requests/{name}");
        assert_eq!(Some(sent.path.clone()), request_path(&fixture), "requests/{name}");
        assert_eq!(sent.query, query_map(expected.get("query")), "requests/{name}");
        let body = expected.get("body").cloned().unwrap_or(Value::Null);
        assert_eq!(sent.body, body, "requests/{name}");
        assert_eq!(sent.sdk_version, format!("rust/{}", litebackup::VERSION), "requests/{name}");
    }
}

#[tokio::test]
async fn error_fixtures_decode_the_daemons_answer() {
    for name in fixture_names("errors") {
        let fixture = read_fixture("errors", &name);
        let response = &fixture["response"];
        let status = u16::try_from(response["status"].as_u64().expect("a status")).expect("an HTTP status");
        let mut answer = Answer::text(
            "/v1/backup-rules/list",
            status,
            response["content_type"].as_str().expect("a content type"),
            response["body"].as_str().expect("a body"),
        );
        if let Some(headers) = response["headers"].as_object() {
            for (header, value) in headers {
                answer = answer.header(header, value.as_str().expect("a header value"));
            }
        }
        let daemon = FakeDaemon::start(vec![answer]);
        let client = client_to(&daemon).await;
        let operation = fixture["operation"].as_str().expect("an operation");
        let error = invoke(&client, operation, &Map::new()).await.expect_err(&format!("errors/{name} should fail"));
        let expected = &fixture["expect"];
        assert_eq!(error.code(), expected["code"].as_str().expect("a code"), "errors/{name}");
        assert_eq!(error.message(), expected["message"].as_str().expect("a message"), "errors/{name}");
        assert_eq!(u64::from(error.status()), expected["status"].as_u64().expect("a status"), "errors/{name}");
        assert_eq!(error.request_id(), expected["request_id"].as_str(), "errors/{name}");
        assert_eq!(error.field(), expected["field"].as_str(), "errors/{name}");
        assert_eq!(&Value::Object(error.attributes().clone()), &expected["attributes"], "errors/{name}");
    }
}

#[tokio::test]
async fn version_fixtures_accept_or_deny_the_daemon() {
    for name in fixture_names("version") {
        let fixture = read_fixture("version", &name);
        let daemon = FakeDaemon::start(Vec::new());
        daemon.set_client_version(fixture["client_version"].as_str());
        let connected = Client::builder().socket_path(&daemon.socket_path).connect().await;
        if fixture["accepted"].as_bool().expect("accepted") {
            connected.unwrap_or_else(|error| panic!("version/{name} was refused: {error}"));
            continue;
        }
        let error = connected.expect_err(&format!("version/{name} was accepted"));
        assert_eq!(error.code(), fixture["expect"]["code"].as_str().expect("a code"), "version/{name}");
        assert_eq!(
            u64::from(error.status()),
            fixture["expect"]["status"].as_u64().expect("a status"),
            "version/{name}"
        );
        assert!(error.message().contains(litebackup::MINIMUM_DAEMON_VERSION), "version/{name}: {error}");
        for phrase in fixture["expect"]["message_contains"].as_array().into_iter().flatten() {
            let phrase = phrase.as_str().expect("a phrase");
            assert!(error.message().contains(phrase), "version/{name}: {error} does not say {phrase}");
        }
    }
}

/// Runs the fixtures of a directory whose operations yield items over
/// several exchanges: pagination and events.
async fn check_exchange_fixtures(directory: &str) {
    for name in fixture_names(directory) {
        let fixture = read_fixture(directory, &name);
        if let Some(reason) = skip_reason(&fixture) {
            eprintln!("skipping {directory}/{name}: {reason}");
            continue;
        }
        let exchanges = fixture["exchanges"].as_array().expect("exchanges");
        let answers = exchanges
            .iter()
            .map(|exchange| {
                let request = &exchange["request"];
                let response = &exchange["response"];
                let status = u16::try_from(response["status"].as_u64().expect("a status")).expect("an HTTP status");
                Answer::status(request["path"].as_str().expect("a path"), status, &response["body"])
                    .query(query_map(request.get("query")))
                    .uses(1)
            })
            .collect();
        let daemon = FakeDaemon::start(answers);
        let client = client_to(&daemon).await;
        let operation = fixture["operation"].as_str().expect("an operation");
        let args = fixture.get("args").and_then(Value::as_object).cloned().unwrap_or_default();
        let limit =
            fixture.get("item_limit").and_then(Value::as_u64).map(|limit| usize::try_from(limit).expect("a limit"));
        let (items, error) = listed_items(&client, operation, &args, limit).await;
        let key = fixture["item_key"].as_str().expect("an item key");
        let keys: Vec<Value> = items.iter().map(|item| item.get(key).cloned().unwrap_or(Value::Null)).collect();
        let expected = &fixture["expect"];
        assert_eq!(&Value::Array(keys), &expected["items"], "{directory}/{name}");
        match (expected.get("error"), error) {
            (Some(expected_error), Some(error)) => {
                assert_eq!(error.code(), expected_error["code"].as_str().expect("a code"), "{directory}/{name}");
            }
            (None, None) => {}
            (expected_error, error) => panic!("{directory}/{name}: expected {expected_error:?}, got {error:?}"),
        }
        let requests = daemon.requests();
        assert_eq!(requests.len(), exchanges.len(), "{directory}/{name} sent {requests:?}");
        for (sent, exchange) in requests.iter().zip(exchanges) {
            assert_eq!(sent.path, exchange["request"]["path"].as_str().expect("a path"), "{directory}/{name}");
            assert_eq!(sent.query, query_map(exchange["request"].get("query")), "{directory}/{name}");
        }
    }
}

#[tokio::test]
async fn pagination_fixtures_follow_the_cursor() {
    check_exchange_fixtures("pagination").await;
}

#[tokio::test]
async fn event_fixtures_follow_the_log() {
    check_exchange_fixtures("events").await;
}

/// A fixture's answer decoded as the model the operation returns.
fn answer<T: serde::de::DeserializeOwned>(name: &str) -> T {
    let fixture = read_fixture("requests", name);
    serde_json::from_value(fixture["response"].clone()).unwrap_or_else(|error| panic!("requests/{name}: {error}"))
}

fn fixture_time(time: &str) -> jiff::Timestamp {
    time.parse().expect("an RFC 3339 time")
}

#[test]
fn rule_latency_decodes() {
    let rule: BackupRule = answer("backup-start-latency");
    assert_eq!(rule.latency_millis, Some(250));
    let rule: BackupRule = answer("backup-start-name");
    assert_eq!(rule.latency_millis, None);
}

#[test]
fn state_times_decode() {
    let offloaded: DatabaseStatus = answer("databases-offload");
    assert_eq!(offloaded.offloaded, Some(fixture_time("2026-11-15T09:32:00Z")));
    assert_eq!(offloaded.synced, Some(fixture_time("2026-11-15T09:31:00Z")));
    assert_eq!(offloaded.released, Some(fixture_time("2026-11-15T09:31:30Z")));
    let retrying: DatabaseStatus = answer("databases-sync");
    assert_eq!(retrying.state.as_str(), "retrying");
    assert_eq!(retrying.retrying, Some(fixture_time("2026-11-15T09:25:00Z")));
    assert_eq!(retrying.failed, Some(fixture_time("2026-11-15T09:29:00Z")));
    assert_eq!(retrying.error.as_deref(), Some("unavailable: the server did not answer"));
    assert_eq!(retrying.syncing, Some(fixture_time("2026-11-15T09:20:00Z")));
    let pending: DatabaseStatus = answer("databases-get-pending");
    assert_eq!(pending.state.as_str(), "pending");
    assert_eq!(pending.pending, Some(fixture_time("2026-11-15T09:33:00Z")));
    assert_eq!(pending.syncing, None);
}

#[test]
fn release_reports_file_removal_time() {
    let offloaded: ReleaseResult = answer("release-all");
    assert_eq!(offloaded.offloaded, Some(fixture_time("2026-11-15T09:32:00Z")));
    let no_offload: ReleaseResult = answer("release-no-offload");
    assert_eq!(no_offload.offloaded, None);
}

#[test]
fn nullable_values_preserve_zero_and_empty() {
    let fixture = read_fixture("responses", "nullable-values");
    let absent: litebackup::Writer = serde_json::from_value(fixture["null"]["writer"].clone()).unwrap();
    let zero: litebackup::Writer = serde_json::from_value(fixture["zero"]["writer"].clone()).unwrap();
    assert_eq!(absent.lease_remaining_millis, None);
    assert_eq!(absent.lock_acquired, None);
    assert_eq!(zero.lease_remaining_millis, Some(0));
    assert_eq!(zero.lock_acquired, Some(fixture_time("0001-01-01T00:00:00Z")));
    let absent_event: litebackup::Event = serde_json::from_value(fixture["null"]["event"].clone()).unwrap();
    let zero_event: litebackup::Event = serde_json::from_value(fixture["zero"]["event"].clone()).unwrap();
    assert_eq!((absent_event.name, absent_event.role, absent_event.path), (None, None, None));
    assert_eq!(
        (zero_event.name, zero_event.role, zero_event.path),
        (Some(String::new()), Some(String::new()), Some(String::new()))
    );
    let absent_database: litebackup::DatabaseStatus =
        serde_json::from_value(fixture["null"]["database_status"].clone()).unwrap();
    let zero_database: litebackup::DatabaseStatus =
        serde_json::from_value(fixture["zero"]["database_status"].clone()).unwrap();
    assert_eq!(absent_database.full_scans, None);
    assert_eq!(zero_database.full_scans, Some(Vec::new()));
}

/// A 1.21 daemon leaves out the fields 1.22 added; both read as `None`.
#[tokio::test]
async fn older_daemon_fills_absent_fields() {
    let fixture = read_fixture("responses", "older-daemon");
    let daemon = FakeDaemon::start(vec![
        Answer::json("/v1/status/show", &fixture["status"]),
        Answer::json("/v1/databases/status", &fixture["database_status"]),
    ]);
    daemon.set_client_version(Some("1.21.3"));
    let client = client_to(&daemon).await;
    assert_eq!(fixture["expected"], json!({"paused": null, "full_scans": null}));
    let status = client.session().status(PageOptions::default()).await.unwrap();
    assert_eq!(status.paused, None);
    assert_eq!(status.databases[0].full_scans, None);
    let database = client.databases().get("app.sqlite").await.unwrap();
    assert_eq!(database.full_scans, None);
}

/// A fixture's exchanges as answers, each used once, in order.
fn exchange_answers(exchanges: &[Value]) -> Vec<Answer> {
    exchanges
        .iter()
        .map(|exchange| {
            let request = &exchange["request"];
            let response = &exchange["response"];
            let status = u16::try_from(response["status"].as_u64().expect("a status")).expect("an HTTP status");
            Answer::status(request["path"].as_str().expect("a path"), status, &response["body"]).uses(1)
        })
        .collect()
}

/// An integration fixture's options: `acquire` pairs, a path a string or
/// `{"$path": ...}`, and `drain_on_shutdown`.
fn startup_options(options: &Map<String, Value>) -> StartupOptions {
    let pairs: Vec<(String, PathBuf)> = options
        .get("acquire")
        .and_then(Value::as_array)
        .into_iter()
        .flatten()
        .map(|database| {
            let database = Arguments(database.as_object().expect("a database to acquire"));
            (database.required_text("name"), database.path("path").expect("a path to acquire at"))
        })
        .collect();
    StartupOptions::default()
        .acquire(pairs)
        .drain_on_shutdown(options.get("drain_on_shutdown").and_then(Value::as_bool).unwrap_or(false))
}

#[tokio::test]
async fn integration_fixtures_acquire_on_start_and_drain_on_shutdown() {
    let names = fixture_names("integrations");
    assert!(!names.is_empty(), "no integration fixtures");
    for name in names {
        let fixture = read_fixture("integrations", &name);
        if let Some(reason) = skip_reason(&fixture) {
            eprintln!("skipping integrations/{name}: {reason}");
            continue;
        }
        let start = fixture["start"].as_array().expect("start exchanges");
        let shutdown = fixture["shutdown"].as_array().expect("shutdown exchanges");
        let daemon = FakeDaemon::start(exchange_answers(&[start.as_slice(), shutdown.as_slice()].concat()));
        let client = client_to(&daemon).await;
        let options = startup_options(fixture["options"].as_object().expect("options"));
        let start_error = startup::start(&client, &options).await.err();
        let start_sent = daemon.requests().len();
        let drain_error = startup::shutdown(&client, &options).await.err();
        let expected = fixture["raised"].as_object().map(|raised| {
            (raised["phase"].as_str().expect("a phase").to_owned(), raised["code"].as_str().expect("a code").to_owned())
        });
        let raised = match (start_error, drain_error) {
            (None, None) => None,
            (Some(error), None) => Some(("start".to_owned(), error)),
            (None, Some(error)) => Some(("shutdown".to_owned(), error)),
            (Some(start), Some(shutdown)) => panic!("integrations/{name} failed twice: {start}; {shutdown}"),
        };
        assert_eq!(
            raised.as_ref().map(|(phase, error)| (phase.clone(), error.code().to_owned())),
            expected,
            "integrations/{name}: {raised:?}"
        );
        if let Some(("shutdown", error)) = raised.as_ref().map(|(phase, error)| (phase.as_str(), error)) {
            let failures = shutdown.last().expect("a drain")["response"]["body"]["failures"].as_array().unwrap();
            let reported: Vec<String> = failures
                .iter()
                .map(|failure| {
                    let field = |key: &str| failure[key].as_str().expect("a failure's field").to_owned();
                    format!("{}: {}: {}", field("name"), field("code"), field("message"))
                })
                .collect();
            assert_eq!(error.message(), format!("drain incomplete: {}", reported.join("; ")), "integrations/{name}");
        }
        let requests = daemon.requests();
        assert_eq!(start_sent, start.len(), "integrations/{name} sent at start {requests:?}");
        assert_eq!(requests.len(), start.len() + shutdown.len(), "integrations/{name} sent {requests:?}");
        for (sent, exchange) in requests.iter().zip(start.iter().chain(shutdown)) {
            let request = &exchange["request"];
            assert_eq!(sent.method, request["method"].as_str().expect("a method"), "integrations/{name}");
            assert_eq!(sent.path, request["path"].as_str().expect("a path"), "integrations/{name}");
            assert_eq!(sent.query, query_map(request.get("query")), "integrations/{name}");
            assert_eq!(sent.body, request["body"], "integrations/{name}");
        }
    }
}
