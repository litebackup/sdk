<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * What an acquire did to the local file. A decision a newer daemon reports
 * that this SDK does not know decodes to Unknown.
 */
enum AcquireDecision: string
{
    /** Neither the server nor this machine had the database: an empty file became it. */
    case Created = 'created';
    /** The local file already was the server's head. */
    case Matched = 'matched';
    /** This machine kept the copy it had acquired. */
    case Resumed = 'resumed';
    /** The server's head was downloaded. */
    case Downloaded = 'downloaded';
    /** The local copy was brought up to the head. */
    case FastForwarded = 'fast_forwarded';
    /** A diverged local file was replaced with the head, as discardLocal asks. */
    case Replaced = 'replaced';
    case Unknown = 'unknown';
}
