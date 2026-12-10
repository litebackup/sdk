<?php

declare(strict_types=1);

namespace Litebackup;

/** What $litebackup->databases->acquire() did. */
final readonly class AcquireResult
{
    public function __construct(
        public DatabaseStatus $database,
        /** what the acquire did to the local file */
        public AcquireDecision $decision,
    ) {}
}
