<?php

declare(strict_types=1);

namespace Litebackup;

/** Every prefix replica and every replica on this machine, in the daemon's order. */
final readonly class ReplicaList
{
    /**
     * @param list<PrefixReplica> $prefixes
     * @param list<DatabaseStatus> $replicas
     */
    public function __construct(
        public array $prefixes,
        public array $replicas,
    ) {}
}
