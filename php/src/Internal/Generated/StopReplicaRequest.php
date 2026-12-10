<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

/** Either name for one replica, or name_prefix and directory for a prefix replica. */
final readonly class StopReplicaRequest
{
    public function __construct(
        public ?string $name,
        public ?string $namePrefix,
        /** with name_prefix, the directory the prefix replica was started with */
        public ?string $directory,
    ) {}

    /** Decodes StopReplicaRequest from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            name: WireModel::string($fields, 'name', false),
            namePrefix: WireModel::string($fields, 'name_prefix', false),
            directory: WireModel::string($fields, 'directory', false),
        );
    }
}
