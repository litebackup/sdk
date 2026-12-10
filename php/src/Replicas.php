<?php

declare(strict_types=1);

namespace Litebackup;

use Litebackup\Internal\Daemon;
use Litebackup\Internal\Decode;
use Litebackup\Internal\Wire;
use Stringable;

/** Live readonly replicas on this machine: $litebackup->replicas. */
final class Replicas
{
    /** @internal Use $litebackup->replicas. */
    public function __construct(private readonly Daemon $daemon) {}

    /**
     * Keeps a live readonly replica at path, or the path this machine uses,
     * and returns once its first version is local.
     *
     * @param int|float|null $timeout seconds
     */
    public function start(
        string $name,
        string|Stringable|null $path = null,
        ?WriteProtection $writeProtection = null,
        int|float|null $timeout = null,
    ): DatabaseStatus {
        return $this->daemon->call(Wire::startReplica($name, $path, $writeProtection, $timeout));
    }

    /**
     * Replicates current and future databases under a prefix into a
     * directory; downloads go on in the background.
     */
    public function startPrefix(
        string $prefix,
        string|Stringable $directory,
        ?WriteProtection $writeProtection = null,
    ): PrefixReplica {
        return $this->daemon->call(Wire::startPrefixReplica($prefix, $directory, $writeProtection));
    }

    /** The prefix replicas and every replica on this machine, reading every page. */
    public function list(): ReplicaList
    {
        $prefixes = [];
        $replicas = [];
        $cursor = null;
        do {
            $read = $cursor;
            $listing = $this->daemon->call(Wire::replicasPage($cursor));
            array_push($prefixes, ...array_map(Decode::prefixReplica(...), $listing->prefixes));
            array_push($replicas, ...Decode::databaseStatuses($listing->replicas));
            $cursor = Decode::text($listing->nextCursor);
            // A daemon that repeats a cursor cannot make the list loop.
        } while ($cursor !== null && $cursor !== $read);
        return new ReplicaList($prefixes, $replicas);
    }

    public function stop(string $name): void
    {
        $this->daemon->call(Wire::stopReplica($name));
    }

    public function stopPrefix(string $prefix, string|Stringable $directory): void
    {
        $this->daemon->call(Wire::stopPrefixReplica($prefix, $directory));
    }
}
