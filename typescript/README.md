# Litebackup for TypeScript

Use SQLite in production with TypeScript. Litebackup adds continuous backups,
live read replicas, and automatic failover while your app keeps its SQLite driver.

Install the SDK and a
driver with `npm install @litebackup/sdk better-sqlite3` on Linux or macOS
with Node.js 22 or later.
In **Machines → Add machine**, copy the value for `LITEBACKUP_API_KEY` and set
it in your application's environment. An API key followed by @ and your server
address works too.

```ts
import { mkdirSync } from "node:fs";
import Database from "better-sqlite3";
import { Litebackup } from "@litebackup/sdk";

mkdirSync("data", { recursive: true });
const path = "data/main.sqlite";
const db = new Database(path);
const litebackup = new Litebackup();
const rule = await litebackup.backups.start(path);
console.log(rule.id);
```

The rule is saved locally before listing and uploads finish. Call
`backups.start` on every start: the same path and settings return the saved
rule. Keep the daemon and its local state on persistent storage.

A change waits at most the rule's backup latency before the daemon sends it
to your server. Pass `latency` (milliseconds, or a string such as `"2s"`), from
1 ms up to a day, to set it for the rule; the server's, 10 s unless it sets
another, applies otherwise. `databases.sync(name)` skips that wait: it backs
the database up right away and returns once your server has it.

Code that has the handle but not its path can ask SQLite which file the
handle opened, which is what the path helpers do:

```ts
import { mkdirSync } from "node:fs";
import Database from "better-sqlite3";
import { Litebackup } from "@litebackup/sdk";

mkdirSync("data", { recursive: true });
const db = new Database("data/main.sqlite");
const file = db.prepare("SELECT file FROM pragma_database_list WHERE name = 'main'").pluck().get() as string;
const litebackup = new Litebackup();
await litebackup.backups.start(file); // an empty file means in-memory: nothing to back up
```

Each driver has its own subpath export with `databasePath(db)`, which runs that
query, refuses in-memory databases with `invalid_argument`, and never guesses
what a handle is:

| Import                           | Path of a handle                | Pool adapter                  |
| -------------------------------- | ------------------------------- | ----------------------------- |
| `@litebackup/sdk/better-sqlite3` | `databasePath(db, { schema? })` | `adapter(Database, options?)` |
| `@litebackup/sdk/node-sqlite`    | `databasePath(db, { schema? })` | `adapter(options?)`           |
| `@litebackup/sdk/drizzle`        | `databasePath(drizzleDb)`       | the client's adapter          |

With any other driver, pass the filename, a `file:` URL, or the result of that query.

The SDK needs Node.js 22 or later. `@litebackup/sdk/node-sqlite` needs
`node:sqlite`, available without a flag from Node.js 22.13, and its
`databasePath` needs Node.js 24 for `DatabaseSync.location()`; on older
releases, pass the path you opened. `@litebackup/sdk/drizzle` loads
`node:sqlite` only for a node:sqlite client, so better-sqlite3 clients work on
any supported Node.js.

For databases that move between machines, a pool leases each one: the first
call acquires its write lock and opens it, later calls reuse both, and the
pool releases it after a minute unused (`idleRelease`), on `release`, or on
`close`. Another machine's lease with `lockTimeout` gets the lock once this
one is released:

```ts
import { Litebackup } from "@litebackup/sdk";
import { adapter } from "@litebackup/sdk/node-sqlite";

const litebackup = new Litebackup();
const pool = litebackup.databases.pool({ adapter: adapter() });
// The first lease creates data/agents/ and an empty file when nothing is there yet.
await pool.lease("agents/42.sqlite", { path: "data/agents/42.sqlite" },
  (db) => {
    db.exec("CREATE TABLE IF NOT EXISTS steps (body TEXT NOT NULL)");
    db.prepare("INSERT INTO steps (body) VALUES (?)").run("tests passed");
  });
await pool.close();
```

An acquire creates a database neither the server nor this machine has, an
empty file at its path. `databases.acquire(name, { requireExisting: true })`,
and a lease with `requireExisting: true`, refuse it with `not_found` instead.
`databases.tryAcquire` answers `null`, not `lock_unavailable`, while another
machine holds the lock.

To run a database on several machines, start a failover on each. The first
machine to take the write lock is the origin; the others keep readonly
replicas and take over when its lease runs out. `writerReady()` tells a health
check whether this machine may take a write now:

```ts
import { mkdirSync } from "node:fs";
import { createServer } from "node:http";
import { Litebackup } from "@litebackup/sdk";

mkdirSync("data", { recursive: true });
const litebackup = new Litebackup();
const failover = await litebackup.failovers.start("data/app.sqlite", {
  onRoleChange: (role) => console.log(`this machine is now ${role}`),
});
createServer(async (_request, response) => {
  const readiness = await failover.writerReady();
  response.statusCode = readiness.ready ? 200 : 503;
  response.end(readiness.reason ?? "ready");
}).listen(8080);
```

`writerReady` never starts the daemon. A daemon that is not running, does
not answer within the timeout (500 ms by default), or answers with an error
makes it answer `unavailable` with the error attached rather than throw; only
a bad argument, an untracked name, and a closed client throw. A lease within
`minimumLease` (5 s by default) of running out answers `lease_short`. A
callback that throws does not stop the failover: `onError` hears what it
threw.

An app that owns its databases outright acquires them at startup and drains its
session at shutdown with `Lifecycle`:

```ts
import { mkdirSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { DatabaseSync } from "node:sqlite";
import { Lifecycle, Litebackup } from "@litebackup/sdk";

mkdirSync("data", { recursive: true });
let db: DatabaseSync | undefined;
let server: Server | undefined;
const litebackup = new Litebackup();
const lifecycle = new Lifecycle(litebackup, {
  acquire: [{ name: "app.sqlite", path: "data/app.sqlite" }],
  drainOnShutdown: true,
  close: async () => {
    await new Promise((done) => (server ? server.close(done) : done(undefined)));
    db?.close();
  },
});
await lifecycle.start(); // before the app opens data/app.sqlite
db = new DatabaseSync("data/app.sqlite");
server = createServer((_request, response) => response.end("ok")).listen(8080);
```

`start()` acquires each `{ name, path }` in order, waiting up to five minutes
for the lock of a predecessor that stopped without a drain; a refused acquire
rejects with the daemon's error. A database in `acquire` must not also be a
`backups.start` source: the rule keeps its lock, so `start()` refuses it with
`invalid_argument`. `shutdown()` runs `close`, then, with
`drainOnShutdown` (default false), calls `session.shutdown()`: it syncs every
database, releases each lock, and stops the session's daemon, which other
processes may share. A drain with failures rejects with `unavailable`
(`drain incomplete: <name>: <code>: <message>; ...`).

With `drainOnShutdown`, `start()` listens for SIGTERM and SIGINT once every
database is acquired; a signal before then ends the process as Node does by
default. When the app has no listener of its own (another `Lifecycle`'s does
not count), the signal runs `shutdown()`, writes a failure to stderr, and ends
the process with the signal; a second signal ends it at once. When the app
listens itself, its listener calls `await lifecycle.shutdown()` and exits.
Under `litebackup run`, which drains after the app exits, the second drain is
harmless. Under `litebackup run --drain-durability bucket`, leave
`drainOnShutdown` off: the SDK's drain waits only for the server.

`pool.use(name, work)` keeps a backup rule's database open between calls
instead, and brings it back first when the rule offloaded it. Under a rule
saved with `offloadRollbackJournal`, a rollback-journal database closes as
soon as no `use` call runs, so the rule can offload it safely. The adapters
open existing files only, refusing a missing one with `not_found`.
The adapters roll back what the work did not commit and never commit for you.
For a scheduled job, await a foreground backup. It returns once your server has
the version, which is enough in most cases; pass
`{ durability: Durability.bucket }` to wait for the bucket too:

```ts
import Database from "better-sqlite3";
import { Litebackup } from "@litebackup/sdk";

const path = "export.sqlite";
const db = new Database(path);
db.exec("CREATE TABLE IF NOT EXISTS reports (body TEXT NOT NULL)");
db.prepare("INSERT INTO reports (body) VALUES (?)").run("nightly");
db.close();

const litebackup = new Litebackup();
await litebackup.backups.once(path);
```

Every operation takes a `signal`; aborting stops the local wait, and the
daemon may still finish. Errors are `LitebackupError` with `code`, `message`,
`status`, `requestId`, and `field`; `isCode(error, ErrorCode.lockUnavailable)`
tests the code and narrows `error` in a `catch` block. A `rule_exists` error's
`rule` is the saved rule, and a `lease_cleanup_failed` error's `leaseCleanup`
names the database a pool could not close or release.

Event IDs and `after` are numbers, so they stop at `Number.MAX_SAFE_INTEGER`
(2^53−1). A larger `after` is `invalid_argument`, and an event ID or log
position above it from the daemon is `invalid_response` in `events.page`,
`events.watch`, and failovers, never a rounded ID. A page's `cursor` is text
and is sent exactly as given. See the [SDK reference](https://github.com/litebackup/sdk/blob/main/docs/sdk-reference.md),
[integrations](https://github.com/litebackup/sdk/blob/main/docs/sqlite-integrations.md), and
[changelog](https://github.com/litebackup/sdk/blob/main/CHANGELOG.md).
