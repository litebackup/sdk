<?php

declare(strict_types=1);

namespace Litebackup;

/** The file a restore wrote and checked. */
final readonly class RestoreResult
{
    public function __construct(
        public string $name,
        public string $path,
        public int $version,
        public int $pageCount,
        public int $pageSize,
        public string $stateDigest,
    ) {}
}
