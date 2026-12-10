<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class BackupList
{
    /**
     * @param list<BackupRule> $rules
     */
    public function __construct(
        public array $rules,
        /** pass as cursor to read the next page; null on the last page */
        public ?string $nextCursor,
    ) {}

    /** Decodes BackupList from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            rules: WireModel::models($fields, 'rules', BackupRule::fromWire(...), true),
            nextCursor: WireModel::string($fields, 'next_cursor', false),
        );
    }
}
