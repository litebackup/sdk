import { defaultPageLimit, offloadDurabilityChoice, pageQuery, remoteDurability, wholeListPageLimit, type PageOptions, type SignalOptions } from "./arguments.js";
import type { Durability, WatchMethod } from "./closed-sets.js";
import { ErrorCode } from "./closed-sets.js";
import { milliseconds, type Duration } from "./duration.js";
import { LitebackupError, invalidArgument } from "./errors.js";
import { foregroundBackup, sourcePath, type BackupOnceOptions, type BackupSource } from "./foreground-backup.js";
import type { components } from "./generated/client.js";
import { decodeBackupRule, decodePage, decodeStopBackupResult, type BackupRule, type Page, type StopBackupResult } from "./results.js";
import type { Transport } from "./transport.js";

/** Options for backups.start(). */
export interface StartBackupOptions extends SignalOptions {
  /** The remote name of a single file; defaults to its file name. */
  name?: string;
  /** A name prefix such as tenants/ for a directory or glob; names are the prefix plus the relative path. */
  prefix?: string;
  /** Skip files and directories matching any of these source-relative or absolute patterns. */
  exclude?: readonly string[];
  /** How the rule learns about changes; the daemon's setting when unset. */
  watch?: WatchMethod;
  /** When positive, offload the least recently changed idle databases past this count once offloadDurability holds them. */
  maximumLocalDatabases?: number;
  /** What maximumLocalDatabases waits for: server (default) once the server holds a copy's last version, bucket once the bucket holds it too. */
  offloadDurability?: Durability;
  /** Lets maximumLocalDatabases offload rollback-journal databases too. Set it only when nothing keeps them open while idle: no lock shows an idle rollback-journal connection. WAL databases are offloaded either way. */
  offloadRollbackJournal?: boolean;
  /**
   * How long a change may wait before the daemon sends it to the server, up
   * to 24h. The daemon sends at most one version per database per latency
   * period. Unset or 0 uses the server's backup latency.
   */
  latency?: Duration;
}

/** The longest backup latency a rule may set: a day. */
const maximumLatencyMillis = 86_400_000;

type Schemas = components["schemas"];

/** Continuous backup rules and one-shot backup jobs: `litebackup.backups`. */
export class Backups {
  readonly #transport: Transport;

  /** @internal */
  constructor(transport: Transport) {
    this.#transport = transport;
  }

  /**
   * Saves a continuous backup rule for a file, directory, or glob and resolves
   * once the daemon saved it; listing and uploads run in the background.
   * Starting the same path again with the same settings returns the saved
   * rule, so call it on every start. Other settings for a saved path fail with
   * rule_exists, and the error's rule is the saved rule.
   */
  async start(source: BackupSource, options: StartBackupOptions = {}): Promise<BackupRule> {
    if (options.name && options.prefix) {
      throw invalidArgument("choose a name or a prefix");
    }
    const body: Schemas["BackupRequest"] = { path: sourcePath(source) };
    if (options.name) body.name = options.name;
    if (options.prefix) body.name_prefix = options.prefix;
    if (options.exclude?.length) body.exclude = [...options.exclude];
    if (options.watch) body.watch = options.watch as Schemas["BackupRequest"]["watch"];
    if (options.maximumLocalDatabases) body.maximum_local_databases = options.maximumLocalDatabases;
    const offloadDurability = offloadDurabilityChoice(options.offloadDurability);
    if (offloadDurability) body.offload_durability = offloadDurability as Schemas["Durability"];
    if (options.offloadRollbackJournal) body.offload_rollback_journal = true;
    if (options.latency !== undefined) {
      const latency = milliseconds(options.latency);
      if (latency > maximumLatencyMillis) throw invalidArgument("a backup latency must be at most 24h");
      if (latency > 0) body.latency_millis = latency;
    }
    return decodeBackupRule(await this.#transport.call("POST", "/v1/backup-rules/start", body, options));
  }

  /** Runs one foreground backup job and resolves once it exits, after the server, or the bucket with durability bucket, holds the version. */
  async once(source: BackupSource, options: BackupOnceOptions = {}): Promise<void> {
    const transport = this.#transport;
    transport.ensureOpen();
    remoteDurability(options.durability, "backup durability");
    if (transport.options.socketPath !== undefined) throw invalidArgument("foreground backup needs a named session and cannot target socketPath");
    const signal = options.signal ? AbortSignal.any([options.signal, transport.lifetime.signal]) : transport.lifetime.signal;
    try {
      await foregroundBackup(source, { ...options, signal }, transport.environment(), transport.options.session, transport.options.binaryPath);
    } catch (error) {
      // The lifetime signal aborted because the client closed: report closed, not cancelled.
      if (error instanceof LitebackupError && error.code === ErrorCode.cancelled) transport.ensureOpen();
      throw error;
    }
  }

  /** Stops a single-file backup on this machine by its exact remote database name. */
  async stop(name: string, options: SignalOptions = {}): Promise<StopBackupResult> {
    if (!name) throw invalidArgument("stopping a backup needs its database name");
    return decodeStopBackupResult(await this.#transport.call("POST", "/v1/backup-rules/stop", { name }, options));
  }

  /** Stops a whole backup rule, including future matches, by the ID backups.start returned. */
  async stopRule(ruleId: string, options: SignalOptions = {}): Promise<StopBackupResult> {
    if (!ruleId) throw invalidArgument("stopping a backup rule needs its ID");
    return decodeStopBackupResult(await this.#transport.call("POST", "/v1/backup-rules/stop", { rule_id: ruleId }, options));
  }

  /** Yields every backup and failover rule on this machine, reading a page at a time. */
  async *list(options: SignalOptions = {}): AsyncIterable<BackupRule> {
    let cursor: string | undefined;
    for (;;) {
      const page = await this.page({ cursor, limit: wholeListPageLimit, signal: options.signal });
      yield* page.items;
      // A repeated cursor would read the same page forever.
      if (!page.nextCursor || page.nextCursor === cursor) return;
      cursor = page.nextCursor;
    }
  }

  /** One page of the backup and failover rules on this machine. */
  async page(options: PageOptions = {}): Promise<Page<BackupRule>> {
    const { cursor, limit = defaultPageLimit, signal } = options;
    const answer = await this.#transport.call("GET", `/v1/backup-rules/list?${pageQuery(cursor, limit)}`, undefined, { signal });
    return decodePage(answer, "rules", decodeBackupRule);
  }
}
