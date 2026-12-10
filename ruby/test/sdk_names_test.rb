# frozen_string_literal: true

require_relative "test_helper"

# Checks the Ruby SDK against testdata/contract/names/sdk-names.json, the
# names every SDK shares. Ruby spells operations as Python does.
class SDKNamesTest < Minitest::Test
  SDK_NAMES = JSON.parse(File.read(File.join(CONTRACT_ROOT, "names", "sdk-names.json")))

  # failover.* operations are methods of the handle failovers.start returns.

  def test_shared_operation_methods
    client = Litebackup::Client.new(socket_path: "/nonexistent/client.sock")
    SDK_NAMES["operations"].each do |entry|
      group, method_name = entry["operation"].split(".")
      if group == "failover"
        assert(Litebackup::Failover.public_method_defined?(method_name), "Failover##{method_name}")
        next
      end
      assert_respond_to(client.public_send(group), method_name, entry["operation"])
    end
  ensure
    client&.close
  end

  def test_shared_type_exports
    SDK_NAMES["types"].each do |type_name|
      assert(Litebackup.const_defined?(type_name, false), type_name)
    end
  end

  # Whether a name in sdk-names.json notation exists: Type.name is a public
  # instance method of Litebackup::Type, and a bare name a public constant.
  def name_defined?(name)
    type_name, method_name = name.split(".", 2)
    return Litebackup.constants(false).include?(type_name.to_sym) if method_name.nil?
    return false unless Litebackup.constants(false).include?(type_name.to_sym)

    Litebackup.const_get(type_name, false).public_method_defined?(method_name)
  end

  # Ruby's own spelling of each concept another language spells its way.
  def test_spellings
    SDK_NAMES["spellings"].each do |entry|
      name = entry.fetch("ruby")
      next if name.nil?

      assert(name_defined?(name), "#{entry["concept"]}: #{name}")
    end
  end

  # The 1.x names sdk-names.json lists for Ruby are gone, with no aliases.
  def test_listed_removed_names
    SDK_NAMES["removed"].fetch("ruby").each { |name| refute(name_defined?(name), name) }
  end

  # The 1.x names are gone, with no aliases.
  def test_removed_names
    client = Litebackup::Client.new(socket_path: "/nonexistent/client.sock")
    refute_respond_to(client, :rules)
    refute_respond_to(client, :client_version)
    refute_respond_to(client, :call)
    refute_respond_to(client, :send_call)
    refute_respond_to(client.databases, :all)
    refute_respond_to(client.databases, :all_versions)
    %i[Models Wire Transport Launch Binary Paths Release Credential Umask Foreground Group Rules SpecErrorCodes
       EXPORTED_MODELS BINARY_PATH_ENVIRONMENT API_KEY_ENVIRONMENT SYSTEM_CONFIGURATION_PATH
       DEFAULT_CLEANUP_TIMEOUT].each do |name|
      # constants lists public constants only.
      refute_includes(Litebackup.constants(false), name)
    end
    %i[binary install_command session_socket invalid_argument raise_together report_warning].each do |name|
      refute_respond_to(Litebackup, name)
    end
    %i[event_wait_seconds confirmation_limit_seconds].each { |knob| refute_respond_to(Litebackup::Failover, knob) }
    %i[check_seconds offload_idle_close_seconds].each { |knob| refute_respond_to(Litebackup::Pool, knob) }
    %i[Settings LeaseSettings Entry].each { |name| refute_includes(Litebackup::Pool.constants(false), name) }
  ensure
    client&.close
  end

  # Every code the spec generates is an ErrorCode, and every closed set's
  # values are its constants.
  def test_closed_sets
    spec_codes = Litebackup.const_get(:SpecErrorCodes)
    spec_codes.constants.each do |name|
      assert_equal(spec_codes.const_get(name), Litebackup::ErrorCode.const_get(name), name.to_s)
    end
    assert_equal(Litebackup::Internal::Models::EventType::ALL.sort, Litebackup::EventType::ALL.sort)
    reasons = Litebackup::Internal::Models::ReadinessReason::ALL + %w[unknown_role unavailable]
    assert_equal(reasons.sort, Litebackup::ReadinessReason::ALL.sort)
    [Litebackup::Role, Litebackup::DatabaseState, Litebackup::Durability, Litebackup::WriteProtection,
     Litebackup::WatchMethod, Litebackup::EventType, Litebackup::ReadinessReason,
     Litebackup::AcquireDecision].each do |set|
      values = (set.constants - [:ALL]).map { |name| set.const_get(name) }
      assert_equal(values.sort, set::ALL.sort, set.name)
      assert(values.all?(&:frozen?), set.name)
    end
  end
end
