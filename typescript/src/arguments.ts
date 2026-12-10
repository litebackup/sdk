// Checks and conversions of call arguments, shared by the groups. Each
// refuses a bad argument with invalid_argument before anything is sent.

import { Durability } from "./closed-sets.js";
import { milliseconds, type Duration } from "./duration.js";
import { invalidArgument } from "./errors.js";

/** An abort signal for one call. Aborting stops the local wait only; the daemon may still finish the operation. */
export interface SignalOptions {
  signal?: AbortSignal;
}

/** A cursor and page size for one page of a list. */
export interface PageOptions extends SignalOptions {
  /** Read the page after the one that returned this as nextCursor; the first page without it. */
  cursor?: string;
  /** Return at most this many items, from 1 to 1000; 100 by default. */
  limit?: number;
}

/** The page size of a list read whole. @internal */
export const wholeListPageLimit = 1000;

/** The page size of a page read without a limit. @internal */
export const defaultPageLimit = 100;

/** A duration as whole milliseconds, or undefined when unset or zero, so the daemon's default applies. @internal */
export function optionalMillis(duration: Duration | undefined): number | undefined {
  if (duration === undefined) {
    return undefined;
  }
  return milliseconds(duration) || undefined;
}

/** Refuses a page limit the daemon does not take: a whole number from 1 to 1000. @internal */
export function checkPageLimit(limit: number): void {
  if (!Number.isInteger(limit) || limit < 1 || limit > 1000) {
    throw invalidArgument("the limit must be a whole number from 1 to 1000");
  }
}

/** The query of a list page: its cursor, when there is one, and its limit. @internal */
export function pageQuery(cursor: string | undefined, limit: number): URLSearchParams {
  checkPageLimit(limit);
  const query = new URLSearchParams();
  if (cursor) query.set("cursor", cursor);
  query.set("limit", String(limit));
  return query;
}

/** Refuses a durability other than server or bucket, such as none, where a call takes only those two. @internal */
export function remoteDurability(durability: Durability | undefined, operation: string): Durability | undefined {
  if (durability !== undefined && durability !== Durability.server && durability !== Durability.bucket) {
    throw invalidArgument(`${operation} must be server or bucket`);
  }
  return durability;
}

/** Checks an offload durability; undefined and server, the daemon's default, stay off the wire. @internal */
export function offloadDurabilityChoice(durability: Durability | undefined): Durability | undefined {
  return remoteDurability(durability, "offload durability") === Durability.bucket ? Durability.bucket : undefined;
}

/** Resolves or rejects with the promise, or rejects with the signal's reason once it aborts. @internal */
export async function untilAborted<T>(promise: Promise<T>, signal: AbortSignal): Promise<T> {
  let onAbort: (() => void) | undefined;
  const aborted = new Promise<never>((_resolve, reject) => {
    onAbort = () => reject(signal.reason);
    if (signal.aborted) onAbort();
    else signal.addEventListener("abort", onAbort, { once: true });
  });
  try {
    return await Promise.race([promise, aborted]);
  } finally {
    signal.removeEventListener("abort", onAbort!);
  }
}
