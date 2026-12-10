package litebackup

// The closed sets of values results and arguments carry. Each is a named
// string type with a constant per value. A value this SDK does not know, from
// a newer daemon, is kept as the string.

// Role is what this machine does with a database.
type Role string

const (
	// RoleOrigin means this machine writes the database and backs it up.
	RoleOrigin Role = "origin"
	// RoleReplica means this machine keeps a live readonly copy.
	RoleReplica Role = "replica"
	// RoleUnknown is a failover's role while its daemon does not answer, from
	// a draining event until the next role change or a role read past the
	// drain, and once the failover stopped. The SDK sets it; the daemon never
	// reports it as a role.
	RoleUnknown Role = "unknown"
)

// DatabaseState is where a database's backup stands.
type DatabaseState string

const (
	// StatePending means the database waits for its first sync.
	StatePending DatabaseState = "pending"
	// StateSyncing means a sync is under way.
	StateSyncing DatabaseState = "syncing"
	// StateRetrying means a sync failed and the daemon tries again.
	StateRetrying DatabaseState = "retrying"
	// StateSynced means the server holds the database's last version.
	StateSynced DatabaseState = "synced"
	// StateWaiting means another machine writes the database and this one
	// waits for the write lock.
	StateWaiting DatabaseState = "waiting"
	// StateOffloading means removing the local copy has not finished.
	StateOffloading DatabaseState = "offloading"
	// StateOffloaded means the local copy was removed; acquire brings it back.
	StateOffloaded DatabaseState = "offloaded"
	// StateStopped means the database's backup or replica stopped.
	StateStopped DatabaseState = "stopped"
	// StateConflicted means the daemon refused this machine's file, which
	// holds writes the server lacks; it is left as it is.
	StateConflicted DatabaseState = "conflicted"
	// StateError means the daemon cannot back the database up; see
	// DatabaseStatus.Error.
	StateError DatabaseState = "error"
)

// Durability is how far a version must reach before a call returns.
type Durability string

const (
	// DurabilityNone waits for nothing. Only a shutdown accepts it; any
	// other call refuses it with invalid_argument.
	DurabilityNone Durability = "none"
	// DurabilityServer waits until the server holds the version.
	DurabilityServer Durability = "server"
	// DurabilityBucket waits until the bucket holds the version too.
	DurabilityBucket Durability = "bucket"
)

// WriteProtection is how a replica keeps app writes out.
type WriteProtection string

const (
	// WriteProtectionLock holds the SQLite write lock, so app writes get
	// SQLITE_BUSY while readers carry on.
	WriteProtectionLock WriteProtection = "lock"
	// WriteProtectionDetect rebases the replica after a local write.
	WriteProtectionDetect WriteProtection = "detect"
	// WriteProtectionNone trusts apps to open the replica with mode=ro.
	WriteProtectionNone WriteProtection = "none"
)

// WatchMethod is how the daemon notices that a backed-up file changed.
type WatchMethod string

const (
	// WatchMethodInotify waits for the kernel's file change notifications.
	WatchMethodInotify WatchMethod = "inotify"
	// WatchMethodPoll checks the files on a timer, for file systems without
	// change notifications.
	WatchMethodPoll WatchMethod = "poll"
)

// EventType is what happened in an Event.
type EventType string

// The event types the daemon records.
const (
	EventAcquired         EventType = "acquired"
	EventDenied           EventType = "denied"
	EventDownloadFinished EventType = "download_finished"
	EventDownloadStarted  EventType = "download_started"
	EventDraining         EventType = "draining"
	EventImageWritten     EventType = "image_written"
	EventLocalWrite       EventType = "local_write"
	EventLockLost         EventType = "lock_lost"
	EventOffloadFailed    EventType = "offload_failed"
	EventOffloadUndone    EventType = "offload_undone"
	EventOffloaded        EventType = "offloaded"
	EventOffloading       EventType = "offloading"
	EventPathUnreadable   EventType = "path_unreadable"
	EventRebased          EventType = "rebased"
	EventReleased         EventType = "released"
	EventReplicating      EventType = "replicating"
	EventRestored         EventType = "restored"
	EventReverted         EventType = "reverted"
	EventRoleChanged      EventType = "role_changed"
	EventRollbackScan     EventType = "rollback_scan"
	EventServerGeneration EventType = "server_generation"
	EventStopped          EventType = "stopped"
	EventTracked          EventType = "tracked"
)

// ReadinessReason is why this machine may not take a write now.
type ReadinessReason string

const (
	// ReasonNotOrigin means the database is not a failover database, or
	// this machine is not its origin.
	ReasonNotOrigin ReadinessReason = "not_origin"
	// ReasonLapsed means the lease ran out, so another machine may take over.
	ReasonLapsed ReadinessReason = "lapsed"
	// ReasonNotWriter means no machine holds an active lock, or this one
	// does not.
	ReasonNotWriter ReadinessReason = "not_writer"
	// ReasonDraining means this machine is draining, paused, or has not
	// confirmed its lock after a pause.
	ReasonDraining ReadinessReason = "draining"
	// ReasonNotSynced means the database is not synced yet, as while it
	// restores or catches up after a promotion.
	ReasonNotSynced ReadinessReason = "not_synced"
	// ReasonLeaseShort means the lease left, after the call's round trip,
	// is not more than the minimum asked for.
	ReasonLeaseShort ReadinessReason = "lease_short"
	// ReasonUnknownRole means the failover handle has not heard its role,
	// as while its daemon does not answer; no request was made.
	ReasonUnknownRole ReadinessReason = "unknown_role"
	// ReasonUnavailable means the daemon did not answer in time, could not
	// be reached, or answered unavailable; WriterReadiness.Err says which.
	ReasonUnavailable ReadinessReason = "unavailable"
)

// AcquireDecision is what an acquire did with the local file.
type AcquireDecision string

const (
	// DecisionCreated means neither the server nor this machine had the
	// database, so it is a new one.
	DecisionCreated AcquireDecision = "created"
	// DecisionMatched means the local file already was the server's head.
	DecisionMatched AcquireDecision = "matched"
	// DecisionResumed means this machine already held the write lock.
	DecisionResumed AcquireDecision = "resumed"
	// DecisionDownloaded means the head was downloaded to a missing file.
	DecisionDownloaded AcquireDecision = "downloaded"
	// DecisionFastForwarded means the local file was brought up to the head.
	DecisionFastForwarded AcquireDecision = "fast_forwarded"
	// DecisionReplaced means the head replaced a local file that differed,
	// with DiscardLocal or an empty file.
	DecisionReplaced AcquireDecision = "replaced"
)
