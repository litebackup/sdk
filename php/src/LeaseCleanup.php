<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * The leased database a pool could not clean up: the leaseCleanup of a
 * LitebackupException with code lease_cleanup_failed.
 *
 * step is Close when closing the handle failed: the database was not
 * released and, when acquired is true, stays acquired by this machine with
 * its file as it is; close every connection, then call $pool->release($name)
 * again. It is Release when the release itself failed, as with still_open
 * or an unreachable server: the file is intact; call $pool->release($name)
 * again before another machine needs it. durability is what the failed
 * release waited for, and null for a close.
 */
final readonly class LeaseCleanup
{
    public function __construct(
        public LeaseCleanupStep $step,
        public string $name,
        public string $path,
        public ?bool $acquired = null,
        public ?Durability $durability = null,
    ) {}
}
