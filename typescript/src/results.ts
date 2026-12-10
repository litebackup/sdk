// The values the SDK returns, and the decoders that make them from the
// daemon's JSON. Times are Dates, durations are milliseconds as numbers,
// booleans the wire may leave out read as false, closed fields have their
// closed types, and a field that can be absent is null, never also an empty
// string. A value of the wrong type is invalid_response.

import type { AcquireDecision, DatabaseState, Durability, ErrorCode, EventType, ReadinessReason, Role, WatchMethod, WriteProtection } from "./closed-sets.js";
import { LitebackupError } from "./errors.js";

/** One page of a list: its items, and the cursor of the next page, null on the last one. */
export interface Page<T> {
  readonly items: T[];
  /** Pass it as the next call's cursor; null on the last page. An event page always has one, because the log has no last page. */
  readonly nextCursor: string | null;
}

/** A version the server acknowledged. */
export interface SyncedState {
  readonly version: number;
  /** The state digest, an opaque string whose width varies: compare it, never parse it. */
  readonly stateDigest: string;
  /** When the server acknowledged it, or null before any version. */
  readonly time: Date | null;
}

/** The newest version the server reported its primary bucket holds. */
export interface ArchivedVersion {
  readonly version: number;
  /** When the bucket got it, or null before any version reached it. */
  readonly archived: Date | null;
}

/** How often syncs read every page of a database, for one reason. */
export interface FullScanCount {
  readonly reason: string;
  readonly count: number;
  readonly bytes: number;
  /** The newest such scan. */
  readonly scanned: Date;
}

/** One database on this machine: its role, state, and the versions the server and the bucket hold. */
export interface DatabaseStatus {
  readonly name: string;
  readonly path: string;
  readonly role: Role;
  readonly state: DatabaseState;
  /** Whether this machine acquired the database. */
  readonly acquired: boolean;
  /** Whether the database runs as a failover. */
  readonly failover: boolean;
  /** The backup rule that tracks the database, or null for none. */
  readonly backupRuleId: string | null;
  /** Whether the local file holds changes the server lacks. */
  readonly localChanged: boolean;
  readonly syncedServer: SyncedState;
  readonly syncedBucket: ArchivedVersion;
  /** wal, rollback, or unknown before the first scan. */
  readonly journalMode: string;
  readonly pageCount: number;
  readonly syncCount: number;
  readonly hintMisses: number;
  /** Why the newest sync read every page, or null when it did not. */
  readonly fullScanReason: string | null;
  /** The machine label of the last writer this machine saw, or null when none is known. */
  readonly writerMachineLabel: string | null;
  readonly error: string | null;
  readonly failed: Date | null;
  readonly syncing: Date | null;
  readonly retrying: Date | null;
  readonly synced: Date | null;
  readonly pending: Date | null;
  readonly released: Date | null;
  readonly offloaded: Date | null;
  readonly nextRetry: Date | null;
  /** Whether this machine drains the database. */
  readonly draining: boolean;
  readonly machineLabel: string | null;
  /** Whether the release checkpoints and vacuums. */
  readonly maintenance: boolean;
  /** Whether the release offloads the local copy. */
  readonly offloadOnRelease: boolean;
  /** What an offload of an acquired database waits for, or null for one not acquired. */
  readonly offloadDurability: Durability | null;
  /** Full scans by reason, or null from a daemon that does not count them. */
  readonly fullScans: FullScanCount[] | null;
}

/** The session, its server, and one page of its databases. */
export interface Status {
  readonly session: string;
  readonly server: string;
  /** The daemon's version. */
  readonly daemonVersion: string;
  /** The lease this session holds on the server. */
  readonly leaseId: string;
  readonly leaseExpires: Date | null;
  readonly watch: WatchMethod;
  /** The soft limit on open files the daemon runs with, or null where it has none. */
  readonly openFileLimit: number | null;
  /** Why the client does no work with the server, or null while it is not paused. */
  readonly paused: string | null;
  /** The latest path_unreadable events of backup rules. */
  readonly unreadablePaths: Event[];
  readonly databases: DatabaseStatus[];
  /** Pass it as the next status call's cursor; null on the last page. */
  readonly nextCursor: string | null;
}

/** A version of a database the server can restore. */
export interface RestorableVersion {
  readonly version: number;
  readonly stateDigest: string;
  readonly time: Date;
  /** When the primary bucket got the version, or null while only the server's disk holds it. */
  readonly archived: Date | null;
}

/** What a restore wrote. */
export interface RestoreResult {
  readonly name: string;
  readonly path: string;
  readonly version: number;
  readonly pageCount: number;
  readonly pageSize: number;
  readonly stateDigest: string;
}

/** What a revert made the new head. */
export interface RevertResult {
  readonly database: DatabaseStatus;
  /** The version whose content the new head has. */
  readonly sourceVersion: number;
  /** The new head. */
  readonly version: number;
  readonly stateDigest: string;
}

/** What an acquire did. */
export interface AcquireResult {
  readonly database: DatabaseStatus;
  readonly decision: AcquireDecision;
}

/** What a release did. */
export interface ReleaseResult {
  readonly database: DatabaseStatus;
  readonly checkpointed: boolean;
  readonly vacuumed: boolean;
  /** When the release removed the local file, or null when it left it. */
  readonly offloaded: Date | null;
}

/** Which machine writes a database and how long its lease lasts. */
export interface Writer {
  readonly name: string;
  /** Whether a machine holds an active lock. */
  readonly active: boolean;
  /** Whether this machine holds it. */
  readonly thisMachine: boolean;
  /** The writer's machine label, or null when nobody holds the lock or the writer has none. */
  readonly writerMachineLabel: string | null;
  readonly lockAcquired: Date | null;
  readonly leaseExpires: Date | null;
  /** The lease left, in milliseconds, or null when no lock is held. */
  readonly leaseRemainingMillis: number | null;
  /** Whether the lease ran out, so another machine may take over. */
  readonly lapsed: boolean;
}

/** Whether this machine may take a write now. */
export interface WriterReadiness {
  readonly name: string;
  readonly ready: boolean;
  /** The first check that failed, or null when ready. */
  readonly reason: ReadinessReason | null;
  /** The lease left after the call's round trip, in milliseconds, or null when no lock is held or the daemon did not answer. */
  readonly leaseRemainingMillis: number | null;
  /** Why the answer is unavailable: the timeout, the cancellation, or the daemon's error; null otherwise. */
  readonly error: LitebackupError | null;
}

/** A backup or failover rule on this machine. */
export interface BackupRule {
  readonly id: string;
  readonly path: string;
  readonly exclude: string[];
  /** The remote name of a single file, or empty for a directory or glob. */
  readonly name: string;
  readonly prefix: string;
  readonly watch: WatchMethod;
  readonly maximumLocalDatabases: number;
  readonly offloadDurability: Durability;
  readonly offloadRollbackJournal: boolean;
  readonly failover: boolean;
  /** The rule's backup latency in milliseconds, or null when the server's applies. */
  readonly latencyMillis: number | null;
}

/** What stopping a backup did. */
export interface StopBackupResult {
  /** Whether the daemon still has to release a write lock the backup held. */
  readonly leasePending: boolean;
}

/** A failover as the daemon reports it when it starts. */
export interface FailoverStatus {
  readonly name: string;
  readonly path: string;
  readonly role: Role;
  readonly database: DatabaseStatus;
  readonly writer: Writer;
}

/** Live readonly replicas of the databases under a prefix. */
export interface PrefixReplica {
  readonly id: string;
  readonly prefix: string;
  /** The directory that receives each database at its name relative to the prefix. */
  readonly directory: string;
  readonly writeProtection: WriteProtection;
  readonly databaseCount: number;
}

/** The prefix replicas and every replica on this machine. */
export interface ReplicaList {
  readonly prefixes: PrefixReplica[];
  readonly replicas: DatabaseStatus[];
}

/** One entry of the daemon's event log. */
export interface Event {
  /** The event's ID; one above Number.MAX_SAFE_INTEGER is approximate. */
  readonly id: number;
  readonly time: Date;
  /** The database's name, or null for an event of no database. */
  readonly name: string | null;
  readonly type: EventType;
  readonly message: string;
  /** For role_changed, the new role; null otherwise. */
  readonly role: Role | null;
  /** For denied, the refused file; for path_unreadable, the path a rule could not read; null otherwise. */
  readonly path: string | null;
}

/**
 * One page of the event log as the followers read it: the page and the
 * newest event ID it reached, which for after -1 is the log's end. Its
 * nextCursor is that ID in decimal; logEnd is the same ID.
 * @internal
 */
export interface EventLogPage extends Page<Event> {
  readonly nextCursor: string;
  readonly logEnd: number;
}

/** A database a shutdown could not drain, which keeps its write lock, with the code and message of what stopped it. */
export interface DrainFailure {
  readonly name: string;
  readonly code: ErrorCode;
  readonly message: string;
}

/** What a shutdown drained. An empty failures is the only complete shutdown. */
export interface ShutdownResult {
  readonly releasedCount: number;
  readonly failures: DrainFailure[];
}

/** Counts of all tracked databases by state. */
export interface StatusSummary {
  readonly total: number;
  readonly pendingCount: number;
  readonly syncingCount: number;
  readonly retryingCount: number;
  readonly syncedCount: number;
  readonly waitingCount: number;
  readonly offloadingCount: number;
  readonly offloadedCount: number;
  readonly stoppedCount: number;
  readonly conflictedCount: number;
  readonly errorCount: number;
}

/** The answer of a replica start: a replica or a prefix replica. @internal */
export interface ReplicaStart {
  database: DatabaseStatus | null;
  prefixReplica: PrefixReplica | null;
}

/** A field that decodes as one type. */
type FieldReader<T> = (value: unknown, field: string) => T;

/** The decoding error of a field whose value has the wrong type. */
function wrongType(field: string, expected: string): LitebackupError {
  return new LitebackupError("invalid_response", `the daemon answered ${field} that is not ${expected}`, 200);
}

/** The answer as an object, or invalid_response. */
function object(value: unknown, field: string): Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) throw wrongType(field, "an object");
  return value as Record<string, unknown>;
}

/** Reads field of answer with read; an absent or null field is fallback, which a required field does not have. */
function read<T, Fallback>(answer: Record<string, unknown>, field: string, readValue: FieldReader<T>, fallback: Fallback): T | Fallback {
  const value = answer[field];
  return value === undefined || value === null ? fallback : readValue(value, field);
}

const text: FieldReader<string> = (value, field) => {
  if (typeof value !== "string") throw wrongType(field, "a string");
  return value;
};

const integer: FieldReader<number> = (value, field) => {
  if (typeof value !== "number" || !Number.isFinite(value)) throw wrongType(field, "a number");
  return value;
};

/**
 * An event ID or position. Events are numbers, so one above
 * Number.MAX_SAFE_INTEGER, which JSON.parse has already rounded, is
 * invalid_response, never a rounded ID.
 */
const eventID: FieldReader<number> = (value, field) => {
  if (typeof value !== "number" || !Number.isSafeInteger(value)) throw wrongType(field, "an event ID no larger than Number.MAX_SAFE_INTEGER");
  return value;
};

const flag: FieldReader<boolean> = (value, field) => {
  if (typeof value !== "boolean") throw wrongType(field, "a boolean");
  return value;
};

const time: FieldReader<Date> = (value, field) => {
  const date = new Date(text(value, field));
  if (!Number.isFinite(date.getTime())) throw wrongType(field, "a time");
  return date;
};

/** A reader of a list whose items read with item. */
function list<T>(item: FieldReader<T>): FieldReader<T[]> {
  return (value, field) => {
    if (!Array.isArray(value)) throw wrongType(field, "a list");
    return value.map((element, index) => item(element, `${field}[${index}]`));
  };
}

/** A reader of an object that decode makes a value of. */
function nested<T>(decode: (answer: Record<string, unknown>) => T): FieldReader<T> {
  return (value, field) => decode(object(value, field));
}

/** Decodes a SyncedState. @internal */
export function decodeSyncedState(answer: unknown): SyncedState {
  const fields = object(answer, "synced_server");
  return {
    version: read(fields, "version", integer, 0),
    stateDigest: read(fields, "state_digest", text, ""),
    time: read(fields, "time", time, null),
  };
}

/** Decodes an ArchivedVersion. @internal */
export function decodeArchivedVersion(answer: unknown): ArchivedVersion {
  const fields = object(answer, "synced_bucket");
  return {
    version: read(fields, "version", integer, 0),
    archived: read(fields, "archived", time, null),
  };
}

function decodeFullScanCount(fields: Record<string, unknown>): FullScanCount {
  return {
    reason: read(fields, "reason", text, ""),
    count: read(fields, "count", integer, 0),
    bytes: read(fields, "bytes", integer, 0),
    scanned: read(fields, "scanned", time, new Date(0)),
  };
}

/** Decodes a DatabaseStatus. @internal */
export function decodeDatabaseStatus(answer: unknown): DatabaseStatus {
  const fields = object(answer, "database");
  return {
    name: read(fields, "name", text, ""),
    path: read(fields, "path", text, ""),
    role: read(fields, "role", text, ""),
    state: read(fields, "state", text, ""),
    acquired: read(fields, "acquired", flag, false),
    failover: read(fields, "failover", flag, false),
    backupRuleId: read(fields, "backup_rule_id", text, null),
    localChanged: read(fields, "local_changed", flag, false),
    syncedServer: decodeSyncedState(fields.synced_server ?? {}),
    syncedBucket: decodeArchivedVersion(fields.synced_bucket ?? {}),
    journalMode: read(fields, "journal_mode", text, ""),
    pageCount: read(fields, "page_count", integer, 0),
    syncCount: read(fields, "sync_count", integer, 0),
    hintMisses: read(fields, "hint_misses", integer, 0),
    fullScanReason: read(fields, "full_scan_reason", text, null),
    writerMachineLabel: read(fields, "writer_machine_label", text, null),
    error: read(fields, "error", text, null),
    failed: read(fields, "failed", time, null),
    syncing: read(fields, "syncing", time, null),
    retrying: read(fields, "retrying", time, null),
    synced: read(fields, "synced", time, null),
    pending: read(fields, "pending", time, null),
    released: read(fields, "released", time, null),
    offloaded: read(fields, "offloaded", time, null),
    nextRetry: read(fields, "next_retry", time, null),
    draining: read(fields, "draining", flag, false),
    machineLabel: read(fields, "machine_label", text, null),
    maintenance: read(fields, "maintenance", flag, false),
    offloadOnRelease: read(fields, "offload_on_release", flag, false),
    offloadDurability: read(fields, "offload_durability", text, null),
    fullScans: read(fields, "full_scans", list(nested(decodeFullScanCount)), null),
  };
}

const databaseStatus: FieldReader<DatabaseStatus> = (value) => decodeDatabaseStatus(value);

/** Decodes an Event. @internal */
export function decodeEvent(answer: unknown): Event {
  const fields = object(answer, "event");
  return {
    id: read(fields, "id", eventID, 0),
    time: read(fields, "time", time, new Date(0)),
    name: read(fields, "name", text, null),
    type: read(fields, "type", text, ""),
    message: read(fields, "message", text, ""),
    role: read(fields, "role", text, null),
    path: read(fields, "path", text, null),
  };
}

/** Decodes a Status. @internal */
export function decodeStatus(answer: unknown): Status {
  const fields = object(answer, "status");
  return {
    session: read(fields, "session", text, ""),
    server: read(fields, "server", text, ""),
    daemonVersion: read(fields, "client_version", text, ""),
    leaseId: read(fields, "lease_id", text, ""),
    leaseExpires: read(fields, "lease_expires", time, null),
    watch: read(fields, "watch", text, ""),
    openFileLimit: read(fields, "open_file_limit", integer, null),
    paused: read(fields, "paused", text, null),
    unreadablePaths: read(fields, "unreadable_paths", list((value) => decodeEvent(value)), []),
    databases: read(fields, "databases", list(databaseStatus), []),
    nextCursor: read(fields, "next_cursor", text, null),
  };
}

/** Decodes a page whose items are under itemsField and whose next cursor is next_cursor. @internal */
export function decodePage<T>(answer: unknown, itemsField: string, item: (value: unknown) => T): Page<T> {
  const fields = object(answer, "page");
  return {
    items: read(fields, itemsField, list((value) => item(value)), []),
    nextCursor: read(fields, "next_cursor", text, null),
  };
}

/** Decodes a RestorableVersion. @internal */
export function decodeRestorableVersion(answer: unknown): RestorableVersion {
  const fields = object(answer, "version");
  return {
    version: read(fields, "version", integer, 0),
    stateDigest: read(fields, "state_digest", text, ""),
    time: read(fields, "time", time, new Date(0)),
    archived: read(fields, "archived", time, null),
  };
}

/** Decodes a page of versions, whose next cursor is the daemon's next_cursor. @internal */
export function decodeVersionPage(answer: unknown): Page<RestorableVersion> {
  return decodePage(answer, "versions", (value) => decodeRestorableVersion(value));
}

/** Decodes a RestoreResult. @internal */
export function decodeRestoreResult(answer: unknown): RestoreResult {
  const fields = object(answer, "restore");
  return {
    name: read(fields, "name", text, ""),
    path: read(fields, "path", text, ""),
    version: read(fields, "version", integer, 0),
    pageCount: read(fields, "page_count", integer, 0),
    pageSize: read(fields, "page_size", integer, 0),
    stateDigest: read(fields, "state_digest", text, ""),
  };
}

/** Decodes a RevertResult. @internal */
export function decodeRevertResult(answer: unknown): RevertResult {
  const fields = object(answer, "revert");
  return {
    database: decodeDatabaseStatus(fields.database ?? {}),
    sourceVersion: read(fields, "source_version", integer, 0),
    version: read(fields, "version", integer, 0),
    stateDigest: read(fields, "state_digest", text, ""),
  };
}

/** Decodes an AcquireResult. @internal */
export function decodeAcquireResult(answer: unknown): AcquireResult {
  const fields = object(answer, "acquire");
  return {
    database: decodeDatabaseStatus(fields.database ?? {}),
    decision: read(fields, "decision", text, ""),
  };
}

/** Decodes a ReleaseResult. @internal */
export function decodeReleaseResult(answer: unknown): ReleaseResult {
  const fields = object(answer, "release");
  return {
    database: decodeDatabaseStatus(fields.database ?? {}),
    checkpointed: read(fields, "checkpointed", flag, false),
    vacuumed: read(fields, "vacuumed", flag, false),
    offloaded: read(fields, "offloaded", time, null),
  };
}

/** Decodes a Writer; the empty machine label the daemon sends when nobody holds the lock is null. @internal */
export function decodeWriter(answer: unknown): Writer {
  const fields = object(answer, "writer");
  return {
    name: read(fields, "name", text, ""),
    active: read(fields, "active", flag, false),
    thisMachine: read(fields, "this_machine", flag, false),
    writerMachineLabel: read(fields, "writer_machine_label", text, null) || null,
    lockAcquired: read(fields, "lock_acquired", time, null),
    leaseExpires: read(fields, "lease_expires", time, null),
    leaseRemainingMillis: read(fields, "lease_remaining_millis", integer, null),
    lapsed: read(fields, "lapsed", flag, false),
  };
}

/** Decodes the daemon's WriterReadiness, before the SDK subtracts its round trip. @internal */
export function decodeWriterReadiness(answer: unknown): WriterReadiness {
  const fields = object(answer, "readiness");
  return {
    name: read(fields, "name", text, ""),
    ready: read(fields, "ready", flag, false),
    reason: read(fields, "reason", text, null),
    leaseRemainingMillis: read(fields, "lease_remaining_millis", integer, null),
    error: null,
  };
}

/** Decodes a BackupRule. @internal */
export function decodeBackupRule(answer: unknown): BackupRule {
  const fields = object(answer, "rule");
  return {
    id: read(fields, "id", text, ""),
    path: read(fields, "path", text, ""),
    exclude: read(fields, "exclude", list(text), []),
    name: read(fields, "name", text, ""),
    prefix: read(fields, "name_prefix", text, ""),
    watch: read(fields, "watch", text, ""),
    maximumLocalDatabases: read(fields, "maximum_local_databases", integer, 0),
    offloadDurability: read(fields, "offload_durability", text, "server"),
    offloadRollbackJournal: read(fields, "offload_rollback_journal", flag, false),
    failover: read(fields, "failover", flag, false),
    latencyMillis: read(fields, "latency_millis", integer, null),
  };
}

/** Decodes a StopBackupResult. @internal */
export function decodeStopBackupResult(answer: unknown): StopBackupResult {
  return { leasePending: read(object(answer, "stop"), "lease_pending", flag, false) };
}

/** Decodes a FailoverStatus. @internal */
export function decodeFailoverStatus(answer: unknown): FailoverStatus {
  const fields = object(answer, "failover");
  return {
    name: read(fields, "name", text, ""),
    path: read(fields, "path", text, ""),
    role: read(fields, "role", text, ""),
    database: decodeDatabaseStatus(fields.database ?? {}),
    writer: decodeWriter(fields.writer ?? {}),
  };
}

/** Decodes a PrefixReplica. @internal */
export function decodePrefixReplica(answer: unknown): PrefixReplica {
  const fields = object(answer, "prefix_replica");
  return {
    id: read(fields, "id", text, ""),
    prefix: read(fields, "name_prefix", text, ""),
    directory: read(fields, "directory", text, ""),
    writeProtection: read(fields, "write_protection", text, ""),
    databaseCount: read(fields, "database_count", integer, 0),
  };
}

/** Decodes a replica start's answer. @internal */
export function decodeReplicaStart(answer: unknown): ReplicaStart {
  const fields = object(answer, "replica");
  return {
    database: read(fields, "database", databaseStatus, null),
    prefixReplica: read(fields, "prefix_replica", (value) => decodePrefixReplica(value), null),
  };
}

/** Decodes one page of replicas: the prefix replicas, the replicas, and the next cursor. @internal */
export function decodeReplicaPage(answer: unknown): ReplicaList & { nextCursor: string | null } {
  const fields = object(answer, "replicas");
  return {
    prefixes: read(fields, "prefixes", list((value) => decodePrefixReplica(value)), []),
    replicas: read(fields, "replicas", list(databaseStatus), []),
    nextCursor: read(fields, "next_cursor", text, null),
  };
}

/** Decodes one page of the event log. @internal */
export function decodeEventPage(answer: unknown): EventLogPage {
  const fields = object(answer, "events");
  const items = read(fields, "events", list((value) => decodeEvent(value)), []);
  // The cursor is the position the page read up to, even when it holds no
  // events: after -1, that is the log's end, which a caller reads on from.
  // The spec requires it; read as 0, a missing one would follow the log
  // again from its oldest event.
  const position = fields["next_event_id"];
  if (position === undefined || position === null) {
    throw new LitebackupError("invalid_response", "the daemon answered an event page without next_event_id", 200);
  }
  const logEnd = eventID(position, "next_event_id");
  return { items, nextCursor: String(logEnd), logEnd };
}

/** Decodes a ShutdownResult. @internal */
export function decodeShutdownResult(answer: unknown): ShutdownResult {
  const fields = object(answer, "shutdown");
  return {
    releasedCount: read(fields, "released_count", integer, 0),
    failures: read(
      fields,
      "failures",
      list(
        nested((failure) => ({
          name: read(failure, "name", text, ""),
          code: read(failure, "code", text, ""),
          message: read(failure, "message", text, ""),
        })),
      ),
      [],
    ),
  };
}

/** Decodes a StatusSummary. @internal */
export function decodeStatusSummary(answer: unknown): StatusSummary {
  const fields = object(answer, "summary");
  return {
    total: read(fields, "total", integer, 0),
    pendingCount: read(fields, "pending_count", integer, 0),
    syncingCount: read(fields, "syncing_count", integer, 0),
    retryingCount: read(fields, "retrying_count", integer, 0),
    syncedCount: read(fields, "synced_count", integer, 0),
    waitingCount: read(fields, "waiting_count", integer, 0),
    offloadingCount: read(fields, "offloading_count", integer, 0),
    offloadedCount: read(fields, "offloaded_count", integer, 0),
    stoppedCount: read(fields, "stopped_count", integer, 0),
    conflictedCount: read(fields, "conflicted_count", integer, 0),
    errorCount: read(fields, "error_count", integer, 0),
  };
}
