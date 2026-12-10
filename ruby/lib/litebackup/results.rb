# frozen_string_literal: true

require "time"

module Litebackup
  module Internal
    # Decodes a daemon JSON object into a hand-written result. Each result
    # names its fields' decodings with decodes:
    #
    #   :text            a string; "" when absent
    #   :optional_text   a string, or nil when absent
    #   :label           a string, or nil when absent or ""
    #   :count           an integer; 0 when absent
    #   :optional_count  an integer, or nil when absent
    #   :flag            a boolean; false when absent
    #   :time            a Time, or nil when absent
    #   :seconds         milliseconds on the wire, float seconds here, or nil when absent
    #   :texts           a list of strings; [] when absent
    #   [:result, C]     a C; C's zero result when absent
    #   [:results, C]    a list of C; [] when absent
    #   [:optional_results, C]  a list of C, or nil when absent
    #   :local           nil: the SDK sets it, and the wire never carries it
    #
    # Unknown fields are ignored, so a newer daemon's answers keep decoding,
    # and closed sets keep values this SDK does not know as their strings.
    module ResultDecoding
      # A result from a decoded JSON object.
      def from_wire(value)
        raise TypeError, "expected an object for #{name}, got #{value.class}" unless value.is_a?(Hash)

        new(**@decodings.to_h do |field, decoding|
          [field, ResultDecoding.decode(decoding, value[@wire_names.fetch(field, field.to_s)])]
        end)
      end

      def self.decode(decoding, value)
        case decoding
        when :text then value.nil? ? "" : value
        when :label then value.nil? || value == "" ? nil : value
        when :count then value.nil? ? 0 : expect(Integer, value)
        when :flag then value == true
        when :time then decode_time(value)
        when :seconds then value.nil? ? nil : expect(Numeric, value) / 1000.0
        when :texts then value.nil? ? [] : value
        when :optional_text then value
        when :optional_count then value.nil? ? nil : expect(Integer, value)
        when :local then nil
        else decode_composite(decoding, value)
        end
      end

      def self.decode_composite(decoding, value)
        shape, result = decoding
        case shape
        when :result then result.from_wire(value.nil? ? {} : value)
        when :results then value.nil? ? [] : decode_list(result, value)
        when :optional_results then value.nil? ? nil : decode_list(result, value)
        else raise ArgumentError, "unknown decoding #{decoding.inspect}"
        end
      end

      # Raises TypeError, the error every decoding raises for a value of the
      # wrong shape, unless value is a type.
      def self.expect(type, value)
        raise TypeError, "expected a #{type}, got #{value.class}" unless value.is_a?(type)

        value
      end

      def self.decode_time(value)
        return nil if value.nil?

        Time.iso8601(expect(String, value))
      rescue ArgumentError
        raise TypeError, "expected an ISO 8601 time, got #{value.inspect}"
      end

      def self.decode_list(result, value)
        raise TypeError, "expected a list, got #{value.class}" unless value.is_a?(Array)

        value.map { |element| result.from_wire(element) }
      end

      private

      # Names each field's decoding, and the wire names of fields renamed from them.
      def decodes(decodings, wire_names = {})
        @decodings = decodings.freeze
        @wire_names = wire_names.transform_values(&:to_s).freeze
      end
    end
  end

  # One page of a list: its items, and the cursor of the next page, nil on the
  # last one. An event page always has one, because the log has no last page.
  # Pass next_cursor as cursor to read the next page.
  Page = Data.define(:items, :next_cursor)

  # A version the server acknowledged.
  SyncedState = Data.define(:version, :state_digest, :time) do
    extend Internal::ResultDecoding

    decodes(version: :count, state_digest: :text, time: :time)
  end

  # The newest version the server reported the primary bucket holds, and when
  # it recorded it as archived.
  ArchivedVersion = Data.define(:version, :archived) do
    extend Internal::ResultDecoding

    decodes(version: :count, archived: :time)
  end

  # The full scans of one database for one reason in this client session.
  FullScanCount = Data.define(:reason, :count, :bytes, :scanned) do
    extend Internal::ResultDecoding

    decodes(reason: :text, count: :count, bytes: :count, scanned: :time)
  end

  # A database on this machine. role is a Role and state a DatabaseState;
  # draining, maintenance, and offload_on_release are false when the daemon
  # leaves them out. writer_machine_label is nil when no writer is known.
  DatabaseStatus = Data.define(
    :name, :path, :role, :state, :acquired, :failover, :backup_rule_id, :local_changed, :synced_server,
    :synced_bucket, :journal_mode, :page_count, :sync_count, :hint_misses, :full_scan_reason,
    :writer_machine_label, :error, :failed, :syncing, :retrying, :synced, :pending, :released, :offloaded,
    :next_retry, :draining, :machine_label, :maintenance, :offload_on_release, :offload_durability, :full_scans
  ) do
    extend Internal::ResultDecoding

    decodes(
      name: :text, path: :text, role: :text, state: :text, acquired: :flag, failover: :flag,
      backup_rule_id: :optional_text, local_changed: :flag, synced_server: [:result, SyncedState],
      synced_bucket: [:result, ArchivedVersion], journal_mode: :text, page_count: :count, sync_count: :count,
      hint_misses: :count, full_scan_reason: :optional_text, writer_machine_label: :label, error: :optional_text,
      failed: :time, syncing: :time, retrying: :time, synced: :time, pending: :time, released: :time,
      offloaded: :time, next_retry: :time, draining: :flag, machine_label: :optional_text, maintenance: :flag,
      offload_on_release: :flag, offload_durability: :optional_text,
      full_scans: [:optional_results, FullScanCount]
    )

    # Whether the server holds every change.
    def synced?
      state == DatabaseState::SYNCED
    end

    # Whether this machine drains the database, or a drain released it.
    def draining?
      draining
    end

    # Whether this machine writes the database.
    def origin?
      role == Role::ORIGIN
    end

    # Whether this is a live readonly copy.
    def replica?
      role == Role::REPLICA
    end
  end

  # An entry of the daemon's event log: type is an EventType and role a Role.
  Event = Data.define(:id, :time, :name, :type, :message, :role, :path) do
    extend Internal::ResultDecoding

    decodes(id: :count, time: :time, name: :optional_text, type: :text, message: :text, role: :optional_text,
            path: :optional_text)

    # Whether the event is of event_type, such as EventType::RELEASED.
    def type?(event_type)
      type == event_type
    end
  end

  # A page of the session's status: next_cursor passes as cursor to read the
  # next page of databases, nil on the last one. daemon_version is the
  # version of the session's daemon.
  Status = Data.define(:next_cursor, :session, :server, :daemon_version, :lease_id, :lease_expires, :watch,
                       :open_file_limit, :paused, :unreadable_paths, :databases) do
    extend Internal::ResultDecoding

    decodes(
      {
        next_cursor: :label, session: :text, server: :text, daemon_version: :text, lease_id: :text,
        lease_expires: :time, watch: :text, open_file_limit: :optional_count, paused: :optional_text,
        unreadable_paths: [:results, Event], databases: [:results, DatabaseStatus]
      },
      { daemon_version: "client_version" }
    )
  end

  # A continuous backup or failover rule. latency_seconds is the rule's own
  # backup latency in seconds, or nil when it uses the server's.
  BackupRule = Data.define(:id, :path, :exclude, :name, :prefix, :watch, :maximum_local_databases,
                           :offload_durability, :offload_rollback_journal, :failover, :latency_seconds) do
    extend Internal::ResultDecoding

    decodes(
      {
        id: :text, path: :text, exclude: :texts, name: :text, prefix: :text, watch: :text,
        maximum_local_databases: :count, offload_durability: :text, offload_rollback_journal: :flag,
        failover: :flag, latency_seconds: :seconds
      },
      { prefix: "name_prefix", latency_seconds: "latency_millis" }
    )
  end

  # A version the server restores. archived is when the server recorded the
  # primary bucket's object of it, nil while the bucket does not hold it.
  RestorableVersion = Data.define(:version, :state_digest, :time, :archived) do
    extend Internal::ResultDecoding

    decodes(version: :count, state_digest: :text, time: :time, archived: :time)
  end

  RestoreResult = Data.define(:name, :path, :version, :page_count, :page_size, :state_digest) do
    extend Internal::ResultDecoding

    decodes(name: :text, path: :text, version: :count, page_count: :count, page_size: :count, state_digest: :text)
  end

  # A revert: version is the new head, holding source_version's content.
  RevertResult = Data.define(:database, :source_version, :version, :state_digest) do
    extend Internal::ResultDecoding

    decodes(database: [:result, DatabaseStatus], source_version: :count, version: :count, state_digest: :text)
  end

  # An acquire: decision is an AcquireDecision.
  AcquireResult = Data.define(:database, :decision) do
    extend Internal::ResultDecoding

    decodes(database: [:result, DatabaseStatus], decision: :text)
  end

  # A release. offloaded is when it removed the local file, nil when it kept it.
  ReleaseResult = Data.define(:database, :checkpointed, :vacuumed, :offloaded) do
    extend Internal::ResultDecoding

    decodes(database: [:result, DatabaseStatus], checkpointed: :flag, vacuumed: :flag, offloaded: :time)
  end

  # Which machine writes a database. lease_remaining_seconds is how long its
  # lease still runs, negative once it ran out, and nil like
  # writer_machine_label when nobody holds the lock.
  Writer = Data.define(:name, :active, :this_machine, :writer_machine_label, :lock_acquired, :lease_expires,
                       :lease_remaining_seconds, :lapsed) do
    extend Internal::ResultDecoding

    decodes(
      {
        name: :text, active: :flag, this_machine: :flag, writer_machine_label: :label, lock_acquired: :time,
        lease_expires: :time, lease_remaining_seconds: :seconds, lapsed: :flag
      },
      { lease_remaining_seconds: "lease_remaining_millis" }
    )

    # Whether some machine holds the write lock and its lease still runs.
    def active?
      active
    end

    # Whether this machine's session holds the write lock.
    def this_machine?
      this_machine
    end

    # Whether the writer's lease ran out, so another machine may take over.
    def lapsed?
      lapsed
    end
  end

  # Whether this machine may take a write to the database name now. reason
  # is the ReadinessReason of the first check that failed, nil when ready;
  # lease_remaining_seconds is the lease left, once the round trip is
  # counted, or nil when no lock is held; error is the Error that kept the
  # daemon from answering, with reason unavailable, and nil otherwise.
  WriterReadiness = Data.define(:name, :ready, :reason, :lease_remaining_seconds, :error) do
    extend Internal::ResultDecoding

    decodes(
      { name: :text, ready: :flag, reason: :optional_text, lease_remaining_seconds: :seconds, error: :local },
      { lease_remaining_seconds: "lease_remaining_millis" }
    )

    def ready?
      ready
    end
  end

  StopBackupResult = Data.define(:lease_pending) do
    extend Internal::ResultDecoding

    decodes(lease_pending: :flag)
  end

  # What a failover start answered: role is a Role, with the database's
  # status and its writer.
  FailoverStatus = Data.define(:name, :path, :role, :database, :writer) do
    extend Internal::ResultDecoding

    decodes(name: :text, path: :text, role: :text, database: [:result, DatabaseStatus], writer: [:result, Writer])
  end

  # A prefix replica: write_protection is a WriteProtection.
  PrefixReplica = Data.define(:id, :prefix, :directory, :write_protection, :database_count) do
    extend Internal::ResultDecoding

    decodes(
      { id: :text, prefix: :text, directory: :text, write_protection: :text, database_count: :count },
      { prefix: "name_prefix" }
    )
  end

  # Every prefix replica and every replica on this machine.
  ReplicaList = Data.define(:prefixes, :replicas) do
    extend Internal::ResultDecoding

    decodes(prefixes: [:results, PrefixReplica], replicas: [:results, DatabaseStatus])
  end

  # A database a drain could not sync, wait for, or release; code is an ErrorCode.
  DrainFailure = Data.define(:name, :code, :message) do
    extend Internal::ResultDecoding

    decodes(name: :text, code: :text, message: :text)
  end

  # A drain: failures is empty only when it released every database it covers.
  ShutdownResult = Data.define(:released_count, :failures) do
    extend Internal::ResultDecoding

    decodes(released_count: :count, failures: [:results, DrainFailure])
  end

  # Counts of the session's databases by public state.
  StatusSummary = Data.define(:total, :pending_count, :syncing_count, :retrying_count, :synced_count,
                              :waiting_count, :offloading_count, :offloaded_count, :stopped_count,
                              :conflicted_count, :error_count) do
    extend Internal::ResultDecoding

    decodes(
      total: :count, pending_count: :count, syncing_count: :count, retrying_count: :count, synced_count: :count,
      waiting_count: :count, offloading_count: :count, offloaded_count: :count, stopped_count: :count,
      conflicted_count: :count, error_count: :count
    )
  end
end
