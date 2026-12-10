import { untilAborted } from "./arguments.js";
import type { LitebackupOptions } from "./client.js";
import { ErrorCode } from "./closed-sets.js";
import { deadlineGraceMillis } from "./duration.js";
import { LitebackupError, invalidArgument, responseError } from "./errors.js";
import { apiKeyEnvironment, credentialType, launchDaemon } from "./launch.js";
import { sessionSocket } from "./paths.js";
import { socketFetch } from "./socket.js";
import { timeable } from "./timers.js";
import { compareVersions, minimumDaemonVersion, sdkVersion } from "./types.js";

/** Header names of the daemon's version negotiation. */
const sdkVersionHeader = "litebackup-sdk-version";
const daemonVersionHeader = "litebackup-client-version";
const requestIdHeader = "litebackup-request-id";

/** Litebackup 2.0.0, which works with no 1.x peer; a daemon older than it is a 1.x daemon. */
const firstVersion = "2.0.0";

/** How long the connect probe waits for the daemon's answer. */
const probeTimeoutMillis = 30_000;
/** How long a caller waits for the connection, which may include starting the daemon. */
const connectTimeoutMillis = 65_000;

/** Options for one socket call. @internal */
export interface CallOptions {
  signal?: AbortSignal;
  /** The call's server-side timeout in milliseconds; its client-side deadline is this plus a grace period. */
  timeoutMillis?: number;
  /** A client-side deadline in milliseconds for a call without a server-side timeout. */
  deadlineMillis?: number;
  /** Connect without starting the daemon: a daemon that is not running is connection_failed. */
  withoutLaunch?: boolean;
}

/** Whether a daemon that reported version, "" for none, is minimumDaemonVersion or later. */
function supportedDaemon(version: string): boolean {
  return version !== "" && compareVersions(version, minimumDaemonVersion) >= 0;
}

/**
 * The connection to one session's daemon, which the client and its groups
 * share: connecting, starting the daemon, sending calls, and closing.
 * @internal
 */
export class Transport {
  /** The daemon's version, from its last answer. */
  daemonVersion = "";
  /** Set once the client closed; calls then fail with closed. */
  closed = false;
  /** Aborts once the client closes, ending calls and waits. */
  readonly lifetime = new AbortController();
  /** Stops each failover follower; closing the client calls them. */
  readonly followers = new Set<() => void>();
  readonly options: LitebackupOptions;
  #targetEnvironment?: NodeJS.ProcessEnv;
  #connection?: Promise<void>;
  #connected = false;
  #socketPath = "";
  /** The session the drain advice in daemon_unsupported names, once connecting resolved it. */
  #drainSession?: string;

  constructor(options: LitebackupOptions) {
    this.options = { ...options, environment: options.environment && { ...options.environment } };
  }

  /**
   * Connects once, sharing one attempt among concurrent callers, each of
   * which stops waiting when its own signal aborts. withoutLaunch connects
   * only to a daemon that is running: it joins an attempt already under way,
   * and otherwise makes one of its own that starts nothing.
   */
  async connect(signal?: AbortSignal, withoutLaunch = false): Promise<void> {
    this.ensureOpen();
    if (signal?.aborted) {
      throw new LitebackupError(ErrorCode.cancelled, "connecting was cancelled", 0, { cause: signal.reason });
    }
    if (this.#connected) return;
    const markConnected = (attempt: Promise<void>, shared: boolean) =>
      attempt.then(
        () => {
          this.#connected = true;
        },
        (error) => {
          if (shared) this.#connection = undefined;
          if (error instanceof LitebackupError) throw error;
          throw new LitebackupError(ErrorCode.connectionFailed, String(error), 0, { cause: error });
        },
      );
    let connection: Promise<void>;
    if (this.#connection || !withoutLaunch) {
      this.#connection ??= markConnected(this.#open(true), true);
      connection = this.#connection;
    } else {
      connection = markConnected(this.#open(false), false);
    }
    const deadline = AbortSignal.timeout(connectTimeoutMillis);
    const signals = [this.lifetime.signal, deadline];
    if (signal) signals.push(signal);
    try {
      await untilAborted(connection, AbortSignal.any(signals));
    } catch (error) {
      this.ensureOpen();
      if (signal?.aborted) {
        throw new LitebackupError(ErrorCode.cancelled, "connecting was cancelled", 0, { cause: signal.reason });
      }
      if (deadline.aborted) {
        throw new LitebackupError(ErrorCode.timeout, `connecting to the daemon did not finish within ${connectTimeoutMillis} ms`, 0, { cause: error });
      }
      throw error;
    }
    this.ensureOpen();
  }

  /** Throws closed once the client closed. */
  ensureOpen(): void {
    if (this.closed) throw new LitebackupError(ErrorCode.closed, "the client is closed", 0);
  }

  /** The environment the daemon and foreground backups start with, holding the credential, which it checks first. */
  environment(): NodeJS.ProcessEnv {
    const env = this.#targetEnvironment ?? this.options.environment ?? process.env;
    const apiKey = this.options.apiKey ?? env[apiKeyEnvironment];
    credentialType(apiKey);
    this.#targetEnvironment ??= { ...env };
    return { ...this.#targetEnvironment, [apiKeyEnvironment]: apiKey };
  }

  async #open(launch: boolean): Promise<void> {
    // Only a launch hands the daemon the credential, so only a launch checks it.
    const environment = launch ? this.environment() : (this.#targetEnvironment ?? this.options.environment ?? process.env);
    let session = this.options.session;
    if (this.options.socketPath !== undefined) {
      if (!this.options.socketPath) throw invalidArgument("socketPath needs a path");
      this.#socketPath = this.options.socketPath;
    } else {
      const target = sessionSocket(this.options.session, environment);
      this.#socketPath = target.socketPath;
      session = target.session;
      if (launch && this.options.launch !== false) {
        await launchDaemon({ ...target, environment, binaryPath: this.options.binaryPath, signal: this.lifetime.signal });
      }
    }
    this.#drainSession = session;
    await this.#request("GET", "/v1/status/get?limit=1", undefined, { deadlineMillis: probeTimeoutMillis }, true);
  }

  /**
   * The daemon_unsupported error for a daemon that reported version, "" for
   * none. sent says the refused answer was to a call the daemon received,
   * which it may have carried out.
   */
  #daemonUnsupported(version: string, sent: boolean): LitebackupError {
    const reported = version ? `is version ${version}` : "does not report its version";
    const acted = sent ? "The request was sent, and the daemon may have acted on it. " : "";
    // A 1.x daemon cannot be upgraded in place: 2.0.0 reads nothing 1.x wrote.
    const freshInstall =
      version && compareVersions(version, firstVersion) < 0
        ? "Litebackup 2.0.0 does not work with 1.x daemons and does not upgrade data written by 1.x, so start a fresh installation. "
        : "";
    const drain = this.#drainSession ? `litebackup drain --session ${this.#drainSession}` : "litebackup drain";
    return new LitebackupError(
      ErrorCode.daemonUnsupported,
      `the litebackup daemon ${reported}, and this SDK needs ${minimumDaemonVersion} or later. ${acted}${freshInstall}` +
        `Upgrade the server and all clients together. First stop the daemon with \`${drain}\`, ` +
        "or stop the service if `litebackup install service` runs it; " +
        `then install litebackup ${minimumDaemonVersion} on the server and all clients ` +
        "and restart them",
      0,
    );
  }

  /** Connects, sends one call, and returns its decoded JSON answer; throws LitebackupError on failure. */
  async call(method: "GET" | "POST", path: string, body?: unknown, options: CallOptions = {}): Promise<unknown> {
    if (options.signal?.aborted) {
      throw new LitebackupError(ErrorCode.cancelled, "the call was cancelled before it was sent", 0, { cause: options.signal.reason });
    }
    await this.connect(options.signal, options.withoutLaunch);
    return this.#request(method, path, body, options);
  }

  async #request(method: "GET" | "POST", path: string, body: unknown, options: CallOptions, probe = false): Promise<unknown> {
    const signals = [this.lifetime.signal];
    if (options.signal) signals.push(options.signal);
    const deadlineMillis = options.timeoutMillis ? options.timeoutMillis + deadlineGraceMillis : options.deadlineMillis;
    const deadline = timeable(deadlineMillis) ? AbortSignal.timeout(deadlineMillis) : undefined;
    if (deadline) signals.push(deadline);
    const response = await socketFetch({
      socketPath: this.#socketPath,
      method,
      path,
      headers: { [sdkVersionHeader]: `typescript/${sdkVersion}` },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.any(signals),
    }).catch((error: unknown) => {
      this.ensureOpen();
      if (options.signal?.aborted) {
        throw new LitebackupError(ErrorCode.cancelled, "the call was cancelled; the daemon may still finish the operation", 0, { cause: options.signal.reason });
      }
      if (deadline?.aborted) {
        throw new LitebackupError(ErrorCode.timeout, "the daemon did not answer within the call's timeout; it may still finish the operation", 0, { cause: error });
      }
      throw new LitebackupError(ErrorCode.connectionFailed, String(error), 0, { cause: error });
    });
    this.daemonVersion = response.headers[daemonVersionHeader] ?? "";
    // Every answer is checked before it is decoded or reported as a success, so a
    // daemon replaced by an older one after connecting is refused. The request was
    // already sent, so the older daemon may have acted on it.
    if (!supportedDaemon(this.daemonVersion)) throw this.#daemonUnsupported(this.daemonVersion, !probe);
    if (response.status !== 200) {
      throw responseError(response.status, response.body, response.headers[requestIdHeader]);
    }
    try {
      return JSON.parse(response.body) as unknown;
    } catch (error) {
      throw new LitebackupError(ErrorCode.invalidResponse, "the daemon returned invalid JSON", response.status, { cause: error });
    }
  }

  /** Stops the failover followers and ends calls and waits; the daemon keeps running. */
  close(): void {
    this.closed = true;
    for (const stopFollowing of this.followers) {
      stopFollowing();
    }
    this.followers.clear();
    this.lifetime.abort();
  }
}
