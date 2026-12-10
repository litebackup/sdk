# frozen_string_literal: true

require "json"
require "pathname"
require "uri"

module Litebackup
  module Internal
    # Request building and answer decoding, apart from the transport: every
    # operation is a method returning a Call, the request to send and how to
    # decode its answer.
    module Wire
      SDK_VERSION_HEADER = "Litebackup-SDK-Version"
      CLIENT_VERSION_HEADER = "litebackup-client-version"
      REQUEST_ID_HEADER = "litebackup-request-id"
      SDK_VERSION_VALUE = "ruby/#{VERSION}".freeze
      # Litebackup 2.0.0, which works with no 1.x peer; a daemon older than it
      # is a 1.x daemon.
      FIRST_VERSION = "2.0.0"
      # Added to a call's server-side timeout for its client-side deadline, so
      # the daemon's own timeout answer arrives first.
      DEADLINE_GRACE_SECONDS = 30.0
      EVENT_WAIT_SECONDS = 30.0
      FIRST_RETRY_SECONDS = 0.25
      MAXIMUM_RETRY_SECONDS = 10.0
      # The longest backup latency a rule may set: a day.
      MAXIMUM_LATENCY_SECONDS = 86_400
      # The lease writer readiness asks for unless minimum_lease says otherwise;
      # the daemon's default, so it is not sent.
      DEFAULT_MINIMUM_LEASE_SECONDS = 5.0
      # How long writer readiness waits for the daemon unless timeout says otherwise.
      DEFAULT_READINESS_TIMEOUT_SECONDS = 0.5
      # Limits one answer.
      RESPONSE_LIMIT = 64 << 20
      JOURNAL_MODE_ROLLBACK = "rollback"
      # The durabilities an acquire, a release, an offload, a sync, a lease, and
      # a backup's offload accept; none is a shutdown's alone.
      SAVED_DURABILITIES = [Durability::SERVER, Durability::BUCKET].freeze

      # One request and how to decode its answer. timeout_seconds is the
      # server-side timeout, which the client waits for plus
      # DEADLINE_GRACE_SECONDS; answer_deadline_seconds replaces that deadline,
      # as a failover's role confirmation limit does.
      Call = Data.define(:http_method, :path, :query, :body, :timeout_seconds, :decoder, :answer_deadline_seconds) do
        def self.get(path, query = {}, decoder:, timeout_seconds: nil)
          new(http_method: "GET", path: path, query: query, body: nil, timeout_seconds: timeout_seconds,
              decoder: decoder, answer_deadline_seconds: nil)
        end

        def self.post(path, body, decoder:, timeout_seconds: nil)
          new(http_method: "POST", path: path, query: {}, body: body, timeout_seconds: timeout_seconds,
              decoder: decoder, answer_deadline_seconds: nil)
        end

        def target
          query.empty? ? path : "#{path}?#{URI.encode_www_form(query)}"
        end

        def deadline_seconds
          return answer_deadline_seconds unless answer_deadline_seconds.nil?

          timeout_seconds.nil? ? nil : timeout_seconds + DEADLINE_GRACE_SECONDS
        end

        def encoded_body
          body.nil? ? nil : JSON.generate(body)
        end
      end

      # A page of the event log: the events, and next_event_id to pass as
      # after_event_id.
      EventPage = Data.define(:events, :next_event_id)
      # A page of replicas.
      ReplicaPage = Data.define(:prefixes, :replicas, :next_cursor)

      module_function

      # A decoder into a result.
      def result(result_class)
        ->(value) { result_class.from_wire(value) }
      end

      # A decoder of a JSON object's fields, each by its ResultDecoding decoding.
      def fields(decodings)
        lambda do |value|
          raise TypeError, "expected an object, got #{value.class}" unless value.is_a?(Hash)

          decodings.to_h { |field, decoding| [field, ResultDecoding.decode(decoding, value[field.to_s])] }
        end
      end

      # A decoder of a list page into a Page of result_class.
      def page(result_class, items_key)
        decode = fields(items_key => [:results, result_class], next_cursor: :label)
        lambda do |value|
          decoded = decode.call(value)
          Page.new(items: decoded.fetch(items_key), next_cursor: decoded.fetch(:next_cursor))
        end
      end

      NOTHING = ->(_value) {}

      # Decodes an answer, raising Error for anything but 200.
      def decode_answer(call, status, body, header_request_id = "")
        raise response_error(status, body, header_request_id) unless status == 200

        begin
          call.decoder.call(JSON.parse(body.dup.force_encoding(Encoding::UTF_8)))
        rescue JSON::ParserError, TypeError => e
          raise Internal.error(ErrorCode::INVALID_RESPONSE, "decoding #{call.path}: #{e.message}", status: status)
        end
      end

      # A non-200 answer: a JSON object's code, message, request_id, field, and
      # remaining fields that are not null, or http_<status> with the text. Any
      # JSON object, with a code or without one, gives its request_id and
      # field. The request ID is the body's, else the Litebackup-Request-ID
      # header's, else none; an empty one is none.
      def response_error(status, body, header_request_id = "")
        header_id = header_request_id.to_s.empty? ? nil : header_request_id
        text = body.dup.force_encoding(Encoding::UTF_8).scrub
        fallback = Internal.error("http_#{status}", text.strip, status: status, request_id: header_id)
        begin
          decoded = JSON.parse(text)
        rescue JSON::ParserError
          return fallback
        end
        return fallback unless decoded.is_a?(Hash)

        # A member whose value is null is absent.
        decoded = decoded.compact
        code = decoded.delete("code")
        message = decoded.delete("message")
        body_id = decoded.delete("request_id")
        field = decoded.delete("field")
        request_id = body_id.is_a?(String) && !body_id.empty? ? body_id : header_id
        field = nil unless field.is_a?(String)
        unless code.is_a?(String) && !code.empty?
          text = message.is_a?(String) ? message : fallback.message
          return Internal.error("http_#{status}", text, status: status, request_id: request_id, field: field)
        end

        Internal.error(code, message.is_a?(String) ? message : "", status: status, request_id: request_id,
                                                                   field: field, rule: saved_rule(decoded["rule"]),
                                                                   attributes: decoded)
      end

      # The rule a rule_exists answer carries, or nil.
      def saved_rule(value)
        value.is_a?(Hash) ? BackupRule.from_wire(value) : nil
      rescue TypeError
        nil
      end

      # Orders dotted numeric versions, ignoring any -suffix; parts that are not
      # numbers count as zero.
      def compare_versions(left, right)
        parts = lambda { |version|
          version.split("-", 2).first.to_s.split(".").map do |part|
            part.match?(/\A\d+\z/) ? part.to_i : 0
          end
        }
        left_parts = parts.call(left)
        right_parts = parts.call(right)
        length = [left_parts.length, right_parts.length].max
        left_parts.fill(0, left_parts.length...length) <=> right_parts.fill(0, right_parts.length...length)
      end

      # Refuses a daemon older than MINIMUM_DAEMON_VERSION, saying how to replace it.
      # sent says the refused answer was to a call the daemon received, which it
      # may have carried out.
      def check_daemon_version(daemon_version, session, sent: false)
        return if !daemon_version.empty? && compare_versions(daemon_version, MINIMUM_DAEMON_VERSION) >= 0

        reported = daemon_version.empty? ? "does not report its version" : "is version #{daemon_version}"
        acted = sent ? "The request was sent, and the daemon may have acted on it. " : ""
        # A 1.x daemon cannot be upgraded in place: 2.0.0 reads nothing 1.x wrote.
        fresh_install = ""
        if !daemon_version.empty? && compare_versions(daemon_version, FIRST_VERSION).negative?
          fresh_install = "Litebackup 2.0.0 does not work with 1.x daemons and does not " \
                          "upgrade data written by 1.x, so start a fresh installation. "
        end
        drain = session ? "litebackup drain --session #{session}" : "litebackup drain"
        raise Internal.error(
          ErrorCode::DAEMON_UNSUPPORTED,
          "the litebackup daemon #{reported}, and this SDK needs #{MINIMUM_DAEMON_VERSION} or later. " \
          "#{acted}#{fresh_install}" \
          "Upgrade the server and all clients together. First stop the daemon with `#{drain}`, " \
          "or stop the service if `litebackup install service` runs it; " \
          "then install litebackup #{MINIMUM_DAEMON_VERSION} on the server and all clients " \
          "and restart them"
        )
      end

      # The connect probe every SDK sends.
      def connect_probe
        Call.get("/v1/status/get", { "limit" => "1" }, decoder: NOTHING)
      end

      # Whether an optional argument holds something: not nil and not "".
      def supplied?(value)
        !value.nil? && value != ""
      end

      # A path as text: a String, or anything with to_path, such as a Pathname.
      def path_text(source)
        return source if source.is_a?(String)
        return source.to_path if source.respond_to?(:to_path)

        raise Internal.invalid_argument("expected a path, got #{source.class}")
      end

      # Resolves a path against the working directory and cleans it lexically;
      # the daemon needs absolute paths. A ~ is a name like any other.
      def absolute_path(source)
        path = path_text(source)
        path = File.join(Dir.pwd, path) unless path.start_with?("/")
        Pathname.new(path).cleanpath.to_s
      end

      # A duration in seconds, or nil when unset or zero, so the daemon's
      # default applies. Durations are seconds as a Numeric, such as 90 or 1.5,
      # or an ActiveSupport::Duration.
      def seconds(duration, name)
        duration_seconds = duration_seconds(duration, name)
        duration_seconds&.zero? ? nil : duration_seconds
      end

      # A duration in seconds, zero included, or nil when unset.
      def duration_seconds(duration, name)
        return nil if duration.nil?
        unless duration.is_a?(Numeric)
          raise Internal.invalid_argument("#{name} must be a number of seconds, got #{duration.class}")
        end

        duration_seconds = duration.to_f
        if duration_seconds.negative? || duration_seconds.nan?
          raise Internal.invalid_argument("#{name} must not be negative")
        end
        raise Internal.invalid_argument("#{name} must be finite") if duration_seconds.infinite?

        duration_seconds
      end

      def millis(duration_seconds)
        duration_seconds.nil? ? nil : (duration_seconds * 1000).round
      end

      # UTC with Z, fractional seconds only when they are not zero.
      def wire_time(time)
        time = parse_time(time) if time.is_a?(String)
        time = time.to_time if !time.is_a?(Time) && time.respond_to?(:to_time)
        raise Internal.invalid_argument("expected a Time, got #{time.class}") unless time.is_a?(Time)

        utc = time.getutc
        text = utc.strftime("%Y-%m-%dT%H:%M:%S")
        text += ".#{format("%09d", utc.nsec).sub(/0+\z/, "")}" unless utc.nsec.zero?
        "#{text}Z"
      end

      def parse_time(text)
        Time.iso8601(text)
      rescue ArgumentError
        raise Internal.invalid_argument("expected an ISO 8601 time with its zone, got #{text.inspect}")
      end

      # A request body without its unset fields: nil, false, and "" are left out.
      def compact_body(fields)
        fields.reject { |_key, value| value.nil? || value == false || value == "" }
      end

      # A page limit the daemon accepts: a whole number from 1 to 1000.
      def page_limit(limit)
        unless limit.is_a?(Integer) && limit.between?(1, 1000)
          raise Internal.invalid_argument("the limit must be a whole number from 1 to 1000")
        end

        limit.to_s
      end

      def summary
        Call.get("/v1/status/get-summary", {}, decoder: result(StatusSummary))
      end

      # A status page; cursor is the last page's next_cursor.
      def status(cursor: nil, limit: 100)
        Call.get("/v1/status/get", page_query(cursor, limit), decoder: result(Status))
      end

      # The cursor of the page after one read with cursor, or nil when the
      # list ends: next_cursor is nil or empty, or repeats cursor, so a daemon
      # that repeats a cursor cannot make a list loop.
      def following_cursor(next_cursor, cursor)
        next_cursor.nil? || next_cursor == "" || next_cursor == cursor ? nil : next_cursor
      end

      # A list page's query: its cursor, when there is one, and its limit.
      def page_query(cursor, limit)
        query = { "limit" => page_limit(limit) }
        query["cursor"] = cursor.to_s if supplied?(cursor)
        query
      end

      def databases_page(cursor: nil, limit: 100)
        Call.get("/v1/databases/list", page_query(cursor, limit), decoder: page(DatabaseStatus, :databases))
      end

      def database(name)
        Call.get("/v1/databases/get", { "name" => name }, decoder: result(DatabaseStatus))
      end

      def sync(name)
        Call.post("/v1/databases/sync", { "name" => name }, decoder: result(DatabaseStatus))
      end

      # Refuses a durability other than server and bucket; nil is the default.
      def check_durability(durability, what)
        return if durability.nil? || SAVED_DURABILITIES.include?(durability)

        raise Internal.invalid_argument("#{what} must be server or bucket, got #{durability.inspect}")
      end

      # Checks an offload durability and returns it, or nil for the daemon's
      # default, server.
      def offload_durability_choice(durability)
        check_durability(durability, "offload durability")
        durability == Durability::SERVER ? nil : durability
      end

      def offload(name, durability: nil)
        check_durability(durability, "an offload's durability")
        Call.post("/v1/databases/offload", { "name" => name }.merge(compact_body("durability" => durability)),
                  decoder: result(DatabaseStatus))
      end

      def writer(name)
        Call.get("/v1/databases/get-writer", { "name" => name }, decoder: result(Writer))
      end

      # Whether this machine may take a write now. minimum_lease_seconds is
      # sent unless it is nil, for the daemon's default.
      def writer_ready(name, minimum_lease_seconds:)
        query = { "name" => name }
        query["minimum_lease_millis"] = millis(minimum_lease_seconds).to_s unless minimum_lease_seconds.nil?
        Call.get("/v1/databases/check-writer-readiness", query, decoder: result(WriterReadiness))
      end

      # A page of versions, oldest first; cursor is the last page's next_cursor.
      def versions_page(name, cursor: nil, limit: nil)
        query = { "name" => name }
        query["cursor"] = cursor.to_s if supplied?(cursor)
        query["limit"] = limit.to_s unless limit.nil?
        Call.get("/v1/databases/list-versions", query, decoder: page(RestorableVersion, :versions))
      end

      def restore(name, path, version: nil, time: nil, umask: nil)
        raise Internal.invalid_argument("restore needs a path to write to") unless supplied?(path)
        raise Internal.invalid_argument("restore takes a version or a time, not both") if !version.nil? && !time.nil?

        body = { "name" => name, "path" => absolute_path(path) }
        body["version"] = version unless version.nil?
        body["time"] = wire_time(time) unless time.nil?
        body["umask"] = Umask.request_umask(umask)
        Call.post("/v1/databases/restore", body, decoder: result(RestoreResult))
      end

      def revert(name, version: nil, time: nil)
        raise Internal.invalid_argument("revert takes a version or a time, one of them") if version.nil? == time.nil?

        body = { "name" => name }
        unless version.nil?
          unless version.is_a?(Integer) && version >= 1
            raise Internal.invalid_argument("revert needs a positive whole version")
          end

          body["version"] = version
        end
        body["time"] = wire_time(time) unless time.nil?
        Call.post("/v1/databases/revert", body, decoder: result(RevertResult))
      end

      def acquire(name, path: nil, require_existing: false, discard_local: false, offload_on_release: false,
                  offload_durability: Durability::SERVER, maintenance: false, timeout: nil, umask: nil,
                  lock_timeout: nil, machine_label: nil)
        timeout_seconds = seconds(timeout, "the acquire timeout")
        lock_timeout_seconds = seconds(lock_timeout, "the lock timeout")
        # name is required, so it is sent even when empty and the daemon answers for it.
        body = { "name" => name }.merge(compact_body(
                                          "path" => supplied?(path) ? absolute_path(path) : nil,
                                          "maintenance" => maintenance,
                                          # The wire field is existing.
                                          "existing" => require_existing,
                                          "discard_local" => discard_local,
                                          "offload_on_release" => offload_on_release,
                                          "offload_durability" => offload_durability_choice(offload_durability),
                                          "machine_label" => machine_label,
                                          "timeout_millis" => millis(timeout_seconds),
                                          "lock_timeout_millis" => millis(lock_timeout_seconds)
                                        ))
        body["umask"] = Umask.request_umask(umask)
        # No timeout leaves the call without a deadline, as the daemon applies its own.
        call_seconds = timeout_seconds.nil? ? nil : timeout_seconds + (lock_timeout_seconds || 0)
        Call.post("/v1/databases/acquire", body, timeout_seconds: call_seconds, decoder: result(AcquireResult))
      end

      def release(name, durability: nil, offload: false, timeout: nil)
        check_durability(durability, "a release's durability")
        timeout_seconds = seconds(timeout, "the release timeout")
        body = { "name" => name }.merge(compact_body(
                                          "durability" => durability, "offload" => offload,
                                          "timeout_millis" => millis(timeout_seconds)
                                        ))
        Call.post("/v1/databases/release", body, timeout_seconds: timeout_seconds, decoder: result(ReleaseResult))
      end

      def start_backup(source, name: nil, prefix: nil, exclude: nil, latency: nil,
                       offload_durability: Durability::SERVER, watch: nil, maximum_local_databases: nil,
                       offload_rollback_journal: false)
        raise Internal.invalid_argument("backup needs a path") unless supplied?(source)
        raise Internal.invalid_argument("choose a name or a prefix") if supplied?(name) && supplied?(prefix)

        latency_seconds = seconds(latency, "the backup latency")
        if latency_seconds && latency_seconds > MAXIMUM_LATENCY_SECONDS
          raise Internal.invalid_argument("a backup latency must be at most 24 hours")
        end

        body = compact_body(
          "path" => absolute_path(source),
          "name" => name,
          "name_prefix" => prefix,
          "exclude" => exclude == [] ? nil : exclude,
          "watch" => watch,
          "maximum_local_databases" => maximum_local_databases == 0 ? nil : maximum_local_databases,
          "offload_durability" => offload_durability_choice(offload_durability),
          "offload_rollback_journal" => offload_rollback_journal,
          "latency_millis" => millis(latency_seconds)
        )
        Call.post("/v1/backup-rules/start", body, decoder: result(BackupRule))
      end

      def stop_backup(name)
        raise Internal.invalid_argument("stopping a backup needs a name") unless supplied?(name)

        Call.post("/v1/backup-rules/stop", { "name" => name }, decoder: result(StopBackupResult))
      end

      def stop_rule(rule_id)
        raise Internal.invalid_argument("stopping a rule needs its ID") unless supplied?(rule_id)

        Call.post("/v1/backup-rules/stop", { "rule_id" => rule_id }, decoder: result(StopBackupResult))
      end

      # The page size of the list calls that read every page: the most a page holds.
      LIST_PAGE_LIMIT = 1000

      def rules_page(cursor: nil, limit: LIST_PAGE_LIMIT)
        Call.get("/v1/backup-rules/list", page_query(cursor, limit), decoder: page(BackupRule, :rules))
      end

      def start_replica(name, path = nil, write_protection: nil, timeout: nil)
        timeout_seconds = seconds(timeout, "the replica timeout")
        body = compact_body(
          "name" => name, "path" => supplied?(path) ? absolute_path(path) : nil,
          "write_protection" => write_protection, "timeout_millis" => millis(timeout_seconds)
        )
        Call.post("/v1/replicas/start", body, timeout_seconds: timeout_seconds,
                                              decoder: replica_part("database", DatabaseStatus, "the replica"))
      end

      def start_prefix_replica(prefix, directory, write_protection: nil)
        raise Internal.invalid_argument("replicating a prefix needs a directory") unless supplied?(directory)

        body = compact_body("directory" => absolute_path(directory), "write_protection" => write_protection)
        body = { "name_prefix" => prefix }.merge(body)
        Call.post("/v1/replicas/start", body,
                  decoder: replica_part("prefix_replica", PrefixReplica, "the prefix replica"))
      end

      # A decoder of one part of a replica start's answer, which must be there.
      def replica_part(key, result_class, described)
        lambda do |value|
          raise TypeError, "expected an object, got #{value.class}" unless value.is_a?(Hash)
          if value[key].nil?
            raise Internal.error(ErrorCode::INVALID_RESPONSE, "the daemon did not return #{described}", status: 200)
          end

          result_class.from_wire(value[key])
        end
      end

      def replicas_page(cursor: nil)
        decode = fields(prefixes: [:results, PrefixReplica], replicas: [:results, DatabaseStatus],
                        next_cursor: :label)
        Call.get("/v1/replicas/list", page_query(cursor, LIST_PAGE_LIMIT), decoder: lambda { |value|
          ReplicaPage.new(**decode.call(value))
        })
      end

      def stop_replica(name)
        Call.post("/v1/replicas/stop", { "name" => name }, decoder: NOTHING)
      end

      def stop_prefix_replica(prefix, directory)
        raise Internal.invalid_argument("stopping a prefix replica needs a directory") unless supplied?(directory)

        Call.post("/v1/replicas/stop", { "name_prefix" => prefix, "directory" => absolute_path(directory) },
                  decoder: NOTHING)
      end

      # A page of the event log after an event ID, or after a page's cursor,
      # which is sent exactly as given, "0" included; -1 returns no events
      # and, as next_event_id, where the log ends. An after_event_id of 0 is
      # the daemon's default and is left out.
      def events_page(after_event_id: 0, cursor: nil, wait: nil, limit: nil)
        wait_seconds = seconds(wait, "the event wait")
        query = {}
        if supplied?(cursor)
          query["after_event_id"] = event_cursor_id(cursor).to_s
        elsif !after_event_id.zero?
          query["after_event_id"] = after_event_id.to_s
        end
        # A wait that comes to 0 ms is no wait: wait_millis=0 is never sent.
        wait_millis = millis(wait_seconds)
        query["wait_millis"] = wait_millis.to_s unless wait_millis.nil? || wait_millis.zero?
        query["limit"] = limit.to_s unless limit.nil? || limit.zero?
        decode = fields(events: [:results, Event], next_event_id: :count)
        Call.get("/v1/events/list", query, timeout_seconds: wait_seconds, decoder: lambda { |value|
          # The spec requires next_event_id: read as 0, a missing one would
          # follow the log again from its oldest event.
          if value.is_a?(Hash) && value["next_event_id"].nil?
            raise TypeError, "the daemon answered an event page without next_event_id"
          end

          EventPage.new(**decode.call(value))
        })
      end

      # The largest event ID, the daemon's signed 64-bit integer.
      LARGEST_EVENT_ID = (2**63) - 1

      # The event ID a cursor from an event page names: the decimal text of
      # a page's next_event_id, from 0 to 2^63-1, with no sign, space, or
      # leading zero. Anything else is invalid_argument.
      def event_cursor_id(cursor)
        raise Internal.invalid_argument("cursor is not an event page's next cursor") unless cursor.is_a?(String)

        text = cursor
        unless text.match?(/\A(?:0|[1-9][0-9]*)\z/) && text.to_i <= LARGEST_EVENT_ID
          raise Internal.invalid_argument("cursor is not an event page's next cursor")
        end

        text.to_i
      end

      def shutdown(durability: nil, timeout: nil)
        unless durability.nil? || Durability::ALL.include?(durability)
          raise Internal.invalid_argument("a shutdown's durability must be none, server, or bucket")
        end

        timeout_seconds = seconds(timeout, "the shutdown timeout")
        body = compact_body("durability" => durability, "timeout_millis" => millis(timeout_seconds))
        Call.post("/v1/sessions/shutdown", body, timeout_seconds: timeout_seconds, decoder: result(ShutdownResult))
      end

      def start_failover(path, name: nil, timeout: nil, discard_local: false)
        raise Internal.invalid_argument("failover needs a path") unless supplied?(path)

        timeout_seconds = seconds(timeout, "the failover timeout")
        body = compact_body(
          "path" => absolute_path(path), "name" => name,
          "timeout_millis" => millis(timeout_seconds), "discard_local" => discard_local
        )
        Call.post("/v1/failovers/start", body, timeout_seconds: timeout_seconds, decoder: result(FailoverStatus))
      end

      # Errors that end an event watch instead of being retried: no retry
      # fixes them.
      TERMINAL_WATCH_CODES = [
        ErrorCode::SDK_UNSUPPORTED, ErrorCode::DAEMON_UNSUPPORTED, ErrorCode::CLOSED, ErrorCode::CANCELLED,
        ErrorCode::INVALID_ARGUMENT, ErrorCode::CURSOR_EXPIRED
      ].freeze

      def terminal_watch_error?(error)
        TERMINAL_WATCH_CODES.include?(error.code)
      end
    end
  end
end
