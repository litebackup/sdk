<?php

declare(strict_types=1);

namespace Litebackup;

/** A rule that replicates current and future databases under a prefix into a directory. */
final readonly class PrefixReplica
{
    public function __construct(
        public string $id,
        public string $prefix,
        public string $directory,
        public WriteProtection $writeProtection,
        public int $databaseCount,
    ) {}
}
