import type { components } from "./generated/client.js";
import { specErrorCodes } from "./generated/error_codes.js";

// Each closed set is a const object and a type of the same name: the object
// has one constant per value, such as Role.origin, and the type is the union
// of the values. A value this SDK does not know, from a newer daemon, is
// kept as its string, so each union ends in (string & {}), which keeps the
// editor's completion of the known values.

type Schemas = components["schemas"];

/** A database's role on this machine. The daemon reports origin or replica; a failover handle reports unknown while the daemon does not confirm its role. */
export const Role = {
  /** This machine writes the database. */
  origin: "origin",
  /** This machine keeps a readonly copy. */
  replica: "replica",
  /** The role is not known: the daemon does not answer, drains, or refused this machine's file. */
  unknown: "unknown",
} as const;
/** A database's role on this machine; see the Role constants. */
export type Role = (typeof Role)[keyof typeof Role] | (string & {});

/** Where a database stands on this machine. */
export const DatabaseState = {
  pending: "pending",
  syncing: "syncing",
  retrying: "retrying",
  synced: "synced",
  /** Another machine is the origin. */
  waiting: "waiting",
  offloading: "offloading",
  offloaded: "offloaded",
  stopped: "stopped",
  /** The daemon refused this machine's file and left it as it is. */
  conflicted: "conflicted",
  error: "error",
} as const satisfies Record<string, Schemas["DatabaseStatus"]["state"]>;
/** Where a database stands on this machine; see the DatabaseState constants. */
export type DatabaseState = (typeof DatabaseState)[keyof typeof DatabaseState] | (string & {});

/** How far a version must reach before a call returns. */
export const Durability = {
  /** Nothing to wait for. Only session.shutdown() takes it; every other call refuses it with invalid_argument before anything is sent. */
  none: "none",
  /** The server acknowledged the version. */
  server: "server",
  /** The server's bucket holds the version too. */
  bucket: "bucket",
} as const;
/** How far a version must reach before a call returns; see the Durability constants. */
export type Durability = (typeof Durability)[keyof typeof Durability] | (string & {});

/** How a replica keeps app writes out. */
export const WriteProtection = {
  /** App writes fail with SQLITE_BUSY. */
  lock: "lock",
  /** A local write is detected and the replica rebased. */
  detect: "detect",
  /** Apps are trusted to open the replica readonly. */
  none: "none",
} as const satisfies Record<string, NonNullable<Schemas["ReplicaRequest"]["write_protection"]>>;
/** How a replica keeps app writes out; see the WriteProtection constants. */
export type WriteProtection = (typeof WriteProtection)[keyof typeof WriteProtection] | (string & {});

/** How a backup rule learns about changes. */
export const WatchMethod = {
  inotify: "inotify",
  poll: "poll",
} as const satisfies Record<string, NonNullable<Schemas["BackupRequest"]["watch"]>>;
/** How a backup rule learns about changes; see the WatchMethod constants. */
export type WatchMethod = (typeof WatchMethod)[keyof typeof WatchMethod] | (string & {});

/** What happened to a database, as the daemon's event log records it. */
export const EventType = {
  acquired: "acquired",
  /** The daemon refused this machine's file and left it as it is; the event's path names it. */
  denied: "denied",
  downloadFinished: "download_finished",
  downloadStarted: "download_started",
  /** A failover origin stops being the origin before a drain releases its lock. */
  draining: "draining",
  imageWritten: "image_written",
  localWrite: "local_write",
  lockLost: "lock_lost",
  offloaded: "offloaded",
  offloading: "offloading",
  offloadUndone: "offload_undone",
  offloadFailed: "offload_failed",
  /** A backup rule could not read the event's path. */
  pathUnreadable: "path_unreadable",
  rebased: "rebased",
  released: "released",
  replicating: "replicating",
  restored: "restored",
  reverted: "reverted",
  /** The database's role changed; the event's role is the new one. */
  roleChanged: "role_changed",
  rollbackScan: "rollback_scan",
  serverGeneration: "server_generation",
  stopped: "stopped",
  tracked: "tracked",
} as const satisfies Record<string, Schemas["EventType"]>;
/** What happened to a database; see the EventType constants. */
export type EventType = (typeof EventType)[keyof typeof EventType] | (string & {});

/** Why writerReady() answered not ready. */
export const ReadinessReason = {
  /** The database is not a failover database, or its role is not origin. */
  notOrigin: "not_origin",
  /** The lease ran out, so another machine may take over. */
  lapsed: "lapsed",
  /** No machine holds an active lock, or this machine does not. */
  notWriter: "not_writer",
  /** This machine is draining, paused, or has not confirmed its lock after a pause. */
  draining: "draining",
  /** The database is not synced, as while it restores or catches up after a promotion. */
  notSynced: "not_synced",
  /** No more than the minimum lease is left once the call's round trip is subtracted. */
  leaseShort: "lease_short",
  /** The failover handle does not know its role. */
  unknownRole: "unknown_role",
  /** The daemon did not answer in time, could not be reached, or answered unavailable; the result's error says which. */
  unavailable: "unavailable",
} as const;
/** Why writerReady() answered not ready; see the ReadinessReason constants. */
export type ReadinessReason = (typeof ReadinessReason)[keyof typeof ReadinessReason] | (string & {});

/** What an acquire did to make the local file the server head. */
export const AcquireDecision = {
  /** Neither the server nor this machine had the database: it is a new one. */
  created: "created",
  /** The local file already was the head. */
  matched: "matched",
  /** This machine already held the database. */
  resumed: "resumed",
  /** The head was downloaded. */
  downloaded: "downloaded",
  /** The local file was brought forward to the head. */
  fastForwarded: "fast_forwarded",
  /** A diverged local file was replaced with the head, as discardLocal asked. */
  replaced: "replaced",
} as const satisfies Record<string, Schemas["AcquireResult"]["decision"]>;
/** What an acquire did; see the AcquireDecision constants. */
export type AcquireDecision = (typeof AcquireDecision)[keyof typeof AcquireDecision] | (string & {});

/**
 * Every code a LitebackupError carries: the daemon's codes, kept verbatim
 * even when this SDK does not know them, and the codes the SDK raises
 * itself with status 0.
 */
export const ErrorCode = {
  ...specErrorCodes,
  /** An argument failed local validation; nothing was sent. */
  invalidArgument: specErrorCodes.invalidArgument,
  /** No litebackup binary was found to start the daemon or a foreground backup. */
  binaryNotFound: "binary_not_found",
  /** `litebackup launch` ran and failed. */
  launchFailed: specErrorCodes.launchFailed,
  /** The launch refused a credential other than the one the session's client took its write locks with: a shutdown with the current credential releases them first. */
  drainRequired: specErrorCodes.drainRequired,
  /** The socket refused the connection or closed it mid-call. */
  connectionFailed: "connection_failed",
  /** The daemon is older than minimumDaemonVersion. */
  daemonUnsupported: "daemon_unsupported",
  /** This SDK is older than the daemon accepts. */
  sdkUnsupported: specErrorCodes.sdkUnsupported,
  /** The caller aborted the wait; the daemon may still finish the operation. */
  cancelled: specErrorCodes.cancelled,
  /** The client was closed. */
  closed: "closed",
  /** The daemon answered 200 with a body the SDK cannot decode. */
  invalidResponse: "invalid_response",
  /** A pool could not close or release a leased database; the error's leaseCleanup gives the step that failed. */
  leaseCleanupFailed: "lease_cleanup_failed",
  /** A foreground backup failed without a code of its own; the message is the end of its error output. */
  backupFailed: "backup_failed",
  /** The database's write lock was lost while a lease call ran. */
  lockLost: specErrorCodes.lockLost,
  /** Another machine holds the database's write lock. */
  lockUnavailable: specErrorCodes.lockUnavailable,
  /** The file a restore or an acquire would write, or a journal file beside it, already exists. */
  fileExists: specErrorCodes.fileExists,
  /** A backup rule on this machine holds the database and its write lock, so it cannot be released; stop its backup instead. */
  ruleDatabase: specErrorCodes.ruleDatabase,
  /** The path already has a backup rule with other settings; the error's rule is the saved one. */
  ruleExists: specErrorCodes.ruleExists,
  /** A process still has the database open, so it cannot be released. */
  stillOpen: specErrorCodes.stillOpen,
  /** The operation's timeout ran out. */
  timeout: specErrorCodes.timeout,
  /** Another job or a continuous backup holds a foreground backup's writer lock. */
  busy: specErrorCodes.busy,
  /** An events cursor is older than the oldest event the daemon keeps; a watch ends with it, and the caller picks a new cursor. */
  cursorExpired: specErrorCodes.cursorExpired,
} as const;
/** The code of a LitebackupError; see the ErrorCode constants. */
export type ErrorCode = (typeof ErrorCode)[keyof typeof ErrorCode] | (string & {});

/** The step of a pool's lease cleanup that failed. */
export const LeaseCleanupStep = {
  /** Closing the handle failed, so the database was not released. */
  close: "close",
  /** The release failed. */
  release: "release",
} as const;
/** The step of a LeaseCleanup; see the LeaseCleanupStep constants. */
export type LeaseCleanupStep = (typeof LeaseCleanupStep)[keyof typeof LeaseCleanupStep] | (string & {});
