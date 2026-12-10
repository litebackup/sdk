<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/** The syncs and checks that read every page of a database in this client session, for one reason. */
final readonly class FullScanCount
{
    public function __construct(
        public string $reason,
        public int $count,
        public int $bytes,
        /** when the newest of them ran */
        public ?DateTimeImmutable $scanned,
    ) {}
}
