<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Generated;

use Litebackup\WireModel;

final readonly class SyncRequest
{
    public const DURABILITY_SERVER = 'server';

    public function __construct(
        public string $name,
        /** wait for a fresh origin capture confirmed by the server */
        public ?string $durability,
    ) {}

    /** Decodes SyncRequest from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            name: WireModel::string($fields, 'name', true),
            durability: WireModel::string($fields, 'durability', false),
        );
    }
}
