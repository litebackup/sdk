# How to back up SQLite databases in Go

Install a [server](litebackup-server.md), copy a join token from **Machines → Add machine**,
and install the client command where the Go app runs:

```sh
curl -fsSL https://litebackup.com/cli.sh | bash
go get github.com/litebackup/sdk/v2/litebackup
export LITEBACKUP_API_KEY='JOIN_TOKEN@your-instance.litebackup.cloud'
```

The SDK starts the local client when needed. It uses `ConnectArgs.BinaryPath`,
then `LITEBACKUP_PATH`, then `litebackup` on `PATH`, then
`~/.local/bin/litebackup`, where the installer puts it for a user other than
root. It refuses a client older than 2.0.0 with `daemon_unsupported`. Your
application can use any SQLite driver.

<!-- mdformat-toc start --slug=github --no-anchors --maxlevel=2 --minlevel=2 -->

- [Continuous backup](#continuous-backup)
- [One-shot backup](#one-shot-backup)
- [Register the database the app opens](#register-the-database-the-app-opens)
- [Acquire at startup, drain at shutdown](#acquire-at-startup-drain-at-shutdown)
- [Serve many databases from a pool](#serve-many-databases-from-a-pool)
- [Iterate pages](#iterate-pages)
- [Replica and restore](#replica-and-restore)

<!-- mdformat-toc end -->

## Continuous backup

This complete program registers an existing file and stays up. Registration
does not wait for server or bucket durability.

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/litebackup/sdk/v2/litebackup"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	client, err := litebackup.Connect(ctx, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	_, err = client.Backups.Start(ctx, "/var/lib/app/main.sqlite", nil)
	if err != nil {
		log.Fatal(err)
	}
	// Start your application here. The daemon syncs in the background.
	<-ctx.Done()
}
```

`Close()` closes the SDK connection; the daemon and backup rule remain.
Use a [service install](litebackup-client.md) for daemon restart and reboot handling.

For tenants, change the registration to a glob:

```go
_, err = client.Backups.Start(ctx, "/var/lib/app/tenants/*.sqlite", &litebackup.StartBackupArgs{
	Prefix: "tenants/",
})
```

A change waits at most the rule's backup latency before the daemon sends it
to your server. `StartBackupArgs.Latency` sets it for the rule, from 1 ms up
to a day; the server's, 10 s unless it sets another, applies when it is zero.
`client.Databases.Sync(ctx, name, nil)` skips that wait: it backs the database up right away
and returns once your server has it.

## One-shot backup

Run the foreground backup with a timeout for scheduled jobs. `Backups.Once`
runs the `litebackup` command and never needs the daemon.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/litebackup/sdk/v2/litebackup"
)

func backupPaths() error {
	if len(os.Args) < 2 {
		return errors.New("provide at least one SQLite path")
	}
	ctx := context.Background()
	client, err := litebackup.Connect(ctx, nil)
	if err != nil {
		return err
	}
	defer client.Close()
	for _, path := range os.Args[1:] {
		err := client.Backups.Once(ctx, path, &litebackup.BackupOnceArgs{
			Prefix:  "scheduled/",
			Timeout: 30 * time.Minute,
		})
		if err != nil {
			return fmt.Errorf("backup %s: %w", path, err)
		}
	}
	return nil
}

func main() {
	if err := backupPaths(); err != nil {
		log.Fatal(err)
	}
}
```

```sh
go run . /var/lib/app/exports/main.sqlite /var/lib/app/exports/audit.sqlite
```

See [one-shot jobs](sqlite-backup-script.md) for naming and per-database consistency,
and [Cron](sqlite-cron-backup.md) for preventing overlapping runs.

## Register the database the app opens

`DatabasePath` reads the file an open `*sql.DB` uses, through any driver, so an
existing app adds two lines after its `sql.Open`. It refuses in-memory and
temporary databases.

```go
db, err := sql.Open("sqlite", "file:data/app.sqlite?_pragma=journal_mode(WAL)") // existing
if err != nil {
	return err
}
path, err := litebackup.DatabasePath(ctx, db) // added
if err != nil {
	return err
}
_, err = client.Backups.Start(ctx, path, nil) // added
```

An app that has only a DSN can resolve it with `sqlitedsn.Modernc` or
`sqlitedsn.Mattn`, which parse it as each driver does and import no driver.

Registration is idempotent: starting the same path with the same settings
returns the saved rule, so every start may call it. Other settings for a saved
path fail with `rule_exists`, and the `*Error`'s `Rule()` is the saved rule. A complete
program is in [examples/goapp](../examples/goapp/main.go).

## Acquire at startup, drain at shutdown

An app whose database moves between machines, such as a container that
another host may start next, acquires it before opening it and drains the
session when it stops. `Lifecycle` does both. It installs no signal handler:
`main` calls `Start` before opening its databases and `Shutdown` once it
stopped serving and closed them.

```go
package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/litebackup/sdk/v2/litebackup"
	_ "modernc.org/sqlite"
)

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client, err := litebackup.Connect(ctx, nil)
	if err != nil {
		return err
	}
	defer client.Close()
	lifecycle, err := litebackup.NewLifecycle(client, &litebackup.LifecycleArgs{
		Acquire:         []litebackup.LifecycleDatabase{{Name: "app.sqlite", Path: "data/app.sqlite"}},
		DrainOnShutdown: true,
	})
	if err != nil {
		return err
	}
	// Deferred before db.Close, so it runs after it, and after a failed Start too.
	defer func() {
		if err := lifecycle.Shutdown(context.WithoutCancel(ctx)); err != nil {
			log.Print(err)
		}
	}()
	if err := lifecycle.Start(ctx); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", "file:data/app.sqlite?_pragma=journal_mode(WAL)")
	if err != nil {
		return err
	}
	defer db.Close()
	server := &http.Server{Addr: ":8080", Handler: handler(db)}
	serving := make(chan error, 1)
	go func() { serving <- server.ListenAndServe() }()
	select {
	case err := <-serving:
		return err
	case <-ctx.Done():
	}
	return server.Shutdown(context.WithoutCancel(ctx))
}

func handler(db *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := db.PingContext(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		}
	})
}
```

`Start` acquires each database in order, waiting up to five minutes for a write
lock a stopped predecessor still holds. A database neither the server nor this
machine has is created, an empty file at its path. The first refusal is
returned as the daemon's error, so the app never serves from a database it
does not hold. Never list a backup rule's source in `Acquire`: an acquire takes
the database for writing, `Backups.Start` on the same path is refused, and
`Start` refuses a database a rule already keeps with `invalid_argument`.

With `DrainOnShutdown`, `Shutdown` calls `client.Session.Shutdown(ctx, nil)`: every
database the session holds is synced and released, and the daemon stops. A
drain that leaves databases is an `unavailable` `*Error`,
`drain incomplete: <name>: <code>: <message>; ...`. Without it `Shutdown`
does nothing. It is off
by default because other processes may share the session's daemon. Under
[`litebackup run`](litebackup-client.md#run-your-app-under-litebackup-run),
run drains again after the app exits; the second drain finds nothing to
release and succeeds. `Shutdown` waits only for the server, so under
`litebackup run --drain-durability bucket` leave `DrainOnShutdown` off and let
run's drain wait for the bucket.

To acquire one database directly, `client.Databases.Acquire` takes the same defaults.
`AcquireArgs{RequireExisting: true}` refuses a database neither the server nor this
machine has with `not_found` instead of creating it.

## Serve many databases from a pool

A `Pool` keeps databases open between calls. `Use` is for databases a backup
rule on this machine covers, such as one per tenant: the pool opens each on
first use, keeps it open, and brings an offloaded copy back first. `Lease` is
for databases that move between machines: the first call acquires the write
lock, and the pool keeps it until `IdleRelease` (a minute unused by
default), `Release`, or `Close`. `NewPool` is a package function because Go methods cannot take type
parameters.

```go
pool, err := litebackup.NewPool(client, &litebackup.PoolArgs[*sql.DB]{
	Adapter: litebackup.SQLAdapter("sqlite", &litebackup.SQLAdapterArgs{
		DSN: func(path string) string { return "file:" + path + "?_pragma=busy_timeout(5000)" },
	}),
})
if err != nil {
	return err
}
defer pool.Close(ctx)

err = pool.Use(ctx, "tenants/42.sqlite", func(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, "INSERT INTO notes (body) VALUES (?)", "hello")
	return err
})

err = pool.Lease(ctx, "agents/7.sqlite", &litebackup.LeaseArgs{
	Path: "/var/lib/app/agents/7.sqlite", Durability: litebackup.DurabilityServer, LockTimeout: time.Minute,
}, func(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, "INSERT INTO steps (body) VALUES (?)", "tests passed")
	return err
})
```

`SQLAdapter` opens existing files only, in `mode=rw`, so a copy offloaded
between two calls is brought back rather than recreated empty; `DSN` adds
driver options. Closing and releasing a lease use `context.WithoutCancel(ctx)`
and share one `CleanupTimeout` (10 minutes by default), so they finish after
`ctx` is cancelled. `SQLAdapter` fails to close while a connection is in use,
such as a transaction that was never committed or rolled back; the database
is then not released and stays acquired here. A failed close or release is
a `*litebackup.Error` whose `Code` is `litebackup.CodeLeaseCleanupFailed`
and whose `LeaseCleanup.Step` is `LeaseCleanupStepClose` or
`LeaseCleanupStepRelease`; `errors.As` finds it, and it unwraps to the
failure. Complete programs are in
[examples/goapp/tenants](../examples/goapp/tenants/main.go) and
[examples/goapp/agent](../examples/goapp/agent/main.go). See
[agents](sqlite-agent-state.md) for leases and offloading.

## Iterate pages

`Databases.List`, `Databases.Versions`, `Backups.List`, and `Events.Watch`
return `iter.Seq2[T, error]`; `Databases.Page`, `Databases.VersionsPage`,
`Backups.Page`, and `Events.Page` read one page.

```go
for version, err := range client.Databases.Versions(ctx, "main.sqlite", nil) {
	if err != nil {
		return err
	}
	fmt.Println(version.Version, version.Time)
}
```

## Replica and restore

With a connected `client`, a joined machine, and an existing remote backup:

```go
_, err = client.Replicas.Start(ctx, "main.sqlite", "/var/lib/app/reporting.sqlite", nil)
if err != nil {
	return err
}
_, err = client.Databases.Restore(ctx, "main.sqlite", "/tmp/main-restored.sqlite", nil)
return err
```

`Replicas.Start` waits for the first local copy; `Databases.Restore` requires a new destination.
The [API reference](sdk-reference.md) maps every Go method to its TypeScript and Python equivalents.
