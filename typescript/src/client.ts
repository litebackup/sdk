import type { SignalOptions } from "./arguments.js";
import { Backups } from "./backups.js";
import { Databases } from "./databases.js";
import { Events } from "./events.js";
import { Failovers } from "./failover.js";
import { Replicas } from "./replicas.js";
import { Session } from "./session.js";
import { Transport } from "./transport.js";

/** Options for connecting to a Litebackup session. */
export interface LitebackupOptions {
  /**
   * The credential the daemon uses when it starts: an API key, or a join
   * token it exchanges once for a key of this machine, then @ and the
   * server's address; defaults to LITEBACKUP_API_KEY. The daemon holds the
   * key it saved unless this holds a different credential, which the launch
   * refuses with ErrorCode.drainRequired while the client holds write locks;
   * a daemon already running holds its key until it restarts. Foreground
   * backups use it too.
   */
  apiKey?: string;
  /** Session name; defaults to LITEBACKUP_SESSION, then "default". */
  session?: string;
  /** Environment for resolving paths and starting the daemon; defaults to process.env. */
  environment?: NodeJS.ProcessEnv;
  /** Start the session daemon when it is not running; defaults to true. */
  launch?: boolean;
  /** Connect to this socket and never start a daemon. */
  socketPath?: string;
  /**
   * The litebackup binary that starts the daemon and runs foreground
   * backups. Unset, the SDK uses LITEBACKUP_PATH, then the binary of this
   * platform's npm package, then litebackup on PATH, then
   * ~/.local/bin/litebackup.
   */
  binaryPath?: string;
}

/**
 * Talks to the Litebackup daemon of one session over its unix socket:
 *
 *   const litebackup = new Litebackup();
 *   await litebackup.databases.get("main.sqlite");
 *
 * Each group holds the calls of one part of the daemon.
 */
export class Litebackup {
  readonly #transport: Transport;
  /** Continuous backup rules and one-shot backup jobs. */
  readonly backups: Backups;
  /** Databases on this machine and on the server. */
  readonly databases: Databases;
  /** Databases run on several machines, one writer at a time. */
  readonly failovers: Failovers;
  /** Readonly copies kept on this machine. */
  readonly replicas: Replicas;
  /** The daemon's event log. */
  readonly events: Events;
  /** The session and its daemon. */
  readonly session: Session;

  constructor(options: LitebackupOptions = {}) {
    this.#transport = new Transport(options);
    this.backups = new Backups(this.#transport);
    this.databases = new Databases(this.#transport, this.backups);
    this.failovers = new Failovers(this.#transport, this.databases, this.backups);
    this.replicas = new Replicas(this.#transport);
    this.events = new Events(this.#transport);
    this.session = new Session(this.#transport);
  }

  /** The version of the daemon this client last heard from; empty before the first answer. */
  get daemonVersion(): string {
    return this.#transport.daemonVersion;
  }

  /**
   * Connects to the session, starting its daemon like the CLI does. Calls
   * connect on first use, so calling it is optional. Fails with
   * daemon_unsupported when the daemon is older than minimumDaemonVersion.
   * Concurrent callers share one connection attempt; each stops waiting when
   * its own signal aborts.
   */
  async connect(options: SignalOptions = {}): Promise<void> {
    await this.#transport.connect(options.signal);
  }

  /**
   * Stops following failovers and watching events, and ends calls still
   * waiting. The daemon runs on, and so do its failovers and acquired
   * databases. Calls after close fail with closed.
   */
  close(): void {
    this.#transport.close();
  }
}
