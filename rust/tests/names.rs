//! The names `../testdata/contract/names/sdk-names.json` lists for every SDK:
//! each operation `group.method` is `client.group().method(..)` in Rust, as
//! Python and Ruby spell it, each shared type is exported under its name,
//! each of Rust's own spellings exists, and no removed 1.x name does.
#![allow(clippy::expect_used, clippy::unwrap_used, reason = "tests assert with expect")]

mod support;

use std::collections::BTreeSet;

use litebackup::{
    AcquireOptions, BackupOnceOptions, Client, EventPageOptions, FailoverOptions, OffloadOptions, PageOptions,
    PoolOptions, ReleaseOptions, RestoreOptions, RevertOptions, ShutdownOptions, StartBackupOptions,
    StartPrefixReplicaOptions, StartReplicaOptions, SyncOptions, VersionsOptions, WatchOptions, WriterReadyOptions,
};
// Every shared type, imported by name: a missing one fails to compile.
#[allow(unused_imports, reason = "the import itself is the check")]
use litebackup::{
    AcquireDecision, AcquireResult, Adapter, ArchivedVersion, BackupRule, DatabaseState, DatabaseStatus, DrainFailure,
    Durability, ErrorCode, Event, EventType, Failover, FailoverStatus, LeaseCleanup, LeaseCleanupStep, Page, Pool,
    PrefixReplica, ReadinessReason, ReleaseResult, ReplicaList, RestorableVersion, RestoreResult, RevertResult, Role,
    ShutdownResult, Status, StatusSummary, StopBackupResult, SyncedState, WatchMethod, WriteProtection, Writer,
    WriterReadiness,
};
use support::fixture_root;

/// The types imported above, as the names file spells them.
const SHARED_TYPES: [&str; 35] = [
    "AcquireDecision",
    "AcquireResult",
    "Adapter",
    "ArchivedVersion",
    "BackupRule",
    "DatabaseState",
    "DatabaseStatus",
    "DrainFailure",
    "Durability",
    "ErrorCode",
    "Event",
    "EventType",
    "Failover",
    "FailoverStatus",
    "LeaseCleanup",
    "LeaseCleanupStep",
    "Page",
    "Pool",
    "PrefixReplica",
    "ReadinessReason",
    "ReleaseResult",
    "ReplicaList",
    "RestorableVersion",
    "RestoreResult",
    "RevertResult",
    "Role",
    "ShutdownResult",
    "Status",
    "StatusSummary",
    "StopBackupResult",
    "SyncedState",
    "WatchMethod",
    "WriteProtection",
    "Writer",
    "WriterReadiness",
];

/// A pool adapter for naming `databases.pool`.
struct NoDatabase;

impl Adapter for NoDatabase {
    type Connection = ();

    fn open(&self, _path: &std::path::Path) -> impl Future<Output = Result<(), litebackup::BoxError>> + Send {
        std::future::ready(Ok(()))
    }

    fn close(&self, (): ()) -> impl Future<Output = Result<(), litebackup::CloseError<()>>> + Send {
        std::future::ready(Ok(()))
    }
}

/// Rust's own spellings, as the names file's `spellings` give them; each is
/// used in [`name_rust_spellings`], so a missing one fails to compile.
const RUST_SPELLINGS: [&str; 9] = [
    "Error",
    "Error.is_code",
    "Error.code",
    "Error.lease_cleanup",
    "Writer.lease_remaining",
    "WriterReadiness.lease_remaining",
    "WriterReadiness.error",
    "BackupRule.latency",
    "Status.daemon_version",
];

/// Uses each of [`RUST_SPELLINGS`] with the type the contract gives it.
#[allow(dead_code, reason = "the names are used to check them, never run")]
fn name_rust_spellings(
    error: &litebackup::Error,
    writer: &Writer,
    readiness: &WriterReadiness,
    rule: &BackupRule,
    status: &Status,
) {
    let _: bool = error.is_code(ErrorCode::NotFound);
    let _: &ErrorCode = error.code();
    let _: Option<&LeaseCleanup> = error.lease_cleanup();
    let _: Option<jiff::SignedDuration> = writer.lease_remaining;
    let _: Option<jiff::SignedDuration> = readiness.lease_remaining;
    let _: Option<&litebackup::Error> = readiness.error.as_ref();
    let _: Option<std::time::Duration> = rule.latency;
    let _: &str = &status.daemon_version;
}

/// The crate's Rust source, every file under `src/`, for finding removed
/// names.
fn crate_source() -> String {
    let mut pending = vec![std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("src")];
    let mut source = String::new();
    while let Some(directory) = pending.pop() {
        for entry in std::fs::read_dir(&directory).expect("a source directory") {
            let path = entry.expect("a source entry").path();
            if path.is_dir() {
                pending.push(path);
            } else if path.extension().is_some_and(|extension| extension == "rs") {
                source.push_str(&std::fs::read_to_string(&path).expect("a source file"));
            }
        }
    }
    source
}

/// Whether the source declares a public item by this name: a method or a
/// field for `Type.member`, and a type or a function for a bare name.
fn declares_public(source: &str, name: &str) -> bool {
    let declarations: Vec<String> = match name.split_once('.') {
        Some((_, item_name)) => vec![format!("pub fn {item_name}"), format!("pub {item_name}:")],
        None => {
            ["struct", "enum", "type", "trait", "fn"].iter().map(|keyword| format!("pub {keyword} {name}")).collect()
        }
    };
    let continues_name =
        |rest: &str| rest.starts_with(|character: char| character.is_alphanumeric() || character == '_');
    source.lines().map(str::trim_start).any(|line| {
        declarations
            .iter()
            .any(|declaration| line.strip_prefix(declaration.as_str()).is_some_and(|rest| !continues_name(rest)))
    })
}

/// Names `failover.writer_ready` by building the call on a handle, without
/// running it.
#[allow(dead_code, clippy::let_underscore_future, reason = "the call is built to name it, never run")]
fn name_failover_operations(failover: &Failover) {
    let _ = failover.writer_ready(WriterReadyOptions::default());
}

/// Names each operation by building its call, without running it, so a
/// missing or misspelled method fails to compile.
#[allow(clippy::let_underscore_future, reason = "the calls are built to name them, never run")]
fn rust_operations(client: &Client) -> Vec<&'static str> {
    let _ = client.backups().start("", StartBackupOptions::default());
    let _ = client.backups().once("", BackupOnceOptions::default());
    let _ = client.backups().stop("");
    let _ = client.backups().stop_rule("");
    let _ = client.backups().list();
    let _ = client.backups().page(PageOptions::default());
    let _ = client.databases().get("");
    let _ = client.databases().list();
    let _ = client.databases().page(PageOptions::default());
    let _ = client.databases().sync("", SyncOptions::default());
    let _ = client.databases().acquire("", AcquireOptions::default());
    let _ = client.databases().try_acquire("", AcquireOptions::default());
    let _ = client.databases().release("", ReleaseOptions::default());
    let _ = client.databases().offload("", OffloadOptions::default());
    let _ = client.databases().restore("", "", RestoreOptions::default());
    let _ = client.databases().revert("", RevertOptions::default());
    let _ = client.databases().versions("", VersionsOptions::default());
    let _ = client.databases().versions_page("", PageOptions::default());
    let _ = client.databases().writer("");
    let _ = client.databases().writer_ready("", WriterReadyOptions::default());
    let _: Pool<NoDatabase> = client.databases().pool(NoDatabase, PoolOptions::default()).expect("a pool");
    let _ = client.failovers().start("", FailoverOptions::default());
    let _ = client.replicas().start("", StartReplicaOptions::default());
    let _ = client.replicas().start_prefix("", "", StartPrefixReplicaOptions::default());
    let _ = client.replicas().list();
    let _ = client.replicas().stop("");
    let _ = client.replicas().stop_prefix("", "");
    let _ = client.events().page(EventPageOptions::default());
    let _ = client.events().watch(WatchOptions::default());
    let _ = client.session().status(PageOptions::default());
    let _ = client.session().summary();
    let _ = client.session().shutdown(ShutdownOptions::default());
    vec![
        "backups.start",
        "backups.once",
        "backups.stop",
        "backups.stop_rule",
        "backups.list",
        "backups.page",
        "databases.get",
        "databases.list",
        "databases.page",
        "databases.sync",
        "databases.acquire",
        "databases.try_acquire",
        "databases.release",
        "databases.offload",
        "databases.restore",
        "databases.revert",
        "databases.versions",
        "databases.versions_page",
        "databases.writer",
        "databases.writer_ready",
        "databases.pool",
        "failovers.start",
        "failover.writer_ready",
        "replicas.start",
        "replicas.start_prefix",
        "replicas.list",
        "replicas.stop",
        "replicas.stop_prefix",
        "events.page",
        "events.watch",
        "session.status",
        "session.summary",
        "session.shutdown",
    ]
}

#[tokio::test]
async fn every_operation_and_type_is_named_as_the_contract_lists_it() {
    let daemon = support::FakeDaemon::start(Vec::new());
    let client = support::client_to(&daemon).await;
    let text = std::fs::read_to_string(fixture_root().join("names/sdk-names.json")).expect("the names file");
    let names: serde_json::Value = serde_json::from_str(&text).expect("the names file's JSON");
    let listed: BTreeSet<&str> = names["operations"]
        .as_array()
        .expect("operations")
        .iter()
        .map(|operation| operation["operation"].as_str().expect("an operation name"))
        .collect();
    let rust: BTreeSet<&str> = rust_operations(&client).into_iter().collect();
    assert_eq!(rust, listed, "the Rust operations differ from sdk-names.json");
    let types: BTreeSet<&str> =
        names["types"].as_array().expect("types").iter().map(|name| name.as_str().unwrap()).collect();
    assert_eq!(SHARED_TYPES.into_iter().collect::<BTreeSet<_>>(), types, "the Rust types differ from sdk-names.json");
    assert!(daemon.requests().is_empty(), "naming an operation ran it");
}

#[test]
fn rust_spells_its_own_names_as_listed_and_retains_no_removed_name() {
    let text = std::fs::read_to_string(fixture_root().join("names/sdk-names.json")).expect("the names file");
    let names: serde_json::Value = serde_json::from_str(&text).expect("the names file's JSON");
    let listed: BTreeSet<&str> = names["spellings"]
        .as_array()
        .expect("spellings")
        .iter()
        .filter_map(|spelling| spelling["rust"].as_str())
        .collect();
    assert_eq!(RUST_SPELLINGS.into_iter().collect::<BTreeSet<_>>(), listed, "the Rust spellings differ");
    let source = crate_source();
    for name in RUST_SPELLINGS {
        assert!(declares_public(&source, name), "the source declares no {name}");
    }
    let removed = names["removed"]["rust"].as_array().expect("the removed Rust names");
    assert!(!removed.is_empty(), "no removed Rust names");
    for name in removed {
        let name = name.as_str().expect("a removed name");
        assert!(!declares_public(&source, name), "{name} was removed in 2.0.0 but is still declared");
    }
}
