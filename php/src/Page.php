<?php

declare(strict_types=1);

namespace Litebackup;

/**
 * One page of a list. Pass nextCursor as the next page()'s cursor; it is
 * null on the last page. An event page always has one, because the log has
 * no last page. A cursor is opaque text.
 *
 * @template-covariant T
 */
final readonly class Page
{
    /**
     * @param list<T> $items
     */
    public function __construct(
        public array $items,
        public ?string $nextCursor,
    ) {}
}
