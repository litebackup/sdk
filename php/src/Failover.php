<?php

declare(strict_types=1);

namespace Litebackup;

use Closure;
use Litebackup\Internal\Call;
use Litebackup\Internal\Clock;
use Litebackup\Internal\Daemon;
use Litebackup\Internal\Decode;
use Litebackup\Internal\Errors;
use Litebackup\Internal\FollowTimeSpent;
use Litebackup\Internal\Generated\EventList;
use Litebackup\Internal\Timing;
use Litebackup\Internal\Wire;
use Litebackup\Internal\WriterReadinessCheck;
use Throwable;

/**
 * A failover started on this machine, from $litebackup->failovers->start().
 * PHP has no threads, so nothing follows it in the background: follow()
 * reads the daemon's events in the calling process and runs the callbacks
 * there, in event order, and only there. The first call of follow() first
 * passes onRoleChange the role the start answered.
 *
 * Each replica asks for the write lock about once a second, so one takes
 * over once the origin's lease runs out. role() is Origin, Replica, or
 * Unknown: Unknown while the daemon does not answer, once the failover
 * stopped, from a draining or denied event until the next role change or a
 * role read past it, and whenever the daemon has not confirmed the role for
 * 15 seconds, which outside follow() it never does. So a process that does
 * not follow never reports a stale origin; one that writes only while
 * isOrigin() holds stops writing 15 seconds after its last confirmation at
 * the latest. Whether this machine may take a write now is writerReady(),
 * which asks the daemon.
 */
final class Failover
{
    private const EVENT_PAGE = 1000;
    private const ROLE_EVENT_TYPES = [EventType::RoleChanged, EventType::Draining, EventType::Denied];
    /**
     * Error codes that end following instead of being retried. An expired
     * cursor is not one: a failover resumes at the log's end.
     */
    private const FATAL_ERROR_CODES = [
        ErrorCode::SdkUnsupported,
        ErrorCode::DaemonUnsupported,
        ErrorCode::Closed,
        ErrorCode::Cancelled,
        ErrorCode::InvalidArgument,
    ];
    /** The least time a long-poll is worth: with less of follow()'s time left, follow() returns. */
    private const SHORTEST_LONG_POLL_SECONDS = 0.5;
    /** How long before follow()'s end a long-poll asks the daemon to answer, so the answer arrives in time. */
    private const LONG_POLL_MARGIN_SECONDS = 0.25;

    private readonly string $name;
    private readonly string $path;
    private Role $role;
    private bool $stopped = false;
    private bool $startRoleReported = false;
    private bool $following = false;
    private readonly int $ownerPID;
    private readonly float $eventWait;
    private readonly float $confirmationLimit;
    /** @var Closure(): float the clock confirmed is on: Timing::$confirmationClock, or Clock::now() */
    private readonly Closure $confirmationClock;
    /** The newest event ID handed to the failover. */
    private int $cursor;
    /** The backoff after the next failed read. */
    private float $delay = Wire::FIRST_RETRY_SECONDS;
    /** When the daemon last confirmed the role, on confirmationClock. */
    private float $confirmed;
    /** Whether the role is read before the next long-poll. */
    private bool $roleReadPending = false;
    /** Whether the log's end is read before that role read. */
    private bool $logEndPending = false;
    /**
     * The log's end read before the last role read, whose role_changed
     * events are older than the read and skipped.
     */
    private int $roleReadLogEnd = 0;
    /** When the current follow() returns, or null for no end. */
    private ?float $followDeadline = null;

    /**
     * @internal Start failovers with $litebackup->failovers->start().
     * @param (Closure(Role): void)|null $onRoleChange
     * @param (Closure(string): void)|null $onDenied
     * @param (Closure(Throwable): void)|null $onError
     */
    public function __construct(
        private readonly Daemon $daemon,
        private readonly Databases $databases,
        FailoverStatus $started,
        int $cursor,
        private readonly ?Closure $onRoleChange = null,
        private readonly ?Closure $onDenied = null,
        private readonly ?Closure $onError = null,
    ) {
        $this->name = $started->name;
        $this->path = $started->path;
        // A start whose database drains or conflicts has no role yet.
        $this->role = $started->database->draining || $started->database->state === DatabaseState::Conflicted
            ? Role::Unknown
            : $started->role;
        $this->cursor = $cursor;
        $this->ownerPID = getmypid() ?: 0;
        $this->eventWait = Timing::$failoverEventWaitSeconds;
        $this->confirmationLimit = Timing::$confirmationLimitSeconds;
        $this->confirmationClock = Timing::$confirmationClock ?? Clock::now(...);
        $this->confirmed = $this->confirmationNow();
        // Closing the client makes the role unknown, without a callback.
        $daemon->addCloseHook($this, function (): void {
            $this->stopped = true;
            $this->role = Role::Unknown;
        });
    }

    /** The database's name. */
    public function name(): string
    {
        return $this->name;
    }

    /** The database's local path. */
    public function path(): string
    {
        return $this->path;
    }

    /**
     * The role this machine has, as the daemon last confirmed it within the
     * confirmation limit; Unknown after that, once stopped, and in a forked
     * child.
     */
    public function role(): Role
    {
        if ($this->ownerPID !== getmypid() || $this->stopped) {
            return Role::Unknown;
        }
        if ($this->role !== Role::Unknown && $this->confirmationNow() - $this->confirmed >= $this->confirmationLimit) {
            return Role::Unknown;
        }
        return $this->role;
    }

    /** Whether role() is Origin; false while the role is unknown. */
    public function isOrigin(): bool
    {
        return $this->role() === Role::Origin;
    }

    /**
     * Whether following ended: after stop(), after the client closed, and
     * after sdk_unsupported, daemon_unsupported, or another error that ends
     * following, when the failover still runs on the daemon.
     */
    public function stopped(): bool
    {
        return $this->stopped;
    }

    /** A fresh read of which machine writes the database, when its lease runs out, and whether it ran out. */
    public function writer(): Writer
    {
        $this->ensureOwner();
        return $this->databases->writer($this->name);
    }

    /** A fresh read of the database's status. */
    public function database(): DatabaseStatus
    {
        $this->ensureOwner();
        return $this->databases->get($this->name);
    }

    /**
     * Whether this machine may take a write to the database now. The
     * arguments are checked first, as $litebackup->databases->writerReady()
     * checks them, and a closed client throws closed. Then a role this
     * handle has not heard answers UnknownRole, and Replica answers
     * NotOrigin, without asking the daemon; otherwise it asks as
     * $litebackup->databases->writerReady() does.
     */
    public function writerReady(int|float $minimumLease = 5.0, int|float $timeout = 0.5): WriterReadiness
    {
        $this->ensureOwner();
        WriterReadinessCheck::durations($minimumLease, $timeout);
        $this->daemon->ensureOpen();
        return match ($this->role()) {
            Role::Unknown => WriterReadinessCheck::notReady($this->name, ReadinessReason::UnknownRole),
            Role::Replica => WriterReadinessCheck::notReady($this->name, ReadinessReason::NotOrigin),
            Role::Origin => $this->databases->writerReady($this->name, $minimumLease, $timeout),
        };
    }

    /**
     * Stops the failover and releases its write lock. The file stays. Once
     * it returns no callback runs, and a follow() that called it from a
     * callback returns after that callback.
     */
    public function stop(): StopBackupResult
    {
        $this->ensureOwner();
        $this->markStopped();
        return $this->daemon->call(Wire::stopBackup($this->name));
    }

    /**
     * Follows the failover's events in this process until seconds pass,
     * stop() is called from a callback, or following ends (sdk_unsupported,
     * daemon_unsupported, or the client closed); with null seconds, until
     * stop() or following ends.
     * Callbacks run inside it. A failed read is retried with backoff, and
     * onError hears it. A follow() that starts after more than the
     * confirmation limit without one reads the log's end and the role, as
     * after an unknown role, before it trusts origin.
     */
    public function follow(int|float|null $seconds = null): void
    {
        $this->ensureOwner();
        if ($this->following) {
            throw Errors::invalidArgument('follow() is already running for ' . $this->name);
        }
        $followSeconds = Wire::seconds($seconds, 'the follow time');
        if ($seconds !== null && $followSeconds === null) {
            return;
        }
        $this->followDeadline = $followSeconds === null ? null : Clock::now() + $followSeconds;
        $this->following = true;
        try {
            if (!$this->startRoleReported) {
                $this->startRoleReported = true;
                $this->reportStartRole();
            }
            while (!$this->stopped && $this->followTimeLeft() > 0) {
                try {
                    if (!$this->readDaemon()) {
                        return;
                    }
                } catch (FollowTimeSpent) {
                    return;
                } catch (LitebackupException $error) {
                    $wait = $this->retryDelay($error);
                    if ($wait === null) {
                        return;
                    }
                    Clock::sleep(min($wait, $this->followTimeLeft()));
                    continue;
                }
                $this->delay = Wire::FIRST_RETRY_SECONDS;
            }
        } finally {
            $this->following = false;
            $this->followDeadline = null;
        }
    }

    private function ensureOwner(): void
    {
        if ($this->ownerPID === getmypid()) {
            return;
        }
        throw Errors::invalidArgument(
            'this failover was started in process ' . $this->ownerPID . ' and is not followed after a fork; '
            . 'start it again in this process',
        );
    }

    /** Seconds left of follow(), or INF without an end. */
    private function followTimeLeft(): float
    {
        return $this->followDeadline === null ? INF : max(0.0, $this->followDeadline - Clock::now());
    }

    /** Now on the clock confirmed is on. */
    private function confirmationNow(): float
    {
        return ($this->confirmationClock)();
    }

    private static function roleEvent(EventType $eventType): bool
    {
        return in_array($eventType, self::ROLE_EVENT_TYPES, true);
    }

    /**
     * The role a status read reports: unknown while the daemon drains the
     * origin, as after a draining event, and while the failover's file is
     * refused (conflicted), as after a denied event.
     */
    private static function statusRole(DatabaseStatus $database): Role
    {
        return $database->draining || $database->state === DatabaseState::Conflicted ? Role::Unknown : $database->role;
    }

    private function markStopped(): void
    {
        $this->stopped = true;
        $this->role = Role::Unknown;
        $this->daemon->removeCloseHook($this);
    }

    /**
     * Calls onRoleChange with the role the start answered, so an app can
     * route writes from its callback alone; with Unknown instead when the
     * daemon has not confirmed that role within the confirmation limit,
     * and the role is then read before origin is trusted.
     */
    private function reportStartRole(): void
    {
        if ($this->role !== Role::Unknown && $this->confirmationNow() - $this->confirmed >= $this->confirmationLimit) {
            $this->role = Role::Unknown;
            $this->roleReadPending = true;
            $this->logEndPending = true;
        }
        if (!$this->stopped) {
            $this->callCallback($this->onRoleChange, $this->role);
        }
    }

    /** Saves a role and calls onRoleChange when it differs; returns whether it changed. */
    private function changeRole(?Role $newRole): bool
    {
        if ($this->stopped || $newRole === null || $newRole === $this->role) {
            return false;
        }
        $this->role = $newRole;
        $this->callCallback($this->onRoleChange, $newRole);
        return true;
    }

    /**
     * Runs onRoleChange or onDenied. What it throws goes to onError and
     * changes nothing else: following goes on and the role stays as set.
     */
    private function callCallback(?Closure $callback, Role|string $argument): void
    {
        if ($callback === null) {
            return;
        }
        try {
            $callback($argument);
        } catch (Throwable $failure) {
            $this->reportError($failure);
        }
    }

    /** Passes a failure to onError; what onError throws is dropped. */
    private function reportError(Throwable $failure): void
    {
        if ($this->onError === null || $this->stopped) {
            return;
        }
        try {
            ($this->onError)($failure);
        } catch (Throwable) {
            // onError has no one left to tell.
        }
    }

    private function applyEvent(Event $event): void
    {
        if ($this->stopped || $event->name !== $this->name) {
            return;
        }
        // An event older than the last role read changes no role, because
        // that read has it; a refusal among them is still reported.
        $olderThanRoleRead = self::roleEvent($event->type) && $event->id <= $this->roleReadLogEnd;
        if ($olderThanRoleRead && $event->type !== EventType::Denied) {
            return;
        }
        switch ($event->type) {
            case EventType::RoleChanged:
                // Only the role field sets a role; an event without one is ignored.
                $this->changeRole($event->role);
                break;
            case EventType::Draining:
                // The daemon drains: it stops being the origin before it
                // releases the lock, so the app stops writing while no
                // machine is allowed to take over yet.
                $this->changeRole(Role::Unknown);
                break;
            case EventType::Denied:
                // The daemon refused this machine's file and the failover
                // stays conflicted there: this machine neither writes nor
                // follows the database.
                if (!$olderThanRoleRead) {
                    $this->changeRole(Role::Unknown);
                }
                // The role callback could have stopped the failover.
                if (!$this->stopped()) {
                    $this->callCallback($this->onDenied, $event->message);
                }
                break;
            default:
                break;
        }
    }

    /**
     * Asks for a role read after a long-poll that brought no role change
     * while the role is unknown. A drain that failed says nothing more after
     * its draining event; its status shows the role once it stopped.
     *
     * @param list<Event> $events
     */
    private function readUnknownRoleAgain(array $events): void
    {
        if ($this->role !== Role::Unknown) {
            return;
        }
        foreach ($events as $event) {
            if ($event->name === $this->name && self::roleEvent($event->type) && $event->id > $this->roleReadLogEnd) {
                return;
            }
        }
        $this->roleReadPending = true;
        $this->logEndPending = true;
    }

    /**
     * Moves roleReadLogEnd through a page read after it, up to logEnd, and
     * returns whether the page changed this database's role.
     *
     * @param list<Event> $events
     */
    private function scanRoleChangePage(array $events, int $logEnd): bool
    {
        $superseded = false;
        foreach ($events as $event) {
            if ($event->id > $logEnd) {
                break;
            }
            if ($event->name === $this->name && self::roleEvent($event->type)) {
                $superseded = true;
            }
        }
        if ($events !== []) {
            // Never past logEnd: a role change after it came after the role
            // read, and the long-poll applies it.
            $last = $events[count($events) - 1]->id;
            $this->roleReadLogEnd = max($this->roleReadLogEnd, min($last, $logEnd));
        }
        return $superseded;
    }

    /** Makes the role unknown and, when that changed it, has the follower read the log's end and the role. */
    private function loseRole(): void
    {
        if (!$this->changeRole(Role::Unknown)) {
            return;
        }
        $this->roleReadPending = true;
        $this->logEndPending = true;
    }

    /** Makes the role unknown once the daemon has not confirmed it for the confirmation limit. */
    private function loseUnconfirmedRole(): void
    {
        if ($this->role !== Role::Unknown && $this->confirmationNow() - $this->confirmed >= $this->confirmationLimit) {
            $this->loseRole();
        }
    }

    /**
     * Sends a follower read with a deadline of the confirmation limit after
     * the last confirmation, or after now once the role is unknown, and no
     * later than follow()'s end. A read that follow()'s end cut short throws
     * FollowTimeSpent, which ends follow() and changes nothing.
     *
     * @template T
     * @param Call<T> $call
     * @return T
     */
    private function send(Call $call): mixed
    {
        $now = $this->confirmationNow();
        $start = $this->role === Role::Unknown ? $now : $this->confirmed;
        $confirmationLeft = max(0.0, $start + $this->confirmationLimit - $now);
        $followLeft = $this->followTimeLeft();
        try {
            return $this->daemon->call($call->withAnswerDeadline(min($confirmationLeft, $followLeft)));
        } catch (LitebackupException $error) {
            if ($error->errorCode === ErrorCode::Timeout && $error->status === 0 && $followLeft < $confirmationLeft) {
                throw new FollowTimeSpent();
            }
            throw $error;
        }
    }

    /**
     * Reads one page of events.
     *
     * @return array{list<Event>, int} the events and the page's next
     */
    private function readEvents(int $after, ?float $waitSeconds): array
    {
        /** @var EventList $listing */
        $listing = $this->send(Wire::eventsPage($after, $waitSeconds, self::EVENT_PAGE));
        return [array_map(Decode::event(...), $listing->events), $listing->nextEventId];
    }

    /** The log's end: the newest event ID. */
    private function readLogEnd(): int
    {
        return $this->send(Wire::eventsPage(-1))->nextEventId;
    }

    /**
     * After a failed read: makes the role unknown when the daemon did not
     * answer or following ends, reports the error, and returns how long to
     * wait before the next read, or null when following ends. While the role
     * is known, the wait ends when the confirmation limit passes.
     */
    private function retryDelay(LitebackupException $error): ?float
    {
        if ($this->stopped) {
            return null;
        }
        $ending = in_array($error->errorCode, self::FATAL_ERROR_CODES, true);
        if ($error->errorCode === ErrorCode::Closed) {
            // The client is closing: no role callback.
            $this->role = Role::Unknown;
        } elseif ($ending || $error->status === 0) {
            $this->loseRole();
        }
        $this->reportError($error);
        if ($ending) {
            // Following ends for good: later follow() calls return at once,
            // and stopped() says so. The failover keeps running on the daemon.
            $this->markStopped();
            return null;
        }
        if ($this->stopped) {
            return null;
        }
        $wait = $this->delay;
        if ($this->role !== Role::Unknown) {
            $wait = max(0.0, min($wait, $this->confirmed + $this->confirmationLimit - $this->confirmationNow()));
        }
        $this->delay = min($this->delay * 2, Wire::MAXIMUM_RETRY_SECONDS);
        return $wait;
    }

    /**
     * The follower's next read: the log's end and the role when a role read
     * is pending, one long-poll otherwise. Returns false when too little of
     * follow()'s time is left for a long-poll.
     *
     * An expired cursor does not end following: it moves to the log's end,
     * then the role is read again before the next long-poll, so a role
     * change in events the daemon pruned is still reported.
     */
    private function readDaemon(): bool
    {
        $this->loseUnconfirmedRole();
        if ($this->roleReadPending) {
            $this->readRole();
            return true;
        }
        $followLeft = $this->followTimeLeft();
        if ($followLeft < self::SHORTEST_LONG_POLL_SECONDS) {
            return false;
        }
        $wait = min($this->eventWait, $followLeft - self::LONG_POLL_MARGIN_SECONDS);
        try {
            [$events, $next] = $this->readEvents($this->cursor, $wait);
        } catch (LitebackupException $error) {
            if ($this->stopped || $error->errorCode !== ErrorCode::CursorExpired) {
                throw $error;
            }
            $this->reportError($error);
            if ($this->stopped) {
                return true;
            }
            $logEnd = $this->readLogEnd();
            $this->cursor = $logEnd;
            $this->roleReadLogEnd = $logEnd;
            $this->roleReadPending = true;
            $this->logEndPending = false;
            return true;
        }
        $this->confirmed = $this->confirmationNow();
        foreach ($events as $event) {
            $this->cursor = max($this->cursor, $event->id);
            $this->applyEvent($event);
        }
        $this->cursor = max($this->cursor, $next);
        $this->readUnknownRoleAgain($events);
        return true;
    }

    private function readRole(): void
    {
        if ($this->logEndPending) {
            $this->roleReadLogEnd = $this->readLogEnd();
            $this->logEndPending = false;
        }
        $read = self::statusRole($this->send(Wire::database($this->name)));
        // The role read could predate a role change the log now has: read
        // the role again, then look past the new log end.
        if ($this->roleSuperseded()) {
            return;
        }
        $this->confirmed = $this->confirmationNow();
        $this->roleReadPending = false;
        $this->changeRole($read);
    }

    /**
     * Reads the log's end as of now, then the events from roleReadLogEnd
     * through it, without waiting. Returns whether one changed this
     * database's role, so a role read that raced it is not trusted.
     * roleReadLogEnd moves to that end; events after it came after the role
     * read. When pruning passed roleReadLogEnd, it returns true with
     * logEndPending set, so the follower starts again from a fresh log end.
     */
    private function roleSuperseded(): bool
    {
        $logEnd = $this->readLogEnd();
        $superseded = false;
        while ($this->roleReadLogEnd < $logEnd) {
            try {
                [$events] = $this->readEvents($this->roleReadLogEnd, null);
            } catch (LitebackupException $error) {
                if ($error->errorCode !== ErrorCode::CursorExpired) {
                    throw $error;
                }
                $this->logEndPending = true;
                return true;
            }
            $superseded = $this->scanRoleChangePage($events, $logEnd) || $superseded;
            if ($events === []) {
                break;
            }
        }
        $this->roleReadLogEnd = max($this->roleReadLogEnd, $logEnd);
        return $superseded;
    }
}
