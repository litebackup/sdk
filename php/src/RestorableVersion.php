<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/** A version the server can restore. */
final readonly class RestorableVersion
{
    public function __construct(
        public int $version,
        public string $stateDigest,
        /** when the version landed on the server */
        public ?DateTimeImmutable $time,
        /**
         * when the server recorded its object in the primary bucket; null for
         * a version that restores from the server's disk only until history
         * pruning removes it
         */
        public ?DateTimeImmutable $archived,
    ) {}
}
