<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * How the daemon notices changes to a backed-up file. A value a newer
 * daemon reports that this SDK does not know decodes to Unknown, which no
 * call takes.
 */
enum WatchMethod: string
{
    case Inotify = 'inotify';
    case Poll = 'poll';
    case Unknown = 'unknown';
}
