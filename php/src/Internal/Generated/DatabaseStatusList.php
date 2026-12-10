<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class DatabaseStatusList
{
    /**
     * @param list<DatabaseStatus> $databases
     */
    public function __construct(
        /** pass as cursor to read the next page; null on the last page */
        public ?string $nextCursor,
        public array $databases,
    ) {}

    /** Decodes DatabaseStatusList from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            nextCursor: WireModel::string($fields, 'next_cursor', false),
            databases: WireModel::models($fields, 'databases', DatabaseStatus::fromWire(...), true),
        );
    }
}
