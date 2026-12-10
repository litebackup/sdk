<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

/**
 * not_origin, the database is not a failover origin; lapsed, the lease ran out; not_writer, this
 * machine does not hold an active lock; draining, this machine is draining, paused, or has not
 * confirmed its lock after a pause; not_synced, the database is not synced, as while it restores or
 * catches up; lease_short, no more than minimum_lease_millis of lease is left
 */
final class ReadinessReason
{
    public const NOT_ORIGIN = 'not_origin';
    public const LAPSED = 'lapsed';
    public const NOT_WRITER = 'not_writer';
    public const DRAINING = 'draining';
    public const NOT_SYNCED = 'not_synced';
    public const LEASE_SHORT = 'lease_short';

    /** Every value this SDK knows; a newer daemon may send others. */
    public const ALL = [
        self::NOT_ORIGIN,
        self::LAPSED,
        self::NOT_WRITER,
        self::DRAINING,
        self::NOT_SYNCED,
        self::LEASE_SHORT,
    ];
}
