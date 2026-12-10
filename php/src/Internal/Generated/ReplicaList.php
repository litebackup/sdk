<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class ReplicaList
{
    /**
     * @param list<PrefixReplica> $prefixes
     * @param list<DatabaseStatus> $replicas
     */
    public function __construct(
        public array $prefixes,
        public array $replicas,
        /** pass as cursor to read the next page; null on the last page */
        public ?string $nextCursor,
    ) {}

    /** Decodes ReplicaList from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            prefixes: WireModel::models($fields, 'prefixes', PrefixReplica::fromWire(...), true),
            replicas: WireModel::models($fields, 'replicas', DatabaseStatus::fromWire(...), true),
            nextCursor: WireModel::string($fields, 'next_cursor', false),
        );
    }
}
