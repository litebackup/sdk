// Lifecycle's drain report and its SIGTERM handling, in a child process
// the signal really ends.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { test } from "node:test";

import { Lifecycle, Litebackup, LitebackupError } from "../src/index.js";
import { databaseStatus, FakeDaemon } from "./fake.js";

const indexURL = new URL("../src/index.js", import.meta.url).href;

test("a drain with failures rejects with unavailable naming each", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/sessions/shutdown", () => [200, {
    released_count: 0,
    failures: [
      { name: "app.sqlite", code: "unavailable", message: "the server did not answer" },
      { name: "jobs.sqlite", code: "still_open", message: "jobs.sqlite is open" },
    ],
  }]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  const closed: string[] = [];
  const lifecycle = new Lifecycle(client, { drainOnShutdown: true, close: () => closed.push("close") });
  await lifecycle.start();
  await assert.rejects(lifecycle.shutdown(), (error: unknown) => {
    assert.ok(error instanceof LitebackupError);
    assert.equal(error.code, "unavailable");
    assert.equal(error.message, "unavailable: drain incomplete: app.sqlite: unavailable: the server did not answer; jobs.sqlite: still_open: jobs.sqlite is open");
    return true;
  });
  // A second call returns the first one's rejection without draining again.
  await assert.rejects(lifecycle.shutdown());
  assert.deepEqual(closed, ["close"]);
  assert.equal(daemon.received("/v1/sessions/shutdown").length, 1);
});

/** What the child adds to one Lifecycle: an app listener of its own, or a second Lifecycle. */
type ChildSetup = "default" | "own" | "second";

/** Starts a child that starts a Lifecycle with drainOnShutdown, signals it once it is ready, and returns how it ended. */
async function signalledChild(socketPath: string, setup: ChildSetup): Promise<{ code: number | null; signal: NodeJS.Signals | null; stdout: string }> {
  const script = `
    const { Lifecycle, Litebackup } = await import(${JSON.stringify(indexURL)});
    const lifecycle = new Lifecycle(new Litebackup({ socketPath: process.argv[1] }), { drainOnShutdown: true, close: () => console.log("closed") });
    await lifecycle.start();
    if (process.argv[2] === "second") {
      const second = new Lifecycle(new Litebackup({ socketPath: process.argv[1] }), { drainOnShutdown: true, close: () => console.log("second closed") });
      await second.start();
    }
    if (process.argv[2] === "own") {
      process.on("SIGTERM", async () => {
        console.log("app listener");
        await lifecycle.shutdown();
        process.exit(7);
      });
    }
    setInterval(() => {}, 60_000);
    console.log("ready");
  `;
  const child = spawn(process.execPath, ["--input-type=module", "-e", script, socketPath, setup], { stdio: ["ignore", "pipe", "inherit"] });
  let stdout = "";
  child.stdout.setEncoding("utf8").on("data", (chunk: string) => {
    stdout += chunk;
    if (chunk.includes("ready")) child.kill("SIGTERM");
  });
  const [code, signal] = (await once(child, "exit")) as [number | null, NodeJS.Signals | null];
  return { code, signal, stdout };
}

test("SIGTERM with no listener of the app's closes, drains, and ends the process with the signal", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/sessions/shutdown", () => [200, { released_count: 1, failures: [] }]);
  const ended = await signalledChild(daemon.socketPath, "default");
  assert.equal(ended.signal, "SIGTERM");
  assert.match(ended.stdout, /closed/);
  assert.equal(daemon.received("/v1/sessions/shutdown").length, 1);
});

test("SIGTERM with a listener of the app's leaves the shutdown and the exit to it", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/sessions/shutdown", () => [200, { released_count: 1, failures: [] }]);
  const ended = await signalledChild(daemon.socketPath, "own");
  assert.equal(ended.code, 7);
  assert.match(ended.stdout, /app listener\nclosed/);
  assert.equal(daemon.received("/v1/sessions/shutdown").length, 1);
});

test("SIGTERM with two Lifecycles and no listener of the app's shuts both down and ends the process with the signal", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/sessions/shutdown", () => [200, { released_count: 1, failures: [] }]);
  const ended = await signalledChild(daemon.socketPath, "second");
  assert.equal(ended.signal, "SIGTERM");
  assert.match(ended.stdout, /^closed$/m);
  assert.match(ended.stdout, /^second closed$/m);
  assert.equal(daemon.received("/v1/sessions/shutdown").length, 2);
});

test("start listens for signals only once every database is acquired", async (t) => {
  const daemon = await FakeDaemon.start(t);
  let answer: (() => void) | undefined;
  const answered = new Promise<void>((resolve) => (answer = resolve));
  let acquiring: (() => void) | undefined;
  const acquireSent = new Promise<void>((resolve) => (acquiring = resolve));
  daemon.route("POST /v1/databases/acquire", async () => {
    acquiring!();
    await answered;
    return [200, { database: { ...databaseStatus("app.sqlite", "origin", "synced", 1, 1), acquired: true }, decision: "matched" }];
  });
  daemon.route("POST /v1/sessions/shutdown", () => [200, { released_count: 1, failures: [] }]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  const lifecycle = new Lifecycle(client, { acquire: [{ name: "app.sqlite", path: "app.sqlite" }], drainOnShutdown: true });
  const listeners = process.listenerCount("SIGTERM");
  const started = lifecycle.start();
  await acquireSent;
  assert.equal(process.listenerCount("SIGTERM"), listeners);
  answer!();
  await started;
  assert.equal(process.listenerCount("SIGTERM"), listeners + 1);
  await lifecycle.shutdown();
  assert.equal(process.listenerCount("SIGTERM"), listeners);
});

test("start refuses a database a backup rule tracks, which the acquire answers without the lock, and stops", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/databases/acquire", (request) => [200, { database: databaseStatus(String(request.body?.name), "origin", "synced", 1, 1), decision: "matched" }]);
  const client = new Litebackup({ socketPath: daemon.socketPath });
  t.after(() => client.close());
  const lifecycle = new Lifecycle(client, {
    acquire: [{ name: "app.sqlite", path: "app.sqlite" }, { name: "jobs.sqlite", path: "jobs.sqlite" }],
    drainOnShutdown: true,
  });
  const listeners = process.listenerCount("SIGTERM");
  await assert.rejects(lifecycle.start(), (error: unknown) => {
    assert.ok(error instanceof LitebackupError);
    assert.equal(error.code, "invalid_argument");
    assert.match(error.message, /app\.sqlite/);
    return true;
  });
  assert.equal(daemon.received("/v1/databases/acquire").length, 1);
  assert.equal(process.listenerCount("SIGTERM"), listeners);
});
