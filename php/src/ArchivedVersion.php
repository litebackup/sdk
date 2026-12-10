<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/** The newest version the bucket holds of a database: DatabaseStatus::$syncedBucket. */
final readonly class ArchivedVersion
{
    public function __construct(
        public int $version,
        /** when the server archived it to the bucket, or null */
        public ?DateTimeImmutable $archived,
    ) {}
}
