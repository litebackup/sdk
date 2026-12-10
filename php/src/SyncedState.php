<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/** The newest version the server holds of a database: DatabaseStatus::$syncedServer. */
final readonly class SyncedState
{
    public function __construct(
        public int $version,
        /** identifies the database's content at that version */
        public string $stateDigest,
        /** when the version landed on the server, on the server's clock */
        public ?DateTimeImmutable $time,
    ) {}
}
