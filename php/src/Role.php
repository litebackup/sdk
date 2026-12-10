<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * A database's role on this machine. The daemon reports origin and
 * replica; the SDK sets Unknown itself, as a failover does while the
 * daemon has not confirmed its role, and a value a newer daemon sends that
 * this SDK does not know decodes to Unknown too.
 */
enum Role: string
{
    /** This machine writes the database and backs it up. */
    case Origin = 'origin';
    /** This machine keeps a live readonly copy. */
    case Replica = 'replica';
    case Unknown = 'unknown';
}
