<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * What happened to a database, Event::$type: RoleChanged (Event::$role is
 * origin or replica), Draining (a failover origin stops being the origin
 * before a drain releases its lock), Denied (Event::$path names the refused
 * file), PathUnreadable (Event::$path names the path a backup rule could
 * not read), and the others by their names. A type a newer daemon reports
 * that this SDK does not know decodes to Unknown.
 */
enum EventType: string
{
    case Acquired = 'acquired';
    case Denied = 'denied';
    case DownloadFinished = 'download_finished';
    case DownloadStarted = 'download_started';
    case Draining = 'draining';
    case ImageWritten = 'image_written';
    case LocalWrite = 'local_write';
    case LockLost = 'lock_lost';
    case Offloaded = 'offloaded';
    case Offloading = 'offloading';
    case OffloadUndone = 'offload_undone';
    case OffloadFailed = 'offload_failed';
    case PathUnreadable = 'path_unreadable';
    case Rebased = 'rebased';
    case Released = 'released';
    case Replicating = 'replicating';
    case Restored = 'restored';
    case Reverted = 'reverted';
    case RoleChanged = 'role_changed';
    case RollbackScan = 'rollback_scan';
    case ServerGeneration = 'server_generation';
    case Stopped = 'stopped';
    case Tracked = 'tracked';
    case Unknown = 'unknown';
}
