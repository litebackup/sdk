<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * A database a session shutdown could not sync or release, which keeps any
 * write lock it has. code is ErrorCode::Unknown for a code this SDK does
 * not know, and reportedCode is always the code as sent.
 */
final readonly class DrainFailure
{
    public function __construct(
        public string $name,
        public ErrorCode $code,
        public string $message,
        public string $reportedCode,
    ) {}
}
