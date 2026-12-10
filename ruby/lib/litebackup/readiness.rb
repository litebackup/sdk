# frozen_string_literal: true

module Litebackup
  module Internal
    # Writer readiness: the daemon decides, and the SDK counts the round trip
    # against the lease and answers unavailable for every failure but a bad
    # argument, an untracked name, and a closed client.
    module Readiness
      # The codes writer_ready raises; every other failure answers unavailable.
      RAISED_CODES = [ErrorCode::INVALID_ARGUMENT, ErrorCode::NOT_FOUND, ErrorCode::CLOSED].freeze

      # The settings of one readiness check, checked before anything is sent.
      # minimum_lease_seconds is nil for the daemon's default, which is then
      # not sent; timeout_seconds bounds the whole call, connecting included.
      Settings = Data.define(:minimum_lease_seconds, :timeout_seconds) do
        def self.build(minimum_lease:, timeout:)
          minimum_lease_seconds = Wire.seconds(minimum_lease, "minimum_lease")
          # The daemon's default, spelled out, is not sent either.
          if Wire.millis(minimum_lease_seconds) == Wire.millis(Wire::DEFAULT_MINIMUM_LEASE_SECONDS)
            minimum_lease_seconds = nil
          end
          timeout_seconds = Wire.seconds(timeout, "the readiness timeout") || Wire::DEFAULT_READINESS_TIMEOUT_SECONDS
          new(minimum_lease_seconds: minimum_lease_seconds, timeout_seconds: timeout_seconds)
        end

        # The lease the answer must leave: minimum_lease, or the daemon's default.
        def effective_minimum_lease_seconds
          minimum_lease_seconds || Wire::DEFAULT_MINIMUM_LEASE_SECONDS
        end
      end

      module_function

      # Not ready, for a reason the SDK knows without asking the daemon, or
      # unavailable with the error that kept the daemon from answering.
      def not_ready(name, reason, error = nil)
        WriterReadiness.new(name: name, ready: false, reason: reason, lease_remaining_seconds: nil, error: error)
      end

      # Asks the daemon whether this machine may write name now, within the
      # settings' timeout, connecting first when needed but never starting
      # the daemon.
      def ask(connection, name, settings)
        call = Wire.writer_ready(name, minimum_lease_seconds: settings.minimum_lease_seconds)
        started = monotonic
        deadline = started + settings.timeout_seconds
        begin
          connection.connect(deadline: deadline, launch: false)
          readiness = connection.send_call(call.with(answer_deadline_seconds: [deadline - monotonic, 0.0].max))
        rescue Error => e
          raise if RAISED_CODES.include?(e.code)

          return not_ready(name, ReadinessReason::UNAVAILABLE, e)
        end
        readiness = readiness.with(name: name) if readiness.name.empty?
        after_round_trip(readiness, monotonic - started, settings.effective_minimum_lease_seconds)
      end

      # The daemon's answer with the round trip subtracted from its lease:
      # lease_short when what is left is not more than minimum_lease, or when
      # a ready answer has no lease.
      def after_round_trip(readiness, round_trip_seconds, minimum_lease_seconds)
        if readiness.lease_remaining_seconds.nil?
          return readiness unless readiness.ready

          return readiness.with(ready: false, reason: ReadinessReason::LEASE_SHORT)
        end

        lease_remaining_seconds = readiness.lease_remaining_seconds - round_trip_seconds
        if readiness.ready && lease_remaining_seconds <= minimum_lease_seconds
          return readiness.with(ready: false, reason: ReadinessReason::LEASE_SHORT,
                                lease_remaining_seconds: lease_remaining_seconds)
        end

        readiness.with(lease_remaining_seconds: lease_remaining_seconds)
      end

      def monotonic
        Process.clock_gettime(Process::CLOCK_MONOTONIC)
      end
    end
  end
end
