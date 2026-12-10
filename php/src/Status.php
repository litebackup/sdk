<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/** The session, its daemon, and one page of its databases in name order. */
final readonly class Status
{
    /**
     * @param list<Event> $unreadablePaths
     * @param list<DatabaseStatus> $databases
     */
    public function __construct(
        /** pass as cursor to read the next page; null on the last page */
        public ?string $nextCursor,
        public string $session,
        /** the server's address */
        public string $server,
        /** the daemon's version */
        public string $daemonVersion,
        /** the session's lease on the server */
        public string $leaseId,
        /** when the session's lease runs out, on the server's clock */
        public ?DateTimeImmutable $leaseExpires,
        public WatchMethod $watch,
        /** the soft limit on open files the daemon runs with */
        public ?int $openFileLimit,
        /** why the daemon does no work with the server; null while it is not paused */
        public ?string $paused,
        /** the paths a backup rule cannot read, most recent first */
        public array $unreadablePaths,
        public array $databases,
    ) {}
}
