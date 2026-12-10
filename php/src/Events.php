<?php

declare(strict_types=1);

namespace Litebackup;

use Closure;
use Generator;
use Litebackup\Internal\Clock;
use Litebackup\Internal\Daemon;
use Litebackup\Internal\Decode;
use Litebackup\Internal\Errors;
use Litebackup\Internal\Wire;

/** The daemon's event log: $litebackup->events. */
final class Events
{
    /** @internal Use $litebackup->events. */
    public function __construct(private readonly Daemon $daemon) {}

    /**
     * One page of events, oldest first: after an event ID (after; -1 for
     * none, from where the log ends), or from a page's nextCursor, not both,
     * an after of 0 included. An empty cursor is no cursor, and with
     * neither the page starts at the oldest event. nextCursor is never
     * null: it is the position the page read up to, even when it holds no
     * events. With wait, in seconds, the daemon waits that long for an event
     * before it answers an empty page.
     *
     * @return Page<Event>
     */
    public function page(
        ?string $cursor = null,
        ?int $limit = null,
        int|float|null $wait = null,
        ?int $after = null,
    ): Page {
        if ($cursor !== null && $cursor !== '' && $after !== null) {
            throw Errors::invalidArgument('an events page reads after an event ID or from a cursor, not both');
        }
        $waitSeconds = Wire::seconds($wait, 'the event wait');
        $listing = $this->daemon->call(Wire::eventsPage($after ?? 0, $waitSeconds, $limit, $cursor));
        return new Page(array_map(Decode::event(...), $listing->events), (string) $listing->nextEventId);
    }

    /**
     * Yields events, oldest first, by long-polling until the caller stops
     * iterating: from after, an event ID, or -1 for new events only. With
     * types, only events of those types; with name, only that database's.
     * The filter runs here, and the cursor still moves past the events it
     * skips. A failed long-poll is retried with backoff from the same
     * cursor, and onError hears each failure; sdk_unsupported,
     * daemon_unsupported, closed, cancelled, invalid_argument, and
     * cursor_expired (the cursor is older than the oldest event kept; choose
     * a new one) end the watch by throwing. types null follows every type;
     * an empty types is invalid_argument before anything is sent.
     *
     * @param list<EventType>|null $types
     * @param int|float|null $wait seconds each long-poll waits; 30 by default
     * @param (Closure(LitebackupException): void)|null $onError
     * @return Generator<int, Event, mixed, void>
     */
    public function watch(
        int $after = 0,
        ?array $types = null,
        ?string $name = null,
        int|float|null $wait = null,
        ?Closure $onError = null,
    ): Generator {
        if ($types === []) {
            throw Errors::invalidArgument('types needs at least one event type, or null for every type');
        }
        foreach ($types ?? [] as $type) {
            // @phpstan-ignore instanceof.alwaysTrue (a caller without PHPStan can pass a string)
            if (!$type instanceof EventType) {
                throw Errors::invalidArgument('types must hold EventType cases, such as EventType::Released, not ' . get_debug_type($type));
            }
        }
        $waitSeconds = Wire::seconds($wait, 'the event wait') ?? Wire::EVENT_WAIT_SECONDS;
        return $this->watchFrom($after, $types, $name, $waitSeconds, $onError);
    }

    /**
     * @param list<EventType>|null $types
     * @param (Closure(LitebackupException): void)|null $onError
     * @return Generator<int, Event, mixed, void>
     */
    private function watchFrom(int $cursor, ?array $types, ?string $name, float $waitSeconds, ?Closure $onError): Generator
    {
        $delay = Wire::FIRST_RETRY_SECONDS;
        while (true) {
            try {
                $listing = $this->daemon->call(Wire::eventsPage($cursor, $waitSeconds));
            } catch (LitebackupException $error) {
                if (Wire::terminalWatchError($error)) {
                    throw $error;
                }
                if ($onError !== null) {
                    $onError($error);
                }
                Clock::sleep($delay);
                $delay = min($delay * 2, Wire::MAXIMUM_RETRY_SECONDS);
                continue;
            }
            $delay = Wire::FIRST_RETRY_SECONDS;
            foreach ($listing->events as $wireEvent) {
                $cursor = max($cursor, $wireEvent->id);
                $event = Decode::event($wireEvent);
                if ($types !== null && !in_array($event->type, $types, true)) {
                    continue;
                }
                if ($name !== null && $event->name !== $name) {
                    continue;
                }
                yield $event;
            }
            $cursor = max($cursor, $listing->nextEventId);
        }
    }
}
