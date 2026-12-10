<?php

declare(strict_types=1);

namespace Litebackup\Internal;

/**
 * A whole answer read from the socket.
 *
 * @internal
 */
final readonly class TransportAnswer
{
    public function __construct(
        public int $status,
        public string $daemonVersion,
        public string $body,
        public ?string $requestId = null,
    ) {}
}
