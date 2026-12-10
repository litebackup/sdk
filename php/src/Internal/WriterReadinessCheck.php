<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Litebackup\ErrorCode;
use Litebackup\LitebackupException;
use Litebackup\ReadinessReason;
use Litebackup\WriterReadiness;

/**
 * Asks the daemon whether this machine may take a write, and adds what the
 * SDK knows: the call's own round trip, taken off the lease, and
 * Unavailable for every failure but a bad argument, an untracked name, and
 * a closed client.
 *
 * @internal
 */
final class WriterReadinessCheck
{
    /** The wait for the daemon's answer when the caller gives none, or 0. */
    private const DEFAULT_TIMEOUT_SECONDS = 0.5;

    /** The failures that throw; every other one answers Unavailable. */
    private const RAISED_CODES = [ErrorCode::InvalidArgument, ErrorCode::NotFound, ErrorCode::Closed];

    /**
     * The minimum lease and the timeout in seconds, each defaulted when 0,
     * or invalid_argument for a negative value.
     *
     * @return array{float, float}
     */
    public static function durations(int|float $minimumLease, int|float $timeout): array
    {
        return [
            Wire::seconds($minimumLease, 'minimumLease') ?? Wire::DEFAULT_MINIMUM_LEASE_MILLIS / 1000.0,
            Wire::seconds($timeout, 'the readiness timeout') ?? self::DEFAULT_TIMEOUT_SECONDS,
        ];
    }

    public static function ask(Daemon $daemon, string $name, int|float $minimumLease, int|float $timeout): WriterReadiness
    {
        [$minimumLeaseSeconds, $timeoutSeconds] = self::durations($minimumLease, $timeout);
        $call = Wire::writerReady($name, (int) round($minimumLeaseSeconds * 1000), $timeoutSeconds);
        $started = Clock::now();
        try {
            // A health check never starts a daemon: one that is not running
            // is unavailable.
            $answer = $daemon->call($call, launch: false);
        } catch (LitebackupException $error) {
            if (in_array($error->errorCode, self::RAISED_CODES, true)) {
                throw $error;
            }
            return new WriterReadiness($name, false, ReadinessReason::Unavailable, null, $error);
        }
        $roundTrip = Clock::now() - $started;
        if ($answer->leaseRemainingSeconds === null) {
            // A ready answer without a lease has no lease to rely on.
            $reason = $answer->ready ? ReadinessReason::LeaseShort : $answer->reason;
            return new WriterReadiness($answer->name, false, $reason, null);
        }
        $leaseRemainingSeconds = $answer->leaseRemainingSeconds - $roundTrip;
        if ($answer->ready && $leaseRemainingSeconds <= $minimumLeaseSeconds) {
            return new WriterReadiness($answer->name, false, ReadinessReason::LeaseShort, $leaseRemainingSeconds);
        }
        return new WriterReadiness($answer->name, $answer->ready, $answer->reason, $leaseRemainingSeconds);
    }

    /** Not ready, without a call: the reason a failover handle answers from the role it heard. */
    public static function notReady(string $name, ReadinessReason $reason): WriterReadiness
    {
        return new WriterReadiness($name, false, $reason, null);
    }
}
