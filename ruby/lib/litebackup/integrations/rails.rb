# frozen_string_literal: true

require "pathname"
require "litebackup"
require "rails/railtie"
require_relative "lifecycle"
require_relative "sqlite_file"

module Litebackup
  module Integrations
    # Registers continuous backups of a Rails app's SQLite databases when the
    # app starts. Require it from config/application.rb, after Rails, and
    # name the databases to back up:
    #
    #   require "litebackup/integrations/rails"
    #
    #   config.litebackup.databases = { primary: {}, queue: { name: "app/queue.sqlite" } }
    #
    # Each name is a database of the environment's config/database.yml,
    # the Solid Queue, Cache, and Cable databases included; its options are
    # backups.start's: name, prefix, exclude, latency, offload_durability,
    # watch, maximum_local_databases, and offload_rollback_journal. The client takes
    # api_key, session, socket_path, and binary_path from config.litebackup
    # too. enabled is false in the test environment and in Rake tasks
    # (assets:precompile, db:migrate), and true otherwise: the server, the
    # console, and bin/jobs.
    #
    # Before the first migration, when a database file does not exist yet,
    # it is created empty, the database SQLite would create on first
    # connect, when its directory exists. Registration runs once each time
    # the app initializes: once in Puma's master when it preloads the app
    # before forking its workers, in each worker when it does not, and once
    # in bin/jobs. backups.start returns the saved rule when the same
    # settings were registered before, so every such start registers again
    # safely; changed settings raise rule_exists at startup.
    #
    # config.litebackup.acquire names databases to acquire at startup, in order,
    # as a Hash of name to path (or an Array of [name, path]); a relative
    # path resolves against Rails.root:
    #
    #   config.litebackup.acquire = { "app/production.sqlite" => "storage/production.sqlite3" }
    #
    # Each is acquired before Active Record initializes its databases, with a
    # lock timeout of five minutes, so a new instance waits out the lock of a
    # predecessor that stopped without a drain; a database neither the server
    # nor this machine has is created. A denied acquire fails the startup with
    # the daemon's Litebackup::Error.
    #
    # config.litebackup.drain_on_shutdown (false by default) drains the
    # session when the process that started the app exits: after Puma stopped
    # serving on SIGTERM, an at_exit hook disconnects Active Record and calls
    # session.shutdown. A drain that names failures is logged to Rails.logger
    # as unavailable, "drain incomplete: ...", and the process still exits. A
    # drain stops the session's daemon, which other processes may share, so
    # with Puma workers preload the app (preload_app!) so that only the master
    # drains, once its workers stopped. Without it the integration never
    # shuts the daemon down. acquire and the drain follow enabled, as
    # registration does.
    class Railtie < ::Rails::Railtie
      # A config.litebackup setting that cannot be registered; startup stops with it.
      class ConfigurationError < StandardError; end

      CLIENT_KEYS = %i[api_key session socket_path binary_path].freeze
      START_KEYS = %i[name prefix exclude latency offload_durability watch maximum_local_databases
                      offload_rollback_journal].freeze
      SETTING_KEYS = (%i[databases enabled acquire drain_on_shutdown] + CLIENT_KEYS).freeze

      config.litebackup = ActiveSupport::OrderedOptions.new
      config.litebackup.databases = {}
      config.litebackup.acquire = {}
      config.litebackup.drain_on_shutdown = false

      initializer "litebackup.acquire", before: "active_record.initialize_database" do |app|
        Railtie.start_lifecycle(app.config.litebackup, ::Rails.env, ::Rails.root)
      end

      config.after_initialize do |app|
        Railtie.register_backups(app.config.litebackup, ::Rails.env, ::Rails.root)
      end

      class << self
        # Whether startup registers backups: enabled when set, otherwise false in
        # the test environment and during Rake tasks.
        def enabled?(settings, environment)
          return settings[:enabled] == true unless settings[:enabled].nil?
          return false if environment == "test"

          !(defined?(::Rake.application) && ::Rake.application.top_level_tasks.any?)
        end

        # Starts the backup of each named database with a client that closes once they are saved.
        def register_backups(settings, environment, root)
          return unless enabled?(settings, environment)

          databases = settings[:databases] || {}
          return if databases.empty?

          check_keys(settings)
          registrations = databases.map do |database_name, options|
            [database_file(database_name.to_s, environment, root), start_options(database_name, options)]
          end
          check_not_acquired(registrations.map(&:first), acquire_pairs(settings, root))
          Litebackup::Client.open(**client_options(settings)) do |client|
            registrations.each do |path, options|
              client.backups.start(path, **options)
            rescue Litebackup::Error => e
              raise ConfigurationError, "registering the backup of #{path} failed: #{e.code}: #{e.message}"
            end
          end
        rescue Litebackup::Error => e
          raise ConfigurationError, "config.litebackup: #{e.code}: #{e.message}"
        end

        # Acquires config.litebackup.acquire and, with drain_on_shutdown,
        # drains at exit; the drain is set up first, so the databases a
        # failed startup acquired are drained too.
        def start_lifecycle(settings, environment, root)
          return unless enabled?(settings, environment)

          check_keys(settings)
          lifecycle = Lifecycle.new(acquire: acquire_pairs(settings, root),
                                    drain_on_shutdown: settings[:drain_on_shutdown] == true)
          options = client_options(settings)
          register_exit_drain(lifecycle, options) if lifecycle.drain_on_shutdown?
          return if lifecycle.acquire.empty?

          Litebackup::Client.open(**options) { |client| lifecycle.start(client) }
        end

        # config.litebackup.acquire as name and absolute path pairs; a relative path resolves against root.
        def acquire_pairs(settings, root)
          (settings[:acquire] || {}).map do |pair|
            unless pair.is_a?(Array) && pair.length == 2
              raise ConfigurationError, "config.litebackup.acquire takes name and path pairs, not #{pair.inspect}"
            end

            [pair[0].to_s, Pathname(root).join(pair[1]).cleanpath.to_s]
          end
        end

        # The daemon refuses a backup of an acquired file, so a database is in
        # databases or in acquire, never both.
        def check_not_acquired(backup_paths, acquire)
          acquire.each do |name, path|
            next unless backup_paths.include?(path)

            raise ConfigurationError, "config.litebackup: #{path} is in both databases and acquire (as #{name}); " \
                                      "an acquired database is not also backed up, so name it in one of them"
          end
        end

        # Drains when the process that started the app exits, as it does once
        # Puma finished its graceful shutdown on SIGTERM. Never traps a signal.
        def register_exit_drain(lifecycle, options)
          started_pid = Process.pid
          at_exit { drain(lifecycle, options) if Process.pid == started_pid } # vocabulary:allow Kernel#at_exit
        end

        # Closes Active Record's connections, then drains; at exit a failure
        # can only be reported, so it is logged.
        def drain(lifecycle, options)
          close_database_connections
          Litebackup::Client.open(**options) { |client| lifecycle.shutdown(client) }
        rescue StandardError => e
          report = e.is_a?(Litebackup::Error) ? e.detailed_message : "#{e.class}: #{e.message}"
          logger = ::Rails.logger
          logger.nil? ? warn("litebackup: #{report}") : logger.error("litebackup: #{report}")
        end

        # Disconnects every Active Record pool, unless Active Record was never loaded.
        def close_database_connections
          return unless defined?(::ActiveRecord) && !::ActiveRecord.autoload?(:Base)

          ::ActiveRecord::Base.connection_handler.clear_all_connections!(:all) # vocabulary:allow Active Record's API
        end

        def check_keys(settings)
          unknown = settings.keys.map(&:to_sym) - SETTING_KEYS
          return if unknown.empty?

          raise ConfigurationError, "config.litebackup has unknown keys: #{unknown.sort.join(", ")}"
        end

        def client_options(settings)
          CLIENT_KEYS.to_h { |key| [key, settings[key]] }.compact
        end

        def start_options(database_name, options)
          options = (options || {}).to_h.transform_keys(&:to_sym)
          extra = options.keys - START_KEYS
          unless extra.empty?
            raise ConfigurationError,
                  "config.litebackup.databases: #{database_name} has unknown keys: #{extra.sort.join(", ")}"
          end

          options
        end

        # The file a configured SQLite database opens, created empty when it
        # does not exist yet; refuses other adapters and in-memory and test databases.
        def database_file(database_name, environment, root)
          database_config = ::ActiveRecord::Base.configurations.configs_for(env_name: environment, name: database_name,
                                                                            include_hidden: true)
          if database_config.nil?
            raise ConfigurationError,
                  "config.litebackup.databases: #{database_name} is not a database of the #{environment} environment"
          end
          unless database_config.adapter == "sqlite3"
            raise ConfigurationError, "config.litebackup.databases: #{database_name} uses the " \
                                      "#{database_config.adapter} adapter; only SQLite files are backed up"
          end
          if environment == "test"
            raise ConfigurationError,
                  "config.litebackup.databases: #{database_name} is a test database, which is not backed up"
          end

          path = begin
            SQLiteFile.database_file(database_config.database.to_s, root.to_s)
          rescue Litebackup::Error => e
            raise ConfigurationError, "config.litebackup.databases: #{database_name}: #{e.message}"
          end
          create_empty_database(database_name, path)
          path
        end

        # Before the first migration there is no file yet. An empty file is
        # the empty database SQLite would create on first connect, and the
        # daemon backs it up from its first write.
        def create_empty_database(database_name, path)
          unless File.directory?(File.dirname(path))
            raise ConfigurationError,
                  "config.litebackup.databases: #{database_name}: the directory of #{path} does not exist"
          end

          File.open(path, File::CREAT | File::EXCL | File::WRONLY, 0o644, &:close)
        rescue Errno::EEXIST
          nil
        end
      end
    end
  end
end
