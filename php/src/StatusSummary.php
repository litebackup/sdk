<?php

declare(strict_types=1);

namespace Litebackup;

/** How many databases the session tracks in each state; the counts add up to total. */
final readonly class StatusSummary
{
    public function __construct(
        public int $total,
        public int $pendingCount,
        public int $syncingCount,
        public int $retryingCount,
        public int $syncedCount,
        public int $waitingCount,
        public int $offloadingCount,
        public int $offloadedCount,
        public int $stoppedCount,
        public int $conflictedCount,
        public int $errorCount,
    ) {}
}
