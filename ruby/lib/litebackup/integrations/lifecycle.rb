# frozen_string_literal: true

require "litebackup"

module Litebackup
  module Integrations
    # What a framework integration does at startup and at shutdown, apart from
    # the framework: the Rails Railtie drives it, and so can any other app.
    #
    #   lifecycle = Litebackup::Integrations::Lifecycle.new(
    #     acquire: { "app.sqlite" => "storage/app.sqlite3" }, drain_on_shutdown: true
    #   )
    #   lifecycle.start(client)     # before the app opens a database
    #   lifecycle.shutdown(client)  # after it stopped serving and closed them
    class Lifecycle
      # How long each startup acquire waits out a stopped predecessor's lock.
      ACQUIRE_LOCK_TIMEOUT = 300

      attr_reader :acquire

      # acquire holds name and path pairs, acquired in order: a Hash of name
      # to path, or an Array of [name, path]. A relative path resolves against
      # the working directory. drain_on_shutdown is false by default, as a
      # drain stops the session's daemon, which other processes may share.
      def initialize(acquire: nil, drain_on_shutdown: false)
        @acquire = (acquire || []).map do |pair|
          unless pair.is_a?(Array) && pair.length == 2
            raise Litebackup.invalid_argument("acquire takes name and path pairs, not #{pair.inspect}")
          end

          [pair[0].to_s, pair[1]]
        end.freeze
        @drain_on_shutdown = drain_on_shutdown == true
      end

      def drain_on_shutdown?
        @drain_on_shutdown
      end

      # Acquires each database in order, with the acquire defaults and a lock
      # timeout of ACQUIRE_LOCK_TIMEOUT: a database neither the server nor
      # this machine has is created. A denied acquire raises the daemon's
      # error; the databases acquired before it stay the session's for its drain.
      # A path a backup rule on this machine tracks answers without the lock
      # (decision matched): that raises invalid_argument and stops.
      def start(client)
        @acquire.each do |name, path|
          result = client.databases.acquire(name, path: path, lock_timeout: ACQUIRE_LOCK_TIMEOUT)
          next if result.database.acquired

          raise Litebackup.invalid_argument(
            "#{name} was not acquired (decision #{result.decision}): a backup rule on this machine tracks " \
            "#{result.database.path}, so stop its backup or leave it out of acquire"
          )
        end
        nil
      end

      # With drain_on_shutdown, drains the session: syncs every database it
      # holds, releases its lock, and stops the daemon. A drain that names
      # failures raises unavailable, "drain incomplete: <name>: <code>:
      # <message>; ...", as litebackup drain reports it. Call it once the app
      # closed its databases.
      def shutdown(client)
        return nil unless @drain_on_shutdown

        result = client.session.shutdown
        return result if result.failures.empty?

        failures = result.failures.map { |failure| "#{failure.name}: #{failure.code}: #{failure.message}" }
        raise Litebackup::Error.new(SpecErrorCodes::UNAVAILABLE, "drain incomplete: #{failures.join("; ")}")
      end
    end
  end
end
