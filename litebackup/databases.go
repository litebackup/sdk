package litebackup

import (
	"context"
	"io/fs"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// Databases holds the databases on this machine and on the server:
// Client.Databases.
type Databases struct {
	client *Client
}

// bucketDurabilityPoll is how often a sync with DurabilityBucket asks whether
// the bucket holds its version yet.
const bucketDurabilityPoll = time.Second

// Get returns one database's role, state, and synced versions.
func (d *Databases) Get(ctx context.Context, name string) (*DatabaseStatus, error) {
	var answer protocol.DatabaseStatus
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodGet,
		path:   "/v1/databases/get?" + url.Values{"name": {name}}.Encode(),
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	status := databaseStatusValue(&answer)
	return &status, nil
}

// List iterates every database on this machine in name order, a page at a
// time. It ends after yielding an error.
func (d *Databases) List(ctx context.Context) iter.Seq2[DatabaseStatus, error] {
	return func(yield func(DatabaseStatus, error) bool) {
		cursor := ""
		for {
			page, err := d.Page(ctx, &PageArgs{Cursor: cursor})
			if err != nil {
				yield(DatabaseStatus{}, err)
				return
			}
			for _, database := range page.Items {
				if !yield(database, nil) {
					return
				}
			}
			next, more := nextCursor(page.NextCursor, cursor)
			if !more {
				return
			}
			cursor = next
		}
	}
}

// Page returns one page of databases in name order.
func (d *Databases) Page(ctx context.Context, args *PageArgs) (*Page[DatabaseStatus], error) {
	if args == nil {
		args = &PageArgs{}
	}
	query, err := cursorQuery(args.Cursor, args.Limit)
	if err != nil {
		return nil, err
	}
	var answer protocol.DatabaseStatusList
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodGet,
		path:   "/v1/databases/list?" + query,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	return &Page[DatabaseStatus]{
		Items:      databaseStatusValues(answer.Databases),
		NextCursor: answer.NextCursor,
	}, nil
}

// SyncArgs configures a sync.
type SyncArgs struct {
	// Durability is DurabilityServer, the default when empty, to return once
	// the server holds the version the sync made, or DurabilityBucket to
	// return once the bucket holds it too. The daemon never sees it: with
	// bucket the SDK reads the database's status until the bucket has it.
	Durability Durability
	// Timeout bounds the whole call, the bucket wait included, which then
	// fails with timeout; no bound when 0.
	Timeout time.Duration
}

// Sync backs a database up now, whatever its backup latency, and returns once
// the server, or the bucket with DurabilityBucket, holds a capture made after
// this request. The result's SyncedServer identifies that capture. A
// timeout or a cancelled wait leaves remote durability unknown; sync again.
func (d *Databases) Sync(
	ctx context.Context,
	name string,
	args *SyncArgs,
) (*DatabaseStatus, error) {
	if args == nil {
		args = &SyncArgs{}
	}
	if args.Durability != "" && args.Durability != DurabilityServer &&
		args.Durability != DurabilityBucket {
		return nil, invalidArgument("sync durability must be server or bucket")
	}
	if args.Timeout < 0 {
		return nil, invalidArgument("the sync timeout must not be negative")
	}
	syncContext, cancel := ctx, context.CancelFunc(func() {})
	if args.Timeout > 0 {
		syncContext, cancel = context.WithTimeout(ctx, args.Timeout)
	}
	defer cancel()
	status, err := d.syncDurable(syncContext, name, args.Durability)
	if err != nil && ctx.Err() == nil && syncContext.Err() != nil {
		return nil, &Error{
			Code: CodeTimeout,
			Message: "the sync did not reach its durability within its timeout; " +
				"the daemon may still finish it",
			Err: context.DeadlineExceeded,
		}
	}
	return status, err
}

// syncDurable syncs, then with DurabilityBucket reads the database's status
// until the bucket holds the version the sync made.
func (d *Databases) syncDurable(
	ctx context.Context,
	name string,
	durability Durability,
) (*DatabaseStatus, error) {
	var answer protocol.DatabaseStatus
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/databases/sync",
		body:   protocol.SyncRequest{Name: name},
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	status := databaseStatusValue(&answer)
	if durability != DurabilityBucket {
		return &status, nil
	}
	target := status.SyncedServer.Version
	for status.SyncedBucket.Version < target {
		timer := time.NewTimer(bucketDurabilityPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, &Error{
				Code:    CodeCancelled,
				Message: "the sync was cancelled while it waited for the bucket",
				Err:     ctx.Err(),
			}
		case <-timer.C:
		}
		current, err := d.Get(ctx, name)
		if err != nil {
			return nil, err
		}
		status = *current
	}
	return &status, nil
}

// AcquireArgs configures an acquired database.
type AcquireArgs struct {
	// Path is the local file; the path this machine already uses when empty,
	// which brings an offloaded database back.
	Path string
	// RequireExisting refuses a database neither the server nor this machine
	// has with not_found. Without it the acquire creates the database, an
	// empty file at Path.
	RequireExisting bool
	// DiscardLocal replaces a local file that diverged from the server head
	// with the head, discarding its writes the head lacks. Without it such a
	// file is refused with conflict and left untouched.
	DiscardLocal bool
	// OffloadOnRelease lets Litebackup remove the local copy once
	// OffloadDurability holds the released version; the copy stays when false.
	OffloadOnRelease bool
	// OffloadDurability is what an offload of the released copy waits for:
	// DurabilityServer, the default when empty, once the server holds its
	// last version, or DurabilityBucket once the bucket holds it too.
	OffloadDurability Durability
	// Maintenance checkpoints on release and VACUUMs past the freelist threshold.
	Maintenance bool
	// Timeout bounds downloading the head.
	Timeout time.Duration
	// LockTimeout is how long to wait while another machine holds the write
	// lock, trying again until it is released; 0 fails at once with
	// lock_unavailable. The daemon tries again with backoff, and the call may
	// take Timeout plus LockTimeout.
	LockTimeout time.Duration
	// MachineLabel is what other machines see as the writer.
	MachineLabel string
	// Umask is the file mode creation mask a file the acquire creates gets:
	// 0666 less it, as a file the caller created would. A copy the head
	// replaces keeps its bits. This process's umask when nil.
	Umask *fs.FileMode
}

// acquireRequest builds the wire request for name and args.
func acquireRequest(name string, args *AcquireArgs) (*protocol.AcquireRequest, error) {
	path, err := absolutePath(args.Path)
	if err != nil {
		return nil, err
	}
	timeout, err := millis(args.Timeout, "the acquire timeout")
	if err != nil {
		return nil, err
	}
	lockTimeout, err := millis(args.LockTimeout, "the lock timeout")
	if err != nil {
		return nil, err
	}
	if err := validateOffloadDurability(args.OffloadDurability); err != nil {
		return nil, err
	}
	body := &protocol.AcquireRequest{
		Name:              name,
		Path:              path,
		Maintenance:       args.Maintenance,
		DiscardLocal:      args.DiscardLocal,
		Existing:          args.RequireExisting,
		MachineLabel:      args.MachineLabel,
		OffloadOnRelease:  args.OffloadOnRelease,
		TimeoutMillis:     timeout,
		LockTimeoutMillis: lockTimeout,
	}
	body.Umask, err = requestUmask(args.Umask)
	if err != nil {
		return nil, err
	}
	// The default stays off the wire, as the other SDKs leave it.
	if args.OffloadDurability == DurabilityBucket {
		body.OffloadDurability = protocol.DurabilityBucket
	}
	return body, nil
}

// Acquire takes the write lock on a database and makes the local file the
// server's head, for workers that move databases between machines. A
// database neither the server nor this machine has becomes a new one, an
// empty file at Path, unless RequireExisting. Another machine holding the
// lock fails with lock_unavailable once LockTimeout runs out; TryAcquire
// answers that without an error. NewPool acquires, opens, closes, and
// releases around a function.
func (d *Databases) Acquire(
	ctx context.Context,
	name string,
	args *AcquireArgs,
) (*AcquireResult, error) {
	if args == nil {
		args = &AcquireArgs{}
	}
	body, err := acquireRequest(name, args)
	if err != nil {
		return nil, err
	}
	var answer protocol.AcquireResult
	if err := d.client.call(ctx, &callArgs{
		method:        http.MethodPost,
		path:          "/v1/databases/acquire",
		body:          body,
		answer:        &answer,
		serverTimeout: acquireCallTimeout(args),
	}); err != nil {
		return nil, err
	}
	return &AcquireResult{
		Database: databaseStatusValue(&answer.Database),
		Decision: AcquireDecision(answer.Decision),
	}, nil
}

// TryAcquire is Acquire that reports another machine holding the write lock
// as false with a nil error, instead of lock_unavailable. Every other
// failure is an error.
func (d *Databases) TryAcquire(
	ctx context.Context,
	name string,
	args *AcquireArgs,
) (*AcquireResult, bool, error) {
	acquired, err := d.Acquire(ctx, name, args)
	if IsCode(err, CodeLockUnavailable) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return acquired, true, nil
}

// acquireCallTimeout is how long an acquire's call may take: no bound when
// Timeout is 0, as the daemon then applies its own, and otherwise Timeout
// plus LockTimeout, the most the daemon spends waiting and downloading.
func acquireCallTimeout(args *AcquireArgs) time.Duration {
	if args.Timeout == 0 {
		return 0
	}
	return args.Timeout + args.LockTimeout
}

// ReleaseArgs configures a release.
type ReleaseArgs struct {
	// Durability is DurabilityServer or DurabilityBucket; the daemon's
	// default, the server, when empty.
	Durability Durability
	// Offload removes the local file once Durability holds the released version:
	// the server with server, the bucket with bucket durability.
	Offload bool
	// Timeout bounds waiting for the database to close and for Durability.
	Timeout time.Duration
}

// Release syncs an acquired database a final time, runs its maintenance, and
// releases its write lock. Every connection to it must be closed first, or
// it fails with still_open once Timeout runs out.
func (d *Databases) Release(
	ctx context.Context,
	name string,
	args *ReleaseArgs,
) (*ReleaseResult, error) {
	if args == nil {
		args = &ReleaseArgs{}
	}
	if args.Durability != "" && args.Durability != DurabilityServer &&
		args.Durability != DurabilityBucket {
		return nil, invalidArgument("release durability must be server or bucket")
	}
	timeout, err := millis(args.Timeout, "the release timeout")
	if err != nil {
		return nil, err
	}
	body := protocol.ReleaseRequest{
		Name:          name,
		Durability:    protocol.Durability(args.Durability),
		Offload:       args.Offload,
		TimeoutMillis: timeout,
	}
	var answer protocol.ReleaseResult
	if err := d.client.call(ctx, &callArgs{
		method:        http.MethodPost,
		path:          "/v1/databases/release",
		body:          body,
		answer:        &answer,
		serverTimeout: args.Timeout,
	}); err != nil {
		return nil, err
	}
	released := releaseResultValue(&answer)
	return &released, nil
}

// OffloadArgs configures an offload.
type OffloadArgs struct {
	// Durability is what the offload waits for before it removes the file:
	// DurabilityServer, the daemon's default when empty, once the server
	// holds the last version, or DurabilityBucket once the bucket holds it too.
	Durability Durability
}

// Offload removes the local file of a released database once the server
// holds its last version, or the bucket with DurabilityBucket; until then it
// fails with not_durable. Acquire brings it back.
func (d *Databases) Offload(
	ctx context.Context,
	name string,
	args *OffloadArgs,
) (*DatabaseStatus, error) {
	if args == nil {
		args = &OffloadArgs{}
	}
	if err := validateOffloadDurability(args.Durability); err != nil {
		return nil, err
	}
	body := protocol.OffloadRequest{Name: name, Durability: protocol.Durability(args.Durability)}
	var answer protocol.DatabaseStatus
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/databases/offload",
		body:   body,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	status := databaseStatusValue(&answer)
	return &status, nil
}

// validateOffloadDurability refuses a durability an offload cannot wait for:
// only DurabilityServer, DurabilityBucket, or empty for the daemon's default.
func validateOffloadDurability(durability Durability) error {
	if durability != "" && durability != DurabilityServer && durability != DurabilityBucket {
		return invalidArgument("offload durability must be server or bucket")
	}
	return nil
}

// RestoreArgs picks the version a restore writes.
type RestoreArgs struct {
	// Version restores this version; the head when neither Version nor Time is set.
	Version int64
	// Time restores the newest version at or before this time.
	Time time.Time
	// Umask is the file mode creation mask the new file is created under:
	// it gets 0666 less it, as a file the caller created would. This
	// process's umask when nil.
	Umask *fs.FileMode
}

// Restore writes a version of a database to a new file at path and checks
// it. A relative path resolves against the working directory; its directory
// must exist, and an existing file is never overwritten (file_exists).
func (d *Databases) Restore(
	ctx context.Context,
	name string,
	path string,
	args *RestoreArgs,
) (*RestoreResult, error) {
	if args == nil {
		args = &RestoreArgs{}
	}
	if path == "" {
		return nil, invalidArgument("restore needs a path to write to")
	}
	if args.Version != 0 && !args.Time.IsZero() {
		return nil, invalidArgument("restore takes a version or a time, not both")
	}
	absolute, err := absolutePath(path)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"name": name, "path": absolute}
	if args.Version != 0 {
		body["version"] = args.Version
	}
	if !args.Time.IsZero() {
		body["time"] = args.Time.UTC().Format(time.RFC3339Nano)
	}
	umask, err := requestUmask(args.Umask)
	if err != nil {
		return nil, err
	}
	body["umask"] = *umask
	var answer protocol.RestoreResult
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/databases/restore",
		body:   body,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	return &RestoreResult{
		Name:        answer.Name,
		Path:        answer.Path,
		Version:     answer.Version,
		StateDigest: answer.StateDigest,
		PageCount:   answer.PageCount,
		PageSize:    answer.PageSize,
	}, nil
}

// RevertArgs picks the version a revert publishes again: Version or Time,
// one of them.
type RevertArgs struct {
	// Version is the version whose content becomes the new head.
	Version int64
	// Time picks the newest version at or before it.
	Time time.Time
}

// Revert rolls a database back under its own name: the content of a past
// version becomes a new head, one past the current head, and every later
// version stays restorable. The database must be one this machine acquired
// or backs up, and its file closed (still_open otherwise); a replica or a
// failover standby is refused (invalid_argument), and a file holding writes
// the server lacks is refused with conflict and left untouched. The daemon
// takes the write lock when it does not hold it and gives it back once the
// new head is synced. When that sync fails for any reason but a lost lock or
// a refused file, which are final, the daemon keeps the lock and syncs again
// on its own, so release an acquired database afterwards.
func (d *Databases) Revert(
	ctx context.Context,
	name string,
	args *RevertArgs,
) (*RevertResult, error) {
	if args == nil || (args.Version == 0) == args.Time.IsZero() {
		return nil, invalidArgument("revert takes a version or a time, one of them")
	}
	if args.Version < 0 {
		return nil, invalidArgument("revert needs a positive version")
	}
	body := map[string]any{"name": name}
	if args.Version != 0 {
		body["version"] = args.Version
	}
	if !args.Time.IsZero() {
		body["time"] = args.Time.UTC().Format(time.RFC3339Nano)
	}
	var answer protocol.RevertResult
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/databases/revert",
		body:   body,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	return &RevertResult{
		Database:      databaseStatusValue(&answer.Database),
		Version:       answer.Version,
		SourceVersion: answer.SourceVersion,
		StateDigest:   answer.StateDigest,
	}, nil
}

// VersionsArgs selects the versions Versions iterates.
type VersionsArgs struct {
	// Cursor starts after the page that returned it as NextCursor; "" starts
	// at the oldest version. The daemon pages versions by its own cursor and
	// takes no version number to start after, so there is no After option.
	Cursor string
	// Limit yields at most this many versions in all; every version when
	// nil, and none, sending nothing, when 0.
	Limit *int
}

// Versions iterates the versions of a database the server can restore,
// oldest first, a page at a time. It ends after yielding an error.
func (d *Databases) Versions(
	ctx context.Context,
	name string,
	args *VersionsArgs,
) iter.Seq2[RestorableVersion, error] {
	if args == nil {
		args = &VersionsArgs{}
	}
	cursor := args.Cursor
	limit := -1
	if args.Limit != nil {
		limit = *args.Limit
	}
	return func(yield func(RestorableVersion, error) bool) {
		if args.Limit != nil && limit < 0 {
			yield(RestorableVersion{}, invalidArgument("the versions limit must not be negative"))
			return
		}
		if limit == 0 {
			return
		}
		yielded := 0
		for {
			remaining := 0
			if limit > 0 {
				remaining = min(limit-yielded, maximumPageLimit)
			}
			page, err := d.versionList(ctx, name, cursor, remaining)
			if err != nil {
				yield(RestorableVersion{}, err)
				return
			}
			for index := range page.Versions {
				if !yield(restorableVersionValue(&page.Versions[index]), nil) {
					return
				}
				yielded++
				if limit > 0 && yielded >= limit {
					return
				}
			}
			next, more := nextCursor(page.NextCursor, cursor)
			if !more || len(page.Versions) == 0 {
				return
			}
			cursor = next
		}
	}
}

// VersionsPage returns one page of the versions of a database the server
// can restore, oldest first. Limit 0 lets the daemon choose the page's size.
func (d *Databases) VersionsPage(
	ctx context.Context,
	name string,
	args *PageArgs,
) (*Page[RestorableVersion], error) {
	if args == nil {
		args = &PageArgs{}
	}
	if args.Limit < 0 {
		return nil, invalidArgument("the limit must not be negative")
	}
	page, err := d.versionList(ctx, name, args.Cursor, args.Limit)
	if err != nil {
		return nil, err
	}
	versions := make([]RestorableVersion, 0, len(page.Versions))
	for index := range page.Versions {
		versions = append(versions, restorableVersionValue(&page.Versions[index]))
	}
	return &Page[RestorableVersion]{Items: versions, NextCursor: page.NextCursor}, nil
}

// versionList reads one page of versions after a cursor, at most limit when
// positive.
func (d *Databases) versionList(
	ctx context.Context,
	name string,
	cursor string,
	limit int,
) (*protocol.VersionList, error) {
	query := url.Values{"name": {name}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var page protocol.VersionList
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodGet,
		path:   "/v1/databases/list-versions?" + query.Encode(),
		answer: &page,
	}); err != nil {
		return nil, err
	}
	return &page, nil
}

// Writer returns which machine writes a database and how long its lease runs.
func (d *Databases) Writer(ctx context.Context, name string) (*Writer, error) {
	var answer protocol.Writer
	if err := d.client.call(ctx, &callArgs{
		method: http.MethodGet,
		path:   "/v1/databases/get-writer?" + url.Values{"name": {name}}.Encode(),
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	writer := writerValue(&answer)
	return &writer, nil
}
