# frozen_string_literal: true

module Litebackup
  module Internal
    # The waits the pool and the failover follower use; tests shorten them.
    module Timing
      class << self
        # How often a pool looks for idle databases.
        attr_accessor :pool_check_seconds
        # How long a database whose backup rule offloads (maximum_local_databases)
        # stays open unused before a pool closes it, so the rule offloads it. It
        # is well inside the client's 10-minute idle window.
        attr_accessor :offload_idle_close_seconds
        # How often a bucket durability wait asks whether the bucket has the version yet.
        attr_accessor :bucket_durability_poll_seconds
        # How long one failover long-poll waits. It is shorter than
        # confirmation_limit_seconds, so a daemon that answers confirms the
        # role in time.
        attr_accessor :failover_event_wait_seconds
        # The longest a failover keeps reporting a role the daemon has not
        # confirmed. 15 s is the default lease renewal interval and a
        # quarter of the default 60 s lease duration another machine waits out
        # before it takes over.
        attr_accessor :confirmation_limit_seconds
      end

      # Puts every wait back to its default.
      def self.reset
        self.pool_check_seconds = 15.0
        self.offload_idle_close_seconds = 120.0
        self.bucket_durability_poll_seconds = 1.0
        self.failover_event_wait_seconds = 10.0
        self.confirmation_limit_seconds = 15.0
      end
      reset
    end

    # What a client was created with, resolved once.
    class Settings
      attr_reader :environment, :api_key, :session, :socket_path, :binary_path, :launch

      def initialize(api_key:, session:, socket_path:, binary_path:, launch:, environment:)
        @environment = Launch.process_environment(environment)
        @api_key = api_key.nil? ? @environment[API_KEY_ENVIRONMENT] : api_key
        Credential.credential_type(@api_key)
        raise Internal.invalid_argument("socket_path needs a path") if socket_path == ""

        @explicit_socket = !socket_path.nil?
        @binary_path = binary_path
        @launch = launch
        if @explicit_socket
          @session = session
          @socket_path = Wire.path_text(socket_path)
        else
          @session, @socket_path = Paths.session_socket(session, @environment)
        end
      end

      def explicit_socket?
        @explicit_socket
      end

      def foreground_command(source, name:, prefix:, durability:, timeout:)
        if explicit_socket?
          raise Internal.invalid_argument(
            "foreground backup needs a named session and cannot target socket_path"
          )
        end

        binary = Binary.litebackup_binary(environment, binary_path)
        Foreground.backup_command(binary, source, session: session, name: name, prefix: prefix,
                                                  durability: durability, timeout: timeout)
      end

      def foreground_environment
        api_key.nil? ? environment : environment.merge(API_KEY_ENVIRONMENT => api_key)
      end

      # Never shows the credential or the environment.
      def inspect
        "#<#{self.class.name} session=#{session.inspect} socket_path=#{socket_path.inspect}>"
      end
    end

    # A client's link to its session's daemon: the transport, the connect
    # probe, and the followers and jobs close ends. The client and its groups
    # share one.
    class Connection
      # How often a connect with a deadline looks again for the connect lock.
      CONNECT_LOCK_POLL_SECONDS = 0.005

      attr_reader :settings, :transport, :daemon_version

      def initialize(settings)
        @settings = settings
        @transport = Transport.new(settings.socket_path)
        @owner_pid = Process.pid
        @connect_lock = Mutex.new
        @connected = false
        @closed = false
        @lock = Mutex.new
        @followers = []
        @jobs = []
        @daemon_version = ""
      end

      def closed?
        @closed
      end

      # Connects, starting the daemon when needed and launch allows it; fails
      # with daemon_unsupported for a daemon older than MINIMUM_DAEMON_VERSION.
      # deadline, a monotonic clock reading, bounds the whole connect, waiting
      # for another thread's connect included; without one it waits as long as
      # that takes. A launch is never bounded, so a call with a deadline
      # should not launch.
      def connect(deadline: nil, launch: true)
        ensure_open
        return if @connected

        lock_connect(deadline)
        begin
          return if @connected

          if launch && !settings.explicit_socket? && settings.launch && settings.session
            Launch.launch_daemon(settings.session, settings.socket_path, settings.environment,
                                 settings.api_key, settings.binary_path)
          end
          probe_deadline = deadline.nil? ? nil : [deadline - monotonic, 0.0].max
          send_call(Wire.connect_probe.with(answer_deadline_seconds: probe_deadline), probe: true)
          @connected = true
        ensure
          @connect_lock.unlock
        end
      end

      # Stops following failovers, ends running foreground backups, and closes
      # connections.
      def close
        followers, jobs = @lock.synchronize do
          @closed = true
          [@followers.dup, @jobs.dup]
        end
        # A forked child has neither the followers nor the jobs, and its copies
        # of the parent's connections are closed without ending the parent's calls.
        return @transport.close unless Process.pid == @owner_pid

        # Closing the transport first ends the calls that wait, the followers'
        # long-polls and any call a failover callback waits on included, so
        # stopping a follower never waits on a callback that waits on this client.
        @transport.close
        followers.each(&:stop_following)
        jobs.each(&:stop)
        followers.each(&:join)
        nil
      end

      # Raises closed after close, and invalid_argument in a forked child.
      def ensure_open
        raise Internal.closed_error if @closed
        return if Process.pid == @owner_pid

        raise Internal.invalid_argument(
          "this client was made in process #{@owner_pid} and cannot be used after a fork; " \
          "make a new client in this process"
        )
      end

      # Sends a call without connecting first. Every answer is checked before it
      # is decoded or reported as a success, so a daemon replaced by an older one
      # after connecting is refused; the request was already sent, so it may have
      # acted on it.
      def send_call(call, probe: false)
        answer = @transport.request(call.http_method, call.target, call.encoded_body, call.deadline_seconds)
        @daemon_version = answer.client_version
        Wire.check_daemon_version(@daemon_version, settings.session, sent: !probe)
        Wire.decode_answer(call, answer.status, answer.body, answer.request_id)
      end

      # Connects, then sends a call.
      def call(call)
        connect
        send_call(call)
      end

      def add_follower(follower)
        @lock.synchronize { @followers << follower }
      end

      def remove_follower(follower)
        @lock.synchronize { @followers.delete(follower) }
      end

      # Registers a running job so close stops it; false once the client closed.
      def add_job(job)
        @lock.synchronize do
          @jobs << job
          !@closed
        end
      end

      def remove_job(job)
        @lock.synchronize { @jobs.delete(job) }
      end

      def inspect
        "#<#{self.class.name} #{settings.inspect}>"
      end

      private

      # Takes the connect lock, waiting at most until deadline; Mutex has no
      # timed lock, so a deadline polls for it.
      def lock_connect(deadline)
        return @connect_lock.lock if deadline.nil?

        until @connect_lock.try_lock
          left = deadline - monotonic
          if left <= 0
            raise Internal.error(ErrorCode::TIMEOUT, "another call was still connecting to the daemon when " \
                                                     "the call's timeout ran out")
          end

          sleep([CONNECT_LOCK_POLL_SECONDS, left].min)
        end
      end

      def monotonic
        Process.clock_gettime(Process::CLOCK_MONOTONIC)
      end
    end
  end
end
