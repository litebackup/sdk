<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use DateTimeImmutable;
use Litebackup\Internal\WireModel;

/** A version the server acknowledged. Clients decide what durability is enough. */
final readonly class SyncedState
{
    public function __construct(
        public int $version,
        /**
         * opaque state digest, lowercase hex whose length the hash algorithm sets (16 digits
         * today); compare it for equality only
         */
        public string $stateDigest,
        public ?DateTimeImmutable $time,
    ) {}

    /** Decodes SyncedState from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            version: WireModel::integer($fields, 'version', true),
            stateDigest: WireModel::string($fields, 'state_digest', true),
            time: WireModel::time($fields, 'time'),
        );
    }
}
