<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * Where a version must be before a call returns or a file is removed:
 * Server once the server has it, Bucket once the bucket has it too. None
 * waits for neither, and only session->shutdown() takes it; every other
 * call refuses None and Unknown with invalid_argument before it sends
 * anything. A value a newer daemon reports that this SDK does not know
 * decodes to Unknown.
 */
enum Durability: string
{
    case None = 'none';
    case Server = 'server';
    case Bucket = 'bucket';
    case Unknown = 'unknown';
}
