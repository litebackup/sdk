<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Litebackup\Durability;
use Stringable;

/**
 * One lease call's settings; the release that ends the lease uses the last call's.
 *
 * @internal
 */
final readonly class LeaseSettings
{
    private function __construct(
        public ?string $path,
        public bool $requireExisting,
        public ?Durability $durability,
        public bool $offload,
        public ?float $lockTimeout,
        public ?float $timeout,
        public bool $maintenance,
    ) {}

    public static function build(
        string|Stringable|null $path,
        bool $requireExisting,
        ?Durability $durability,
        bool $offload,
        int|float|null $lockTimeout,
        int|float|null $timeout,
        bool $maintenance,
    ): self {
        if ($durability !== null && $durability !== Durability::Server && $durability !== Durability::Bucket) {
            throw Errors::invalidArgument("a lease's durability must be server or bucket");
        }
        $pathText = $path === null ? '' : Wire::pathText($path);
        return new self(
            $pathText === '' ? null : $pathText,
            $requireExisting,
            $durability,
            $offload,
            Wire::seconds($lockTimeout, 'the lock timeout'),
            Wire::seconds($timeout, 'the acquire timeout'),
            $maintenance,
        );
    }

    public function releaseDurability(): Durability
    {
        return $this->durability ?? Durability::Server;
    }
}
