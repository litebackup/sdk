<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * Whether this machine may take a write to a database now, from
 * $litebackup->databases->writerReady() or $failover->writerReady().
 */
final readonly class WriterReadiness
{
    public function __construct(
        public string $name,
        public bool $ready,
        /** the first check that failed; null when ready */
        public ?ReadinessReason $reason,
        /**
         * seconds of lease left, less the call's own round trip; null when
         * no machine holds the lock or the daemon did not answer
         */
        public ?float $leaseRemainingSeconds,
        /**
         * why there is no answer, with reason Unavailable: a timeout, a
         * daemon that cannot be reached or is not running, an answer that
         * cannot be decoded, or any failure the daemon answered other than
         * invalid_argument and not_found, which throw
         */
        public ?LitebackupException $error = null,
    ) {}
}
