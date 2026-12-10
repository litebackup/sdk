// Runs the language-neutral fixtures in testdata/contract, which the Go and
// Python SDKs run too.
import assert from "node:assert/strict";
import { chmod, mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { test, type TestContext } from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";

import {
  DatabaseState,
  EventType,
  Lifecycle,
  ReadinessReason,
  Role,
  ErrorCode,
  isCode,
  Litebackup,
  LitebackupError,
  minimumDaemonVersion,
  sdkVersion,
  type Adapter,
  type Durability,
  type Pool,
  type WriteProtection,
  type WriterReadiness,
} from "../src/index.js";
import { credentialStandIn } from "./fake.js";
import { errorAttributes } from "../src/errors.js";
import { startFailure } from "../src/foreground-backup.js";
import { milliseconds } from "../src/duration.js";
import { credentialType, litebackupBinary, type CredentialType } from "../src/launch.js";
import * as results from "../src/results.js";

const contractRoot = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..", "testdata", "contract");

type Json = null | boolean | number | string | Json[] | { [key: string]: Json };
type Args = Record<string, Json>;

/** A request the contract daemon received. */
interface Received {
  method: string;
  path: string;
  query: Record<string, string>;
  body: string;
}

/** An answer: status, content type, body text, and headers, a null one sent as no header. */
type Reply = [number, string, string, Record<string, string | null>?];

/** Lists the fixture names in one fixture directory. */
function fixtureNames(fixtureDirectory: string): string[] {
  return readdirSync(join(contractRoot, fixtureDirectory))
    .filter((name) => name.endsWith(".json"))
    .map((name) => name.slice(0, -5))
    .sort();
}

/** Reads a fixture with {cwd} and "{umask}", this process's umask, replaced. */
function readFixture<T>(fixtureDirectory: string, name: string, cwd = "/"): T {
  const text = readFileSync(join(contractRoot, fixtureDirectory, `${name}.json`), "utf8");
  const substituted = text.replaceAll("{cwd}", JSON.stringify(cwd).slice(1, -1)).replaceAll('"{umask}"', String(process.umask()));
  return JSON.parse(substituted, exactIntegers) as T;
}

/** JSON.rawJSON, which Node has and the TypeScript library does not declare yet. */
const rawJSON = (JSON as unknown as { rawJSON(text: string): unknown }).rawJSON;

/** A JSON.parse reviver that keeps an integer a float would round as its source text, so the fake daemon sends it exactly. */
function exactIntegers(_key: string, value: unknown, context?: { source?: string }): unknown {
  if (typeof value === "number" && Number.isInteger(value) && !Number.isSafeInteger(value) && context?.source !== undefined) return rawJSON(context.source);
  return value;
}

/** A daemon on a unix socket that answers the connect probe itself and hands every other request to reply. */
async function contractDaemon(
  t: TestContext,
  reply: (request: Received) => Reply | Promise<Reply>,
  clientVersion: string | null = "2.0.0",
  /** When set, every answer but the connect probe's carries this version instead, or none for null. */
  laterVersion?: { version: string | null },
) {
  const directory = await mkdtemp(join(tmpdir(), "lbc-"));
  const socketPath = join(directory, "client.sock");
  const received: Received[] = [];
  // The connect probes, which received leaves out.
  const probes = { count: 0 };
  const server = createServer((req: IncomingMessage, res: ServerResponse) => {
    const chunks: Buffer[] = [];
    req.on("data", (chunk: Buffer) => chunks.push(chunk));
    req.on("end", async () => {
      const url = new URL(req.url ?? "/", "http://litebackup");
      const request: Received = { method: req.method ?? "", path: url.pathname, query: Object.fromEntries(url.searchParams), body: Buffer.concat(chunks).toString("utf8") };
      assert.equal(req.headers["litebackup-sdk-version"], `typescript/${sdkVersion}`);
      if (clientVersion !== null) res.setHeader("litebackup-client-version", clientVersion);
      if (request.method === "GET" && request.path === "/v1/status/get" && JSON.stringify(request.query) === JSON.stringify({ limit: "1" })) {
        res.setHeader("content-type", "application/json");
        probes.count += 1;
        res.end(JSON.stringify({ session: "contract", server: "http://example", client_version: "2.0.0", lease_id: "s", watch: "inotify", databases: [] }));
        return;
      }
      received.push(request);
      if (laterVersion) {
        res.removeHeader("litebackup-client-version");
        if (laterVersion.version !== null) res.setHeader("litebackup-client-version", laterVersion.version);
      }
      const [status, contentType, body, headers] = await reply(request);
      res.statusCode = status;
      res.setHeader("content-type", contentType);
      for (const [name, value] of Object.entries(headers ?? {})) {
        if (value === null) res.removeHeader(name);
        else res.setHeader(name, value);
      }
      res.end(body);
    });
  });
  await new Promise<void>((done) => server.listen(socketPath, done));
  const client = new Litebackup({ socketPath });
  t.after(async () => {
    client.close();
    server.closeAllConnections();
    await new Promise<void>((done) => server.close(() => done()));
    await rm(directory, { recursive: true, force: true });
  });
  return { client, received, probes, socketPath };
}

/** Runs body in a fresh working directory, its symlinks resolved. */
async function inDirectory(t: TestContext, body: (cwd: string) => Promise<void>): Promise<void> {
  const cwd = await realpath(await mkdtemp(join(tmpdir(), "lbcwd-")));
  const previous = process.cwd();
  process.chdir(cwd);
  try {
    await body(cwd);
  } finally {
    process.chdir(previous);
    await rm(cwd, { recursive: true, force: true });
  }
  void t;
}

/** A fixture argument as TypeScript takes it: {"$path"} becomes a file: URL. */
function pathArg(value: Json | undefined, cwd: string): string | URL | undefined {
  if (value && typeof value === "object" && !Array.isArray(value) && typeof value.$path === "string") {
    return pathToFileURL(resolve(cwd, value.$path));
  }
  return value as string | undefined;
}

/** Runs a fixture operation with the TypeScript API. */
async function invoke(client: Litebackup, operation: string, args: Args, cwd: string): Promise<unknown> {
  const text = (key: string) => args[key] as string;
  const number = (key: string) => args[key] as number | undefined;
  switch (operation) {
    case "session.summary":
      return client.session.summary();
    case "session.status":
      // The cursor of a status page is the name of the last database on the one before.
      return client.session.status({ cursor: args.cursor as string | undefined, limit: number("limit") });
    case "session.shutdown":
      return client.session.shutdown({ durability: args.durability as Durability | undefined, timeout: args.timeout as string | undefined });
    case "databases.page":
      return client.databases.page({ cursor: args.cursor as string | undefined, limit: number("limit") });
    case "databases.get":
      return client.databases.get(text("name"));
    case "databases.sync":
      return client.databases.sync(text("name"));
    case "databases.offload":
      return client.databases.offload(text("name"), { durability: args.durability as Durability | undefined });
    case "databases.writer":
      return client.databases.writer(text("name"));
    case "databases.restore":
      return client.databases.restore(text("name"), pathArg(args.path, cwd)!, { version: number("version"), time: args.time as string | undefined, umask: number("umask") });
    case "databases.revert":
      return client.databases.revert(text("name"), { version: number("version"), time: args.time as string | undefined });
    case "databases.acquire":
      return client.databases.acquire(text("name"), {
        path: pathArg(args.path, cwd),
        maintenance: args.maintenance as boolean | undefined,
        offloadOnRelease: args.offload_on_release as boolean | undefined,
        offloadDurability: args.offload_durability as Durability | undefined,
        machineLabel: args.machine_label as string | undefined,
        timeout: args.timeout as string | undefined,
        lockTimeout: args.lock_timeout as string | undefined,
        umask: number("umask"),
        discardLocal: args.discard_local as boolean | undefined,
        requireExisting: args.require_existing as boolean | undefined,
      });
    case "databases.release":
      return client.databases.release(text("name"), { durability: args.durability as Durability | undefined, offload: args.offload as boolean | undefined, timeout: args.timeout as string | undefined });
    case "backups.start":
      return client.backups.start(pathArg(args.source, cwd)!, { name: args.name as string | undefined, prefix: args.prefix as string | undefined, exclude: args.exclude as string[] | undefined, maximumLocalDatabases: number("maximum_local_databases"), offloadDurability: args.offload_durability as Durability | undefined, offloadRollbackJournal: args.offload_rollback_journal as boolean | undefined, latency: args.latency as string | undefined });
    case "backups.stop":
      return client.backups.stop(text("name"));
    case "backups.list":
      return readAll(client.backups.list());
    case "backups.stop_rule":
      return client.backups.stopRule(text("id"));
    case "replicas.start":
      return client.replicas.start(text("name"), pathArg(args.path, cwd), { writeProtection: args.write_protection as WriteProtection | undefined, timeout: args.timeout as string | undefined });
    case "replicas.start_prefix":
      return client.replicas.startPrefix(text("prefix"), pathArg(args.directory, cwd)!);
    case "replicas.list":
      return client.replicas.list();
    case "replicas.stop":
      return client.replicas.stop(text("name"));
    case "replicas.stop_prefix":
      return client.replicas.stopPrefix(text("prefix"), pathArg(args.directory, cwd)!);
    case "events.page":
      return client.events.page({ ...("after" in args ? { after: number("after") } : {}), cursor: args.cursor as string | undefined, wait: args.wait as string | undefined, limit: number("limit") });
    default:
      throw new Error(`no TypeScript mapping for ${operation}`);
  }
}

/** Decodes a JSON body, or undefined for none. */
function decoded(body: string): unknown {
  return body ? JSON.parse(body) : undefined;
}

interface RequestFixture {
  operation: string;
  args: Args;
  request?: { method: string; path: string; query: Record<string, string>; body?: Json };
  response?: Json;
  error?: { code: string };
  result?: { next_cursor: string };
  skip?: Record<string, string>;
}

for (const name of fixtureNames("requests")) {
  test(`contract request ${name}`, { skip: readFixture<RequestFixture>("requests", name).skip?.typescript }, async (t) => {
    await inDirectory(t, async (cwd) => {
      const fixture = readFixture<RequestFixture>("requests", name, cwd);
      const daemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(fixture.response ?? {})]);
      // A fixture refused before anything is sent runs on a client that has
      // not connected, so a connect probe sent first would be counted too.
      if (fixture.request) await daemon.client.connect();
      const invocation = invoke(daemon.client, fixture.operation, fixture.args, cwd);
      if (fixture.error) {
        await assert.rejects(invocation, (error: unknown) => error instanceof LitebackupError && error.code === fixture.error!.code);
        // An error with a request is the answer's: the request went out as given.
        if (!fixture.request) {
          assert.equal(daemon.received.length + daemon.probes.count, 0);
          return;
        }
        assert.equal(daemon.received.length, 1);
      } else {
        const answer = await invocation;
        if (fixture.result) assert.equal((answer as { nextCursor?: unknown }).nextCursor, fixture.result.next_cursor);
      }
      assert.equal(daemon.received.length, 1);
      const [sent] = daemon.received;
      assert.equal(sent!.method, fixture.request!.method);
      assert.equal(sent!.path, fixture.request!.path);
      assert.deepEqual(sent!.query, fixture.request!.query);
      assert.deepEqual(decoded(sent!.body), fixture.request!.body);
    });
  });
}

interface ErrorFixture {
  response: { status: number; content_type: string; body: string; headers?: Record<string, string> };
  expect: {
    code: string;
    message: string;
    status: number;
    request_id: string | null;
    field: string | null;
    attributes: Record<string, unknown>;
    code_known?: boolean;
    code_checks?: { code: string; matches: boolean }[];
  };
}

for (const name of fixtureNames("errors")) {
  test(`contract error ${name}`, async (t) => {
    const fixture = readFixture<ErrorFixture>("errors", name);
    const daemon = await contractDaemon(t, () => [fixture.response.status, fixture.response.content_type, fixture.response.body, fixture.response.headers]);
    await assert.rejects(readAll(daemon.client.backups.list()), (error: unknown) => {
      assert.ok(error instanceof LitebackupError);
      assert.equal(error.code, fixture.expect.code);
      assert.ok(isCode(error, fixture.expect.code));
      if (fixture.expect.code_known !== undefined) {
        assert.equal((Object.values(ErrorCode) as string[]).includes(error.code), fixture.expect.code_known, `whether ${error.code} is known`);
      }
      for (const check of fixture.expect.code_checks ?? []) {
        assert.equal(isCode(error, check.code), check.matches, `isCode(error, ${JSON.stringify(check.code)})`);
      }
      assert.equal(error.leaseCleanup, null);
      assert.equal(error.message, `${fixture.expect.code}: ${fixture.expect.message}`);
      assert.equal(error.status, fixture.expect.status);
      assert.equal(error.requestId, fixture.expect.request_id);
      assert.equal(error.field, fixture.expect.field);
      assert.deepEqual(errorAttributes(error), fixture.expect.attributes);
      // The rule a rule_exists answer carries is a typed BackupRule.
      const rule = fixture.expect.attributes.rule as Record<string, unknown> | undefined;
      if (rule) {
        assert.equal(error.rule?.id, rule.id);
        assert.equal(error.rule?.watch, rule.watch);
        assert.equal(error.rule?.latencyMillis, null);
      } else {
        assert.equal(error.rule, null);
      }
      return true;
    });
  });
}

/** Reads every item an iterator yields. */
async function readAll<T>(items: AsyncIterable<T>): Promise<T[]> {
  const read: T[] = [];
  for await (const item of items) read.push(item);
  return read;
}

interface VersionFixture {
  client_version: string | null;
  accepted: boolean;
  expect?: { code: string; message_contains?: string[]; message_excludes?: string[] };
}

for (const name of fixtureNames("version")) {
  test(`contract version ${name}`, async (t) => {
    const fixture = readFixture<VersionFixture>("version", name);
    const daemon = await contractDaemon(t, () => [500, "text/plain", ""], fixture.client_version);
    if (fixture.accepted) {
      await daemon.client.connect();
      return;
    }
    await assert.rejects(daemon.client.connect(), (error: unknown) => {
      assert.ok(error instanceof LitebackupError);
      assert.equal(error.code, fixture.expect!.code);
      assert.match(error.message, new RegExp(minimumDaemonVersion.replaceAll(".", "\\.")));
      assert.match(error.message, /litebackup drain/);
      for (const phrase of fixture.expect!.message_contains ?? []) assert.ok(error.message.includes(phrase), `${error.message} does not say ${phrase}`);
      for (const phrase of fixture.expect!.message_excludes ?? []) assert.ok(!error.message.includes(phrase), `${error.message} says ${phrase}`);
      return true;
    });
  });
}

interface LaterVersionFixture {
  connect_version: string;
  operation: string;
  args: Args;
  request: { method: string; path: string; query: Record<string, string> };
  cases: {
    name: string;
    client_version: string | null;
    response: { status: number; body: Json };
    expect: { code: string; status: number; message_contains?: string[]; message_excludes?: string[] };
  }[];
}

// The daemon version is checked on every answer, not only the connect probe's.
for (const name of fixtureNames("version-every-response")) {
  const fixture = readFixture<LaterVersionFixture>("version-every-response", name);
  for (const laterCase of fixture.cases) {
    test(`contract version-every-response ${name} ${laterCase.name}`, async (t) => {
      const daemon = await contractDaemon(
        t,
        () => [laterCase.response.status, "application/json", JSON.stringify(laterCase.response.body)],
        fixture.connect_version,
        { version: laterCase.client_version },
      );
      await daemon.client.connect();
      await assert.rejects(invoke(daemon.client, fixture.operation, fixture.args, "/"), (error: unknown) => {
        assert.ok(error instanceof LitebackupError);
        assert.equal(error.code, laterCase.expect.code);
        assert.equal(error.status, laterCase.expect.status);
        for (const phrase of laterCase.expect.message_contains ?? []) assert.ok(error.message.includes(phrase), `${error.message} does not say ${phrase}`);
        for (const phrase of laterCase.expect.message_excludes ?? []) assert.ok(!error.message.includes(phrase), `${error.message} says ${phrase}`);
        return true;
      });
      assert.deepEqual(
        daemon.received.map((request) => ({ method: request.method, path: request.path, query: request.query })),
        [fixture.request],
      );
    });
  }
}

interface Exchange {
  request: { method: string; path: string; query: Record<string, string> };
  response: { status: number; body: Json; client_version?: string | null };
}

interface PageFixture {
  operation: string;
  args: Args;
  item_key: string;
  item_limit?: number;
  exchanges: Exchange[];
  skip?: Record<string, string>;
  expect: { items: Json[]; error?: { code: string } };
}

/**
 * The release gets what closing left of the cleanup timeout, so its timeout_millis
 * may fall up to a second short of the fixture's full timeout; such a body is
 * returned with the fixture's value.
 */
function withSpentCleanup(body: Json, expected: Json | undefined): Json {
  const sent = body as Record<string, Json> | null;
  const want = expected as Record<string, Json> | undefined;
  if (!sent || !want || typeof sent.timeout_millis !== "number" || typeof want.timeout_millis !== "number") return body;
  const spent = want.timeout_millis - sent.timeout_millis;
  return spent >= 0 && spent <= 1000 ? { ...sent, timeout_millis: want.timeout_millis } : body;
}

for (const fixtureDirectory of ["pagination", "events"]) {
  for (const name of fixtureNames(fixtureDirectory)) {
    const fixture = readFixture<PageFixture>(fixtureDirectory, name);
    test(`contract ${fixtureDirectory} ${name}`, { skip: fixture.skip?.typescript }, async (t) => {
      let next = 0;
      const daemon = await contractDaemon(t, (request) => {
        const exchange = fixture.exchanges[next++];
        if (!exchange) {
          return [500, "application/json", JSON.stringify({ code: "unexpected", message: "no more exchanges" })];
        }
        assert.deepEqual({ method: request.method, path: request.path, query: request.query }, exchange.request);
        // client_version: a version sets the header, null sends none, absent leaves the current one.
        const version = exchange.response.client_version;
        return [exchange.response.status, "application/json", JSON.stringify(exchange.response.body), version === undefined ? undefined : { "litebackup-client-version": version }];
      });
      const items: Json[] = [];
      let ended: unknown;
      const itemLimit = fixture.item_limit ?? Infinity;
      const iterable: AsyncIterable<object> | undefined =
        fixture.operation === "databases.list"
          ? daemon.client.databases.list()
          : fixture.operation === "databases.versions"
            ? daemon.client.databases.versions(fixture.args.name as string, { cursor: fixture.args.cursor as string | undefined, limit: fixture.args.limit as number | undefined })
            : fixture.operation === "events.watch"
              ? daemon.client.events.watch({
                  after: fixture.args.after as number | undefined,
                  wait: fixture.args.wait as string | undefined,
                  types: fixture.args.types as EventType[] | undefined,
                  name: fixture.args.name as string | undefined,
                })
              : fixture.operation === "backups.list"
                ? daemon.client.backups.list()
                : fixture.operation === "replicas.list"
                  ? listed(async () => {
                      const list = await daemon.client.replicas.list();
                      return [...list.prefixes.map((prefix) => prefix.prefix), ...list.replicas.map((replica) => replica.name)].map((value) => ({ [fixture.item_key]: value }));
                    })
                  : undefined;
      assert.ok(iterable, `no TypeScript mapping for ${fixture.operation}`);
      try {
        for await (const item of iterable) {
          items.push(wireValue((item as Record<string, unknown>)[camelCase(fixture.item_key)]));
          if (items.length >= itemLimit) break;
        }
      } catch (error) {
        ended = error;
      }
      assert.deepEqual(items, fixture.expect.items);
      if (fixture.expect.error) {
        assert.ok(ended instanceof LitebackupError && ended.code === fixture.expect.error.code, `ended with ${String(ended)}`);
      } else if (ended) {
        throw ended;
      }
      assert.equal(daemon.received.length, fixture.exchanges.length);
    });
  }
}

/** A fixture's snake_case name in camelCase. */
function camelCase(name: string): string {
  return name.replace(/_([a-z0-9])/g, (_match, letter: string) => letter.toUpperCase());
}

/** A result value as the fixtures write it: a time as RFC 3339 without zero fractions, none as null. */
function wireValue(value: unknown): Json {
  if (value === undefined || value === null) return null;
  if (value instanceof Date) return value.toISOString().replace(".000Z", "Z");
  return value as Json;
}

/** Yields what a list call returned, for a pagination fixture of a call that reads every page. */
async function* listed(read: () => Promise<Record<string, Json>[]>): AsyncIterable<Record<string, Json>> {
  yield* await read();
}

interface RaisedError {
  source?: string;
  code?: string;
  step?: string;
  cause?: string;
  attributes?: Record<string, unknown>;
}

interface LifecycleFixture {
  lease: { name: string; path?: string; durability?: string; offload?: boolean; cleanup_timeout?: string; require_existing?: boolean };
  fail: string[];
  cancel?: string;
  acquire_response: Json;
  skip?: Record<string, string>;
  expect: {
    steps: string[];
    acquire_body?: Json;
    open_path?: string;
    release_body: Json;
    raised: RaisedError[];
    close_raised: RaisedError[];
    created_file?: string;
    missing_file?: string;
  };
}

/** The errors a rejection carries: an AggregateError's, one error alone, or none. */
function raisedErrors(error: unknown): unknown[] {
  if (error === undefined) return [];
  return error instanceof AggregateError ? error.errors : [error];
}

// Each fixture creates a pool, runs one lease with the fixture's settings, and closes the pool.
for (const name of fixtureNames("lifecycle")) {
  const skip = readFixture<LifecycleFixture>("lifecycle", name).skip?.typescript;
  test(`contract lifecycle ${name}`, { skip }, async (t) => {
    await inDirectory(t, async (cwd) => {
      const fixture = readFixture<LifecycleFixture>("lifecycle", name, cwd);
      const failing = new Set(fixture.fail);
      const steps: string[] = [];
      const daemon = await contractDaemon(t, (request) => {
        const step = request.path.replace("/v1/databases/", "");
        steps.push(step);
        if (failing.has(step)) return [503, "application/json", JSON.stringify({ code: "unavailable", message: `${step} failed` })];
        if (step === "acquire") return [200, "application/json", JSON.stringify(fixture.acquire_response)];
        if (step === "sync") return [200, "application/json", JSON.stringify({ name: fixture.lease.name, path: "/x", role: "origin", state: "synced", acquired: true })];
        return [200, "application/json", JSON.stringify({ database: { name: fixture.lease.name, path: "/x", role: "origin", state: "synced" }, checkpointed: false, vacuumed: false })];
      });
      await daemon.client.connect();
      const openError = new Error("open failed");
      const closeError = new Error("close failed");
      let openPath: string | undefined;
      const adapter: Adapter<string> = {
        open: (path) => {
          steps.push("open");
          openPath = path;
          if (failing.has("open")) throw openError;
          return "connection";
        },
        close: () => {
          steps.push("close");
          if (failing.has("close")) throw closeError;
        },
      };
      const controller = new AbortController();
      if (fixture.cancel === "before") controller.abort(new Error("cancelled before"));
      let workError: unknown;
      let leaseError: unknown;
      let closeRaisedError: unknown;
      let pool: Pool<string> | undefined;
      try {
        pool = daemon.client.databases.pool({ adapter, cleanupTimeout: fixture.lease.cleanup_timeout });
      } catch (error) {
        leaseError = error;
      }
      if (pool) {
        try {
          await pool.lease(
            fixture.lease.name,
            {
              path: fixture.lease.path,
              durability: fixture.lease.durability as "bucket",
              offload: fixture.lease.offload,
              requireExisting: fixture.lease.require_existing === true,
              signal: controller.signal,
            },
            (_connection, signal) => {
              steps.push("work");
              if (fixture.cancel === "work") {
                controller.abort(new Error("work cancelled"));
                workError = signal.reason;
                throw workError;
              }
              if (fixture.cancel === "work-returns") {
                controller.abort(new Error("work cancelled"));
                return;
              }
              if (failing.has("work")) {
                workError = new Error("work failed");
                throw workError;
              }
            },
          );
        } catch (error) {
          leaseError = error;
        }
        try {
          await pool.close();
        } catch (error) {
          closeRaisedError = error;
        }
      }
      assert.deepEqual(steps, fixture.expect.steps);
      if (fixture.expect.open_path) assert.equal(openPath, fixture.expect.open_path);
      if (fixture.expect.created_file) assert.ok(existsSync(fixture.expect.created_file), "the lease did not create the file");
      if (fixture.expect.missing_file) assert.ok(!existsSync(fixture.expect.missing_file), "the lease created the file");
      for (const request of daemon.received) {
        const expected = request.path.endsWith("/acquire") ? fixture.expect.acquire_body : request.path.endsWith("/release") ? fixture.expect.release_body : undefined;
        if (expected === undefined) continue;
        assert.deepEqual(withSpentCleanup(decoded(request.body) as Json, expected), expected, request.path);
      }
      const requireRaised = (call: string, error: unknown, expectedErrors: RaisedError[]) => {
        const raised = raisedErrors(error);
        assert.equal(raised.length, expectedErrors.length, `${call} raised ${raised.map(String).join("; ")}`);
        expectedErrors.forEach((expected, index) => {
          const actual = raised[index];
          if (expected.source === "work") return assert.equal(actual, workError, call);
          if (expected.source === "open") return assert.equal(actual, openError, call);
          if (expected.code === "cancelled" && fixture.cancel === "work-returns") assert.equal((actual as Error).cause, controller.signal.reason);
          assert.ok(actual instanceof LitebackupError && actual.code === expected.code, `${call} error ${index} is ${String(actual)}, want ${expected.code}`);
          // A lease cleanup's attributes are its leaseCleanup's fields under their wire names, none left out.
          const leaseCleanup = actual.leaseCleanup && Object.fromEntries(Object.entries(actual.leaseCleanup).filter(([, value]) => value !== null));
          if (expected.attributes) assert.deepEqual(leaseCleanup ?? errorAttributes(actual), expected.attributes);
          if (expected.step) assert.equal(actual.leaseCleanup?.step, expected.step, `${call} error ${index} is ${String(actual)}, want a ${expected.step} lease cleanup`);
          if (expected.cause === "close") assert.equal(actual.cause, closeError);
          if (expected.cause === "release") assert.ok(actual.cause instanceof LitebackupError && actual.cause.code === "unavailable");
        });
      };
      requireRaised("the lease", leaseError, fixture.expect.raised);
      requireRaised("closing the pool", closeRaisedError, fixture.expect.close_raised);
    });
  });
}

interface IntegrationExchange {
  request: { method: string; path: string; query: Record<string, string>; body: Json };
  response: { status: number; body: Json };
}

interface IntegrationFixture {
  options: { acquire?: { name: string; path: Json }[]; drain_on_shutdown?: boolean };
  start: IntegrationExchange[];
  shutdown: IntegrationExchange[];
  raised: { phase: "start" | "shutdown"; code: string } | null;
  skip?: Record<string, string>;
}

// Each fixture starts a Lifecycle with the fixture's options, then shuts it down, as an app does even after a failed start.
for (const name of fixtureNames("integrations")) {
  const skip = readFixture<IntegrationFixture>("integrations", name).skip?.typescript;
  test(`contract integration ${name}`, { skip }, async (t) => {
    await inDirectory(t, async (cwd) => {
      const fixture = readFixture<IntegrationFixture>("integrations", name, cwd);
      let expected: IntegrationExchange[] = fixture.start;
      let index = 0;
      const daemon = await contractDaemon(t, () => {
        const exchange = expected[index++];
        if (!exchange) return [500, "application/json", JSON.stringify({ code: "internal", message: "the fixture lists no more requests" })];
        return [exchange.response.status, "application/json", JSON.stringify(exchange.response.body)];
      });
      await daemon.client.connect();
      const lifecycle = new Lifecycle(daemon.client, {
        acquire: fixture.options.acquire?.map((database) => ({ name: database.name, path: pathArg(database.path, cwd)! })),
        drainOnShutdown: fixture.options.drain_on_shutdown,
      });
      const listeners = process.listenerCount("SIGTERM");
      const phase = async (phaseName: "start" | "shutdown", phaseCall: () => Promise<unknown>) => {
        let raised: unknown;
        try {
          await phaseCall();
        } catch (error) {
          raised = error;
        }
        const sent = daemon.received.splice(0);
        assert.equal(sent.length, expected.length, `${phaseName} sent ${sent.map((request) => request.path).join(", ")}`);
        sent.forEach((request, position) => {
          const want = expected[position]!.request;
          assert.equal(request.method, want.method);
          assert.equal(request.path, want.path);
          assert.deepEqual(request.query, want.query);
          assert.deepEqual(decoded(request.body), want.body, `${phaseName} request ${position}`);
        });
        if (fixture.raised?.phase === phaseName) {
          assert.ok(raised instanceof LitebackupError && raised.code === fixture.raised.code, `${phaseName} raised ${String(raised)}, want ${fixture.raised.code}`);
        } else {
          assert.equal(raised, undefined, `${phaseName} raised ${String(raised)}`);
        }
      };
      await phase("start", () => lifecycle.start());
      expected = fixture.shutdown;
      index = 0;
      await phase("shutdown", () => lifecycle.shutdown());
      assert.equal(process.listenerCount("SIGTERM"), listeners, "shutdown leaves no signal handler");
    });
  });
}

test("contract credentials", async (t) => {
  for (const name of fixtureNames("credentials")) {
    await t.test(name, () => {
      const fixture = readFixture<{ api_key: string; type?: CredentialType | null; expect?: { code: string; message: string } }>("credentials", name);
      if (fixture.expect) {
        const expected = fixture.expect;
        const value = fixture.api_key.trim();
        const credential = value.includes("@") ? value.slice(0, value.lastIndexOf("@")) : value;
        const [, , id = "", ...secretParts] = credential.split("_");
        const repeatable = [credential, id, secretParts.join("_")].filter((part) => part);
        assert.throws(() => credentialType(fixture.api_key), (error: unknown) => {
          assert.ok(error instanceof LitebackupError);
          assert.equal(error.code, expected.code);
          assert.equal(error.message, `${expected.code}: ${expected.message}`);
          for (const part of repeatable) assert.ok(!error.message.includes(part), `the message repeats ${JSON.stringify(part)}`);
          return true;
        });
        return;
      }
      assert.equal(credentialType(fixture.api_key), fixture.type ?? undefined);
    });
  }
});

test("contract status times: synced_server.time and synced_bucket.archived", async (t) => {
  const fixture = readFixture<RequestFixture>("requests", "databases-get");
  const daemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(fixture.response)]);
  const status = await daemon.client.databases.get(String(fixture.args.name));
  assert.equal(wireValue(status.syncedServer.time), "2026-11-15T09:31:00Z");
  assert.equal(wireValue(status.syncedBucket.archived), "2026-11-15T09:30:00Z");
});

test("contract state times: an offloaded, a retrying, and a pending database", async (t) => {
  const offloadedDaemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(readFixture<RequestFixture>("requests", "databases-offload").response)]);
  const offloaded = await offloadedDaemon.client.databases.offload("main.sqlite");
  assert.equal(wireValue(offloaded.offloaded), "2026-11-15T09:32:00Z");
  assert.equal(wireValue(offloaded.synced), "2026-11-15T09:31:00Z");
  assert.equal(wireValue(offloaded.released), "2026-11-15T09:31:30Z");
  const retryingDaemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(readFixture<RequestFixture>("requests", "databases-sync").response)]);
  const retrying = await retryingDaemon.client.databases.sync("main.sqlite");
  assert.equal(retrying.state, "retrying");
  assert.equal(wireValue(retrying.retrying), "2026-11-15T09:25:00Z");
  assert.equal(wireValue(retrying.failed), "2026-11-15T09:29:00Z");
  assert.equal(retrying.error, "unavailable: the server did not answer");
  assert.equal(wireValue(retrying.syncing), "2026-11-15T09:20:00Z");
  const pendingDaemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(readFixture<RequestFixture>("requests", "databases-get-pending").response)]);
  const pending = await pendingDaemon.client.databases.get("main.sqlite");
  assert.equal(pending.state, "pending");
  assert.equal(wireValue(pending.pending), "2026-11-15T09:33:00Z");
  assert.equal(pending.syncing, null);
});

test("contract release offloaded: when an offloading release removed the file, and none when it left the file", async (t) => {
  const offloadedDaemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(readFixture<RequestFixture>("requests", "release-all").response)]);
  const offloaded = await offloadedDaemon.client.databases.release("agents/42.sqlite", { offload: true });
  assert.equal(wireValue(offloaded.offloaded), "2026-11-15T09:32:00Z");
  const noOffloadDaemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(readFixture<RequestFixture>("requests", "release-no-offload").response)]);
  const noOffload = await noOffloadDaemon.client.databases.release("agents/42.sqlite");
  assert.equal(noOffload.offloaded, null);
});

test("contract shutdown: a database the drain could not drain, with its code", async (t) => {
  const fixture = readFixture<RequestFixture>("requests", "shutdown-all");
  const daemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(fixture.response)]);
  const shutdown = await daemon.client.session.shutdown();
  assert.equal(shutdown.releasedCount, 2);
  assert.deepEqual(shutdown.failures, [{ name: "orders.sqlite", code: ErrorCode.lockUnavailable, message: "another machine writes the database (worker-3)" }]);
});

test("contract shutdown: a drain that released everything has no failures", async (t) => {
  const fixture = readFixture<RequestFixture>("requests", "shutdown-default");
  const daemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(fixture.response)]);
  const shutdown = await daemon.client.session.shutdown();
  assert.deepEqual(shutdown.failures, []);
});

test("contract status offload_durability: an acquired database's, and none for one not acquired", async (t) => {
  const acquired = readFixture<RequestFixture>("requests", "acquire-all").response as { database: Json };
  const acquiredDaemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(acquired.database)]);
  assert.equal((await acquiredDaemon.client.databases.get("agents/42.sqlite")).offloadDurability, "bucket");
  const backedUp = readFixture<RequestFixture>("requests", "databases-get");
  const backedUpDaemon = await contractDaemon(t, () => [200, "application/json", JSON.stringify(backedUp.response)]);
  assert.equal((await backedUpDaemon.client.databases.get(String(backedUp.args.name))).offloadDurability, null);
});

test("contract binary: an override that names no file is binary_not_found", async (t) => {
  const fixture = JSON.parse(readFileSync(join(contractRoot, "binary", "override-missing.json"), "utf8")) as {
    missing_file: string;
    overrides: string[];
    code: string;
    message_contains: string;
    denied_file: string;
    interpreter_script: string;
    interpreter_code: string;
  };
  const directory = await mkdtemp(join(tmpdir(), "litebackup-override-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const missing = join(directory, fixture.missing_file);
  for (const override of fixture.overrides) {
    const environment: NodeJS.ProcessEnv = { PATH: process.env.PATH, HOME: directory };
    let option: string | undefined;
    if (override === "option") {
      option = missing;
    } else if (override === "environment") {
      environment.LITEBACKUP_PATH = missing;
    } else {
      assert.fail(`unknown override ${override}`);
    }
    assert.throws(
      () => litebackupBinary(environment, option),
      (error: unknown) =>
        error instanceof LitebackupError && error.code === fixture.code && error.message.includes(fixture.message_contains) && error.message.includes(missing),
      override,
    );
  }
});

test("contract binary: an override that exists resolves, and one that cannot run is launch_failed", async (t) => {
  const fixture = JSON.parse(readFileSync(join(contractRoot, "binary", "override-missing.json"), "utf8")) as {
    denied_file: string;
    interpreter_script: string;
    interpreter_code: string;
    interpreter_message_contains: string;
  };
  const directory = await mkdtemp(join(tmpdir(), "litebackup-override-"));
  t.after(async () => {
    await chmod(dirname(join(directory, fixture.denied_file)), 0o755).catch(() => undefined);
    await rm(directory, { recursive: true, force: true });
  });
  if (process.getuid?.() !== 0) {
    const denied = join(directory, fixture.denied_file);
    await mkdir(dirname(denied), { recursive: true });
    await writeFile(denied, "#!/bin/sh\n", { mode: 0o755 });
    await chmod(dirname(denied), 0);
    assert.equal(litebackupBinary({ PATH: process.env.PATH }, denied), denied);
  }
  const script = join(directory, "litebackup");
  await writeFile(script, fixture.interpreter_script, { mode: 0o755 });
  const client = new Litebackup({ binaryPath: script, session: "unit", environment: { PATH: process.env.PATH, HOME: directory } });
  t.after(() => client.close());
  await assert.rejects(
    client.backups.once(join(directory, "a.db")),
    (error: unknown) => error instanceof LitebackupError && error.code === fixture.interpreter_code && error.message.includes(fixture.interpreter_message_contains),
  );
});

test("contract binary: a foreground backup of an override under a file is binary_not_found", async (t) => {
  const fixture = JSON.parse(readFileSync(join(contractRoot, "binary", "override-missing.json"), "utf8")) as {
    code: string;
    not_directory_file: string;
  };
  const directory = await mkdtemp(join(tmpdir(), "litebackup-override-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const underFile = join(directory, fixture.not_directory_file);
  await writeFile(dirname(underFile), "a file, not a directory");
  const client = new Litebackup({ binaryPath: underFile, session: "unit", environment: { PATH: process.env.PATH, HOME: directory } });
  t.after(() => client.close());
  await assert.rejects(
    client.backups.once(join(directory, "a.db")),
    (error: unknown) => error instanceof LitebackupError && error.code === fixture.code,
  );
});

test("contract binary: a start error is binary_not_found only when the file is gone", async (t) => {
  const fixture = JSON.parse(readFileSync(join(contractRoot, "binary", "override-missing.json"), "utf8")) as {
    code: string;
    interpreter_code: string;
    not_directory_file: string;
  };
  const directory = await mkdtemp(join(tmpdir(), "litebackup-override-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const underFile = join(directory, fixture.not_directory_file);
  await writeFile(dirname(underFile), "a file, not a directory");
  const existing = join(directory, "litebackup");
  await writeFile(existing, "#!/bin/sh\n", { mode: 0o755 });
  for (const code of ["ENOTDIR", "ENOENT"]) {
    const startError = Object.assign(new Error(code), { code });
    assert.equal(startFailure(underFile, startError).code, fixture.code, code);
    assert.equal(startFailure(existing, startError).code, fixture.interpreter_code, code);
  }
});


/** The decoder of each response model the nullable and typed fixtures name. */
const modelDecoders: Record<string, (answer: unknown) => unknown> = {
  Event: results.decodeEvent,
  SyncedState: results.decodeSyncedState,
  ArchivedVersion: results.decodeArchivedVersion,
  DatabaseStatus: results.decodeDatabaseStatus,
  Status: results.decodeStatus,
  DatabaseStatusList: (answer) => results.decodePage(answer, "databases", results.decodeDatabaseStatus),
  RestorableVersion: results.decodeRestorableVersion,
  VersionList: results.decodeVersionPage,
  ReleaseResult: results.decodeReleaseResult,
  Writer: results.decodeWriter,
  BackupList: (answer) => results.decodePage(answer, "rules", results.decodeBackupRule),
  ReplicaResult: results.decodeReplicaStart,
  ReplicaList: results.decodeReplicaPage,
  EventList: results.decodeEventPage,
  WriterReadiness: results.decodeWriterReadiness,
};

/** Wire fields whose result property is not the plain camelCase name. */
const renamedFields: Record<string, string> = {
  lease_remaining_millis: "leaseRemainingMillis",
  // typed-values.json names result durations without their unit, which TypeScript's names carry.
  lease_remaining: "leaseRemainingMillis",
  latency: "latencyMillis",
  latency_millis: "latencyMillis",
  client_version: "daemonVersion",
  databases: "items",
  versions: "items",
  rules: "items",
  events: "items",
};

/** The result property that holds a wire field. */
function resultProperty(model: string, field: string): string {
  if (model === "Status" && field === "databases") return "databases";
  if (model === "EventList" && field === "next_event_id") return "logEnd";
  return renamedFields[field] ?? camelCase(field);
}

// A writer's machine label is none when no machine writes, and the daemon sends "" for it (sdk-api.md, Results).
const emptyMeansNone = new Set(["Writer.writer_machine_label"]);

// Null remains distinct from zero and empty values in shared responses.
test("contract nullable response families preserve null and present values", () => {
  const fixture = readFixture<{
    models: Record<string, string>;
    null: Record<string, Args>;
    zero: Record<string, Args>;
  }>("responses", "nullable-values");
  for (const [name, model] of Object.entries(fixture.models)) {
    const decode = modelDecoders[model];
    assert.ok(decode, `no decoder for ${model}`);
    for (const variant of ["null", "zero"] as const) {
      const response = decode(fixture[variant][name]) as Record<string, unknown>;
      for (const [field, absentValue] of Object.entries(fixture.null[name]!)) {
        if (absentValue !== null) continue;
        const where = `${model}.${field} (${variant})`;
        const actual = response[resultProperty(model, field)];
        assert.notEqual(actual, undefined, where);
        // An absent boolean reads as false: one none per field, and a flag has none.
        if (typeof actual === "boolean") {
          assert.equal(actual, variant === "zero" && fixture.zero[name]![field] === true, where);
          continue;
        }
        if (variant === "null" || emptyMeansNone.has(`${model}.${field}`)) {
          assert.equal(actual, null, where);
          continue;
        }
        assert.notEqual(actual, null, where);
        const expected = fixture.zero[name]![field];
        if (typeof expected !== "object") assert.equal(String(wireValue(actual)), String(expected), where);
      }
    }
  }
});

/** The closed set each typed field's values come from. */
const closedSets: Record<string, Record<string, string>> = {
  role: Role,
  state: DatabaseState,
  type: EventType,
  reason: ReadinessReason,
};

/** Checks one expected result field the way typed-values.json and the readiness fixtures write it. */
function assertTypedValue(actual: unknown, expected: Json, field: string, where: string): void {
  if (expected !== null && typeof expected === "object" && !Array.isArray(expected) && "unknown" in expected) {
    // A value this SDK does not know keeps its string.
    assert.equal(actual, expected.wire, where);
    assert.ok(!(Object.values(closedSets[field] ?? {}) as string[]).includes(expected.wire as string), `${where} is a known value`);
    return;
  }
  if (typeof expected === "string" && /^-?\d+ms$/.test(expected)) {
    assert.equal(actual, Number(expected.slice(0, -2)), where);
    return;
  }
  if (typeof expected === "string" && /^\d{4}-\d\d-\d\dT/.test(expected)) {
    assert.ok(actual instanceof Date, `${where} is a Date`);
    assert.equal(wireValue(actual), expected, where);
    return;
  }
  assert.deepEqual(wireValue(actual), expected, where);
}

test("contract typed values: durations, times, absent booleans, and unknown closed-set values", () => {
  const fixture = readFixture<{ cases: { model: string; body: Json; expect: Record<string, Json> }[] }>("responses", "typed-values");
  for (const [index, entry] of fixture.cases.entries()) {
    const decode = modelDecoders[entry.model];
    assert.ok(decode, `no decoder for ${entry.model}`);
    const result = decode(entry.body) as Record<string, unknown>;
    for (const [field, expected] of Object.entries(entry.expect)) {
      assertTypedValue(result[resultProperty(entry.model, field)], expected, field, `case ${index} ${entry.model}.${field}`);
    }
  }
});

interface ReadinessFixture {
  client?: "closed" | "no_daemon";
  operation: "databases.writer_ready" | "failover.writer_ready";
  /** The role the handle heard, which may be one this SDK does not know, such as observer. */
  role?: string;
  skip?: Record<string, string>;
  args: { name?: string; minimum_lease?: string; timeout?: string };
  request: { method: string; path: string; query: Record<string, string> } | null;
  response: { status: number; body: Json; delay?: string } | null;
  expect: {
    raises?: { code: string };
    ready?: boolean;
    reason?: string | null;
    reason_unknown?: boolean;
    lease_remaining?: null;
    lease_remaining_maximum?: string;
    lease_remaining_minimum?: string;
    error?: boolean;
    error_code?: string;
  };
}

/** The failover start answer and role read that give a failover handle each role. */
function failoverStart(role: string): { start: Args; roleRead: Json } {
  if (role === "unknown") {
    const draining = readFixture<{ start: Args; role_read: Json }>("failover", "start-draining");
    return { start: draining.start, roleRead: draining.role_read };
  }
  const origin = readFixture<{ start: Args & { database: Args } }>("failover", "start-origin");
  const start = { ...origin.start, role, database: { ...origin.start.database, role } };
  return { start, roleRead: start.database };
}

const readinessPath = "/v1/databases/check-writer-readiness";

/** A fixture's duration in milliseconds, which may be negative, as a lapsed lease's is. */
function signedMillis(duration: string): number {
  return duration.startsWith("-") ? -milliseconds(duration.slice(1)) : milliseconds(duration);
}

/** Compares a readiness with a fixture's expect. */
function checkReadiness(fixture: ReadinessFixture, result: WriterReadiness): void {
  assert.equal(result.ready, fixture.expect.ready);
  assert.equal(result.reason, fixture.expect.reason ?? null);
  if (fixture.expect.reason_unknown) assert.ok(!(Object.values(ReadinessReason) as string[]).includes(result.reason as string));
  assert.equal(result.error !== null, fixture.expect.error);
  if (fixture.expect.error_code) assert.equal(result.error?.code, fixture.expect.error_code);
  if ("lease_remaining" in fixture.expect) assert.equal(result.leaseRemainingMillis, null);
  const leaseRemainingMaximum = fixture.expect.lease_remaining_maximum;
  const leaseRemainingMinimum = fixture.expect.lease_remaining_minimum;
  if (leaseRemainingMaximum) assert.ok(result.leaseRemainingMillis !== null && result.leaseRemainingMillis <= signedMillis(leaseRemainingMaximum), `lease ${result.leaseRemainingMillis}`);
  if (leaseRemainingMinimum) assert.ok(result.leaseRemainingMillis !== null && result.leaseRemainingMillis >= signedMillis(leaseRemainingMinimum), `lease ${result.leaseRemainingMillis}`);
}

for (const name of fixtureNames("readiness")) {
  const fixture = readFixture<ReadinessFixture>("readiness", name);
  test(`contract readiness ${name}`, { skip: fixture.skip?.typescript }, async (t) => {
    if (fixture.client === "no_daemon") {
      // A client that could launch litebackup asks with no daemon running, and must launch nothing.
      const standIn = await credentialStandIn(t);
      // A session of its own keeps a daemon installed on this machine out of reach.
      const session = `readiness-${process.pid}-${Date.now()}`;
      const client = new Litebackup({ binaryPath: standIn.binaryPath, session, environment: standIn.environment });
      t.after(() => client.close());
      const options = { minimumLease: fixture.args.minimum_lease, timeout: fixture.args.timeout };
      checkReadiness(fixture, await client.databases.writerReady(fixture.args.name!, options));
      assert.deepEqual(await standIn.calls(), []);
      return;
    }
    const failover = fixture.role ? failoverStart(fixture.role) : undefined;
    const daemon = await contractDaemon(t, async (request) => {
      if (request.path === readinessPath) {
        const response = fixture.response!;
        if (response.delay) await new Promise((done) => setTimeout(done, milliseconds(response.delay!)));
        return [response.status, "application/json", JSON.stringify(response.body)];
      }
      // A failover handle's start, role reads, and event follower.
      if (request.path === "/v1/failovers/start") return [200, "application/json", JSON.stringify(failover!.start)];
      if (request.path === "/v1/databases/get") return [200, "application/json", JSON.stringify(failover!.roleRead)];
      if (request.path === "/v1/events/list") {
        if (request.query.wait) await new Promise((done) => setTimeout(done, 50));
        return [200, "application/json", JSON.stringify({ events: [], next_event_id: 0 })];
      }
      return [500, "application/json", JSON.stringify({ code: "unexpected", message: request.path })];
    });
    const options = {
      minimumLease: fixture.args.minimum_lease,
      timeout: fixture.args.timeout,
    };
    let readiness: Promise<WriterReadiness>;
    // A closed client sends nothing at all, connect probes included. The
    // failover's event follower's long polls are left out: one it sent
    // before the close may arrive after the count.
    const following = fixture.operation === "failover.writer_ready";
    const longPoll = (request: Received) => following && request.path === "/v1/events/list" && "wait_millis" in request.query;
    const sentCount = () => daemon.received.filter((request) => !longPoll(request)).length + daemon.probes.count;
    let sentBeforeClose: number;
    if (fixture.operation === "failover.writer_ready") {
      const handle = await daemon.client.failovers.start("/var/lib/app/main.sqlite");
      assert.equal(handle.role, fixture.role);
      sentBeforeClose = sentCount();
      if (fixture.client === "closed") daemon.client.close();
      readiness = handle.writerReady(options);
    } else {
      sentBeforeClose = sentCount();
      if (fixture.client === "closed") daemon.client.close();
      readiness = daemon.client.databases.writerReady(fixture.args.name!, options);
    }
    const asked = () => daemon.received.filter((request) => request.path === readinessPath);
    if (fixture.expect.raises) {
      await assert.rejects(readiness, (error: unknown) => error instanceof LitebackupError && error.code === fixture.expect.raises!.code);
    } else {
      checkReadiness(fixture, await readiness);
    }
    if (fixture.client === "closed") {
      // The pause lets a request the socket took reach the count.
      await new Promise((resolve) => setTimeout(resolve, 100));
      assert.equal(sentCount(), sentBeforeClose, "a closed client sent a request");
    }
    if (fixture.request === null) {
      assert.equal(asked().length, 0);
    } else {
      const [sent] = asked();
      assert.ok(sent, "no readiness request");
      assert.equal(sent.method, fixture.request.method);
      assert.deepEqual(sent.query, fixture.request.query);
    }
  });
}


interface FailoverFixture {
  start: Args & { path: string };
  role_read: Json;
  role: string;
  events?: Json[];
  role_changes?: string[];
  final_role?: string;
  callback_raises?: ("on_role_change" | "on_denied" | "on_error")[];
  errors_reported?: number;
  skip?: Record<string, string>;
}

/** Resolves once ready() holds, checking every 10 ms. */
async function eventually(ready: () => boolean, what: string): Promise<void> {
  const deadline = Date.now() + 5_000;
  while (!ready()) {
    assert.ok(Date.now() < deadline, `timed out waiting for ${what}`);
    await new Promise((done) => setTimeout(done, 10));
  }
}

for (const name of fixtureNames("failover")) {
  const fixture = readFixture<FailoverFixture>("failover", name);
  test(`contract failover ${name}`, { skip: fixture.skip?.typescript }, async (t) => {
    const unhandled: unknown[] = [];
    const onUnhandled = (reason: unknown) => unhandled.push(reason);
    process.on("unhandledRejection", onUnhandled);
    t.after(() => process.off("unhandledRejection", onUnhandled));
    let longPolls = 0;
    const daemon = await contractDaemon(t, async (request) => {
      const answer = (body: Json): Reply => [200, "application/json", JSON.stringify(body)];
      if (request.path === "/v1/failovers/start") return answer(fixture.start);
      if (request.path === "/v1/databases/get") return answer(fixture.role_read);
      if (request.path === "/v1/backup-rules/stop") return answer({ lease_pending: false });
      if (request.path === "/v1/events/list") {
        const after = Number(request.query.after_event_id ?? 0);
        if (!request.query.wait_millis) return answer({ events: [], next_event_id: after === -1 ? 7 : after });
        // The follower's first event read gets the fixture's events, and none after that.
        if (longPolls++ === 0 && fixture.events) {
          const ids = fixture.events.map((event) => (event as { id: number }).id);
          return answer({ events: fixture.events, next_event_id: Math.max(after, ...ids) });
        }
        await new Promise((done) => setTimeout(done, 20));
        return answer({ events: [], next_event_id: after });
      }
      return [500, "application/json", JSON.stringify({ code: "unexpected", message: request.path })];
    });
    const raises = new Set(fixture.callback_raises ?? []);
    const roles: string[] = [];
    let errors = 0;
    const failover = await daemon.client.failovers.start(fixture.start.path, {
      onRoleChange: (role) => {
        roles.push(role);
        if (raises.has("on_role_change")) throw new Error(`on_role_change failed for ${role}`);
      },
      onDenied: () => {
        if (raises.has("on_denied")) throw new Error("on_denied failed");
      },
      onError: () => {
        errors++;
        if (raises.has("on_error")) throw new Error("on_error failed");
      },
    });
    assert.equal(failover.role, fixture.role);
    const heard = [fixture.role, ...(fixture.role_changes ?? [])];
    // Following goes on: wait for long-polls past the one that served the events.
    await eventually(() => roles.length >= heard.length && longPolls >= 3, `${heard.length} role reports and 3 long-polls`);
    assert.deepEqual(roles, heard);
    assert.equal(failover.role, fixture.final_role ?? fixture.role);
    assert.equal(errors, fixture.errors_reported ?? 0);
    await failover.stop();
    assert.equal(failover.role, Role.unknown);
    daemon.client.close();
    await new Promise((done) => setImmediate(done));
    assert.deepEqual(unhandled, []);
  });
}

// A daemon leaves out the fields a later release adds; they read as the spec types them.
test("contract older daemon fills absent fields", async (t) => {
  const fixture = readFixture<{ status: Json; database_status: Json; expected: { paused: null; full_scans: null } }>("responses", "older-daemon");
  const daemon = await contractDaemon(t, (request) => [200, "application/json", JSON.stringify(
    request.path === "/v1/status/get" ? fixture.status : fixture.database_status
  )]);
  const status = await daemon.client.session.status();
  assert.equal(status.paused, fixture.expected.paused);
  assert.equal(status.databases[0]?.fullScans, fixture.expected.full_scans);
  const database = await daemon.client.databases.get("app.sqlite");
  assert.equal(database.fullScans, fixture.expected.full_scans);
});
