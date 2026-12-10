# frozen_string_literal: true

require_relative "test_helper"
require "fileutils"
require "litebackup/integrations/sqlite3"

# Runs the README's "Back up an app's database" example against the fake daemon.
class ReadmeTest < Minitest::Test
  include WorkingDirectory

  README = File.expand_path("../README.md", __dir__)

  def example(heading)
    text = File.read(README)
    section = text[/^## #{Regexp.escape(heading)}\n(.*?)(?=^## )/m, 1]
    section[/^```ruby\n(.*?)^```/m, 1]
  end

  def test_back_up_an_apps_database_example
    rule = { "id" => "rule-1", "path" => File.join(@working_directory, "data", "app.sqlite"), "name" => "",
             "name_prefix" => "", "watch" => "inotify", "maximum_local_databases" => 0,
             "offload_durability" => "server", "offload_rollback_journal" => false, "failover" => false }
    daemon = ContractDaemon.new { [200, "application/json", JSON.generate(rule)] }
    source = example("Back up an app's database")
    refute_nil(source)
    # The example connects to the default session's daemon; the test points it at the fake one.
    connection = "Litebackup::Client.open(socket_path: #{daemon.socket_path.inspect}) do"
    runnable = source.sub("Litebackup::Client.open do", connection)
    refute_equal(source, runnable)
    output, = capture_io { Object.new.instance_eval(runnable) }

    assert_equal("rule-1 \n", output)
    request = daemon.requests.fetch(0)
    assert_equal("/v1/backup-rules/start", request.path)
    assert_equal(File.join(@working_directory, "data", "app.sqlite"), request.json["path"])
  ensure
    daemon&.close
  end
end
