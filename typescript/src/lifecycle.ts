import type { SignalOptions } from "./arguments.js";
import type { Litebackup } from "./client.js";
import { ErrorCode } from "./closed-sets.js";
import type { PathSource } from "./location.js";
import { LitebackupError } from "./errors.js";
import type { AcquireResult, ShutdownResult } from "./results.js";

/** How long an acquire at startup waits for the lease of a predecessor that stopped without a drain. */
const startLockTimeout = "5m";

/** The signals the drain listener listens for. */
const drainSignals = ["SIGTERM", "SIGINT"] as const;

/** The signal listeners of every Lifecycle, so each can tell them from the app's own. */
const lifecycleListeners = new Set<(signal: NodeJS.Signals) => void>();

/** A database an app acquires at startup. */
export interface LifecycleDatabase {
  /** The database's name on the server. */
  name: string;
  /** Local file or file: URL; relative paths resolve against the working directory. */
  path: PathSource;
}

/** Options for a Lifecycle. */
export interface LifecycleOptions {
  /**
   * Databases start() acquires, in order, each with a lock timeout of five
   * minutes and otherwise the acquire defaults: a database neither the
   * server nor this machine has is created, an empty file at its path.
   */
  acquire?: readonly LifecycleDatabase[];
  /**
   * Make shutdown() drain the session: sync every database it holds,
   * release its write locks, and stop its daemon, which other processes
   * may share. Also handles SIGTERM and SIGINT; see Lifecycle.
   * Defaults to false.
   */
  drainOnShutdown?: boolean;
  /** Stops serving and closes the app's databases; shutdown() runs it before the drain. */
  close?: () => unknown;
}

/**
 * Acquires an app's databases at startup and drains its session at shutdown.
 * Call start() before the app opens a database, and shutdown() after it
 * stops serving and closes its databases.
 *
 * With drainOnShutdown, a start() that acquired every database also listens
 * for SIGTERM and SIGINT; a signal before then ends the process as Node does
 * by default. When a signal arrives and the app has no listener of its own
 * (other Lifecycles' listeners do not count), the listener calls shutdown()
 * (close, then the drain), writes a failure to stderr, and, once no other
 * Lifecycle is still shutting down, ends the process with that signal, as
 * Node does without a listener. When the app has a listener of its own,
 * the listener does nothing: the app's listener stops serving, closes its
 * databases, awaits shutdown(), and exits. A second signal during the drain
 * ends the process at once. shutdown() removes the listeners once it
 * finishes.
 */
export class Lifecycle {
  readonly #client: Litebackup;
  readonly #acquire: readonly LifecycleDatabase[];
  readonly #drain: boolean;
  readonly #close: (() => unknown) | undefined;
  #shutdown: Promise<void> | undefined;
  #listening = false;
  #signalled = false;

  constructor(client: Litebackup, options: LifecycleOptions = {}) {
    this.#client = client;
    this.#acquire = (options.acquire ?? []).map(({ name, path }) => ({ name, path }));
    this.#drain = options.drainOnShutdown === true;
    this.#close = options.close;
  }

  /**
   * Acquires each database in order. A refused acquire rejects with the
   * daemon's error, and a database a backup rule on this machine tracks,
   * which the acquire answers without the write lock, with
   * invalid_argument; the databases acquired before it stay acquired for
   * the drain. With drainOnShutdown, listens for SIGTERM and SIGINT once
   * every database is acquired.
   */
  async start(options: SignalOptions = {}): Promise<AcquireResult[]> {
    const results: AcquireResult[] = [];
    for (const database of this.#acquire) {
      const result = await this.#client.databases.acquire(database.name, { path: database.path, lockTimeout: startLockTimeout, signal: options.signal });
      if (!result.database.acquired) {
        throw new LitebackupError(
          ErrorCode.invalidArgument,
          `${database.name} is a backup rule's database on this machine, which keeps its write lock; remove it from acquire or stop its backup`,
          0,
        );
      }
      results.push(result);
    }
    if (this.#drain && !this.#shutdown) this.#listen();
    return results;
  }

  /**
   * Runs close, then, with drainOnShutdown, drains the session with
   * session.shutdown()'s defaults. A drain that names failures rejects with
   * unavailable: drain incomplete: <name>: <code>: <message>; ... Later
   * calls return the first call's promise.
   */
  shutdown(): Promise<void> {
    this.#shutdown ??= this.#closeAndDrain().finally(() => this.#unlisten());
    return this.#shutdown;
  }

  async #closeAndDrain(): Promise<void> {
    await this.#close?.();
    if (!this.#drain) return;
    drainResult(await this.#client.session.shutdown());
  }

  readonly #onSignal = (signal: NodeJS.Signals): void => {
    if (process.listeners(signal).some((listener) => !lifecycleListeners.has(listener as (signal: NodeJS.Signals) => void))) return; // The app's own listener shuts down.
    if (this.#signalled) {
      // A second signal: end the process now.
      this.#unlisten();
      raiseSignalAgain(signal);
      return;
    }
    this.#signalled = true;
    void this.shutdown()
      .catch((error: unknown) => console.error(error))
      .finally(() => {
        this.#unlisten();
        raiseSignalAgain(signal);
      });
  };

  #listen(): void {
    if (this.#listening) return;
    this.#listening = true;
    lifecycleListeners.add(this.#onSignal);
    for (const signal of drainSignals) process.on(signal, this.#onSignal);
  }

  #unlisten(): void {
    if (!this.#listening) return;
    this.#listening = false;
    for (const signal of drainSignals) process.off(signal, this.#onSignal);
    lifecycleListeners.delete(this.#onSignal);
  }
}

/** Raises the signal again, with Node's default action, once no other Lifecycle still listens for it; the last one to finish its shutdown ends the process. */
function raiseSignalAgain(signal: NodeJS.Signals): void {
  if (process.listeners(signal).some((listener) => lifecycleListeners.has(listener as (signal: NodeJS.Signals) => void))) return;
  process.kill(process.pid, signal);
}

/** Throws unavailable for a drain that named failures, as litebackup drain reports them. */
function drainResult(result: ShutdownResult): void {
  if (result.failures.length === 0) return;
  const failures = result.failures.map((failure) => `${failure.name}: ${failure.code}: ${failure.message}`);
  throw new LitebackupError(ErrorCode.unavailable, `drain incomplete: ${failures.join("; ")}`, 0);
}
