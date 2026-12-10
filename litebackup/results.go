package litebackup

import (
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// The results the calls return. They hold Go values: durations, times, bools,
// and the closed types of types.go. A field the daemon may leave out is a nil
// pointer or a zero value, never both: a nil *string, a zero time.Time, a
// zero time.Duration, or an empty closed type.

// Page is one page of a list. NextCursor reads the next page; it is nil on
// the last one. An event page always has one, because the log has no last
// page. A cursor is opaque.
type Page[T any] struct {
	Items      []T
	NextCursor *string
}

// SyncedState is a version the server acknowledged.
type SyncedState struct {
	Version int64
	// StateDigest identifies the version's content: an opaque string whose
	// width varies, to compare and never parse.
	StateDigest string
	// Time is when the server acknowledged it; zero when unknown.
	Time time.Time
}

// ArchivedVersion is the newest version the server reported the primary
// bucket holds.
type ArchivedVersion struct {
	Version int64
	// Archived is when the server recorded the version as archived; zero
	// when it has not.
	Archived time.Time
}

// FullScanCount is the full scans of one database for one reason in this
// client session.
type FullScanCount struct {
	// Reason is why every page was read, such as first_sync or verify; a
	// reason not listed in the API may appear.
	Reason string
	Count  int64
	// Bytes is the pages read times the page size, summed over the scans.
	Bytes int64
	// Scanned is when the newest of these scans ended.
	Scanned time.Time
}

// DatabaseStatus is one database on this machine: its role, state, and
// synced versions.
type DatabaseStatus struct {
	Name string
	Path string
	Role Role
	// State is where the database's backup stands.
	State DatabaseState
	// Acquired means a worker acquires and releases the database, rather
	// than a rule backing it up continuously.
	Acquired bool
	// BackupRuleID is the backup or failover rule that tracks the database
	// on this machine; nil for an acquired database and a replica.
	BackupRuleID *string
	// Failover means the database belongs to a failover.
	Failover bool
	// Draining is set on a failover origin while this machine drains, and
	// on one a drain released.
	Draining bool
	// Maintenance checkpoints on release and VACUUMs past the freelist threshold.
	Maintenance bool
	// OffloadOnRelease deletes the released copy once OffloadDurability holds it.
	OffloadOnRelease bool
	// OffloadDurability is what an offload of this acquired copy waits for;
	// empty when the database is not acquired.
	OffloadDurability Durability
	// LocalChanged means the local file holds changes the server lacks.
	LocalChanged bool
	// JournalMode is wal, rollback, or unknown before the first scan.
	JournalMode string
	PageCount   int64
	SyncCount   int64
	HintMisses  int64
	// FullScanReason is why the newest sync read every page; nil when it did not.
	FullScanReason *string
	// FullScans is the full scans of this database by reason, nil unless
	// the daemon counted them.
	FullScans []FullScanCount
	// MachineLabel is the name this machine shows as the writer; nil when
	// it has none.
	MachineLabel *string
	// WriterMachineLabel is the machine label of the last writer this
	// machine saw; nil when none is known.
	WriterMachineLabel *string
	// Error says why the database's syncs fail; nil when they do not.
	Error *string
	// SyncedServer is the newest version the server acknowledged.
	SyncedServer SyncedState
	// SyncedBucket is the newest version the primary bucket holds.
	SyncedBucket ArchivedVersion
	// The times of the database's states, each zero when it does not apply.
	Pending   time.Time
	Syncing   time.Time
	Synced    time.Time
	Retrying  time.Time
	Failed    time.Time
	NextRetry time.Time
	Released  time.Time
	Offloaded time.Time
}

// Writer is which machine writes a database and how long its lease runs.
type Writer struct {
	Name string
	// Active means some machine holds the write lock and its lease runs.
	Active bool
	// ThisMachine means this machine's session holds the write lock.
	ThisMachine bool
	// Lapsed means the writer's lease ran out, so another machine may take over.
	Lapsed bool
	// WriterMachineLabel is the writer's machine label; nil when nobody
	// holds the lock or the writer has none.
	WriterMachineLabel *string
	// LockAcquired is when the writer took the lock; zero when nobody holds it.
	LockAcquired time.Time
	// LeaseExpires is when the lease ends, on the server's clock; zero when
	// nobody holds the lock.
	LeaseExpires time.Time
	// LeaseRemaining is how long the lease still runs, negative once it ran
	// out; zero when nobody holds the lock.
	LeaseRemaining time.Duration
}

// WriterReadiness is whether this machine may take a write now.
type WriterReadiness struct {
	// Name is the database's name.
	Name string
	// Ready is true only when every check passed.
	Ready bool
	// Reason is the first check that failed; empty when Ready.
	Reason ReadinessReason
	// LeaseRemaining is the lease left after the daemon's checks and this
	// call's round trip; zero when no machine holds the lock or the daemon
	// did not answer.
	LeaseRemaining time.Duration
	// Err is why the daemon did not answer, with Reason ReasonUnavailable;
	// nil otherwise.
	Err error
}

// BackupRule is a continuous backup or failover rule on this machine.
type BackupRule struct {
	ID string
	// Path is the file, directory, or glob the rule backs up.
	Path string
	// Name is the remote name of a single file; empty for a directory or glob.
	Name   string
	Prefix string
	// Exclude holds the patterns the rule skips.
	Exclude []string
	// Failover means the rule is a failover's.
	Failover bool
	// Latency is the rule's own backup latency; zero when it uses the server's.
	Latency                time.Duration
	MaximumLocalDatabases  int64
	OffloadDurability      Durability
	OffloadRollbackJournal bool
	Watch                  WatchMethod
}

// PrefixReplica keeps live readonly replicas of every database under a prefix.
type PrefixReplica struct {
	ID     string
	Prefix string
	// Directory receives each database at its name relative to the prefix.
	Directory       string
	WriteProtection WriteProtection
	// DatabaseCount is how many databases under the prefix this machine replicates.
	DatabaseCount int64
}

// ReplicaList is every prefix replica and every replica on this machine.
type ReplicaList struct {
	Prefixes []PrefixReplica
	Replicas []DatabaseStatus
}

// Event is one entry of the daemon's event log.
type Event struct {
	ID   int64
	Time time.Time
	Type EventType
	// Message says what happened.
	Message string
	// Name is the database; nil for an event about no database.
	Name *string
	// Path is the refused file of a denied event and the path of a
	// path_unreadable one; nil otherwise.
	Path *string
	// Role is the new role of a role_changed event; empty otherwise.
	Role Role
}

// RestorableVersion is a version of a database the server can restore.
type RestorableVersion struct {
	Version     int64
	Time        time.Time
	StateDigest string
	// Archived is when the server recorded the primary bucket's object of
	// this version; zero when the bucket does not hold it, and it restores
	// only until history pruning removes it.
	Archived time.Time
}

// RestoreResult is the file a restore wrote.
type RestoreResult struct {
	Name        string
	Path        string
	Version     int64
	StateDigest string
	PageCount   int64
	PageSize    int64
}

// RevertResult is the new head a revert published.
type RevertResult struct {
	Database DatabaseStatus
	// Version is the new head, one past the head before the revert.
	Version int64
	// SourceVersion is the version whose content the new head holds.
	SourceVersion int64
	StateDigest   string
}

// AcquireResult is an acquired database and what the acquire did to its file.
type AcquireResult struct {
	Database DatabaseStatus
	Decision AcquireDecision
}

// ReleaseResult is a released database.
type ReleaseResult struct {
	Database     DatabaseStatus
	Checkpointed bool
	Vacuumed     bool
	// Offloaded is when the release removed the local file; zero when it kept it.
	Offloaded time.Time
}

// StopBackupResult is a stopped backup.
type StopBackupResult struct {
	// LeasePending means the rule's write lock is released once the
	// server answers.
	LeasePending bool
}

// DrainFailure is a database a shutdown could not sync or release.
type DrainFailure struct {
	Name    string
	Code    ErrorCode
	Message string
}

// ShutdownResult is what a shutdown released and what it could not.
type ShutdownResult struct {
	// Failures holds every database the drain could not sync, wait for, or
	// release; empty only when the shutdown was complete.
	Failures      []DrainFailure
	ReleasedCount int64
}

// Status is the session, its server, and one page of its databases.
type Status struct {
	Session string
	// LeaseID is the lease the server gave this session, which holds its
	// write locks; empty before the daemon reached the server.
	LeaseID string
	Server  string
	// DaemonVersion is the version of the session's daemon.
	DaemonVersion string
	Watch         WatchMethod
	// LeaseExpires is when the session's lease ends; zero when unknown.
	LeaseExpires time.Time
	// OpenFileLimit is the soft limit on open files the daemon runs with;
	// zero when unknown.
	OpenFileLimit int64
	// Paused is why the daemon does no work with the server; nil while it
	// is not paused.
	Paused *string
	// UnreadablePaths holds the paths a backup rule cannot read, most recent first.
	UnreadablePaths []Event
	Databases       []DatabaseStatus
	// NextCursor reads the next page of databases; nil on the last page.
	NextCursor *string
}

// StatusSummary counts every database on this machine by state; the counts
// add up to Total.
type StatusSummary struct {
	Total           int64
	PendingCount    int64
	SyncingCount    int64
	RetryingCount   int64
	SyncedCount     int64
	WaitingCount    int64
	OffloadingCount int64
	OffloadedCount  int64
	StoppedCount    int64
	ConflictedCount int64
	ErrorCount      int64
}

// FailoverStatus is a failover rule's database as the daemon reports it.
// Failover is the handle Failovers.Start returns.
type FailoverStatus struct {
	Name     string
	Path     string
	Role     Role
	Database DatabaseStatus
	Writer   Writer
}

// failoverAnswer is the wire shape of FailoverStatus, which the generator
// leaves to this package.
type failoverAnswer struct {
	Name     string                  `json:"name"`
	Path     string                  `json:"path"`
	Role     string                  `json:"role"`
	Database protocol.DatabaseStatus `json:"database"`
	Writer   protocol.Writer         `json:"writer"`
}

// millisDuration converts the wire's milliseconds, zero for null.
func millisDuration(millis *int64) time.Duration {
	if millis == nil {
		return 0
	}
	return time.Duration(*millis) * time.Millisecond
}

// timeValue converts a nullable time, zero for null.
func timeValue(moment *time.Time) time.Time {
	if moment == nil {
		return time.Time{}
	}
	return *moment
}

// nonEmpty is nil for "", the wire's empty for none, and the string otherwise.
func nonEmpty(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func syncedStateValue(wire protocol.SyncedState) SyncedState {
	return SyncedState{
		Version:     wire.Version,
		StateDigest: wire.StateDigest,
		Time:        timeValue(wire.Time),
	}
}

func archivedVersionValue(wire protocol.ArchivedVersion) ArchivedVersion {
	return ArchivedVersion{Version: wire.Version, Archived: timeValue(wire.Archived)}
}

func databaseStatusValue(wire *protocol.DatabaseStatus) DatabaseStatus {
	database := DatabaseStatus{
		Name:               wire.Name,
		Path:               wire.Path,
		Role:               Role(wire.Role),
		State:              DatabaseState(wire.State),
		Acquired:           wire.Acquired,
		BackupRuleID:       wire.BackupRuleID,
		Failover:           wire.Failover,
		Draining:           wire.Draining != nil && *wire.Draining,
		Maintenance:        wire.Maintenance != nil && *wire.Maintenance,
		OffloadOnRelease:   wire.OffloadOnRelease != nil && *wire.OffloadOnRelease,
		LocalChanged:       wire.LocalChanged,
		JournalMode:        wire.JournalMode,
		PageCount:          wire.PageCount,
		SyncCount:          wire.SyncCount,
		HintMisses:         wire.HintMisses,
		FullScanReason:     wire.FullScanReason,
		MachineLabel:       wire.MachineLabel,
		WriterMachineLabel: wire.WriterMachineLabel,
		Error:              wire.Error,
		SyncedServer:       syncedStateValue(wire.SyncedServer),
		SyncedBucket:       archivedVersionValue(wire.SyncedBucket),
		Pending:            timeValue(wire.Pending),
		Syncing:            timeValue(wire.Syncing),
		Synced:             timeValue(wire.Synced),
		Retrying:           timeValue(wire.Retrying),
		Failed:             timeValue(wire.Failed),
		NextRetry:          timeValue(wire.NextRetry),
		Released:           timeValue(wire.Released),
		Offloaded:          timeValue(wire.Offloaded),
	}
	if wire.OffloadDurability != nil {
		database.OffloadDurability = Durability(*wire.OffloadDurability)
	}
	if wire.FullScans != nil {
		database.FullScans = make([]FullScanCount, 0, len(*wire.FullScans))
		for _, scans := range *wire.FullScans {
			database.FullScans = append(database.FullScans, FullScanCount{
				Reason:  scans.Reason,
				Count:   scans.Count,
				Bytes:   scans.Bytes,
				Scanned: scans.Scanned,
			})
		}
	}
	return database
}

func databaseStatusValues(wire []protocol.DatabaseStatus) []DatabaseStatus {
	statuses := make([]DatabaseStatus, 0, len(wire))
	for index := range wire {
		statuses = append(statuses, databaseStatusValue(&wire[index]))
	}
	return statuses
}

func writerValue(wire *protocol.Writer) Writer {
	return Writer{
		Name:               wire.Name,
		Active:             wire.Active,
		ThisMachine:        wire.ThisMachine,
		Lapsed:             wire.Lapsed,
		WriterMachineLabel: nonEmpty(wire.WriterMachineLabel),
		LockAcquired:       timeValue(wire.LockAcquired),
		LeaseExpires:       timeValue(wire.LeaseExpires),
		LeaseRemaining:     millisDuration(wire.LeaseRemainingMillis),
	}
}

func writerReadinessValue(wire *protocol.WriterReadiness) WriterReadiness {
	readiness := WriterReadiness{
		Name:           wire.Name,
		Ready:          wire.Ready,
		LeaseRemaining: millisDuration(wire.LeaseRemainingMillis),
	}
	if wire.Reason != nil {
		readiness.Reason = ReadinessReason(*wire.Reason)
	}
	return readiness
}

func backupRuleValue(wire *protocol.BackupRule) BackupRule {
	return BackupRule{
		ID:                     wire.ID,
		Path:                   wire.Path,
		Name:                   wire.Name,
		Prefix:                 wire.NamePrefix,
		Exclude:                wire.Exclude,
		Failover:               wire.Failover,
		Latency:                millisDuration(wire.LatencyMillis),
		MaximumLocalDatabases:  wire.MaximumLocalDatabases,
		OffloadDurability:      Durability(wire.OffloadDurability),
		OffloadRollbackJournal: wire.OffloadRollbackJournal,
		Watch:                  WatchMethod(wire.Watch),
	}
}

func prefixReplicaValue(wire *protocol.PrefixReplica) PrefixReplica {
	return PrefixReplica{
		ID:              wire.ID,
		Prefix:          wire.NamePrefix,
		Directory:       wire.Directory,
		WriteProtection: WriteProtection(wire.WriteProtection),
		DatabaseCount:   wire.DatabaseCount,
	}
}

func eventValue(wire *protocol.Event) Event {
	event := Event{
		ID:      wire.ID,
		Time:    wire.Time,
		Type:    EventType(wire.Type),
		Message: wire.Message,
		Name:    wire.Name,
		Path:    wire.Path,
	}
	if wire.Role != nil {
		event.Role = Role(*wire.Role)
	}
	return event
}

func eventValues(wire []protocol.Event) []Event {
	events := make([]Event, 0, len(wire))
	for index := range wire {
		events = append(events, eventValue(&wire[index]))
	}
	return events
}

func restorableVersionValue(wire *protocol.RestorableVersion) RestorableVersion {
	return RestorableVersion{
		Version:     wire.Version,
		Time:        wire.Time,
		StateDigest: wire.StateDigest,
		Archived:    timeValue(wire.Archived),
	}
}

func releaseResultValue(wire *protocol.ReleaseResult) ReleaseResult {
	return ReleaseResult{
		Database:     databaseStatusValue(&wire.Database),
		Checkpointed: wire.Checkpointed,
		Vacuumed:     wire.Vacuumed,
		Offloaded:    timeValue(wire.Offloaded),
	}
}

func shutdownResultValue(wire *protocol.ShutdownResult) ShutdownResult {
	failures := make([]DrainFailure, 0, len(wire.Failures))
	for _, failure := range wire.Failures {
		failures = append(failures, DrainFailure{
			Name:    failure.Name,
			Code:    ErrorCode(failure.Code),
			Message: failure.Message,
		})
	}
	return ShutdownResult{Failures: failures, ReleasedCount: wire.ReleasedCount}
}

func statusValue(wire *protocol.Status) Status {
	session := Status{
		Session:         wire.Session,
		LeaseID:         wire.LeaseID,
		Server:          wire.Server,
		DaemonVersion:   wire.ClientVersion,
		Watch:           WatchMethod(wire.Watch),
		LeaseExpires:    timeValue(wire.LeaseExpires),
		Paused:          wire.Paused,
		UnreadablePaths: eventValues(wire.UnreadablePaths),
		Databases:       databaseStatusValues(wire.Databases),
		NextCursor:      wire.NextCursor,
	}
	if wire.OpenFileLimit != nil {
		session.OpenFileLimit = *wire.OpenFileLimit
	}
	return session
}

func statusSummaryValue(wire *protocol.StatusSummary) StatusSummary {
	return StatusSummary{
		Total:           wire.Total,
		PendingCount:    wire.PendingCount,
		SyncingCount:    wire.SyncingCount,
		RetryingCount:   wire.RetryingCount,
		SyncedCount:     wire.SyncedCount,
		WaitingCount:    wire.WaitingCount,
		OffloadingCount: wire.OffloadingCount,
		OffloadedCount:  wire.OffloadedCount,
		StoppedCount:    wire.StoppedCount,
		ConflictedCount: wire.ConflictedCount,
		ErrorCount:      wire.ErrorCount,
	}
}

func failoverStatusValue(wire *failoverAnswer) FailoverStatus {
	return FailoverStatus{
		Name:     wire.Name,
		Path:     wire.Path,
		Role:     Role(wire.Role),
		Database: databaseStatusValue(&wire.Database),
		Writer:   writerValue(&wire.Writer),
	}
}
