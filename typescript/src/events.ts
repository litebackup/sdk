import { setTimeout as delay } from "node:timers/promises";

import { optionalMillis, type SignalOptions } from "./arguments.js";
import { ErrorCode, type EventType } from "./closed-sets.js";
import type { Duration } from "./duration.js";
import { LitebackupError, invalidArgument } from "./errors.js";
import { decodeEventPage, type Event, type EventLogPage, type Page } from "./results.js";
import type { Transport } from "./transport.js";

/** Options for one page of events. */
export interface EventPageOptions extends SignalOptions {
  /** Return events with IDs greater than this one; -1 returns none. Not with cursor, even 0. At most Number.MAX_SAFE_INTEGER. */
  after?: number;
  /** Read on from the page that returned this as nextCursor; opaque. Not with after; "" is no cursor. */
  cursor?: string;
  /** How long to wait for the first new event. */
  wait?: Duration;
  limit?: number;
}

/** Options for events.watch(). */
export interface WatchEventsOptions extends SignalOptions {
  /** Start after this event ID; -1 starts at the end of the log, 0 at the oldest. At most Number.MAX_SAFE_INTEGER. */
  after?: number;
  /** Yield only events of these types; every type when unset. An empty list is invalid_argument. */
  types?: readonly EventType[];
  /** Yield only events of this database. */
  name?: string;
  /** How long each long-poll waits for a new event; defaults to 30s. */
  wait?: Duration;
  /** Called with each failed long-poll before it is retried with backoff. */
  onError?: (error: LitebackupError) => void;
}

/** How long one events long-poll waits unless told otherwise. */
const eventWaitMillis = 30_000;
/** Bounds on the backoff between failed event long-polls. */
const firstRetryMillis = 250;
const maximumRetryMillis = 10_000;
/** Codes that end an event watch instead of being retried. */
const watchEndingCodes: ReadonlySet<string> = new Set([
  ErrorCode.sdkUnsupported,
  ErrorCode.daemonUnsupported,
  ErrorCode.closed,
  ErrorCode.cancelled,
  ErrorCode.invalidArgument,
  ErrorCode.cursorExpired,
]);
/** The largest event position the daemon's signed 64-bit IDs hold, which a cursor may name. */
const largestEventPosition = 9_223_372_036_854_775_807n;

/** The after_event_id a cursor names: its own text, once it is the decimal of a position no larger than the daemon's. */
function cursorPosition(cursor: string): string {
  if (!/^(0|[1-9][0-9]*)$/.test(cursor) || BigInt(cursor) > largestEventPosition) {
    throw invalidArgument("the cursor is not one an event page returned");
  }
  return cursor;
}

/** Reads one page of the event log. @internal */
export async function eventPage(transport: Transport, options: EventPageOptions): Promise<EventLogPage> {
  if (options.after !== undefined && !Number.isSafeInteger(options.after)) {
    throw invalidArgument("after must be an event ID, a whole number no larger than Number.MAX_SAFE_INTEGER");
  }
  const query = new URLSearchParams();
  // A cursor is sent exactly as given, "0" included, never through a
  // number; the wire takes it as after_event_id. "" is no cursor. An after
  // of 0 is the daemon's default and is left out; -1 answers no events
  // and, as next_event_id, where the log ends.
  if (options.cursor) {
    query.set("after_event_id", cursorPosition(options.cursor));
  } else if (options.after) {
    query.set("after_event_id", String(options.after));
  }
  const waitMillis = optionalMillis(options.wait);
  if (waitMillis) query.set("wait_millis", String(waitMillis));
  if (options.limit) query.set("limit", String(options.limit));
  const suffix = query.size > 0 ? `?${query}` : "";
  return decodeEventPage(await transport.call("GET", `/v1/events/list${suffix}`, undefined, { signal: options.signal, timeoutMillis: waitMillis }));
}

/** The daemon's event log: `litebackup.events`. */
export class Events {
  readonly #transport: Transport;

  /** @internal */
  constructor(transport: Transport) {
    this.#transport = transport;
  }

  /**
   * One page of events after an ID or after a cursor, not both, waiting up
   * to wait for the first. Pass the page's nextCursor as cursor to read on:
   * every page has one, the position it read up to, even one without events.
   */
  async page(options: EventPageOptions = {}): Promise<Page<Event>> {
    if (options.after !== undefined && options.cursor) {
      throw invalidArgument("an event page takes after or cursor, not both");
    }
    const { items, nextCursor } = await eventPage(this.#transport, options);
    return { items, nextCursor };
  }

  /**
   * Yields events, oldest first, by long-polling the daemon until the caller
   * stops iterating or the signal aborts, only those of types and name when
   * given; the cursor still moves past the events it skips. A failed
   * long-poll is retried with backoff from the same cursor; sdk_unsupported,
   * daemon_unsupported, closed, cancelled, invalid_argument, and
   * cursor_expired (the cursor is older than the oldest event kept; choose a
   * new one) end the watch by throwing. An empty types is invalid_argument
   * before anything is sent.
   */
  async *watch(options: WatchEventsOptions = {}): AsyncIterable<Event> {
    const transport = this.#transport;
    if (options.types !== undefined && options.types.length === 0) {
      throw invalidArgument("types needs at least one event type; leave it out for every type");
    }
    if (options.after !== undefined && !Number.isSafeInteger(options.after)) {
      throw invalidArgument("after must be an event ID, a whole number no larger than Number.MAX_SAFE_INTEGER");
    }
    const types = options.types === undefined ? undefined : new Set<string>(options.types);
    let after = options.after ?? 0;
    const wait = optionalMillis(options.wait) ?? eventWaitMillis;
    let retry = firstRetryMillis;
    for (;;) {
      let page: EventLogPage;
      try {
        page = await eventPage(transport, { after, wait, signal: options.signal });
      } catch (error) {
        const failure = error instanceof LitebackupError ? error : new LitebackupError(ErrorCode.connectionFailed, String(error), 0, { cause: error });
        if (options.signal?.aborted || watchEndingCodes.has(failure.code)) {
          throw failure;
        }
        options.onError?.(failure);
        try {
          await delay(retry, undefined, { signal: options.signal ? AbortSignal.any([options.signal, transport.lifetime.signal]) : transport.lifetime.signal });
        } catch {
          transport.ensureOpen();
          throw new LitebackupError(ErrorCode.cancelled, "the watch was cancelled", 0, { cause: options.signal?.reason });
        }
        retry = Math.min(retry * 2, maximumRetryMillis);
        continue;
      }
      retry = firstRetryMillis;
      // next_event_id is at least every ID the page holds.
      after = Math.max(after, page.logEnd, ...page.items.map((event) => event.id));
      for (const event of page.items) {
        if (types && !types.has(event.type)) continue;
        if (options.name !== undefined && event.name !== options.name) continue;
        yield event;
      }
    }
  }
}
