import { defaultPageLimit, optionalMillis, pageQuery, type SignalOptions } from "./arguments.js";
import { Durability } from "./closed-sets.js";
import type { Duration } from "./duration.js";
import { invalidArgument } from "./errors.js";
import type { components } from "./generated/client.js";
import { decodeShutdownResult, decodeStatus, decodeStatusSummary, type ShutdownResult, type Status, type StatusSummary } from "./results.js";
import type { Transport } from "./transport.js";

type Schemas = components["schemas"];

/** A cursor and page size for session.status(). */
export interface SessionStatusOptions extends SignalOptions {
  /** Read the databases after the page that returned this as nextCursor; the first page without it. */
  cursor?: string;
  /** Return at most this many databases, from 1 to 1000; 100 by default. */
  limit?: number;
}

/** Options for shutdown. */
export interface ShutdownOptions extends SignalOptions {
  /** What each database's final sync waits for: server (the default), bucket, or none. */
  durability?: Durability;
  /** Bound on the whole drain. */
  timeout?: Duration;
}

/** The session and its daemon: `litebackup.session`. */
export class Session {
  readonly #transport: Transport;

  /** @internal */
  constructor(transport: Transport) {
    this.#transport = transport;
  }

  /** The session, its server, and one page of databases. */
  async status(options: SessionStatusOptions = {}): Promise<Status> {
    const { cursor, limit = defaultPageLimit, signal } = options;
    return decodeStatus(await this.#transport.call("GET", `/v1/status/get?${pageQuery(cursor, limit)}`, undefined, { signal }));
  }

  /** Counts of all tracked databases by state. */
  async summary(options: SignalOptions = {}): Promise<StatusSummary> {
    return decodeStatusSummary(await this.#transport.call("GET", "/v1/status/get-summary", undefined, options));
  }

  /**
   * Syncs every database a final time, releases every write lock, ends the
   * session, and stops the daemon. A backup another machine writes holds no
   * lock and stays waiting. Each database it could not sync or release is in
   * failures, with its code, and holds any write lock it has; the session
   * and the daemon then stay. An empty failures is the only complete
   * shutdown. Closing the client never does this.
   */
  async shutdown(options: ShutdownOptions = {}): Promise<ShutdownResult> {
    const body: Schemas["ShutdownRequest"] = {};
    if (options.durability !== undefined) {
      if (options.durability !== Durability.none && options.durability !== Durability.server && options.durability !== Durability.bucket) {
        throw invalidArgument("shutdown durability must be none, server, or bucket");
      }
      body.durability = options.durability as Schemas["ShutdownRequest"]["durability"];
    }
    const timeoutMillis = optionalMillis(options.timeout);
    if (timeoutMillis) body.timeout_millis = timeoutMillis;
    return decodeShutdownResult(await this.#transport.call("POST", "/v1/sessions/shutdown", body, { signal: options.signal, timeoutMillis }));
  }
}
