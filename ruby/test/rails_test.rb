# frozen_string_literal: true

require_relative "test_helper"

# Starts a minimal Rails 8 app with primary, queue, cache, and cable SQLite
# databases against the fake daemon. A Rails app initializes once per
# process, so each start runs in a forked child, which reports what starting
# raised and the database files it created.
class RailsIntegrationTest < Minitest::Test
  include WorkingDirectory

  DATABASE_YML = <<~YAML
    production:
      primary:
        adapter: sqlite3
        database: storage/production.sqlite3
      queue:
        adapter: sqlite3
        database: storage/production_queue.sqlite3
        migrations_paths: db/queue_migrate
      cache:
        adapter: sqlite3
        database: storage/production_cache.sqlite3
        migrations_paths: db/cache_migrate
      cable:
        adapter: sqlite3
        database: storage/production_cable.sqlite3
        migrations_paths: db/cable_migrate
      memory:
        adapter: sqlite3
        database: ":memory:"
      missing_directory:
        adapter: sqlite3
        database: nowhere/app.sqlite3
      postgres:
        adapter: postgresql
        database: app
    test:
      primary:
        adapter: sqlite3
        database: storage/test.sqlite3
  YAML

  def setup
    super
    FileUtils.mkdir_p(%w[config storage])
    File.write("config/database.yml", DATABASE_YML)
    @rules = []
    @starts = []
    @denied_acquires = []
    @drain_failures = []
    @daemon = ContractDaemon.new do |received|
      next acquire_answer(received.json) if received.path == "/v1/databases/acquire"
      if received.path == "/v1/sessions/shutdown"
        next json_answer({ "released_count" => 0, "failures" => @drain_failures })
      end
      next json_answer({}) unless received.path == "/v1/backup-rules/start"

      body = received.json
      @starts << body
      saved = @rules.find { |rule| rule["path"] == body["path"] }
      if saved && saved != body
        next json_answer({ "code" => "rule_exists", "message" => "#{body["path"]} has a rule with other settings",
                           "rule" => saved }, 409)
      end

      @rules << body unless saved
      json_answer(body.merge("id" => "rule-#{@rules.length}", "watch" => "inotify"))
    end
  end

  def teardown
    @daemon.close
    super
  end

  def acquire_answer(body)
    if @denied_acquires.include?(body["name"])
      return json_answer({ "code" => "lock_unavailable", "message" => "another machine holds #{body["name"]}" }, 423)
    end

    json_answer({ "database" => { "name" => body["name"], "path" => body["path"], "role" => "origin",
                                  "state" => "syncing", "acquired" => true }, "decision" => "created" })
  end

  # Starts the app in a child with these config.litebackup settings, in
  # environment, while rake_tasks run; returns what starting raised, or nil.
  # The child exits normally, running its at_exit hooks, and must succeed.
  def start_app(environment: "production", rake_tasks: [], **settings)
    reader, writer = IO.pipe
    pid = fork do
      reader.close
      writer.write(start_app_in_child(settings, environment, rake_tasks))
      writer.close
      exit(0)
    end
    writer.close
    report = reader.read
    _, status = Process.wait2(pid)
    assert_predicate(status, :success?)
    report.empty? ? nil : report
  end

  def start_app_in_child(settings, environment, rake_tasks)
    ENV["RAILS_ENV"] = environment
    require "rails"
    require "active_record/railtie"
    require "litebackup/integrations/rails"
    unless rake_tasks.empty?
      require "rake"
      Rake.application.instance_variable_set(:@top_level_tasks, rake_tasks)
    end
    root = @working_directory
    socket_path = @daemon.socket_path
    application = Class.new(Rails::Application) do
      config.root = root
      config.eager_load = false
      config.secret_key_base = "litebackup-test-#{"0" * 48}"
      config.logger = Logger.new(File.join(root, "log.txt"))
      config.active_support.deprecation = :silence
      config.litebackup.socket_path = socket_path
      settings.each { |key, value| config.litebackup[key] = value }
    end
    Object.const_set(:LitebackupTestApplication, application)
    initialized = []
    Rails::Initializable::Initializer.prepend(Module.new do
      define_method(:run) do |*args| # vocabulary:allow Rails::Initializable::Initializer#run
        initialized << name
        super(*args)
      end
    end)
    application.initialize!
    return "" if initialized.index("litebackup.acquire") < initialized.index("active_record.initialize_database")

    "litebackup.acquire runs after active_record.initialize_database"
  rescue Exception => e # rubocop:disable Lint/RescueException
    "#{e.class}: #{e.message}"
  end

  def test_starting_registers_named_databases_and_registers_them_again_on_the_next_start
    databases = { primary: {}, queue: { name: "app/queue.sqlite" }, cache: {}, "cable" => {} }
    assert_nil(start_app(databases: databases))
    assert_equal(%w[production production_queue production_cache production_cable].map do |file|
      File.join(@working_directory, "storage", "#{file}.sqlite3")
    end, @starts.map { |body| body["path"] })
    assert_equal("app/queue.sqlite", @starts[1]["name"])
    @starts.each { |body| assert_equal(0, File.size(body["path"])) }
    # A Puma worker or the job runner registering the same settings again is safe.
    assert_nil(start_app(databases: databases))
    assert_equal(8, @starts.length)
  end

  def test_starting_with_changed_settings_raises_rule_exists
    assert_nil(start_app(databases: { primary: {} }))
    report = start_app(databases: { primary: { offload_durability: "bucket" } })
    assert_match(/ConfigurationError: registering the backup of .*production\.sqlite3 failed: rule_exists/, report)
  end

  def test_nothing_is_registered_without_named_databases
    assert_nil(start_app)
    assert_empty(@daemon.requests)
  end

  def test_starting_with_names_and_settings_rails_does_not_know_raises
    assert_match(/unknown is not a database of the production environment/, start_app(databases: { unknown: {} }))
    assert_match(/postgres uses the postgresql adapter/, start_app(databases: { postgres: {} }))
    assert_match(/memory: an in-memory or temporary database/, start_app(databases: { memory: {} }))
    assert_match(/the directory of .*nowhere.* does not exist/, start_app(databases: { missing_directory: {} }))
    assert_match(/primary has unknown keys: path/, start_app(databases: { primary: { path: "x" } }))
    assert_match(/config.litebackup has unknown keys: retention/, start_app(databases: { primary: {} }, retention: 1))
    assert_empty(@daemon.requests)
  end

  def test_startup_is_disabled_in_tests_and_rake_tasks_unless_enabled
    assert_nil(start_app(databases: { primary: {} }, environment: "test"))
    assert_nil(start_app(databases: { primary: {} }, rake_tasks: ["assets:precompile"]))
    assert_nil(start_app(databases: { primary: {} }, enabled: false))
    assert_empty(@daemon.requests)
    assert_match(/primary is a test database/,
                 start_app(databases: { primary: {} }, enabled: true, environment: "test"))
    assert_nil(start_app(databases: { primary: {} }, enabled: true, rake_tasks: ["db:migrate"]))
    assert_equal(1, @starts.length)
  end

  def paths_and_names(requests)
    requests.map { |received| [received.path, received.json&.fetch("name", nil)] }
  end

  def test_starting_acquires_in_order_and_drains_on_exit
    acquire = { "app.sqlite" => "storage/app.sqlite3", "jobs.sqlite" => Pathname("storage/jobs.sqlite3") }
    assert_nil(start_app(databases: { primary: {} }, acquire: acquire, drain_on_shutdown: true))
    assert_equal([["/v1/databases/acquire", "app.sqlite"], ["/v1/databases/acquire", "jobs.sqlite"],
                  ["/v1/backup-rules/start", nil], ["/v1/sessions/shutdown", nil]], paths_and_names(@daemon.requests))
    acquires = @daemon.requests.first(2).map(&:json)
    assert_equal(%w[app.sqlite3 jobs.sqlite3].map { |file| File.join(@working_directory, "storage", file) },
                 acquires.map { |body| body["path"] })
    acquires.each { |body| assert_equal(300_000, body["lock_timeout_millis"]) }
    assert_equal({}, @daemon.requests.last.json || {})
  end

  def test_without_drain_on_shutdown_nothing_is_sent_on_exit
    assert_nil(start_app(acquire: [["app.sqlite", "storage/production.sqlite3"]]))
    assert_equal([["/v1/databases/acquire", "app.sqlite"]], paths_and_names(@daemon.requests))
  end

  def test_a_denied_acquire_fails_the_startup_and_the_drain_still_happens
    @denied_acquires << "jobs.sqlite"
    report = start_app(acquire: { "app.sqlite" => "storage/a.sqlite3", "jobs.sqlite" => "storage/b.sqlite3" },
                       drain_on_shutdown: true)
    assert_equal("Litebackup::Error: another machine holds jobs.sqlite", report)
    assert_equal([["/v1/databases/acquire", "app.sqlite"], ["/v1/databases/acquire", "jobs.sqlite"],
                  ["/v1/sessions/shutdown", nil]], paths_and_names(@daemon.requests))
  end

  def test_an_incomplete_drain_is_logged_and_the_app_still_exits
    @drain_failures << { "name" => "app.sqlite", "code" => "unavailable", "message" => "the server did not answer" }
    assert_nil(start_app(drain_on_shutdown: true))
    assert_equal([["/v1/sessions/shutdown", nil]], paths_and_names(@daemon.requests))
    assert_includes(File.read(File.join(@working_directory, "log.txt")),
                    "litebackup: unavailable: drain incomplete: app.sqlite: unavailable: the server did not answer")
  end

  def test_a_database_both_backed_up_and_acquired_raises_before_registering
    report = start_app(databases: { primary: {} }, acquire: { "app.sqlite" => "storage/../storage/production.sqlite3" })
    assert_match(/production\.sqlite3 is in both databases and acquire \(as app\.sqlite\)/, report)
    assert_equal([["/v1/databases/acquire", "app.sqlite"]], paths_and_names(@daemon.requests))
  end

  def test_acquire_and_drain_follow_enabled
    assert_nil(start_app(acquire: { "app.sqlite" => "storage/a.sqlite3" }, drain_on_shutdown: true,
                         environment: "test"))
    assert_empty(@daemon.requests)
  end
end
