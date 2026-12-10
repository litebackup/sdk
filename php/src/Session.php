<?php

declare(strict_types=1);

namespace Litebackup;

use Litebackup\Internal\Daemon;
use Litebackup\Internal\Wire;

/** The session and its daemon: $litebackup->session. */
final class Session
{
    /** @internal Use $litebackup->session. */
    public function __construct(private readonly Daemon $daemon) {}

    /**
     * The session, its daemon, and the first page of its databases in name
     * order; pass nextCursor as cursor to read the next page.
     */
    public function status(?string $cursor = null, int $limit = Wire::DEFAULT_PAGE_LIMIT): Status
    {
        return $this->daemon->call(Wire::status($cursor, $limit));
    }

    /** Counts of all tracked databases by state. */
    public function summary(): StatusSummary
    {
        return $this->daemon->call(Wire::summary());
    }

    /**
     * Final-syncs every database, releases every write lock, and stops the
     * daemon, waiting for durability: None, Server (the default), or Bucket.
     * A backup another machine writes has no lock and stays waiting. Each
     * database it could not sync or release is in failures, with its code,
     * and keeps any write lock it has; the session and the daemon then stay.
     * An empty failures is the only complete shutdown. Client::close()
     * never does this.
     *
     * @param int|float|null $timeout seconds
     */
    public function shutdown(?Durability $durability = null, int|float|null $timeout = null): ShutdownResult
    {
        return $this->daemon->call(Wire::shutdown($durability, $timeout));
    }
}
