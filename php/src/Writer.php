<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/**
 * Which machine holds a database's write lock, as the server reports it.
 * Whether this machine may take a write now is
 * $litebackup->databases->writerReady(), which the daemon decides.
 */
final readonly class Writer
{
    public function __construct(
        public string $name,
        /** whether some machine holds the write lock and its lease still runs */
        public bool $active,
        /** whether this machine's session holds the write lock */
        public bool $thisMachine,
        /** the machine label of the writer; null when nobody holds the lock or the writer has none */
        public ?string $writerMachineLabel,
        /** when the writer took the lock */
        public ?DateTimeImmutable $lockAcquired,
        /** when the lease runs out, on the server's clock */
        public ?DateTimeImmutable $leaseExpires,
        /** seconds the lease still runs, negative once it ran out; null when no lease is held */
        public ?float $leaseRemainingSeconds,
        /** the writer's lease ran out, so another machine may take over */
        public bool $lapsed,
    ) {}
}
