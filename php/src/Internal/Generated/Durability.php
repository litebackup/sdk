<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

/**
 * how far a version must reach: server once the server holds it, bucket once the bucket holds it
 * too, whether the bucket is a cloud provider's or a local directory
 */
final class Durability
{
    public const SERVER = 'server';
    public const BUCKET = 'bucket';

    /** Every value this SDK knows; a newer daemon may send others. */
    public const ALL = [
        self::SERVER,
        self::BUCKET,
    ];
}
