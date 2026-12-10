# frozen_string_literal: true

require_relative "test_helper"
require "pathname"

# Runs the language-neutral fixtures in testdata/contract, which the Go,
# TypeScript, and Python SDKs run too. The lifecycle fixtures that cancel run
# only against async clients, and Ruby has none, as Python's sync client has none.
module ContractFixtures
  module_function

  def names(fixture_directory)
    Dir[File.join(CONTRACT_ROOT, fixture_directory, "*.json")].map { |path| File.basename(path, ".json") }.sort
  end

  # This process's umask, read by setting it and putting it back, apart from how the SDK reads it.
  def fixture_umask
    previous = File.umask(0)
    File.umask(previous)
    previous
  end

  def read(fixture_directory, name, cwd = "/")
    text = File.read(File.join(CONTRACT_ROOT, fixture_directory, "#{name}.json"))
    substituted = text.gsub("{cwd}", JSON.generate(cwd)[1...-1]).gsub('"{umask}"', fixture_umask.to_s)
    JSON.parse(substituted)
  end

  # A fixture duration such as 1500ms or -1s, in seconds.
  def duration(text)
    return nil if text.nil?

    match = /\A(-?\d+(?:\.\d+)?)(ms|s|m|h)\z/.match(text)
    raise "bad duration #{text}" if match.nil?

    match[1].to_f * { "ms" => 0.001, "s" => 1, "m" => 60, "h" => 3600 }.fetch(match[2])
  end

  # {"$path": ...} becomes a relative Pathname, which resolves against the working directory.
  def path_argument(value)
    value.is_a?(Hash) && value.key?("$path") ? Pathname.new(value["$path"]) : value
  end

  # The group, method, and arguments of a fixture operation in the Ruby API.
  def operation_call(operation, args)
    keywords = {}
    pass_keywords = lambda do |*field_names, convert: ->(value) { value }|
      field_names.each { |field| keywords[field.to_sym] = convert.call(args[field]) if args.key?(field) }
    end
    group, method_name = operation.split(".", 2)
    positional = []
    time = ->(text) { Time.iso8601(text) }
    case operation
    when "session.summary"
      # No arguments.
    when "session.status", "databases.page"
      pass_keywords.call("cursor", "limit")
    when "session.shutdown"
      pass_keywords.call("durability")
      pass_keywords.call("timeout", convert: method(:duration))
    when "databases.get", "databases.sync", "databases.writer", "backups.stop", "replicas.stop"
      positional = [args["name"]]
    when "databases.offload"
      positional = [args["name"]]
      pass_keywords.call("durability")
    when "databases.restore"
      positional = [args["name"], path_argument(args["path"])]
      pass_keywords.call("version", "umask")
      pass_keywords.call("time", convert: time)
    when "databases.revert"
      positional = [args["name"]]
      pass_keywords.call("version")
      pass_keywords.call("time", convert: time)
    when "databases.acquire"
      positional = [args["name"]]
      pass_keywords.call("path", convert: method(:path_argument))
      pass_keywords.call("maintenance", "offload_on_release", "offload_durability", "machine_label", "discard_local",
                         "require_existing", "umask")
      pass_keywords.call("timeout", "lock_timeout", convert: method(:duration))
    when "databases.writer_ready"
      positional = [args["name"]]
      pass_keywords.call("minimum_lease", "timeout", convert: method(:duration))
    when "databases.release"
      positional = [args["name"]]
      pass_keywords.call("durability", "offload")
      pass_keywords.call("timeout", convert: method(:duration))
    when "backups.start"
      positional = [path_argument(args["source"])]
      pass_keywords.call("name", "prefix", "exclude", "watch", "maximum_local_databases",
                         "offload_durability", "offload_rollback_journal")
      pass_keywords.call("latency", convert: method(:duration))
    when "backups.stop_rule"
      positional = [args["id"]]
    when "replicas.start"
      positional = [args["name"], path_argument(args["path"])]
      pass_keywords.call("write_protection")
      pass_keywords.call("timeout", convert: method(:duration))
    when "replicas.start_prefix", "replicas.stop_prefix"
      positional = [args["prefix"], args["directory"]]
      pass_keywords.call("write_protection")
    when "events.page"
      pass_keywords.call("after", "cursor", "limit")
      pass_keywords.call("wait", convert: method(:duration))
    when "replicas.list"
      nil
    when "backups.list"
      return [group, "list", [], {}, :to_a]
    when "databases.versions"
      positional = [args["name"]]
      pass_keywords.call("cursor", "limit")
      return [group, method_name, positional, keywords, :to_a]
    else
      raise "no Ruby mapping for #{operation}"
    end
    [group, method_name, positional, keywords, nil]
  end

  # Calls a fixture operation; an iterator is read to its end.
  def invoke(client, operation, args)
    group, method_name, positional, keywords, reading = operation_call(operation, args)
    answer = client.public_send(group).public_send(method_name, *positional, **keywords)
    reading.nil? ? answer : answer.public_send(reading)
  end
end

# Starts fake daemons for a test and checks, as they close, that every call
# sent this SDK's version header.
module ContractDaemons
  def setup
    super
    @daemons = []
  end

  def teardown
    @daemons.each do |daemon|
      assert_empty(daemon.sdk_versions.uniq - ["ruby/#{Litebackup::VERSION}"])
      daemon.close
    end
    super
  end

  def start_daemon(client_version: "2.0.0", &reply)
    daemon = ContractDaemon.new(client_version: client_version, &reply)
    @daemons << daemon
    daemon
  end

  def client_to(daemon)
    Litebackup::Client.new(socket_path: daemon.socket_path)
  end
end

class RequestsContractTest < Minitest::Test
  include WorkingDirectory
  include ContractDaemons

  ContractFixtures.names("requests").each do |name|
    define_method("test_#{name.tr("-", "_")}") do
      fixture = ContractFixtures.read("requests", name, @working_directory)
      daemon = start_daemon { [200, "application/json", JSON.generate(fixture.fetch("response", {}))] }
      client = client_to(daemon)
      begin
        # A fixture refused before anything is sent runs on a client that has
        # not connected, so a connect probe sent first would be counted too.
        client.connect if fixture.key?("request")
        if fixture.key?("error")
          raised = assert_raises(Litebackup::Error) { ContractFixtures.invoke(client, fixture["operation"], fixture["args"]) }
          assert_equal(fixture["error"]["code"], raised.code)
          # An error with a request is the answer's: the request went out as given.
          unless fixture.key?("request")
            assert_equal(0, daemon.request_count)
            next
          end
        else
          answer = ContractFixtures.invoke(client, fixture["operation"], fixture["args"])
          assert_equal(fixture["result"]["next_cursor"], answer.next_cursor) if fixture.key?("result")
        end
        assert_equal(1, daemon.requests.length)
        sent = daemon.requests.first
        expected = fixture["request"]
        assert_equal([expected["method"], expected["path"], expected["query"]],
                     [sent.http_method, sent.path, sent.query])
        if expected["body"].nil?
          assert_nil(sent.json)
        else
          assert_equal(expected["body"], sent.json)
        end
      ensure
        client.close
      end
    end
  end
end

class ErrorsContractTest < Minitest::Test
  include ContractDaemons

  ContractFixtures.names("errors").each do |name|
    define_method("test_#{name.tr("-", "_")}") do
      fixture = ContractFixtures.read("errors", name)
      response = fixture["response"]
      daemon = start_daemon do
        [response["status"], response["content_type"], response["body"], response.fetch("headers", {})]
      end
      client = client_to(daemon)
      begin
        error = assert_raises(Litebackup::Error) { client.backups.list.to_a }
        expected = fixture["expect"]
        # Attributes are not public; the fixture's are compared through the
        # private reader, and the rule through its typed accessor.
        assert_equal(
          [expected["code"], expected["message"], expected["status"], expected["request_id"], expected["field"],
           expected["attributes"]],
          [error.code, error.message, error.status, error.request_id, error.field, error.send(:attributes)]
        )
        assert_equal("#{expected["code"]}: #{expected["message"]}", error.detailed_message)
        # One error class for every code; Ruby keeps every code as its string.
        assert_equal(Litebackup::Error, error.class)
        assert_nil(error.lease_cleanup)
        if expected.key?("code_known")
          assert_equal(expected["code_known"], Litebackup::ErrorCode.constants.any? do |constant|
            Litebackup::ErrorCode.const_get(constant) == error.code
          end)
        end
        expected.fetch("code_checks", []).each do |check|
          assert_equal(check["matches"], error.code?(check["code"]), "code?(#{check["code"]})")
        end
        saved_rule = expected["attributes"]["rule"]
        if saved_rule.nil?
          assert_nil(error.rule)
        else
          assert_equal(Litebackup::BackupRule.from_wire(saved_rule), error.rule)
        end
      ensure
        client.close
      end
    end
  end
end

class VersionContractTest < Minitest::Test
  include ContractDaemons

  ContractFixtures.names("version").each do |name|
    define_method("test_#{name.tr("-", "_")}") do
      fixture = ContractFixtures.read("version", name)
      daemon = start_daemon(client_version: fixture["client_version"]) { [500, "text/plain", ""] }
      client = client_to(daemon)
      begin
        if fixture["accepted"]
          client.connect
          next
        end
        error = assert_raises(Litebackup::Error) { client.connect }
        assert_equal(fixture["expect"]["code"], error.code)
        assert_includes(error.message, Litebackup::MINIMUM_DAEMON_VERSION)
        assert_includes(error.message, "litebackup drain")
        fixture["expect"].fetch("message_contains", []).each { |phrase| assert_includes(error.message, phrase) }
        fixture["expect"].fetch("message_excludes", []).each { |phrase| refute_includes(error.message, phrase) }
      ensure
        client.close
      end
    end
  end
end

# The daemon version is checked on every answer, not only the connect probe's.
class VersionEveryResponseContractTest < Minitest::Test
  include ContractDaemons

  ContractFixtures.names("version-every-response").each do |name|
    fixture = ContractFixtures.read("version-every-response", name)
    fixture["cases"].each do |later|
      define_method("test_#{name.tr("-", "_")}_#{later["name"].tr("-", "_")}") do
        response = later["response"]
        daemon = start_daemon(client_version: fixture["connect_version"]) do
          [response["status"], "application/json", JSON.generate(response["body"])]
        end
        daemon.later_version = later["client_version"]
        client = client_to(daemon)
        begin
          client.connect
          error = assert_raises(Litebackup::Error) { ContractFixtures.invoke(client, fixture["operation"], fixture["args"]) }
          expected = fixture["request"]
          assert_equal([[expected["method"], expected["path"], expected["query"]]],
                       daemon.requests.map { |sent| [sent.http_method, sent.path, sent.query] })
          assert_equal([later["expect"]["code"], later["expect"]["status"]], [error.code, error.status])
          later["expect"].fetch("message_contains", []).each { |phrase| assert_includes(error.message, phrase) }
          later["expect"].fetch("message_excludes", []).each { |phrase| refute_includes(error.message, phrase) }
        ensure
          client.close
        end
      end
    end
  end
end

class PaginationContractTest < Minitest::Test
  include ContractDaemons

  def exchange_daemon(exchanges)
    position = exchanges.each
    start_daemon do |received|
      exchange = begin
        position.next
      rescue StopIteration
        nil
      end
      next [500, "application/json", '{"code":"unexpected","message":"no more exchanges"}'] if exchange.nil?

      unless { "method" => received.http_method, "path" => received.path,
               "query" => received.query } == exchange["request"]
        next [500, "application/json", JSON.generate("code" => "unexpected", "message" => received.inspect)]
      end

      response = exchange["response"]
      headers = {}
      headers[ContractDaemon::VERSION_HEADER] = response["client_version"] if response.key?("client_version")
      [response["status"], "application/json", JSON.generate(response["body"]), headers]
    end
  end

  # A name a list call returned, as a pagination fixture's item.
  ListedName = Struct.new(:name)

  def iteration(client, fixture)
    args = fixture["args"]
    case fixture["operation"]
    when "databases.list" then client.databases.list
    when "databases.versions" then client.databases.versions(args["name"], cursor: args["cursor"],
                                                                           limit: args["limit"])
    when "events.watch"
      client.events.watch(after: args.fetch("after", 0), types: args["types"], name: args["name"],
                          wait: ContractFixtures.duration(args["wait"]))
    when "backups.list" then client.backups.list
    when "replicas.list"
      listing = client.replicas.list
      (listing.prefixes.map(&:prefix) + listing.replicas.map(&:name)).map { |name| ListedName.new(name) }
    else raise "no Ruby mapping for #{fixture["operation"]}"
    end
  end

  # An iterated field as a fixture writes it: times as RFC 3339 in UTC.
  def fixture_value(value)
    value.is_a?(Time) ? value.utc.iso8601 : value
  end

  %w[pagination events].each do |fixture_directory|
    ContractFixtures.names(fixture_directory).each do |name|
      define_method("test_#{fixture_directory}_#{name.tr("-", "_")}") do
        fixture = ContractFixtures.read(fixture_directory, name)
        skip(fixture["skip"]["ruby"]) if fixture.fetch("skip", {}).key?("ruby")
        daemon = exchange_daemon(fixture["exchanges"])
        client = client_to(daemon)
        item_limit = fixture["item_limit"]
        key = fixture["item_key"]
        items = []
        ended = nil
        begin
          begin
            iteration(client, fixture).each do |item|
              items << fixture_value(item.public_send(key))
              break if !item_limit.nil? && items.length >= item_limit
            end
          rescue Litebackup::Error => e
            ended = e
          end
          assert_equal(fixture["expect"]["items"], items)
          if fixture["expect"].key?("error")
            refute_nil(ended)
            assert_equal(fixture["expect"]["error"]["code"], ended.code)
          elsif !ended.nil?
            raise ended
          end
          assert_equal(fixture["exchanges"].length, daemon.requests.length)
        ensure
          client.close
        end
      end
    end
  end
end

# Saves its steps and fails open or close on demand.
class StepAdapter
  include Litebackup::Adapter

  attr_reader :open_path, :open_error, :close_error

  def initialize(steps, failing)
    @steps = steps
    @failing = failing
    @open_path = nil
    @open_error = RuntimeError.new("open failed")
    @close_error = RuntimeError.new("close failed")
  end

  def open(path)
    @steps << "open"
    @open_path = path
    raise @open_error if @failing.include?("open")

    "connection"
  end

  def close(_handle)
    @steps << "close"
    raise @close_error if @failing.include?("close")
  end
end

class LifecycleContractTest < Minitest::Test
  include WorkingDirectory
  include ContractDaemons

  # Saves each database request as a step.
  def lifecycle_daemon(fixture, steps, failing)
    name = fixture["lease"]["name"]
    start_daemon do |received|
      step = received.path.delete_prefix("/v1/databases/")
      steps << step
      if failing.include?(step)
        next [503, "application/json", JSON.generate("code" => "unavailable", "message" => "#{step} failed")]
      end

      body = case step
             when "acquire" then fixture["acquire_response"]
             when "sync"
               { "name" => name, "path" => "/x", "role" => "origin", "state" => "synced", "acquired" => true,
                 "synced_server" => { "version" => 3 }, "synced_bucket" => { "version" => 3 } }
             else
               { "database" => { "name" => name, "path" => "/x", "role" => "origin", "state" => "synced" },
                 "checkpointed" => false, "vacuumed" => false }
             end
      [200, "application/json", JSON.generate(body)]
    end
  end

  def flatten(error)
    return [] if error.nil?
    return error.errors if error.is_a?(Litebackup::ErrorGroup)

    [error]
  end

  # Compares what a call raised with a fixture's list, as the other runners do.
  def check_raised(call, raised, expected_errors, sources)
    errors = flatten(raised)
    assert_equal(expected_errors.length, errors.length, "#{call} raised #{errors.inspect}")
    errors.zip(expected_errors).each do |actual, expected|
      case expected["source"]
      when "work" then assert_same(sources[:work_error], actual, call)
      when "open" then assert_same(sources[:adapter].open_error, actual, call)
      else
        assert(actual.is_a?(Litebackup::Error), actual.inspect)
        assert_equal(expected["code"], actual.code, actual.inspect)
        assert_equal(expected["attributes"], actual.send(:attributes)) if expected.key?("attributes")
        if expected.key?("step")
          refute_nil(actual.lease_cleanup, actual.inspect)
          assert_equal(expected["step"], actual.lease_cleanup.step)
          if expected.key?("attributes")
            assert_equal(expected["attributes"]["acquired"] == true, actual.lease_cleanup.acquired?)
          end
        else
          assert_nil(actual.lease_cleanup, actual.inspect)
        end
        assert_same(sources[:adapter].close_error, actual.cause) if expected["cause"] == "close"
        if expected["cause"] == "release"
          assert(actual.cause.is_a?(Litebackup::Error), actual.cause.inspect)
          assert_equal("unavailable", actual.cause.code)
        end
      end
    end
  end

  # The release gets what closing left of the cleanup timeout, so a
  # timeout_millis up to a second short of the fixture's full timeout reads
  # as the fixture's value.
  def with_spent_cleanup(body, expected)
    return body unless body.is_a?(Hash) && expected.is_a?(Hash)

    sent = body["timeout_millis"]
    wanted = expected["timeout_millis"]
    if sent.is_a?(Integer) && wanted.is_a?(Integer) && (wanted - sent).between?(0, 1000)
      return body.merge("timeout_millis" => wanted)
    end

    body
  end

  ContractFixtures.names("lifecycle").each do |name|
    define_method("test_#{name.tr("-", "_")}") do
      fixture = ContractFixtures.read("lifecycle", name, @working_directory)
      skip(fixture["skip"]["ruby"]) if fixture.fetch("skip", {}).key?("ruby")
      skip("Ruby has no async client, so it has no cancellation; the async SDKs cover it") if fixture.key?("cancel")
      lease_lifecycle(fixture)
    end
  end

  def lease_lifecycle(fixture)
    failing = fixture["fail"]
    steps = []
    lease = fixture["lease"]
    daemon = lifecycle_daemon(fixture, steps, failing)
    client = client_to(daemon)
    adapter = StepAdapter.new(steps, failing)
    sources = { work_error: nil, adapter: adapter }
    raised = nil
    close_raised = nil
    begin
      pool = client.databases.pool(adapter, cleanup_timeout: ContractFixtures.duration(lease["cleanup_timeout"]))
    rescue StandardError => e
      raised = e
    end
    unless pool.nil?
      begin
        pool.lease(lease["name"], durability: lease["durability"], path: lease["path"],
                                  offload: lease.fetch("offload", false),
                                  require_existing: lease.fetch("require_existing", false)) do
          steps << "work"
          if failing.include?("work")
            sources[:work_error] = RuntimeError.new("work failed")
            raise sources[:work_error]
          end
        end
      rescue StandardError => e
        raised = e
      end
      begin
        pool.close
      rescue StandardError => e
        close_raised = e
      end
    end
    client.close
    expect = fixture["expect"]
    assert_equal(expect["steps"], steps)
    assert_equal(expect["open_path"], adapter.open_path) if expect["open_path"]
    assert_path_exists(expect["created_file"]) if expect["created_file"]
    refute_path_exists(expect["missing_file"]) if expect["missing_file"]
    daemon.requests.each do |received|
      expected_body = case received.path
                      when "/v1/databases/acquire" then expect["acquire_body"]
                      when "/v1/databases/release" then expect["release_body"]
                      end
      next if expected_body.nil?

      assert_equal(expected_body, with_spent_cleanup(received.json, expected_body), received.path)
    end
    check_raised("the lease", raised, expect["raised"], sources)
    check_raised("closing the pool", close_raised, expect["close_raised"], sources)
  end
end

# Drives Litebackup::Integrations::Lifecycle, which the Railtie runs at startup
# and at exit, through each phase's exchanges in order.
class IntegrationsContractTest < Minitest::Test
  include WorkingDirectory
  include ContractDaemons

  def setup
    super
    require "litebackup/integrations/lifecycle"
  end

  # Answers the exchanges of both phases in order; a request out of order gets a 500.
  def phase_daemon(exchanges)
    position = exchanges.each
    start_daemon do
      exchange = begin
        position.next
      rescue StopIteration
        nil
      end
      next json_answer({ "code" => "unexpected", "message" => "no more exchanges" }, 500) if exchange.nil?

      json_answer(exchange["response"]["body"], exchange["response"]["status"])
    end
  end

  # Runs one phase; returns its Litebackup::Error, or nil.
  def exchange_phase
    yield
    nil
  rescue Litebackup::Error => e
    e
  end

  ContractFixtures.names("integrations").each do |name|
    define_method("test_#{name.tr("-", "_")}") do
      fixture = ContractFixtures.read("integrations", name, @working_directory)
      skip(fixture["skip"]["ruby"]) if fixture.fetch("skip", {}).key?("ruby")
      options = fixture["options"]
      acquire = options.fetch("acquire", []).map do |entry|
        [entry["name"], ContractFixtures.path_argument(entry["path"])]
      end
      lifecycle = Litebackup::Integrations::Lifecycle.new(acquire: acquire,
                                                          drain_on_shutdown: options.fetch("drain_on_shutdown", false))
      exchanges = fixture["start"] + fixture["shutdown"]
      daemon = phase_daemon(exchanges)
      client = client_to(daemon)
      raised = {}
      begin
        start_error = exchange_phase { lifecycle.start(client) }
        raised["start"] = start_error unless start_error.nil?
        # A start that failed still drains what it acquired.
        shutdown_error = exchange_phase { lifecycle.shutdown(client) }
        raised["shutdown"] = shutdown_error unless shutdown_error.nil?
      ensure
        client.close
      end
      sent = daemon.requests.map do |received|
        { "method" => received.http_method, "path" => received.path, "query" => received.query,
          "body" => received.json }
      end
      assert_equal(exchanges.map { |exchange| exchange["request"] }, sent)
      expected = fixture["raised"]
      if expected.nil?
        assert_empty(raised)
      else
        assert_equal([expected["phase"]], raised.keys, raised.inspect)
        assert_equal(expected["code"], raised[expected["phase"]].code)
      end
      drain_failures = fixture["shutdown"].flat_map { |exchange| exchange["response"]["body"].fetch("failures", []) }
      next if drain_failures.empty?

      described = drain_failures.map { |failure| "#{failure["name"]}: #{failure["code"]}: #{failure["message"]}" }
      assert_equal("drain incomplete: #{described.join("; ")}", raised["shutdown"].message)
    end
  end
end

# A path a backup rule tracks answers without the lock; Lifecycle#start stops there.
class LifecycleStartTest < Minitest::Test
  include ContractDaemons

  def test_an_acquire_answered_without_the_lock_raises_invalid_argument
    require "litebackup/integrations/lifecycle"
    daemon = start_daemon do |received|
      body = received.json
      json_answer({ "database" => { "name" => body["name"], "path" => body["path"], "role" => "origin",
                                    "state" => "synced", "acquired" => false }, "decision" => "matched" })
    end
    lifecycle = Litebackup::Integrations::Lifecycle.new(acquire: [["app.sqlite", "/data/app.sqlite"],
                                                                  ["jobs.sqlite", "/data/jobs.sqlite"]])
    client = client_to(daemon)
    error = assert_raises(Litebackup::Error) { lifecycle.start(client) }
    assert_equal("invalid_argument", error.code)
    assert_includes(error.message, "app.sqlite was not acquired (decision matched)")
    assert_equal(["/v1/databases/acquire"], daemon.requests.map(&:path))
  ensure
    client&.close
  end
end

class CredentialsContractTest < Minitest::Test
  # The message repeats neither the credential, nor its ID part, nor its secret part.
  def refute_repeats_credential(message, api_key)
    before, separator, after = Litebackup::Internal::Credential.trim_white_space(api_key).rpartition("@")
    credential = separator.empty? ? after : before
    parts = credential.split("_", 4)
    [credential, parts[2], parts[3]].each do |part|
      refute_includes(message, part) unless part.nil? || part.empty?
    end
  end

  ContractFixtures.names("credentials").each do |name|
    define_method("test_#{name.tr("-", "_")}") do
      fixture = ContractFixtures.read("credentials", name)
      expect = fixture["expect"]
      if expect
        error = assert_raises(Litebackup::Error) { Litebackup::Internal::Credential.credential_type(fixture["api_key"]) }
        assert_equal([expect["code"], expect["message"]], [error.code, error.message])
        refute_repeats_credential(error.message, fixture["api_key"])
        next
      end
      expected_type = fixture["type"]
      if expected_type.nil?
        assert_nil(Litebackup::Internal::Credential.credential_type(fixture["api_key"]))
      else
        assert_equal(expected_type, Litebackup::Internal::Credential.credential_type(fixture["api_key"]))
      end
    end
  end
end

class BinaryContractTest < Minitest::Test
  include WorkingDirectory

  FIXTURE = JSON.parse(File.read(File.join(CONTRACT_ROOT, "binary", "override-missing.json")))

  def environment
    { "PATH" => ENV.fetch("PATH", ""), "HOME" => @working_directory,
      "XDG_RUNTIME_DIR" => File.join(@working_directory, "run") }
  end

  FIXTURE["overrides"].each do |override|
    define_method("test_missing_override_#{override}") do
      missing = File.join(@working_directory, FIXTURE["missing_file"])
      search = environment
      option = nil
      case override
      when "option" then option = missing
      when "environment" then search["LITEBACKUP_PATH"] = missing
      else flunk("unknown override #{override}")
      end
      error = assert_raises(Litebackup::Error) { Litebackup::Internal::Binary.litebackup_binary(search, option) }
      assert_equal(FIXTURE["code"], error.code)
      assert_includes(error.message, FIXTURE["message_contains"])
      assert_includes(error.message, missing)
    end
  end

  def test_override_that_exists
    unless Process.euid.zero?
      denied = File.join(@working_directory, FIXTURE["denied_file"])
      FileUtils.mkdir_p(File.dirname(denied))
      File.write(denied, "#!/bin/sh\n")
      File.chmod(0o755, denied)
      File.chmod(0, File.dirname(denied))
      begin
        assert_equal(denied, Litebackup::Internal::Binary.litebackup_binary(environment, denied))
      ensure
        File.chmod(0o755, File.dirname(denied))
      end
    end
    script = File.join(@working_directory, "litebackup")
    File.write(script, FIXTURE["interpreter_script"])
    File.chmod(0o755, script)
    Litebackup::Client.open(session: "jobs", binary_path: script, environment: environment) do |client|
      error = assert_raises(Litebackup::Error) { client.backups.once(File.join(@working_directory, "a.db")) }
      assert_equal(FIXTURE["interpreter_code"], error.code)
      assert_includes(error.message, FIXTURE["interpreter_message_contains"])
    end
  end

  def test_override_under_a_file
    under_file = File.join(@working_directory, FIXTURE["not_directory_file"])
    File.write(File.dirname(under_file), "a file, not a directory")
    Litebackup::Client.open(session: "jobs", binary_path: under_file, environment: environment) do |client|
      error = assert_raises(Litebackup::Error) { client.backups.once(File.join(@working_directory, "a.db")) }
      assert_equal(FIXTURE["code"], error.code)
    end
    assert_equal(FIXTURE["code"], Litebackup::Internal::Foreground.start_failure(under_file, Errno::ENOTDIR.new).code)
    existing = File.join(@working_directory, "litebackup")
    File.write(existing, "#!/bin/sh\n")
    assert_equal(FIXTURE["interpreter_code"], Litebackup::Internal::Foreground.start_failure(existing, Errno::ENOTDIR.new).code)
  end
end

class ModelContractTest < Minitest::Test
  # The databases-get answer carries the server time as synced_server.time
  # and the archive time as synced_bucket.archived.
  def test_status_times
    status = Litebackup::DatabaseStatus.from_wire(ContractFixtures.read("requests", "databases-get")["response"])
    assert_equal(Time.iso8601("2026-11-15T09:31:00Z"), status.synced_server.time)
    assert_equal(Time.iso8601("2026-11-15T09:30:00Z"), status.synced_bucket.archived)
  end

  # A rule's latency_millis decodes as seconds, and null as nil when the rule uses the server's.
  def test_rule_latency
    rule = Litebackup::BackupRule.from_wire(ContractFixtures.read("requests", "backup-start-latency")["response"])
    assert_in_delta(0.25, rule.latency_seconds)
    rule = Litebackup::BackupRule.from_wire(ContractFixtures.read("requests", "backup-start-name")["response"])
    assert_nil(rule.latency_seconds)
  end

  # Each state's timestamp decodes: an offloaded database's, a retrying origin's, and a pending origin's.
  def test_state_times
    offloaded = Litebackup::DatabaseStatus.from_wire(ContractFixtures.read("requests", "databases-offload")["response"])
    assert_equal(Time.iso8601("2026-11-15T09:32:00Z"), offloaded.offloaded)
    assert_equal(Time.iso8601("2026-11-15T09:31:00Z"), offloaded.synced)
    assert_equal(Time.iso8601("2026-11-15T09:31:30Z"), offloaded.released)
    retrying = Litebackup::DatabaseStatus.from_wire(ContractFixtures.read("requests", "databases-sync")["response"])
    assert_equal("retrying", retrying.state)
    assert_equal(Time.iso8601("2026-11-15T09:25:00Z"), retrying.retrying)
    assert_equal(Time.iso8601("2026-11-15T09:29:00Z"), retrying.failed)
    assert_equal("unavailable: the server did not answer", retrying.error)
    assert_equal(Time.iso8601("2026-11-15T09:20:00Z"), retrying.syncing)
    pending_answer = ContractFixtures.read("requests", "databases-get-pending")["response"]
    pending = Litebackup::DatabaseStatus.from_wire(pending_answer)
    assert_equal("pending", pending.state)
    assert_equal(Time.iso8601("2026-11-15T09:33:00Z"), pending.pending)
    assert_nil(pending.syncing)
  end

  # A release that offloaded says when it removed the file, and one that kept it has no offloaded.
  def test_release_offloaded
    offloaded = Litebackup::ReleaseResult.from_wire(ContractFixtures.read("requests", "release-all")["response"])
    assert_equal(Time.iso8601("2026-11-15T09:32:00Z"), offloaded.offloaded)
    no_offload_answer = ContractFixtures.read("requests", "release-no-offload")["response"]
    no_offload = Litebackup::ReleaseResult.from_wire(no_offload_answer)
    assert_nil(no_offload.offloaded)
  end

  # An acquired database's answer carries offload_durability, and one not acquired has none.
  def test_status_offload_durability
    acquired = Litebackup::AcquireResult.from_wire(ContractFixtures.read("requests", "acquire-all")["response"])
    assert_equal("bucket", acquired.database.offload_durability)
    status = Litebackup::DatabaseStatus.from_wire(ContractFixtures.read("requests", "databases-get")["response"])
    assert_nil(status.offload_durability)
  end

  # The shutdown-all answer carries a database the drain did not drain, with its code and message.
  def test_shutdown_failed
    shutdown = Litebackup::ShutdownResult.from_wire(ContractFixtures.read("requests", "shutdown-all")["response"])
    assert_equal(2, shutdown.released_count)
    assert_equal([["orders.sqlite", Litebackup::ErrorCode::LOCK_UNAVAILABLE,
                   "another machine writes the database (worker-3)"]],
                 shutdown.failures.map { |failure| [failure.name, failure.code, failure.message] })
    assert_empty(Litebackup::ShutdownResult.from_wire(ContractFixtures.read("requests",
                                                                            "shutdown-default")["response"]).failures)
  end

  # Null remains distinct from zero and empty values in the wire models the
  # results are read from.
  def test_nullable_values
    fixture = ContractFixtures.read("responses", "nullable-values")
    absent = Litebackup::Internal::Models::Writer.from_wire(fixture["null"]["writer"])
    zero = Litebackup::Internal::Models::Writer.from_wire(fixture["zero"]["writer"])
    assert_nil(absent.lease_remaining_millis)
    assert_nil(absent.lock_acquired)
    assert_equal(0, zero.lease_remaining_millis)
    assert_equal(Time.iso8601("0001-01-01T00:00:00Z"), zero.lock_acquired)
    absent_event = Litebackup::Internal::Models::Event.from_wire(fixture["null"]["event"])
    zero_event = Litebackup::Internal::Models::Event.from_wire(fixture["zero"]["event"])
    assert_equal([nil, nil, nil], [absent_event.name, absent_event.role, absent_event.path])
    assert_equal(["", "", ""], [zero_event.name, zero_event.role, zero_event.path])
  end

  def test_nullable_response_families
    fixture = ContractFixtures.read("responses", "nullable-values")
    fixture["models"].each do |name, model_name|
      model = Litebackup::Internal::Models.const_get(model_name)
      absent = model.from_wire(fixture["null"][name])
      zero = model.from_wire(fixture["zero"][name])
      fixture["null"][name].each do |field, absent_value|
        next unless absent_value.nil?

        assert_nil(absent.public_send(field), "#{name}.#{field}")
        actual = zero.public_send(field)
        expected = fixture["zero"][name][field]
        refute_nil(actual, "#{name}.#{field}")
        expected = Time.iso8601(expected) if actual.is_a?(Time)
        assert_equal(expected, actual, "#{name}.#{field}") unless expected.is_a?(Hash)
      end
    end
  end
end

# Answers without the nullable fields paused and full_scans read both as nil.
class OlderDaemonContractTest < Minitest::Test
  include ContractDaemons

  def test_older_daemon_fills_absent_fields
    fixture = ContractFixtures.read("responses", "older-daemon")
    daemon = start_daemon(client_version: "2.0.0") do |request|
      answer = request.path == "/v1/status/get" ? fixture["status"] : fixture["database_status"]
      [200, "application/json", JSON.generate(answer)]
    end
    client = client_to(daemon)
    begin
      status = client.session.status
      assert_nil(fixture["expected"]["paused"])
      assert_nil(status.paused)
      assert_nil(fixture["expected"]["full_scans"])
      assert_nil(status.databases.first.full_scans)
      assert_nil(client.databases.get("app.sqlite").full_scans)
    ensure
      client.close
    end
  end
end
