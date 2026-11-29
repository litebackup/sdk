// The README's code blocks must run as pasted into an empty directory.
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { readFileSync } from "node:fs";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { FakeDaemon } from "./fake.js";

const execFileAsync = promisify(execFile);

const readme = readFileSync(new URL("../../README.md", import.meta.url), "utf8");
const blocks = [...readme.matchAll(/```ts\n([\s\S]*?)```/g)].map((match) => match[1]!);

test("README code blocks create what they use", () => {
  assert.ok(blocks.length > 0);
  for (const block of blocks) {
    for (const [, directory] of block.matchAll(/new (?:Database|DatabaseSync)\((?:path|"([^"]*)")/g)) {
      const opened = directory ?? /const path = "([^"]*)"/.exec(block)?.[1];
      assert.ok(opened, block);
      const parent = opened.includes("/") ? opened.slice(0, opened.lastIndexOf("/")) : undefined;
      if (parent) assert.match(block, new RegExp(`mkdirSync\\("${parent}", \\{ recursive: true \\}\\)`), block);
    }
    for (const [, table] of block.matchAll(/INSERT INTO (\w+)/g)) {
      assert.match(block, new RegExp(`CREATE TABLE (IF NOT EXISTS )?${table}\\b`), block);
    }
    for (const [, used] of block.matchAll(/\b(db|litebackup)\./g)) {
      assert.match(block, new RegExp(`const ${used} = |\\(${used}\\) =>`), `${used} is not defined in:\n${block}`);
    }
  }
});

test("README lists the packages its code blocks import", () => {
  const install = /npm install ([^`]*)`/.exec(readme)?.[1]?.split(" ") ?? [];
  for (const block of blocks) {
    for (const [, specifier] of block.matchAll(/from "([^"]+)"/g)) {
      if (specifier!.startsWith("node:")) continue;
      const name = specifier!.startsWith("@") ? specifier!.split("/").slice(0, 2).join("/") : specifier!.split("/")[0]!;
      assert.ok(install.includes(name), `${name} is missing from the install command`);
    }
  }
});

test("README's first example runs against a daemon", async (t) => {
  const daemon = await FakeDaemon.start(t);
  daemon.route("POST /v1/backup-rules/start", () => [200, { id: "rule-1" }]);
  const directory = await mkdtemp(join(tmpdir(), "lb-readme-"));
  // The script sits in this package so that "@litebackup/sdk" resolves to the built SDK.
  const script = join(dirname(fileURLToPath(import.meta.url)), `readme-example-${process.pid}.mjs`);
  t.after(async () => {
    await rm(directory, { recursive: true, force: true });
    await rm(script, { force: true });
  });
  await writeFile(script, blocks[0]!);
  const { stdout } = await execFileAsync(process.execPath, [script], { cwd: directory, env: { PATH: process.env.PATH, HOME: directory, XDG_RUNTIME_DIR: daemon.directory, LITEBACKUP_SESSION: "unit" } });
  assert.equal(stdout.trim(), "rule-1");
  assert.equal(daemon.received("/v1/backup-rules/start").length, 1);
  assert.equal(daemon.received("/v1/backup-rules/start")[0]!.body?.path, join(directory, "data/main.sqlite"));
});
