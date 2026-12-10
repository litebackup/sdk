<?php

declare(strict_types=1);

namespace Litebackup;

use Closure;
use Litebackup\Internal\Daemon;
use Litebackup\Internal\Wire;
use Stringable;
use Throwable;

/** Databases run on several identical machines, one writer at a time: $litebackup->failovers. */
final class Failovers
{
    /** @internal Use $litebackup->failovers. */
    public function __construct(
        private readonly Daemon $daemon,
        private readonly Databases $databases,
    ) {}

    /**
     * Runs the database at path, the same on every machine; returns once
     * this machine is the origin or has a replica. A file at the path that
     * differs from the server head, and is not a clean copy of the version
     * this machine last synced, is refused with conflict and left
     * untouched; discardLocal replaces it with the head.
     *
     * PHP has no threads, so nothing follows the failover in the
     * background: $failover->role() reports the role the daemon last
     * confirmed, for up to 15 seconds, and $failover->follow() reads the
     * daemon's events in the calling process, where onRoleChange hears the
     * role the start answered, then every change, onDenied hears the
     * daemon's message when it refused this machine's file, and onError
     * hears each failed read and each Throwable onRoleChange or onDenied
     * throws. A callback that throws does not end follow() or change the
     * role; what onError itself throws is dropped. A stateless request, as
     * under PHP-FPM, asks $failover->writerReady() or
     * $litebackup->databases->writerReady().
     *
     * @param int|float|null $timeout seconds
     * @param (Closure(Role): void)|null $onRoleChange
     * @param (Closure(string): void)|null $onDenied
     * @param (Closure(Throwable): void)|null $onError
     */
    public function start(
        string|Stringable $path,
        ?string $name = null,
        int|float|null $timeout = null,
        bool $discardLocal = false,
        ?Closure $onRoleChange = null,
        ?Closure $onDenied = null,
        ?Closure $onError = null,
    ): Failover {
        $call = Wire::startFailover($path, $name, $timeout, $discardLocal);
        $logEnd = $this->daemon->call(Wire::eventsPage(-1));
        $started = $this->daemon->call($call);
        $this->daemon->ensureOpen();
        return new Failover($this->daemon, $this->databases, $started, $logEnd->nextEventId, $onRoleChange, $onDenied, $onError);
    }
}
