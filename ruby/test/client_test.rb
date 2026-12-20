# frozen_string_literal: true

require_relative "test_helper"
require_relative "contract_test"
require "pathname"

CREDENTIAL_ID = "019f6391-ab47-7a60-980f-7027b891bdc7"
CREDENTIAL_SECRET = "0123456789abcdef" * 4
INVITE = "litebackup_invite_#{CREDENTIAL_ID}_#{CREDENTIAL_SECRET}@backups.example.com".freeze
JOIN_TOKEN = "litebackup_join_#{CREDENTIAL_ID}_#{CREDENTIAL_SECRET}@backups.example.com".freeze
API_KEY = "litebackup_key_#{CREDENTIAL_ID}_#{CREDENTIAL_SECRET}@backups.example.com".freeze

# A unix socket server whose connections a test answers byte by byte, for
# what ContractDaemon never sends: chunks, truncated bodies, slow answers,
# and connections closed without an answer.
class RawDaemon
  attr_reader :socket_path, :requests, :connections

  # answer is called with the connection, the request line, and how many
  # requests came before it on every connection.
  def initialize(&answer)
    @directory = Dir.mktmpdir("lbraw-")
    @socket_path = File.join(@directory, "client.sock")
    @server = UNIXServer.new(@socket_path)
    @answer = answer
    @requests = []
    @connections = 0
    @lock = Mutex.new
    @acceptor = Thread.new do
      loop do
        connection = @server.accept
        @lock.synchronize { @connections += 1 }
        Thread.new(connection) { |accepted| serve(accepted) }
      end
    rescue IOError, SystemCallError
      nil
    end
  end

  def serve(connection)
    loop do
      line = connection.gets("\r\n")
      break if line.nil?

      length = 0
      while (header = connection.gets("\r\n")) && header != "\r\n"
        length = header.split(":", 2).last.to_i if header.downcase.start_with?("content-length")
      end
      connection.read(length)
      count = @lock.synchronize do
        @requests << line.strip
        @requests.length - 1
      end
      break unless @answer.call(connection, line.strip, count)
    end
  rescue IOError, SystemCallError
    nil
  ensure
    connection.close
  end

  def close
    @server.close
    @acceptor.join
    FileUtils.rm_rf(@directory)
  end
end

STATUS_ANSWER = ContractDaemon::STATUS_BODY

def write_answer(connection, body, headers = {})
  head = ["HTTP/1.1 200 OK", "Litebackup-Client-Version: 2.0.0", "Content-Type: application/json"]
  head += headers.map { |name, value| "#{name}: #{value}" }
  head << "Content-Length: #{body.bytesize}" unless headers.key?("Transfer-Encoding")
  connection.write("#{head.join("\r\n")}\r\n\r\n#{body}")
end

class TransportTest < Minitest::Test
  def transport_to(daemon)
    Litebackup::Internal::Transport.new(daemon.socket_path)
  end

  def test_requests_reuse_one_connection
    accepted = 0
    daemon = RawDaemon.new do |connection, _line, count|
      accepted += 1 if count.zero?
      write_answer(connection, count.zero? ? STATUS_ANSWER : '{"rules":[]}')
      true
    end
    client = Litebackup::Client.new(socket_path: daemon.socket_path)
    3.times { client.backups.list.to_a }
    assert_equal(4, daemon.requests.length)
    assert_equal(1, daemon.connections)
  ensure
    client&.close
    daemon&.close
  end

  def test_a_chunked_answer_is_read_whole
    daemon = RawDaemon.new do |connection, _line, _count|
      connection.write("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nLitebackup-Client-Version: 2.0.0\r\n\r\n")
      ['{"rules"', ":[]}"].each { |piece| connection.write("#{piece.bytesize.to_s(16)}\r\n#{piece}\r\n") }
      connection.write("0\r\n\r\n")
      true
    end
    answer = transport_to(daemon).request("GET", "/v1/backup-rules/list", nil, 5)
    assert_equal([200, "2.0.0", '{"rules":[]}'], [answer.status, answer.client_version, answer.body])
  ensure
    daemon&.close
  end

  def test_a_truncated_answer_is_connection_failed
    daemon = RawDaemon.new do |connection, _line, _count|
      connection.write("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{\"rules\"")
      false
    end
    error = assert_raises(Litebackup::Error) { transport_to(daemon).request("POST", "/v1/x", "{}", 5) }
    assert_equal("connection_failed", error.code)
  ensure
    daemon&.close
  end

  def test_an_answer_past_the_limit_is_invalid_response
    daemon = RawDaemon.new do |connection, _line, _count|
      connection.write("HTTP/1.1 200 OK\r\nContent-Length: #{(64 << 20) + 1}\r\n\r\n")
      false
    end
    error = assert_raises(Litebackup::Error) { transport_to(daemon).request("GET", "/v1/x", nil, 5) }
    assert_equal("invalid_response", error.code)
  ensure
    daemon&.close
  end

  def test_a_trickling_answer_ends_with_the_whole_call_deadline
    daemon = RawDaemon.new do |connection, _line, _count|
      connection.write("HTTP/1.1 200 OK\r\nContent-Length: 1000\r\n\r\n")
      100.times do
        connection.write("x")
        sleep(0.05)
      end
      false
    end
    started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    error = assert_raises(Litebackup::Error) { transport_to(daemon).request("GET", "/v1/x", nil, 0.3) }
    elapsed = Process.clock_gettime(Process::CLOCK_MONOTONIC) - started
    assert_equal("timeout", error.code)
    assert_equal(0, error.status)
    assert_operator(elapsed, :<, 1.0, "each byte reset the deadline")
  ensure
    daemon&.close
  end

  def test_an_answer_without_a_chunk_size_is_connection_failed
    daemon = RawDaemon.new do |connection, _line, _count|
      connection.write("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n\r\n")
      false
    end
    error = assert_raises(Litebackup::Error) { transport_to(daemon).request("POST", "/v1/x", "{}", 5) }
    assert_equal("connection_failed", error.code)
  ensure
    daemon&.close
  end

  # An answer whose bytes are always ready still ends at the whole-call deadline.
  def test_a_continuously_readable_answer_ends_with_the_deadline
    daemon = RawDaemon.new do |connection, _line, _count|
      connection.write("HTTP/1.1 200 OK\r\nContent-Length: #{60 << 20}\r\n\r\n")
      piece = "x" * 65_536
      400.times do
        connection.write(piece)
        sleep(0.005)
      end
      false
    end
    started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    error = assert_raises(Litebackup::Error) { transport_to(daemon).request("GET", "/v1/x", nil, 0.3) }
    assert_equal("timeout", error.code)
    assert_operator(Process.clock_gettime(Process::CLOCK_MONOTONIC) - started, :<, 1.0)
  ensure
    daemon&.close
  end

  # A thread killed while it waits gives its connection back closed.
  def test_a_killed_call_leaves_no_active_connection
    gate = Gate.new
    daemon = ContractDaemon.new do
      gate.wait(10)
      json_answer("events" => [], "next_event_id" => 0)
    end
    transport = Litebackup::Internal::Transport.new(daemon.socket_path)
    waiting = Thread.new { transport.request("GET", "/v1/events/list", nil, nil) }
    await_reported { daemon.requests.length == 1 }
    waiting.kill
    waiting.join
    assert_empty(transport.instance_variable_get(:@active))
  ensure
    gate&.open!
    transport&.close
    daemon&.close
  end

  # Closing a client inherited by a forked child leaves the parent's call alone.
  def test_closing_a_client_in_a_forked_child_leaves_the_parents_calls
    gate = Gate.new
    daemon = ContractDaemon.new do
      gate.wait(10)
      json_answer("name" => "a.sqlite", "path" => "/a", "role" => "origin", "state" => "synced")
    end
    client = Litebackup::Client.new(socket_path: daemon.socket_path)
    client.connect
    syncing = Thread.new { client.databases.sync("a.sqlite") }
    await_reported { daemon.requests.length == 1 }
    pid = fork do
      client.close
      exit!(0)
    end
    Process.wait(pid)
    gate.open!
    assert_equal("synced", syncing.value.state)
  ensure
    gate&.open!
    client&.close
    daemon&.close
  end

  def test_concurrent_long_polls_each_use_their_own_connection
    daemon = ContractDaemon.new do
      sleep(0.4)
      json_answer("events" => [], "next_event_id" => 0)
    end
    client = Litebackup::Client.new(socket_path: daemon.socket_path)
    client.connect
    started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    threads = Array.new(3) { Thread.new { client.events.page(wait: 1) } }
    threads.each(&:join)
    assert_operator(Process.clock_gettime(Process::CLOCK_MONOTONIC) - started, :<, 1.0)
  ensure
    client&.close
    daemon&.close
  end

  # A daemon that closes each reused connection without answering, after the first answer on it.
  def closing_daemon(attempts)
    RawDaemon.new do |connection, _line, count|
      if count.zero?
        write_answer(connection, '{"rules":[]}')
        true
      else
        attempts << count
        false
      end
    end
  end

  def test_a_get_on_a_reused_connection_is_sent_once_more_and_only_once
    attempts = []
    daemon = closing_daemon(attempts)
    transport = transport_to(daemon)
    transport.request("GET", "/v1/backup-rules/list", nil, 5)
    error = assert_raises(Litebackup::Error) { transport.request("GET", "/v1/backup-rules/list", nil, 5) }
    assert_equal("connection_failed", error.code)
    assert_equal(2, attempts.length, "the GET was sent #{attempts.length} times after the first answer")
    assert_equal(2, daemon.connections, "the GET was sent once more on the reused connection, not a new one")
  ensure
    daemon&.close
  end

  def test_a_post_on_a_reused_connection_is_never_sent_twice
    attempts = []
    daemon = closing_daemon(attempts)
    transport = transport_to(daemon)
    transport.request("GET", "/v1/backup-rules/list", nil, 5)
    error = assert_raises(Litebackup::Error) { transport.request("POST", "/v1/databases/sync", "{}", 5) }
    assert_equal("connection_failed", error.code)
    assert_equal(1, attempts.length)
  ensure
    daemon&.close
  end

  def test_close_ends_a_pending_call
    gate = Gate.new
    daemon = ContractDaemon.new do
      gate.wait(10)
      json_answer("events" => [], "next_event_id" => 0)
    end
    client = Litebackup::Client.new(socket_path: daemon.socket_path)
    client.connect
    waiting = Thread.new do
      client.events.page(wait: 5)
    rescue Litebackup::Error => e
      e
    end
    sleep(0.2)
    client.close
    assert(waiting.join(5), "close did not end the call")
    assert_equal("closed", waiting.value.code)
  ensure
    gate&.open!
    daemon&.close
  end

  def test_close_fails_later_calls_and_never_shuts_down
    daemon = ContractDaemon.new { json_answer("rules" => []) }
    client = Litebackup::Client.new(socket_path: daemon.socket_path)
    client.backups.list.to_a
    client.close
    assert_equal("closed", assert_raises(Litebackup::Error) { client.backups.list.to_a }.code)
    assert_equal(["/v1/backup-rules/list"], daemon.requests.map(&:path))
  ensure
    daemon&.close
  end

  def test_a_client_made_before_a_fork_is_denied_in_the_child
    daemon = ContractDaemon.new { json_answer("rules" => []) }
    client = Litebackup::Client.new(socket_path: daemon.socket_path)
    client.backups.list.to_a
    reader, writer = IO.pipe
    pid = fork do
      reader.close
      begin
        client.backups.list.to_a
        writer.write("no error")
      rescue Litebackup::Error => e
        writer.write(e.code)
      end
      writer.close
      exit!(0)
    end
    writer.close
    Process.wait(pid)
    assert_equal("invalid_argument", reader.read)
    # The parent's connection is unaffected.
    assert_equal([], client.backups.list.to_a)
  ensure
    client&.close
    daemon&.close
  end
end

# Arguments the SDK checks or leaves out before anything is sent, by value
# rather than by truthiness.
class ArgumentTest < Minitest::Test
  include WorkingDirectory

  def test_zero_durations_and_defaults_are_left_out
    call = Litebackup::Internal::Wire.acquire("a.sqlite", timeout: 0, lock_timeout: 0.0, umask: 0)
    assert_equal({ "name" => "a.sqlite", "umask" => 0 }, call.body)
    assert_nil(call.timeout_seconds)
    assert_equal({ "name" => "a.sqlite" }, Litebackup::Internal::Wire.release("a.sqlite", timeout: 0).body)
    assert_equal({}, Litebackup::Internal::Wire.events_page(after_event_id: 0, wait: 0, limit: 0).query)
    assert_equal({}, Litebackup::Internal::Wire.shutdown(timeout: 0).body)
  end

  def test_an_empty_cursor_and_a_zero_limit
    assert_equal({ "limit" => "100" }, Litebackup::Internal::Wire.status(cursor: "").query)
    assert_equal("invalid_argument", assert_raises(Litebackup::Error) do
      Litebackup::Internal::Wire.status(limit: 0)
    end.code)
    assert_equal("invalid_argument",
                 assert_raises(Litebackup::Error) { Litebackup::Internal::Wire.databases_page(limit: 1001) }.code)
    assert_equal("invalid_argument", assert_raises(Litebackup::Error) do
      Litebackup::Internal::Wire.status(limit: true)
    end.code)
  end

  def test_a_zero_versions_limit_sends_nothing
    daemon = ContractDaemon.new { json_answer("versions" => [], "next_cursor" => nil) }
    Litebackup::Client.open(socket_path: daemon.socket_path) do |client|
      assert_empty(client.databases.versions("a.sqlite", limit: 0).to_a)
    end
    assert_empty(daemon.requests)
  ensure
    daemon&.close
  end

  def test_an_empty_api_key_is_no_credential
    environment = { Litebackup::Internal::API_KEY_ENVIRONMENT => JOIN_TOKEN }
    settings = Litebackup::Internal::Settings.new(api_key: "", session: nil, socket_path: "/tmp/x.sock",
                                                  binary_path: nil, launch: false, environment: environment)
    assert_equal("", settings.api_key)
    assert_equal("", settings.foreground_environment[Litebackup::Internal::API_KEY_ENVIRONMENT])
  end

  def test_a_zero_umask_is_sent_and_one_past_0777_is_denied
    assert_equal(0, Litebackup::Internal::Wire.restore("a.sqlite", "b.sqlite", umask: 0).body["umask"])
    assert_equal("invalid_argument",
                 assert_raises(Litebackup::Error) { Litebackup::Internal::Wire.restore("a", "b", umask: 0o1000) }.code)
    assert_equal("invalid_argument",
                 assert_raises(Litebackup::Error) { Litebackup::Internal::Wire.restore("a", "b", umask: -1) }.code)
  end

  def test_infinite_durations_are_denied
    error = assert_raises(Litebackup::Error) { Litebackup::Internal::Wire.release("a", timeout: Float::INFINITY) }
    assert_equal("invalid_argument", error.code)
  end

  def test_negative_and_non_numeric_durations_are_denied
    assert_equal("invalid_argument", assert_raises(Litebackup::Error) do
      Litebackup::Internal::Wire.release("a", timeout: -1)
    end.code)
    assert_equal("invalid_argument",
                 assert_raises(Litebackup::Error) { Litebackup::Internal::Wire.release("a", timeout: "5s") }.code)
    assert_equal("invalid_argument",
                 assert_raises(Litebackup::Error) { Litebackup::Internal::Wire.release("a", timeout: Float::NAN) }.code)
  end

  def test_paths_are_absolute_and_cleaned_lexically
    assert_equal(File.join(@working_directory, "b.sqlite"), Litebackup::Internal::Wire.absolute_path("a/../b.sqlite"))
    assert_equal(File.join(@working_directory, "a.sqlite"), Litebackup::Internal::Wire.absolute_path(Pathname.new("./a.sqlite")))
    assert_equal("/data/b.sqlite", Litebackup::Internal::Wire.absolute_path("/data//x/../b.sqlite"))
    # A ~ is a name, not the home directory.
    assert_equal(File.join(@working_directory, "~", "a.sqlite"), Litebackup::Internal::Wire.absolute_path("~/a.sqlite"))
    assert_equal("invalid_argument", assert_raises(Litebackup::Error) do
      Litebackup::Internal::Wire.absolute_path(7)
    end.code)
  end

  def test_utc_timestamps_omit_zero_fractions
    assert_equal("2026-11-15T09:30:00Z",
                 Litebackup::Internal::Wire.wire_time(Time.new(2026, 11, 15, 10, 30, 0, "+01:00")))
    assert_equal("2026-11-15T09:30:00.25Z", Litebackup::Internal::Wire.wire_time("2026-11-15T09:30:00.250Z"))
    assert_equal("invalid_argument",
                 assert_raises(Litebackup::Error) { Litebackup::Internal::Wire.wire_time("2026-11-15 09:30") }.code)
  end

  def test_a_name_and_a_prefix_together_are_denied_but_empty_strings_are_not_set
    assert_equal("invalid_argument",
                 assert_raises(Litebackup::Error) do
                   Litebackup::Internal::Wire.start_backup("a", name: "x", prefix: "y")
                 end.code)
    body = Litebackup::Internal::Wire.start_backup("a", name: "", prefix: "y", maximum_local_databases: 0).body
    assert_equal({ "path" => File.join(@working_directory, "a"), "name_prefix" => "y" }, body)
  end

  def test_page_limits_outside_1_to_1000_are_denied_before_sending
    daemon = ContractDaemon.new { json_answer({}) }
    Litebackup::Client.open(socket_path: daemon.socket_path) do |client|
      [0, 1001, -1].each do |limit|
        assert_equal("invalid_argument", assert_raises(Litebackup::Error) { client.databases.page(limit: limit) }.code)
        assert_equal("invalid_argument", assert_raises(Litebackup::Error) { client.session.status(limit: limit) }.code)
      end
    end
    assert_empty(daemon.requests)
  ensure
    daemon&.close
  end

  def test_stopping_with_an_empty_name_or_id_sends_nothing
    daemon = ContractDaemon.new { json_answer({}) }
    Litebackup::Client.open(socket_path: daemon.socket_path) do |client|
      assert_equal("invalid_argument", assert_raises(Litebackup::Error) { client.backups.stop("") }.code)
      assert_equal("invalid_argument", assert_raises(Litebackup::Error) { client.backups.stop_rule("") }.code)
    end
    assert_empty(daemon.requests)
  ensure
    daemon&.close
  end

  def test_the_umask_reads_from_proc_or_sets_and_restores_it
    previous = File.umask(0o027)
    assert_equal(0o027, Litebackup::Internal::Umask.current_umask)
    assert_equal(0o027, File.umask)
    path = File.join(@working_directory, "status")
    File.write(path, "Name:\t\xff\nUmask:\t0022\n".b)
    assert_equal(0o022, Litebackup::Internal::Umask.status_umask(path))
    File.write(path, "Name:\tx\n")
    assert_nil(Litebackup::Internal::Umask.status_umask(path))
  ensure
    File.umask(previous)
  end
end

class LaunchTest < Minitest::Test
  include WorkingDirectory

  def executable(path, script = "exit 0")
    FileUtils.mkdir_p(File.dirname(path))
    File.write(path, "#!/bin/sh\n#{script}\n")
    File.chmod(0o755, path)
    path
  end

  def environment(directory = @working_directory)
    { "PATH" => ENV.fetch("PATH", ""), "HOME" => directory, "XDG_RUNTIME_DIR" => File.join(directory, "run") }
  end

  def test_explicit_socket_never_launches
    Litebackup::Client.open(socket_path: File.join(@working_directory, "missing.sock"),
                            binary_path: "/bin/false") do |client|
      assert_equal("connection_failed", assert_raises(Litebackup::Error) { client.backups.list.to_a }.code)
    end
  end

  def test_binary_resolution_order
    on_path = File.join(@working_directory, "path")
    FileUtils.mkdir_p(on_path)
    home = File.join(@working_directory, "home")
    local = executable(File.join(home, ".local", "bin", "litebackup"))
    search = { "PATH" => on_path, "HOME" => home }
    assert_equal(local, Litebackup::Internal::Binary.litebackup_binary(search))
    found = executable(File.join(on_path, "litebackup"))
    assert_equal(found, Litebackup::Internal::Binary.litebackup_binary(search))
    override = executable(File.join(@working_directory, "opt", "litebackup"))
    explicit = executable(File.join(@working_directory, "explicit", "litebackup"))
    assert_equal(override, Litebackup::Internal::Binary.litebackup_binary(search.merge("LITEBACKUP_PATH" => override)))
    assert_equal(explicit,
                 Litebackup::Internal::Binary.litebackup_binary(search.merge("LITEBACKUP_PATH" => override), explicit))
    error = assert_raises(Litebackup::Error) do
      Litebackup::Internal::Binary.litebackup_binary("PATH" => File.join(@working_directory, "none"),
                                                     "HOME" => File.join(@working_directory, "nohome"))
    end
    assert_equal("binary_not_found", error.code)
    assert_includes(error.message, "cli.sh")
  end

  def test_the_plain_gem_bundles_no_binary
    return if File.exist?(Litebackup::Internal::Binary::BUNDLED_PATH)

    assert_nil(Litebackup::Internal::Binary.bundled_binary)
  end

  # A health probe never starts a process: with no daemon running, writer
  # readiness answers unavailable instead of launching one.
  def test_writer_ready_never_launches_the_daemon
    launch_file = File.join(@working_directory, "launched")
    binary = executable(File.join(@working_directory, "bin", "litebackup"), "touch #{launch_file}\nexit 1")
    Litebackup::Client.open(session: "probe", binary_path: binary, environment: environment) do |client|
      readiness = client.databases.writer_ready("main.sqlite")
      assert_equal([false, Litebackup::ReadinessReason::UNAVAILABLE], [readiness.ready, readiness.reason])
      assert_equal(Litebackup::ErrorCode::CONNECTION_FAILED, readiness.error.code)
      refute(client.databases.writer_ready?("main.sqlite"))
      refute_path_exists(launch_file)
    end
  end

  def test_missing_binary_is_reported_on_connect
    search = { "PATH" => @working_directory, "HOME" => @working_directory,
               "XDG_RUNTIME_DIR" => File.join(@working_directory, "run") }
    Litebackup::Client.open(session: "nobinary", environment: search) do |client|
      assert_equal("binary_not_found", assert_raises(Litebackup::Error) { client.connect }.code)
    end
  end

  def test_session_sockets
    missing = File.join(@working_directory, "client.json")
    runtime = { "XDG_RUNTIME_DIR" => "/run/user/7", "HOME" => @working_directory }
    assert_equal(["default", "/run/user/7/litebackup/default/client.sock"],
                 Litebackup::Internal::Paths.session_socket(nil, runtime, missing))
    assert_equal("jobs", Litebackup::Internal::Paths.session_socket(
      "", { "LITEBACKUP_SESSION" => "jobs", "XDG_RUNTIME_DIR" => "/r", "HOME" => @working_directory }, missing
    ).first)
    service = File.join(@working_directory, ".config", "litebackup")
    FileUtils.mkdir_p(service)
    File.write(File.join(service, "service.json"),
               JSON.generate("format" => 1, "runtime_directory" => "/var/run/litebackup-user"))
    assert_equal("/var/run/litebackup-user/web/client.sock",
                 Litebackup::Internal::Paths.session_socket("web", { "HOME" => @working_directory }, missing).last)
    system = File.join(@working_directory, "system.json")
    File.write(system,
               JSON.generate("format" => 1, "uid" => Process.uid, "runtime_directory" => "/run/litebackup"))
    assert_equal("/run/litebackup/web/client.sock",
                 Litebackup::Internal::Paths.session_socket("web", { "HOME" => @working_directory }, system).last)
    assert_raises(Litebackup::Error) { Litebackup::Internal::Paths.session_socket("Bad Name", {}, missing) }
  end

  def test_session_socket_denies_a_relative_home_or_temporary_directory
    missing = File.join(@working_directory, "client.json")
    error = assert_raises(Litebackup::Error) do
      Litebackup::Internal::Paths.session_socket(
        nil, { "HOME" => "user", "XDG_RUNTIME_DIR" => @working_directory }, missing
      )
    end
    assert_includes(error.message, "set HOME to an absolute directory")
    error = assert_raises(Litebackup::Error) do
      Litebackup::Internal::Paths.session_socket(nil, { "HOME" => @working_directory, "TMPDIR" => "tmp" }, missing)
    end
    assert_includes(error.message, "set XDG_RUNTIME_DIR or TMPDIR")
  end

  def test_unsupported_service_format
    system = File.join(@working_directory, "client.json")
    service = File.join(@working_directory, ".config", "litebackup", "service.json")
    FileUtils.mkdir_p(File.dirname(service))
    environment = { "HOME" => @working_directory, "XDG_RUNTIME_DIR" => @working_directory }
    [system, service].each do |path|
      ['{"runtime_directory":"/run/litebackup"}', '{"format":"1.10.0","uid":0,"runtime_directory":"/run/litebackup"}',
       '{"format":"1.12.0","runtime_directory":"/run/litebackup"}', '{"format":1}', "not JSON"].each do |content|
        File.write(path, content)
        error = assert_raises(Litebackup::Error) { Litebackup::Internal::Paths.session_socket(nil, environment, system) }
        assert_equal("invalid_argument", error.code)
        assert_includes(error.message, "start a fresh installation of Litebackup 2.0.0")
      end
      # A newer format is refused as newer whatever shape its other fields take.
      ['{"format":2,"uid":0,"runtime_directory":"/run/litebackup"}',
       '{"format":2,"runtime_directory":{"default":"/run/litebackup"}}',
       '{"format":2,"runtime_directories":["/run/litebackup"]}'].each do |content|
        File.write(path, content)
        error = assert_raises(Litebackup::Error) { Litebackup::Internal::Paths.session_socket(nil, environment, system) }
        assert_includes(error.message, "upgrade the SDK")
      end
      # A field a later release adds at this format is ignored.
      File.write(path, '{"format":1,"uid":0,"runtime_directory":"/run/litebackup","future":true}')
      Litebackup::Internal::Paths.session_socket(nil, environment, system)
      File.delete(path)
    end
  end

  def test_session_socket_denies_a_shared_runtime_directory
    shared = File.join(@working_directory, "litebackup-#{Process.uid}")
    Dir.mkdir(shared, 0o777)
    File.chmod(0o777, shared)
    error = assert_raises(Litebackup::Error) do
      environment = { "HOME" => @working_directory, "TMPDIR" => @working_directory }
      Litebackup::Internal::Paths.session_socket("web", environment, File.join(@working_directory, "none.json"))
    end
    assert_includes(error.message, "this user's alone")
  end

  def test_invite_credentials_are_denied_without_repeating_them
    [{ api_key: INVITE }, { environment: { Litebackup::Internal::API_KEY_ENVIRONMENT => INVITE } }].each do |arguments|
      error = assert_raises(Litebackup::Error) { Litebackup::Client.new(socket_path: "/tmp/x.sock", **arguments) }
      assert_equal("invalid_argument", error.code)
      assert_includes(error.message, "invite token")
      refute_includes(error.message, CREDENTIAL_SECRET)
    end
  end

  # A litebackup stand-in that appends its command and the
  # LITEBACKUP_API_KEY it got ("unset" without one) to a file.
  def credential_stand_in(directory)
    calls = File.join(directory, "calls")
    binary = executable(File.join(directory, "litebackup"),
                        "printf '%s %s\\n' \"$1\" \"${LITEBACKUP_API_KEY-unset}\" >> '#{calls}'")
    [binary, calls]
  end

  # Each connect: LITEBACKUP_API_KEY, the api_key argument, and what launch
  # got. Without either the daemon uses the key it saved, and an empty
  # api_key is no credential, whatever the variable holds.
  [
    [nil, JOIN_TOKEN, "launch #{JOIN_TOKEN}"],
    [JOIN_TOKEN, API_KEY, "launch #{API_KEY}"],
    [API_KEY, nil, "launch #{API_KEY}"],
    [nil, nil, "launch unset"],
    [JOIN_TOKEN, "", "launch "]
  ].each_with_index do |(variable, api_key, launched), index|
    define_method("test_launch_passes_the_credential_#{index}") do
      binary, calls = credential_stand_in(@working_directory)
      search = environment
      search[Litebackup::Internal::API_KEY_ENVIRONMENT] = variable unless variable.nil?
      Litebackup::Client.open(session: "unit", binary_path: binary, environment: search, api_key: api_key) do |client|
        assert_raises(Litebackup::Error) { client.connect }
      end
      assert_equal([launched], File.read(calls).lines(chomp: true))
    end
  end

  def test_foreground_backup_passes_the_api_key
    binary, calls = credential_stand_in(@working_directory)
    search = environment.merge(Litebackup::Internal::API_KEY_ENVIRONMENT => JOIN_TOKEN)
    Litebackup::Client.open(session: "unit", binary_path: binary, environment: search, api_key: API_KEY) do |client|
      client.backups.once(File.join(@working_directory, "app.sqlite"))
    end
    assert_equal(["backup #{API_KEY}"], File.read(calls).lines(chomp: true))
  end

  def test_launch_failed_carries_the_command_message
    arguments = File.join(@working_directory, "arguments")
    binary = executable(File.join(@working_directory, "litebackup"), <<~SCRIPT)
      echo "$@" > '#{arguments}'
      echo '{"event":"warning","code":"not_configured","message":"the server waits for setup"}' >&2
      echo '{"code":"unauthenticated","message":"this machine has not joined a server"}' >&2
      exit 1
    SCRIPT
    Litebackup::Client.open(session: "unit", binary_path: binary, environment: environment) do |client|
      error = assert_raises(Litebackup::Error) { client.connect }
      assert_equal("launch_failed", error.code)
      assert_equal("starting Litebackup failed: this machine has not joined a server", error.message)
    end
    assert_equal("launch --session unit --stdout-format json\n", File.read(arguments))
    assert_equal(["launch_failed", "plain text"], Litebackup::Internal::Launch.launch_denial("plain text\n"))
  end

  def test_a_launch_that_denies_a_new_credential_reports_drain_required
    message = "drain it first with litebackup drain, then change the key"
    binary = executable(File.join(@working_directory, "litebackup"),
                        "echo '{\"code\":\"drain_required\",\"message\":\"#{message}\"}' >&2\nexit 1")
    Litebackup::Client.open(session: "unit", binary_path: binary, environment: environment) do |client|
      error = assert_raises(Litebackup::Error) { client.connect }
      assert_equal("drain_required", error.code)
      assert_equal("starting Litebackup failed: #{message}", error.message)
    end
  end

  def pid_alive?(pid)
    Process.kill(0, pid)
    true
  rescue Errno::ESRCH
    false
  end

  def started_pid(pid_file)
    500.times do
      text = File.exist?(pid_file) ? File.read(pid_file).strip : ""
      return text.to_i unless text.empty?

      sleep(0.01)
    end
    flunk("the job did not start")
  end

  # A litebackup stub that writes its PID and sleeps, optionally ignoring SIGTERM.
  def sleeping_binary(ignore_term: false)
    pid_file = File.join(@working_directory, "job.pid")
    trap = ignore_term ? "trap '' TERM\n" : ""
    body = ignore_term ? "while :; do sleep 0.05; done" : "exec sleep 30"
    [executable(File.join(@working_directory, "litebackup"), "#{trap}echo $$ > '#{pid_file}'\n#{body}"), pid_file]
  end

  def test_once_on_a_closed_client_starts_nothing
    binary, pid_file = sleeping_binary
    client = Litebackup::Client.new(session: "jobs", binary_path: binary, environment: environment)
    client.close
    assert_equal("closed", assert_raises(Litebackup::Error) { client.backups.once("app.sqlite") }.code)
    refute_path_exists(pid_file)
  end

  def test_close_ends_a_running_foreground_backup
    binary, pid_file = sleeping_binary
    client = Litebackup::Client.new(session: "jobs", binary_path: binary, environment: environment)
    backing_up = Thread.new do
      client.backups.once("app.sqlite")
    rescue Litebackup::Error => e
      e
    end
    pid = started_pid(pid_file)
    client.close
    assert(backing_up.join(5))
    assert_equal("closed", backing_up.value.code)
    refute(pid_alive?(pid))
  end

  def test_once_stops_after_its_timeout_and_grace
    Litebackup::Internal::Foreground.deadline_grace_seconds = 0.2
    Litebackup::Internal::Foreground.stop_grace_seconds = 0.2
    binary, pid_file = sleeping_binary(ignore_term: true)
    Litebackup::Client.open(session: "jobs", binary_path: binary, environment: environment) do |client|
      assert_equal("timeout", assert_raises(Litebackup::Error) { client.backups.once("app.sqlite", timeout: 0.1) }.code)
    end
    refute(pid_alive?(File.read(pid_file).to_i))
  ensure
    Litebackup::Internal::Foreground.deadline_grace_seconds = Litebackup::Internal::Wire::DEADLINE_GRACE_SECONDS
    Litebackup::Internal::Foreground.stop_grace_seconds = Litebackup::Internal::Foreground::STOP_GRACE_SECONDS
  end

  def test_once_returns_with_open_child_output
    binary = executable(File.join(@working_directory, "litebackup"), "sleep 30 &\nexit 0")
    started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    Litebackup::Client.open(session: "jobs", binary_path: binary, environment: environment) do |client|
      client.backups.once("app.sqlite")
    end
    assert_operator(Process.clock_gettime(Process::CLOCK_MONOTONIC) - started, :<, 5)
  end

  def test_a_failed_job_lists_every_file_diagnostic_once
    script = <<~SCRIPT
      echo 'log line' >&2
      echo '{"code":"busy","message":"a.sqlite is written by worker-2"}' >&2
      echo '{"code":"busy","message":"a.sqlite is written by worker-2"}' >&2
      echo '{"code":"busy","message":"b.sqlite is written by worker-3"}' >&2
      echo '{"code":"busy","message":"2 databases were not backed up"}' >&2
      exit 1
    SCRIPT
    binary = executable(File.join(@working_directory, "litebackup"), script)
    Litebackup::Client.open(session: "jobs", binary_path: binary, environment: environment) do |client|
      error = assert_raises(Litebackup::Error) { client.backups.once("app.sqlite") }
      assert_equal("busy", error.code)
      assert_equal("2 databases were not backed up\na.sqlite is written by worker-2\nb.sqlite is written by worker-3",
                   error.message)
    end
  end

  def test_once_sends_its_command_line
    arguments = File.join(@working_directory, "arguments")
    binary = executable(File.join(@working_directory, "litebackup"), "echo \"$@\" > '#{arguments}'")
    Litebackup::Client.open(session: "jobs", binary_path: binary, environment: environment) do |client|
      client.backups.once("data/app.sqlite", prefix: "app", durability: "bucket", timeout: 1.5)
    end
    assert_equal("backup --stdout-format json --durability bucket --session jobs --timeout 1500ms -- " \
                 "#{@working_directory}/data/app.sqlite app/\n", File.read(arguments))
  end
end

class ReleaseTest < Minitest::Test
  FIXTURE_KEY_ID = "01a21b80-c106-7d2a-ab03-c305fbb7d46f"
  FIXTURE_KEYS = { FIXTURE_KEY_ID => "iUAcapVFbnp7ojjxLMff2rnx4XZR5wLfLhnjoJY1hhI" }.freeze

  def metadata(name)
    File.read(File.join(CONTRACT_ROOT, "binary", name))
  end

  def test_release_with_default_keys
    release = Litebackup::Internal::Release.find_release(metadata("package-metadata-2.1.2.json"))
    assert_equal("2.1.2", release.version)
    assert_raises(Litebackup::Internal::Release::SignatureError) do
      Litebackup::Internal::Release.find_release(metadata("package-metadata-2.1.2-tampered.json"))
    end
  end

  def test_release_metadata
    signed_metadata = metadata("package-metadata.json")
    release = Litebackup::Internal::Release.find_release(signed_metadata, version: "1.8.0", keys: FIXTURE_KEYS)
    assert_equal("1.8.0", release.version)
    assert_equal("litebackup-linux-amd64", release.file("litebackup-linux-amd64").filename)
    assert_raises(Litebackup::Internal::Release::NotListed) { release.file("missing") }
    tampered_metadata = metadata("package-metadata-tampered.json")
    assert_raises(Litebackup::Internal::Release::SignatureError) do
      Litebackup::Internal::Release.find_release(tampered_metadata, version: "1.8.0", keys: FIXTURE_KEYS)
    end
    assert_raises(Litebackup::Internal::Release::NotListed) do
      Litebackup::Internal::Release.find_release(signed_metadata, version: "9.9.9", keys: FIXTURE_KEYS)
    end
    assert_raises(Litebackup::Internal::Release::SignatureError) do
      wrong_keys = { FIXTURE_KEY_ID => "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo" }
      Litebackup::Internal::Release.find_release(signed_metadata, version: "1.8.0", keys: wrong_keys)
    end
    assert_raises(Litebackup::Internal::Release::SignatureError) do
      Litebackup::Internal::Release.find_release(signed_metadata, version: "1.8.0")
    end
  end
end

# An adapter whose handles are never used.
class UnusedAdapter
  include Litebackup::Adapter

  def open(path)
    path
  end

  def close(_handle); end
end

# The 2.0 calls whose behavior lives in the SDK: watch filters, try_acquire,
# a bucket sync's wait, and blocks a call needs.
class ClientCallTest < Minitest::Test
  include ContractDaemons

  def teardown
    Litebackup::Internal::Timing.reset
    super
  end

  def database_answer(server_version, bucket_version)
    { "name" => "a.sqlite", "path" => "/data/a.sqlite", "role" => "origin", "state" => "synced",
      "synced_server" => { "version" => server_version }, "synced_bucket" => { "version" => bucket_version } }
  end

  def event_answer(id, type, name)
    { "id" => id, "type" => type, "name" => name, "time" => "2026-12-07T10:00:00Z" }
  end

  def test_watch_yields_only_the_wanted_types_and_name_and_moves_past_the_rest
    pages = [
      { "events" => [event_answer(1, "restored", "a.sqlite"), event_answer(2, "restored", "b.sqlite"),
                     event_answer(3, "released", "a.sqlite")], "next_event_id" => 3 },
      { "events" => [event_answer(4, "restored", "a.sqlite")], "next_event_id" => 4 }
    ]
    daemon = start_daemon { json_answer(pages.shift || { "events" => [], "next_event_id" => 4 }) }
    client = client_to(daemon)
    events = client.events.watch(types: [Litebackup::EventType::RESTORED], name: "a.sqlite").first(2)
    assert_equal([1, 4], events.map(&:id))
    assert(events.all? { |event| event.type?(Litebackup::EventType::RESTORED) })
    # The second poll starts past event 3, which was left out.
    assert_equal([nil, "3"], daemon.requests.map { |received| received.query["after_event_id"] })
  ensure
    client&.close
  end

  def test_try_acquire_is_nil_while_another_machine_holds_the_lock
    daemon = start_daemon { json_answer({ "code" => "lock_unavailable", "message" => "held" }, 409) }
    client = client_to(daemon)
    assert_nil(client.databases.try_acquire("a.sqlite"))
    error = assert_raises(Litebackup::Error) { client.databases.acquire("a.sqlite") }
    assert_equal(Litebackup::ErrorCode::LOCK_UNAVAILABLE, error.code)
  ensure
    client&.close
  end

  def test_try_acquire_raises_every_further_error
    daemon = start_daemon { json_answer({ "code" => "not_found", "message" => "no database" }, 404) }
    client = client_to(daemon)
    error = assert_raises(Litebackup::Error) { client.databases.try_acquire("a.sqlite", require_existing: true) }
    assert_equal(Litebackup::ErrorCode::NOT_FOUND, error.code)
  ensure
    client&.close
  end

  def test_a_bucket_sync_reads_the_status_until_the_bucket_holds_the_synced_version
    Litebackup::Internal::Timing.bucket_durability_poll_seconds = 0.01
    bucket_versions = [2, 3]
    daemon = start_daemon do |received|
      next json_answer(database_answer(3, 1)) if received.path == "/v1/databases/sync"

      json_answer(database_answer(3, bucket_versions.shift || 3))
    end
    client = client_to(daemon)
    status = client.databases.sync("a.sqlite", durability: Litebackup::Durability::BUCKET)
    assert_equal(3, status.synced_bucket.version)
    assert_equal(%w[/v1/databases/sync /v1/databases/get /v1/databases/get], daemon.requests.map(&:path))
    # Durability is the SDK's wait, never sent to the daemon.
    assert_equal({ "name" => "a.sqlite" }, daemon.requests.first.json)
  ensure
    client&.close
  end

  def test_a_bucket_sync_past_its_timeout_raises_timeout
    Litebackup::Internal::Timing.bucket_durability_poll_seconds = 0.01
    daemon = start_daemon { json_answer(database_answer(3, 1)) }
    client = client_to(daemon)
    error = assert_raises(Litebackup::Error) do
      client.databases.sync("a.sqlite", durability: Litebackup::Durability::BUCKET, timeout: 0.1)
    end
    assert_equal(Litebackup::ErrorCode::TIMEOUT, error.code)
  ensure
    client&.close
  end

  def test_a_server_sync_returns_without_waiting_and_none_is_denied
    daemon = start_daemon { json_answer(database_answer(3, 1)) }
    client = client_to(daemon)
    assert_equal(3, client.databases.sync("a.sqlite").synced_server.version)
    assert_equal(1, daemon.requests.length)
    error = assert_raises(Litebackup::Error) do
      client.databases.sync("a.sqlite", durability: Litebackup::Durability::NONE)
    end
    assert_equal(Litebackup::ErrorCode::INVALID_ARGUMENT, error.code)
  ensure
    client&.close
  end

  # Each status read of a bucket sync gets only the time left, so one that
  # does not answer cannot keep the call past its timeout.
  def test_a_bucket_sync_bounds_each_status_read_to_the_time_left
    Litebackup::Internal::Timing.bucket_durability_poll_seconds = 0.01
    daemon = start_daemon do |received|
      next json_answer(database_answer(3, 1)) if received.path == "/v1/databases/sync"

      sleep(2)
      json_answer(database_answer(3, 3))
    end
    client = client_to(daemon)
    started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    error = assert_raises(Litebackup::Error) do
      client.databases.sync("a.sqlite", durability: Litebackup::Durability::BUCKET, timeout: 0.3)
    end
    assert(error.code?(Litebackup::ErrorCode::TIMEOUT), error.inspect)
    assert_operator(Process.clock_gettime(Process::CLOCK_MONOTONIC) - started, :<, 1.5)
  ensure
    client&.close
  end

  # A daemon that repeats a page's cursor, or sends an empty one, ends the list.
  def test_lists_stop_on_a_repeated_or_empty_cursor
    pages = [{ "databases" => [database_answer(1, 1)], "next_cursor" => "a.sqlite" },
             { "databases" => [database_answer(1, 1)], "next_cursor" => "a.sqlite" }]
    daemon = start_daemon { json_answer(pages.shift || { "databases" => [], "next_cursor" => "never" }) }
    client = client_to(daemon)
    assert_equal(2, client.databases.list.to_a.length)
    assert_equal(2, daemon.requests.length)
    assert_nil(Litebackup::Internal::Wire.following_cursor("", nil))
    assert_nil(Litebackup::Internal::Wire.following_cursor("b", "b"))
    assert_equal("c", Litebackup::Internal::Wire.following_cursor("c", "b"))
  ensure
    client&.close
  end

  def test_arguments_checked_before_sending
    daemon = start_daemon { json_answer("events" => [], "next_event_id" => 0) }
    client = client_to(daemon)
    [
      -> { client.events.page(after: 3, cursor: "4") },
      -> { client.events.page(cursor: "not an event") },
      -> { client.databases.versions("a.sqlite", limit: -1) },
      -> { client.events.watch(types: [:released]) },
      -> { client.databases.writer_ready("a.sqlite", minimum_lease: -1) },
      -> { client.databases.writer_ready?("a.sqlite", timeout: -0.5) }
    ].each do |call|
      assert(assert_raises(Litebackup::Error, &call).code?(Litebackup::ErrorCode::INVALID_ARGUMENT))
    end
    assert_empty(daemon.requests)
    client.events.page(cursor: "4")
    assert_equal({ "after_event_id" => "4" }, daemon.requests.last.query)
  ensure
    client&.close
  end

  # A writer readiness call waiting for another thread's connect gives up at its
  # timeout and answers unavailable.
  def test_writer_ready_waits_on_another_connect_only_until_its_timeout
    daemon = start_daemon { json_answer("name" => "a.sqlite", "ready" => true, "lease_remaining_millis" => 60_000) }
    client = client_to(daemon)
    connection = client.instance_variable_get(:@connection)
    connection.instance_variable_get(:@connect_lock).lock
    started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    readiness = client.databases.writer_ready("a.sqlite", timeout: 0.2)
    assert_operator(Process.clock_gettime(Process::CLOCK_MONOTONIC) - started, :<, 1)
    assert_equal(Litebackup::ReadinessReason::UNAVAILABLE, readiness.reason)
    assert(readiness.error.code?(Litebackup::ErrorCode::TIMEOUT))
    connection.instance_variable_get(:@connect_lock).unlock
    assert(client.databases.writer_ready?("a.sqlite"))
  ensure
    client&.close
  end

  def test_a_lease_or_use_without_a_block_raises_argument_error
    client = Litebackup::Client.new(socket_path: "/nonexistent/client.sock")
    pool = client.databases.pool(UnusedAdapter.new)
    assert_raises(ArgumentError) { pool.lease("a.sqlite") }
    assert_raises(ArgumentError) { pool.use("a.sqlite") }
  ensure
    pool&.close
    client&.close
  end
end
