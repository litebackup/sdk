<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/** What releasing a database did. */
final readonly class ReleaseResult
{
    public function __construct(
        public DatabaseStatus $database,
        public bool $checkpointed,
        public bool $vacuumed,
        /** when the release removed the local file; null when it kept it */
        public ?DateTimeImmutable $offloaded,
    ) {}
}
