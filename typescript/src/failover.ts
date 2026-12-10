import { performance } from "node:perf_hooks";
import { setTimeout as delay } from "node:timers/promises";

import type { SignalOptions } from "./arguments.js";
import type { Backups } from "./backups.js";
import { ErrorCode, EventType, ReadinessReason, Role, DatabaseState } from "./closed-sets.js";
import { notReady, readinessArguments, writerReadiness, type Databases, type WriterReadyOptions } from "./databases.js";
import { milliseconds, type Duration } from "./duration.js";
import { LitebackupError, invalidArgument } from "./errors.js";
import { eventPage } from "./events.js";
import type { components } from "./generated/client.js";
import { absolutePath, type PathSource } from "./location.js";
import { decodeFailoverStatus, type DatabaseStatus, type Event, type EventLogPage, type FailoverStatus, type Writer, type WriterReadiness } from "./results.js";
import type { Transport } from "./transport.js";

/** Options for failovers.start(). */
export interface FailoverOptions extends SignalOptions {
  /** The database name; defaults to the file name. */
  name?: string;
  /** Bound on the first download of a replica. */
  timeout?: Duration;
  /**
   * Replace a file at the path that differs from the server head with the
   * head, discarding its writes the head lacks; without it such a file is
   * refused with conflict and left untouched.
   */
  discardLocal?: boolean;
  /**
   * Hears the role the start answered once, on the next turn of the event
   * loop, then every change: origin, replica, or unknown while the daemon
   * does not answer or drains. Stopping the failover or closing the client
   * makes the role unknown without calling it.
   */
  onRoleChange?: (role: Role) => void;
  /**
   * Hears the daemon's message when it refused this machine's file and the
   * failover stays conflicted there, leaving the file as it is: a file that
   * differs from the server head when this machine starts as the origin, or
   * one that holds writes the new origin never saw when this machine lost
   * the origin role. The role is then unknown, except for a refusal older
   * than the last role read after the daemon answered again.
   */
  onDenied?: (message: string) => void;
  /**
   * Hears each failed read of the daemon's events or of the role, a
   * LitebackupError, after which following retries. An expired cursor
   * (cursor_expired) is reported too, and following resumes at the log's
   * end after reading the role again. It also hears what onRoleChange or
   * onDenied throws, as thrown, or an async one's rejection: following goes
   * on, and the role stays as the event set it. What onError itself throws
   * is dropped. Check a code with isCode(error, ErrorCode.cursorExpired).
   */
  onError?: (error: unknown) => void;
}

/** Whether an event type sets a failover's role: role_changed, and draining and denied, which make it unknown. */
function changesRole(type: Event["type"]): boolean {
  return type === EventType.roleChanged || type === EventType.draining || type === EventType.denied;
}

/** The role a status read reports: unknown while the daemon drains the origin, as after a draining event, and while the failover's file is refused (conflicted), as after a denied event. */
function statusRole(database: DatabaseStatus): Role {
  return database.draining || database.state === DatabaseState.conflicted ? Role.unknown : database.role;
}

/** The role a failover start reports: unknown when its database status would make a status read report it, as while the daemon still has to confirm the write lock, otherwise the role the start answered. */
function startRole(status: FailoverStatus): Role {
  return statusRole(status.database) === Role.unknown ? Role.unknown : status.role;
}

/**
 * How long a failover's long-poll waits, and the longest it reports a role
 * the daemon has not confirmed: 15 s, the default client heartbeat interval
 * and a quarter of the default 60 s session lease another machine waits out
 * before it takes over. The wait is shorter than the limit, so a daemon that
 * answers confirms the role in time. Tests shorten both.
 * @internal
 */
export const failoverTiming = { eventWaitMillis: 10_000, roleConfirmationLimitMillis: 15_000 };
/** How many events one page reads. */
const eventPageLimit = 1000;

/** The backoff between failed reads, doubling from first to maximum. */
const firstRetryMillis = 250;
const maximumRetryMillis = 10_000;

/** What a failover's follower carries from one read to the next. */
interface FollowProgress {
  /** The newest event ID handed to the failover. */
  cursor: number;
  /** The backoff after the next failed read. */
  retryMillis: number;
  /** When the daemon last confirmed the role, on performance.now()'s monotonic clock: the start, a long-poll, or a role read answered. */
  confirmed: number;
  /** Set when the role is read before the next long-poll: after an expired cursor, and after the role became unknown. */
  roleReadPending: boolean;
  /** Set when the log's end is read before that role read. */
  logEndPending: boolean;
  /** The log's end read before the last role read: role_changed events up to it are older than that read and are skipped. */
  roleReadLogEnd: number;
}

/** What a failover's handle uses of its client. */
interface FailoverClient {
  transport: Transport;
  databases: Databases;
  backups: Backups;
}

let createFailover: (client: FailoverClient, status: FailoverStatus, options: FailoverOptions) => Failover;
let followFailover: (failover: Failover, cursor: number) => void;
let abandonFailover: (failover: Failover) => void;

/**
 * A database run on several identical machines, one writer at a time. Each
 * replica asks for the write lock about once a second, so one takes over once
 * the origin's lease runs out. `role` follows the daemon's role_changed
 * events, and the start's onRoleChange hears each change. While a Failover
 * runs, its long-poll keeps the Node process alive; stop() or the client's
 * close() ends it.
 */
export class Failover {
  /** The database's name. */
  readonly name: string;
  /** The database file on this machine. */
  readonly path: string;
  readonly #client: FailoverClient;
  readonly #options: FailoverOptions;
  readonly #controller = new AbortController();
  readonly #eventWaitMillis = failoverTiming.eventWaitMillis;
  readonly #roleConfirmationLimitMillis = failoverTiming.roleConfirmationLimitMillis;
  #role: Role;
  #stopped = false;

  static {
    createFailover = (client, status, options) => new Failover(client, status, options);
    followFailover = (failover, cursor) => {
      // The client's close() stops the follower.
      failover.#client.transport.followers.add(failover.#stopFollowing);
      void failover.#follow(cursor);
    };
    abandonFailover = (failover) => failover.#stopFollowing();
  }

  private constructor(client: FailoverClient, status: FailoverStatus, options: FailoverOptions) {
    this.#client = client;
    this.#options = options;
    this.name = status.name;
    this.path = status.path;
    this.#role = startRole(status);
  }

  /** This machine's role as this SDK last heard it; unknown while the daemon does not answer and once the failover stopped. */
  get role(): Role {
    return this.#role;
  }

  /** Whether this machine writes the database now; false while the role is unknown. */
  get isOrigin(): boolean {
    return this.#role === Role.origin;
  }

  /** Which machine writes the database, when its lease runs out, and whether it ran out, read now. */
  writer(options: SignalOptions = {}): Promise<Writer> {
    return this.#client.databases.writer(this.name, options);
  }

  /** The database's status, read now. */
  database(options: SignalOptions = {}): Promise<DatabaseStatus> {
    return this.#client.databases.get(this.name, options);
  }

  /**
   * Whether this machine may take a write now, as databases.writerReady()
   * answers it, after checking its arguments and then the role this handle
   * heard: replica answers not_origin, and unknown or a role this SDK does
   * not know answers unknown_role, without asking the daemon.
   */
  async writerReady(options: WriterReadyOptions = {}): Promise<WriterReadiness> {
    readinessArguments(options);
    // A closed client stopped following, so its role says nothing: raise closed, as databases.writerReady does.
    this.#client.transport.ensureOpen();
    if (this.#role === Role.replica) return notReady(this.name, ReadinessReason.notOrigin);
    if (this.#role !== Role.origin) return notReady(this.name, ReadinessReason.unknownRole);
    return writerReadiness(this.#client.transport, this.name, options);
  }

  /**
   * Stops the failover and releases its write lock. The file stays, and the
   * role is unknown from then on. The callbacks hear nothing once stop is
   * called.
   */
  async stop(): Promise<void> {
    this.#stopFollowing();
    await this.#client.backups.stop(this.name);
  }

  /** Stops following events: the callbacks hear nothing more, and nothing follows the role any more, so it is unknown. */
  readonly #stopFollowing = (): void => {
    this.#stopped = true;
    this.#role = Role.unknown;
    this.#controller.abort();
    this.#client.transport.followers.delete(this.#stopFollowing);
  };

  /** Saves a role and tells onRoleChange when it differs; returns whether it changed. */
  #changeRole(role: Role | null): boolean {
    if (!role || role === this.#role || this.#stopped) {
      return false;
    }
    this.#role = role;
    this.#reportRole();
    return true;
  }

  /** Hands the role to onRoleChange. */
  #reportRole(): void {
    const onRoleChange = this.#options.onRoleChange;
    const role = this.#role;
    if (!this.#stopped && onRoleChange) this.#isolateCallback(() => onRoleChange(role));
  }

  /**
   * Applies one event about this failover's database. An event older than the
   * last role read changes no role, because that read holds it; a refusal
   * among them is still reported.
   */
  #applyEvent(event: Event, olderThanRoleRead: boolean): void {
    if (olderThanRoleRead && event.type !== EventType.denied) {
      return;
    }
    if (event.type === EventType.roleChanged) {
      // A role comes only from the event's role field; one without it changes nothing.
      this.#changeRole(event.role);
    } else if (event.type === EventType.draining) {
      // The daemon drains: it stops being the origin before it releases the
      // lock, so the app stops writing while no machine may take over yet.
      this.#changeRole(Role.unknown);
    } else if (event.type === EventType.denied && !this.#stopped) {
      // The daemon refused this machine's file and the failover stays
      // conflicted there: this machine neither writes nor follows the database.
      if (!olderThanRoleRead) this.#changeRole(Role.unknown);
      const onDenied = this.#options.onDenied;
      if (!this.#stopped && onDenied) this.#isolateCallback(() => onDenied(event.message));
    }
  }

  /**
   * Long-polls the daemon's events after cursor until stopped, handing this
   * failover's events to it. It first reports the role the start answered,
   * on the next turn of the event loop.
   *
   * An expired cursor does not end following: it moves to the log's end,
   * then the role is read again before the next long-poll, so a role change
   * in events the daemon pruned is still reported. The cursor is read first
   * and held while the role read is retried, so no event after it is lost.
   *
   * A read the daemon did not answer (connection_failed, timeout,
   * daemon_unsupported: any error with status 0) makes the role unknown at
   * once, and so does no answer within the confirmation limit of the last
   * confirmation, or failed reads the daemon answered for that long. Once
   * the daemon answers again, the follower reads the log's end, then the
   * role, then the log's end again and the events up to it: when one
   * changed the role, the role read may predate it, so it reads the role
   * again. It holds its cursor: refusals meanwhile are still reported, and
   * role changes up to the end it looked at are skipped because the role
   * read holds them. A closed client makes the role unknown without
   * onRoleChange hearing it.
   */
  async #follow(cursor: number): Promise<void> {
    const signal = this.#controller.signal;
    try {
      await delay(0, undefined, { signal });
    } catch {
      return;
    }
    this.#reportRole();
    const progress: FollowProgress = {
      cursor,
      retryMillis: firstRetryMillis,
      confirmed: performance.now(),
      roleReadPending: false,
      logEndPending: false,
      roleReadLogEnd: 0,
    };
    while (!signal.aborted) {
      try {
        await this.#readDaemon(progress);
        progress.retryMillis = firstRetryMillis;
      } catch (error) {
        if (signal.aborted) {
          return;
        }
        const closed = error instanceof LitebackupError && error.code === ErrorCode.closed;
        // An SDK or a daemon too old for the other is not fixed by retrying.
        const ending = closed || (error instanceof LitebackupError && (error.code === ErrorCode.sdkUnsupported || error.code === ErrorCode.daemonUnsupported));
        const unanswered = !(error instanceof LitebackupError) || error.status === 0;
        if (closed) {
          // The client is closing and stops following next: onRoleChange does not hear it.
          this.#role = Role.unknown;
        } else if (ending || unanswered) {
          this.#loseRole(progress);
        }
        this.#reportError(error);
        if (ending) {
          return;
        }
        let waitMillis = progress.retryMillis;
        if (this.#role !== Role.unknown) {
          waitMillis = Math.max(0, Math.ceil(Math.min(waitMillis, progress.confirmed + this.#roleConfirmationLimitMillis - performance.now())));
        }
        try {
          await delay(waitMillis, undefined, { signal });
        } catch {
          return;
        }
        progress.retryMillis = Math.min(progress.retryMillis * 2, maximumRetryMillis);
      }
    }
  }

  /** Reads one page of events, within the follower's deadline. */
  #readEvents(progress: FollowProgress, after: number, wait?: number): Promise<EventLogPage> {
    return this.#deadlineRead(progress, (signal) => eventPage(this.#client.transport, { after, wait, limit: wait === undefined ? undefined : eventPageLimit, signal }));
  }

  /** Makes the follower's next read: the log's end or the role when a role read is pending, otherwise one long-poll. */
  async #readDaemon(progress: FollowProgress): Promise<void> {
    this.#loseUnconfirmedRole(progress);
    if (progress.roleReadPending) {
      if (progress.logEndPending) {
        progress.roleReadLogEnd = (await this.#readEvents(progress, -1)).logEnd;
        progress.logEndPending = false;
      }
      const database = await this.#deadlineRead(progress, (signal) => this.#client.databases.get(this.name, { signal }));
      if (await this.#roleSuperseded(progress)) {
        // The role read may predate a role change the log now holds: read the role again, then look past the new log end.
        return;
      }
      progress.confirmed = performance.now();
      progress.roleReadPending = false;
      if (!this.#controller.signal.aborted) {
        this.#changeRole(statusRole(database));
      }
      return;
    }
    let page: EventLogPage;
    try {
      page = await this.#readEvents(progress, progress.cursor, this.#eventWaitMillis);
    } catch (error) {
      if (this.#controller.signal.aborted || !(error instanceof LitebackupError) || error.code !== ErrorCode.cursorExpired) {
        throw error;
      }
      this.#reportError(error);
      const end = await this.#readEvents(progress, -1);
      progress.cursor = end.logEnd;
      progress.roleReadLogEnd = end.logEnd;
      progress.roleReadPending = true;
      progress.logEndPending = false;
      return;
    }
    progress.confirmed = performance.now();
    let roleEvents = 0;
    for (const event of page.items) {
      progress.cursor = Math.max(progress.cursor, event.id);
      const olderThanRoleRead = changesRole(event.type) && event.id <= progress.roleReadLogEnd;
      if (event.name === this.name && !this.#controller.signal.aborted) {
        this.#applyEvent(event, olderThanRoleRead);
        if (changesRole(event.type) && !olderThanRoleRead) roleEvents++;
      }
    }
    progress.cursor = Math.max(progress.cursor, page.logEnd);
    if (roleEvents === 0 && this.#role === Role.unknown) {
      // A role unknown since a draining event is read again after every
      // long-poll that brought no role change: a drain that failed says
      // nothing more, and its status shows the role once it stopped.
      progress.roleReadPending = true;
      progress.logEndPending = true;
    }
  }

  /**
   * Reads the log's end as of now, then the events from roleReadLogEnd
   * through it, without waiting, and reports whether one changed this
   * database's role, so a role read that raced it is not trusted.
   * roleReadLogEnd moves to that end; events after it came after the role
   * read. When pruning passed roleReadLogEnd, it reports true with
   * logEndPending set, so the follower starts again from a fresh log end.
   */
  async #roleSuperseded(progress: FollowProgress): Promise<boolean> {
    const end = (await this.#readEvents(progress, -1)).logEnd;
    let superseded = false;
    while (progress.roleReadLogEnd < end) {
      let page: EventLogPage;
      try {
        page = await this.#deadlineRead(progress, (signal) => eventPage(this.#client.transport, { after: progress.roleReadLogEnd, limit: eventPageLimit, signal }));
      } catch (error) {
        if (error instanceof LitebackupError && error.code === ErrorCode.cursorExpired) {
          progress.logEndPending = true;
          return true;
        }
        throw error;
      }
      for (const event of page.items) {
        if (event.id > end) break;
        if (event.name === this.name && changesRole(event.type)) {
          superseded = true;
        }
      }
      const last = page.items.at(-1);
      if (!last) break;
      // Never past end: a role change after it came after the role read, and the long-poll applies it.
      progress.roleReadLogEnd = Math.max(progress.roleReadLogEnd, Math.min(last.id, end));
    }
    progress.roleReadLogEnd = Math.max(progress.roleReadLogEnd, end);
    return superseded;
  }

  /**
   * Runs one read with a deadline of the confirmation limit after the last
   * confirmation, or after now once the role is unknown; a read the deadline
   * ended is timeout.
   */
  async #deadlineRead<Answer>(progress: FollowProgress, readOnce: (signal: AbortSignal) => Promise<Answer>): Promise<Answer> {
    const start = this.#role === Role.unknown ? performance.now() : progress.confirmed;
    const deadline = AbortSignal.timeout(Math.max(0, Math.ceil(start + this.#roleConfirmationLimitMillis - performance.now())));
    try {
      return await readOnce(AbortSignal.any([this.#controller.signal, deadline]));
    } catch (error) {
      if (deadline.aborted && !this.#controller.signal.aborted) {
        const message = `the daemon did not answer within ${this.#roleConfirmationLimitMillis} ms, so the failover's role is unknown`;
        throw new LitebackupError(ErrorCode.timeout, message, 0, { cause: error });
      }
      throw error;
    }
  }

  /** Makes the role unknown once the daemon has not confirmed it for the confirmation limit. */
  #loseUnconfirmedRole(progress: FollowProgress): void {
    if (this.#role !== Role.unknown && performance.now() - progress.confirmed >= this.#roleConfirmationLimitMillis) {
      this.#loseRole(progress);
    }
  }

  /** Makes the role unknown and, when that changed it, has the follower read the log's end and the role once the daemon answers again. */
  #loseRole(progress: FollowProgress): void {
    if (this.#changeRole(Role.unknown)) {
      progress.roleReadPending = true;
      progress.logEndPending = true;
    }
  }

  /** Hands a failed read to onError. */
  #reportError(error: unknown): void {
    this.#callOnError(error instanceof LitebackupError ? error : new LitebackupError(ErrorCode.connectionFailed, String(error), 0, { cause: error }));
  }

  /** Runs onRoleChange or onDenied; what it throws, or an async callback's rejection, goes to onError, and following goes on. */
  #isolateCallback(callback: () => unknown): void {
    try {
      const result = callback();
      if (result instanceof Promise) result.catch((error: unknown) => this.#callOnError(error));
    } catch (error) {
      this.#callOnError(error);
    }
  }

  /** Hands an error to onError, dropping what onError itself throws or rejects with, so following goes on. */
  #callOnError(error: unknown): void {
    const onError = this.#options.onError;
    if (this.#stopped || !onError) return;
    try {
      const result: unknown = onError(error);
      // onError has nowhere to report its own failure.
      if (result instanceof Promise) result.catch(() => undefined);
    } catch {
      // As above: dropped.
    }
  }
}

/** Databases run on several machines, one writer at a time: `litebackup.failovers`. */
export class Failovers {
  readonly #client: FailoverClient;

  /** @internal */
  constructor(transport: Transport, databases: Databases, backups: Backups) {
    this.#client = { transport, databases, backups };
  }

  /**
   * Runs a database on several identical machines: the first to take the
   * write lock is the origin, the others keep live readonly replicas at the
   * same path and take over when the origin's lease runs out. Pass the
   * callbacks here: onRoleChange first hears the role the start answered,
   * on the next turn of the event loop.
   */
  async start(path: PathSource, options: FailoverOptions = {}): Promise<Failover> {
    if (!path) {
      throw invalidArgument("failover needs a path");
    }
    const transport = this.#client.transport;
    const body: components["schemas"]["FailoverRequest"] = { path: absolutePath(path) };
    if (options.name) {
      body.name = options.name;
    }
    const timeoutMillis = options.timeout === undefined ? 0 : milliseconds(options.timeout);
    if (timeoutMillis) {
      body.timeout_millis = timeoutMillis;
    }
    if (options.discardLocal) {
      body.discard_local = true;
    }
    transport.ensureOpen();
    // Events after the log's end as of now are this failover's, including
    // those the start request itself records.
    const end = await eventPage(transport, { after: -1, signal: options.signal });
    const status = decodeFailoverStatus(await transport.call("POST", "/v1/failovers/start", body, { signal: options.signal, timeoutMillis }));
    const failover = createFailover(this.#client, status, { ...options });
    if (transport.closed) {
      abandonFailover(failover);
      transport.ensureOpen();
    }
    followFailover(failover, end.logEnd);
    return failover;
  }
}
