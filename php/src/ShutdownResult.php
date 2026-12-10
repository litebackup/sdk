<?php

declare(strict_types=1);

namespace Litebackup;

/** What a session shutdown did; an empty failures is the only complete shutdown. */
final readonly class ShutdownResult
{
    /**
     * @param list<DrainFailure> $failures
     */
    public function __construct(
        public int $releasedCount,
        public array $failures,
    ) {}
}
