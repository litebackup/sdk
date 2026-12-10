import { performance } from "node:perf_hooks";
import { setTimeout as delay } from "node:timers/promises";

import { defaultPageLimit, offloadDurabilityChoice, optionalMillis, pageQuery, remoteDurability, wholeListPageLimit, type PageOptions, type SignalOptions } from "./arguments.js";
import type { Backups } from "./backups.js";
import { Durability, ErrorCode, ReadinessReason } from "./closed-sets.js";
import { milliseconds, type Duration } from "./duration.js";
import { LitebackupError, invalidArgument } from "./errors.js";
import type { components } from "./generated/client.js";
import { absolutePath, wireTime, type PathSource } from "./location.js";
import { Pool, type PoolOptions } from "./pool.js";
import {
  decodeAcquireResult,
  decodeDatabaseStatus,
  decodePage,
  decodeReleaseResult,
  decodeRestoreResult,
  decodeRevertResult,
  decodeVersionPage,
  decodeWriter,
  decodeWriterReadiness,
  type AcquireResult,
  type DatabaseStatus,
  type Page,
  type ReleaseResult,
  type RestorableVersion,
  type RestoreResult,
  type RevertResult,
  type Writer,
  type WriterReadiness,
} from "./results.js";
import type { Transport } from "./transport.js";
import { requestUmask } from "./umask.js";

type Schemas = components["schemas"];

/** Options for acquire and tryAcquire. */
export interface AcquireOptions extends SignalOptions {
  /** Local file or file: URL; relative paths resolve against the working directory. Defaults to the path this machine uses, which brings an offloaded database back. */
  path?: PathSource;
  /** Refuse a database neither the server nor this machine has with not_found. Without it the acquire creates it, an empty file at path. */
  requireExisting?: boolean;
  /** Replace a local file that diverged from the server head with the head, discarding its writes the head lacks. Without it such a file is refused with conflict and left untouched. */
  discardLocal?: boolean;
  /** Lets Litebackup remove the released copy once offloadDurability holds it. */
  offloadOnRelease?: boolean;
  /** What an offload of the released copy waits for: server (default) once the server holds its last version, bucket once the bucket holds it too. */
  offloadDurability?: Durability;
  /** Checkpoint on release and VACUUM past the freelist threshold. */
  maintenance?: boolean;
  /** What other machines see as the writer. */
  machineLabel?: string;
  /** Bound on downloading the head. */
  timeout?: Duration;
  /** How long the daemon keeps trying while another machine holds the write lock; unset or 0 fails at once with lock_unavailable. The call may take timeout plus lockTimeout. */
  lockTimeout?: Duration;
  /** The file mode creation mask a file the acquire creates gets: 0666 less it, as a file the caller created would. A copy the head replaces keeps its bits. Defaults to this process's umask. */
  umask?: number;
}

/** Options for sync. */
export interface SyncOptions extends SignalOptions {
  /** server (the default) returns once the server holds the version the sync made; bucket waits until the bucket holds it too. The daemon never sees it. */
  durability?: Durability;
  /** Bound on the whole call: the sync and, with bucket durability, each status read of the wait for the bucket get only the time left. Unset or 0 waits until the server, or with bucket durability the bucket, holds the version. A timeout leaves the version's durability unknown, so retry. */
  timeout?: Duration;
}

/** Options for release. */
export interface ReleaseOptions extends SignalOptions {
  /** server returns once the final sync is acknowledged; bucket waits for the bucket too. */
  durability?: Durability;
  /** Remove the local file once durability holds the released version: the server with server, the bucket with bucket durability. */
  offload?: boolean;
  /** How long to wait for the database to close and for the chosen durability. */
  timeout?: Duration;
}

/** Options for offload. */
export interface OffloadOptions extends SignalOptions {
  /** server (default) removes the file once the server holds its last version; bucket waits for the bucket too. */
  durability?: Durability;
}

/** Options for restore: a version, a time, or neither for the head. */
export interface RestoreOptions extends SignalOptions {
  version?: number;
  /** Restore the newest version at or before this time. */
  time?: Date | string;
  /** The file mode creation mask the new file is created under: it gets 0666 less it, as a file the caller created would. Defaults to this process's umask. */
  umask?: number;
}

/** Options for revert: a version or a time, one of them. */
export interface RevertOptions extends SignalOptions {
  /** The version whose content becomes the new head. */
  version?: number;
  /** Revert to the newest version at or before this time. */
  time?: Date | string;
}

/** Options for versions. */
export interface VersionsOptions extends SignalOptions {
  /** Start after the page that returned this as nextCursor; the oldest version without it. */
  cursor?: string;
  /** Yield at most this many in all; every version when unset. */
  limit?: number;
}

/** Options for writerReady. */
export interface WriterReadyOptions extends SignalOptions {
  /** The lease that must be left, after the call's round trip, for the answer to be ready; 0 or unset means the daemon's default of 5s. */
  minimumLease?: Duration;
  /** Bound on the whole call, connecting included, before it answers unavailable; 0 or unset means 500ms. */
  timeout?: Duration;
}

/** The lease writerReady wants left unless minimumLease says otherwise, the daemon's default. */
const defaultMinimumLeaseMillis = 5_000;
/** How long writerReady waits for the daemon unless timeout says otherwise. */
const defaultReadinessTimeoutMillis = 500;
/** How often a sync with bucket durability asks whether the bucket holds its version yet. */
const bucketDurabilityPollMillis = 1_000;
/** The only codes writerReady throws; every other failure answers unavailable with the error attached. */
const readinessRaisedCodes: ReadonlySet<string> = new Set([ErrorCode.invalidArgument, ErrorCode.notFound, ErrorCode.closed]);

/** A readiness that is not ready for reason, decided without the daemon or because it did not answer. @internal */
export function notReady(name: string, reason: ReadinessReason, error: LitebackupError | null = null): WriterReadiness {
  return { name, ready: false, reason, leaseRemainingMillis: null, error };
}

/** A writerReady call's arguments, checked before anything else: 0 or unset means the default, and a negative duration is invalid_argument. */
interface ReadinessArguments {
  /** The lease that must be left, in milliseconds. */
  minimumLeaseMillis: number;
  /** The bound on the whole call, in milliseconds. */
  timeoutMillis: number;
}

/** Checks writerReady's options. @internal */
export function readinessArguments(options: WriterReadyOptions): ReadinessArguments {
  const minimumLeaseMillis = options.minimumLease === undefined ? 0 : milliseconds(options.minimumLease);
  const timeoutMillis = options.timeout === undefined ? 0 : milliseconds(options.timeout);
  return {
    minimumLeaseMillis: minimumLeaseMillis || defaultMinimumLeaseMillis,
    timeoutMillis: timeoutMillis || defaultReadinessTimeoutMillis,
  };
}

/**
 * Asks the daemon whether this machine may take a write to name now, within
 * the timeout, connecting included, and subtracts the call's round trip
 * from the lease it answers. It never starts the daemon. Only
 * invalid_argument, not_found, and closed throw; every other failure
 * answers unavailable with the error attached.
 * @internal
 */
export async function writerReadiness(transport: Transport, name: string, options: WriterReadyOptions): Promise<WriterReadiness> {
  if (!name) throw invalidArgument("writerReady needs a database name");
  const { minimumLeaseMillis, timeoutMillis } = readinessArguments(options);
  transport.ensureOpen();
  const query = new URLSearchParams({ name });
  if (minimumLeaseMillis !== defaultMinimumLeaseMillis) query.set("minimum_lease_millis", String(minimumLeaseMillis));
  const deadline = AbortSignal.timeout(timeoutMillis);
  const signal = options.signal ? AbortSignal.any([options.signal, deadline]) : deadline;
  const started = performance.now();
  let readiness: WriterReadiness;
  try {
    readiness = decodeWriterReadiness(await transport.call("GET", `/v1/databases/check-writer-readiness?${query}`, undefined, { signal, withoutLaunch: true }));
  } catch (error) {
    let failure = error instanceof LitebackupError ? error : new LitebackupError(ErrorCode.connectionFailed, String(error), 0, { cause: error });
    // Only the SDK's own cancelled, from the deadline's abort, is the timeout; a daemon answer that arrived as the deadline passed stays as it is.
    if (deadline.aborted && !options.signal?.aborted && failure.status === 0 && failure.code === ErrorCode.cancelled) {
      failure = new LitebackupError(ErrorCode.timeout, `the daemon did not answer within ${timeoutMillis} ms`, 0, { cause: failure });
    }
    if (readinessRaisedCodes.has(failure.code)) throw failure;
    return notReady(name, ReadinessReason.unavailable, failure);
  }
  const roundTripMillis = performance.now() - started;
  const leaseRemainingMillis = readiness.leaseRemainingMillis === null ? null : Math.floor(readiness.leaseRemainingMillis - roundTripMillis);
  if (readiness.ready && (leaseRemainingMillis === null || leaseRemainingMillis <= minimumLeaseMillis)) {
    return { ...readiness, ready: false, reason: ReadinessReason.leaseShort, leaseRemainingMillis };
  }
  return { ...readiness, leaseRemainingMillis };
}

/** Databases on this machine and on the server: `litebackup.databases`. */
export class Databases {
  readonly #transport: Transport;
  readonly #backups: Backups;

  /** @internal */
  constructor(transport: Transport, backups: Backups) {
    this.#transport = transport;
    this.#backups = backups;
  }

  /** One database: its role, state, and the versions the server and the bucket hold. */
  async get(name: string, options: SignalOptions = {}): Promise<DatabaseStatus> {
    return decodeDatabaseStatus(await this.#transport.call("GET", `/v1/databases/get?${new URLSearchParams({ name })}`, undefined, options));
  }

  /** Yields every database on this machine in name order, reading a page at a time. */
  async *list(options: SignalOptions = {}): AsyncIterable<DatabaseStatus> {
    let cursor: string | undefined;
    for (;;) {
      const page = await this.page({ cursor, signal: options.signal });
      yield* page.items;
      // A repeated cursor would read the same page forever.
      if (!page.nextCursor || page.nextCursor === cursor) return;
      cursor = page.nextCursor;
    }
  }

  /** One page of databases in name order. */
  async page(options: PageOptions = {}): Promise<Page<DatabaseStatus>> {
    const { cursor, limit = defaultPageLimit, signal } = options;
    const answer = await this.#transport.call("GET", `/v1/databases/list?${pageQuery(cursor, limit)}`, undefined, { signal });
    return decodePage(answer, "databases", decodeDatabaseStatus);
  }

  /**
   * Backs a database up now, whatever its backup latency, and resolves once
   * the server acknowledged a capture taken after the call, or with
   * durability bucket once the bucket holds that version too.
   */
  async sync(name: string, options: SyncOptions = {}): Promise<DatabaseStatus> {
    const durability = remoteDurability(options.durability, "sync durability") ?? Durability.server;
    const timeoutMillis = optionalMillis(options.timeout);
    const deadline = timeoutMillis === undefined ? undefined : AbortSignal.timeout(timeoutMillis);
    const signals = [options.signal, deadline].filter((signal) => signal !== undefined);
    const signal = signals.length > 0 ? AbortSignal.any(signals) : undefined;
    const timedOut = (error: unknown) =>
      new LitebackupError(ErrorCode.timeout, `the sync did not reach ${durability} durability within ${timeoutMillis} ms; the version's durability is unknown, so retry`, 0, { cause: error });
    try {
      const body: Schemas["SyncRequest"] = { name };
      let status = decodeDatabaseStatus(await this.#transport.call("POST", "/v1/databases/sync", body, { signal }));
      if (durability !== Durability.bucket) return status;
      const target = status.syncedServer.version;
      while (status.syncedBucket.version < target) {
        try {
          await delay(bucketDurabilityPollMillis, undefined, { signal: signal ? AbortSignal.any([signal, this.#transport.lifetime.signal]) : this.#transport.lifetime.signal });
        } catch (error) {
          this.#transport.ensureOpen();
          if (deadline?.aborted && !options.signal?.aborted) throw timedOut(error);
          throw new LitebackupError(ErrorCode.cancelled, "the wait for the bucket was cancelled; the version's durability is unknown", 0, { cause: options.signal?.reason });
        }
        status = await this.get(name, { signal });
      }
      return status;
    } catch (error) {
      if (deadline?.aborted && !options.signal?.aborted && error instanceof LitebackupError && error.code === ErrorCode.cancelled) throw timedOut(error);
      throw error;
    }
  }

  /**
   * Takes the write lock on a database and makes the local file the server
   * head, for worker pools that move databases between machines. A database
   * neither the server nor this machine has is created, unless
   * requireExisting is set. Another machine holding the lock is
   * lock_unavailable; tryAcquire answers null instead.
   */
  async acquire(name: string, options: AcquireOptions = {}): Promise<AcquireResult> {
    const body: Schemas["AcquireRequest"] = { name };
    if (options.path) body.path = absolutePath(options.path);
    if (options.maintenance) body.maintenance = true;
    if (options.requireExisting) body.existing = true;
    if (options.discardLocal) body.discard_local = true;
    if (options.offloadOnRelease) body.offload_on_release = true;
    const offloadDurability = offloadDurabilityChoice(options.offloadDurability);
    if (offloadDurability) body.offload_durability = offloadDurability as Schemas["Durability"];
    if (options.machineLabel) body.machine_label = options.machineLabel;
    body.umask = requestUmask(options.umask);
    const timeoutMillis = optionalMillis(options.timeout);
    if (timeoutMillis) body.timeout_millis = timeoutMillis;
    const lockTimeoutMillis = optionalMillis(options.lockTimeout);
    if (lockTimeoutMillis) body.lock_timeout_millis = lockTimeoutMillis;
    // No timeout leaves the call unbounded, as the daemon applies its own.
    const callTimeoutMillis = timeoutMillis ? timeoutMillis + (lockTimeoutMillis ?? 0) : undefined;
    return decodeAcquireResult(await this.#transport.call("POST", "/v1/databases/acquire", body, { signal: options.signal, timeoutMillis: callTimeoutMillis }));
  }

  /** Acquires like acquire, but answers null when another machine holds the write lock; every other error throws. */
  async tryAcquire(name: string, options: AcquireOptions = {}): Promise<AcquireResult | null> {
    try {
      return await this.acquire(name, options);
    } catch (error) {
      if (error instanceof LitebackupError && error.code === ErrorCode.lockUnavailable) return null;
      throw error;
    }
  }

  /** Syncs an acquired database a final time, runs its maintenance, and releases its write lock. Close every connection first, or it fails with still_open. */
  async release(name: string, options: ReleaseOptions = {}): Promise<ReleaseResult> {
    const body: Schemas["ReleaseRequest"] = { name };
    const durability = remoteDurability(options.durability, "release durability");
    if (durability) body.durability = durability as Schemas["Durability"];
    if (options.offload) body.offload = true;
    const timeoutMillis = optionalMillis(options.timeout);
    if (timeoutMillis) body.timeout_millis = timeoutMillis;
    return decodeReleaseResult(await this.#transport.call("POST", "/v1/databases/release", body, { signal: options.signal, timeoutMillis }));
  }

  /** Removes the local file of a released database once the server holds its last version, or the bucket with durability bucket; acquire brings it back. */
  async offload(name: string, options: OffloadOptions = {}): Promise<DatabaseStatus> {
    const body: Schemas["OffloadRequest"] = { name };
    const durability = remoteDurability(options.durability, "offload durability");
    if (durability) body.durability = durability as Schemas["Durability"];
    return decodeDatabaseStatus(await this.#transport.call("POST", "/v1/databases/offload", body, options));
  }

  /** Writes a version of a database to a new file at path and checks it. An existing file is never overwritten (file_exists); the file's directory must exist. */
  async restore(name: string, path: PathSource, options: RestoreOptions = {}): Promise<RestoreResult> {
    if (!path) {
      throw invalidArgument("restore needs a path to write to");
    }
    if (options.version !== undefined && options.time !== undefined) {
      throw invalidArgument("restore takes a version or a time, not both");
    }
    const body: Schemas["RestoreRequest"] = { name, path: absolutePath(path) };
    if (options.version !== undefined) body.version = options.version;
    if (options.time !== undefined) body.time = wireTime(options.time);
    body.umask = requestUmask(options.umask);
    return decodeRestoreResult(await this.#transport.call("POST", "/v1/databases/restore", body, options));
  }

  /**
   * Rolls a database back under its own name: the content of a past version becomes a new head, one past the current head, and every later version stays restorable.
   * The database must be one this machine acquired or backs up, and its file closed (still_open otherwise); a replica or a failover standby is refused (invalid_argument), and a file holding writes the server lacks is refused with conflict and left untouched.
   * The daemon takes the write lock when it does not hold it and gives it back once the new head is synced; when that sync fails for any reason but a lost lock or a refused file, which are final, it keeps the lock and syncs again on its own, so release an acquired database afterwards.
   */
  async revert(name: string, options: RevertOptions = {}): Promise<RevertResult> {
    if ((options.version === undefined) === (options.time === undefined)) {
      throw invalidArgument("revert takes a version or a time, one of them");
    }
    if (options.version !== undefined && (!Number.isInteger(options.version) || options.version < 1)) {
      throw invalidArgument("revert needs a positive whole version");
    }
    const body: Schemas["RevertRequest"] = { name };
    if (options.version !== undefined) body.version = options.version;
    if (options.time !== undefined) body.time = wireTime(options.time);
    return decodeRevertResult(await this.#transport.call("POST", "/v1/databases/revert", body, options));
  }

  /** Yields the versions of a database the server can restore, oldest first, reading a page at a time. */
  async *versions(name: string, options: VersionsOptions = {}): AsyncIterable<RestorableVersion> {
    if (options.limit === 0) return;
    let cursor = options.cursor;
    let yielded = 0;
    for (;;) {
      // A page holds at most wholeListPageLimit versions, whatever the total asked for.
      const limit = options.limit !== undefined ? Math.min(options.limit - yielded, wholeListPageLimit) : undefined;
      const page = await this.versionsPage(name, { cursor, limit, signal: options.signal });
      for (const version of page.items) {
        yield version;
        yielded++;
        if (options.limit !== undefined && yielded >= options.limit) return;
      }
      // A repeated cursor would read the same page forever.
      if (!page.nextCursor || page.nextCursor === cursor || page.items.length === 0) return;
      cursor = page.nextCursor;
    }
  }

  /** One page of the versions of a database the server can restore, oldest first. */
  async versionsPage(name: string, options: PageOptions = {}): Promise<Page<RestorableVersion>> {
    const { cursor, limit, signal } = options;
    const query = new URLSearchParams({ name });
    if (cursor) query.set("cursor", cursor);
    if (limit !== undefined) query.set("limit", String(limit));
    return decodeVersionPage(await this.#transport.call("GET", `/v1/databases/list-versions?${query}`, undefined, { signal }));
  }

  /** Which machine writes a database, when its lease runs out, and whether it ran out. */
  async writer(name: string, options: SignalOptions = {}): Promise<Writer> {
    return decodeWriter(await this.#transport.call("GET", `/v1/databases/get-writer?${new URLSearchParams({ name })}`, undefined, options));
  }

  /**
   * Whether this machine may take a write to the database now: it is the
   * failover origin, holds an active lock with more than minimumLease left after
   * this call's round trip, is not draining, and is synced. The daemon
   * decides, and this call never starts it. Only a bad argument
   * (invalid_argument), an untracked name (not_found), and a closed client
   * (closed) throw. Every other failure, such as a daemon that is not
   * running, does not answer within timeout, or answers with an error, is
   * reason unavailable with the error attached, so a health check never
   * throws for what it should report as 503.
   */
  async writerReady(name: string, options: WriterReadyOptions = {}): Promise<WriterReadiness> {
    return writerReadiness(this.#transport, name, options);
  }

  /**
   * Creates a pool that opens databases with the adapter and keeps them open
   * for calls: use() for a backup rule's databases, lease() for databases
   * that move between machines, holding the write lock between calls.
   * Close the pool when done; it releases every lease.
   */
  pool<DB>(options: PoolOptions<DB>): Pool<DB> {
    this.#transport.ensureOpen();
    return new Pool(this, this.#backups, options);
  }
}
