<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class BackupRequest
{
    public const WATCH_INOTIFY = 'inotify';
    public const WATCH_POLL = 'poll';

    /**
     * @param ?list<string> $exclude
     */
    public function __construct(
        /** absolute file, directory, or glob with optional ** segments */
        public string $path,
        /**
         * File or directory patterns to skip, absolute or relative to the fixed directory of the
         * source. ** matches zero or more components.
         */
        public ?array $exclude,
        /** the database name for a single path; must already be a valid name */
        public ?string $name,
        /**
         * database name prefix such as app/ (a trailing / is added when missing); names are the
         * prefix plus the relative file path
         */
        public ?string $namePrefix,
        public ?string $watch,
        /**
         * when positive, offload the least recently changed idle databases past this count once
         * offload_durability holds them
         */
        public ?int $maximumLocalDatabases,
        /**
         * what maximum_local_databases waits for before it removes a copy; server, the default,
         * once the server holds its last version, bucket once the bucket holds it too
         */
        public ?string $offloadDurability,
        /**
         * lets maximum_local_databases offload rollback-journal databases too, on the operator's
         * word that nothing keeps them open while idle; WAL databases are offloaded either way
         */
        public ?bool $offloadRollbackJournal,
        /**
         * how long a change to the rule's databases may wait before the daemon sends it to the
         * server, from 1 millisecond to a day; omitted uses the server's backup latency
         */
        public ?int $latencyMillis,
    ) {}

    /** Decodes BackupRequest from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            path: WireModel::string($fields, 'path', true),
            exclude: WireModel::strings($fields, 'exclude', false),
            name: WireModel::string($fields, 'name', false),
            namePrefix: WireModel::string($fields, 'name_prefix', false),
            watch: WireModel::string($fields, 'watch', false),
            maximumLocalDatabases: WireModel::integer($fields, 'maximum_local_databases', false),
            offloadDurability: WireModel::string($fields, 'offload_durability', false),
            offloadRollbackJournal: WireModel::boolean($fields, 'offload_rollback_journal', false),
            latencyMillis: WireModel::integer($fields, 'latency_millis', false),
        );
    }
}
