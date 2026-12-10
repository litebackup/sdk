<?php

declare(strict_types=1);

namespace Litebackup;

use Closure;
use DateTimeInterface;
use Generator;
use Litebackup\Internal\Clock;
use Litebackup\Internal\Daemon;
use Litebackup\Internal\Decode;
use Litebackup\Internal\Errors;
use Litebackup\Internal\PoolSettings;
use Litebackup\Internal\Timing;
use Litebackup\Internal\Wire;
use Litebackup\Internal\WriterReadinessCheck;
use Stringable;

/** Databases on this machine and on the server: $litebackup->databases. */
final class Databases
{
    /** @internal Use $litebackup->databases. */
    public function __construct(private readonly Daemon $daemon) {}

    public function get(string $name): DatabaseStatus
    {
        return $this->daemon->call(Wire::database($name));
    }

    /**
     * Every database on this machine in name order, reading a page at a time.
     *
     * @return Generator<int, DatabaseStatus, mixed, void>
     */
    public function list(): Generator
    {
        $cursor = null;
        do {
            $read = $cursor;
            $page = $this->page($cursor);
            foreach ($page->items as $item) {
                yield $item;
            }
            $cursor = $page->nextCursor;
            // A daemon that repeats a cursor cannot make the list loop.
        } while ($cursor !== null && $cursor !== $read);
    }

    /**
     * One page in name order; pass its nextCursor as cursor to continue.
     *
     * @return Page<DatabaseStatus>
     */
    public function page(?string $cursor = null, int $limit = Wire::DEFAULT_PAGE_LIMIT): Page
    {
        $listing = $this->daemon->call(Wire::databasesPage($cursor, $limit));
        return new Page(Decode::databaseStatuses($listing->databases), Decode::text($listing->nextCursor));
    }

    /**
     * Backs a database up now, whatever its backup latency, and returns once
     * the server acknowledged a capture taken after the call; with Bucket,
     * once the bucket holds that version too, reading the database's status
     * until it does. A timeout, in seconds, ends the wait with a
     * timeout; the sync may still finish. Durability is the SDK's
     * wait alone: the daemon never sees it.
     */
    public function sync(string $name, Durability $durability = Durability::Server, int|float|null $timeout = null): DatabaseStatus
    {
        Wire::serverOrBucket($durability, 'durability');
        $timeoutSeconds = Wire::seconds($timeout, 'the sync timeout');
        $deadline = $timeoutSeconds === null ? null : Clock::now() + $timeoutSeconds;
        $synced = $this->daemon->call(Wire::sync($name, $timeoutSeconds));
        if ($durability !== Durability::Bucket) {
            return $synced;
        }
        $target = $synced->syncedServer->version;
        $status = $synced;
        while ($status->syncedBucket->version < $target) {
            $poll = Wire::database($name);
            if ($deadline === null) {
                Clock::sleep(Timing::$bucketPollSeconds);
            } else {
                Clock::sleep(min(Timing::$bucketPollSeconds, self::bucketTimeLeft($deadline, $name, $target)));
                // Each status read gets only what is left of the sync's timeout.
                $poll = $poll->withAnswerDeadline(self::bucketTimeLeft($deadline, $name, $target));
            }
            $status = $this->daemon->call($poll);
        }
        return $status;
    }

    /** Seconds left before a bucket sync's deadline; timeout once none are left. */
    private static function bucketTimeLeft(float $deadline, string $name, int $target): float
    {
        $left = $deadline - Clock::now();
        if ($left <= 0) {
            throw Errors::fromCode(
                ErrorCode::Timeout,
                'the bucket did not hold version ' . $target . ' of ' . $name . " within the sync's timeout; "
                . 'the server has it, and the bucket may still get it',
            );
        }
        return $left;
    }

    /**
     * Removes the local file of a released database once the server has its
     * last version, or the bucket with Bucket.
     */
    public function offload(string $name, ?Durability $durability = null): DatabaseStatus
    {
        return $this->daemon->call(Wire::offload($name, $durability));
    }

    /** Which machine writes the database, when its lease runs out, and whether it ran out. */
    public function writer(string $name): Writer
    {
        return $this->daemon->call(Wire::writer($name));
    }

    /**
     * Whether this machine may take a write to the database now, as the
     * daemon decides it: a health check answers 200 when ready and 503
     * otherwise. It needs nothing from an earlier request, so it suits
     * PHP-FPM, and it never starts a daemon.
     *
     * The daemon's lease, less this call's round trip, must be more than
     * minimumLease seconds, or the answer is LeaseShort; a ready answer
     * without a lease is LeaseShort too. The daemon must answer within
     * timeout seconds. A minimumLease or timeout of 0 means its default,
     * and a negative one throws invalid_argument before anything is sent.
     *
     * Only invalid_argument, not_found (an untracked name), and closed (a
     * closed client) throw. Every other failure gives ready false with
     * reason Unavailable and the error attached: a daemon that is not
     * running, cannot be reached, or does not answer in time, an answer
     * that cannot be decoded, and any other error the daemon answers, such
     * as unavailable, timeout, or rate_limited. So a health check never
     * throws for what it should report as 503.
     */
    public function writerReady(string $name, int|float $minimumLease = 5.0, int|float $timeout = 0.5): WriterReadiness
    {
        return WriterReadinessCheck::ask($this->daemon, $name, $minimumLease, $timeout);
    }

    /**
     * Writes a version to a new file and checks it: the newest, version, or
     * the one current at time. An existing file is never overwritten
     * (file_exists). The file gets 0666 less umask, this process's umask
     * when null.
     */
    public function restore(
        string $name,
        string|Stringable $path,
        ?int $version = null,
        ?DateTimeInterface $time = null,
        ?int $umask = null,
    ): RestoreResult {
        return $this->daemon->call(Wire::restore($name, $path, $version, $time, $umask));
    }

    /**
     * Rolls a database back under its own name: a past version's content
     * becomes a new head, one past the current head. Pass version or time,
     * one of them; every later version stays restorable. The database must
     * be one this machine acquired or backs up, and its file closed
     * (still_open otherwise); a replica or a failover standby is refused
     * (invalid_argument), and a file holding writes the server lacks is
     * refused with conflict and left untouched.
     */
    public function revert(string $name, ?int $version = null, ?DateTimeInterface $time = null): RevertResult
    {
        return $this->daemon->call(Wire::revert($name, $version, $time));
    }

    /**
     * The versions the server restores, oldest first, from the start or
     * from cursor, a versions page's nextCursor; at most limit in total
     * when it is set.
     *
     * @return Generator<int, RestorableVersion, mixed, void>
     */
    public function versions(string $name, ?string $cursor = null, ?int $limit = null): Generator
    {
        if ($limit !== null && $limit < 0) {
            throw Errors::invalidArgument('the limit must not be negative');
        }
        return $this->versionsFrom($name, $cursor, $limit);
    }

    /**
     * One page of versions, oldest first; pass its nextCursor as cursor to
     * continue. The cursor is the server's, passed through.
     *
     * @return Page<RestorableVersion>
     */
    public function versionsPage(string $name, ?string $cursor = null, ?int $limit = null): Page
    {
        if ($limit !== null && $limit < 0) {
            throw Errors::invalidArgument('the limit must not be negative');
        }
        $listing = $this->daemon->call(Wire::versionsPage($name, $cursor, $limit));
        return new Page(
            array_map(Decode::restorableVersion(...), $listing->versions),
            Decode::text($listing->nextCursor),
        );
    }

    /**
     * Locks the database for this machine and makes the local file the
     * server's head. A pool's lease also opens, keeps, and releases it. A
     * local file that diverged from the head is refused with a
     * conflict and left untouched; discardLocal replaces it with the
     * head instead. While another machine has the write lock, the daemon
     * asks again for up to lockTimeout seconds; without it the acquire fails
     * at once with lock_unavailable. A database neither the server
     * nor this machine has is created, an empty file at path;
     * requireExisting refuses it with not_found instead. timeout, in
     * seconds, limits downloading the head.
     */
    public function acquire(
        string $name,
        string|Stringable|null $path = null,
        bool $requireExisting = false,
        bool $discardLocal = false,
        bool $offloadOnRelease = false,
        Durability $offloadDurability = Durability::Server,
        bool $maintenance = false,
        int|float|null $timeout = null,
        ?int $umask = null,
        int|float|null $lockTimeout = null,
        ?string $machineLabel = null,
    ): AcquireResult {
        return $this->daemon->call(Wire::acquire(
            $name,
            $path,
            $requireExisting,
            $discardLocal,
            $offloadOnRelease,
            $offloadDurability,
            $maintenance,
            $timeout,
            $umask,
            $lockTimeout,
            $machineLabel,
        ));
    }

    /**
     * acquire(), but null instead of lock_unavailable while another
     * machine holds the write lock. Every other error still throws.
     */
    public function tryAcquire(
        string $name,
        string|Stringable|null $path = null,
        bool $requireExisting = false,
        bool $discardLocal = false,
        bool $offloadOnRelease = false,
        Durability $offloadDurability = Durability::Server,
        bool $maintenance = false,
        int|float|null $timeout = null,
        ?int $umask = null,
        int|float|null $lockTimeout = null,
        ?string $machineLabel = null,
    ): ?AcquireResult {
        try {
            return $this->acquire(
                $name,
                $path,
                $requireExisting,
                $discardLocal,
                $offloadOnRelease,
                $offloadDurability,
                $maintenance,
                $timeout,
                $umask,
                $lockTimeout,
                $machineLabel,
            );
        } catch (LitebackupException $error) {
            if ($error->isCode(ErrorCode::LockUnavailable)) {
                return null;
            }
            throw $error;
        }
    }

    /**
     * Syncs a final time and releases the write lock, waiting for
     * durability, Server or Bucket; with offload it also removes the local
     * file. Close every connection first, or it fails with still_open.
     */
    public function release(
        string $name,
        ?Durability $durability = null,
        bool $offload = false,
        int|float|null $timeout = null,
    ): ReleaseResult {
        return $this->daemon->call(Wire::release($name, $durability, $offload, $timeout));
    }

    /**
     * A pool that keeps databases open for calls in this PHP process,
     * opened and closed with adapter. See Pool.
     *
     * @param int|float|null $idleClose seconds a rule's database stays open unused
     * @param int|float|null $idleRelease seconds a lease stays acquired unused; 60 by default, 0 for ever
     * @param int|float|null $cleanupTimeout seconds closing and releasing a lease may take; 600 by default
     * @param (Closure(LitebackupException): void)|null $onReleaseError hears a release the idle pass could not make
     * @template H of object
     * @param Adapter<H> $adapter
     * @return Pool<H>
     */
    public function pool(
        Adapter $adapter,
        int|float|null $idleClose = null,
        int|float|null $idleRelease = null,
        int|float|null $cleanupTimeout = null,
        ?string $machineLabel = null,
        ?Closure $onReleaseError = null,
    ): Pool {
        $settings = PoolSettings::build($idleClose, $idleRelease, $cleanupTimeout, $machineLabel, $onReleaseError);
        return new Pool($this->daemon, $this, $adapter, $settings);
    }

    /** @return Generator<int, RestorableVersion, mixed, void> */
    private function versionsFrom(string $name, ?string $cursor, ?int $limit): Generator
    {
        if ($limit === 0) {
            return;
        }
        $listed = 0;
        while (true) {
            $listing = $this->daemon->call(Wire::versionsPage($name, $cursor, $limit === null ? null : min(Wire::LIST_PAGE_LIMIT, $limit - $listed)));
            foreach ($listing->versions as $version) {
                yield Decode::restorableVersion($version);
                $listed++;
                if ($limit !== null && $listed >= $limit) {
                    return;
                }
            }
            // A cursor equal to the one just sent would read the same page
            // again, so it ends the iteration too.
            $next = Decode::text($listing->nextCursor);
            if ($next === null || $next === $cursor || $listing->versions === []) {
                return;
            }
            $cursor = $next;
        }
    }
}
