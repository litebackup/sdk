# How to back up SQLite in Docker with Litebackup

Keep your SQLite files on a persistent volume, and run the Litebackup client
in the same container as your app. The app writes locally while the client
syncs in the background. The volume keeps those files available across
container replacements.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Install a pinned CLI in your own Dockerfile](#install-a-pinned-cli-in-your-own-dockerfile)
- [Run the example app](#run-the-example-app)
- [Persist the database and client state](#persist-the-database-and-client-state)
- [Replace the container and keep the data](#replace-the-container-and-keep-the-data)
- [Stop the container without waiting for the lease](#stop-the-container-without-waiting-for-the-lease)
- [Check the remote backup](#check-the-remote-backup)

<!-- mdformat-toc end -->

## Install a pinned CLI in your own Dockerfile

Use the following Dockerfile for a Linux image, or copy the three `ARG` lines, `ADD`, and `RUN` into
your application's image stage. BuildKit sets `TARGETARCH` to `amd64` or `arm64`. Pin the exact
release version and the SHA-256 of its plain Linux executable for that architecture in your build
configuration. The signed CLI release metadata lists the executable checksum as
`artifacts[].sha256`. The build fails if the downloaded bytes differ. [Release
metadata](https://litebackup.com/pkg/metadata)

```dockerfile
# syntax=docker/dockerfile:1.10
FROM debian:bookworm-slim
ARG TARGETARCH
ARG LITEBACKUP_VERSION
ARG LITEBACKUP_SHA256
ADD --chmod=0755 --checksum=sha256:${LITEBACKUP_SHA256} \
    https://litebackup-cdn.com/litebackup/${LITEBACKUP_VERSION}/litebackup-linux-${TARGETARCH} \
    /usr/local/bin/litebackup
RUN litebackup version
```

Build the [standalone example](../examples/docker/cli.Dockerfile) with those two values. For a
multi-platform release, supply the matching checksum in each platform's build.

```sh
# artifacts[].sha256 of litebackup-linux-amd64 for 2.1.0-beta.1 in the release metadata
LITEBACKUP_SHA256=...
docker build -f examples/docker/cli.Dockerfile --platform linux/amd64 \
  --build-arg LITEBACKUP_VERSION=2.1.0-beta.1 \
  --build-arg LITEBACKUP_SHA256="$LITEBACKUP_SHA256" \
  -t litebackup-cli:pinned .
docker run --rm litebackup-cli:pinned litebackup version
```

Supply `LITEBACKUP_API_KEY` at container runtime. A scheduled container can run
`litebackup backup /data/main.sqlite` as its command. Applications can register continuous backup
with the matching SDK as shown below.

## Run the example app

[Install a Litebackup server](litebackup-server.md) and copy a join token from
**Machines → Add machine**. Build `litebackup-cli:pinned` as above using a CLI release matching the
SDK. From the SDK repository root, run

```sh
export LITEBACKUP_API_KEY='JOIN_TOKEN@your-instance.litebackup.cloud'
docker compose -f examples/docker/compose.yaml up --build -d
curl -X POST http://localhost:3000
curl http://localhost:3000
```

The example stores a visit count in `/data/main.sqlite`. Each POST adds a row;
a GET returns the count. It binds the host port to localhost. You can set
`APP_PORT` if port 3000 is already in use.

The [app](../examples/docker/app.mjs) uses Node's SQLite driver and registers
the file with `backups.start()`. Its [Dockerfile](../examples/docker/Dockerfile)
builds the SDK from this repository, copies the matching Linux CLI, and runs as `node` (UID 1000).
[Compose](../examples/docker/compose.yaml) starts the container again after a
host reboot. The join token is only needed for the client's first join; the client keeps its key
while the variable holds the same token.

## Persist the database and client state

| Path in the example       | Volume               | Purpose                                          |
| ------------------------- | -------------------- | ------------------------------------------------ |
| `/data`                   | `databases`          | The database and its SQLite journal files        |
| `/state`                  | `client-state`       | Client identity and saved backup rules           |
| `/tmp/litebackup-runtime` | Container filesystem | Temporary socket directory; recreated on startup |

Mount the whole database directory so `main.sqlite` and its `-wal` and `-shm`
files stay together. Keep client state persistent too, so a replacement
container reconnects as the same machine.

For an existing app, use the same mounts and set `XDG_STATE_HOME=/state`.
Match the container UID and volume permissions to your app. The client needs
access to the same database paths your SDK passes to it. Only one client
should use a particular state volume at a time.

See the [client guide](litebackup-client.md#containers-and-short-lived-jobs)
for runtime details. The SDK includes Linux x64 and arm64 binaries; retain
npm's optional dependencies in the image.

## Replace the container and keep the data

```sh
docker compose -f examples/docker/compose.yaml up -d --force-recreate
curl http://localhost:3000
```

The count remains because Compose reattaches the named volumes. Ordinary
`docker compose down` also keeps these volumes. Use `down -v` only when you
intend to delete the example's database and client state.

Keep normal app startup free of upload waits. A [short-lived backup job](sqlite-backup-script.md)
using temporary files should wait for the bucket before removing those files.
For a Kubernetes schedule, use the [CronJob example](sqlite-cron-backup.md#kubernetes-cronjob).

## Stop the container without waiting for the lease

`docker stop` sends SIGTERM to the container's PID 1 and kills it after ten
seconds. Make `litebackup run` PID 1, so it passes the signal to your app,
drains once the app exits, and the next container acquires at once:

```dockerfile
ENTRYPOINT ["litebackup", "run", "--acquire", "app.sqlite=/data/app.sqlite", "--"]
CMD ["node", "app.mjs"]
```

Give the drain time: `docker stop --time 60`, or `stop_grace_period: 60s`
in Compose. Join with an ephemeral token so replaced containers do not pile
up as machines. See the [client guide](litebackup-client.md#run-your-app-under-litebackup-run).

## Check the remote backup

Open the Litebackup console to see `main.sqlite` and its server and bucket
versions. Use the [restore guide](sqlite-restore.md) to restore it into a new
file on another joined machine and inspect the data.
