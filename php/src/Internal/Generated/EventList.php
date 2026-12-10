<?php

// Code generated from client-openapi.yaml by scripts/generate. DO NOT EDIT.

declare(strict_types=1);

namespace Litebackup\Internal\Generated;

use Litebackup\Internal\WireModel;

final readonly class EventList
{
    /**
     * @param list<Event> $events
     */
    public function __construct(
        public array $events,
        /**
         * the ID of the newest event in the answer, or the after_event_id asked with when it holds
         * none; pass it as after_event_id to read the events after these, or to follow new ones
         * with wait_millis. The answer is the newest event when it holds fewer events than its
         * limit
         */
        public int $nextEventId,
    ) {}

    /** Decodes EventList from a JSON object. */
    public static function fromWire(mixed $value): self
    {
        $fields = WireModel::fields($value, self::class);
        return new self(
            events: WireModel::models($fields, 'events', Event::fromWire(...), true),
            nextEventId: WireModel::integer($fields, 'next_event_id', true),
        );
    }
}
