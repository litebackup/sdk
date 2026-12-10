# frozen_string_literal: true

module Litebackup
  # The fields with a fixed set of values, one module of frozen strings each.
  # A value a newer daemon sends that a module does not list is kept as its
  # string, so compare with these constants or the models' predicates, such
  # as status.synced? and writer.lapsed?.

  # A database's role on this machine. The daemon reports origin and replica;
  # a failover reports unknown while the daemon has not confirmed its role.
  module Role
    # This machine writes the database and backs it up.
    ORIGIN = "origin"
    # A live readonly copy.
    REPLICA = "replica"
    UNKNOWN = "unknown"
    ALL = [ORIGIN, REPLICA, UNKNOWN].freeze
  end

  # A database's public state; DatabaseStatus#state.
  module DatabaseState
    PENDING = "pending"
    SYNCING = "syncing"
    RETRYING = "retrying"
    SYNCED = "synced"
    WAITING = "waiting"
    OFFLOADING = "offloading"
    OFFLOADED = "offloaded"
    STOPPED = "stopped"
    CONFLICTED = "conflicted"
    ERROR = "error"
    ALL = [PENDING, SYNCING, RETRYING, SYNCED, WAITING, OFFLOADING, OFFLOADED, STOPPED, CONFLICTED, ERROR].freeze
  end

  # How far a version must reach: the server, or the bucket too (bucket).
  # none, for a session shutdown only, waits for neither.
  module Durability
    NONE = "none"
    SERVER = "server"
    BUCKET = "bucket"
    ALL = [NONE, SERVER, BUCKET].freeze
  end

  # How a replica keeps the app from writing its file: lock (the default)
  # holds SQLite's write lock, detect rebases after a local write, and none
  # trusts the app to open it readonly.
  module WriteProtection
    LOCK = "lock"
    DETECT = "detect"
    NONE = "none"
    ALL = [LOCK, DETECT, NONE].freeze
  end

  # How the daemon notices a backup rule's changes.
  module WatchMethod
    INOTIFY = "inotify"
    POLL = "poll"
    ALL = [INOTIFY, POLL].freeze
  end

  # What happened to a database: Event#type.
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
      ACQUIRED, DENIED, DOWNLOAD_FINISHED, DOWNLOAD_STARTED, DRAINING, IMAGE_WRITTEN, LOCAL_WRITE, LOCK_LOST,
      OFFLOADED, OFFLOADING, OFFLOAD_UNDONE, OFFLOAD_FAILED, PATH_UNREADABLE, REBASED, RELEASED, REPLICATING,
      RESTORED, REVERTED, ROLE_CHANGED, ROLLBACK_SCAN, SERVER_GENERATION, STOPPED, TRACKED
    ].freeze
  end

  # Why this machine may not take a write now: WriterReadiness#reason, the
  # first check that failed.
  module ReadinessReason
    # The database is not a failover database, or its role is not origin.
    NOT_ORIGIN = "not_origin"
    # The lease ran out, so another machine may take over.
    LAPSED = "lapsed"
    # No machine holds an active lock, or this machine does not.
    NOT_WRITER = "not_writer"
    # This machine is draining, paused, or has not confirmed its lock after a pause.
    DRAINING = "draining"
    # The database is not synced, as while it restores or catches up.
    NOT_SYNCED = "not_synced"
    # No more than minimum_lease of the lease is left, once the round trip is counted.
    LEASE_SHORT = "lease_short"
    # The failover handle has not heard its role.
    UNKNOWN_ROLE = "unknown_role"
    # The daemon did not answer in time, could not be reached, or answered unavailable.
    UNAVAILABLE = "unavailable"
    ALL = [NOT_ORIGIN, LAPSED, NOT_WRITER, DRAINING, NOT_SYNCED, LEASE_SHORT, UNKNOWN_ROLE, UNAVAILABLE].freeze
  end

  # What an acquire did to the local file: AcquireResult#decision.
  module AcquireDecision
    CREATED = "created"
    MATCHED = "matched"
    RESUMED = "resumed"
    DOWNLOADED = "downloaded"
    FAST_FORWARDED = "fast_forwarded"
    REPLACED = "replaced"
    ALL = [CREATED, MATCHED, RESUMED, DOWNLOADED, FAST_FORWARDED, REPLACED].freeze
  end
end
