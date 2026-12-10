import { ErrorCode, type Durability, type LeaseCleanupStep } from "./closed-sets.js";
import { decodeBackupRule, type BackupRule } from "./results.js";

/** Options for a LitebackupError beyond its code, message, and status. */
export interface LitebackupErrorOptions {
  /** The underlying error. */
  cause?: unknown;
  /** The ID of the failed request, to quote when reporting a problem. */
  requestId?: string | null;
  /** The request field at fault, when one is. */
  field?: string | null;
  /**
   * The answer's fields besides code, message, request_id, and field whose
   * values are not null, under their wire names.
   * @internal
   */
  attributes?: Record<string, unknown>;
  /**
   * What a lease_cleanup_failed error is about.
   * @internal
   */
  leaseCleanup?: LeaseCleanup;
}

/**
 * A pool's failed cleanup of a database, from a lease_cleanup_failed error's
 * leaseCleanup. step close means closing the handle failed, so the database
 * was not released: it stays acquired by this machine with its file as it
 * is; close every connection, then call pool.release() again. step release
 * means the release itself failed, as with still_open or an unreachable
 * server; the file is intact, so call pool.release() again before another
 * machine needs the database.
 */
export interface LeaseCleanup {
  /** The step that failed. */
  readonly step: LeaseCleanupStep;
  /** The database's name. */
  readonly name: string;
  /** Its local file. */
  readonly path: string;
  /** For step close, whether the database stays acquired by this machine; null for step release. */
  readonly acquired: boolean | null;
  /** For step release, the durability the release waited for; null for step close. */
  readonly durability: Durability | null;
}

let readAttributes: (error: LitebackupError) => Record<string, unknown>;

/** Every failure the SDK throws: the daemon's answer, or an error the SDK raised itself with status 0. */
export class LitebackupError extends Error {
  /** The daemon's code verbatim, including codes this SDK does not know, or one the SDK raised itself; see ErrorCode. */
  readonly code: ErrorCode;
  /** The HTTP status of the answer, or 0 for errors the SDK raised itself. */
  readonly status: number;
  /** The ID of the failed request: the answer's request_id, else the Litebackup-Request-ID header, else null. Quote it when reporting a problem. */
  readonly requestId: string | null;
  /** The request field at fault, or null when the answer names none. */
  readonly field: string | null;
  readonly #attributes: Record<string, unknown>;
  readonly #leaseCleanup: LeaseCleanup | null;

  static {
    readAttributes = (error) => error.#attributes;
  }

  constructor(code: ErrorCode, message: string, status: number, options: LitebackupErrorOptions = {}) {
    super(`${code}: ${message}`, options.cause === undefined ? undefined : { cause: options.cause });
    this.name = "LitebackupError";
    this.code = code;
    this.status = status;
    this.requestId = options.requestId ?? null;
    this.field = options.field ?? null;
    this.#attributes = options.attributes ?? {};
    this.#leaseCleanup = options.leaseCleanup ?? null;
  }

  /** On lease_cleanup_failed, which database a pool could not close or release and at which step; null on every other error. */
  get leaseCleanup(): LeaseCleanup | null {
    return this.#leaseCleanup;
  }

  /** The saved backup rule a rule_exists answer carries, or null for any other error. */
  get rule(): BackupRule | null {
    const rule = this.#attributes.rule;
    if (this.code !== ErrorCode.ruleExists || rule === null || typeof rule !== "object") return null;
    try {
      return decodeBackupRule(rule);
    } catch {
      return null;
    }
  }
}

/**
 * Whether error is a LitebackupError with this code. It compares the code
 * as sent, so a code this SDK does not know matches by its string. In a
 * catch block it narrows the error:
 *
 *   if (!isCode(error, ErrorCode.stillOpen)) throw error;
 *   console.error(error.message);
 */
export function isCode(error: unknown, code: ErrorCode): error is LitebackupError {
  return error instanceof LitebackupError && error.code === code;
}

/** The fields of an error answer besides code, message, request_id, and field, under their wire names. @internal */
export function errorAttributes(error: LitebackupError): Record<string, unknown> {
  return readAttributes(error);
}

/** An invalid_argument error the SDK raises itself, before anything is sent. @internal */
export function invalidArgument(message: string): LitebackupError {
  return new LitebackupError(ErrorCode.invalidArgument, message, 0);
}

/** Decodes a non-200 answer: a JSON object's code, message, request_id, field, and other fields, or http_<status> with the body's text. headerRequestId is the Litebackup-Request-ID header, used when the body has no request_id. @internal */
export function responseError(status: number, body: string, headerRequestId?: string): LitebackupError {
  const requestId = headerRequestId || null;
  const fallback = new LitebackupError(`http_${status}`, body.trim(), status, { requestId });
  let decoded: unknown;
  try {
    decoded = JSON.parse(body);
  } catch {
    return fallback;
  }
  if (decoded === null || typeof decoded !== "object" || Array.isArray(decoded)) {
    return fallback;
  }
  const { code, message, request_id: bodyRequestId, field, ...attributes } = decoded as Record<string, unknown>;
  const options = {
    requestId: typeof bodyRequestId === "string" && bodyRequestId ? bodyRequestId : requestId,
    field: typeof field === "string" ? field : null,
  };
  if (typeof code !== "string" || !code) {
    return typeof message === "string" ? new LitebackupError(`http_${status}`, message, status, options) : new LitebackupError(`http_${status}`, body.trim(), status, options);
  }
  const present = Object.fromEntries(Object.entries(attributes).filter(([, value]) => value !== null));
  return new LitebackupError(code, typeof message === "string" ? message : "", status, { ...options, attributes: present });
}
