<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/**
 * A database on this machine as the daemon reports it. A time is null when
 * its event has not happened, a label or a message null when there is
 * none, and draining, maintenance, and offloadOnRelease are false when the
 * daemon leaves them out.
 */
final readonly class DatabaseStatus
{
    /**
     * @param list<FullScanCount>|null $fullScans
     */
    public function __construct(
        public string $name,
        public string $path,
        /** Origin when this machine writes the database and backs it up; Replica for a live readonly copy */
        public Role $role,
        public DatabaseState $state,
        /** the database is acquired and released by a worker rather than backed up continuously */
        public bool $acquired,
        /** the database belongs to a failover and changes role when the origin does */
        public bool $failover,
        /** the backup or failover rule that tracks the database; null for an acquired database and a replica */
        public ?string $backupRuleId,
        public bool $localChanged,
        public SyncedState $syncedServer,
        public ArchivedVersion $syncedBucket,
        /** wal, rollback, or empty before the first scan */
        public string $journalMode,
        public int $pageCount,
        public int $syncCount,
        public int $hintMisses,
        /** why the newest sync read every page; null when it did not */
        public ?string $fullScanReason,
        /** the machine label of the last writer this machine saw; null when it has none or none is known */
        public ?string $writerMachineLabel,
        public ?string $error,
        public ?DateTimeImmutable $failed,
        /** when the first change the server lacks was seen */
        public ?DateTimeImmutable $syncing,
        /** when the current run of failed syncs began */
        public ?DateTimeImmutable $retrying,
        /** when the newest sync landed */
        public ?DateTimeImmutable $synced,
        /** when a backup or failover origin was left without its write lock */
        public ?DateTimeImmutable $pending,
        /** when this machine last released the database */
        public ?DateTimeImmutable $released,
        /** when the local file was removed because the server or the bucket holds its version */
        public ?DateTimeImmutable $offloaded,
        /** when the next attempt of a failed sync runs */
        public ?DateTimeImmutable $nextRetry,
        /**
         * set on a failover origin while this machine drains, and on one a
         * drain released, which holds no write lock until it takes one again
         */
        public bool $draining,
        /** the name this machine shows on the server; null when it has none */
        public ?string $machineLabel,
        public bool $maintenance,
        /** the client deletes the released copy once offloadDurability holds it */
        public bool $offloadOnRelease,
        /** what an offload of this acquired copy waits for; null when the database is not acquired */
        public ?Durability $offloadDurability,
        /**
         * the syncs and checks that read every page in this client session,
         * by reason; null unless the daemon counted them
         */
        public ?array $fullScans,
    ) {}
}
