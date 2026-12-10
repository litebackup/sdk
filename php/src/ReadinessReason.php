<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * Why this machine may not take a write now: the first check that failed,
 * in this order. A reason a newer daemon reports that this SDK does not
 * know decodes to Unknown.
 */
enum ReadinessReason: string
{
    /** The database is not a failover database, or its role is not origin. */
    case NotOrigin = 'not_origin';
    /** The lease ran out, so another machine may take over. */
    case Lapsed = 'lapsed';
    /** No machine holds an active lock, or this machine does not. */
    case NotWriter = 'not_writer';
    /** This machine is draining, paused, or has not confirmed its lock after a pause. */
    case Draining = 'draining';
    /** The database is not synced, as while it restores or catches up. */
    case NotSynced = 'not_synced';
    /** No more than the minimum lease is left once the call's own round trip is taken off. */
    case LeaseShort = 'lease_short';
    /** A failover handle has not heard its role, so it answers without a call. */
    case UnknownRole = 'unknown_role';
    /** The daemon did not answer in time, could not be reached, or answered unavailable. */
    case Unavailable = 'unavailable';
    case Unknown = 'unknown';
}
