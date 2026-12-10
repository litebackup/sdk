<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class BackupRule
{
    /**
     * @param ?list<string> $exclude
     */
    public function __construct(
        public string $id,
        /** the path or glob */
        public string $path,
        /**
         * File or directory patterns to skip, absolute or relative to the fixed directory of the
         * source. ** matches zero or more components.
         */
        public ?array $exclude,
        /** the resolved remote name for a single file, or empty for a directory or glob */
        public string $name,
        /** the database name prefix for a directory or glob, or empty for a single file */
        public string $namePrefix,
        public string $watch,
        public int $maximumLocalDatabases,
        /** what maximum_local_databases waits for before it removes a copy */
        public string $offloadDurability,
        public bool $offloadRollbackJournal,
        public bool $failover,
        /** the rule's own backup latency, or null when it uses the server's */
        public ?int $latencyMillis,
    ) {}

    /** Decodes BackupRule from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            id: WireModel::string($fields, 'id', true),
            path: WireModel::string($fields, 'path', true),
            exclude: WireModel::strings($fields, 'exclude', false),
            name: WireModel::string($fields, 'name', true),
            namePrefix: WireModel::string($fields, 'name_prefix', true),
            watch: WireModel::string($fields, 'watch', true),
            maximumLocalDatabases: WireModel::integer($fields, 'maximum_local_databases', true),
            offloadDurability: WireModel::string($fields, 'offload_durability', true),
            offloadRollbackJournal: WireModel::boolean($fields, 'offload_rollback_journal', true),
            failover: WireModel::boolean($fields, 'failover', true),
            latencyMillis: WireModel::integer($fields, 'latency_millis', false),
        );
    }
}
