import { optionalMillis, pageQuery, wholeListPageLimit, type SignalOptions } from "./arguments.js";
import type { WriteProtection } from "./closed-sets.js";
import { ErrorCode } from "./closed-sets.js";
import type { Duration } from "./duration.js";
import { LitebackupError, invalidArgument } from "./errors.js";
import type { components } from "./generated/client.js";
import { absolutePath, type PathSource } from "./location.js";
import { decodeReplicaPage, decodeReplicaStart, type DatabaseStatus, type PrefixReplica, type ReplicaList } from "./results.js";
import type { Transport } from "./transport.js";

type Schemas = components["schemas"];

/** Options for replicas.start(). */
export interface StartReplicaOptions extends SignalOptions {
  /** lock (default) makes app writes fail with SQLITE_BUSY; detect rebases after a local write; none trusts apps to open with mode=ro. */
  writeProtection?: WriteProtection;
  /** Bound on downloading the first version. */
  timeout?: Duration;
}

/** Options for replicas.startPrefix(); registration does not wait for downloads. */
export interface StartPrefixReplicaOptions extends SignalOptions {
  /** lock (default) makes app writes fail with SQLITE_BUSY; detect rebases after a local write; none trusts apps to open with mode=ro. */
  writeProtection?: WriteProtection;
}

/** Live readonly replicas kept on this machine: `litebackup.replicas`. */
export class Replicas {
  readonly #transport: Transport;

  /** @internal */
  constructor(transport: Transport) {
    this.#transport = transport;
  }

  /**
   * Keeps a live readonly replica of a database and resolves once its first
   * version is local. path is the replica file or file: URL, relative paths
   * resolving against the working directory; the path this machine uses when
   * it is omitted.
   */
  async start(name: string, path?: PathSource, options: StartReplicaOptions = {}): Promise<DatabaseStatus> {
    const body: Schemas["ReplicaRequest"] = { name };
    if (path) body.path = absolutePath(path);
    if (options.writeProtection) body.write_protection = options.writeProtection as Schemas["ReplicaRequest"]["write_protection"];
    const timeoutMillis = optionalMillis(options.timeout);
    if (timeoutMillis) body.timeout_millis = timeoutMillis;
    const started = decodeReplicaStart(await this.#transport.call("POST", "/v1/replicas/start", body, { signal: options.signal, timeoutMillis }));
    if (!started.database) {
      throw new LitebackupError(ErrorCode.invalidResponse, "the daemon did not return the replica", 200);
    }
    return started.database;
  }

  /**
   * Registers live readonly replicas of the current and future databases
   * under a prefix, each at its name relative to the prefix in directory. An
   * empty prefix follows all databases.
   */
  async startPrefix(prefix: string, directory: PathSource, options: StartPrefixReplicaOptions = {}): Promise<PrefixReplica> {
    if (!directory) {
      throw invalidArgument("replicating a prefix needs a directory");
    }
    const body: Schemas["ReplicaRequest"] = { name_prefix: prefix, directory: absolutePath(directory) };
    if (options.writeProtection) body.write_protection = options.writeProtection as Schemas["ReplicaRequest"]["write_protection"];
    const started = decodeReplicaStart(await this.#transport.call("POST", "/v1/replicas/start", body, options));
    if (!started.prefixReplica) {
      throw new LitebackupError(ErrorCode.invalidResponse, "the daemon did not return the prefix replica", 200);
    }
    return started.prefixReplica;
  }

  /** Lists the prefix replicas and every replica on this machine, reading every page. */
  async list(options: SignalOptions = {}): Promise<ReplicaList> {
    const prefixes: PrefixReplica[] = [];
    const replicas: DatabaseStatus[] = [];
    let cursor: string | undefined;
    for (;;) {
      const page = decodeReplicaPage(await this.#transport.call("GET", `/v1/replicas/list?${pageQuery(cursor, wholeListPageLimit)}`, undefined, options));
      prefixes.push(...page.prefixes);
      replicas.push(...page.replicas);
      // A repeated cursor would read the same page forever.
      if (!page.nextCursor || page.nextCursor === cursor) return { prefixes, replicas };
      cursor = page.nextCursor;
    }
  }

  /** Stops the replica of a database; its file stays. */
  async stop(name: string, options: SignalOptions = {}): Promise<void> {
    await this.#transport.call("POST", "/v1/replicas/stop", { name }, options);
  }

  /** Stops the prefix replica of prefix in directory and the replicas it started; their files stay. */
  async stopPrefix(prefix: string, directory: PathSource, options: SignalOptions = {}): Promise<void> {
    if (!directory) {
      throw invalidArgument("stopping a prefix replica needs a directory");
    }
    await this.#transport.call("POST", "/v1/replicas/stop", { name_prefix: prefix, directory: absolutePath(directory) }, options);
  }
}
