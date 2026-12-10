<?php

declare(strict_types=1);

namespace Litebackup;

/** The new head a revert made from a past version. */
final readonly class RevertResult
{
    public function __construct(
        public DatabaseStatus $database,
        /** the past version whose content the new head holds */
        public int $sourceVersion,
        /** the new head */
        public int $version,
        public string $stateDigest,
    ) {}
}
