<?php

declare(strict_types=1);

namespace Litebackup;

use DateTimeImmutable;

/** One entry of the daemon's event log. */
final readonly class Event
{
    public function __construct(
        /** the event's place in the log; pass it as after to read on from it */
        public int $id,
        public ?DateTimeImmutable $time,
        /** the database's name; null for an event of no one database */
        public ?string $name,
        public EventType $type,
        public string $message,
        /** the new role of a role_changed event; null for other events */
        public ?Role $role,
        /** the path of a denied or path_unreadable event; null for other events */
        public ?string $path,
    ) {}
}
