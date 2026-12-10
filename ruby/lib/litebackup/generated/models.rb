# frozen_string_literal: true

# Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

module Litebackup
  module Internal
    # The socket API's wire types. The client decodes answers into them or into
    # the results in results.rb; they are not public.
    module Models
      # What happened to a database: role_changed (role is origin or replica, and message is text),
      # draining (a failover origin stops being the origin before a drain releases its lock: its
      # role is unknown until the next role_changed), denied (path names the refused file, such as a
      # failover's file that holds writes the server lacks), path_unreadable (path names the path a
      # backup rule could not read), and the others by their names.
      module EventType
        ACQUIRED = "acquired"
        DENIED = "denied"
        DOWNLOAD_FINISHED = "download_finished"
        DOWNLOAD_STARTED = "download_started"
        DRAINING = "draining"
        IMAGE_WRITTEN = "image_written"
        LOCAL_WRITE = "local_write"
        LOCK_LOST = "lock_lost"
        OFFLOADED = "offloaded"
        OFFLOADING = "offloading"
        OFFLOAD_UNDONE = "offload_undone"
        OFFLOAD_FAILED = "offload_failed"
        PATH_UNREADABLE = "path_unreadable"
        REBASED = "rebased"
        RELEASED = "released"
        REPLICATING = "replicating"
        RESTORED = "restored"
        REVERTED = "reverted"
        ROLE_CHANGED = "role_changed"
        ROLLBACK_SCAN = "rollback_scan"
        SERVER_GENERATION = "server_generation"
        STOPPED = "stopped"
        TRACKED = "tracked"
        ALL = [
          ACQUIRED,
          DENIED,
          DOWNLOAD_FINISHED,
          DOWNLOAD_STARTED,
          DRAINING,
          IMAGE_WRITTEN,
          LOCAL_WRITE,
          LOCK_LOST,
          OFFLOADED,
          OFFLOADING,
          OFFLOAD_UNDONE,
          OFFLOAD_FAILED,
          PATH_UNREADABLE,
          REBASED,
          RELEASED,
          REPLICATING,
          RESTORED,
          REVERTED,
          ROLE_CHANGED,
          ROLLBACK_SCAN,
          SERVER_GENERATION,
          STOPPED,
          TRACKED
        ].freeze
      end

      class Event < Data.define(:id, :time, :name, :type, :message, :role, :path)
        extend WireModel
        # role: for role_changed, the new role
        # path: for refused, the refused file; for path_unreadable, the path the rule could not read
        WIRE_FIELDS = {
          id: [:integer, true],
          time: [:time, true],
          name: [:string, false],
          type: [:string, true],
          message: [:string, true],
          role: [:string, false],
          path: [:string, false]
        }.freeze
      end

      # A version the server acknowledged. Clients decide what durability is enough.
      class SyncedState < Data.define(:version, :state_digest, :time)
        extend WireModel
        # state_digest: opaque state digest, lowercase hex whose length the hash algorithm sets (16
        # digits today); compare it for equality only
        WIRE_FIELDS = {
          version: [:integer, true],
          state_digest: [:string, true],
          time: [:time, false]
        }.freeze
      end

      # The newest version the server reported the primary bucket holds.
      class ArchivedVersion < Data.define(:version, :archived)
        extend WireModel
        # archived: when the server recorded the version as archived
        WIRE_FIELDS = {
          version: [:integer, true],
          archived: [:time, false]
        }.freeze
      end

      # how far a version must reach: server once the server holds it, bucket once the bucket holds
      # it too, whether the bucket is a cloud provider's or a local directory
      module Durability
        SERVER = "server"
        BUCKET = "bucket"
        ALL = [
          SERVER,
          BUCKET
        ].freeze
      end

      # the full scans of one database for one reason in this client session
      class FullScanCount < Data.define(:reason, :count, :bytes, :scanned)
        extend WireModel
        # reason: why every page was read, such as first_sync, verify, hints_lost,
        # hints_lost_in_background, staged_resume, head_match, file_replaced, or unchanged_check; a
        # reason this list does not name may appear
        # bytes: the pages read times the page size, summed over the scans
        # scanned: when the newest of these scans ended
        WIRE_FIELDS = {
          reason: [:string, true],
          count: [:integer, true],
          bytes: [:integer, true],
          scanned: [:time, true]
        }.freeze
      end

      class DatabaseStatus < Data.define(:name, :path, :role, :state, :acquired, :failover, :backup_rule_id, :local_changed, :synced_server, :synced_bucket, :journal_mode, :page_count, :sync_count, :hint_misses, :full_scan_reason, :writer_machine_label, :error, :failed, :syncing, :retrying, :synced, :pending, :released, :offloaded, :next_retry, :draining, :machine_label, :maintenance, :offload_on_release, :offload_durability, :full_scans)
        extend WireModel
        ROLE_ORIGIN = "origin"
        ROLE_REPLICA = "replica"
        STATE_PENDING = "pending"
        STATE_SYNCING = "syncing"
        STATE_RETRYING = "retrying"
        STATE_SYNCED = "synced"
        STATE_WAITING = "waiting"
        STATE_OFFLOADING = "offloading"
        STATE_OFFLOADED = "offloaded"
        STATE_STOPPED = "stopped"
        STATE_CONFLICTED = "conflicted"
        STATE_ERROR = "error"

        # role: origin when this machine writes the database and backs it up; replica for a live
        # readonly copy
        # state: pending while a backup or failover origin awaits a worker or holds no write lock,
        # as after a start or a drain, until a sync takes it (a start takes back the lock of each
        # backup a drain left pending while the head is still the version it last synced); syncing
        # while changes stream; retrying while an origin's syncs fail, with error saying why and
        # next_retry when the next attempt runs; synced when the server holds every change: a backup
        # or failover origin whose last sync landed with no change seen after it, until its next
        # change, or a released database whose last version is on the server; waiting while another
        # machine is the origin; offloading while being removed locally after its last sync, or
        # finishing a removal a stop interrupted; acquire brings it back; offloaded when the local
        # file was removed because the server, or the bucket when the offload asked for it, holds
        # its last version; stopped for a stopped replica; conflicted when this copy was refused and
        # left as it is, because its file differs from the server head or its write lock was lost or
        # broken; error, with error saying why
        # acquired: the database is acquired and released by a worker rather than backed up
        # continuously
        # failover: the database belongs to a failover and changes role when the origin does
        # backup_rule_id: the backup or failover rule that tracks the database on this machine;
        # absent for an acquired database and a replica
        # journal_mode: wal, rollback, or unknown before the first scan. A full scan of a
        # rollback-journal database holds a read lock that blocks the app's writers until it ends,
        # so it runs at full speed rather than at --scan-bytes-per-second, and the first scan past
        # 256 MB records a rollback_scan event with its duration. Switch such a database to WAL mode
        # (PRAGMA journal_mode = WAL), where scans never block writers; Litebackup never changes the
        # journal mode itself.
        # full_scan_reason: why the newest sync read every page; null when it did not
        # writer_machine_label: the machine label of the last writer this machine saw; null when
        # that writer has none, and once this machine released the database, drained it, or
        # offloaded a copy whose write lock it held, as no writer is known then
        # syncing: when the first change the server lacks was seen; absent when the server has every
        # change seen. It survives restarts and may be earlier than the real first change, never
        # later.
        # retrying: when the current run of failed syncs began, with the first failure after the
        # last success; absent once a sync succeeds
        # synced: when the newest sync landed, the time synced_server holds
        # pending: when a backup or failover origin was left without its write lock, by a start, a
        # drain, or a dropped lock; absent once a sync takes the lock
        # released: when this machine last released the database
        # offloaded: when the local file was removed because the server or the bucket holds its
        # version; absent once an acquire brings it back
        # next_retry: when the next attempt of a failed sync runs; absent when none is scheduled
        # draining: set on a failover origin while this machine drains, and on one a drain released,
        # which holds no write lock until it takes one again; a failover then reports its role as
        # unknown, as after a draining event
        # machine_label: the name this machine shows on the server and as the writer of its
        # databases; null when it has none
        # offload_on_release: the client deletes the released copy once offload_durability holds it
        # offload_durability: what an offload of this acquired copy waits for: server removes the
        # released copy once the server holds its last version, bucket once the bucket holds it too.
        # An acquire, a release with offload, and an explicit offload each save the durability they
        # asked for. Absent when the database is not acquired
        # full_scans: the syncs and checks that read every page of this database in this client
        # session, by reason, empty when there were none. Null unless the request set
        # include_full_scans
        WIRE_FIELDS = {
          name: [:string, true],
          path: [:string, true],
          role: [:string, true],
          state: [:string, true],
          acquired: [:boolean, true],
          failover: [:boolean, true],
          backup_rule_id: [:string, false],
          local_changed: [:boolean, true],
          synced_server: [[:model, :SyncedState], true],
          synced_bucket: [[:model, :ArchivedVersion], true],
          journal_mode: [:string, true],
          page_count: [:integer, true],
          sync_count: [:integer, true],
          hint_misses: [:integer, true],
          full_scan_reason: [:string, false],
          writer_machine_label: [:string, false],
          error: [:string, false],
          failed: [:time, false],
          syncing: [:time, false],
          retrying: [:time, false],
          synced: [:time, false],
          pending: [:time, false],
          released: [:time, false],
          offloaded: [:time, false],
          next_retry: [:time, false],
          draining: [:boolean, false],
          machine_label: [:string, false],
          maintenance: [:boolean, false],
          offload_on_release: [:boolean, false],
          offload_durability: [:string, false],
          full_scans: [[:list, [:model, :FullScanCount]], false]
        }.freeze
      end

      class Status < Data.define(:next_cursor, :session, :server, :client_version, :lease_id, :lease_expires, :watch, :open_file_limit, :paused, :unreadable_paths, :databases)
        extend WireModel
        # next_cursor: pass as cursor to read the next page; null on the last page
        # lease_id: the ID of the lease the server gave this client session, which holds its write
        # locks; empty before the client reached the server
        # open_file_limit: The soft limit on open files the daemon runs with. Each active backup
        # holds about four, and the daemon lowers its default number of active backups to fit.
        # paused: why the client does no work with the server, such as a server that needs a newer
        # client protocol, or one this client session has not reached; local changes stay pending,
        # and the client resumes on its own once the server answers with a protocol it shares. Null
        # while it is not paused
        # unreadable_paths: the paths a backup rule cannot read, most recent first; the events API
        # has the history
        WIRE_FIELDS = {
          next_cursor: [:string, false],
          session: [:string, true],
          server: [:string, true],
          client_version: [:string, true],
          lease_id: [:string, true],
          lease_expires: [:time, false],
          watch: [:string, true],
          open_file_limit: [:integer, false],
          paused: [:string, false],
          unreadable_paths: [[:list, [:model, :Event]], true],
          databases: [[:list, [:model, :DatabaseStatus]], true]
        }.freeze
      end

      # What went wrong, in one word. The socket answers with file_exists (the file a restore or an
      # acquire would write, or a -journal, -wal, or -shm beside it, already exists), rule_exists (a
      # backup rule with other settings already covers the path, and the error carries that rule),
      # lock_unavailable (another machine holds the write lock a command asks for, as an acquire, a
      # revert, or a failover does), not_found, still_open, invalid_argument, timeout,
      # cursor_expired (an events after_event_id older than the oldest event kept), changed (an
      # offload or acquire refused because the local file changed under it: written after its last
      # sync, never synced, or written while an acquire replaced it), rule_database (a release of a
      # database a backup rule on this machine keeps, whose write lock the rule never gives up; stop
      # its backup to hand it off), not_durable (an offload refused until the server, or the bucket
      # when it waits for bucket durability, holds the synced version, or a wait for the bucket
      # whose name now holds another server database), and the others by their names; busy (a
      # foreground backup refused because another job, a continuous backup, or another machine
      # writes the database), cancelled (a command interrupted before it finished), drain_required
      # (a credential other than the one the client took its write locks with, refused until a drain
      # released them), and launch_failed (the command could not start the client on this machine,
      # or the client exited before it listened) come from the litebackup command alone, which also
      # answers unauthenticated when this machine has not joined a server. A refusal from the server
      # becomes client_unsupported (426: the server needs a newer litebackup on this machine) or,
      # with 503, not_configured (the server waits for setup), wrong_server (the server this machine
      # reached is not the one its session joined, or does not own the database), unauthenticated
      # (the server no longer accepts this machine's key), forbidden (the key may not do this),
      # plan_limit (the server's plan has no room for another database), rate_limited (the server
      # limits requests and asks to be tried later: a restore retries it for about 30 seconds, as
      # its Retry-After says, before it answers so), or integrity (the version's bucket objects
      # failed an integrity check). A restore answers integrity too when every page of the version
      # arrived intact but SQLite's quick_check finds the database damaged: the version itself is
      # corrupt, so a retry gives the same file, and an earlier version is the way back. A transfer
      # cut short stays unavailable. lock_unavailable, lock_lost, not_found, invalid_argument, and
      # timeout keep their meaning, and any other refusal (a busy server, one short of disk, one
      # unreachable) is unavailable. A client treats a code it does not know as a failure.
      module ErrorCode
        BUSY = "busy"
        CANCELLED = "cancelled"
        CHANGED = "changed"
        CLIENT_UNSUPPORTED = "client_unsupported"
        CONFLICT = "conflict"
        CURSOR_EXPIRED = "cursor_expired"
        DRAIN_REQUIRED = "drain_required"
        FILE_EXISTS = "file_exists"
        FORBIDDEN = "forbidden"
        INTEGRITY = "integrity"
        INTERNAL = "internal"
        INVALID_ARGUMENT = "invalid_argument"
        LAUNCH_FAILED = "launch_failed"
        LIMIT_EXCEEDED = "limit_exceeded"
        LOCK_LOST = "lock_lost"
        LOCK_UNAVAILABLE = "lock_unavailable"
        METHOD_NOT_ALLOWED = "method_not_allowed"
        NOT_CONFIGURED = "not_configured"
        NOT_DURABLE = "not_durable"
        NOT_FOUND = "not_found"
        PLAN_LIMIT = "plan_limit"
        RATE_LIMITED = "rate_limited"
        RULE_DATABASE = "rule_database"
        RULE_EXISTS = "rule_exists"
        SDK_UNSUPPORTED = "sdk_unsupported"
        STILL_OPEN = "still_open"
        TIMEOUT = "timeout"
        UNAUTHENTICATED = "unauthenticated"
        UNAVAILABLE = "unavailable"
        WRONG_SERVER = "wrong_server"
        ALL = [
          BUSY,
          CANCELLED,
          CHANGED,
          CLIENT_UNSUPPORTED,
          CONFLICT,
          CURSOR_EXPIRED,
          DRAIN_REQUIRED,
          FILE_EXISTS,
          FORBIDDEN,
          INTEGRITY,
          INTERNAL,
          INVALID_ARGUMENT,
          LAUNCH_FAILED,
          LIMIT_EXCEEDED,
          LOCK_LOST,
          LOCK_UNAVAILABLE,
          METHOD_NOT_ALLOWED,
          NOT_CONFIGURED,
          NOT_DURABLE,
          NOT_FOUND,
          PLAN_LIMIT,
          RATE_LIMITED,
          RULE_DATABASE,
          RULE_EXISTS,
          SDK_UNSUPPORTED,
          STILL_OPEN,
          TIMEOUT,
          UNAUTHENTICATED,
          UNAVAILABLE,
          WRONG_SERVER
        ].freeze
      end

      class BackupRule < Data.define(:id, :path, :exclude, :name, :name_prefix, :watch, :maximum_local_databases, :offload_durability, :offload_rollback_journal, :failover, :latency_millis)
        extend WireModel
        # path: the path or glob
        # exclude: File or directory patterns to skip, absolute or relative to the fixed directory
        # of the source. ** matches zero or more components.
        # name: the resolved remote name for a single file, or empty for a directory or glob
        # name_prefix: the database name prefix for a directory or glob, or empty for a single file
        # offload_durability: what maximum_local_databases waits for before it removes a copy
        # latency_millis: the rule's own backup latency, or null when it uses the server's
        WIRE_FIELDS = {
          id: [:string, true],
          path: [:string, true],
          exclude: [[:list, :string], false],
          name: [:string, true],
          name_prefix: [:string, true],
          watch: [:string, true],
          maximum_local_databases: [:integer, true],
          offload_durability: [:string, true],
          offload_rollback_journal: [:boolean, true],
          failover: [:boolean, true],
          latency_millis: [:integer, false]
        }.freeze
      end

      class Error < Data.define(:code, :message, :request_id, :field, :rule)
        extend WireModel
        # request_id: the ID of the request that failed, also in the Litebackup-Request-ID response
        # header: the server's, when the server refused or failed the call, or else the client's
        # own; quote it when reporting a problem
        # field: on 400 invalid_argument, the request field at fault, when one is
        # rule: for rule_exists from backup-rules/start, the rule already saved for the path; stop
        # it by its ID before saving different settings
        WIRE_FIELDS = {
          code: [:string, true],
          message: [:string, true],
          request_id: [:string, true],
          field: [:string, false],
          rule: [[:model, :BackupRule], false]
        }.freeze
      end

      class DatabaseStatusList < Data.define(:next_cursor, :databases)
        extend WireModel
        # next_cursor: pass as cursor to read the next page; null on the last page
        WIRE_FIELDS = {
          next_cursor: [:string, false],
          databases: [[:list, [:model, :DatabaseStatus]], true]
        }.freeze
      end

      class RestorableVersion < Data.define(:version, :state_digest, :time, :archived)
        extend WireModel
        # state_digest: opaque state digest, lowercase hex whose length the hash algorithm sets (16
        # digits today); compare it for equality only
        # time: when the version was synced
        # archived: when the server recorded the primary bucket's object of this version as
        # archived; absent when the primary bucket does not hold the version, as for one synced
        # between archive passes, which restores only until history pruning removes its segment
        WIRE_FIELDS = {
          version: [:integer, true],
          state_digest: [:string, true],
          time: [:time, true],
          archived: [:time, false]
        }.freeze
      end

      class VersionList < Data.define(:versions, :next_cursor)
        extend WireModel
        # next_cursor: pass as cursor to read the next page; null on the last page
        WIRE_FIELDS = {
          versions: [[:list, [:model, :RestorableVersion]], true],
          next_cursor: [:string, false]
        }.freeze
      end

      class RestoreRequest < Data.define(:name, :path, :version, :time, :umask)
        extend WireModel
        # path: absolute path of a new file in an existing directory
        # version: the version to restore; the head when neither version nor time is set
        # time: restore the newest version at or before this time
        # umask: the caller's file mode creation mask, such as 18 for 022; the file gets 0666 less
        # it, as one the caller created would. Absent uses the client's own umask. The litebackup
        # command sends its own.
        WIRE_FIELDS = {
          name: [:string, true],
          path: [:string, true],
          version: [:integer, false],
          time: [:time, false],
          umask: [:integer, false]
        }.freeze
      end

      class RestoreResult < Data.define(:name, :path, :version, :page_count, :page_size, :state_digest)
        extend WireModel
        # state_digest: opaque state digest, lowercase hex whose length the hash algorithm sets (16
        # digits today); compare it for equality only
        WIRE_FIELDS = {
          name: [:string, true],
          path: [:string, true],
          version: [:integer, true],
          page_count: [:integer, true],
          page_size: [:integer, true],
          state_digest: [:string, true]
        }.freeze
      end

      class RevertRequest < Data.define(:name, :version, :time)
        extend WireModel
        # version: the version whose content the new head holds; set version or time
        # time: revert to the newest version at or before this time; set version or time
        WIRE_FIELDS = {
          name: [:string, true],
          version: [:integer, false],
          time: [:time, false]
        }.freeze
      end

      class RevertResult < Data.define(:database, :source_version, :version, :state_digest)
        extend WireModel
        # source_version: the version whose content the new head holds; it and every version after
        # it stay restorable
        # version: the new head, one past the head before the revert
        # state_digest: the new head's opaque state digest, which is the source version's, lowercase
        # hex whose length the hash algorithm sets (16 digits today); compare it for equality only
        WIRE_FIELDS = {
          database: [[:model, :DatabaseStatus], true],
          source_version: [:integer, true],
          version: [:integer, true],
          state_digest: [:string, true]
        }.freeze
      end

      class SyncRequest < Data.define(:name)
        extend WireModel
        WIRE_FIELDS = {
          name: [:string, true]
        }.freeze
      end

      class AcquireRequest < Data.define(:name, :path, :maintenance, :existing, :discard_local, :offload_on_release, :offload_durability, :machine_label, :timeout_millis, :lock_timeout_millis, :umask)
        extend WireModel
        # path: absolute path of the local file; defaults to the path this machine uses
        # maintenance: checkpoint and, past the freelist threshold, VACUUM on release
        # existing: refuse a name with no version on the server and no local file with 404
        # not_found; without it the acquire creates the database, an empty file at path
        # discard_local: replace a local file that diverged from the server head with the head,
        # discarding its writes the head lacks; without it such a file is refused with 409 conflict
        # and left untouched
        # offload_on_release: lets Litebackup delete the released copy once offload_durability holds
        # it
        # offload_durability: what an offload of the released copy waits for; server, the default,
        # once the server holds its last version, bucket once the bucket holds it too. A release
        # with offload sets it to the release's durability.
        # machine_label: the name this machine shows on the server and as the writer of this
        # database only
        # timeout_millis: bound on downloading the head
        # lock_timeout_millis: how long to wait for the write lock while another machine holds it,
        # trying again until it is released; 0 refuses at once with lock_unavailable. It adds to the
        # timeout.
        # umask: the caller's file mode creation mask, such as 18 for 022; a file the acquire
        # creates, the head downloaded where none was or the empty file an offload removed, gets
        # 0666 less it, as one the caller created would. A copy the head replaces keeps its bits.
        # Absent uses the client's own umask. The litebackup command sends its own.
        WIRE_FIELDS = {
          name: [:string, true],
          path: [:string, false],
          maintenance: [:boolean, false],
          existing: [:boolean, false],
          discard_local: [:boolean, false],
          offload_on_release: [:boolean, false],
          offload_durability: [:string, false],
          machine_label: [:string, false],
          timeout_millis: [:integer, false],
          lock_timeout_millis: [:integer, false],
          umask: [:integer, false]
        }.freeze
      end

      class AcquireResult < Data.define(:database, :decision)
        extend WireModel
        DECISION_CREATED = "created"
        DECISION_MATCHED = "matched"
        DECISION_RESUMED = "resumed"
        DECISION_DOWNLOADED = "downloaded"
        DECISION_FAST_FORWARDED = "fast_forwarded"
        DECISION_REPLACED = "replaced"

        # decision: what the acquire did to the local file
        WIRE_FIELDS = {
          database: [[:model, :DatabaseStatus], true],
          decision: [:string, true]
        }.freeze
      end

      class ReleaseRequest < Data.define(:name, :durability, :offload, :timeout_millis)
        extend WireModel
        # durability: server returns once the final sync is acknowledged; bucket waits for the
        # bucket too
        # offload: remove the local file once durability holds the released version, the server with
        # durability server and the bucket with durability bucket; an offload refused as not_durable
        # is left to a later offload pass
        # timeout_millis: how long to wait for the database to close and for the chosen durability
        WIRE_FIELDS = {
          name: [:string, true],
          durability: [:string, false],
          offload: [:boolean, false],
          timeout_millis: [:integer, false]
        }.freeze
      end

      class ReleaseResult < Data.define(:database, :checkpointed, :vacuumed, :offloaded)
        extend WireModel
        # offloaded: when the release removed the local file; absent when it kept the file
        WIRE_FIELDS = {
          database: [[:model, :DatabaseStatus], true],
          checkpointed: [:boolean, true],
          vacuumed: [:boolean, true],
          offloaded: [:time, false]
        }.freeze
      end

      class OffloadRequest < Data.define(:name, :durability)
        extend WireModel
        # durability: what the offload waits for before it removes the copy: server, the default,
        # once the server holds its synced version; bucket once the bucket holds it too. Until then
        # it is refused with not_durable.
        WIRE_FIELDS = {
          name: [:string, true],
          durability: [:string, false]
        }.freeze
      end

      class Writer < Data.define(:name, :active, :this_machine, :writer_machine_label, :lock_acquired, :lease_expires, :lease_remaining_millis, :lapsed)
        extend WireModel
        # active: whether some machine holds the write lock and its lease still runs
        # this_machine: whether this machine's session holds the write lock
        # writer_machine_label: the machine label of the writer, or empty when nobody holds the lock
        # lock_acquired: when the writer took the lock
        # lease_expires: on the server's clock
        # lease_remaining_millis: how long the lease still runs, negative once it ran out
        # lapsed: the writer's lease ran out, so another machine may take over
        WIRE_FIELDS = {
          name: [:string, true],
          active: [:boolean, true],
          this_machine: [:boolean, true],
          writer_machine_label: [:string, true],
          lock_acquired: [:time, false],
          lease_expires: [:time, false],
          lease_remaining_millis: [:integer, false],
          lapsed: [:boolean, true]
        }.freeze
      end

      # not_origin, the database is not a failover origin; lapsed, the lease ran out; not_writer,
      # this machine does not hold an active lock; draining, this machine is draining, paused, or
      # has not confirmed its lock after a pause; not_synced, the database is not synced, as while
      # it restores or catches up; lease_short, no more than minimum_lease_millis of lease is left
      module ReadinessReason
        NOT_ORIGIN = "not_origin"
        LAPSED = "lapsed"
        NOT_WRITER = "not_writer"
        DRAINING = "draining"
        NOT_SYNCED = "not_synced"
        LEASE_SHORT = "lease_short"
        ALL = [
          NOT_ORIGIN,
          LAPSED,
          NOT_WRITER,
          DRAINING,
          NOT_SYNCED,
          LEASE_SHORT
        ].freeze
      end

      class WriterReadiness < Data.define(:name, :ready, :reason, :lease_remaining_millis)
        extend WireModel
        # ready: whether this machine may take a write now
        # reason: the first check that failed, or null when ready
        # lease_remaining_millis: the lease left when the client answered, after the time the checks
        # took; null when no machine holds the lock
        WIRE_FIELDS = {
          name: [:string, true],
          ready: [:boolean, true],
          reason: [:string, false],
          lease_remaining_millis: [:integer, false]
        }.freeze
      end

      class BackupRequest < Data.define(:path, :exclude, :name, :name_prefix, :watch, :maximum_local_databases, :offload_durability, :offload_rollback_journal, :latency_millis)
        extend WireModel
        WATCH_INOTIFY = "inotify"
        WATCH_POLL = "poll"

        # path: absolute file, directory, or glob with optional ** segments
        # exclude: File or directory patterns to skip, absolute or relative to the fixed directory
        # of the source. ** matches zero or more components.
        # name: the database name for a single path; must already be a valid name
        # name_prefix: database name prefix such as app/ (a trailing / is added when missing); names
        # are the prefix plus the relative file path
        # maximum_local_databases: when positive, offload the least recently changed idle databases
        # past this count once offload_durability holds them
        # offload_durability: what maximum_local_databases waits for before it removes a copy;
        # server, the default, once the server holds its last version, bucket once the bucket holds
        # it too
        # offload_rollback_journal: lets maximum_local_databases offload rollback-journal databases
        # too, on the operator's word that nothing keeps them open while idle; WAL databases are
        # offloaded either way
        # latency_millis: how long a change to the rule's databases may wait before the daemon sends
        # it to the server, from 1 millisecond to a day; omitted uses the server's backup latency
        WIRE_FIELDS = {
          path: [:string, true],
          exclude: [[:list, :string], false],
          name: [:string, false],
          name_prefix: [:string, false],
          watch: [:string, false],
          maximum_local_databases: [:integer, false],
          offload_durability: [:string, false],
          offload_rollback_journal: [:boolean, false],
          latency_millis: [:integer, false]
        }.freeze
      end

      class BackupList < Data.define(:rules, :next_cursor)
        extend WireModel
        # next_cursor: pass as cursor to read the next page; null on the last page
        WIRE_FIELDS = {
          rules: [[:list, [:model, :BackupRule]], true],
          next_cursor: [:string, false]
        }.freeze
      end

      class StopBackupRequest < Data.define(:name, :rule_id)
        extend WireModel
        # name: Exact remote name of a database with its own backup rule on this machine.
        # rule_id: ID returned by start or listed by rules. Stops the whole rule, including future
        # matches.
        WIRE_FIELDS = {
          name: [:string, false],
          rule_id: [:string, false]
        }.freeze
      end

      class StopBackupResult < Data.define(:lease_pending)
        extend WireModel
        WIRE_FIELDS = {
          lease_pending: [:boolean, true]
        }.freeze
      end

      class FailoverRequest < Data.define(:path, :name, :timeout_millis, :discard_local)
        extend WireModel
        # path: absolute path of the database, the same on every machine
        # name: the database name; defaults to the relative file path
        # timeout_millis: bound on the first download of a replica
        # discard_local: replace a file at the path that differs from the server head with the head,
        # discarding its writes the head lacks; without it such a file is refused with 409 conflict
        # and left untouched
        WIRE_FIELDS = {
          path: [:string, true],
          name: [:string, false],
          timeout_millis: [:integer, false],
          discard_local: [:boolean, false]
        }.freeze
      end

      class Failover < Data.define(:name, :path, :role, :database, :writer)
        extend WireModel
        ROLE_ORIGIN = "origin"
        ROLE_REPLICA = "replica"

        WIRE_FIELDS = {
          name: [:string, true],
          path: [:string, true],
          role: [:string, true],
          database: [[:model, :DatabaseStatus], true],
          writer: [[:model, :Writer], true]
        }.freeze
      end

      # Either name and path, for one database, or name_prefix and directory, for every database
      # under it.
      class ReplicaRequest < Data.define(:name, :path, :name_prefix, :directory, :write_protection, :timeout_millis)
        extend WireModel
        WRITE_PROTECTION_LOCK = "lock"
        WRITE_PROTECTION_DETECT = "detect"
        WRITE_PROTECTION_NONE = "none"

        # path: with name, the replica file, defaulting to the path this machine uses
        # name_prefix: database name prefix such as app/; replicates every database under it
        # directory: with name_prefix, the directory that receives <directory>/<name relative to the
        # prefix>
        # write_protection: lock (default) holds the SQLite write lock so app writes get SQLITE_BUSY
        # while readers carry on; detect rebases after a local write; none trusts apps to open with
        # mode=ro
        # timeout_millis: bound on downloading the first version of a single replica
        WIRE_FIELDS = {
          name: [:string, false],
          path: [:string, false],
          name_prefix: [:string, false],
          directory: [:string, false],
          write_protection: [:string, false],
          timeout_millis: [:integer, false]
        }.freeze
      end

      class PrefixReplica < Data.define(:id, :name_prefix, :directory, :write_protection, :database_count)
        extend WireModel
        # name_prefix: the database name prefix the replica follows
        # directory: the directory that receives <directory>/<name relative to the prefix>
        # database_count: how many databases under the prefix this machine replicates
        WIRE_FIELDS = {
          id: [:string, true],
          name_prefix: [:string, true],
          directory: [:string, true],
          write_protection: [:string, true],
          database_count: [:integer, true]
        }.freeze
      end

      # The replica for a name, or the prefix replica for a prefix.
      class ReplicaResult < Data.define(:database, :prefix_replica)
        extend WireModel
        WIRE_FIELDS = {
          database: [[:model, :DatabaseStatus], false],
          prefix_replica: [[:model, :PrefixReplica], false]
        }.freeze
      end

      class ReplicaList < Data.define(:prefixes, :replicas, :next_cursor)
        extend WireModel
        # next_cursor: pass as cursor to read the next page; null on the last page
        WIRE_FIELDS = {
          prefixes: [[:list, [:model, :PrefixReplica]], true],
          replicas: [[:list, [:model, :DatabaseStatus]], true],
          next_cursor: [:string, false]
        }.freeze
      end

      # Either name for one replica, or name_prefix and directory for a prefix replica.
      class StopReplicaRequest < Data.define(:name, :name_prefix, :directory)
        extend WireModel
        # directory: with name_prefix, the directory the prefix replica was started with
        WIRE_FIELDS = {
          name: [:string, false],
          name_prefix: [:string, false],
          directory: [:string, false]
        }.freeze
      end

      class Empty < Data.define
        extend WireModel
        WIRE_FIELDS = {}.freeze
      end

      class EventList < Data.define(:events, :next_event_id)
        extend WireModel
        # next_event_id: the ID of the newest event in the answer, or the after_event_id asked with
        # when it holds none; pass it as after_event_id to read the events after these, or to follow
        # new ones with wait_millis. The answer is the newest event when it holds fewer events than
        # its limit
        WIRE_FIELDS = {
          events: [[:list, [:model, :Event]], true],
          next_event_id: [:integer, true]
        }.freeze
      end

      class ShutdownRequest < Data.define(:durability, :timeout_millis)
        extend WireModel
        DURABILITY_NONE = "none"
        DURABILITY_SERVER = "server"
        DURABILITY_BUCKET = "bucket"

        WIRE_FIELDS = {
          durability: [:string, false],
          timeout_millis: [:integer, false]
        }.freeze
      end

      class DrainFailure < Data.define(:name, :code, :message)
        extend WireModel
        WIRE_FIELDS = {
          name: [:string, true],
          code: [:string, true],
          message: [:string, true]
        }.freeze
      end

      class ShutdownResult < Data.define(:released_count, :failures)
        extend WireModel
        # released_count: how many databases the drain synced as asked and released
        # failures: every database the drain could not sync, wait for, or release, each keeping any
        # write lock it holds, and every conflicted copy whose writes are not on the server, with
        # conflict; empty only when the drain released every database it covers, which is the one
        # case the daemon stops
        WIRE_FIELDS = {
          released_count: [:integer, true],
          failures: [[:list, [:model, :DrainFailure]], true]
        }.freeze
      end

      # Counts by the same public state as paged status; this reads known changes and does not scan
      # database files.
      class StatusSummary < Data.define(:total, :pending_count, :syncing_count, :retrying_count, :synced_count, :waiting_count, :offloading_count, :offloaded_count, :stopped_count, :conflicted_count, :error_count)
        extend WireModel
        WIRE_FIELDS = {
          total: [:integer, true],
          pending_count: [:integer, true],
          syncing_count: [:integer, true],
          retrying_count: [:integer, true],
          synced_count: [:integer, true],
          waiting_count: [:integer, true],
          offloading_count: [:integer, true],
          offloaded_count: [:integer, true],
          stopped_count: [:integer, true],
          conflicted_count: [:integer, true],
          error_count: [:integer, true]
        }.freeze
      end
    end
  end
end
