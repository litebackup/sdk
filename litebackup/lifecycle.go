package litebackup

import (
	"context"
	"strings"
	"time"
)

// startLockTimeout is how long Start waits for each write lock, so a new
// instance waits out the lease of a predecessor that stopped without a drain.
const startLockTimeout = 5 * time.Minute

// LifecycleArgs configures NewLifecycle.
type LifecycleArgs struct {
	// Acquire lists the databases Start acquires, in order.
	Acquire []LifecycleDatabase
	// DrainOnShutdown makes Shutdown drain the session: sync every database
	// it holds, release its write locks, and stop its daemon. Leave it off
	// when other processes share the session.
	DrainOnShutdown bool
}

// LifecycleDatabase is a database Start acquires.
type LifecycleDatabase struct {
	// Name is the database's name on the server. It is required.
	Name string
	// Path is the local file; the path this machine already uses when empty.
	Path string
}

// Lifecycle acquires an app's databases at startup and drains its session at
// shutdown. It installs no signal handler: main calls Start before opening the
// databases and Shutdown once it stopped serving and closed them, typically
// after the context from signal.NotifyContext is done.
//
//	lifecycle, err := litebackup.NewLifecycle(client, &litebackup.LifecycleArgs{
//		Acquire: []litebackup.LifecycleDatabase{
//			{Name: "app.sqlite", Path: "data/app.sqlite"},
//		},
//		DrainOnShutdown: true,
//	})
//	if err != nil {
//		return err
//	}
//	defer func() {
//		if err := lifecycle.Shutdown(context.WithoutCancel(ctx)); err != nil {
//			log.Print(err)
//		}
//	}()
//	if err := lifecycle.Start(ctx); err != nil {
//		return err
//	}
//	db, err := sql.Open("sqlite", "data/app.sqlite") // defer db.Close() runs before Shutdown
type Lifecycle struct {
	client   *Client
	settings LifecycleArgs
}

// NewLifecycle checks args and copies them; a database without a name is
// invalid_argument.
func NewLifecycle(client *Client, args *LifecycleArgs) (*Lifecycle, error) {
	if client == nil {
		return nil, invalidArgument("a lifecycle needs a client")
	}
	lifecycle := &Lifecycle{client: client}
	if args != nil {
		for _, database := range args.Acquire {
			if database.Name == "" {
				return nil, invalidArgument("every database a lifecycle acquires needs a name")
			}
		}
		lifecycle.settings = *args
		lifecycle.settings.Acquire = append([]LifecycleDatabase(nil), args.Acquire...)
	}
	return lifecycle, nil
}

// Start acquires each database in order with the acquire's defaults, waiting
// up to five minutes for each write lock. A database neither the server nor
// this machine has is created, an empty file at its path. The first refusal
// is returned as the daemon's error, and a backup rule's database, which the
// daemon matches without taking its write lock, as invalid_argument. The
// databases acquired before it stay acquired for Shutdown, and the app must
// not serve.
func (l *Lifecycle) Start(ctx context.Context) error {
	for _, database := range l.settings.Acquire {
		acquired, err := l.client.Databases.Acquire(ctx, database.Name, &AcquireArgs{
			Path:        database.Path,
			LockTimeout: startLockTimeout,
		})
		if err != nil {
			return err
		}
		if !acquired.Database.Acquired {
			return invalidArgument(database.Name +
				" is a backup rule's database on this machine, which start cannot acquire")
		}
	}
	return nil
}

// Shutdown drains the session with Session.Shutdown's defaults when
// DrainOnShutdown is set, and does nothing otherwise. Call it after the app
// stopped serving and closed its databases. A drain that names failures is an
// unavailable *Error, "drain incomplete: <name>: <code>: <message>; ...", as
// litebackup drain reports it; the session and daemon then stay. Under
// litebackup run, run's own drain afterwards finds nothing to release.
func (l *Lifecycle) Shutdown(ctx context.Context) error {
	if !l.settings.DrainOnShutdown {
		return nil
	}
	drained, err := l.client.Session.Shutdown(ctx, nil)
	if err != nil {
		return err
	}
	if len(drained.Failures) == 0 {
		return nil
	}
	failures := make([]string, 0, len(drained.Failures))
	for _, failure := range drained.Failures {
		failures = append(
			failures,
			failure.Name+": "+string(failure.Code)+": "+failure.Message,
		)
	}
	return &Error{
		Code:    CodeUnavailable,
		Message: "drain incomplete: " + strings.Join(failures, "; "),
	}
}
