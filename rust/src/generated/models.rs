// Code generated from client-openapi.yaml by `cargo xtask`. DO NOT EDIT.

//! The socket API's answers, written from `client-openapi.yaml` in the
//! shape the crate returns. Fields keep their wire names, except that a
//! duration drops its unit (`latency` for `latency_millis`). Unknown fields
//! are ignored, and a required field the daemon leaves out or sends as null
//! reads as empty, zero, or false, so a newer daemon's answers keep
//! decoding; a field of the wrong type is `invalid_response`. Optional and
//! nullable fields are `Option`s, `None` when left out or null, except the
//! booleans the wire may leave out, which read as false. A closed set is an
//! enum whose `Unrecognized` variant holds a value this SDK does not know, or an
//! empty one when the daemon left a required value out.
#![allow(clippy::doc_markdown, reason = "the descriptions are the spec's prose")]
#![allow(clippy::struct_excessive_bools, reason = "the answers hold the spec's flags")]

use std::fmt;

use serde::{Deserialize, Deserializer, Serialize, Serializer};

use crate::model_fields::{Absent, absent, null_as_absent};

/// What happened to a database: role_changed (role is origin or replica, and message is text),
/// draining (a failover origin stops being the origin before a drain releases its lock: its role is
/// unknown until the next role_changed), denied (path names the refused file, such as a failover's
/// file that holds writes the server lacks), path_unreadable (path names the path a backup rule
/// could not read), and the others by their names.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum EventType {
    /// `acquired`.
    Acquired,
    /// `denied`.
    Denied,
    /// `download_finished`.
    DownloadFinished,
    /// `download_started`.
    DownloadStarted,
    /// `draining`.
    Draining,
    /// `image_written`.
    ImageWritten,
    /// `local_write`.
    LocalWrite,
    /// `lock_lost`.
    LockLost,
    /// `offloaded`.
    Offloaded,
    /// `offloading`.
    Offloading,
    /// `offload_undone`.
    OffloadUndone,
    /// `offload_failed`.
    OffloadFailed,
    /// `path_unreadable`.
    PathUnreadable,
    /// `rebased`.
    Rebased,
    /// `released`.
    Released,
    /// `replicating`.
    Replicating,
    /// `restored`.
    Restored,
    /// `reverted`.
    Reverted,
    /// `role_changed`.
    RoleChanged,
    /// `rollback_scan`.
    RollbackScan,
    /// `server_generation`.
    ServerGeneration,
    /// `stopped`.
    Stopped,
    /// `tracked`.
    Tracked,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl EventType {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Acquired => "acquired",
            Self::Denied => "denied",
            Self::DownloadFinished => "download_finished",
            Self::DownloadStarted => "download_started",
            Self::Draining => "draining",
            Self::ImageWritten => "image_written",
            Self::LocalWrite => "local_write",
            Self::LockLost => "lock_lost",
            Self::Offloaded => "offloaded",
            Self::Offloading => "offloading",
            Self::OffloadUndone => "offload_undone",
            Self::OffloadFailed => "offload_failed",
            Self::PathUnreadable => "path_unreadable",
            Self::Rebased => "rebased",
            Self::Released => "released",
            Self::Replicating => "replicating",
            Self::Restored => "restored",
            Self::Reverted => "reverted",
            Self::RoleChanged => "role_changed",
            Self::RollbackScan => "rollback_scan",
            Self::ServerGeneration => "server_generation",
            Self::Stopped => "stopped",
            Self::Tracked => "tracked",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "acquired" => Some(Self::Acquired),
            "denied" => Some(Self::Denied),
            "download_finished" => Some(Self::DownloadFinished),
            "download_started" => Some(Self::DownloadStarted),
            "draining" => Some(Self::Draining),
            "image_written" => Some(Self::ImageWritten),
            "local_write" => Some(Self::LocalWrite),
            "lock_lost" => Some(Self::LockLost),
            "offloaded" => Some(Self::Offloaded),
            "offloading" => Some(Self::Offloading),
            "offload_undone" => Some(Self::OffloadUndone),
            "offload_failed" => Some(Self::OffloadFailed),
            "path_unreadable" => Some(Self::PathUnreadable),
            "rebased" => Some(Self::Rebased),
            "released" => Some(Self::Released),
            "replicating" => Some(Self::Replicating),
            "restored" => Some(Self::Restored),
            "reverted" => Some(Self::Reverted),
            "role_changed" => Some(Self::RoleChanged),
            "rollback_scan" => Some(Self::RollbackScan),
            "server_generation" => Some(Self::ServerGeneration),
            "stopped" => Some(Self::Stopped),
            "tracked" => Some(Self::Tracked),
            _ => None,
        }
    }
}

impl From<&str> for EventType {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for EventType {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for EventType {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for EventType {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for EventType {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for EventType {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for EventType {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// How far a version must reach: server once the server holds it, bucket once the bucket holds it
/// too, whether the bucket is a cloud provider's or a local directory.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum Durability {
    /// `server`.
    Server,
    /// `bucket`.
    Bucket,
    /// `none`: no wait at all, where an operation accepts it, as a shutdown does.
    None,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl Durability {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Server => "server",
            Self::Bucket => "bucket",
            Self::None => "none",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "server" => Some(Self::Server),
            "bucket" => Some(Self::Bucket),
            "none" => Some(Self::None),
            _ => None,
        }
    }
}

impl From<&str> for Durability {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for Durability {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for Durability {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for Durability {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for Durability {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for Durability {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for Durability {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// What went wrong, in one word: the daemon's codes, and those this SDK raises itself with status
/// 0. client-openapi.yaml says when the daemon answers each.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum ErrorCode {
    /// `busy`.
    Busy,
    /// `cancelled`.
    Cancelled,
    /// `changed`.
    Changed,
    /// `client_unsupported`.
    ClientUnsupported,
    /// `conflict`.
    Conflict,
    /// `cursor_expired`.
    CursorExpired,
    /// `drain_required`.
    DrainRequired,
    /// `file_exists`.
    FileExists,
    /// `forbidden`.
    Forbidden,
    /// `integrity`.
    Integrity,
    /// `internal`.
    Internal,
    /// `invalid_argument`.
    InvalidArgument,
    /// `launch_failed`.
    LaunchFailed,
    /// `limit_exceeded`.
    LimitExceeded,
    /// `lock_lost`.
    LockLost,
    /// `lock_unavailable`.
    LockUnavailable,
    /// `method_not_allowed`.
    MethodNotAllowed,
    /// `not_configured`.
    NotConfigured,
    /// `not_durable`.
    NotDurable,
    /// `not_found`.
    NotFound,
    /// `plan_limit`.
    PlanLimit,
    /// `rate_limited`.
    RateLimited,
    /// `rule_database`.
    RuleDatabase,
    /// `rule_exists`.
    RuleExists,
    /// `sdk_unsupported`.
    SdkUnsupported,
    /// `still_open`.
    StillOpen,
    /// `timeout`.
    Timeout,
    /// `unauthenticated`.
    Unauthenticated,
    /// `unavailable`.
    Unavailable,
    /// `wrong_server`.
    WrongServer,
    /// `binary_not_found`: no litebackup binary was found, or the explicit binary path names no
    /// file.
    BinaryNotFound,
    /// `connection_failed`: the socket refused the connection or closed it mid-call.
    ConnectionFailed,
    /// `daemon_unsupported`: the daemon is older than this SDK's minimum daemon version.
    DaemonUnsupported,
    /// `closed`: the client, or the pool, was closed.
    Closed,
    /// `invalid_response`: the daemon answered 200 with a body this SDK cannot decode.
    InvalidResponse,
    /// `lease_cleanup_failed`: a pool could not close a leased database or release it.
    LeaseCleanupFailed,
    /// `backup_failed`: a foreground backup failed without a code of its own.
    BackupFailed,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl ErrorCode {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Busy => "busy",
            Self::Cancelled => "cancelled",
            Self::Changed => "changed",
            Self::ClientUnsupported => "client_unsupported",
            Self::Conflict => "conflict",
            Self::CursorExpired => "cursor_expired",
            Self::DrainRequired => "drain_required",
            Self::FileExists => "file_exists",
            Self::Forbidden => "forbidden",
            Self::Integrity => "integrity",
            Self::Internal => "internal",
            Self::InvalidArgument => "invalid_argument",
            Self::LaunchFailed => "launch_failed",
            Self::LimitExceeded => "limit_exceeded",
            Self::LockLost => "lock_lost",
            Self::LockUnavailable => "lock_unavailable",
            Self::MethodNotAllowed => "method_not_allowed",
            Self::NotConfigured => "not_configured",
            Self::NotDurable => "not_durable",
            Self::NotFound => "not_found",
            Self::PlanLimit => "plan_limit",
            Self::RateLimited => "rate_limited",
            Self::RuleDatabase => "rule_database",
            Self::RuleExists => "rule_exists",
            Self::SdkUnsupported => "sdk_unsupported",
            Self::StillOpen => "still_open",
            Self::Timeout => "timeout",
            Self::Unauthenticated => "unauthenticated",
            Self::Unavailable => "unavailable",
            Self::WrongServer => "wrong_server",
            Self::BinaryNotFound => "binary_not_found",
            Self::ConnectionFailed => "connection_failed",
            Self::DaemonUnsupported => "daemon_unsupported",
            Self::Closed => "closed",
            Self::InvalidResponse => "invalid_response",
            Self::LeaseCleanupFailed => "lease_cleanup_failed",
            Self::BackupFailed => "backup_failed",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "busy" => Some(Self::Busy),
            "cancelled" => Some(Self::Cancelled),
            "changed" => Some(Self::Changed),
            "client_unsupported" => Some(Self::ClientUnsupported),
            "conflict" => Some(Self::Conflict),
            "cursor_expired" => Some(Self::CursorExpired),
            "drain_required" => Some(Self::DrainRequired),
            "file_exists" => Some(Self::FileExists),
            "forbidden" => Some(Self::Forbidden),
            "integrity" => Some(Self::Integrity),
            "internal" => Some(Self::Internal),
            "invalid_argument" => Some(Self::InvalidArgument),
            "launch_failed" => Some(Self::LaunchFailed),
            "limit_exceeded" => Some(Self::LimitExceeded),
            "lock_lost" => Some(Self::LockLost),
            "lock_unavailable" => Some(Self::LockUnavailable),
            "method_not_allowed" => Some(Self::MethodNotAllowed),
            "not_configured" => Some(Self::NotConfigured),
            "not_durable" => Some(Self::NotDurable),
            "not_found" => Some(Self::NotFound),
            "plan_limit" => Some(Self::PlanLimit),
            "rate_limited" => Some(Self::RateLimited),
            "rule_database" => Some(Self::RuleDatabase),
            "rule_exists" => Some(Self::RuleExists),
            "sdk_unsupported" => Some(Self::SdkUnsupported),
            "still_open" => Some(Self::StillOpen),
            "timeout" => Some(Self::Timeout),
            "unauthenticated" => Some(Self::Unauthenticated),
            "unavailable" => Some(Self::Unavailable),
            "wrong_server" => Some(Self::WrongServer),
            "binary_not_found" => Some(Self::BinaryNotFound),
            "connection_failed" => Some(Self::ConnectionFailed),
            "daemon_unsupported" => Some(Self::DaemonUnsupported),
            "closed" => Some(Self::Closed),
            "invalid_response" => Some(Self::InvalidResponse),
            "lease_cleanup_failed" => Some(Self::LeaseCleanupFailed),
            "backup_failed" => Some(Self::BackupFailed),
            _ => None,
        }
    }
}

impl From<&str> for ErrorCode {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for ErrorCode {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for ErrorCode {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for ErrorCode {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for ErrorCode {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for ErrorCode {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for ErrorCode {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// Not_origin, the database is not a failover origin; lapsed, the lease ran out; not_writer, this
/// machine does not hold an active lock; draining, this machine is draining, paused, or has not
/// confirmed its lock after a pause; not_synced, the database is not synced, as while it restores
/// or catches up; lease_short, no more than minimum_lease_millis of lease is left.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum ReadinessReason {
    /// `not_origin`.
    NotOrigin,
    /// `lapsed`.
    Lapsed,
    /// `not_writer`.
    NotWriter,
    /// `draining`.
    Draining,
    /// `not_synced`.
    NotSynced,
    /// `lease_short`.
    LeaseShort,
    /// `unknown_role`: the failover handle has not heard its role; the SDK answers it.
    UnknownRole,
    /// `unavailable`: the daemon did not answer in time or is paused; the SDK answers it.
    Unavailable,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl ReadinessReason {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::NotOrigin => "not_origin",
            Self::Lapsed => "lapsed",
            Self::NotWriter => "not_writer",
            Self::Draining => "draining",
            Self::NotSynced => "not_synced",
            Self::LeaseShort => "lease_short",
            Self::UnknownRole => "unknown_role",
            Self::Unavailable => "unavailable",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "not_origin" => Some(Self::NotOrigin),
            "lapsed" => Some(Self::Lapsed),
            "not_writer" => Some(Self::NotWriter),
            "draining" => Some(Self::Draining),
            "not_synced" => Some(Self::NotSynced),
            "lease_short" => Some(Self::LeaseShort),
            "unknown_role" => Some(Self::UnknownRole),
            "unavailable" => Some(Self::Unavailable),
            _ => None,
        }
    }
}

impl From<&str> for ReadinessReason {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for ReadinessReason {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for ReadinessReason {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for ReadinessReason {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for ReadinessReason {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for ReadinessReason {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for ReadinessReason {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// Origin when this machine writes the database and backs it up; replica for a live readonly copy.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum Role {
    /// `origin`.
    Origin,
    /// `replica`.
    Replica,
    /// `unknown`: a role the daemon has not confirmed; the SDK sets it, and the daemon never sends
    /// it.
    Unknown,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl Role {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Origin => "origin",
            Self::Replica => "replica",
            Self::Unknown => "unknown",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "origin" => Some(Self::Origin),
            "replica" => Some(Self::Replica),
            "unknown" => Some(Self::Unknown),
            _ => None,
        }
    }
}

impl From<&str> for Role {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for Role {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for Role {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for Role {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for Role {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for Role {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for Role {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// Pending while a backup or failover origin awaits a worker or holds no write lock, as after a
/// start or a drain, until a sync takes it (a start takes back the lock of each backup a drain left
/// pending while the head is still the version it last synced); syncing while changes stream;
/// retrying while an origin's syncs fail, with error saying why and next_retry when the next
/// attempt runs; synced when the server holds every change: a backup or failover origin whose last
/// sync landed with no change seen after it, until its next change, or a released database whose
/// last version is on the server; waiting while another machine is the origin; offloading while
/// being removed locally after its last sync, or finishing a removal a stop interrupted; acquire
/// brings it back; offloaded when the local file was removed because the server, or the bucket when
/// the offload asked for it, holds its last version; stopped for a stopped replica; conflicted when
/// this copy was refused and left as it is, because its file differs from the server head or its
/// write lock was lost or broken; error, with error saying why.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum DatabaseState {
    /// `pending`.
    Pending,
    /// `syncing`.
    Syncing,
    /// `retrying`.
    Retrying,
    /// `synced`.
    Synced,
    /// `waiting`.
    Waiting,
    /// `offloading`.
    Offloading,
    /// `offloaded`.
    Offloaded,
    /// `stopped`.
    Stopped,
    /// `conflicted`.
    Conflicted,
    /// `error`.
    Error,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl DatabaseState {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Pending => "pending",
            Self::Syncing => "syncing",
            Self::Retrying => "retrying",
            Self::Synced => "synced",
            Self::Waiting => "waiting",
            Self::Offloading => "offloading",
            Self::Offloaded => "offloaded",
            Self::Stopped => "stopped",
            Self::Conflicted => "conflicted",
            Self::Error => "error",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "pending" => Some(Self::Pending),
            "syncing" => Some(Self::Syncing),
            "retrying" => Some(Self::Retrying),
            "synced" => Some(Self::Synced),
            "waiting" => Some(Self::Waiting),
            "offloading" => Some(Self::Offloading),
            "offloaded" => Some(Self::Offloaded),
            "stopped" => Some(Self::Stopped),
            "conflicted" => Some(Self::Conflicted),
            "error" => Some(Self::Error),
            _ => None,
        }
    }
}

impl From<&str> for DatabaseState {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for DatabaseState {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for DatabaseState {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for DatabaseState {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for DatabaseState {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for DatabaseState {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for DatabaseState {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// What the acquire did to the local file.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum AcquireDecision {
    /// `created`.
    Created,
    /// `matched`.
    Matched,
    /// `resumed`.
    Resumed,
    /// `downloaded`.
    Downloaded,
    /// `fast_forwarded`.
    FastForwarded,
    /// `replaced`.
    Replaced,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl AcquireDecision {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Created => "created",
            Self::Matched => "matched",
            Self::Resumed => "resumed",
            Self::Downloaded => "downloaded",
            Self::FastForwarded => "fast_forwarded",
            Self::Replaced => "replaced",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "created" => Some(Self::Created),
            "matched" => Some(Self::Matched),
            "resumed" => Some(Self::Resumed),
            "downloaded" => Some(Self::Downloaded),
            "fast_forwarded" => Some(Self::FastForwarded),
            "replaced" => Some(Self::Replaced),
            _ => None,
        }
    }
}

impl From<&str> for AcquireDecision {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for AcquireDecision {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for AcquireDecision {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for AcquireDecision {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for AcquireDecision {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for AcquireDecision {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for AcquireDecision {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// Lock (default) holds the SQLite write lock so app writes get SQLITE_BUSY while readers carry on;
/// detect rebases after a local write; none trusts apps to open with mode=ro.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum WriteProtection {
    /// `lock`.
    Lock,
    /// `detect`.
    Detect,
    /// `none`.
    None,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl WriteProtection {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Lock => "lock",
            Self::Detect => "detect",
            Self::None => "none",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "lock" => Some(Self::Lock),
            "detect" => Some(Self::Detect),
            "none" => Some(Self::None),
            _ => None,
        }
    }
}

impl From<&str> for WriteProtection {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for WriteProtection {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for WriteProtection {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for WriteProtection {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for WriteProtection {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for WriteProtection {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for WriteProtection {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// How the daemon notices a change to a backed-up file: inotify, or polling once a second.
///
/// A value this SDK does not know, from a newer daemon, decodes as
/// [`Unrecognized`](Self::Unrecognized) with the value as sent.
#[derive(Debug, Clone, PartialEq, Eq, Hash)]
#[non_exhaustive]
pub enum WatchMethod {
    /// `inotify`.
    Inotify,
    /// `poll`.
    Poll,
    /// A value this SDK does not know, as the daemon sent it.
    Unrecognized(String),
}

impl WatchMethod {
    /// The value as the wire spells it.
    #[must_use]
    pub fn as_str(&self) -> &str {
        match self {
            Self::Inotify => "inotify",
            Self::Poll => "poll",
            Self::Unrecognized(value) => value,
        }
    }

    /// The variant this SDK knows the value as, if any.
    fn known(value: &str) -> Option<Self> {
        match value {
            "inotify" => Some(Self::Inotify),
            "poll" => Some(Self::Poll),
            _ => None,
        }
    }
}

impl From<&str> for WatchMethod {
    fn from(value: &str) -> Self {
        Self::known(value).unwrap_or_else(|| Self::Unrecognized(value.to_owned()))
    }
}

impl From<String> for WatchMethod {
    fn from(value: String) -> Self {
        Self::known(&value).unwrap_or(Self::Unrecognized(value))
    }
}

impl std::str::FromStr for WatchMethod {
    type Err = std::convert::Infallible;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        Ok(Self::from(value))
    }
}

impl fmt::Display for WatchMethod {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(self.as_str())
    }
}

impl Serialize for WatchMethod {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl<'de> Deserialize<'de> for WatchMethod {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Absent for WatchMethod {
    fn absent() -> Self {
        Self::Unrecognized(String::new())
    }
}

/// A `Event` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct Event {
    /// The daemon's `id`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub id: i64,
    /// The daemon's `time`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub time: Option<jiff::Timestamp>,
    /// The daemon's `name`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
    /// What happened to a database: role_changed (role is origin or replica, and message is text),
    /// draining (a failover origin stops being the origin before a drain releases its lock: its
    /// role is unknown until the next role_changed), denied (path names the refused file, such as a
    /// failover's file that holds writes the server lacks), path_unreadable (path names the path a
    /// backup rule could not read), and the others by their names.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub r#type: EventType,
    /// The daemon's `message`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub message: String,
    /// For role_changed, the new role.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub role: Option<Role>,
    /// For refused, the refused file; for path_unreadable, the path the rule could not read.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub path: Option<String>,
}

impl Absent for Event {
    fn absent() -> Self {
        Self { id: absent(), time: None, name: None, r#type: absent(), message: absent(), role: None, path: None }
    }
}

/// A version the server acknowledged. Clients decide what durability is enough.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct SyncedState {
    /// The daemon's `version`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub version: i64,
    /// Opaque state digest, lowercase hex whose length the hash algorithm sets (16 digits today);
    /// compare it for equality only.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub state_digest: String,
    /// The daemon's `time`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub time: Option<jiff::Timestamp>,
}

impl Absent for SyncedState {
    fn absent() -> Self {
        Self { version: absent(), state_digest: absent(), time: None }
    }
}

/// The newest version the server reported the primary bucket holds.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct ArchivedVersion {
    /// The daemon's `version`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub version: i64,
    /// When the server recorded the version as archived.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub archived: Option<jiff::Timestamp>,
}

impl Absent for ArchivedVersion {
    fn absent() -> Self {
        Self { version: absent(), archived: None }
    }
}

/// The full scans of one database for one reason in this client session.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct FullScanCount {
    /// Why every page was read, such as first_sync, verify, hints_lost, hints_lost_in_background,
    /// staged_resume, head_match, file_replaced, or unchanged_check; a reason this list does not
    /// name may appear.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub reason: String,
    /// The daemon's `count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub count: i64,
    /// The pages read times the page size, summed over the scans.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub bytes: i64,
    /// When the newest of these scans ended.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub scanned: Option<jiff::Timestamp>,
}

impl Absent for FullScanCount {
    fn absent() -> Self {
        Self { reason: absent(), count: absent(), bytes: absent(), scanned: None }
    }
}

/// A `DatabaseStatus` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct DatabaseStatus {
    /// The daemon's `name`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name: String,
    /// The daemon's `path`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub path: String,
    /// Origin when this machine writes the database and backs it up; replica for a live readonly
    /// copy.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub role: Role,
    /// Pending while a backup or failover origin awaits a worker or holds no write lock, as after a
    /// start or a drain, until a sync takes it (a start takes back the lock of each backup a drain
    /// left pending while the head is still the version it last synced); syncing while changes
    /// stream; retrying while an origin's syncs fail, with error saying why and next_retry when the
    /// next attempt runs; synced when the server holds every change: a backup or failover origin
    /// whose last sync landed with no change seen after it, until its next change, or a released
    /// database whose last version is on the server; waiting while another machine is the origin;
    /// offloading while being removed locally after its last sync, or finishing a removal a stop
    /// interrupted; acquire brings it back; offloaded when the local file was removed because the
    /// server, or the bucket when the offload asked for it, holds its last version; stopped for a
    /// stopped replica; conflicted when this copy was refused and left as it is, because its file
    /// differs from the server head or its write lock was lost or broken; error, with error saying
    /// why.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub state: DatabaseState,
    /// The database is acquired and released by a worker rather than backed up continuously.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub acquired: bool,
    /// The database belongs to a failover and changes role when the origin does.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub failover: bool,
    /// The backup or failover rule that tracks the database on this machine; absent for an acquired
    /// database and a replica.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub backup_rule_id: Option<String>,
    /// The daemon's `local_changed`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub local_changed: bool,
    /// A version the server acknowledged. Clients decide what durability is enough.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub synced_server: SyncedState,
    /// The newest version the server reported the primary bucket holds.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub synced_bucket: ArchivedVersion,
    /// Wal, rollback, or unknown before the first scan. A full scan of a rollback-journal database
    /// holds a read lock that blocks the app's writers until it ends, so it runs at full speed
    /// rather than at --scan-bytes-per-second, and the first scan past 256 MB records a
    /// rollback_scan event with its duration. Switch such a database to WAL mode (PRAGMA
    /// journal_mode = WAL), where scans never block writers; Litebackup never changes the journal
    /// mode itself.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub journal_mode: String,
    /// The daemon's `page_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub page_count: i64,
    /// The daemon's `sync_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub sync_count: i64,
    /// The daemon's `hint_misses`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub hint_misses: i64,
    /// Why the newest sync read every page; null when it did not.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub full_scan_reason: Option<String>,
    /// The machine label of the last writer this machine saw; null when that writer has none, and
    /// once this machine released the database, drained it, or offloaded a copy whose write lock it
    /// held, as no writer is known then.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub writer_machine_label: Option<String>,
    /// The daemon's `error`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    /// The daemon's `failed`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub failed: Option<jiff::Timestamp>,
    /// When the first change the server lacks was seen; absent when the server has every change
    /// seen. It survives restarts and may be earlier than the real first change, never later.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub syncing: Option<jiff::Timestamp>,
    /// When the current run of failed syncs began, with the first failure after the last success;
    /// absent once a sync succeeds.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub retrying: Option<jiff::Timestamp>,
    /// When the newest sync landed, the time synced_server holds.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub synced: Option<jiff::Timestamp>,
    /// When a backup or failover origin was left without its write lock, by a start, a drain, or a
    /// dropped lock; absent once a sync takes the lock.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub pending: Option<jiff::Timestamp>,
    /// When this machine last released the database.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub released: Option<jiff::Timestamp>,
    /// When the local file was removed because the server or the bucket holds its version; absent
    /// once an acquire brings it back.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub offloaded: Option<jiff::Timestamp>,
    /// When the next attempt of a failed sync runs; absent when none is scheduled.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub next_retry: Option<jiff::Timestamp>,
    /// Set on a failover origin while this machine drains, and on one a drain released, which holds
    /// no write lock until it takes one again; a failover then reports its role as unknown, as
    /// after a draining event.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub draining: bool,
    /// The name this machine shows on the server and as the writer of its databases; null when it
    /// has none.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub machine_label: Option<String>,
    /// The daemon's `maintenance`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub maintenance: bool,
    /// The client deletes the released copy once offload_durability holds it.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub offload_on_release: bool,
    /// What an offload of this acquired copy waits for: server removes the released copy once the
    /// server holds its last version, bucket once the bucket holds it too. An acquire, a release
    /// with offload, and an explicit offload each save the durability they asked for. Absent when
    /// the database is not acquired.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub offload_durability: Option<Durability>,
    /// The syncs and checks that read every page of this database in this client session, by
    /// reason, empty when there were none. Null unless the request set include_full_scans.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub full_scans: Option<Vec<FullScanCount>>,
}

impl Absent for DatabaseStatus {
    fn absent() -> Self {
        Self {
            name: absent(),
            path: absent(),
            role: absent(),
            state: absent(),
            acquired: absent(),
            failover: absent(),
            backup_rule_id: None,
            local_changed: absent(),
            synced_server: absent(),
            synced_bucket: absent(),
            journal_mode: absent(),
            page_count: absent(),
            sync_count: absent(),
            hint_misses: absent(),
            full_scan_reason: None,
            writer_machine_label: None,
            error: None,
            failed: None,
            syncing: None,
            retrying: None,
            synced: None,
            pending: None,
            released: None,
            offloaded: None,
            next_retry: None,
            draining: false,
            machine_label: None,
            maintenance: false,
            offload_on_release: false,
            offload_durability: None,
            full_scans: None,
        }
    }
}

/// A `Status` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct Status {
    /// Pass as cursor to read the next page; null on the last page.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub next_cursor: Option<String>,
    /// The daemon's `session`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub session: String,
    /// The daemon's `server`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub server: String,
    /// The version of the litebackup daemon, as the server calls its client.
    #[serde(rename = "client_version")]
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub daemon_version: String,
    /// The ID of the lease the server gave this client session, which holds its write locks; empty
    /// before the client reached the server.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub lease_id: String,
    /// The daemon's `lease_expires`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub lease_expires: Option<jiff::Timestamp>,
    /// The daemon's `watch`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub watch: WatchMethod,
    /// The soft limit on open files the daemon runs with. Each active backup holds about four, and
    /// the daemon lowers its default number of active backups to fit.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub open_file_limit: Option<i64>,
    /// Why the client does no work with the server, such as a server that needs a newer client
    /// protocol, or one this client session has not reached; local changes stay pending, and the
    /// client resumes on its own once the server answers with a protocol it shares. Null while it
    /// is not paused.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub paused: Option<String>,
    /// The paths a backup rule cannot read, most recent first; the events API has the history.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub unreadable_paths: Vec<Event>,
    /// The daemon's `databases`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub databases: Vec<DatabaseStatus>,
}

impl Absent for Status {
    fn absent() -> Self {
        Self {
            next_cursor: None,
            session: absent(),
            server: absent(),
            daemon_version: absent(),
            lease_id: absent(),
            lease_expires: None,
            watch: absent(),
            open_file_limit: None,
            paused: None,
            unreadable_paths: Vec::new(),
            databases: Vec::new(),
        }
    }
}

/// A `BackupRule` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct BackupRule {
    /// The daemon's `id`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub id: String,
    /// The path or glob.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub path: String,
    /// File or directory patterns to skip, absolute or relative to the fixed directory of the
    /// source. ** matches zero or more components.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub exclude: Vec<String>,
    /// The resolved remote name for a single file, or empty for a directory or glob.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name: String,
    /// The database name prefix for a directory or glob, or empty for a single file.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name_prefix: String,
    /// The daemon's `watch`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub watch: WatchMethod,
    /// The daemon's `maximum_local_databases`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub maximum_local_databases: i64,
    /// What maximum_local_databases waits for before it removes a copy.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub offload_durability: Durability,
    /// The daemon's `offload_rollback_journal`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub offload_rollback_journal: bool,
    /// The daemon's `failover`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub failover: bool,
    /// The rule's own backup latency, or null when it uses the server's.
    #[serde(
        rename = "latency_millis",
        default,
        with = "crate::model_fields::millis",
        skip_serializing_if = "Option::is_none"
    )]
    pub latency: Option<std::time::Duration>,
}

impl Absent for BackupRule {
    fn absent() -> Self {
        Self {
            id: absent(),
            path: absent(),
            exclude: Vec::new(),
            name: absent(),
            name_prefix: absent(),
            watch: absent(),
            maximum_local_databases: absent(),
            offload_durability: absent(),
            offload_rollback_journal: absent(),
            failover: absent(),
            latency: None,
        }
    }
}

/// A `DatabaseStatusList` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub(crate) struct DatabaseStatusList {
    /// Pass as cursor to read the next page; null on the last page.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) next_cursor: Option<String>,
    /// The daemon's `databases`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub(crate) databases: Vec<DatabaseStatus>,
}

impl Absent for DatabaseStatusList {
    fn absent() -> Self {
        Self { next_cursor: None, databases: Vec::new() }
    }
}

/// A `RestorableVersion` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct RestorableVersion {
    /// The daemon's `version`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub version: i64,
    /// Opaque state digest, lowercase hex whose length the hash algorithm sets (16 digits today);
    /// compare it for equality only.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub state_digest: String,
    /// When the version was synced.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub time: Option<jiff::Timestamp>,
    /// When the server recorded the primary bucket's object of this version as archived; absent
    /// when the primary bucket does not hold the version, as for one synced between archive passes,
    /// which restores only until history pruning removes its segment.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub archived: Option<jiff::Timestamp>,
}

impl Absent for RestorableVersion {
    fn absent() -> Self {
        Self { version: absent(), state_digest: absent(), time: None, archived: None }
    }
}

/// A `VersionList` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub(crate) struct VersionList {
    /// The daemon's `versions`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub(crate) versions: Vec<RestorableVersion>,
    /// Pass as cursor to read the next page; null on the last page.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) next_cursor: Option<String>,
}

impl Absent for VersionList {
    fn absent() -> Self {
        Self { versions: Vec::new(), next_cursor: None }
    }
}

/// A `RestoreResult` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct RestoreResult {
    /// The daemon's `name`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name: String,
    /// The daemon's `path`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub path: String,
    /// The daemon's `version`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub version: i64,
    /// The daemon's `page_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub page_count: i64,
    /// The daemon's `page_size`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub page_size: i64,
    /// Opaque state digest, lowercase hex whose length the hash algorithm sets (16 digits today);
    /// compare it for equality only.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub state_digest: String,
}

impl Absent for RestoreResult {
    fn absent() -> Self {
        Self {
            name: absent(),
            path: absent(),
            version: absent(),
            page_count: absent(),
            page_size: absent(),
            state_digest: absent(),
        }
    }
}

/// A `RevertResult` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct RevertResult {
    /// The daemon's `database`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub database: DatabaseStatus,
    /// The version whose content the new head holds; it and every version after it stay restorable.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub source_version: i64,
    /// The new head, one past the head before the revert.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub version: i64,
    /// The new head's opaque state digest, which is the source version's, lowercase hex whose
    /// length the hash algorithm sets (16 digits today); compare it for equality only.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub state_digest: String,
}

impl Absent for RevertResult {
    fn absent() -> Self {
        Self { database: absent(), source_version: absent(), version: absent(), state_digest: absent() }
    }
}

/// A `AcquireResult` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct AcquireResult {
    /// The daemon's `database`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub database: DatabaseStatus,
    /// What the acquire did to the local file.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub decision: AcquireDecision,
}

impl Absent for AcquireResult {
    fn absent() -> Self {
        Self { database: absent(), decision: absent() }
    }
}

/// A `ReleaseResult` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct ReleaseResult {
    /// The daemon's `database`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub database: DatabaseStatus,
    /// The daemon's `checkpointed`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub checkpointed: bool,
    /// The daemon's `vacuumed`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub vacuumed: bool,
    /// When the release removed the local file; absent when it kept the file.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub offloaded: Option<jiff::Timestamp>,
}

impl Absent for ReleaseResult {
    fn absent() -> Self {
        Self { database: absent(), checkpointed: absent(), vacuumed: absent(), offloaded: None }
    }
}

/// A `Writer` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct Writer {
    /// The daemon's `name`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name: String,
    /// Whether some machine holds the write lock and its lease still runs.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub active: bool,
    /// Whether this machine's session holds the write lock.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub this_machine: bool,
    /// The machine label of the writer, or none when nobody holds the lock.
    #[serde(default, with = "crate::model_fields::empty_as_none")]
    pub writer_machine_label: Option<String>,
    /// When the writer took the lock.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub lock_acquired: Option<jiff::Timestamp>,
    /// On the server's clock.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub lease_expires: Option<jiff::Timestamp>,
    /// How long the lease still runs, negative once it ran out.
    #[serde(rename = "lease_remaining_millis", default, with = "crate::model_fields::signed_millis")]
    pub lease_remaining: Option<jiff::SignedDuration>,
    /// The writer's lease ran out, so another machine may take over.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub lapsed: bool,
}

impl Absent for Writer {
    fn absent() -> Self {
        Self {
            name: absent(),
            active: absent(),
            this_machine: absent(),
            writer_machine_label: None,
            lock_acquired: None,
            lease_expires: None,
            lease_remaining: None,
            lapsed: absent(),
        }
    }
}

/// A `WriterReadiness` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub(crate) struct ReadinessAnswer {
    /// The daemon's `name`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub(crate) name: String,
    /// Whether this machine may take a write now.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub(crate) ready: bool,
    /// The first check that failed, or null when ready.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) reason: Option<ReadinessReason>,
    /// The lease left when the client answered, after the time the checks took; null when no
    /// machine holds the lock.
    #[serde(rename = "lease_remaining_millis", default, with = "crate::model_fields::signed_millis")]
    pub(crate) lease_remaining: Option<jiff::SignedDuration>,
}

impl Absent for ReadinessAnswer {
    fn absent() -> Self {
        Self { name: absent(), ready: absent(), reason: None, lease_remaining: None }
    }
}

/// A `BackupList` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub(crate) struct BackupList {
    /// The daemon's `rules`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub(crate) rules: Vec<BackupRule>,
    /// Pass as cursor to read the next page; null on the last page.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) next_cursor: Option<String>,
}

impl Absent for BackupList {
    fn absent() -> Self {
        Self { rules: Vec::new(), next_cursor: None }
    }
}

/// A `StopBackupResult` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct StopBackupResult {
    /// The daemon's `lease_pending`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub lease_pending: bool,
}

impl Absent for StopBackupResult {
    fn absent() -> Self {
        Self { lease_pending: absent() }
    }
}

/// A `Failover` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct FailoverStatus {
    /// The daemon's `name`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name: String,
    /// The daemon's `path`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub path: String,
    /// The daemon's `role`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub role: Role,
    /// The daemon's `database`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub database: DatabaseStatus,
    /// The daemon's `writer`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub writer: Writer,
}

impl Absent for FailoverStatus {
    fn absent() -> Self {
        Self { name: absent(), path: absent(), role: absent(), database: absent(), writer: absent() }
    }
}

/// A `PrefixReplica` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct PrefixReplica {
    /// The daemon's `id`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub id: String,
    /// The database name prefix the replica follows.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name_prefix: String,
    /// The directory that receives \<directory\>/\<name relative to the prefix\>.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub directory: String,
    /// The daemon's `write_protection`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub write_protection: WriteProtection,
    /// How many databases under the prefix this machine replicates.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub database_count: i64,
}

impl Absent for PrefixReplica {
    fn absent() -> Self {
        Self {
            id: absent(),
            name_prefix: absent(),
            directory: absent(),
            write_protection: absent(),
            database_count: absent(),
        }
    }
}

/// The replica for a name, or the prefix replica for a prefix.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub(crate) struct ReplicaResult {
    /// The daemon's `database`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) database: Option<DatabaseStatus>,
    /// The daemon's `prefix_replica`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) prefix_replica: Option<PrefixReplica>,
}

impl Absent for ReplicaResult {
    fn absent() -> Self {
        Self { database: None, prefix_replica: None }
    }
}

/// A `ReplicaList` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct ReplicaList {
    /// The daemon's `prefixes`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub prefixes: Vec<PrefixReplica>,
    /// The daemon's `replicas`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub replicas: Vec<DatabaseStatus>,
    /// Pass as cursor to read the next page; null on the last page.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub next_cursor: Option<String>,
}

impl Absent for ReplicaList {
    fn absent() -> Self {
        Self { prefixes: Vec::new(), replicas: Vec::new(), next_cursor: None }
    }
}

/// A `EventList` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub(crate) struct EventList {
    /// The daemon's `events`.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub(crate) events: Vec<Event>,
    /// The ID of the newest event in the answer, or the after_event_id asked with when it holds
    /// none; pass it as after_event_id to read the events after these, or to follow new ones with
    /// wait_millis. The answer is the newest event when it holds fewer events than its limit.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub(crate) next_event_id: i64,
}

impl Absent for EventList {
    fn absent() -> Self {
        Self { events: Vec::new(), next_event_id: absent() }
    }
}

/// A `DrainFailure` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct DrainFailure {
    /// The daemon's `name`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub name: String,
    /// What went wrong, in one word. The socket answers with file_exists (the file a restore or an
    /// acquire would write, or a -journal, -wal, or -shm beside it, already exists), rule_exists (a
    /// backup rule with other settings already covers the path, and the error carries that rule),
    /// lock_unavailable (another machine holds the write lock a command asks for, as an acquire, a
    /// revert, or a failover does), not_found, still_open, invalid_argument, timeout,
    /// cursor_expired (an events after_event_id older than the oldest event kept), changed (an
    /// offload or acquire refused because the local file changed under it: written after its last
    /// sync, never synced, or written while an acquire replaced it), rule_database (a release of a
    /// database a backup rule on this machine keeps, whose write lock the rule never gives up; stop
    /// its backup to hand it off), not_durable (an offload refused until the server, or the bucket
    /// when it waits for bucket durability, holds the synced version, or a wait for the bucket
    /// whose name now holds another server database), and the others by their names; busy (a
    /// foreground backup refused because another job, a continuous backup, or another machine
    /// writes the database), cancelled (a command interrupted before it finished), drain_required
    /// (a credential other than the one the client took its write locks with, refused until a drain
    /// released them), and launch_failed (the command could not start the client on this machine,
    /// or the client exited before it listened) come from the litebackup command alone, which also
    /// answers unauthenticated when this machine has not joined a server. A refusal from the server
    /// becomes client_unsupported (426: the server needs a newer litebackup on this machine) or,
    /// with 503, not_configured (the server waits for setup), wrong_server (the server this machine
    /// reached is not the one its session joined, or does not own the database), unauthenticated
    /// (the server no longer accepts this machine's key), forbidden (the key may not do this),
    /// plan_limit (the server's plan has no room for another database), rate_limited (the server
    /// limits requests and asks to be tried later: a restore retries it for about 30 seconds, as
    /// its Retry-After says, before it answers so), or integrity (the version's bucket objects
    /// failed an integrity check). A restore answers integrity too when every page of the version
    /// arrived intact but SQLite's quick_check finds the database damaged: the version itself is
    /// corrupt, so a retry gives the same file, and an earlier version is the way back. A transfer
    /// cut short stays unavailable. lock_unavailable, lock_lost, not_found, invalid_argument, and
    /// timeout keep their meaning, and any other refusal (a busy server, one short of disk, one
    /// unreachable) is unavailable. A client treats a code it does not know as a failure.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub code: ErrorCode,
    /// The daemon's `message`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub message: String,
}

impl Absent for DrainFailure {
    fn absent() -> Self {
        Self { name: absent(), code: absent(), message: absent() }
    }
}

/// A `ShutdownResult` the daemon answers with.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct ShutdownResult {
    /// How many databases the drain synced as asked and released.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub released_count: i64,
    /// Every database the drain could not sync, wait for, or release, each keeping any write lock
    /// it holds, and every conflicted copy whose writes are not on the server, with conflict; empty
    /// only when the drain released every database it covers, which is the one case the daemon
    /// stops.
    #[serde(default, deserialize_with = "null_as_absent")]
    pub failures: Vec<DrainFailure>,
}

impl Absent for ShutdownResult {
    fn absent() -> Self {
        Self { released_count: absent(), failures: Vec::new() }
    }
}

/// Counts by the same public state as paged status; this reads known changes and does not scan
/// database files.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[non_exhaustive]
pub struct StatusSummary {
    /// The daemon's `total`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub total: i64,
    /// The daemon's `pending_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub pending_count: i64,
    /// The daemon's `syncing_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub syncing_count: i64,
    /// The daemon's `retrying_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub retrying_count: i64,
    /// The daemon's `synced_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub synced_count: i64,
    /// The daemon's `waiting_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub waiting_count: i64,
    /// The daemon's `offloading_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub offloading_count: i64,
    /// The daemon's `offloaded_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub offloaded_count: i64,
    /// The daemon's `stopped_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub stopped_count: i64,
    /// The daemon's `conflicted_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub conflicted_count: i64,
    /// The daemon's `error_count`.
    #[serde(default = "absent", deserialize_with = "null_as_absent")]
    pub error_count: i64,
}

impl Absent for StatusSummary {
    fn absent() -> Self {
        Self {
            total: absent(),
            pending_count: absent(),
            syncing_count: absent(),
            retrying_count: absent(),
            synced_count: absent(),
            waiting_count: absent(),
            offloading_count: absent(),
            offloaded_count: absent(),
            stopped_count: absent(),
            conflicted_count: absent(),
            error_count: absent(),
        }
    }
}
