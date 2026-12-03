# Back up SQLite from a disposable worker

Give the worker access to the SQLite file and its WAL, writable temporary
storage, network access to the server, and the value of `LITEBACKUP_API_KEY`
from **Machines → Add machine**. Select **Multiple machines** for recurring
jobs and allow enough uses for each call and any retries that join.
Await the upload to your server before the invocation returns.

```ts
import { Litebackup } from "@litebackup/sdk";

const litebackup = new Litebackup();
export async function handler(): Promise<void> { // vocabulary:allow the name the serverless platform calls
  await litebackup.backups.once("/data/main.sqlite", { timeout: "10m" });
}
```

Each fresh invocation joins with a temporary identity scoped by the token.
A running job renews its 15-minute credential. Completion or cancellation
releases the writer lease and retires the identity. After forced termination,
lease and credential expiry allow another job to proceed. No plan limits machines.
Each job consumes one token use, including jobs interrupted by a crash. Jobs
writing the same name concurrently receive
`busy`. A worker with an existing joined session can reuse its identity.

Continuous backup needs a process and local storage that survive between
invocations. See [Docker](sqlite-docker.md) for a persistent application.

A job's identity is limited to backups and expires 15 minutes after its last
renewal. An app that runs for hours on autoscaled or spot machines instead
joins with an ephemeral join token and runs under `litebackup run`: each
machine gets a full machine identity that its drain removes, and the server
removes one that vanishes. See
[ephemeral machines](litebackup-client.md#ephemeral-machines).
