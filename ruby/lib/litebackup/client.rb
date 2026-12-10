# frozen_string_literal: true

module Litebackup
  # Talks to the Litebackup daemon of one session over its unix socket,
  # starting it like the CLI does. It connects on first use. Pass a block to
  # Client.open, or call close, which never shuts the daemon down:
  #
  #   Litebackup::Client.open do |litebackup|
  #     litebackup.backups.start("/var/lib/app/main.sqlite")
  #   end
  #
  # A client is safe to share between threads. One made before a fork is
  # refused in the child with invalid_argument; make a new one there, as
  # Puma's workers do once they start.
  class Client
    attr_reader :backups, :databases, :failovers, :replicas, :events, :session

    # api_key: the credential the daemon uses when it starts: an API key, or a
    #   join token it exchanges once for a key of this machine, then @ and the
    #   server's address; LITEBACKUP_API_KEY by default, and "" for none. The
    #   daemon keeps the key it saved unless this holds a different credential,
    #   which the launch refuses with drain_required while the client has write
    #   locks; a daemon already running keeps its key until it restarts.
    #   Foreground backups use it too.
    # session: the session name; LITEBACKUP_SESSION, then "default".
    # socket_path: connect to this socket and never start a daemon.
    # binary_path: the litebackup binary that starts the daemon; LITEBACKUP_PATH
    #   by default, then the binary the platform gem carries, then litebackup
    #   on PATH, then ~/.local/bin/litebackup.
    # launch: start the session daemon when it is not running.
    # environment: the environment for resolving paths and starting the daemon; ENV by default.
    def initialize(api_key: nil, session: nil, socket_path: nil, binary_path: nil, launch: true, environment: nil)
      settings = Internal::Settings.new(api_key: api_key, session: session, socket_path: socket_path,
                                        binary_path: binary_path, launch: launch, environment: environment)
      @connection = Internal::Connection.new(settings)
      @backups = Backups.new(@connection)
      @databases = Databases.new(@connection, self)
      @failovers = Failovers.new(@connection, self)
      @replicas = Replicas.new(@connection)
      @events = Events.new(@connection)
      @session = Session.new(@connection)
    end

    # A client for the block, closed when the block ends; without a block, the client.
    def self.open(**, &block)
      client = new(**)
      return client if block.nil?

      begin
        block.call(client)
      ensure
        client.close
      end
    end

    # The version of the daemon the client last heard from, "" before it connects.
    def daemon_version
      @connection.daemon_version
    end

    def socket_path
      @connection.settings.socket_path
    end

    # The session name, or nil for a client of an explicit socket path.
    def session_name
      @connection.settings.session
    end

    def closed?
      @connection.closed?
    end

    # Connects, starting the daemon when needed; fails with daemon_unsupported
    # for a daemon older than MINIMUM_DAEMON_VERSION. Every call connects
    # first, so this only reports a problem early.
    def connect
      @connection.connect
      nil
    end

    # Stops following failovers, ends running foreground backups, and closes
    # connections. The daemon keeps running, and so do its failovers and
    # acquired databases.
    def close
      @connection.close
      nil
    end

    def inspect
      "#<#{self.class.name} socket_path=#{socket_path.inspect}>"
    end
  end

  # Continuous backup rules and one-shot backup jobs; Client#backups.
  class Backups
    def initialize(connection)
      @connection = connection
    end

    # Saves a continuous backup rule for a file, directory, or glob; returns
    # the BackupRule once the daemon saved it. Starting the same path again
    # with the same settings returns the saved rule, so call it on every
    # start. Different settings for a saved path raise rule_exists with the
    # saved rule as the error's rule.
    #
    # latency is how long a change may wait before the daemon sends it to the
    # server, in seconds, up to a day; the daemon sends at most one version
    # per database per latency period. nil or 0 uses the server's backup
    # latency. watch is a WatchMethod, and offload_durability server or bucket.
    def start(source, name: nil, prefix: nil, exclude: nil, latency: nil, offload_durability: Durability::SERVER,
              watch: nil, maximum_local_databases: nil, offload_rollback_journal: false)
      @connection.call(Internal::Wire.start_backup(
                         source, name: name, prefix: prefix, exclude: exclude, latency: latency,
                                 offload_durability: offload_durability, watch: watch,
                                 maximum_local_databases: maximum_local_databases,
                                 offload_rollback_journal: offload_rollback_journal
                       ))
    end

    # Runs one foreground backup job and returns once it exits, after the
    # chosen destination acknowledged it. With a timeout, a job still running
    # 30 seconds after it ran out is killed and raises timeout. close ends a
    # running job, which then raises closed.
    def once(source, name: nil, prefix: nil, timeout: nil, durability: Durability::SERVER)
      @connection.ensure_open
      settings = @connection.settings
      command = settings.foreground_command(source, name: name, prefix: prefix, durability: durability,
                                                    timeout: timeout)
      deadline = Internal::Foreground.job_deadline(timeout)
      job = Internal::Foreground.start_job(command, settings.foreground_environment)
      begin
        job.stop unless @connection.add_job(job)
        begin
          stderr, timed_out = job.await(deadline)
        rescue Exception # rubocop:disable Lint/RescueException
          # An interrupt, such as Ctrl-C or Timeout, never leaves the job running.
          job.signal(:KILL)
          job.await(nil)
          raise
        end
      ensure
        @connection.remove_job(job)
      end
      raise Internal::Foreground.timed_out_backup if timed_out

      status = job.exit_status
      return nil if status.success?
      raise Internal.closed_error if @connection.closed?

      raise Internal::Foreground.backup_failure(stderr, status.exitstatus || status.termsig)
    end

    # Stops the single-file backup with this exact remote name on this machine.
    def stop(name)
      @connection.call(Internal::Wire.stop_backup(name))
    end

    # Stops a whole rule, including future matches.
    def stop_rule(rule_id)
      @connection.call(Internal::Wire.stop_rule(rule_id))
    end

    # One page of the rules on this machine; pass its next_cursor as cursor to continue.
    def page(cursor: nil, limit: 100)
      @connection.call(Internal::Wire.rules_page(cursor: cursor, limit: limit))
    end

    # Every rule on this machine, a page at a time: an Enumerator of
    # BackupRule without a block.
    def list(&block)
      return to_enum(:list) if block.nil?

      cursor = nil
      loop do
        listing = page(cursor: cursor, limit: Internal::Wire::LIST_PAGE_LIMIT)
        listing.items.each(&block)
        cursor = Internal::Wire.following_cursor(listing.next_cursor, cursor)
        return nil if cursor.nil?
      end
    end
  end

  # Databases on this machine and on the server; Client#databases.
  class Databases
    def initialize(connection, client)
      @connection = connection
      @client = client
    end

    def get(name)
      @connection.call(Internal::Wire.database(name))
    end

    # One page in name order; pass its next_cursor as cursor to continue.
    def page(cursor: nil, limit: 100)
      @connection.call(Internal::Wire.databases_page(cursor: cursor, limit: limit))
    end

    # Every database on this machine, a page at a time: an Enumerator of
    # DatabaseStatus without a block.
    def list(&block)
      return to_enum(:list) if block.nil?

      cursor = nil
      loop do
        listing = page(cursor: cursor)
        listing.items.each(&block)
        cursor = Internal::Wire.following_cursor(listing.next_cursor, cursor)
        return nil if cursor.nil?
      end
    end

    # One page of the versions the server restores, oldest first; pass its
    # next_cursor as cursor to continue.
    def versions_page(name, cursor: nil, limit: nil)
      @connection.call(Internal::Wire.versions_page(name, cursor: cursor, limit: limit))
    end

    # The versions the server restores, oldest first, from cursor, a
    # versions page's next_cursor, or from the first; at most limit in all
    # when set, a whole number. An Enumerator of RestorableVersion without a
    # block.
    def versions(name, cursor: nil, limit: nil, &block)
      unless limit.nil? || (limit.is_a?(Integer) && !limit.negative?)
        raise Internal.invalid_argument("the versions limit must be a whole number, not negative")
      end
      return to_enum(:versions, name, cursor: cursor, limit: limit) if block.nil?
      return nil if limit == 0

      listed = 0
      loop do
        page_limit = limit.nil? ? nil : [limit - listed, Internal::Wire::LIST_PAGE_LIMIT].min
        listing = versions_page(name, cursor: cursor, limit: page_limit)
        listing.items.each do |version|
          block.call(version)
          listed += 1
          return nil if !limit.nil? && listed >= limit
        end
        cursor = Internal::Wire.following_cursor(listing.next_cursor, cursor)
        return nil if cursor.nil? || listing.items.empty?
      end
    end

    # Writes a version to a new file at path and checks it. An existing file
    # is never overwritten (file_exists). The file gets 0666 less umask, this
    # process's umask when nil.
    def restore(name, path, version: nil, time: nil, umask: nil)
      @connection.call(Internal::Wire.restore(name, path, version: version, time: time, umask: umask))
    end

    # Rolls a database back under its own name: a past version's content
    # becomes a new head, one past the current head. Pass version or time, one
    # of them; every later version stays restorable. The database must be one
    # this machine acquired or backs up, and its file closed (still_open
    # otherwise); a replica or a failover standby is refused
    # (invalid_argument), and a file holding writes the server lacks is
    # refused with conflict and left untouched.
    def revert(name, version: nil, time: nil)
      @connection.call(Internal::Wire.revert(name, version: version, time: time))
    end

    # Backs a database up now, whatever its backup latency, and returns its
    # DatabaseStatus once the server acknowledged a capture taken after the
    # call. With durability bucket it then reads the status until the bucket
    # holds that version too. timeout bounds the whole wait, each status read
    # getting only the time left; past it the call raises timeout, and the
    # version may still arrive.
    def sync(name, durability: Durability::SERVER, timeout: nil)
      Internal::Wire.check_durability(durability, "a sync's durability")
      timeout_seconds = Internal::Wire.seconds(timeout, "the sync timeout")
      deadline = timeout_seconds.nil? ? nil : monotonic + timeout_seconds
      status = @connection.call(Internal::Wire.sync(name).with(answer_deadline_seconds: timeout_seconds))
      return status unless durability == Durability::BUCKET

      target = status.synced_server.version
      until status.synced_bucket.version >= target
        poll = Internal::Timing.bucket_durability_poll_seconds
        poll = [poll, time_left(deadline, name, target)].min unless deadline.nil?
        sleep(poll)
        read = Internal::Wire.database(name)
        read = read.with(answer_deadline_seconds: time_left(deadline, name, target)) unless deadline.nil?
        status = @connection.call(read)
      end
      status
    end

    # Removes the local file of a released database once the server has its
    # last version, or the bucket with durability bucket.
    def offload(name, durability: nil)
      @connection.call(Internal::Wire.offload(name, durability: durability))
    end

    def writer(name)
      @connection.call(Internal::Wire.writer(name))
    end

    # Whether this machine may take a write to the database now, as the
    # daemon decides it: a WriterReadiness. The round trip counts against the
    # lease, and minimum_lease seconds or less left is lease_short; nil or 0
    # is the daemon's default of 5 seconds. timeout bounds the whole call,
    # connecting included; nil or 0 is half a second. It never starts the
    # daemon. It raises only invalid_argument (a negative minimum_lease or
    # timeout), not_found (a name this machine does not track), and closed;
    # every other failure, such as a daemon that is not running or does not
    # answer in time, is not ready with reason unavailable and the error
    # attached.
    def writer_ready(name, minimum_lease: nil, timeout: nil)
      settings = Internal::Readiness::Settings.build(minimum_lease: minimum_lease, timeout: timeout)
      Internal::Readiness.ask(@connection, name, settings)
    end

    # Whether this machine may take a write to the database now: writer_ready(...).ready.
    def writer_ready?(name, minimum_lease: nil, timeout: nil)
      writer_ready(name, minimum_lease: minimum_lease, timeout: timeout).ready
    end

    # Locks the database for this machine and makes the local file the
    # server's head; an AcquireResult. A pool's lease also opens, keeps, and
    # releases it. A local file that diverged from the head is refused with
    # conflict and left untouched; discard_local replaces it with the
    # head instead. While another machine has the write lock, the daemon asks
    # again for up to lock_timeout seconds; without it the acquire fails at
    # once with lock_unavailable. A database neither the server nor this
    # machine has is created, an empty file at path; require_existing refuses
    # it with not_found instead.
    def acquire(name, path: nil, require_existing: false, discard_local: false, offload_on_release: false,
                offload_durability: Durability::SERVER, maintenance: false, timeout: nil, umask: nil,
                lock_timeout: nil, machine_label: nil)
      @connection.call(Internal::Wire.acquire(
                         name, path: path, require_existing: require_existing, discard_local: discard_local,
                               offload_on_release: offload_on_release, offload_durability: offload_durability,
                               maintenance: maintenance, timeout: timeout, umask: umask,
                               lock_timeout: lock_timeout, machine_label: machine_label
                       ))
    end

    # acquire, returning nil instead of raising lock_unavailable while
    # another machine holds the write lock. Every other error raises.
    def try_acquire(name, **)
      acquire(name, **)
    rescue Error => e
      raise unless e.code?(ErrorCode::LOCK_UNAVAILABLE)

      nil
    end

    # Syncs a final time and releases the write lock. Close every connection
    # first, or it fails with still_open.
    def release(name, durability: nil, offload: false, timeout: nil)
      @connection.call(Internal::Wire.release(name, durability: durability, offload: offload, timeout: timeout))
    end

    # A Pool that keeps databases open for calls, opened and closed with
    # adapter. With a block, the pool is closed when the block ends:
    #
    #   litebackup.databases.pool(Litebackup::Integrations::SQLite3.adapter) do |pool|
    #     pool.lease("agents/42.sqlite", path: path) do |db|
    #       db.execute("INSERT INTO steps (body) VALUES (?)", [step])
    #     end
    #   end
    #
    # See Pool for idle_close, idle_release, cleanup_timeout, machine_label,
    # and on_release_error.
    def pool(adapter, idle_close: nil, idle_release: nil, cleanup_timeout: nil, machine_label: nil,
             on_release_error: nil, &block)
      pool = Pool.new(@client, adapter, idle_close: idle_close, idle_release: idle_release,
                                        cleanup_timeout: cleanup_timeout, machine_label: machine_label,
                                        on_release_error: on_release_error)
      return pool if block.nil?

      begin
        block.call(pool)
      ensure
        pool.close
      end
    end

    private

    def monotonic
      Process.clock_gettime(Process::CLOCK_MONOTONIC)
    end

    # The seconds left before a bucket sync's deadline; raises timeout when none are left.
    def time_left(deadline, name, version)
      left = deadline - monotonic
      return left if left.positive?

      raise Internal.error(ErrorCode::TIMEOUT, "the bucket did not hold version #{version} of #{name} within the " \
                                               "sync's timeout; the server has it, and the bucket may still get it")
    end
  end

  # Live readonly replicas on this machine; Client#replicas.
  class Replicas
    def initialize(connection)
      @connection = connection
    end

    # Keeps a live readonly replica and returns its DatabaseStatus once its
    # first version is local. write_protection is a WriteProtection.
    def start(name, path = nil, write_protection: nil, timeout: nil)
      @connection.call(Internal::Wire.start_replica(name, path, write_protection: write_protection, timeout: timeout))
    end

    # Replicates current and future databases under a prefix into a
    # directory; downloads go on in the background. A PrefixReplica.
    def start_prefix(prefix, directory, write_protection: nil)
      @connection.call(Internal::Wire.start_prefix_replica(prefix, directory, write_protection: write_protection))
    end

    # The prefix replicas and every replica on this machine, reading every page.
    def list
      prefixes = []
      replicas = []
      cursor = nil
      loop do
        listing = @connection.call(Internal::Wire.replicas_page(cursor: cursor))
        prefixes.concat(listing.prefixes)
        replicas.concat(listing.replicas)
        cursor = Internal::Wire.following_cursor(listing.next_cursor, cursor)
        return ReplicaList.new(prefixes: prefixes, replicas: replicas) if cursor.nil?
      end
    end

    def stop(name)
      @connection.call(Internal::Wire.stop_replica(name))
    end

    def stop_prefix(prefix, directory)
      @connection.call(Internal::Wire.stop_prefix_replica(prefix, directory))
    end
  end

  # The daemon's event log; Client#events.
  class Events
    def initialize(connection)
      @connection = connection
    end

    # One page of events after an event ID (after), or after a page's
    # next_cursor (cursor), not both, an after of 0 included: a Page of
    # Event. An empty cursor is no cursor. wait is how long the daemon may
    # wait for an event, in seconds. The next cursor is always set, even on
    # a page without events: the position the page read up to, so the page
    # from after: -1 reads on from the end of the log as it was then.
    def page(after: nil, cursor: nil, limit: nil, wait: nil)
      if !after.nil? && Internal::Wire.supplied?(cursor)
        raise Internal.invalid_argument("events.page takes after or cursor, not both")
      end

      listing = @connection.call(Internal::Wire.events_page(after_event_id: after || 0, cursor: cursor, wait: wait,
                                                            limit: limit))
      Page.new(items: listing.events, next_cursor: listing.next_event_id.to_s)
    end

    # Yields events, oldest first, by long-polling until the caller stops:
    # an Enumerator of Event without a block. after is an event ID, or -1
    # for new events only. types (EventType values) and name keep only the
    # events of those types and that database; the cursor still moves past
    # the others; an empty types is invalid_argument, and nil follows every
    # type. A failed long-poll is retried with backoff from the same cursor,
    # and on_error hears each failure; sdk_unsupported, daemon_unsupported,
    # closed, cancelled, invalid_argument, and cursor_expired (the cursor is
    # older than the oldest event kept; choose a new one) end the watch by
    # raising.
    def watch(after: 0, types: nil, name: nil, wait: nil, on_error: nil, &block)
      wanted_types = types.nil? ? nil : Array(types)
      unless wanted_types.nil? || wanted_types.all?(String)
        raise Internal.invalid_argument("types must be EventType values, strings")
      end
      if !wanted_types.nil? && wanted_types.empty?
        raise Internal.invalid_argument("types needs at least one event type, or nil for every type")
      end
      return to_enum(:watch, after: after, types: types, name: name, wait: wait, on_error: on_error) if block.nil?

      wait_seconds = Internal::Wire.seconds(wait, "the event wait") || Internal::Wire::EVENT_WAIT_SECONDS
      delay = Internal::Wire::FIRST_RETRY_SECONDS
      loop do
        begin
          listing = @connection.call(Internal::Wire.events_page(after_event_id: after, wait: wait_seconds))
        rescue Error => e
          raise if Internal::Wire.terminal_watch_error?(e)

          on_error&.call(e)
          sleep(delay)
          delay = [delay * 2, Internal::Wire::MAXIMUM_RETRY_SECONDS].min
          next
        end
        delay = Internal::Wire::FIRST_RETRY_SECONDS
        listing.events.each do |event|
          after = [after, event.id].max
          next unless wanted_types.nil? || wanted_types.include?(event.type)
          next unless name.nil? || event.name == name

          block.call(event)
        end
        after = [after, listing.next_event_id].max
      end
    end
  end

  # The session and its daemon; Client#session.
  class Session
    def initialize(connection)
      @connection = connection
    end

    # Counts of all tracked databases by public state.
    def summary
      @connection.call(Internal::Wire.summary)
    end

    # The session's Status with its first page of databases, or the page
    # after cursor, a page's next_cursor.
    def status(cursor: nil, limit: 100)
      @connection.call(Internal::Wire.status(cursor: cursor, limit: limit))
    end

    # Final-syncs every database, releases every write lock, and stops the
    # daemon. A backup another machine writes has no lock and stays waiting.
    # Each database it could not sync or release is in failures, with its code,
    # and keeps any write lock it has; the session and the daemon then stay.
    # An empty failures is the only complete shutdown. durability is a
    # Durability, none included. close never does this.
    def shutdown(durability: nil, timeout: nil)
      @connection.call(Internal::Wire.shutdown(durability: durability, timeout: timeout))
    end
  end

  # Databases run on several identical machines; Client#failovers.
  class Failovers
    def initialize(connection, client)
      @connection = connection
      @client = client
    end

    # Runs the database at path, the same on every machine; returns its
    # Failover once this machine is the origin or has a replica. See Failover
    # for the callbacks: on_role_change hears the Role the start answered,
    # then every change; on_denied hears the daemon's message when it refused
    # this machine's file; on_error hears each failed read and each failure
    # another callback raised, which never stops following. A file at the
    # path that differs from the server head, and is not a clean copy of the
    # version this machine last synced, is refused with conflict and left
    # untouched; discard_local replaces it with the head.
    def start(path, name: nil, timeout: nil, discard_local: false, on_role_change: nil, on_denied: nil,
              on_error: nil)
      call = Internal::Wire.start_failover(path, name: name, timeout: timeout, discard_local: discard_local)
      log_end = @connection.call(Internal::Wire.events_page(after_event_id: -1))
      started = @connection.call(call)
      @connection.ensure_open
      follower = Internal::FailoverFollower.new(@connection, started, log_end.next_event_id,
                                                on_role_change: on_role_change, on_denied: on_denied,
                                                on_error: on_error)
      @connection.add_follower(follower)
      follower.start
      Failover.new(@client, follower)
    end
  end
end
