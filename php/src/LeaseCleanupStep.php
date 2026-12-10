<?php

declare(strict_types=1);

namespace Litebackup;

/** The step of a lease's cleanup that failed, LeaseCleanup::$step. */
enum LeaseCleanupStep: string
{
    /** Closing the handle failed, so the database was not released and stays acquired by this machine. */
    case Close = 'close';
    /** The release itself failed; the file is intact. */
    case Release = 'release';
}
