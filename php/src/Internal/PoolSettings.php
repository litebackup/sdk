<?php

declare(strict_types=1);

namespace Litebackup\Internal;

use Closure;
use Litebackup\LitebackupException;

/**
 * What a pool was created with, checked once. A null idleRelease never
 * releases an unused lease.
 *
 * @internal
 */
final readonly class PoolSettings
{
    /** Seconds that limit closing and releasing a leased database together unless cleanupTimeout says otherwise. */
    public const DEFAULT_CLEANUP_TIMEOUT = 600.0;
    public const DEFAULT_IDLE_RELEASE = 60.0;

    /**
     * @param (Closure(LitebackupException): void)|null $onReleaseError
     */
    private function __construct(
        public ?float $idleClose,
        public ?float $idleRelease,
        public float $cleanupSeconds,
        public ?string $machineLabel,
        public ?Closure $onReleaseError,
    ) {}

    /**
     * @param (Closure(LitebackupException): void)|null $onReleaseError
     */
    public static function build(
        int|float|null $idleClose,
        int|float|null $idleRelease,
        int|float|null $cleanupTimeout,
        ?string $machineLabel,
        ?Closure $onReleaseError,
    ): self {
        $cleanupSeconds = $cleanupTimeout === null
            ? self::DEFAULT_CLEANUP_TIMEOUT
            : Wire::seconds($cleanupTimeout, 'the cleanup timeout');
        if ($cleanupSeconds === null) {
            throw Errors::invalidArgument('the cleanup timeout must be positive');
        }
        return new self(
            Wire::seconds($idleClose, 'the idle close'),
            $idleRelease === null ? self::DEFAULT_IDLE_RELEASE : Wire::seconds($idleRelease, 'the idle release'),
            $cleanupSeconds,
            $machineLabel,
            $onReleaseError,
        );
    }
}
