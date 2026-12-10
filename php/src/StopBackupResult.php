<?php

declare(strict_types=1);

namespace Litebackup;

/** What stopping a backup did. */
final readonly class StopBackupResult
{
    public function __construct(
        /**
         * whether a write lock the stopped rule held is still to be released
         * on the server, as while the client is paused; the daemon releases
         * it later on its own
         */
        public bool $leasePending,
    ) {}
}
