<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * How a replica keeps the app from writing its file. A value a newer daemon
 * reports that this SDK does not know decodes to Unknown, which no call
 * takes.
 */
enum WriteProtection: string
{
    /** The file is opened readonly under a lock. */
    case Lock = 'lock';
    /** A write is detected and the copy replaced. */
    case Detect = 'detect';
    case None = 'none';
    case Unknown = 'unknown';
}
