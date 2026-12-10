<?php

declare(strict_types=1);

namespace Litebackup;

/** A failover rule's database as its start answered it. */
final readonly class FailoverStatus
{
    public function __construct(
        public string $name,
        public string $path,
        /** the role the daemon answered */
        public Role $role,
        public DatabaseStatus $database,
        public Writer $writer,
    ) {}
}
