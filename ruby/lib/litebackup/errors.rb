# frozen_string_literal: true

module Litebackup
  # Every error code: the socket API's, which the daemon answers with, and
  # the SDK's own, which it raises with status 0. A code the daemon answers
  # with that is not listed here is kept as its string.
  module ErrorCode
    # Another job or a continuous backup has a foreground backup's writer lock.
    BUSY = "busy"
    # The wait was cancelled; the daemon may still finish the operation.
    CANCELLED = "cancelled"
    # An offload or acquire found the local file changed under it.
    CHANGED = "changed"
    # The server needs a newer litebackup on this machine.
    CLIENT_UNSUPPORTED = "client_unsupported"
    # The local file differs from the server head and was left as it is.
    CONFLICT = "conflict"
    # An events cursor is older than the oldest event the daemon keeps; a
    # watch ends with it, and the caller picks a new cursor.
    CURSOR_EXPIRED = "cursor_expired"
    # litebackup launch refused api_key, a credential other than the one the
    # session's client locked its databases with; session.shutdown with the
    # current credential releases them first.
    DRAIN_REQUIRED = "drain_required"
    # The file a restore or an acquire would write, or a journal file beside it, already exists.
    FILE_EXISTS = "file_exists"
    FORBIDDEN = "forbidden"
    # A version's bucket objects, or the database they restore, failed an integrity check.
    INTEGRITY = "integrity"
    INTERNAL = "internal"
    # An argument failed local validation; nothing was sent.
    INVALID_ARGUMENT = "invalid_argument"
    # litebackup launch ran and failed.
    LAUNCH_FAILED = "launch_failed"
    LIMIT_EXCEEDED = "limit_exceeded"
    # This machine lost the database's write lock, as a pool's lease does when another machine broke it.
    LOCK_LOST = "lock_lost"
    # Another machine writes the database.
    LOCK_UNAVAILABLE = "lock_unavailable"
    METHOD_NOT_ALLOWED = "method_not_allowed"
    # The server waits for setup.
    NOT_CONFIGURED = "not_configured"
    # An offload waits until the server, or the bucket, holds the synced version.
    NOT_DURABLE = "not_durable"
    NOT_FOUND = "not_found"
    PLAN_LIMIT = "plan_limit"
    RATE_LIMITED = "rate_limited"
    # A backup rule on this machine owns the database and its write lock, so
    # it cannot be released; stop its backup instead.
    RULE_DATABASE = "rule_database"
    # The path already has a backup rule with different settings; Error#rule is the saved rule.
    RULE_EXISTS = "rule_exists"
    # This SDK is older than the daemon accepts.
    SDK_UNSUPPORTED = "sdk_unsupported"
    # A process still has the database open, so it cannot be released.
    STILL_OPEN = "still_open"
    # The operation's timeout ran out.
    TIMEOUT = "timeout"
    UNAUTHENTICATED = "unauthenticated"
    UNAVAILABLE = "unavailable"
    WRONG_SERVER = "wrong_server"
    # No litebackup binary was found to start the daemon or a foreground backup.
    BINARY_NOT_FOUND = "binary_not_found"
    # The socket refused the connection or closed it mid-call.
    CONNECTION_FAILED = "connection_failed"
    # The daemon is older than MINIMUM_DAEMON_VERSION.
    DAEMON_UNSUPPORTED = "daemon_unsupported"
    # The client was closed.
    CLOSED = "closed"
    # The daemon answered 200 with a body the SDK cannot decode.
    INVALID_RESPONSE = "invalid_response"
    # A pool could not close or release a leased database; Error#lease_cleanup says which step failed.
    LEASE_CLEANUP_FAILED = "lease_cleanup_failed"
    # A foreground backup failed without a code of its own; the message is
    # the end of its error output.
    BACKUP_FAILED = "backup_failed"
  end

  # The step of a lease's cleanup that failed.
  module LeaseCleanupStep
    # Closing the handle failed, so the database was not released and stays acquired by this machine.
    CLOSE = "close"
    # The release itself failed; the file is intact.
    RELEASE = "release"
  end

  # What a pool's failed lease cleanup left: Error#lease_cleanup of a
  # lease_cleanup_failed error.
  #
  # step is a LeaseCleanupStep. It is CLOSE when closing the handle failed:
  # the database was not released and stays acquired by this machine with
  # its file as it is (acquired? is true); close every connection, then call
  # pool.release(name) again. It is RELEASE when the release itself failed,
  # as with still_open or an unreachable server: the file is intact; call
  # pool.release(name) again before another machine needs it. durability is
  # the release's, or nil for a close.
  LeaseCleanup = Data.define(:step, :name, :path, :acquired, :durability) do
    def initialize(step:, name:, path:, acquired: nil, durability: nil)
      super
    end

    # Whether the database stays acquired by this machine.
    def acquired?
      acquired == true
    end
  end

  # Every failure the SDK raises: the daemon's answer, or an error the SDK
  # raised itself with status 0. Check its code with code?:
  #
  #   rescue Litebackup::Error => e
  #     raise unless e.code?(Litebackup::ErrorCode::LOCK_UNAVAILABLE)
  #
  # code is the code as sent, an ErrorCode or a string this SDK does not
  # know. request_id is the ID to quote when reporting a problem: the
  # answer's request_id, else its Litebackup-Request-ID header, else nil.
  # field is the request field at fault, or nil. rule is the saved
  # BackupRule of a rule_exists answer, and nil otherwise. lease_cleanup is
  # the LeaseCleanup of a lease_cleanup_failed error, and nil otherwise. The
  # underlying error, when there is one, is cause.
  class Error < StandardError
    attr_reader :code, :status, :request_id, :field, :rule, :lease_cleanup

    def initialize(code:, message:, status: 0, request_id: nil, field: nil, rule: nil, lease_cleanup: nil)
      super(message)
      @code = code
      @status = status
      @request_id = request_id
      @field = field
      @rule = rule
      @lease_cleanup = lease_cleanup
      @attributes = lease_cleanup.nil? ? {} : lease_cleanup.to_h.transform_keys(&:to_s).compact
    end

    # Whether the error's code is code, an ErrorCode or the string of a code
    # this SDK does not know.
    def code?(code)
      @code == code
    end

    # The code and the message, as an uncaught error shows them.
    def detailed_message(*)
      "#{code}: #{message}"
    end

    def inspect
      "#<#{self.class.name} code=#{code.inspect} message=#{message.inspect} " \
        "status=#{status.inspect} request_id=#{request_id.inspect} field=#{field.inspect}>"
    end

    private

    # The answer's fields besides code, message, request_id, and field,
    # under their wire names; the contract tests compare them.
    attr_accessor :attributes
  end

  # Several errors raised together, the first one first, as a lease that
  # failed and then failed to clean up raises them. Ruby has no
  # ExceptionGroup, so this is the SDK's. It holds errors but is not one: it
  # has no code, so check the code of each error in errors.
  class ErrorGroup < StandardError
    attr_reader :errors

    def initialize(message, errors)
      super("#{message} failed in #{errors.length} ways: #{errors.map(&:message).join("; ")}")
      @errors = errors.dup.freeze
    end
  end

  # The SDK's plumbing; nothing under it is public API.
  module Internal
    module_function

    # The error of a code.
    def error(code, message, status: 0, request_id: nil, field: nil, rule: nil, attributes: nil)
      error = Error.new(code: code, message: message, status: status, request_id: request_id, field: field,
                        rule: rule)
      error.send(:attributes=, attributes) unless attributes.nil?
      error
    end

    # The error for a failed local check.
    def invalid_argument(message)
      error(ErrorCode::INVALID_ARGUMENT, message)
    end

    def closed_error(message = "the client is closed")
      error(ErrorCode::CLOSED, message)
    end

    # Raises one error alone, or several as an ErrorGroup, first one first.
    def raise_together(failures, message)
      raise failures.first if failures.length == 1
      raise ErrorGroup.new(message, failures) unless failures.empty?
    end

    # The error with cause set, as raise sets it, for an error that is reported rather than raised.
    def with_cause(error, cause)
      raise error, cause: cause
    rescue Error => e
      e
    end
  end
end
