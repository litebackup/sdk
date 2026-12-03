# Back up an agent fleet

On the server, create a token for 20 agents rolling out over the next day.

```sh
litebackup server join-token create --name agents --namespace agents --uses 20 --lifetime 24h
```

Distribute the token with the server address as `LITEBACKUP_API_KEY`. Each machine
needs its own persistent client state directory. Start a rule on each machine
with a distinct remote name in the token's namespace.

```ts
import { hostname } from "node:os";
import { Litebackup } from "@litebackup/sdk";

const litebackup = new Litebackup();
await litebackup.backups.start("/data/agent.sqlite", { name: hostname() + ".sqlite" });
```

Each first join consumes one token use; machines do not count against the
plan, databases do. Each machine keeps an independently revocable identity.
Restarting with the saved session reuses that identity. Token expiry ends new
joins. Remove a machine in the console to revoke its access.

For autoscaled and short-lived machines, create the token with
`litebackup server join-token create --name autoscaled --ephemeral --uses 0 --lifetime 30d`.
An ephemeral machine is removed when it drains, and the server deletes one
that stops without a drain once it stays offline past
`--ephemeral-machine-expiry` (15 minutes by default), so stopped machines
never pile up. Each join, a rejoin after expiry included, uses the token once.
