import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { test } from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { SessionCleanup } from "./support/session-cleanup.js";

for (const [name, command, arguments_] of [
  ["spawn fails", "/missing-session-cleanup", []],
  ["exits successfully early", "python3", ["-c", "pass"]],
  ["exits early", "python3", ["-c", "raise SystemExit(2)"]],
  ["closes its input", "python3", ["-c", "import os, time; os.close(0); time.sleep(0.2)"]],
] as const) {
  test(`session cleanup still stops registered children when it ${name}`, { timeout: 10_000 }, async () => {
    const child = spawn("python3", ["-c", "import time; time.sleep(60)", name]);
    const exited = once(child, "exit");
    const cleanup = new SessionCleanup(command, [...arguments_]);
    cleanup.register({ pid: child.pid!, arguments: child.spawnargs });
    try {
      await delay(100);
      try {
        cleanup.register({ pid: child.pid!, arguments: child.spawnargs });
      } catch {
        // Registration reports a failure already seen by the child listeners.
      }
      await assert.rejects(cleanup.stop());
      const [, signal] = await exited;
      assert.equal(signal, "SIGKILL");
    } finally {
      child.kill();
    }
  });
}
