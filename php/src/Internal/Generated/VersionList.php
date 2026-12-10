<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class VersionList
{
    /**
     * @param list<RestorableVersion> $versions
     */
    public function __construct(
        public array $versions,
        /** pass as cursor to read the next page; null on the last page */
        public ?string $nextCursor,
    ) {}

    /** Decodes VersionList from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            versions: WireModel::models($fields, 'versions', RestorableVersion::fromWire(...), true),
            nextCursor: WireModel::string($fields, 'next_cursor', false),
        );
    }
}
