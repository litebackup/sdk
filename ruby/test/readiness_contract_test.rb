# frozen_string_literal: true

require_relative "contract_test"

# A failover handle's follower whose role a readiness fixture sets.
class ReadinessFollower
  attr_reader :connection, :role

  def initialize(connection, role)
    @connection = connection
    @role = role
  end

  def name
    "main.sqlite"
  end

  def path
    "/var/lib/app/main.sqlite"
  end

  def ensure_owner; end
end

# Runs testdata/contract/readiness: a writer readiness call, the request it sends
# or none, and the readiness it answers or the error it raises.
class ReadinessContractTest < Minitest::Test
  include ContractDaemons

  def readiness_daemon(response)
    start_daemon do
      next json_answer({ "code" => "unexpected", "message" => "no answer" }, 500) if response.nil?

      delay = ContractFixtures.duration(response["delay"])
      sleep(delay) unless delay.nil?
      json_answer(response["body"], response["status"])
    end
  end

  # Calls the fixture's operation. A closed fixture closes the client first and
  # records in @sent_after_close how many requests the daemon had then.
  def readiness_call(client, fixture, daemon = nil)
    args = fixture["args"]
    keywords = {}
    %w[minimum_lease timeout].each do |field|
      keywords[field.to_sym] = ContractFixtures.duration(args[field]) if args.key?(field)
    end
    close = lambda do
      next unless fixture["client"] == "closed"

      client.close
      @sent_after_close = daemon&.request_count
    end
    case fixture["operation"]
    when "databases.writer_ready"
      close.call
      client.databases.writer_ready(args["name"], **keywords)
    when "failover.writer_ready"
      follower = ReadinessFollower.new(client.instance_variable_get(:@connection), fixture["role"])
      failover = Litebackup::Failover.new(client, follower)
      close.call
      failover.writer_ready(**keywords)
    else raise "no Ruby mapping for #{fixture["operation"]}"
    end
  end

  def check_readiness(expect, readiness)
    assert_equal("main.sqlite", readiness.name)
    assert_equal(expect["ready"], readiness.ready)
    assert_equal(expect["ready"], readiness.ready?)
    if expect["reason"].nil?
      assert_nil(readiness.reason) if expect.key?("reason")
    else
      assert_equal(expect["reason"], readiness.reason)
    end
    refute_includes(Litebackup::ReadinessReason::ALL, readiness.reason) if expect["reason_unknown"]
    assert_equal(expect["error"], !readiness.error.nil?) if expect.key?("error")
    assert_operator(readiness.error, :is_a?, Litebackup::Error) if expect["error"]
    assert_equal(expect["error_code"], readiness.error.code) if expect.key?("error_code")
    check_lease(expect, readiness.lease_remaining_seconds)
  end

  def check_lease(expect, lease_remaining_seconds)
    assert_nil(lease_remaining_seconds) if expect.key?("lease_remaining") && expect["lease_remaining"].nil?
    if expect.key?("lease_remaining_maximum")
      assert_operator(lease_remaining_seconds, :<=, ContractFixtures.duration(expect["lease_remaining_maximum"]))
    end
    return unless expect.key?("lease_remaining_minimum")

    assert_operator(lease_remaining_seconds, :>=, ContractFixtures.duration(expect["lease_remaining_minimum"]))
  end

  # Runs a no_daemon fixture: a client that could launch litebackup asks with
  # no daemon running, and launches nothing.
  def check_readiness_without_daemon(fixture)
    Dir.mktmpdir("litebackup-readiness") do |directory|
      launched = File.join(directory, "launched")
      binary = File.join(directory, "litebackup")
      File.write(binary, "#!/bin/sh\ntouch '#{launched}'\nexit 1\n")
      File.chmod(0o755, binary)
      environment = { "HOME" => directory, "XDG_RUNTIME_DIR" => directory }
      # A session of its own keeps a daemon installed on this machine out of reach.
      session = "readiness-#{Process.pid}-#{Process.clock_gettime(Process::CLOCK_MONOTONIC, :nanosecond)}"
      Litebackup::Client.open(session: session, binary_path: binary, environment: environment) do |client|
        check_readiness(fixture["expect"], readiness_call(client, fixture))
      end
      refute_path_exists(launched, "writer_ready started the daemon")
    end
  end

  # A closed client stopped following, so the handle's role says nothing.
  def test_a_failover_on_a_closed_client_raises_closed
    daemon = readiness_daemon(nil)
    client = client_to(daemon)
    follower = ReadinessFollower.new(client.instance_variable_get(:@connection), Litebackup::Role::REPLICA)
    failover = Litebackup::Failover.new(client, follower)
    client.close
    error = assert_raises(Litebackup::Error) { failover.writer_ready }
    assert_equal(Litebackup::ErrorCode::CLOSED, error.code)
    assert_raises(Litebackup::Error) { failover.writer_ready? }
    assert_empty(daemon.requests)
  end

  ContractFixtures.names("readiness").each do |name|
    define_method("test_#{name.tr("-", "_")}") do
      fixture = ContractFixtures.read("readiness", name)
      skip(fixture["skip"]["ruby"]) if fixture.fetch("skip", {}).key?("ruby")
      next check_readiness_without_daemon(fixture) if fixture["client"] == "no_daemon"

      daemon = readiness_daemon(fixture["response"])
      client = client_to(daemon)
      begin
        expect = fixture["expect"]
        if expect.key?("raises")
          error = assert_raises(Litebackup::Error) { readiness_call(client, fixture, daemon) }
          assert_equal(expect["raises"]["code"], error.code)
        else
          check_readiness(expect, readiness_call(client, fixture, daemon))
        end
        if fixture["client"] == "closed"
          refute_nil(@sent_after_close, "the call failed before it closed the client")
          sleep(0.1) # lets a request the socket took reach the count
          assert_equal(@sent_after_close, daemon.request_count, "a closed client sent a request")
        end
        sent = daemon.requests.map { |received| [received.http_method, received.path, received.query] }
        expected = fixture["request"]
        assert_equal(expected.nil? ? [] : [[expected["method"], expected["path"], expected["query"]]], sent)
      ensure
        client.close
      end
    end
  end
end

# Runs responses/typed-values.json: 2.0 results hold durations, times,
# booleans, and closed sets, never wire shapes.
class TypedValuesContractTest < Minitest::Test
  DURATION = /\A-?\d+(?:\.\d+)?(?:ms|s|m|h)\z/
  TIME = /\A\d{4}-\d{2}-\d{2}T/

  def assert_typed_value(expected, actual, described)
    if expected.nil?
      assert_nil(actual, described)
    elsif expected.is_a?(Hash) && expected["unknown"]
      # Ruby keeps a value it does not know as its string.
      assert_equal(expected["wire"], actual, described)
    elsif expected.is_a?(String) && DURATION.match?(expected)
      assert_equal(Float, actual.class, described)
      assert_in_delta(ContractFixtures.duration(expected), actual, 1e-9, described)
    elsif expected.is_a?(String) && TIME.match?(expected)
      assert_equal(Time.iso8601(expected), actual, described)
    else
      assert_equal(expected, actual, described)
    end
  end

  # Ruby's name of each Type.field sdk-names.json spells its own way, by the
  # fixtures' snake_case name, which is Python's.
  RUBY_SPELLINGS = JSON.parse(File.read(File.join(CONTRACT_ROOT, "names", "sdk-names.json")))["spellings"]
                       .filter_map do |entry|
                         python = entry["python"]
                         ruby = entry["ruby"]
                         [python, ruby] if python&.include?(".") && ruby&.include?(".") && python != ruby
                       end.to_h

  ContractFixtures.read("responses", "typed-values")["cases"].each_with_index do |fixture_case, index|
    define_method("test_#{index}_#{fixture_case["model"]}") do
      model = fixture_case["model"]
      result = Litebackup.const_get(model, false).from_wire(fixture_case["body"])
      fixture_case["expect"].each do |field, expected|
        ruby_field = RUBY_SPELLINGS.fetch("#{model}.#{field}", "#{model}.#{field}").split(".", 2).last
        assert_typed_value(expected, result.public_send(ruby_field), "#{model}.#{ruby_field}")
      end
    end
  end
end
