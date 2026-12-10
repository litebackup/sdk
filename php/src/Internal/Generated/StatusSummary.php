<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

/**
 * Counts by the same public state as paged status; this reads known changes and does not scan
 * database files.
 */
final readonly class StatusSummary
{
    public function __construct(
        public int $total,
        public int $pendingCount,
        public int $syncingCount,
        public int $retryingCount,
        public int $syncedCount,
        public int $waitingCount,
        public int $offloadingCount,
        public int $offloadedCount,
        public int $stoppedCount,
        public int $conflictedCount,
        public int $errorCount,
    ) {}

    /** Decodes StatusSummary from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            total: WireModel::integer($fields, 'total', true),
            pendingCount: WireModel::integer($fields, 'pending_count', true),
            syncingCount: WireModel::integer($fields, 'syncing_count', true),
            retryingCount: WireModel::integer($fields, 'retrying_count', true),
            syncedCount: WireModel::integer($fields, 'synced_count', true),
            waitingCount: WireModel::integer($fields, 'waiting_count', true),
            offloadingCount: WireModel::integer($fields, 'offloading_count', true),
            offloadedCount: WireModel::integer($fields, 'offloaded_count', true),
            stoppedCount: WireModel::integer($fields, 'stopped_count', true),
            conflictedCount: WireModel::integer($fields, 'conflicted_count', true),
            errorCount: WireModel::integer($fields, 'error_count', true),
        );
    }
}
