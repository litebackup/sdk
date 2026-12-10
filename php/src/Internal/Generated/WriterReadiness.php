<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class WriterReadiness
{
    public function __construct(
        public string $name,
        /** whether this machine may take a write now */
        public bool $ready,
        /** the first check that failed, or null when ready */
        public ?string $reason,
        /**
         * the lease left when the client answered, after the time the checks took; null when no
         * machine holds the lock
         */
        public ?int $leaseRemainingMillis,
    ) {}

    /** Decodes WriterReadiness from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            name: WireModel::string($fields, 'name', true),
            ready: WireModel::boolean($fields, 'ready', true),
            reason: WireModel::string($fields, 'reason', false),
            leaseRemainingMillis: WireModel::integer($fields, 'lease_remaining_millis', false),
        );
    }
}
