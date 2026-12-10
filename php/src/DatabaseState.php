<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * Where a database's backup stands, DatabaseStatus::$state. A state a newer
 * daemon reports that this SDK does not know decodes to Unknown.
 */
enum DatabaseState: string
{
    /** A backup or failover origin awaits a worker or holds no write lock. */
    case Pending = 'pending';
    /** Changes stream to the server. */
    case Syncing = 'syncing';
    /** An origin's syncs fail; DatabaseStatus::$error says why. */
    case Retrying = 'retrying';
    /** The server holds every change seen. */
    case Synced = 'synced';
    /** Another machine is the origin. */
    case Waiting = 'waiting';
    /** The local file is being removed after its last sync. */
    case Offloading = 'offloading';
    /** The local file was removed; the server, or the bucket, holds its last version. */
    case Offloaded = 'offloaded';
    /** A replica that stopped. */
    case Stopped = 'stopped';
    /** This copy was refused and left as it is. */
    case Conflicted = 'conflicted';
    case Error = 'error';
    case Unknown = 'unknown';
}
