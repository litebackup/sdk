import assert from "node:assert/strict";
import { existsSync, lstatSync } from "node:fs";
import { chmod, mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { tmpdir, userInfo } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

import { ErrorCode, Litebackup, LitebackupError, sdkVersion, type FailoverOptions } from "../src/index.js";
import { specErrorCodes } from "../src/generated/error_codes.js";
import { foregroundBackup } from "../src/foreground-backup.js";
import { failoverTiming } from "../src/failover.js";
import { apiKeyEnvironment, installCommand, launchDenial, litebackupBinary, startFailureMessage } from "../src/launch.js";
import { sessionSocket } from "../src/paths.js";
import { FakeDaemon, credentialStandIn, databaseStatus, hangUp } from "./fake.js";

/** The refusal a test daemon reports for a failover's file. */
const deniedMessage = "/var/lib/app/main.db differs from the server head; it was left as it is";

/** What a failover's callbacks report: each role, a refusal with its message, or a failed read with its error. */
interface FailoverNotices {
  origin: [];
  replica: [];
  unknown: [];
  denied: [message: string];
  error: [error: unknown];
}

/** Hands a failover's callbacks to listeners a test adds and removes by notice. */
class FailoverListeners {
  readonly #listeners = new Map<keyof FailoverNotices, ((...values: never[]) => void)[]>();
  /** The callbacks to pass to failovers.start(). */
  readonly options: Pick<FailoverOptions, "onRoleChange" | "onDenied" | "onError"> = {
    onRoleChange: (role) => this.#hear(role as "origin" | "replica" | "unknown"),
    onDenied: (message) => this.#hear("denied", message),
    onError: (error) => this.#hear("error", error),
  };

  on<N extends keyof FailoverNotices>(notice: N, listener: (...values: FailoverNotices[N]) => void): this {
    this.#listeners.set(notice, [...(this.#listeners.get(notice) ?? []), listener as (...values: never[]) => void]);
    return this;
  }

  off<N extends keyof FailoverNotices>(notice: N, listener: (...values: FailoverNotices[N]) => void): this {
    this.#listeners.set(notice, (this.#listeners.get(notice) ?? []).filter((heard) => heard !== listener));
    return this;
  }

  #hear<N extends keyof FailoverNotices>(notice: N, ...values: FailoverNotices[N]): void {
    for (const listener of [...(this.#listeners.get(notice) ?? [])]) (listener as (...heard: FailoverNotices[N]) => void)(...values);
  }
}

test("sends the SDK version, converts answers to camelCase, and maps errors", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/databases/get", (request) => [200, databaseStatus(request.query.get("name")!, "origin", "syncing", 3, 2)]);
  daemon.route("POST /v1/databases/release", () => [409, { code: "still_open", message: "a process still has the database open" }]);
  daemon.route("POST /v1/databases/offload", () => [426, "not json"]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  await litebackup.connect();
  assert.equal(litebackup.daemonVersion, "2.0.0");
  // The daemon's version is readonly.
  assert.throws(() => {
    (litebackup as unknown as { daemonVersion: string }).daemonVersion = "9.9.9";
  }, TypeError);

  const status = await litebackup.databases.get("app/main.db");
  assert.equal(status.syncedServer.version, 3);
  assert.equal(status.syncedBucket.version, 2);
  assert.equal(status.fullScanReason, "first");
  assert.equal(status.localChanged, false);
  assert.equal((status as unknown as Record<string, unknown>).synced_server, undefined);

  await assert.rejects(litebackup.databases.release("app/main.db", { durability: "bucket", timeout: "5s" }), (error: unknown) => {
    assert.ok(error instanceof LitebackupError);
    assert.equal(error.code, "still_open");
    assert.equal(error.status, 409);
    return true;
  });
  assert.deepEqual(daemon.received("/v1/databases/release")[0]!.body, { name: "app/main.db", durability: "bucket", timeout_millis: 5000 });
  await assert.rejects(litebackup.databases.offload("x.db"), (error: unknown) => error instanceof LitebackupError && error.code === "http_426");
  for (const request of daemon.requests) {
    assert.equal(request.headers["litebackup-sdk-version"], `typescript/${sdkVersion}`);
  }
  assert.equal(sdkVersion, "2.1.0-beta.1");
});

/** Reads every item an iterator yields. */
async function readAll<T>(items: AsyncIterable<T>): Promise<T[]> {
  const read: T[] = [];
  for await (const item of items) read.push(item);
  return read;
}

test("a GET that finds its connection closed is sent once more on a new one", async (t) => {
  const daemon = await FakeDaemon.start(t);
  let calls = 0;
  daemon.route("GET /v1/backup-rules/list", () => (calls++ === 0 ? hangUp : [200, { rules: [] }]));
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await client.connect();
  assert.deepEqual(await readAll(client.backups.list()), []);
  const [probe] = daemon.received("/v1/status/get");
  assert.deepEqual(daemon.received("/v1/backup-rules/list").map((request) => request.connection), [probe!.connection, probe!.connection + 1]);
});

test("a GET is sent again only once", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/backup-rules/list", () => hangUp);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await client.connect();
  await assert.rejects(readAll(client.backups.list()), (error: unknown) => error instanceof LitebackupError && error.code === ErrorCode.connectionFailed && error.status === 0);
  assert.equal(daemon.received("/v1/backup-rules/list").length, 2);
});

test("a POST is never sent twice", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/databases/offload", () => hangUp);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await client.connect();
  await assert.rejects(client.databases.offload("a.sqlite"), (error: unknown) => error instanceof LitebackupError && error.code === ErrorCode.connectionFailed);
  assert.equal(daemon.received("/v1/databases/offload").length, 1);
});

test("startBackup awaits the local rule and stop reports a pending lease", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/backup-rules/start", (req) => [200, { id: "rule", path: req.body!.path }]);
  daemon.route("POST /v1/backup-rules/stop", () => [200, { lease_pending: true }]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await client.connect();
  assert.equal((await client.backups.start("My App.db", { prefix: "É/" })).id, "rule");
  await client.backups.start(pathToFileURL(join(process.cwd(), "url dir", "My App.db")));
  assert.deepEqual(
    daemon.received("/v1/backup-rules/start").map((req) => req.body),
    [{ path: join(process.cwd(), "My App.db"), name_prefix: "É/" }, { path: join(process.cwd(), "url dir", "My App.db") }],
  );
  assert.deepEqual(await client.backups.stop("É/My App.db"), { leasePending: true });
  assert.deepEqual(await client.backups.stopRule("rule"), { leasePending: true });
  assert.deepEqual(
    daemon.received("/v1/backup-rules/stop").map((req) => req.body),
    [{ name: "É/My App.db" }, { rule_id: "rule" }],
  );
  // A handle is not a path: drivers have their own subpath exports.
  await assert.rejects(client.backups.start({ name: "x.db", memory: false, open: true } as unknown as string), LitebackupError);
  await assert.rejects(client.backups.start(new URL("https://example.com/x.db")), LitebackupError);
});

test("backups.start sends a latency in milliseconds and the rule reads it back", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/backup-rules/start", (req) => [200, { id: "rule", path: req.body!.path, latency_millis: req.body!.latency_millis ?? null }]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await client.connect();
  assert.equal((await client.backups.start("/var/lib/app/a.db", { latency: "2m" })).latencyMillis, 120_000);
  assert.equal((await client.backups.start("/var/lib/app/a.db", { latency: 250 })).latencyMillis, 250);
  assert.equal((await client.backups.start("/var/lib/app/a.db", { latency: 0 })).latencyMillis, null);
  assert.deepEqual(
    daemon.received("/v1/backup-rules/start").map((req) => req.body),
    [{ path: "/var/lib/app/a.db", latency_millis: 120_000 }, { path: "/var/lib/app/a.db", latency_millis: 250 }, { path: "/var/lib/app/a.db" }],
  );
  await assert.rejects(client.backups.start("/var/lib/app/a.db", { latency: "25h" }), (error: unknown) => error instanceof LitebackupError && error.code === ErrorCode.invalidArgument);
  await assert.rejects(client.backups.start("/var/lib/app/a.db", { latency: -1 }), (error: unknown) => error instanceof LitebackupError && error.code === ErrorCode.invalidArgument);
  assert.equal(daemon.received("/v1/backup-rules/start").length, 3);
});

test("sync sends only the name", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/databases/sync", () => [200, databaseStatus("app.db", "origin", "synced", 3, 2)]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await client.connect();
  assert.equal((await client.databases.sync("app.db")).syncedServer?.version, 3);
  assert.deepEqual(daemon.received("/v1/databases/sync").map((req) => req.body), [{ name: "app.db" }]);
});
test("restore, versions, replicate, and acquire send the socket fields", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/databases/list-versions", (request) => {
    const cursor = request.query.get("cursor");
    if (cursor === null) return [200, { versions: [{ version: 1, state_digest: "aa", time: "2026-11-15T09:30:00Z" }], next_cursor: "WyJhc2NlbmRpbmciLDFd" }];
    // Only the daemon reads a versions cursor; one it never returned is refused.
    if (cursor !== "WyJhc2NlbmRpbmciLDFd") return [400, { code: ErrorCode.invalidArgument, message: "the cursor is not one a page returned", field: "cursor" }];
    return [200, { versions: [{ version: 2, state_digest: "bb", time: "2026-11-15T09:31:00Z" }], next_cursor: null }];
  });
  daemon.route("POST /v1/databases/restore", (request) => [200, { name: request.body!.name, path: request.body!.path, version: 2, page_count: 3, page_size: 4096, state_digest: "bb" }]);
  daemon.route("POST /v1/replicas/start", () => [200, { database: databaseStatus("app/main.db", "replica", "syncing", 2, 2) }]);
  daemon.route("POST /v1/databases/acquire", () => [200, { database: databaseStatus("tenants/42.db", "origin", "syncing", 0, 0), decision: "created" }]);
  daemon.route("GET /v1/databases/get-writer", () => [200, { name: "tenants/42.db", active: true, this_machine: true, writer_machine_label: "web-1", lease_remaining_millis: 5000, lapsed: false }]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  await litebackup.connect();

  const listed = await readAll(litebackup.databases.versions("app/main.db"));
  assert.deepEqual(listed, [
    { version: 1, stateDigest: "aa", time: new Date("2026-11-15T09:30:00Z"), archived: null },
    { version: 2, stateDigest: "bb", time: new Date("2026-11-15T09:31:00Z"), archived: null },
  ]);
  assert.equal(daemon.received("/v1/databases/list-versions")[1]!.query.get("cursor"), "WyJhc2NlbmRpbmciLDFd");

  const firstPage = await litebackup.databases.versionsPage("app/main.db", { limit: 1 });
  assert.deepEqual(firstPage, { items: [{ version: 1, stateDigest: "aa", time: new Date("2026-11-15T09:30:00Z"), archived: null }], nextCursor: "WyJhc2NlbmRpbmciLDFd" });
  const pageRequest = daemon.received("/v1/databases/list-versions").at(-1)!;
  assert.equal(pageRequest.query.get("limit"), "1");
  assert.equal(pageRequest.query.get("cursor"), null);
  const nextPage = await litebackup.databases.versionsPage("app/main.db", { cursor: firstPage.nextCursor! });
  assert.deepEqual(nextPage.items.map((version) => version.version), [2]);
  assert.equal(nextPage.nextCursor, null);
  assert.equal(daemon.received("/v1/databases/list-versions").at(-1)!.query.get("cursor"), "WyJhc2NlbmRpbmciLDFd");

  // A malformed cursor is the daemon's to judge: it is sent, and the daemon's invalid_argument surfaces.
  const malformed = { code: ErrorCode.invalidArgument, field: "cursor" };
  await assert.rejects(litebackup.databases.versionsPage("app/main.db", { cursor: "later" }), malformed);
  assert.equal(daemon.received("/v1/databases/list-versions").at(-1)!.query.get("cursor"), "later");
  await assert.rejects(readAll(litebackup.databases.versions("app/main.db", { cursor: "later" })), malformed);
  assert.equal(daemon.received("/v1/databases/list-versions").at(-1)!.query.get("cursor"), "later");

  const restored = await litebackup.databases.restore("app/main.db", "/tmp/restored.db", { time: new Date("2026-11-15T09:30:30Z") });
  assert.equal(restored.pageSize, 4096);
  assert.deepEqual(daemon.received("/v1/databases/restore")[0]!.body, { name: "app/main.db", path: "/tmp/restored.db", time: "2026-11-15T09:30:30Z", umask: process.umask() });
  await assert.rejects(litebackup.databases.restore("app/main.db", "/tmp/x.db", { version: 1, time: "2026-11-15T09:30:30Z" }), LitebackupError);

  const replica = await litebackup.replicas.start("app/main.db", "replica/main.db", { writeProtection: "detect", timeout: "2m" });
  assert.equal(replica.role, "replica");
  assert.deepEqual(daemon.received("/v1/replicas/start")[0]!.body, { name: "app/main.db", path: join(process.cwd(), "replica", "main.db"), write_protection: "detect", timeout_millis: 120000 });

  const acquired = await litebackup.databases.acquire("tenants/42.db", { path: "/var/lib/app/42.db", offloadOnRelease: true, machineLabel: "worker-3" });
  assert.equal(acquired.decision, "created");
  assert.deepEqual(daemon.received("/v1/databases/acquire")[0]!.body, { name: "tenants/42.db", path: "/var/lib/app/42.db", offload_on_release: true, machine_label: "worker-3", umask: process.umask() });
  const writer = await litebackup.databases.writer("tenants/42.db");
  assert.equal(writer.thisMachine, true);
  assert.equal(writer.leaseRemainingMillis, 5000);
});

test("failover follows role_changed, draining, and denied events", async (t) => {
  const daemon = await FakeDaemon.start(t);
  const pages: unknown[] = [];
  let waiting: (() => void) | undefined;
  const push = (page: unknown) => {
    pages.push(page);
    waiting?.();
  };
  daemon.route("GET /v1/events/list", async (request) => {
    const after = Number(request.query.get("after_event_id") ?? 0);
    if (!request.query.get("wait_millis")) {
      // The cursor read before the start request asks where the log ends.
      assert.equal(after, -1);
      return [200, { events: [], next_event_id: 7 }];
    }
    if (pages.length === 0) {
      await new Promise<void>((resolve) => {
        waiting = resolve;
        setTimeout(resolve, 200);
      });
    }
    const page = pages.shift();
    return [200, page ?? { events: [], next_event_id: after }];
  });
  daemon.route("POST /v1/failovers/start", (request) => [
    200,
    {
      name: "app/main.db",
      path: request.body!.path,
      role: "replica",
      database: databaseStatus("app/main.db", "replica", "waiting", 3, 3),
      writer: { name: "app/main.db", active: true, this_machine: false, writer_machine_label: "web-1", lapsed: false },
    },
  ]);
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  // While the role is unknown the follower reads it again; the drain goes on.
  daemon.route("GET /v1/databases/get", () => [200, { ...databaseStatus("app/main.db", "origin", "syncing", 3, 3), draining: true }]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  await litebackup.connect();
  t.after(() => litebackup.close());

  const listeners = new FailoverListeners();
  const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
  assert.deepEqual(daemon.received("/v1/failovers/start")[0]!.body, { path: "/var/lib/app/main.db" });
  assert.equal(failover.role, "replica");
  assert.equal(failover.isOrigin, false);

  const seen: string[] = [];
  const next = (event: "origin" | "replica" | "unknown" | "denied") =>
    new Promise<string>((resolve) => {
      const listener = (path?: string) => {
        listeners.off(event, listener);
        resolve(path ?? event);
      };
      listeners.on(event, listener);
    });
  listeners.on("origin", () => seen.push("origin")).on("replica", () => seen.push("replica"));

  const becameOrigin = next("origin");
  push({
    events: [
      { id: 8, time: "2026-11-15T09:01:00Z", type: "role_changed", message: "origin", name: "other.db", role: "origin" },
      { id: 9, time: "2026-11-15T09:01:00Z", type: "role_changed", message: "origin", name: "app/main.db", role: "origin" },
    ],
    next_event_id: 9,
  });
  await becameOrigin;
  assert.equal(failover.isOrigin, true);

  // A drain says this machine stops being the origin before it releases the lock.
  const drained = next("unknown");
  push({
    events: [{ id: 10, time: "2026-11-15T09:01:30Z", type: "draining", message: "this machine is draining", name: "app/main.db" }],
    next_event_id: 10,
  });
  await drained;
  assert.equal(failover.role, "unknown");
  assert.equal(failover.isOrigin, false);

  const becameReplica = next("replica");
  const denied = next("denied");
  push({
    events: [
      { id: 11, time: "2026-11-15T09:02:00Z", type: "role_changed", message: "replica", name: "app/main.db", role: "replica" },
      { id: 12, time: "2026-11-15T09:02:00Z", type: "denied", message: deniedMessage, name: "app/main.db", path: "/var/lib/app/main.db" },
    ],
    next_event_id: 12,
  });
  await becameReplica;
  assert.equal(await denied, deniedMessage);
  for (const request of daemon.received("/v1/events/list")) {
    if (request.query.get("wait_millis")) {
      assert.ok(Number(request.query.get("after_event_id")) >= 7, "the long-poll starts at the end of the log");
    }
  }

  // The role the start answered comes first, on the next turn of the event loop.
  assert.deepEqual(seen, ["replica", "origin", "replica"]);
  await failover.stop();
  assert.equal(failover.role, "unknown");
  assert.deepEqual(daemon.received("/v1/backup-rules/stop")[0]!.body, { name: "app/main.db" });
});

test("failover reads a role unknown after draining again until the failed drain shows it", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  const pages: unknown[] = [];
  daemon.route("GET /v1/events/list", async (request) => {
    const after = Number(request.query.get("after_event_id") ?? 0);
    if (!request.query.get("wait_millis")) {
      return [200, { events: [], next_event_id: 7 }];
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
    return [200, pages.shift() ?? { events: [], next_event_id: after }];
  });
  daemon.route("POST /v1/failovers/start", (request) => [
    200,
    {
      name: "app/main.db",
      path: request.body!.path,
      role: "origin",
      database: databaseStatus("app/main.db", "origin", "syncing", 3, 3),
      writer: { name: "app/main.db", active: true, this_machine: true, writer_machine_label: "web-1", lapsed: false },
    },
  ]);
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  let drainFailed = false;
  let roleReads = 0;
  daemon.route("GET /v1/databases/get", () => {
    roleReads++;
    return [200, { ...databaseStatus("app/main.db", "origin", "syncing", 3, 3), draining: !drainFailed }];
  });
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  await litebackup.connect();
  t.after(() => litebackup.close());
  const listeners = new FailoverListeners();
  const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
  const next = (event: "origin" | "unknown") =>
    new Promise<void>((resolve) => {
      const listener = () => {
        listeners.off(event, listener);
        resolve();
      };
      listeners.on(event, listener);
    });
  const drained = next("unknown");
  pages.push({ events: [{ id: 8, time: "2026-11-15T09:01:30Z", type: "draining", message: "this machine is draining", name: "app/main.db" }], next_event_id: 8 });
  await drained;
  while (roleReads < 2) {
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  assert.equal(failover.role, "unknown");
  const restored = next("origin");
  drainFailed = true;
  await restored;
  assert.equal(failover.isOrigin, true);
  await failover.stop();
});

test("failover sends discard_local only when discardLocal asks", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/events/list", async (request) => {
    const after = Number(request.query.get("after_event_id") ?? 0);
    if (!request.query.get("wait_millis")) return [200, { events: [], next_event_id: 1 }];
    await new Promise((resolve) => setTimeout(resolve, 50));
    return [200, { events: [], next_event_id: after }];
  });
  daemon.route("POST /v1/failovers/start", (request) => [
    200,
    {
      name: "app/main.db",
      path: request.body!.path,
      role: "replica",
      database: databaseStatus("app/main.db", "replica", "waiting", 3, 3),
      writer: { name: "app/main.db", active: true, this_machine: false, writer_machine_label: "web-1", lapsed: false },
    },
  ]);
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => litebackup.close());
  const plain = await litebackup.failovers.start("/var/lib/app/main.db");
  await plain.stop();
  const discarding = await litebackup.failovers.start("/var/lib/app/main.db", { discardLocal: true });
  await discarding.stop();
  const bodies = daemon.received("/v1/failovers/start").map((received) => received.body);
  assert.deepEqual(bodies, [{ path: "/var/lib/app/main.db" }, { path: "/var/lib/app/main.db", discard_local: true }]);
});

/** JSON.rawJSON, which Node has and the TypeScript library does not declare yet: the fake daemon sends the integer unrounded. */
const exactInteger = (JSON as unknown as { rawJSON(text: string): unknown }).rawJSON;

test("failover reports an event ID above Number.MAX_SAFE_INTEGER as invalid_response and never acts on it", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  const longPolls: string[] = [];
  daemon.route("GET /v1/events/list", async (request) => {
    if (!request.query.get("wait_millis")) return [200, { events: [], next_event_id: 1 }];
    longPolls.push(request.query.get("after_event_id") ?? "");
    if (longPolls.length === 1) {
      const roleChange = { id: exactInteger("9007199254740993"), time: "2026-11-15T09:30:00Z", type: "role_changed", message: "", name: "app/main.db", role: "origin", path: null };
      return [200, { events: [roleChange], next_event_id: exactInteger("9007199254740993") }];
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
    return [200, { events: [], next_event_id: 1 }];
  });
  daemon.route("POST /v1/failovers/start", (request) => [
    200,
    {
      name: "app/main.db",
      path: request.body!.path,
      role: "replica",
      database: databaseStatus("app/main.db", "replica", "waiting", 3, 3),
      writer: { name: "app/main.db", active: true, this_machine: false, writer_machine_label: "web-1", lapsed: false },
    },
  ]);
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => litebackup.close());
  const errors: string[] = [];
  const roles: string[] = [];
  const failover = await litebackup.failovers.start("/var/lib/app/main.db", { onError: (error) => errors.push((error as LitebackupError).code), onRoleChange: (role) => roles.push(role) });
  while (longPolls.length < 2) await new Promise((resolve) => setTimeout(resolve, 10));
  await failover.stop();
  assert.deepEqual(errors, [ErrorCode.invalidResponse]);
  // The role change the unreadable page held is not applied, and the cursor stays where it was.
  assert.deepEqual(roles, ["replica"]);
  assert.deepEqual(longPolls.slice(0, 2), ["1", "1"]);
});

test("failover stops following when the daemon answers as one too old for the SDK", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/events/list", (request) => {
    if (!request.query.get("wait_millis")) return [200, { events: [], next_event_id: 1 }];
    // A 1.x daemon put at the socket after the client connected answers the long-poll.
    return [200, { events: [], next_event_id: 1 }, { "litebackup-client-version": "1.22.0" }];
  });
  daemon.route("POST /v1/failovers/start", (request) => [
    200,
    {
      name: "app/main.db",
      path: request.body!.path,
      role: "replica",
      database: databaseStatus("app/main.db", "replica", "waiting", 3, 3),
      writer: { name: "app/main.db", active: true, this_machine: false, writer_machine_label: "web-1", lapsed: false },
    },
  ]);
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => litebackup.close());
  const listeners = new FailoverListeners();
  const heard: string[] = [];
  const errors: unknown[] = [];
  listeners.on("unknown", () => heard.push("unknown")).on("error", (error) => errors.push(error));
  const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
  while (errors.length === 0) await new Promise((resolve) => setTimeout(resolve, 10));
  assert.ok(errors[0] instanceof LitebackupError && errors[0].code === ErrorCode.daemonUnsupported, `heard ${String(errors[0])}`);
  assert.deepEqual(heard, ["unknown"]);
  const longPolls = () => daemon.received("/v1/events/list").filter((request) => request.query.get("wait_millis")).length;
  const polled = longPolls();
  // A retry would come after 250ms; following has ended, so none does.
  await new Promise((resolve) => setTimeout(resolve, 600));
  assert.equal(longPolls(), polled);
  assert.equal(errors.length, 1);
  assert.equal(failover.role, "unknown");
  await failover.stop();
});

test("failover listeners hear nothing once stop is called", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  const pages: unknown[] = [];
  let waiting: (() => void) | undefined;
  const push = (page: unknown) => {
    pages.push(page);
    waiting?.();
  };
  daemon.route("GET /v1/events/list", async (request) => {
    const after = Number(request.query.get("after_event_id") ?? 0);
    if (!request.query.get("wait_millis")) return [200, { events: [], next_event_id: 1 }];
    if (pages.length === 0) {
      await new Promise<void>((resolve) => {
        waiting = resolve;
        setTimeout(resolve, 100);
      });
    }
    return [200, pages.shift() ?? { events: [], next_event_id: after }];
  });
  daemon.route("POST /v1/failovers/start", (request) => [
    200,
    {
      name: "app/main.db",
      path: request.body!.path,
      role: "replica",
      database: databaseStatus("app/main.db", "replica", "waiting", 3, 3),
      writer: { name: "app/main.db", active: true, this_machine: false, writer_machine_label: "web-1", lapsed: false },
    },
  ]);
  let finishStop: (() => void) | undefined;
  daemon.route("POST /v1/backup-rules/stop", () => new Promise((resolve) => (finishStop = () => resolve([200, {}]))));
  /** Waits for the pending stop request, then answers it. */
  const answerStop = async () => {
    while (!finishStop) await new Promise((resolve) => setTimeout(resolve, 10));
    return finishStop;
  };
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => litebackup.close());
  const roleChanged = (id: number, role: string) => ({
    events: [{ id, time: "2026-11-15T09:01:00Z", type: "role_changed", message: role, name: "app/main.db", role }],
    next_event_id: id,
  });

  // A role callback may stop the failover it hears.
  const firstListeners = new FailoverListeners();
  const first = await litebackup.failovers.start("/var/lib/app/main.db", firstListeners.options);
  const heard: string[] = [];
  let stopping: Promise<void> | undefined;
  firstListeners.on("origin", () => {
    heard.push("stopper");
    stopping = first.stop();
  });
  push(roleChanged(2, "origin"));
  while (!stopping) await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(heard, ["stopper"]);
  (await answerStop())();
  await stopping;
  finishStop = undefined;

  // While the stop request is pending, events no longer reach listeners.
  const secondListeners = new FailoverListeners();
  const second = await litebackup.failovers.start("/var/lib/app/main.db", secondListeners.options);
  const late: string[] = [];
  secondListeners.on("origin", () => late.push("origin")).on("replica", () => late.push("replica")).on("denied", () => late.push("denied"));
  const stopped = second.stop();
  const finish = await answerStop();
  push(roleChanged(3, "origin"));
  push({ events: [{ id: 4, time: "2026-11-15T09:02:00Z", type: "denied", message: deniedMessage, name: "app/main.db", path: "/var/lib/app/main.db" }], next_event_id: 4 });
  await new Promise((resolve) => setTimeout(resolve, 200));
  finish();
  await stopped;
  assert.deepEqual(late, []);
  assert.equal(second.role, "unknown");
  assert.equal(daemon.received("/v1/backup-rules/stop").length, 2);
});

for (const failedRoleReads of [0, 1]) {
  test(`failover resumes at the log's end on an expired cursor and reports the role it read once (failed role reads ${failedRoleReads})`, { timeout: 10_000 }, async (t) => {
    const daemon = await FakeDaemon.start(t);
    const reads: string[] = [];
    let logEndReads = 0;
    let roleReads = 0;
    let freshPages = 0;
    daemon.route("GET /v1/events/list", async (request) => {
      const after = Number(request.query.get("after_event_id") ?? 0);
      if (!request.query.get("wait_millis")) {
        logEndReads += 1;
        if (logEndReads === 1) return [200, { events: [], next_event_id: 7 }];
        reads.push("log end");
        return [200, { events: [], next_event_id: 20 }];
      }
      if (after === 7) return [410, { code: ErrorCode.cursorExpired, message: "events after 7 are no longer kept" }];
      if (after === 20 && freshPages++ === 0) {
        reads.push("after 20");
        return [200, { events: [{ id: 21, time: "2026-11-15T09:01:00Z", type: "role_changed", message: "replica", name: "app/main.db", role: "replica" }], next_event_id: 21 }];
      }
      await new Promise((resolve) => setTimeout(resolve, 50));
      return [200, { events: [], next_event_id: after }];
    });
    daemon.route("GET /v1/databases/get", (request) => {
      assert.equal(request.query.get("name"), "app/main.db");
      if (roleReads++ < failedRoleReads) {
        reads.push("role failed");
        return [503, { code: specErrorCodes.unavailable, message: "the daemon is busy" }];
      }
      reads.push("role");
      return [200, databaseStatus("app/main.db", "origin", "syncing", 3, 3)];
    });
    daemon.route("POST /v1/failovers/start", (request) => [
      200,
      {
        name: "app/main.db",
        path: request.body!.path,
        role: "replica",
        database: databaseStatus("app/main.db", "replica", "waiting", 3, 3),
        writer: { name: "app/main.db", active: true, this_machine: false, writer_machine_label: "web-1", lapsed: false },
      },
    ]);
    daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
    const litebackup = new Litebackup({ socketPath: daemon.socketPath });
    t.after(() => litebackup.close());

    const listeners = new FailoverListeners();
    const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
    const heard: string[] = [];
    let resolveBecameReplica: (() => void) | undefined;
    const becameReplica = new Promise<void>((resolve) => (resolveBecameReplica = resolve));
    listeners.on("error", (error) => heard.push((error as LitebackupError).code));
    listeners.on("origin", () => heard.push("origin"));
    listeners.on("replica", () => {
      heard.push("replica");
      // The first is the role the start answered; the second comes from the fresh cursor.
      if (heard.filter((heardEvent) => heardEvent === "replica").length === 2) resolveBecameReplica?.();
    });
    await becameReplica;
    await new Promise((resolve) => setTimeout(resolve, 200));
    const roleReadErrors = failedRoleReads ? [specErrorCodes.unavailable] : [];
    assert.deepEqual(heard, ["replica", ErrorCode.cursorExpired, ...roleReadErrors, "origin", "replica"]);
    // The log's end is read once: a failed role read keeps the cursor it took.
    assert.deepEqual(reads, ["log end", ...(failedRoleReads ? ["role failed"] : []), "role", "log end", "after 20"]);
    await failover.stop();
  });
}

/** A failover start answer with this role. */
function failoverStarted(path: unknown, role: string): [number, unknown] {
  return [
    200,
    {
      name: "app/main.db",
      path,
      role,
      database: databaseStatus("app/main.db", role, role === "origin" ? "syncing" : "waiting", 3, 3),
      writer: { name: "app/main.db", active: true, this_machine: role === "origin", writer_machine_label: "web-1", lapsed: false },
    },
  ];
}

/** Resolves once the listeners reported count times into reported, polling every 10 ms. */
async function awaitReported(reported: unknown[], count: number): Promise<void> {
  while (reported.length < count) await new Promise((resolve) => setTimeout(resolve, 10));
}

test("failover listeners hear the role the start answered once", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/events/list", async (request) => {
    const after = Number(request.query.get("after_event_id") ?? 0);
    if (!request.query.get("wait_millis")) return [200, { events: [], next_event_id: 7 }];
    await new Promise((resolve) => setTimeout(resolve, 50));
    return [200, { events: [], next_event_id: after }];
  });
  daemon.route("POST /v1/failovers/start", (request) => failoverStarted(request.body!.path, "origin"));
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => litebackup.close());
  const listeners = new FailoverListeners();
  const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
  const heard: string[] = [];
  listeners.on("origin", () => heard.push("origin")).on("replica", () => heard.push("replica")).on("unknown", () => heard.push("unknown"));
  await new Promise((resolve) => setTimeout(resolve, 200));
  assert.deepEqual(heard, ["origin"]);
  await failover.stop();
  assert.equal(failover.role, "unknown");
  assert.equal(failover.isOrigin, false);
  assert.deepEqual(heard, ["origin"]);
});

for (const deniedStatus of [false, true]) {
  test(`a failover whose daemon stops is unknown at once, and reads its role when the daemon returns (refused status ${deniedStatus})`, { timeout: 10_000 }, async (t) => {
    const daemon = await FakeDaemon.start(t);
    let returned = false;
    const logEndCursors: string[] = [];
    daemon.route("GET /v1/events/list", async (request) => {
      const after = request.query.get("after_event_id") ?? "";
      if (!request.query.get("wait_millis")) {
        if (!returned) return [200, { events: [], next_event_id: 7 }];
        // The look past the log end after the role read finds nothing new.
        if (after !== "-1") return [200, { events: [], next_event_id: Number(after) }];
        logEndCursors.push(after);
        return [200, { events: [], next_event_id: 9 }];
      }
      if (returned && after === "7") {
        return [
          200,
          {
            events: [
              { id: 8, time: "2026-11-15T09:01:00Z", type: "role_changed", message: "replica", name: "app/main.db", role: "replica" },
              { id: 9, time: "2026-11-15T09:02:00Z", type: "denied", message: deniedMessage, name: "app/main.db", path: "/var/lib/app/main.db" },
            ],
            next_event_id: 9,
          },
        ];
      }
      await new Promise((resolve) => setTimeout(resolve, 50));
      return [200, { events: [], next_event_id: Number(after) }];
    });
    // A refused file reads as conflicted, which makes the role unknown though the row says origin.
    daemon.route("GET /v1/databases/get", () => [200, databaseStatus("app/main.db", "origin", deniedStatus ? "conflicted" : "syncing", 3, 3)]);
    daemon.route("POST /v1/failovers/start", (request) => failoverStarted(request.body!.path, "origin"));
    daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
    const litebackup = new Litebackup({ socketPath: daemon.socketPath });
    t.after(() => litebackup.close());
    const listeners = new FailoverListeners();
    const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
    const roles: string[] = [];
    const errors: string[] = [];
    const denials: string[] = [];
    listeners.on("origin", () => roles.push("origin")).on("replica", () => roles.push("replica")).on("unknown", () => roles.push("unknown"));
    listeners.on("denied", (message) => denials.push(message));
    listeners.on("error", (error) => errors.push((error as LitebackupError).code));
    await awaitReported(roles, 1);
    assert.equal(failover.isOrigin, true);

    await daemon.stop();
    const stopped = Date.now();
    await awaitReported(roles, 2);
    assert.ok(Date.now() - stopped < 1000, "the role becomes unknown at once");
    assert.deepEqual(roles, ["origin", "unknown"]);
    assert.equal(failover.role, "unknown");
    assert.equal(failover.isOrigin, false);
    assert.equal(errors[0], ErrorCode.connectionFailed);

    returned = true;
    await daemon.serve();
    await awaitReported(denials, 1);
    await new Promise((resolve) => setTimeout(resolve, 200));
    // The role read reports origin, or unknown for a refused file; the older role_changed in the kept
    // cursor's page is skipped, and the older refusal is reported without changing the role the read gave.
    assert.deepEqual(roles, deniedStatus ? ["origin", "unknown"] : ["origin", "unknown", "origin"]);
    assert.equal(failover.isOrigin, !deniedStatus);
    // The log's end is read before the role read and again after it; a role left unknown is read again after
    // every long-poll that brings no role change.
    assert.deepEqual(deniedStatus ? logEndCursors.slice(0, 2) : logEndCursors, ["-1", "-1"]);
    assert.deepEqual(denials, [deniedMessage]);
    await failover.stop();
  });
}

for (const failing of ["answered errors", "no answer"]) {
  test(`a failover role the daemon does not confirm becomes unknown after the confirmation limit (${failing})`, { timeout: 10_000 }, async (t) => {
    const saved = { ...failoverTiming };
    failoverTiming.eventWaitMillis = 100;
    failoverTiming.roleConfirmationLimitMillis = 400;
    t.after(() => Object.assign(failoverTiming, saved));
    const daemon = await FakeDaemon.start(t);
    const hang: (() => void)[] = [];
    t.after(() => hang.forEach((release) => release()));
    daemon.route("GET /v1/events/list", async (request) => {
      if (!request.query.get("wait_millis")) return [200, { events: [], next_event_id: 7 }];
      if (failing === "no answer") await new Promise<void>((resolve) => hang.push(resolve));
      return [503, { code: specErrorCodes.unavailable, message: "the daemon is busy" }];
    });
    daemon.route("POST /v1/failovers/start", (request) => failoverStarted(request.body!.path, "origin"));
    daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
    const litebackup = new Litebackup({ socketPath: daemon.socketPath });
    t.after(() => litebackup.close());
    const started = Date.now();
    const listeners = new FailoverListeners();
    const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
    const roles: string[] = [];
    const errors: string[] = [];
    listeners.on("origin", () => roles.push("origin")).on("unknown", () => roles.push("unknown"));
    listeners.on("error", (error) => errors.push((error as LitebackupError).code));
    await awaitReported(roles, 2);
    const elapsed = Date.now() - started;
    assert.deepEqual(roles, ["origin", "unknown"]);
    assert.ok(elapsed >= 400 && elapsed < 900, `the role became unknown after ${elapsed} ms, want about 400`);
    assert.equal(failover.isOrigin, false);
    await awaitReported(errors, 1);
    assert.equal(errors[0], failing === "no answer" ? ErrorCode.timeout : specErrorCodes.unavailable);
    await failover.stop();
  });
}

test("a failover reads its role again when the log shows a role change after the role read", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  let returned = false;
  let roleReads = 0;
  let logEndReads = 0;
  const racedChanges = {
    events: [
      { id: 10, time: "2026-11-15T09:01:00Z", type: "role_changed", message: "origin", name: "app/main.db", role: "origin" },
      { id: 11, time: "2026-11-15T09:02:00Z", type: "role_changed", message: "replica", name: "app/main.db", role: "replica" },
    ],
    next_event_id: 11,
  };
  daemon.route("GET /v1/events/list", async (request) => {
    const after = request.query.get("after_event_id") ?? "";
    if (!request.query.get("wait_millis")) {
      if (!returned) return [200, { events: [], next_event_id: 7 }];
      // The role changes land after the first log end read.
      if (after === "-1") return [200, { events: [], next_event_id: logEndReads++ === 0 ? 9 : 11 }];
      if (after === "9") return [200, racedChanges];
      return [200, { events: [], next_event_id: Number(after) }];
    }
    if (returned && after === "7") return [200, racedChanges];
    await new Promise((resolve) => setTimeout(resolve, 50));
    return [200, { events: [], next_event_id: Number(after) }];
  });
  daemon.route("GET /v1/databases/get", () => {
    roleReads += 1;
    return [200, databaseStatus("app/main.db", "replica", "waiting", 3, 3)];
  });
  daemon.route("POST /v1/failovers/start", (request) => failoverStarted(request.body!.path, "origin"));
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => litebackup.close());
  const listeners = new FailoverListeners();
  const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
  const roles: string[] = [];
  listeners.on("origin", () => roles.push("origin")).on("replica", () => roles.push("replica")).on("unknown", () => roles.push("unknown"));
  await awaitReported(roles, 1);
  await daemon.stop();
  await awaitReported(roles, 2);
  returned = true;
  await daemon.serve();
  await awaitReported(roles, 3);
  await new Promise((resolve) => setTimeout(resolve, 300));
  // The first role read raced the role changes, so it is read again; the long-poll from the kept cursor reports neither.
  assert.deepEqual(roles, ["origin", "unknown", "replica"]);
  assert.equal(roleReads, 2);
  await failover.stop();
});

test("a failover reads its role again when the log shows a refusal after the role read", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  let returned = false;
  let roleReads = 0;
  let logEndReads = 0;
  const racedDenial = {
    events: [{ id: 10, time: "2026-11-15T09:02:00Z", type: "denied", message: deniedMessage, name: "app/main.db", path: "/var/lib/app/main.db" }],
    next_event_id: 10,
  };
  daemon.route("GET /v1/events/list", async (request) => {
    const after = request.query.get("after_event_id") ?? "";
    if (!request.query.get("wait_millis")) {
      if (!returned) return [200, { events: [], next_event_id: 7 }];
      // The refusal lands after the first log end read.
      if (after === "-1") return [200, { events: [], next_event_id: logEndReads++ === 0 ? 9 : 10 }];
      if (after === "9") return [200, racedDenial];
      return [200, { events: [], next_event_id: Number(after) }];
    }
    if (returned && after === "7") return [200, racedDenial];
    await new Promise((resolve) => setTimeout(resolve, 50));
    return [200, { events: [], next_event_id: Number(after) }];
  });
  // A refused file reads as conflicted from the second role read on.
  daemon.route("GET /v1/databases/get", () => {
    roleReads += 1;
    return [200, databaseStatus("app/main.db", "origin", roleReads > 1 ? "conflicted" : "syncing", 3, 3)];
  });
  daemon.route("POST /v1/failovers/start", (request) => failoverStarted(request.body!.path, "origin"));
  daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => litebackup.close());
  const listeners = new FailoverListeners();
  const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
  const roles: string[] = [];
  const denials: string[] = [];
  listeners.on("origin", () => roles.push("origin")).on("replica", () => roles.push("replica")).on("unknown", () => roles.push("unknown"));
  listeners.on("denied", (message) => denials.push(message));
  await awaitReported(roles, 1);
  await daemon.stop();
  await awaitReported(roles, 2);
  returned = true;
  await daemon.serve();
  await awaitReported(denials, 1);
  await new Promise((resolve) => setTimeout(resolve, 300));
  // The first role read raced the refusal, so it is read again: no stale origin, and one refusal. A role
  // left unknown is read again after every long-poll that brings no role change.
  assert.deepEqual(roles, ["origin", "unknown"]);
  assert.deepEqual(denials, [deniedMessage]);
  assert.ok(roleReads >= 2, `${roleReads} role reads`);
  assert.equal(failover.isOrigin, false);
  await failover.stop();
});

/**
 * A page of events after after, as the daemon pages them: up to 1000, through newest, with next the last ID
 * delivered. All are another database's, except this database's change to origin at 2500 when
 * ownChangeInScan is set, and its change to replica at 2601, which exists only after the last look past the
 * role read stopped at 2600.
 */
function fixedLogEndEvents(after: number, ownChangeInScan: boolean, newest: number): { events: Record<string, unknown>[]; next_event_id: number } {
  const events: Record<string, unknown>[] = [];
  for (let id = after + 1; id <= Math.min(after + 1000, newest); id++) {
    const event: Record<string, unknown> = { id, time: "2026-11-15T09:01:00Z", type: "role_changed", message: "origin", name: "other.db", role: "origin" };
    if (id === 2500 && ownChangeInScan) event.name = "app/main.db";
    if (id === 2601) Object.assign(event, { name: "app/main.db", role: "replica", message: "replica" });
    events.push(event);
  }
  return { events, next_event_id: (events.at(-1)?.id as number | undefined) ?? after };
}

for (const scanCondition of ["unrelated events", "role change on a later page", "expired cursor"]) {
  test(`a failover's look past the log end after a role read pages through a fixed log end (${scanCondition})`, { timeout: 10_000 }, async (t) => {
    const daemon = await FakeDaemon.start(t);
    const ownChangeInScan = scanCondition === "role change on a later page";
    // The start's log end, the one after the expired cursor, then the end the look past the role read stops at.
    const logEnds = [7, 100];
    let scans = 0;
    let roleReads = 0;
    const wantRoleReads = scanCondition === "unrelated events" ? 1 : 2;
    // The newest event: 2601 once the follower read its last role and the log end after it.
    let newest = 2600;
    daemon.route("GET /v1/events/list", async (request) => {
      const after = Number(request.query.get("after_event_id") ?? 0);
      if (request.query.get("wait_millis")) {
        if (after === 7) return [410, { code: ErrorCode.cursorExpired, message: "events after 7 are no longer kept" }];
        const page = fixedLogEndEvents(after, ownChangeInScan, newest);
        if (page.events.length === 0) await new Promise((resolve) => setTimeout(resolve, 50));
        return [200, page];
      }
      if (after === -1) {
        const end = logEnds.shift() ?? newest;
        // This database becomes a replica after the look stopped.
        if (end === newest && roleReads === wantRoleReads) newest = 2601;
        return [200, { events: [], next_event_id: end }];
      }
      if (scanCondition === "expired cursor" && scans++ === 0) return [410, { code: ErrorCode.cursorExpired, message: "pruned" }];
      return [200, fixedLogEndEvents(after, ownChangeInScan, newest)];
    });
    daemon.route("GET /v1/databases/get", () => {
      roleReads += 1;
      return [200, databaseStatus("app/main.db", "origin", "syncing", 3, 3)];
    });
    daemon.route("POST /v1/failovers/start", (request) => failoverStarted(request.body!.path, "replica"));
    daemon.route("POST /v1/backup-rules/stop", () => [200, {}]);
    const litebackup = new Litebackup({ socketPath: daemon.socketPath });
    t.after(() => litebackup.close());
    const listeners = new FailoverListeners();
    const failover = await litebackup.failovers.start("/var/lib/app/main.db", listeners.options);
    const roles: string[] = [];
    listeners.on("origin", () => roles.push("origin")).on("replica", () => roles.push("replica"));
    await awaitReported(roles, 3);
    await new Promise((resolve) => setTimeout(resolve, 200));
    // The change to replica after the fixed log end reaches the listeners through the long-poll.
    assert.deepEqual(roles, ["replica", "origin", "replica"]);
    assert.equal(roleReads, wantRoleReads);
    await failover.stop();
  });
}

test("concurrent first calls share a connection and failed connections can retry", async (t) => {
  const daemon = await FakeDaemon.start(t);
  let status = 503;
  daemon.route("GET /v1/status/get", () => [status, {}]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await assert.rejects(client.connect(), LitebackupError);
  status = 200;
  await Promise.all([client.connect(), client.connect()]);
  assert.equal(daemon.received("/v1/status/get").length, 2);
  await assert.rejects(client.backups.once("main.db"), { code: "invalid_argument" });
  client.close();
  await assert.rejects(client.connect(), { code: "closed" });
});

test("a caller's signal and close() end a wait on a daemon that never answers the connect probe", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/status/get", () => new Promise(() => {}));
  const unhandled: unknown[] = [];
  const onUnhandled = (reason: unknown) => unhandled.push(reason);
  process.on("unhandledRejection", onUnhandled);
  t.after(() => process.off("unhandledRejection", onUnhandled));
  const client = new Litebackup({ socketPath: daemon.socketPath });

  const controller = new AbortController();
  const started = Date.now();
  const cancelled = assert.rejects(client.databases.get("app.db", { signal: controller.signal }), { code: "cancelled" });
  const waiting = assert.rejects(client.connect(), { code: "closed" });
  setTimeout(() => controller.abort(), 20);
  await cancelled;
  assert.ok(Date.now() - started < 5_000, "the cancelled caller stops waiting promptly");

  // The other caller still waits on the shared attempt until the client closes.
  client.close();
  await waiting;
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.deepEqual(unhandled, []);
  assert.equal(daemon.received("/v1/status/get").length, 1);
  assert.equal(daemon.received("/v1/databases/get").length, 0);
});

test("resolves the service socket where litebackup install service ran", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "litebackup-sdk-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const configurationPath = join(directory, "client.json");
  const environment = { XDG_RUNTIME_DIR: join(directory, "home"), HOME: join(directory, "user") };
  assert.equal(sessionSocket(undefined, environment, configurationPath).socketPath, join(directory, "home", "litebackup", "default", "client.sock"));
  await writeFile(configurationPath, JSON.stringify({ format: 1, user: "app", uid: userInfo().uid, state_directory: "/var/lib/litebackup-client", runtime_directory: join(directory, "run") }));
  assert.equal(sessionSocket("reports", environment, configurationPath).socketPath, join(directory, "run", "reports", "client.sock"));
  assert.throws(() => sessionSocket("Bad Name", environment, configurationPath));
});

test("resolves a user service socket from its service file, whatever the environment", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "litebackup-sdk-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const serviceFile = join(directory, ".config", "litebackup", "service.json");
  await mkdir(dirname(serviceFile), { recursive: true });
  await writeFile(serviceFile, JSON.stringify({ format: 1, session: "default", state_directory: "/var/lib/app/state/litebackup", runtime_directory: "/run/user/1000/litebackup" }));
  const environment = { HOME: directory };
  const configurationPath = join(directory, "client.json");
  assert.equal(sessionSocket(undefined, environment, configurationPath).socketPath, "/run/user/1000/litebackup/default/client.sock");
  for (const name of ["..", ".", ".hidden"]) {
    assert.throws(() => sessionSocket(name, environment, configurationPath));
  }
});

test("refuses a relative HOME, and without XDG_RUNTIME_DIR a relative TMPDIR, as the litebackup command does", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "litebackup-sdk-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const configurationPath = join(directory, "client.json");
  assert.throws(() => sessionSocket(undefined, { HOME: "user", XDG_RUNTIME_DIR: directory }, configurationPath), /set HOME to an absolute directory/);
  assert.throws(() => sessionSocket(undefined, { HOME: directory, TMPDIR: "tmp" }, configurationPath), /set XDG_RUNTIME_DIR or TMPDIR/);
});

test("refuses a service file of another format before choosing a socket", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "litebackup-sdk-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const configurationPath = join(directory, "client.json");
  const serviceFile = join(directory, ".config", "litebackup", "service.json");
  await mkdir(dirname(serviceFile), { recursive: true });
  const environment = { HOME: directory, XDG_RUNTIME_DIR: directory };
  for (const path of [configurationPath, serviceFile]) {
    for (const content of ['{"runtime_directory":"/run/litebackup"}', '{"format":"1.10.0","uid":0,"runtime_directory":"/run/litebackup"}', '{"format":"1.12.0","runtime_directory":"/run/litebackup"}', '{"format":1.5,"runtime_directory":"/run/litebackup"}', '{"format":1}', "null", "not JSON"]) {
      await writeFile(path, content);
      assert.throws(() => sessionSocket(undefined, environment, configurationPath), (error: unknown) => {
        return error instanceof LitebackupError && error.code === "invalid_argument" && error.message.includes("start a fresh installation of Litebackup 2.0.0");
      });
    }
    // A newer format is refused as newer whatever shape its other fields take.
    for (const content of ['{"format":2,"uid":0,"runtime_directory":"/run/litebackup"}', '{"format":2,"runtime_directory":{"default":"/run/litebackup"}}', '{"format":2,"runtime_directories":["/run/litebackup"]}']) {
      await writeFile(path, content);
      assert.throws(() => sessionSocket(undefined, environment, configurationPath), (error: unknown) => {
        return error instanceof LitebackupError && error.code === "invalid_argument" && error.message.includes("upgrade the SDK");
      });
    }
    // A field a later release adds at this format is ignored.
    await writeFile(path, '{"format":1,"uid":0,"runtime_directory":"/run/litebackup","future":true}');
    sessionSocket(undefined, environment, configurationPath);
    await rm(path);
  }
});

test("names the install command when no binary is found, and finds a user install", async (t) => {
  const home = await mkdtemp(join(tmpdir(), "litebackup-home-"));
  t.after(() => rm(home, { recursive: true, force: true }));
  const override = join(home, "litebackup");
  await writeFile(override, "#!/bin/sh\n", { mode: 0o755 });
  assert.equal(litebackupBinary({ LITEBACKUP_PATH: override }), override);
  // When this platform's optional binary package is installed, it comes before
  // PATH and ~/.local/bin.
  const packageBinary = platformBinary();
  if (packageBinary) {
    assert.equal(litebackupBinary({ PATH: "/nonexistent", HOME: home }), packageBinary);
  } else if (process.platform === "linux" || process.platform === "darwin") {
    assert.throws(() => litebackupBinary({ PATH: "/nonexistent", HOME: home }), (error: unknown) => error instanceof Error && error.message.includes(installCommand()));
  }
  assert.equal(installCommand(), "curl -fsSL https://litebackup.com/cli.sh | bash");
  const local = join(home, ".local", "bin", "litebackup");
  await mkdir(dirname(local), { recursive: true });
  await writeFile(local, "#!/bin/sh\n", { mode: 0o755 });
  if (process.platform === "linux" || process.platform === "darwin") {
    assert.equal(litebackupBinary({ PATH: "/nonexistent", HOME: home }), packageBinary ?? local);
  }
});

test("prefix replicas register a directory, preserve an empty prefix, and stop by prefix and directory", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/replicas/start", (request) => [200, { prefix_replica: { id: "p1", name_prefix: request.body!.name_prefix, directory: request.body!.directory, write_protection: "lock", database_count: 0 } }]);
  daemon.route("POST /v1/replicas/stop", () => [200, {}]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await client.connect();
  const prefix = await client.replicas.startPrefix("tenants", "replicas", { writeProtection: "lock" });
  assert.equal(prefix.id, "p1");
  assert.equal(prefix.writeProtection, "lock");
  assert.deepEqual(daemon.received("/v1/replicas/start")[0]!.body, { name_prefix: "tenants", directory: join(process.cwd(), "replicas"), write_protection: "lock" });
  await client.replicas.stopPrefix("tenants", "replicas");
  assert.deepEqual(daemon.received("/v1/replicas/stop")[0]!.body, { name_prefix: "tenants", directory: join(process.cwd(), "replicas") });
  await client.replicas.startPrefix("", "all");
  assert.equal(daemon.received("/v1/replicas/start")[1]!.body!.name_prefix, "");
  await assert.rejects(client.replicas.startPrefix("tenants", ""), (error: unknown) => error instanceof LitebackupError && error.code === "invalid_argument");
  await assert.rejects(client.replicas.stopPrefix("tenants", ""), LitebackupError);
  daemon.route("POST /v1/replicas/start", () => [200, {}]);
  await assert.rejects(client.replicas.startPrefix("tenants", "replicas"), (error: unknown) => error instanceof LitebackupError && error.code === "invalid_response");
  daemon.route("POST /v1/replicas/start", () => [403, { code: "forbidden", message: "namespace not allowed" }]);
  await assert.rejects(client.replicas.startPrefix("tenants", "replicas"), (error: unknown) => error instanceof LitebackupError && error.code === "forbidden");
});

test("foreground backup rejects cancellation before launch", async () => {
  await assert.rejects(new Litebackup().backups.once("main.db", { signal: AbortSignal.abort() }), (e: unknown) => e instanceof LitebackupError && e.code === "cancelled");
});

test("closing the client during a foreground backup reports closed, not cancelled", { timeout: 10_000 }, async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-foreground-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const binaryPath = join(directory, "litebackup");
  await writeFile(binaryPath, "#!/bin/sh\nexec sleep 30\n", { mode: 0o755 });
  for (const signal of [undefined, new AbortController().signal]) {
    const client = new Litebackup({ binaryPath, session: "unit", environment: { PATH: process.env.PATH } });
    const running = client.backups.once(join(directory, "main.db"), { signal });
    setTimeout(() => client.close(), 50);
    await assert.rejects(running, { code: "closed" });
  }
  const client = new Litebackup({ binaryPath, session: "unit", environment: { PATH: process.env.PATH } });
  const controller = new AbortController();
  const running = client.backups.once(join(directory, "main.db"), { signal: controller.signal });
  setTimeout(() => controller.abort(), 50);
  await assert.rejects(running, { code: "cancelled" });
});

test("credentials other than an API key or a join token are rejected without echoing them", async () => {
  const invite = "litebackup_invite_019f6391-ab47-7a60-980f-7027b891bdc7_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef@backups.example.com";
  for (const client of [new Litebackup({ apiKey: invite }), new Litebackup({ environment: { [apiKeyEnvironment]: invite } })]) {
    for (const call of [() => client.connect(), () => client.backups.once("main.sqlite")]) {
      await assert.rejects(call(), (err: unknown) => err instanceof LitebackupError &&
        err.code === "invalid_argument" && err.message.includes("invite token") && !err.message.includes("0123456789abcdef"));
    }
  }
});

test("launch gets the apiKey option over LITEBACKUP_API_KEY, the variable without it, and nothing when neither is set", async (t) => {
  const joinToken = "litebackup_join_019f6391-ab47-7a60-980f-7027b891bdc7_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef@backups.example.com";
  const apiKey = "litebackup_key_019f6391-ab47-7a60-980f-7027b891bdc7_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef@backups.example.com";
  const connects: { variable?: string; option?: string; launched: string }[] = [
    { option: joinToken, launched: `launch ${joinToken}` },
    { variable: joinToken, option: apiKey, launched: `launch ${apiKey}` },
    { variable: apiKey, launched: `launch ${apiKey}` },
    { variable: joinToken, launched: `launch ${joinToken}` },
    // The daemon then uses the key it saved.
    { launched: "launch unset" },
    // An empty apiKey is no credential, whatever the variable holds.
    { variable: joinToken, option: "", launched: "launch " },
  ];
  for (const connect of connects) {
    const standIn = await credentialStandIn(t);
    const environment = { ...standIn.environment };
    if (connect.variable !== undefined) environment[apiKeyEnvironment] = connect.variable;
    const client = new Litebackup({ binaryPath: standIn.binaryPath, session: "unit", environment, apiKey: connect.option });
    await assert.rejects(client.connect());
    client.close();
    assert.deepEqual(await standIn.calls(), [connect.launched]);
  }
});

test("a foreground backup gets the apiKey option", async (t) => {
  const standIn = await credentialStandIn(t);
  const apiKey = "litebackup_key_019f6391-ab47-7a60-980f-7027b891bdc7_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef@backups.example.com";
  const environment = { ...standIn.environment, [apiKeyEnvironment]: "litebackup_join_019f6391-ab47-7a60-980f-7027b891bdc7_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef@backups.example.com" };
  const client = new Litebackup({ binaryPath: standIn.binaryPath, session: "unit", environment, apiKey });
  await client.backups.once("/var/lib/app/main.sqlite").catch(() => undefined);
  client.close();
  assert.deepEqual(await standIn.calls(), [`backup ${apiKey}`]);
});

/** The binary of this platform's optional npm package, when it is installed. */
function platformBinary(): string | undefined {
  try {
    const require = createRequire(import.meta.url);
    const binaryPath = join(dirname(require.resolve(`@litebackup/bin-${process.platform}-${process.arch}/package.json`)), "bin", "litebackup");
    return existsSync(binaryPath) ? binaryPath : undefined;
  } catch {
    return undefined;
  }
}

test("page limits outside 1 to 1000 are refused before sending", async (t) => {
  const daemon = await FakeDaemon.start(t);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  for (const limit of [0, -1, 1001, 1.5]) {
    await assert.rejects(client.session.status({ limit }), (e: unknown) => e instanceof LitebackupError && e.code === "invalid_argument", `status ${limit}`);
    await assert.rejects(client.databases.page({ limit }), (e: unknown) => e instanceof LitebackupError && e.code === "invalid_argument", `page ${limit}`);
  }
  assert.equal(daemon.received("/v1/databases/list").length, 0);
});

test("a foreground backup with a missing binary is binary_not_found", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-missing-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const client = new Litebackup({ binaryPath: join(directory, "absent"), session: "unit", environment: { PATH: process.env.PATH } });
  t.after(() => client.close());
  await assert.rejects(client.backups.once(join(directory, "a.db")), (e: unknown) => e instanceof LitebackupError && e.code === "binary_not_found");
});

test("a foreground backup that outlives its timeout and grace is stopped and rejects with timeout", { timeout: 10_000 }, async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-deadline-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const wedged = join(directory, "wedged");
  // Ignores --timeout and SIGTERM, so only SIGKILL ends it.
  await writeFile(wedged, `#!${process.execPath}\nprocess.on("SIGTERM", () => {});\nsetTimeout(() => {}, 30_000);\n`, { mode: 0o755 });
  const timing = { graceMillis: 100, killAfterMillis: 100 };
  const started = Date.now();
  await assert.rejects(foregroundBackup(join(directory, "main.db"), { timeout: 50 }, { PATH: process.env.PATH }, "unit", wedged, timing),
    (e: unknown) => e instanceof LitebackupError && e.code === "timeout");
  assert.ok(Date.now() - started < 5_000);

  // The CLI's own timeout answer wins when it arrives before the deadline.
  const answering = join(directory, "answering");
  await writeFile(answering, "#!/bin/sh\necho '{\"code\":\"timeout\",\"message\":\"the job timed out after 50ms\"}' >&2\nexit 1\n", { mode: 0o755 });
  await assert.rejects(foregroundBackup(join(directory, "main.db"), { timeout: 50 }, { PATH: process.env.PATH }, "unit", answering, timing),
    (e: unknown) => e instanceof LitebackupError && e.code === "timeout" && e.message.includes("the job timed out after 50ms"));
});

test("a stopped foreground backup settles even when a process it started holds its output open", { timeout: 10_000 }, async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-deadline-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const wedged = join(directory, "wedged");
  // Starts a process that inherits stderr and outlives it, then ignores SIGTERM.
  await writeFile(wedged, "#!/bin/sh\nsleep 30 >&2 &\ntrap '' TERM\nwhile :; do sleep 0.05; done\n", { mode: 0o755 });
  const started = Date.now();
  await assert.rejects(foregroundBackup(join(directory, "main.db"), { timeout: 50 }, { PATH: process.env.PATH }, "unit", wedged, { graceMillis: 100, killAfterMillis: 100 }),
    (e: unknown) => e instanceof LitebackupError && e.code === "timeout");
  assert.ok(Date.now() - started < 5_000);
});

test("a foreground backup settles when the CLI exits while a process it started holds its output open", { timeout: 10_000 }, async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-deadline-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const exitingCli = join(directory, "exiting-cli");
  await writeFile(exitingCli, "#!/bin/sh\nsleep 30 >&2 &\nexit 0\n", { mode: 0o755 });
  const started = Date.now();
  await foregroundBackup(join(directory, "main.db"), { timeout: 50 }, { PATH: process.env.PATH }, "unit", exitingCli, { graceMillis: 100, killAfterMillis: 100, drainMillis: 100 });
  assert.ok(Date.now() - started < 5_000);
});

test("a foreground backup stopped at its deadline fails even when the CLI exits cleanly on SIGTERM", { timeout: 10_000 }, async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-deadline-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const polite = join(directory, "polite");
  await writeFile(polite, "#!/bin/sh\ntrap 'exit 0' TERM\nwhile :; do sleep 0.05; done\n", { mode: 0o755 });
  await assert.rejects(foregroundBackup(join(directory, "main.db"), { timeout: 50 }, { PATH: process.env.PATH }, "unit", polite, { graceMillis: 100, killAfterMillis: 100 }),
    (e: unknown) => e instanceof LitebackupError && e.code === "timeout");
});

test("a foreground backup timeout past the timer limit does not fire at once", { timeout: 10_000 }, async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-deadline-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const slow = join(directory, "slow");
  await writeFile(slow, "#!/bin/sh\nsleep 0.3\nexit 0\n", { mode: 0o755 });
  await foregroundBackup(join(directory, "main.db"), { timeout: "600h" }, { PATH: process.env.PATH }, "unit", slow);
});

test("a failed foreground backup reports its first diagnostic after long output", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-diagnostic-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const noisy = join(directory, "noisy");
  await writeFile(
    noisy,
    "#!/bin/sh\n" +
      "echo '{\"code\":\"invalid_database\",\"message\":\"broken.db: not a database\"}' >&2\n" +
      "head -c 70000 /dev/zero | tr '\\0' 'x' >&2\necho >&2\n" +
      "echo '{\"code\":\"backup_failed\",\"message\":\"one file failed\"}' >&2\nexit 1\n",
    { mode: 0o755 },
  );
  await assert.rejects(foregroundBackup(join(directory, "main.db"), {}, { PATH: process.env.PATH }, "unit", noisy),
    (e: unknown) => e instanceof LitebackupError && e.code === ErrorCode.backupFailed && e.message.includes("broken.db: not a database"));
});

test("a failed foreground backup lists every file diagnostic, however much output lies between", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-diagnostics-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const noisy = join(directory, "noisy");
  const logs = "head -c 70000 /dev/zero | tr '\\0' 'x' >&2\necho >&2\n";
  await writeFile(
    noisy,
    "#!/bin/sh\n" + logs +
      "echo '{\"code\":\"busy\",\"message\":\"/var/lib/app/a.sqlite: another session writes this database (host-b)\"}' >&2\n" +
      logs + logs +
      "echo '{\"code\":\"invalid_database\",\"message\":\"/var/lib/app/b.sqlite: not a database\"}' >&2\n" +
      logs +
      "echo '{\"code\":\"busy\",\"message\":\"2 files could not be backed up\"}' >&2\nexit 1\n",
    { mode: 0o755 },
  );
  await assert.rejects(foregroundBackup(join(directory, "main.db"), {}, { PATH: process.env.PATH }, "unit", noisy), (e: unknown) => {
    assert.ok(e instanceof LitebackupError);
    assert.equal(e.code, ErrorCode.busy);
    assert.equal(
      e.message,
      "busy: 2 files could not be backed up\n" +
        "/var/lib/app/a.sqlite: another session writes this database (host-b)\n" +
        "/var/lib/app/b.sqlite: not a database",
    );
    return true;
  });
});

test("a failed foreground backup counts each file once toward its diagnostic limit", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-repeated-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const repeating = join(directory, "repeating");
  await writeFile(
    repeating,
    "#!/bin/sh\n" +
      "for n in $(seq 25); do echo '{\"code\":\"busy\",\"message\":\"/var/lib/app/a.sqlite: another session writes this database (host-b)\"}' >&2; done\n" +
      "echo '{\"code\":\"invalid_database\",\"message\":\"/var/lib/app/b.sqlite: not a database\"}' >&2\n" +
      "echo '{\"code\":\"busy\",\"message\":\"2 files could not be backed up\"}' >&2\nexit 1\n",
    { mode: 0o755 },
  );
  await assert.rejects(foregroundBackup(join(directory, "main.db"), {}, { PATH: process.env.PATH }, "unit", repeating), (e: unknown) => {
    assert.ok(e instanceof LitebackupError);
    assert.equal(
      e.message,
      "busy: 2 files could not be backed up\n" +
        "/var/lib/app/a.sqlite: another session writes this database (host-b)\n" +
        "/var/lib/app/b.sqlite: not a database",
    );
    return true;
  });
});

test("the packages carry their license and where to find the source", async () => {
  const { readFile, readdir } = await import("node:fs/promises");
  const root = new URL("../../", import.meta.url);
  const sdk = JSON.parse(await readFile(new URL("package.json", root), "utf8"));
  assert.equal(sdk.license, "MIT");
  assert.deepEqual(sdk.repository, { type: "git", url: "git+https://github.com/litebackup/sdk.git", directory: "typescript" });
  assert.deepEqual(sdk.bugs, { url: "https://github.com/litebackup/sdk/issues" });
  assert.equal(sdk.homepage, "https://litebackup.com/sdk");
  for (const platform of await readdir(new URL("npm/", root))) {
    const binary = JSON.parse(await readFile(new URL(`npm/${platform}/package.json`, root), "utf8"));
    assert.equal(binary.license, "MIT", platform);
  }
});

test("a timeout longer than Node's timers waits for the daemon's answer", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/databases/acquire", async () => {
    await new Promise((resolve) => setTimeout(resolve, 100));
    return [200, { database: databaseStatus("tenants/42.db", "origin", "syncing", 0, 0), decision: "created" }];
  });
  const litebackup = new Litebackup({ socketPath: daemon.socketPath });
  await litebackup.connect();
  const acquired = await litebackup.databases.acquire("tenants/42.db", { path: "/var/lib/app/42.db", timeout: "720h" });
  assert.equal(acquired.decision, "created");
  assert.equal(daemon.received("/v1/databases/acquire")[0]!.body!.timeout_millis, 720 * 3600 * 1000);
});

test("refuses a shared runtime directory when XDG_RUNTIME_DIR is unset", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "litebackup-sdk-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const configurationPath = join(directory, "client.json");
  const environment = { TMPDIR: directory, HOME: join(directory, "user") };
  const runtimeRoot = join(directory, `litebackup-${userInfo().uid}`);
  assert.equal(sessionSocket(undefined, environment, configurationPath).socketPath, join(runtimeRoot, "litebackup", "default", "client.sock"));
  assert.equal(lstatSync(runtimeRoot).mode & 0o777, 0o700);
  await chmod(runtimeRoot, 0o777);
  assert.throws(() => sessionSocket(undefined, environment, configurationPath), (error: unknown) => error instanceof LitebackupError && error.code === "invalid_argument");
});

test("a cancelled connect stops waiting at once, and close() ends the launch command", { timeout: 15_000 }, async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "litebackup-sdk-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const pidFile = join(directory, "launch.pid");
  const binary = join(directory, "litebackup");
  await writeFile(binary, `#!/bin/sh\necho $$ > "${pidFile}"\nexec sleep 30\n`, { mode: 0o755 });
  const runtime = join(directory, "run");
  await mkdir(runtime, { mode: 0o700 });
  const client = new Litebackup({ session: "slowlaunch", binaryPath: binary, environment: { HOME: directory, XDG_RUNTIME_DIR: runtime, PATH: process.env.PATH } });
  const controller = new AbortController();
  const started = Date.now();
  const connecting = assert.rejects(client.connect({ signal: controller.signal }), { code: "cancelled" });
  while (!existsSync(pidFile)) await new Promise((resolve) => setTimeout(resolve, 10));
  controller.abort();
  await connecting;
  assert.ok(Date.now() - started < 5_000, "the cancelled connect stops waiting promptly");
  const pid = Number((await readFile(pidFile, "utf8")).trim());
  await client.close();
  const deadline = Date.now() + 5_000;
  let running = true;
  while (running && Date.now() < deadline) {
    try {
      process.kill(pid, 0);
      await new Promise((resolve) => setTimeout(resolve, 20));
    } catch {
      running = false;
    }
  }
  assert.equal(running, false, "close() leaves the launch command running");
});

test("launch_failed carries the launch command's own message, which it asks for as JSON", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-launch-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const binaryPath = join(directory, "litebackup");
  const argumentsFile = join(directory, "arguments");
  await writeFile(binaryPath, [
    "#!/bin/sh",
    `echo "$@" > '${argumentsFile}'`,
    `echo '{"event":"warning","code":"${specErrorCodes.notConfigured}","message":"the server waits for setup"}' >&2`,
    `echo '{"code":"${specErrorCodes.unauthenticated}","message":"this machine has not joined a server"}' >&2`,
    "exit 1",
    "",
  ].join("\n"), { mode: 0o755 });
  const client = new Litebackup({ binaryPath, session: "unit", environment: { PATH: process.env.PATH, HOME: directory, XDG_RUNTIME_DIR: directory } });
  await assert.rejects(client.connect(), (err: unknown) => err instanceof LitebackupError && err.code === ErrorCode.launchFailed &&
    err.message === "launch_failed: starting Litebackup failed: this machine has not joined a server");
  client.close();
  assert.equal(await readFile(argumentsFile, "utf8"), "launch --session unit --stdout-format json\n");
  assert.deepEqual(launchDenial("plain text\n"), { code: ErrorCode.launchFailed, message: "plain text" });
});

test("a launch that refuses another credential while locks are taken reports drain_required", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-drain-required-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const binaryPath = join(directory, "litebackup");
  await writeFile(binaryPath, [
    "#!/bin/sh",
    `echo '{"code":"${specErrorCodes.drainRequired}","message":"drain it first with litebackup drain, then change the key"}' >&2`,
    "exit 1",
    "",
  ].join("\n"), { mode: 0o755 });
  const client = new Litebackup({ binaryPath, session: "unit", environment: { PATH: process.env.PATH, HOME: directory, XDG_RUNTIME_DIR: directory } });
  await assert.rejects(client.connect(), (err: unknown) => err instanceof LitebackupError && err.code === ErrorCode.drainRequired &&
    err.message === "drain_required: starting Litebackup failed: drain it first with litebackup drain, then change the key");
  client.close();
});

test("a binary that is there but cannot run names why, at launch and in its message", async (t) => {
  const directory = await mkdtemp(join(tmpdir(), "lb-interpreter-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const binaryPath = join(directory, "litebackup");
  await writeFile(binaryPath, "#!/nonexistent/litebackup-interpreter\n", { mode: 0o755 });
  const client = new Litebackup({ binaryPath, session: "unit", environment: { PATH: process.env.PATH, HOME: directory, XDG_RUNTIME_DIR: directory } });
  await assert.rejects(client.connect(), (err: unknown) => err instanceof LitebackupError && err.code === ErrorCode.launchFailed &&
    err.message.includes(`starting ${binaryPath} failed: it cannot run because the interpreter its first line names is not on this machine: #!/nonexistent/litebackup-interpreter`));
  client.close();
  const missing = Object.assign(new Error("spawn ENOENT"), { code: "ENOENT" });
  const notDirectory = Object.assign(new Error("spawn ENOTDIR"), { code: "ENOTDIR" });
  assert.equal(startFailureMessage(binaryPath, notDirectory),
    `starting ${binaryPath} failed: it cannot run because the interpreter its first line names is not on this machine: #!/nonexistent/litebackup-interpreter`);
  const loaderMissing = join(directory, "native");
  await writeFile(loaderMissing, "\x7fELF", { mode: 0o755 });
  assert.equal(startFailureMessage(loaderMissing, missing),
    `starting ${loaderMissing} failed: it cannot run because its interpreter or dynamic loader is not on this machine`);
  const absent = join(directory, "absent");
  assert.equal(startFailureMessage(absent, missing), `starting ${absent} failed: spawn ENOENT`);
});

test("sync with durability bucket reads status until the bucket holds the synced version, and never sends the durability", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/databases/sync", () => [200, databaseStatus("app.db", "origin", "synced", 5, 3)]);
  let reads = 0;
  daemon.route("GET /v1/databases/get", () => [200, databaseStatus("app.db", "origin", "synced", 6, ++reads < 2 ? 4 : 5)]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  const status = await client.databases.sync("app.db", { durability: "bucket" });
  assert.equal(status.syncedBucket.version, 5);
  assert.equal(reads, 2);
  assert.deepEqual(daemon.received("/v1/databases/sync").map((request) => request.body), [{ name: "app.db" }]);

  // A bucket that never catches up ends in a timeout, and none is no durability a sync can wait for.
  daemon.route("GET /v1/databases/get", () => [200, databaseStatus("app.db", "origin", "synced", 5, 3)]);
  const started = Date.now();
  await assert.rejects(client.databases.sync("app.db", { durability: "bucket", timeout: "300ms" }), { code: ErrorCode.timeout });
  assert.ok(Date.now() - started < 2_000);
  await assert.rejects(client.databases.sync("app.db", { durability: "none" }), { code: ErrorCode.invalidArgument });
  const controller = new AbortController();
  setTimeout(() => controller.abort(), 100);
  await assert.rejects(client.databases.sync("app.db", { durability: "bucket", signal: controller.signal }), { code: ErrorCode.cancelled });
});

test("tryAcquire answers null when another machine holds the lock, and requireExisting sends existing", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/databases/acquire", (request) =>
    request.body!.name === "held.db"
      ? [409, { code: ErrorCode.lockUnavailable, message: "web-2 holds the write lock" }]
      : [200, { database: databaseStatus(String(request.body!.name), "origin", "syncing", 1, 1), decision: "local" }],
  );
  const client = new Litebackup({ socketPath: daemon.socketPath });
  assert.equal(await client.databases.tryAcquire("held.db"), null);
  await assert.rejects(client.databases.acquire("held.db"), { code: ErrorCode.lockUnavailable });
  assert.equal((await client.databases.tryAcquire("free.db", { requireExisting: true }))?.decision, "local");
  assert.deepEqual(daemon.received("/v1/databases/acquire").at(-1)!.body, { name: "free.db", existing: true, umask: process.umask() });
  daemon.route("POST /v1/databases/acquire", () => [404, { code: ErrorCode.notFound, message: "no such database" }]);
  await assert.rejects(client.databases.tryAcquire("gone.db", { requireExisting: true }), { code: ErrorCode.notFound });
});

test("events.watch yields only the asked types and name, and its cursor passes the skipped events", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  const event = (id: number, type: string, name: string) => ({ id, time: "2026-11-15T09:30:00Z", type, message: "", name });
  daemon.route("GET /v1/events/list", async (request) => {
    const after = Number(request.query.get("after_event_id"));
    if (after === 0) return [200, { events: [event(1, "synced", "app.db"), event(2, "role_changed", "other.db"), event(3, "role_changed", "app.db")], next_event_id: 3 }];
    if (after === 3) return [200, { events: [event(4, "synced", "app.db"), event(5, "denied", "app.db")], next_event_id: 5 }];
    await new Promise((resolve) => setTimeout(resolve, 20));
    return [200, { events: [], next_event_id: after }];
  });
  const client = new Litebackup({ socketPath: daemon.socketPath });
  const heard: [number, string][] = [];
  for await (const watched of client.events.watch({ types: ["role_changed", "denied"], name: "app.db" })) {
    heard.push([watched.id, watched.type]);
    assert.ok(watched.time instanceof Date);
    if (heard.length === 2) break;
  }
  assert.deepEqual(heard, [[3, "role_changed"], [5, "denied"]]);
  assert.deepEqual(daemon.received("/v1/events/list").map((request) => request.query.get("after_event_id")), [null, "3"]);
});

test("writerReady subtracts its round trip and is unavailable, not thrown, when the daemon is gone", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/databases/check-writer-readiness", async () => {
    await new Promise((resolve) => setTimeout(resolve, 100));
    return [200, { name: "app.db", ready: true, reason: null, lease_remaining_millis: 5050 }];
  });
  const client = new Litebackup({ socketPath: daemon.socketPath });
  const short = await client.databases.writerReady("app.db");
  assert.deepEqual([short.ready, short.reason, short.error], [false, "lease_short", null]);
  assert.ok(short.leaseRemainingMillis !== null && short.leaseRemainingMillis <= 4950, `lease ${short.leaseRemainingMillis}`);
  const ready = await client.databases.writerReady("app.db", { minimumLease: 1000 });
  assert.equal(ready.ready, true);
  assert.equal(daemon.received("/v1/databases/check-writer-readiness").at(-1)!.query.get("minimum_lease_millis"), "1000");
  const late = await client.databases.writerReady("app.db", { timeout: 20 });
  assert.deepEqual([late.ready, late.reason, late.leaseRemainingMillis, late.error?.code], [false, "unavailable", null, ErrorCode.timeout]);

  await daemon.stop();
  const gone = await client.databases.writerReady("app.db");
  assert.deepEqual([gone.ready, gone.reason, gone.error?.code], [false, "unavailable", ErrorCode.connectionFailed]);
  // The caller's own cancellation is unavailable too.
  const cancelled = await client.databases.writerReady("app.db", { signal: AbortSignal.abort() });
  assert.equal(cancelled.reason, "unavailable");
  await assert.rejects(client.databases.writerReady("app.db", { minimumLease: -1 }), { code: ErrorCode.invalidArgument });
});

test("writerReady never starts the daemon: with none running it is unavailable, and a later call still launches", async (t) => {
  const standIn = await credentialStandIn(t);
  const client = new Litebackup({ binaryPath: standIn.binaryPath, session: "unit", environment: standIn.environment });
  t.after(() => client.close());
  const readiness = await client.databases.writerReady("app.db");
  assert.deepEqual([readiness.ready, readiness.reason, readiness.error?.code], [false, "unavailable", ErrorCode.connectionFailed]);
  assert.deepEqual(await standIn.calls(), []);
  // The stand-in launches nothing that listens, so the connect fails after it ran.
  await assert.rejects(client.databases.get("app.db"));
  assert.deepEqual(await standIn.calls(), ["launch unset"]);
});

test("writerReady raises only invalid_argument, not_found, and closed", async (t) => {
  const daemon = await FakeDaemon.start(t);
  let answer: [number, unknown] = [404, { code: ErrorCode.notFound, message: "app.db is not tracked" }];
  daemon.route("GET /v1/databases/check-writer-readiness", () => answer);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  await assert.rejects(client.databases.writerReady("app.db"), { code: ErrorCode.notFound });
  answer = [400, { code: ErrorCode.invalidArgument, message: "bad minimum_lease_millis" }];
  await assert.rejects(client.databases.writerReady("app.db"), { code: ErrorCode.invalidArgument });
  answer = [200, "not a readiness"];
  const undecodable = await client.databases.writerReady("app.db");
  assert.deepEqual([undecodable.reason, undecodable.error?.code], ["unavailable", ErrorCode.invalidResponse]);
  client.close();
  await assert.rejects(client.databases.writerReady("app.db"), { code: ErrorCode.closed });
});

test("events.page returns a plain page and refuses after with cursor", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/events/list", () => [200, { events: [], next_event_id: 41 }]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  // A page that holds no events still has a next cursor: the position it read up to.
  assert.deepEqual(await client.events.page({ after: -1 }), { items: [], nextCursor: "41" });
  await assert.rejects(client.events.page({ after: 5, cursor: "5" }), { code: ErrorCode.invalidArgument });
  await assert.rejects(client.events.page({ after: 0, cursor: "5" }), { code: ErrorCode.invalidArgument });
  for (const cursor of ["WzVd", "05", "-1", "+5", "9223372036854775808"]) {
    await assert.rejects(client.events.page({ cursor }), { code: ErrorCode.invalidArgument }, cursor);
  }
  await assert.rejects(readAll(client.events.watch({ types: [] })), { code: ErrorCode.invalidArgument });
  assert.equal(daemon.received("/v1/events/list").length, 1);
});

test("events.page refuses an event ID or position above Number.MAX_SAFE_INTEGER as invalid_response, and such an after as invalid_argument", async (t) => {
  const daemon = await FakeDaemon.start(t);
  const event = (id: unknown) => ({ id, time: "2026-11-15T09:30:00Z", type: "synced", message: "", name: "app.db", role: null, path: null });
  let answer: unknown = { events: [event(exactInteger("9007199254740993"))], next_event_id: 5 };
  daemon.route("GET /v1/events/list", () => [200, answer]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  await assert.rejects(client.events.page(), { code: ErrorCode.invalidResponse });
  answer = { events: [], next_event_id: exactInteger("9007199254740993") };
  await assert.rejects(client.events.page({ after: -1 }), { code: ErrorCode.invalidResponse });
  // The largest cursor is sent exactly as given; the daemon's answer at that position is past what a number holds.
  answer = { events: [], next_event_id: exactInteger("9223372036854775807") };
  await assert.rejects(client.events.page({ cursor: "9223372036854775807" }), { code: ErrorCode.invalidResponse });
  assert.equal(daemon.received("/v1/events/list").at(-1)!.query.get("after_event_id"), "9223372036854775807");
  answer = { events: [event(Number.MAX_SAFE_INTEGER)], next_event_id: Number.MAX_SAFE_INTEGER };
  const largest = await client.events.page({ after: Number.MAX_SAFE_INTEGER - 1 });
  assert.deepEqual([largest.items[0]!.id, largest.nextCursor], [Number.MAX_SAFE_INTEGER, String(Number.MAX_SAFE_INTEGER)]);
  const sent = daemon.received("/v1/events/list").length;
  await assert.rejects(client.events.page({ after: Number.MAX_SAFE_INTEGER + 1 }), { code: ErrorCode.invalidArgument });
  await assert.rejects(readAll(client.events.watch({ after: Number.MAX_SAFE_INTEGER + 1 })), { code: ErrorCode.invalidArgument });
  assert.equal(daemon.received("/v1/events/list").length, sent);
});

test("events.watch reports an event ID above Number.MAX_SAFE_INTEGER as invalid_response and never yields it rounded", { timeout: 10_000 }, async (t) => {
  const daemon = await FakeDaemon.start(t);
  const event = (id: unknown) => ({ id, time: "2026-11-15T09:30:00Z", type: "synced", message: "", name: "app.db", role: null, path: null });
  let longPolls = 0;
  daemon.route("GET /v1/events/list", () => {
    longPolls += 1;
    if (longPolls === 1) return [200, { events: [event(exactInteger("9007199254740993"))], next_event_id: exactInteger("9007199254740993") }];
    return [200, { events: [event(7)], next_event_id: 7 }];
  });
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  const errors: string[] = [];
  const heard: number[] = [];
  for await (const watched of client.events.watch({ onError: (error) => errors.push(error.code) })) {
    heard.push(watched.id);
    break;
  }
  assert.deepEqual(errors, [ErrorCode.invalidResponse]);
  assert.deepEqual(heard, [7]);
  // The failed long-poll moved nothing: the retry reads on from the same position.
  assert.deepEqual(daemon.received("/v1/events/list").map((request) => request.query.get("after_event_id")), [null, null]);
});

test("list iterators stop when the daemon repeats a cursor", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("GET /v1/databases/list", () => [200, { databases: [databaseStatus("app.db", "origin", "synced", 1, 1)], next_cursor: "same" }]);
  daemon.route("GET /v1/backup-rules/list", () => [200, { rules: [{ id: "rule" }], next_cursor: "same" }]);
  daemon.route("GET /v1/replicas/list", () => [200, { prefixes: [], replicas: [], next_cursor: "same" }]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  const names: string[] = [];
  for await (const database of client.databases.list()) names.push(database.name);
  assert.deepEqual(names, ["app.db", "app.db"]);
  const rules: string[] = [];
  for await (const rule of client.backups.list()) rules.push(rule.id);
  assert.deepEqual(rules, ["rule", "rule"]);
  await client.replicas.list();
  for (const path of ["/v1/databases/list", "/v1/backup-rules/list", "/v1/replicas/list"]) {
    assert.deepEqual(daemon.received(path).map((request) => request.query.get("cursor")), [null, "same"], path);
  }
});

test("backups.once refuses durability none before it runs anything", async () => {
  const client = new Litebackup({ binaryPath: "/nonexistent/litebackup", session: "unit" });
  await assert.rejects(client.backups.once("app.db", { durability: "none" }), { code: ErrorCode.invalidArgument });
  client.close();
});
