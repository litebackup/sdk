<?php

declare(strict_types=1);

namespace Litebackup;

/** A saved continuous backup or failover rule on this machine. */
final readonly class BackupRule
{
    /**
     * @param list<string> $exclude
     */
    public function __construct(
        public string $id,
        /** the path or glob */
        public string $path,
        /** the patterns skipped, empty when there are none */
        public array $exclude,
        /** the remote name of a single file; null for a directory or glob */
        public ?string $name,
        /** the remote prefix of a directory or glob; null when there is none */
        public ?string $prefix,
        public WatchMethod $watch,
        /** 0 when every copy stays on this machine */
        public int $maximumLocalDatabases,
        /** what maximumLocalDatabases waits for before it removes a copy */
        public Durability $offloadDurability,
        public bool $offloadRollbackJournal,
        public bool $failover,
        /** seconds a change may wait before the daemon sends it; null for the server's backup latency */
        public ?float $latencySeconds,
    ) {}
}
